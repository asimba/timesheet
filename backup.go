package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func (a *App) startBackupLoop(ctx context.Context) {
	if a.cfg.BackupDir == "" {
		log.Printf("резервирование БД не настроено (backup_dir пуст) — пропускаем запуск")
		return
	}
	if err := os.MkdirAll(a.cfg.BackupDir, 0o755); err != nil {
		log.Printf("резервирование БД: не удалось создать backup_dir %q: %v", a.cfg.BackupDir, err)
		return
	}
	interval := time.Duration(a.cfg.BackupIntervalMinutes) * time.Minute
	if interval <= 0 {
		interval = time.Hour
	}
	log.Printf("резервирование БД включено: dir=%q interval=%s keep=%d sql_dump=%v",
		a.cfg.BackupDir, interval, a.cfg.BackupKeep, a.cfg.backupSQLDumpEnabled())
	go func() {
		if err := a.makeBackup(); err != nil {
			log.Printf("резервирование БД (стартовое): %v", err)
		}
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				log.Printf("резервирование БД: остановка")
				return
			case <-t.C:
				if err := a.makeBackup(); err != nil {
					log.Printf("резервирование БД: %v", err)
				}
			}
		}
	}()
}

func (a *App) makeBackup() error {
	base := filepath.Base(a.cfg.DBPath)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	ts := time.Now().Format("20060102-150405")
	name := fmt.Sprintf("%s.%s.bak", stem, ts)
	dst := filepath.Join(a.cfg.BackupDir, name)
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("файл резервной копии уже существует: %s", dst)
	}
	if st, err := os.Stat(a.cfg.BackupDir); err != nil {
		return fmt.Errorf("backup_dir недоступен: %w", err)
	} else if !st.IsDir() {
		return fmt.Errorf("backup_dir %q не является директорией", a.cfg.BackupDir)
	}
	if strings.ContainsAny(dst, "\x00\n\r") {
		return fmt.Errorf("некорректный путь резервной копии: %q", dst)
	}
	escaped := strings.ReplaceAll(dst, "'", "''")
	if _, err := a.db.Exec(`VACUUM INTO '` + escaped + `'`); err != nil {
		return fmt.Errorf("VACUUM INTO: %w", err)
	}
	if st, err := os.Stat(dst); err == nil {
		log.Printf("резервная копия БД создана: %s (%d байт)", dst, st.Size())
	} else {
		log.Printf("резервная копия БД создана: %s", dst)
	}
	if a.cfg.backupSQLDumpEnabled() {
		dumpPath := filepath.Join(a.cfg.BackupDir, fmt.Sprintf("%s.%s.sql", stem, ts))
		if err := a.makeSQLDumpFromFile(dst, dumpPath); err != nil {
			log.Printf("резервирование БД: не удалось создать SQL-дамп %q: %v", dumpPath, err)
		} else if st, err := os.Stat(dumpPath); err == nil {
			log.Printf("SQL-дамп БД создан: %s (%d байт)", dumpPath, st.Size())
		} else {
			log.Printf("SQL-дамп БД создан: %s", dumpPath)
		}
	}
	if err := a.rotateBackups(); err != nil {
		return fmt.Errorf("ротация: %w", err)
	}
	return nil
}

func (a *App) makeSQLDumpFromFile(srcPath, dst string) error {
	db, err := sql.Open("sqlite", "file:"+srcPath+"?mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		return err
	}
	return makeSQLDumpToFile(db, dst, srcPath)
}

func makeSQLDumpToFile(db *sql.DB, dst, srcLabel string) error {
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := fmt.Fprintf(f, "-- SQL dump of %s\n-- generated at %s\n\n",
		srcLabel, time.Now().Format(time.RFC3339)); err != nil {
		return err
	}
	if _, err := f.WriteString("PRAGMA foreign_keys=OFF;\nBEGIN TRANSACTION;\n\n"); err != nil {
		return err
	}
	rows, err := db.Query(`SELECT type, name, sql FROM sqlite_master
		WHERE sql IS NOT NULL AND name NOT LIKE 'sqlite_%'
		ORDER BY CASE type WHEN 'table' THEN 0 WHEN 'view' THEN 1 WHEN 'trigger' THEN 2 WHEN 'index' THEN 3 ELSE 4 END, name`)
	if err != nil {
		return err
	}
	type schemaObj struct {
		typ  string
		name string
		sql  string
	}
	var objs []schemaObj
	for rows.Next() {
		var o schemaObj
		if err := rows.Scan(&o.typ, &o.name, &o.sql); err != nil {
			rows.Close()
			return err
		}
		objs = append(objs, o)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, o := range objs {
		if o.typ != "table" {
			continue
		}
		if _, err := fmt.Fprintf(f, "%s;\n\n", o.sql); err != nil {
			return err
		}
	}
	if err := dumpAllTables(db, f); err != nil {
		return err
	}
	for _, o := range objs {
		if o.typ != "view" {
			continue
		}
		if _, err := fmt.Fprintf(f, "%s;\n\n", o.sql); err != nil {
			return err
		}
	}
	for _, o := range objs {
		if o.typ != "trigger" {
			continue
		}
		if _, err := fmt.Fprintf(f, "%s;\n\n", o.sql); err != nil {
			return err
		}
	}
	for _, o := range objs {
		if o.typ != "index" {
			continue
		}
		if _, err := fmt.Fprintf(f, "%s;\n", o.sql); err != nil {
			return err
		}
	}
	if _, err := f.WriteString("\nCOMMIT;\nPRAGMA foreign_keys=ON;\n"); err != nil {
		return err
	}
	return f.Sync()
}

func dumpAllTables(db *sql.DB, f *os.File) error {
	rows, err := db.Query(`SELECT name FROM sqlite_master
		WHERE type='table' AND name NOT LIKE 'sqlite_%'
		ORDER BY name`)
	if err != nil {
		return err
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		tables = append(tables, n)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, t := range tables {
		if err := dumpTable(db, f, t); err != nil {
			return err
		}
	}
	return nil
}

func dumpTable(db *sql.DB, f *os.File, table string) error {
	colRows, err := db.Query(`PRAGMA table_info(` + quoteIdent(table) + `)`)
	if err != nil {
		return err
	}
	var cols []string
	for colRows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := colRows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			colRows.Close()
			return err
		}
		cols = append(cols, name)
	}
	if err := colRows.Err(); err != nil {
		colRows.Close()
		return err
	}
	colRows.Close()
	if len(cols) == 0 {
		return nil
	}
	quotedCols := make([]string, len(cols))
	for i, c := range cols {
		quotedCols[i] = quoteIdent(c)
	}
	colList := strings.Join(quotedCols, ", ")
	dataRows, err := db.Query(`SELECT ` + colList + ` FROM ` + quoteIdent(table))
	if err != nil {
		return err
	}
	defer dataRows.Close()
	prefix := "INSERT INTO " + quoteIdent(table) + " (" + colList + ") VALUES ("
	for dataRows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := dataRows.Scan(ptrs...); err != nil {
			return err
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			parts[i] = sqlLiteral(v)
		}
		if _, err := fmt.Fprintf(f, "%s%s);\n", prefix, strings.Join(parts, ", ")); err != nil {
			return err
		}
	}
	return dataRows.Err()
}

func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func sqlLiteral(v any) string {
	switch x := v.(type) {
	case nil:
		return "NULL"
	case int64:
		return fmt.Sprintf("%d", x)
	case float64:
		return fmt.Sprintf("%v", x)
	case bool:
		if x {
			return "1"
		}
		return "0"
	case []byte:
		return "X'" + fmt.Sprintf("%x", x) + "'"
	case string:
		return "'" + strings.ReplaceAll(x, "'", "''") + "'"
	case time.Time:
		return "'" + x.UTC().Format(time.RFC3339Nano) + "'"
	default:
		return "'" + strings.ReplaceAll(fmt.Sprintf("%v", x), "'", "''") + "'"
	}
}

func (a *App) rotateBackups() error {
	keep := a.cfg.BackupKeep
	if keep <= 0 {
		return nil
	}
	base := filepath.Base(a.cfg.DBPath)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	prefix := stem + "."
	entries, err := os.ReadDir(a.cfg.BackupDir)
	if err != nil {
		return err
	}
	type item struct {
		name string
		mod  time.Time
	}
	type pair struct {
		ts  string
		bak *item
		sql *item
	}
	pairs := make(map[string]*pair)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		n := e.Name()
		if !strings.HasPrefix(n, prefix) {
			continue
		}
		rest := strings.TrimPrefix(n, prefix)
		var ts, kind string
		switch {
		case strings.HasSuffix(rest, ".bak"):
			ts = strings.TrimSuffix(rest, ".bak")
			kind = "bak"
		case strings.HasSuffix(rest, ".sql"):
			ts = strings.TrimSuffix(rest, ".sql")
			kind = "sql"
		default:
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		p, ok := pairs[ts]
		if !ok {
			p = &pair{ts: ts}
			pairs[ts] = p
		}
		it := &item{name: n, mod: info.ModTime()}
		if kind == "bak" {
			p.bak = it
		} else {
			p.sql = it
		}
	}
	if len(pairs) <= keep {
		return nil
	}
	tsList := make([]string, 0, len(pairs))
	for ts := range pairs {
		tsList = append(tsList, ts)
	}
	sort.Slice(tsList, func(i, j int) bool {
		pi, pj := pairs[tsList[i]], pairs[tsList[j]]
		var ti, tj time.Time
		if pi.bak != nil {
			ti = pi.bak.mod
		} else if pi.sql != nil {
			ti = pi.sql.mod
		}
		if pj.bak != nil {
			tj = pj.bak.mod
		} else if pj.sql != nil {
			tj = pj.sql.mod
		}
		return ti.Before(tj)
	})
	for _, ts := range tsList[:len(tsList)-keep] {
		p := pairs[ts]
		if p.bak != nil {
			path := filepath.Join(a.cfg.BackupDir, p.bak.name)
			if err := os.Remove(path); err != nil {
				log.Printf("резервирование БД: не удалось удалить старый бэкап %q: %v", path, err)
			} else {
				log.Printf("резервирование БД: удалён старый бэкап %s", path)
			}
		}
		if p.sql != nil {
			path := filepath.Join(a.cfg.BackupDir, p.sql.name)
			if err := os.Remove(path); err != nil {
				log.Printf("резервирование БД: не удалось удалить старый SQL-дамп %q: %v", path, err)
			} else {
				log.Printf("резервирование БД: удалён старый SQL-дамп %s", path)
			}
		}
	}
	return nil
}
