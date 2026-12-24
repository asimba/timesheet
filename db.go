package main

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	sqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

type Group struct {
	ID            int64
	Name          string
	EmployeeCount int64
}

type Project struct {
	ID               int64
	Name             string
	Code             string
	Keyword          string
	WorkEntriesCount int64
}

type Employee struct {
	ID               int64
	Login            string
	PasswordHash     string
	LastName         string
	FirstName        string
	MiddleName       string
	GroupID          int64
	GroupName        string
	WorkEntriesCount int64
}

type WorkEntry struct {
	ID                 int64
	EmployeeID         int64
	EmployeeLogin      string
	EmployeeLastName   string
	EmployeeFirstName  string
	EmployeeMiddleName string
	GroupName          string
	ProjectID          int64
	ProjectName        string
	ProjectCode        string
	WorkDate           string
	StartTime          string
	DurationMinutes    int64
	Comment            string
}

var (
	errDuplicateGroup        = errors.New("группа с таким наименованием уже существует")
	errDuplicateLogin        = errors.New("сотрудник с таким логином уже существует")
	errGroupNotFound         = errors.New("выбранный отдел не найден")
	errEmployeeNotFound      = errors.New("сотрудник не найден")
	errGroupHasEmployees     = errors.New("к отделу прикреплены сотрудники")
	errDuplicateProjectCode  = errors.New("проект с таким кодовым обозначением уже существует")
	errProjectNotFound       = errors.New("проект не найден")
	errProjectHasWorkEntries = errors.New("на проект ссылаются записи табеля")
	errWorkEntryInvalidRef   = errors.New("некорректная ссылка на сотрудника или проект")
	errWorkEntryNotFound     = errors.New("запись табеля не найдена")
	errWorkEntryDuplicate    = errors.New("запись с таким временем начала уже существует")
)

const deviceDBTTL = 30 * 24 * time.Hour

func initDB(path string) (*sql.DB, error) {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	_, statErr := os.Stat(path)
	created := os.IsNotExist(statErr)
	dsn := path
	if !strings.Contains(dsn, "?") {
		dsn += "?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
	} else {
		dsn += "&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	var fk int
	if err := db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil {
		db.Close()
		return nil, fmt.Errorf("не удалось проверить PRAGMA foreign_keys: %w", err)
	}
	if fk != 1 {
		db.Close()
		return nil, errors.New("PRAGMA foreign_keys не включена — целостность ссылок не гарантируется")
	}
	if created {
		log.Printf("файл БД не найден, создан новый: %s", path)
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS groups (
			id   INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL COLLATE NOCASE UNIQUE
		)`,
		`CREATE TABLE IF NOT EXISTS projects (
			id      INTEGER PRIMARY KEY AUTOINCREMENT,
			name    TEXT NOT NULL,
			code    TEXT NOT NULL COLLATE NOCASE UNIQUE,
			keyword TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS employees (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			login         TEXT NOT NULL COLLATE NOCASE UNIQUE,
			password_hash TEXT NOT NULL,
			last_name     TEXT NOT NULL,
			first_name    TEXT NOT NULL,
			middle_name   TEXT NOT NULL DEFAULT '',
			group_id      INTEGER NOT NULL REFERENCES groups(id)
		)`,
		`CREATE TABLE IF NOT EXISTS work_entries (
			id               INTEGER PRIMARY KEY AUTOINCREMENT,
			employee_id      INTEGER NOT NULL REFERENCES employees(id),
			project_id       INTEGER NOT NULL REFERENCES projects(id),
			work_date        TEXT    NOT NULL,
			start_time       TEXT    NOT NULL,
			duration_minutes INTEGER NOT NULL CHECK (duration_minutes > 0),
			comment          TEXT    NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_work_entries_employee_date
			ON work_entries(employee_id, work_date)`,
		`CREATE INDEX IF NOT EXISTS idx_work_entries_project_id
			ON work_entries(project_id)`,
		`CREATE TABLE IF NOT EXISTS user_devices (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			user_login  TEXT NOT NULL COLLATE NOCASE,
			device_id   TEXT NOT NULL UNIQUE,
			created_at  TEXT NOT NULL,
			last_seen   TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_user_devices_login ON user_devices(user_login)`,
		`CREATE INDEX IF NOT EXISTS idx_user_devices_last_seen ON user_devices(last_seen)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			db.Close()
			return nil, err
		}
	}
	if err := ensureProjectsKeywordColumn(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := deduplicateWorkEntries(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("дедупликация work_entries: %w", err)
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_work_entries_employee_date_start
		ON work_entries(employee_id, work_date, start_time)`); err != nil {
		db.Close()
		return nil, fmt.Errorf("создание UNIQUE-индекса work_entries: %w", err)
	}
	return db, nil
}

func deduplicateWorkEntries(db *sql.DB) error {
	rows, err := db.Query(`
		SELECT employee_id, work_date, start_time, COUNT(*) AS c, MIN(id) AS keep_id
		FROM work_entries
		GROUP BY employee_id, work_date, start_time
		HAVING c > 1
	`)
	if err != nil {
		return err
	}
	type dupGroup struct {
		employeeID int64
		workDate   string
		startTime  string
		count      int64
		keepID     int64
	}
	var groups []dupGroup
	for rows.Next() {
		var g dupGroup
		if err := rows.Scan(&g.employeeID, &g.workDate, &g.startTime, &g.count, &g.keepID); err != nil {
			rows.Close()
			return err
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(groups) == 0 {
		return nil
	}
	log.Printf("ВНИМАНИЕ: обнаружены дубли work_entries по (employee_id, work_date, start_time): %d групп. "+
		"Выполняется дедупликация: оставляется запись с минимальным id, остальные переносятся в work_entries_duplicates.",
		len(groups))
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS work_entries_duplicates (
		id               INTEGER PRIMARY KEY,
		employee_id      INTEGER NOT NULL,
		project_id       INTEGER NOT NULL,
		work_date        TEXT    NOT NULL,
		start_time       TEXT    NOT NULL,
		duration_minutes INTEGER NOT NULL,
		comment          TEXT    NOT NULL DEFAULT '',
		duplicate_group_keep_id INTEGER NOT NULL,
		archived_at      TEXT    NOT NULL
	)`); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	totalArchived := 0
	for _, g := range groups {
		dupRows, err := tx.Query(`
			SELECT id, employee_id, project_id, work_date, start_time, duration_minutes, comment
			FROM work_entries
			WHERE employee_id = ? AND work_date = ? AND start_time = ? AND id <> ?
			ORDER BY id
		`, g.employeeID, g.workDate, g.startTime, g.keepID)
		if err != nil {
			return err
		}
		type dupRow struct {
			id              int64
			employeeID      int64
			projectID       int64
			workDate        string
			startTime       string
			durationMinutes int64
			comment         string
		}
		var toArchive []dupRow
		for dupRows.Next() {
			var r dupRow
			if err := dupRows.Scan(&r.id, &r.employeeID, &r.projectID, &r.workDate, &r.startTime, &r.durationMinutes, &r.comment); err != nil {
				dupRows.Close()
				return err
			}
			toArchive = append(toArchive, r)
		}
		if err := dupRows.Err(); err != nil {
			dupRows.Close()
			return err
		}
		dupRows.Close()
		for _, r := range toArchive {
			if _, err := tx.Exec(`
				INSERT INTO work_entries_duplicates
					(id, employee_id, project_id, work_date, start_time, duration_minutes, comment, duplicate_group_keep_id, archived_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			`, r.id, r.employeeID, r.projectID, r.workDate, r.startTime, r.durationMinutes, r.comment, g.keepID, now); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM work_entries WHERE id = ?`, r.id); err != nil {
				return err
			}
			totalArchived++
			log.Printf("  дубль work_entry id=%d employee_id=%d date=%s start=%s → архив (оставлен id=%d)",
				r.id, r.employeeID, r.workDate, r.startTime, g.keepID)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	log.Printf("дедупликация work_entries завершена: перенесено в work_entries_duplicates %d записей", totalArchived)
	return nil
}

func ensureProjectsKeywordColumn(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(projects)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	has := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == "keyword" {
			has = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if has {
		return nil
	}
	_, err = db.Exec(`ALTER TABLE projects ADD COLUMN keyword TEXT NOT NULL DEFAULT ''`)
	return err
}

func listGroups(db *sql.DB, dir string) ([]Group, error) {
	order := "ASC"
	if dir == "desc" {
		order = "DESC"
	}
	query := `SELECT g.id, g.name, COALESCE(cnt.c, 0) AS employee_count
		FROM groups g
		LEFT JOIN (SELECT group_id, COUNT(*) AS c FROM employees GROUP BY group_id) cnt
			ON cnt.group_id = g.id
		ORDER BY g.name ` + order
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var groups []Group
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.Name, &g.EmployeeCount); err != nil {
			return nil, err
		}
		groups = append(groups, g)
	}
	return groups, rows.Err()
}

func getGroup(db *sql.DB, id int64) (*Group, error) {
	var g Group
	err := db.QueryRow(`SELECT id, name FROM groups WHERE id = ?`, id).Scan(&g.ID, &g.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errGroupNotFound
	}
	if err != nil {
		return nil, err
	}
	return &g, nil
}

func addGroup(db *sql.DB, name string) (int64, error) {
	res, err := db.Exec(`INSERT INTO groups (name) VALUES (?)`, name)
	if err != nil {
		if isUniqueViolation(err) {
			return 0, errDuplicateGroup
		}
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, nil
}

func updateGroup(db *sql.DB, g Group) error {
	res, err := db.Exec(`UPDATE groups SET name = ? WHERE id = ?`, g.Name, g.ID)
	if err != nil {
		if isUniqueViolation(err) {
			return errDuplicateGroup
		}
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errGroupNotFound
	}
	return nil
}

func deleteGroup(db *sql.DB, id int64) error {
	var cnt int
	err := db.QueryRow(`SELECT COUNT(*) FROM employees WHERE group_id = ?`, id).Scan(&cnt)
	if err != nil {
		return err
	}
	if cnt > 0 {
		return errGroupHasEmployees
	}
	res, err := db.Exec(`DELETE FROM groups WHERE id = ?`, id)
	if err != nil {
		if isForeignKeyViolation(err) {
			return errGroupHasEmployees
		}
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errGroupNotFound
	}
	return nil
}

func groupExists(db *sql.DB, id int64) (bool, error) {
	var exists int
	err := db.QueryRow(`SELECT 1 FROM groups WHERE id = ?`, id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func listProjects(db *sql.DB, sortField, dir, searchQuery string) ([]Project, error) {
	col := "p.name"
	if sortField == "code" {
		col = "p.code"
	}
	order := "ASC"
	if dir == "desc" {
		order = "DESC"
	}
	query := `
		SELECT p.id, p.name, p.code, p.keyword, COALESCE(cnt.c, 0) AS work_entries_count
		FROM projects p
		LEFT JOIN (SELECT project_id, COUNT(*) AS c FROM work_entries GROUP BY project_id) cnt
			ON cnt.project_id = p.id
		ORDER BY ` + col + ` ` + order + `, p.id ASC`
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	searchLower := strings.ToLower(strings.TrimSpace(searchQuery))
	var projects []Project
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ID, &p.Name, &p.Code, &p.Keyword, &p.WorkEntriesCount); err != nil {
			return nil, err
		}
		if searchLower != "" {
			if !strings.Contains(strings.ToLower(p.Name), searchLower) &&
				!strings.Contains(strings.ToLower(p.Code), searchLower) {
				continue
			}
		}
		projects = append(projects, p)
	}
	return projects, rows.Err()
}

func getProject(db *sql.DB, id int64) (*Project, error) {
	var p Project
	err := db.QueryRow(`SELECT id, name, code, keyword FROM projects WHERE id = ?`, id).
		Scan(&p.ID, &p.Name, &p.Code, &p.Keyword)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errProjectNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func addProject(db *sql.DB, p Project) (int64, error) {
	res, err := db.Exec(`INSERT INTO projects (name, code, keyword) VALUES (?, ?, ?)`,
		p.Name, p.Code, p.Keyword)
	if err != nil {
		if isUniqueViolation(err) {
			return 0, errDuplicateProjectCode
		}
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, nil
}

func updateProject(db *sql.DB, p Project) error {
	res, err := db.Exec(`UPDATE projects SET name = ?, code = ?, keyword = ? WHERE id = ?`,
		p.Name, p.Code, p.Keyword, p.ID)
	if err != nil {
		if isUniqueViolation(err) {
			return errDuplicateProjectCode
		}
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errProjectNotFound
	}
	return nil
}

func deleteProject(db *sql.DB, id int64) error {
	var cnt int
	err := db.QueryRow(`SELECT COUNT(*) FROM work_entries WHERE project_id = ?`, id).Scan(&cnt)
	if err != nil {
		return err
	}
	if cnt > 0 {
		return errProjectHasWorkEntries
	}
	res, err := db.Exec(`DELETE FROM projects WHERE id = ?`, id)
	if err != nil {
		if isForeignKeyViolation(err) {
			return errProjectHasWorkEntries
		}
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errProjectNotFound
	}
	return nil
}

func listEmployees(db *sql.DB, sortField, dir string, groupID int64, searchQuery string) ([]Employee, error) {
	col := "e.login"
	switch sortField {
	case "last_name":
		col = "e.last_name"
	case "group_name":
		col = "g.name"
	}
	order := "ASC"
	if dir == "desc" {
		order = "DESC"
	}
	query := `
		SELECT e.id, e.login, e.last_name, e.first_name, e.middle_name, e.group_id, g.name,
		       COALESCE(cnt.c, 0) AS work_entries_count
		FROM employees e
		JOIN groups g ON g.id = e.group_id
		LEFT JOIN (SELECT employee_id, COUNT(*) AS c FROM work_entries GROUP BY employee_id) cnt
			ON cnt.employee_id = e.id
		WHERE (? = 0 OR e.group_id = ?)
		ORDER BY ` + col + ` ` + order + `, e.id ASC`
	rows, err := db.Query(query, groupID, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	searchLower := strings.ToLower(strings.TrimSpace(searchQuery))
	var employees []Employee
	for rows.Next() {
		var e Employee
		if err := rows.Scan(&e.ID, &e.Login, &e.LastName, &e.FirstName, &e.MiddleName, &e.GroupID, &e.GroupName, &e.WorkEntriesCount); err != nil {
			return nil, err
		}
		if searchLower != "" {
			lastName := strings.ToLower(e.LastName)
			firstName := strings.ToLower(e.FirstName)
			middleName := strings.ToLower(e.MiddleName)
			login := strings.ToLower(e.Login)
			if !strings.Contains(lastName, searchLower) &&
				!strings.Contains(firstName, searchLower) &&
				!strings.Contains(middleName, searchLower) &&
				!strings.Contains(login, searchLower) {
				continue
			}
		}
		employees = append(employees, e)
	}
	return employees, rows.Err()
}

func getEmployee(db *sql.DB, id int64) (*Employee, error) {
	var e Employee
	err := db.QueryRow(`
		SELECT e.id, e.login, e.last_name, e.first_name, e.middle_name, e.group_id, g.name
		FROM employees e
		JOIN groups g ON g.id = e.group_id
		WHERE e.id = ?
	`, id).Scan(&e.ID, &e.Login, &e.LastName, &e.FirstName, &e.MiddleName, &e.GroupID, &e.GroupName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errEmployeeNotFound
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func getEmployeeByLogin(db *sql.DB, login string) (*Employee, error) {
	var e Employee
	err := db.QueryRow(`
		SELECT e.id, e.login, e.password_hash, e.last_name, e.first_name, e.middle_name, e.group_id, g.name
		FROM employees e
		JOIN groups g ON g.id = e.group_id
		WHERE e.login = ?
	`, login).Scan(&e.ID, &e.Login, &e.PasswordHash, &e.LastName, &e.FirstName, &e.MiddleName, &e.GroupID, &e.GroupName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errEmployeeNotFound
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func updateEmployee(db *sql.DB, e Employee, password string) error {
	ok, err := groupExists(db, e.GroupID)
	if err != nil {
		return err
	}
	if !ok {
		return errGroupNotFound
	}
	var res sql.Result
	if password != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		res, err = db.Exec(`
			UPDATE employees
			SET last_name = ?, first_name = ?, middle_name = ?, group_id = ?, password_hash = ?
			WHERE id = ?
		`, e.LastName, e.FirstName, e.MiddleName, e.GroupID, string(hash), e.ID)
		if err != nil {
			if isForeignKeyViolation(err) {
				return errGroupNotFound
			}
			return err
		}
	} else {
		res, err = db.Exec(`
			UPDATE employees
			SET last_name = ?, first_name = ?, middle_name = ?, group_id = ?
			WHERE id = ?
		`, e.LastName, e.FirstName, e.MiddleName, e.GroupID, e.ID)
		if err != nil {
			if isForeignKeyViolation(err) {
				return errGroupNotFound
			}
			return err
		}
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errEmployeeNotFound
	}
	return nil
}

func deleteEmployee(db *sql.DB, id int64) (int64, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var exists int
	err = tx.QueryRow(`SELECT 1 FROM employees WHERE id = ?`, id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errEmployeeNotFound
	}
	if err != nil {
		return 0, err
	}
	res, err := tx.Exec(`DELETE FROM work_entries WHERE employee_id = ?`, id)
	if err != nil {
		return 0, err
	}
	deletedEntries, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	res, err = tx.Exec(`DELETE FROM employees WHERE id = ?`, id)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, errEmployeeNotFound
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return deletedEntries, nil
}

func addWorkEntryTx(tx *sql.Tx, e WorkEntry) (int64, error) {
	if canon, ok := normalizeHHMM(e.StartTime); ok {
		e.StartTime = canon
	}
	res, err := tx.Exec(`
		INSERT INTO work_entries (employee_id, project_id, work_date, start_time, duration_minutes, comment)
		VALUES (?, ?, ?, ?, ?, ?)
	`, e.EmployeeID, e.ProjectID, e.WorkDate, e.StartTime, e.DurationMinutes, e.Comment)
	if err != nil {
		if isUniqueViolation(err) {
			return 0, errWorkEntryDuplicate
		}
		if isForeignKeyViolation(err) {
			return 0, errWorkEntryInvalidRef
		}
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return id, nil
}

type workEntryFilter struct {
	employeeID int64
	groupID    int64
	projectID  int64
	month      string
	order      string
}

func listWorkEntries(db *sql.DB, f workEntryFilter) ([]WorkEntry, error) {
	where := make([]string, 0, 4)
	args := make([]any, 0, 4)
	if f.employeeID > 0 {
		where = append(where, "w.employee_id = ?")
		args = append(args, f.employeeID)
	}
	if f.groupID > 0 {
		where = append(where, "e.group_id = ?")
		args = append(args, f.groupID)
	}
	if f.projectID > 0 {
		where = append(where, "w.project_id = ?")
		args = append(args, f.projectID)
	}
	if f.month != "" {
		where = append(where, "substr(w.work_date, 1, 7) = ?")
		args = append(args, f.month)
	}
	order := f.order
	if order == "" {
		order = "w.work_date DESC, w.start_time DESC, w.id DESC"
	}
	query := `
		SELECT w.id, w.employee_id, e.login, e.last_name, e.first_name, e.middle_name, g.name,
		       w.project_id, p.name, p.code,
		       w.work_date, w.start_time, w.duration_minutes, w.comment
		FROM work_entries w
		JOIN employees e ON e.id = w.employee_id
		JOIN groups g ON g.id = e.group_id
		JOIN projects  p ON p.id = w.project_id
	`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY " + order
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []WorkEntry
	for rows.Next() {
		var w WorkEntry
		if err := w.Scan(rows); err != nil {
			return nil, err
		}
		entries = append(entries, w)
	}
	return entries, rows.Err()
}

func listWorkEntriesByEmployee(db *sql.DB, employeeID int64) ([]WorkEntry, error) {
	return listWorkEntries(db, workEntryFilter{employeeID: employeeID})
}

func listWorkEntriesByMonth(db *sql.DB, employeeID int64, month string) ([]WorkEntry, error) {
	return listWorkEntries(db, workEntryFilter{employeeID: employeeID, month: month})
}

func listWorkEntriesByEmployeeAndMonth(db *sql.DB, employeeID int64, month string) ([]WorkEntry, error) {
	return listWorkEntries(db, workEntryFilter{
		employeeID: employeeID,
		month:      month,
		order:      "w.work_date ASC, w.start_time ASC, w.id ASC",
	})
}

func listWorkEntriesByGroup(db *sql.DB, groupID int64) ([]WorkEntry, error) {
	return listWorkEntries(db, workEntryFilter{
		groupID: groupID,
		order:   "w.work_date ASC, w.start_time ASC, w.id ASC",
	})
}

func listWorkEntriesByGroupAndMonth(db *sql.DB, groupID int64, month string) ([]WorkEntry, error) {
	return listWorkEntries(db, workEntryFilter{
		groupID: groupID,
		month:   month,
		order:   "e.last_name ASC, e.first_name ASC, w.work_date ASC",
	})
}

func listWorkEntriesByProject(db *sql.DB, projectID int64) ([]WorkEntry, error) {
	return listWorkEntries(db, workEntryFilter{
		projectID: projectID,
		order:     "g.name ASC, e.last_name ASC, e.first_name ASC, w.work_date ASC",
	})
}

func listWorkEntriesByProjectAndMonth(db *sql.DB, projectID int64, month string) ([]WorkEntry, error) {
	return listWorkEntries(db, workEntryFilter{
		projectID: projectID,
		month:     month,
		order:     "g.name ASC, e.last_name ASC, e.first_name ASC, w.work_date ASC",
	})
}

func listEmployeeWorkMonths(db *sql.DB, employeeID int64) ([]string, error) {
	rows, err := db.Query(`
		SELECT DISTINCT substr(work_date, 1, 7) AS m
		FROM work_entries
		WHERE employee_id = ?
		ORDER BY m
	`, employeeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var months []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return nil, err
		}
		months = append(months, m)
	}
	return months, rows.Err()
}

func listWorkEntryMonths(db *sql.DB, employeeID int64) ([]string, error) {
	return listEmployeeWorkMonths(db, employeeID)
}

func getLastWorkEntry(db *sql.DB, employeeID int64) (*WorkEntry, error) {
	var w WorkEntry
	err := db.QueryRow(`
		SELECT w.id, w.employee_id, e.login, e.last_name, e.first_name, e.middle_name, g.name,
		       w.project_id, p.name, p.code,
		       w.work_date, w.start_time, w.duration_minutes, w.comment
		FROM work_entries w
		JOIN employees e ON e.id = w.employee_id
		JOIN groups g ON g.id = e.group_id
		JOIN projects  p ON p.id = w.project_id
		WHERE w.employee_id = ?
		ORDER BY w.work_date DESC, w.start_time DESC, w.id DESC
		LIMIT 1
	`, employeeID).Scan(&w.ID, &w.EmployeeID, &w.EmployeeLogin,
		&w.EmployeeLastName, &w.EmployeeFirstName, &w.EmployeeMiddleName, &w.GroupName,
		&w.ProjectID, &w.ProjectName, &w.ProjectCode,
		&w.WorkDate, &w.StartTime, &w.DurationMinutes, &w.Comment)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func getLastOtherWorkEntry(db *sql.DB, employeeID, excludeID int64) (*WorkEntry, error) {
	var w WorkEntry
	err := db.QueryRow(`
		SELECT w.id, w.employee_id, e.login, e.last_name, e.first_name, e.middle_name, g.name,
		       w.project_id, p.name, p.code,
		       w.work_date, w.start_time, w.duration_minutes, w.comment
		FROM work_entries w
		JOIN employees e ON e.id = w.employee_id
		JOIN groups g ON g.id = e.group_id
		JOIN projects  p ON p.id = w.project_id
		WHERE w.employee_id = ? AND w.id <> ?
		ORDER BY w.work_date DESC, w.start_time DESC, w.id DESC
		LIMIT 1
	`, employeeID, excludeID).Scan(&w.ID, &w.EmployeeID, &w.EmployeeLogin,
		&w.EmployeeLastName, &w.EmployeeFirstName, &w.EmployeeMiddleName, &w.GroupName,
		&w.ProjectID, &w.ProjectName, &w.ProjectCode,
		&w.WorkDate, &w.StartTime, &w.DurationMinutes, &w.Comment)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func getWorkEntry(db *sql.DB, id int64) (*WorkEntry, error) {
	var w WorkEntry
	err := db.QueryRow(`
		SELECT w.id, w.employee_id, e.login, e.last_name, e.first_name, e.middle_name, g.name,
		       w.project_id, p.name, p.code,
		       w.work_date, w.start_time, w.duration_minutes, w.comment
		FROM work_entries w
		JOIN employees e ON e.id = w.employee_id
		JOIN groups g ON g.id = e.group_id
		JOIN projects  p ON p.id = w.project_id
		WHERE w.id = ?
	`, id).Scan(&w.ID, &w.EmployeeID, &w.EmployeeLogin,
		&w.EmployeeLastName, &w.EmployeeFirstName, &w.EmployeeMiddleName, &w.GroupName,
		&w.ProjectID, &w.ProjectName, &w.ProjectCode,
		&w.WorkDate, &w.StartTime, &w.DurationMinutes, &w.Comment)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errWorkEntryNotFound
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func updateWorkEntryTx(tx *sql.Tx, w WorkEntry) error {
	if canon, ok := normalizeHHMM(w.StartTime); ok {
		w.StartTime = canon
	}
	res, err := tx.Exec(`
		UPDATE work_entries
		SET project_id = ?, work_date = ?, start_time = ?, duration_minutes = ?, comment = ?
		WHERE id = ?
	`, w.ProjectID, w.WorkDate, w.StartTime, w.DurationMinutes, w.Comment, w.ID)
	if err != nil {
		if isUniqueViolation(err) {
			return errWorkEntryDuplicate
		}
		if isForeignKeyViolation(err) {
			return errWorkEntryInvalidRef
		}
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errWorkEntryNotFound
	}
	return nil
}

func deleteWorkEntry(db *sql.DB, id int64) error {
	res, err := db.Exec(`DELETE FROM work_entries WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errWorkEntryNotFound
	}
	return nil
}

func isUniqueViolation(err error) bool {
	var se *sqlite.Error
	if errors.As(err, &se) {
		return se.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE ||
			se.Code() == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY
	}
	return false
}

func isForeignKeyViolation(err error) bool {
	var se *sqlite.Error
	if errors.As(err, &se) {
		return se.Code() == sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY
	}
	return false
}

func workEntryExistsAtTx(tx *sql.Tx, employeeID, excludeID int64, workDate, startTime string) (bool, error) {
	var exists int
	err := tx.QueryRow(`
		SELECT 1 FROM work_entries
		WHERE employee_id = ? AND id <> ? AND work_date = ? AND start_time = ?
		LIMIT 1
	`, employeeID, excludeID, workDate, startTime).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func getPrevWorkEntryTx(tx *sql.Tx, employeeID, excludeID int64, workDate, startTime string) (*WorkEntry, error) {
	var w WorkEntry
	err := tx.QueryRow(`
		SELECT w.id, w.employee_id, e.login, w.project_id, p.name, p.code,
		       w.work_date, w.start_time, w.duration_minutes, w.comment
		FROM work_entries w
		JOIN employees e ON e.id = w.employee_id
		JOIN projects  p ON p.id = w.project_id
		WHERE w.employee_id = ? AND w.id <> ?
		  AND (w.work_date < ? OR (w.work_date = ? AND w.start_time < ?))
		ORDER BY w.work_date DESC, w.start_time DESC, w.id DESC
		LIMIT 1
	`, employeeID, excludeID, workDate, workDate, startTime).Scan(
		&w.ID, &w.EmployeeID, &w.EmployeeLogin, &w.ProjectID,
		&w.ProjectName, &w.ProjectCode, &w.WorkDate, &w.StartTime,
		&w.DurationMinutes, &w.Comment)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

func getPrevAndNextWorkEntriesTx(tx *sql.Tx, employeeID, excludeID int64, workDate, startTime string) (prev, next *WorkEntry, err error) {
	prev, err = getPrevWorkEntryTx(tx, employeeID, excludeID, workDate, startTime)
	if err != nil {
		return nil, nil, err
	}
	var n WorkEntry
	err = tx.QueryRow(`
		SELECT w.id, w.employee_id, e.login, w.project_id, p.name, p.code,
		       w.work_date, w.start_time, w.duration_minutes, w.comment
		FROM work_entries w
		JOIN employees e ON e.id = w.employee_id
		JOIN projects  p ON p.id = w.project_id
		WHERE w.employee_id = ? AND w.id <> ?
		  AND (w.work_date > ? OR (w.work_date = ? AND w.start_time > ?))
		ORDER BY w.work_date ASC, w.start_time ASC, w.id ASC
		LIMIT 1
	`, employeeID, excludeID, workDate, workDate, startTime).Scan(
		&n.ID, &n.EmployeeID, &n.EmployeeLogin, &n.ProjectID,
		&n.ProjectName, &n.ProjectCode, &n.WorkDate, &n.StartTime,
		&n.DurationMinutes, &n.Comment)
	if errors.Is(err, sql.ErrNoRows) {
		return prev, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return prev, &n, nil
}

func listGroupWorkMonths(db *sql.DB, groupID int64) ([]string, error) {
	rows, err := db.Query(`
		SELECT DISTINCT substr(w.work_date, 1, 7) AS m
		FROM work_entries w
		JOIN employees e ON e.id = w.employee_id
		WHERE e.group_id = ?
		ORDER BY m
	`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var months []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return nil, err
		}
		months = append(months, m)
	}
	return months, rows.Err()
}

func (w *WorkEntry) Scan(rows *sql.Rows) error {
	return rows.Scan(&w.ID, &w.EmployeeID, &w.EmployeeLogin,
		&w.EmployeeLastName, &w.EmployeeFirstName, &w.EmployeeMiddleName, &w.GroupName,
		&w.ProjectID, &w.ProjectName, &w.ProjectCode,
		&w.WorkDate, &w.StartTime, &w.DurationMinutes, &w.Comment)
}

func listProjectWorkMonths(db *sql.DB, projectID int64) ([]string, error) {
	rows, err := db.Query(`
		SELECT DISTINCT substr(work_date, 1, 7) AS m
		FROM work_entries
		WHERE project_id = ?
		ORDER BY m
	`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var months []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return nil, err
		}
		months = append(months, m)
	}
	return months, rows.Err()
}

func findUserDevice(db *sql.DB, deviceID string) (string, error) {
	var login string
	cutoff := time.Now().UTC().Add(-deviceDBTTL).Format(time.RFC3339)
	err := db.QueryRow(`
		SELECT user_login FROM user_devices
		WHERE device_id = ? AND last_seen >= ?
	`, deviceID, cutoff).Scan(&login)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return login, nil
}

func rememberUserDevice(db *sql.DB, login, deviceID string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := db.Exec(`
		INSERT INTO user_devices (user_login, device_id, created_at, last_seen)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(device_id) DO UPDATE SET user_login = excluded.user_login, last_seen = excluded.last_seen
	`, login, deviceID, now, now)
	return err
}

func forgetUserDevices(db *sql.DB, login string) error {
	_, err := db.Exec(`DELETE FROM user_devices WHERE user_login = ?`, login)
	return err
}