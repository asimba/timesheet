package main

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"flag"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

//go:embed web/* web/static/*
var webFS embed.FS

type App struct {
	cfg      *Config
	db       *sql.DB
	tmpl     *Templates
	login    *loginRateLimiter
	sessions *sessionStore
}

func checkOrphanedReferences(db *sql.DB) {
	type check struct {
		name  string
		query string
	}
	checks := []check{
		{
			name: "work_entries -> employees",
			query: `SELECT COUNT(*) FROM work_entries w
				LEFT JOIN employees e ON e.id = w.employee_id
				WHERE e.id IS NULL`,
		},
		{
			name: "work_entries -> projects",
			query: `SELECT COUNT(*) FROM work_entries w
				LEFT JOIN projects p ON p.id = w.project_id
				WHERE p.id IS NULL`,
		},
		{
			name: "employees -> groups",
			query: `SELECT COUNT(*) FROM employees e
				LEFT JOIN groups g ON g.id = e.group_id
				WHERE g.id IS NULL`,
		},
	}
	for _, c := range checks {
		var n int64
		if err := db.QueryRow(c.query).Scan(&n); err != nil {
			log.Printf("диагностика ссылок: ошибка проверки %q: %v", c.name, err)
			continue
		}
		if n > 0 {
			log.Printf("ВНИМАНИЕ: обнаружены висячие ссылки (%s): %d записей. "+
				"Целостность БД нарушена — обратитесь к администратору.", c.name, n)
		}
	}
}

func checkNonCanonicalStartTimes(db *sql.DB) {
	rows, err := db.Query(`SELECT id, employee_id, work_date, start_time FROM work_entries`)
	if err != nil {
		log.Printf("диагностика времени: ошибка чтения work_entries: %v", err)
		return
	}
	defer rows.Close()
	type bad struct {
		id         int64
		employeeID int64
		workDate   string
		startTime  string
	}
	var bads []bad
	for rows.Next() {
		var b bad
		if err := rows.Scan(&b.id, &b.employeeID, &b.workDate, &b.startTime); err != nil {
			log.Printf("диагностика времени: ошибка сканирования: %v", err)
			return
		}
		canon, ok := normalizeHHMM(b.startTime)
		if !ok || canon != b.startTime {
			bads = append(bads, b)
		}
	}
	if err := rows.Err(); err != nil {
		log.Printf("диагностика времени: ошибка итерации: %v", err)
		return
	}
	if len(bads) == 0 {
		return
	}
	log.Printf("ВНИМАНИЕ: обнаружены неканоничные значения start_time: %d записей. "+
		"Сортировка и проверка пересечений могут работать неверно. "+
		"Запустите миграцию (см. руководство администратора).", len(bads))
	for i, b := range bads {
		if i >= 10 {
			log.Printf("... и ещё %d записей", len(bads)-10)
			break
		}
		log.Printf("  work_entry id=%d employee_id=%d date=%s start_time=%q",
			b.id, b.employeeID, b.workDate, b.startTime)
	}
}

func migrateStartTimes(db *sql.DB) error {
	rows, err := db.Query(`SELECT id, start_time FROM work_entries`)
	if err != nil {
		return err
	}
	type fix struct {
		id    int64
		canon string
	}
	var fixes []fix
	for rows.Next() {
		var id int64
		var st string
		if err := rows.Scan(&id, &st); err != nil {
			rows.Close()
			return err
		}
		canon, ok := normalizeHHMM(st)
		if ok && canon != st {
			fixes = append(fixes, fix{id: id, canon: canon})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(fixes) == 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`UPDATE work_entries SET start_time = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, f := range fixes {
		if _, err := stmt.Exec(f.canon, f.id); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	log.Printf("миграция start_time: исправлено %d записей", len(fixes))
	return nil
}

const maxRequestBodyBytes = 1 << 20

type maxBytesReadCloser struct {
	rc    io.ReadCloser
	req   *http.Request
	app   *App
	limit int64
	hit   bool
}

func (m *maxBytesReadCloser) Read(p []byte) (int, error) {
	n, err := m.rc.Read(p)
	if err != nil && !m.hit {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			m.hit = true
			m.app.auditFail(m.req, "", "request_too_large", m.req.URL.Path,
				"reason=max_bytes_reader limit="+strconv.FormatInt(m.limit, 10))
		}
	}
	return n, err
}

func (m *maxBytesReadCloser) Close() error {
	return m.rc.Close()
}

func (a *App) maxBytesMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil {
			next.ServeHTTP(w, r)
			return
		}
		if r.ContentLength > maxRequestBodyBytes {
			a.auditFail(r, "", "request_too_large", r.URL.Path,
				"reason=content_length limit="+strconv.FormatInt(maxRequestBodyBytes, 10)+
					" content_length="+strconv.FormatInt(r.ContentLength, 10))
			http.Error(w, "Request Entity Too Large", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = &maxBytesReadCloser{
			rc:    http.MaxBytesReader(w, r.Body, maxRequestBodyBytes),
			req:   r,
			app:   a,
			limit: maxRequestBodyBytes,
		}
		next.ServeHTTP(w, r)
	})
}

func main() {
	configPath := flag.String("config", "config.json", "путь к файлу конфигурации")
	flag.Parse()
	cfg, err := loadConfig(*configPath)
	if err != nil {
		log.Fatalf("не удалось загрузить конфигурацию из %q: %v", *configPath, err)
	}
	lock, err := acquireLock(cfg.LockFile)
	if err != nil {
		log.Fatalf("%v", err)
	}
	fatalAfterLock := func(format string, args ...any) {
		log.Printf(format, args...)
		lock.Release()
		os.Exit(1)
	}
	defer lock.Release()
	if cfg.LogFile != "" {
		f, err := os.OpenFile(cfg.LogFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		if err != nil {
			fatalAfterLock("не удалось открыть файл лога %q: %v", cfg.LogFile, err)
		}
		defer f.Close()
		log.SetOutput(f)
	}
	db, err := initDB(cfg.DBPath)
	if err != nil {
		fatalAfterLock("не удалось открыть БД %q: %v", cfg.DBPath, err)
	}
	defer db.Close()
	checkOrphanedReferences(db)
	checkNonCanonicalStartTimes(db)
	if err := migrateStartTimes(db); err != nil {
		log.Printf("миграция start_time: ошибка: %v", err)
	}
	app := &App{cfg: cfg, db: db, sessions: newSessionStore()}
	tmpl, err := buildTemplates(app)
	if err != nil {
		fatalAfterLock("не удалось разобрать шаблоны: %v", err)
	}
	app.tmpl = tmpl
	app.login = newLoginRateLimiter()
	ctx, stopBackground := context.WithCancel(context.Background())
	defer stopBackground()
	app.startBackupLoop(ctx)
	app.startMaintenanceLoop(ctx)
	app.startSessionJanitor(ctx, 5*time.Minute)
	startUserDevicesJanitor(ctx, db, 24*time.Hour)
	app.login.startCleanup(ctx.Done())
	staticRoot, err := fs.Sub(webFS, "web/static")
	if err != nil {
		fatalAfterLock("не удалось получить поддерево web/static из embed.FS: %v", err)
	}
	staticFS := http.FileServer(http.FS(staticRoot))
	staticHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		staticFS.ServeHTTP(w, r)
	})
	mux := http.NewServeMux()
	mux.Handle("/static/", http.StripPrefix("/static/", staticHandler))
	mux.HandleFunc("/", app.loginHandler)
	mux.HandleFunc("/login", app.loginHandler)
	mux.HandleFunc("/logout", app.logoutHandler)
	mux.HandleFunc("/timesheets", app.requireAuth(app.timesheetsHandler))
	mux.HandleFunc("/timesheets/works", app.requireAuth(app.requirePost(app.addWorkEntryHandler)))
	mux.HandleFunc("/timesheets/works/edit", app.requireAuth(app.requirePost(app.editWorkEntryHandler)))
	mux.HandleFunc("/timesheets/works/delete", app.requireAuth(app.requirePost(app.deleteWorkEntryHandler)))
	mux.HandleFunc("/config", app.requireAdmin(app.configPageHandler))
	mux.HandleFunc("/groups", app.requireAdmin(app.requirePost(app.addGroupHandler)))
	mux.HandleFunc("/groups/edit", app.requireAdmin(app.requirePost(app.editGroupHandler)))
	mux.HandleFunc("/groups/delete", app.requireAdmin(app.requirePost(app.deleteGroupHandler)))
	mux.HandleFunc("/projects", app.requireAdmin(app.requirePost(app.addProjectHandler)))
	mux.HandleFunc("/projects/edit", app.requireAdmin(app.requirePost(app.editProjectHandler)))
	mux.HandleFunc("/projects/delete", app.requireAdmin(app.requirePost(app.deleteProjectHandler)))
	mux.HandleFunc("/employees", app.requireAdmin(app.requirePost(app.addEmployeeHandler)))
	mux.HandleFunc("/employees/edit", app.requireAdmin(app.requirePost(app.editEmployeeHandler)))
	mux.HandleFunc("/employees/delete", app.requireAdmin(app.requirePost(app.deleteEmployeeHandler)))
	mux.HandleFunc("/employees/sessions/kill", app.requireAdmin(app.requirePost(app.killEmployeeSessionsHandler)))
	mux.HandleFunc("/api/generate-password", app.requireAdmin(app.generatePasswordHandler))
	mux.HandleFunc("/api/next-employee-id", app.requireAdmin(app.nextEmployeeIDHandler))
	mux.HandleFunc("/timesheets/export", app.requireAuth(withExportWriteTimeout(app.exportTimesheetsHandler)))
	mux.HandleFunc("/groups/export/csv", app.requireAdmin(withExportWriteTimeout(app.exportGroupsCSVHandler)))
	mux.HandleFunc("/groups/export/xlsx", app.requireAdmin(withExportWriteTimeout(app.exportGroupsXLSXHandler)))
	mux.HandleFunc("/groups/stats", app.requireAdmin(withExportWriteTimeout(app.groupStatsExportHandler)))
	mux.HandleFunc("/projects/export/csv", app.requireAdmin(withExportWriteTimeout(app.exportProjectsCSVHandler)))
	mux.HandleFunc("/projects/export/xlsx", app.requireAdmin(withExportWriteTimeout(app.exportProjectsXLSXHandler)))
	mux.HandleFunc("/projects/stats", app.requireAdmin(withExportWriteTimeout(app.projectStatsExportHandler)))
	mux.HandleFunc("/employees/export/csv", app.requireAdmin(withExportWriteTimeout(app.exportEmployeesCSVHandler)))
	mux.HandleFunc("/employees/export/xlsx", app.requireAdmin(withExportWriteTimeout(app.exportEmployeesXLSXHandler)))
	mux.HandleFunc("/employees/stats", app.requireAdmin(withExportWriteTimeout(app.employeeStatsExportHandler)))
	mux.HandleFunc("/employees/stats/individual", app.requireAdmin(withExportWriteTimeout(app.individualEmployeeStatsExportHandler)))
	handler := gzipMiddleware(securityHeadersMiddleware(app.maxBytesMiddleware(app.csrfMiddleware(mux))))
	servers := make([]*managedServer, 0, len(cfg.ListenAddrs))
	var aliveCount atomic.Int32
	onStateChange := func() {
		var n int32
		for _, s := range servers {
			if s.IsAlive() {
				n++
			}
		}
		aliveCount.Store(n)
	}
	for _, addr := range cfg.ListenAddrs {
		ms := newManagedServer(addr, handler)
		servers = append(servers, ms)
		ms.Start(ctx, onStateChange)
	}
	var firstAttemptWG sync.WaitGroup
	for _, ms := range servers {
		firstAttemptWG.Add(1)
		go func(m *managedServer) {
			defer firstAttemptWG.Done()
			m.waitFirstAttempt()
		}(ms)
	}
	firstAttemptWG.Wait()
	if aliveCount.Load() == 0 {
		fatalAfterLock("не удалось запустить ни один HTTP-сервер (все адреса из listen_addrs недоступны)")
	}
	log.Printf("Запущено HTTP-серверов: %d из %d", aliveCount.Load(), len(cfg.ListenAddrs))
	log.Printf("База данных: %s", cfg.DBPath)
	if cfg.LogFile != "" {
		log.Printf("Логи пишутся в файл: %s", cfg.LogFile)
	}
	log.Printf("Граница редактирования табеля: %d дн.", cfg.WorkEntriesEditDays)
	if cfg.BackupDir != "" {
		log.Printf("Резервирование БД: dir=%s каждые %d мин (хранить %d последних, sql_dump=%v)",
			cfg.BackupDir, cfg.BackupIntervalMinutes, cfg.BackupKeep, cfg.backupSQLDumpEnabled())
	}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	s := <-sigCh
	log.Printf("получен сигнал %s — завершаемся", s)
	stopBackground()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, ms := range servers {
		if err := ms.Shutdown(shutdownCtx); err != nil {
			log.Printf("ошибка graceful shutdown (%s): %v", ms.addr, err)
		}
	}
	log.Printf("сервер остановлен")
}
