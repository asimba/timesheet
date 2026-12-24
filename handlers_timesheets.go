package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var monthsRU = []string{
	"", "Январь", "Февраль", "Март", "Апрель", "Май", "Июнь",
	"Июль", "Август", "Сентябрь", "Октябрь", "Ноябрь", "Декабрь",
}

type worksMonthData struct {
	projects        []Project
	projectKeywords map[int64]string
	entries         []WorkEntry
	months          []string
	prevMonth       string
	nextMonth       string
	canPrev         bool
	canNext         bool
	month           string
	monthLabel      string
}

func (a *App) loadWorksMonthData(employeeID int64, month string) (*worksMonthData, error) {
	projects, err := listProjects(a.db, "name", "asc", "")
	if err != nil {
		return nil, err
	}
	kw := make(map[int64]string, len(projects))
	for _, p := range projects {
		if p.Keyword != "" {
			kw[p.ID] = p.Keyword
		}
	}
	out := &worksMonthData{
		projects:        projects,
		projectKeywords: kw,
		month:           month,
		monthLabel:      monthLabel(month),
	}
	if employeeID <= 0 {
		return out, nil
	}
	months, err := listWorkEntryMonths(a.db, employeeID)
	if err != nil {
		return nil, err
	}
	out.months = months
	for i := len(months) - 1; i >= 0; i-- {
		if months[i] < month {
			out.prevMonth = months[i]
			out.canPrev = true
			break
		}
	}
	for i := 0; i < len(months); i++ {
		if months[i] > month {
			out.nextMonth = months[i]
			out.canNext = true
			break
		}
	}
	entries, err := listWorkEntriesByMonth(a.db, employeeID, month)
	if err != nil {
		return nil, err
	}
	out.entries = entries
	return out, nil
}

func (a *App) timesheetsHandler(w http.ResponseWriter, r *http.Request) {
	s, ok := sessionFromContext(r)
	if !ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if r.URL.Query().Get("partial") == "works" {
		worksMonth := normalizeWorksMonth(r.URL.Query().Get("works_month"))
		a.writeWorksPartial(w, r, s, worksMonth)
		return
	}
	data := TimesheetsData{
		Username:    s.User,
		Role:        s.Role,
		EmployeeID:  s.EmployeeID,
		AddWorkMode: "end",
		CSRFToken:   a.csrfTokenForTemplate(r),
	}
	worksMonthRaw := strings.TrimSpace(r.URL.Query().Get("works_month"))
	if s.Role == RoleEmployee {
		if s.EmployeeID > 0 {
			if emp, err := getEmployee(a.db, s.EmployeeID); err == nil {
				data.FullName = formatFullName(emp.LastName, emp.FirstName, emp.MiddleName)
				data.GroupName = emp.GroupName
				data.ViewedEmployeeID = emp.ID
				data.ViewedLogin = emp.Login
			} else {
				log.Printf("ошибка чтения сотрудника для /timesheets: %v", err)
			}
		}
		month := a.resolveWorksMonth(data.ViewedEmployeeID, worksMonthRaw)
		a.fillTimesheetsMonthData(&data, s.User, month)
		a.renderTimesheets(w, r, data)
		return
	}
	if s.Role == RoleAdmin {
		idStr := r.URL.Query().Get("employee_id")
		if idStr != "" {
			id, err := strconv.ParseInt(idStr, 10, 64)
			if err != nil || id <= 0 {
				a.auditFail(r, s.User, "view_timesheets", "employee(id="+idStr+")", "invalid_id")
			} else {
				emp, err := getEmployee(a.db, id)
				if err != nil {
					if errors.Is(err, errEmployeeNotFound) {
						a.auditFail(r, s.User, "view_timesheets", targetEmployee(id, ""), "not_found")
					} else {
						log.Printf("ошибка чтения сотрудника для /timesheets: %v", err)
						a.auditFailF(r, s.User, "view_timesheets", targetEmployee(id, ""), "db_error: %v", err)
					}
				} else {
					data.FullName = formatFullName(emp.LastName, emp.FirstName, emp.MiddleName)
					data.GroupName = emp.GroupName
					data.ViewedEmployeeID = emp.ID
					data.ViewedLogin = emp.Login
					a.auditOK(r, s.User, "view_timesheets", targetEmployee(emp.ID, emp.Login))
				}
			}
		}
		month := a.resolveWorksMonth(data.ViewedEmployeeID, worksMonthRaw)
		a.fillTimesheetsMonthData(&data, s.User, month)
		a.renderTimesheets(w, r, data)
		return
	}
	http.Error(w, "Forbidden", http.StatusForbidden)
}

func (a *App) resolveWorksMonth(employeeID int64, raw string) string {
	if raw != "" {
		return normalizeWorksMonth(raw)
	}
	if employeeID > 0 {
		if months, err := listWorkEntryMonths(a.db, employeeID); err == nil && len(months) > 0 {
			return months[len(months)-1]
		}
	}
	return time.Now().Format("2006-01")
}

func normalizeWorksMonth(s string) string {
	if len(s) == 7 && s[4] == '-' {
		y, err1 := strconv.Atoi(s[0:4])
		m, err2 := strconv.Atoi(s[5:7])
		if err1 == nil && err2 == nil && m >= 1 && m <= 12 && y >= 1970 && y <= 9999 {
			return s
		}
	}
	return time.Now().Format("2006-01")
}

func monthParts(month string) (year, mon int, ok bool) {
	if len(month) != 7 || month[4] != '-' {
		return 0, 0, false
	}
	y, err1 := strconv.Atoi(month[0:4])
	m, err2 := strconv.Atoi(month[5:7])
	if err1 != nil || err2 != nil || m < 1 || m > 12 {
		return 0, 0, false
	}
	return y, m, true
}

func monthLabel(month string) string {
	y, m, ok := monthParts(month)
	if !ok {
		return month
	}
	return monthsRU[m] + " " + strconv.Itoa(y)
}

func (a *App) fillTimesheetsMonthData(data *TimesheetsData, actor, month string) {
	data.WorksMonth = month
	data.WorksMonthLabel = monthLabel(month)
	data.WorksCanPrev = false
	data.WorksCanNext = false
	data.WorksPrevMonth = ""
	data.WorksNextMonth = ""
	if data.ViewedEmployeeID <= 0 {
		_ = actor
		return
	}
	md, err := a.loadWorksMonthData(data.ViewedEmployeeID, month)
	if err != nil {
		log.Printf("ошибка загрузки данных табеля за %s: %v", month, err)
		return
	}
	data.Projects = md.projects
	data.ProjectKeywords = md.projectKeywords
	data.WorksPrevMonth = md.prevMonth
	data.WorksNextMonth = md.nextMonth
	data.WorksCanPrev = md.canPrev
	data.WorksCanNext = md.canNext
	data.WorkEntries = md.entries
	_ = actor
}

func (a *App) writeWorksPartial(w http.ResponseWriter, r *http.Request, s Session, worksMonth string) {
	employeeID := s.EmployeeID
	if s.Role == RoleAdmin {
		idStr := strings.TrimSpace(r.URL.Query().Get("employee_id"))
		if idStr != "" {
			id, err := strconv.ParseInt(idStr, 10, 64)
			if err == nil && id > 0 {
				employeeID = id
			}
		}
	}
	if employeeID <= 0 {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	md, err := a.loadWorksMonthData(employeeID, worksMonth)
	if err != nil {
		log.Printf("ошибка загрузки данных табеля: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	type workJSON struct {
		ID              int64  `json:"id"`
		EmployeeID      int64  `json:"employee_id"`
		EmployeeLogin   string `json:"employee_login"`
		ProjectID       int64  `json:"project_id"`
		ProjectName     string `json:"project_name"`
		ProjectCode     string `json:"project_code"`
		ProjectKeyword  string `json:"project_keyword"`
		WorkDate        string `json:"work_date"`
		StartTime       string `json:"start_time"`
		DurationMinutes int64  `json:"duration_minutes"`
		Comment         string `json:"comment"`
	}
	resp := struct {
		Works      []workJSON `json:"works"`
		Month      string     `json:"works_month"`
		MonthLabel string     `json:"works_month_label"`
		PrevMonth  string     `json:"works_prev"`
		NextMonth  string     `json:"works_next"`
		CanPrev    bool       `json:"works_can_prev"`
		CanNext    bool       `json:"works_can_next"`
		EmployeeID int64      `json:"employee_id"`
	}{
		Works:      make([]workJSON, 0, len(md.entries)),
		Month:      worksMonth,
		MonthLabel: md.monthLabel,
		PrevMonth:  md.prevMonth,
		NextMonth:  md.nextMonth,
		CanPrev:    md.canPrev,
		CanNext:    md.canNext,
		EmployeeID: employeeID,
	}
	for _, e := range md.entries {
		resp.Works = append(resp.Works, workJSON{
			ID: e.ID, EmployeeID: e.EmployeeID, EmployeeLogin: e.EmployeeLogin,
			ProjectID: e.ProjectID, ProjectName: e.ProjectName, ProjectCode: e.ProjectCode,
			ProjectKeyword: md.projectKeywords[e.ProjectID],
			WorkDate: e.WorkDate, StartTime: e.StartTime,
			DurationMinutes: e.DurationMinutes, Comment: e.Comment,
		})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		log.Printf("ошибка сериализации записей табеля в JSON: %v", err)
	}
}

func (a *App) addWorkEntryHandler(w http.ResponseWriter, r *http.Request) {
	s, ok := sessionFromContext(r)
	if !ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	employeeID := s.EmployeeID
	if s.Role == RoleAdmin {
		idStr := strings.TrimSpace(r.FormValue("employee_id"))
		id, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil || id <= 0 {
			a.auditFail(r, s.User, "create", "work_entry(employee_id="+idStr+")", "invalid_employee_id")
			a.renderTimesheetsError(w, r, s, 0, "", "Некорректный идентификатор сотрудника")
			return
		}
		employeeID = id
	}
	if employeeID <= 0 {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	workDate := strings.TrimSpace(r.FormValue("work_date"))
	startTime := strings.TrimSpace(r.FormValue("start_time"))
	mode := r.FormValue("mode")
	endTime := strings.TrimSpace(r.FormValue("end_time"))
	durHStr := strings.TrimSpace(r.FormValue("duration_h"))
	durMStr := strings.TrimSpace(r.FormValue("duration_m"))
	projectIDStr := strings.TrimSpace(r.FormValue("project_id"))
	comment := strings.TrimSpace(r.FormValue("comment"))
	if mode != "end" && mode != "duration" {
		mode = "end"
	}
	prefill := func() TimesheetsData {
		data := TimesheetsData{
			Username:         s.User,
			Role:             s.Role,
			EmployeeID:       s.EmployeeID,
			AddWorkDate:      workDate,
			AddWorkStart:     startTime,
			AddWorkEnd:       endTime,
			AddWorkDurationH: durHStr,
			AddWorkDurationM: durMStr,
			AddWorkProjectID: parseOrZero(projectIDStr),
			AddWorkComment:   comment,
			AddWorkMode:      mode,
			CSRFToken:        a.csrfTokenForTemplate(r),
		}
		targetID := employeeID
		if s.Role == RoleEmployee {
			targetID = s.EmployeeID
		}
		if targetID > 0 {
			if emp, err := getEmployee(a.db, targetID); err == nil {
				data.FullName = formatFullName(emp.LastName, emp.FirstName, emp.MiddleName)
				data.GroupName = emp.GroupName
				data.ViewedEmployeeID = emp.ID
				data.ViewedLogin = emp.Login
			}
		}
		month := monthFromWorkDate(workDate)
		if month == "" {
			month = normalizeWorksMonth("")
		}
		a.fillTimesheetsMonthData(&data, s.User, normalizeWorksMonth(month))
		return data
	}
	reRenderWithError := func(msg string) {
		data := prefill()
		data.WorkError = msg
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := a.tmpl.Timesheets.Execute(w, data); err != nil {
			log.Printf("ошибка рендера timesheets: %v", err)
		}
	}
	if workDate == "" {
		a.auditFail(r, s.User, "create", "work_entry", "empty_date")
		reRenderWithError("Укажите дату работ")
		return
	}
	if !isWorkDateAllowed(workDate) {
		a.auditFail(r, s.User, "create", "work_entry", "date_in_future")
		reRenderWithError("Дата работ не может быть позже, чем на один день от текущей")
		return
	}
	if !a.isEditableWorkDate(s.Role, workDate) {
		a.auditFail(r, s.User, "create", "work_entry", "date_too_old")
		reRenderWithError("Дата работ не может быть старше установленного срока (" +
			strconv.Itoa(a.cfg.WorkEntriesEditDays) + " дн.)")
		return
	}
	if startTime == "" {
		a.auditFail(r, s.User, "create", "work_entry", "empty_start_time")
		reRenderWithError("Укажите время начала работ")
		return
	}
	if projectIDStr == "" {
		a.auditFail(r, s.User, "create", "work_entry", "empty_project")
		reRenderWithError("Выберите объект/проект")
		return
	}
	if comment == "" {
		a.auditFail(r, s.User, "create", "work_entry", "empty_comment")
		reRenderWithError("Укажите вид работ")
		return
	}
	if len([]rune(comment)) > 512 {
		a.auditFail(r, s.User, "create", "work_entry", "comment_too_long")
		reRenderWithError("Вид работ не должен превышать 512 символов")
		return
	}
	projectID, err := strconv.ParseInt(projectIDStr, 10, 64)
	if err != nil || projectID <= 0 {
		a.auditFail(r, s.User, "create", "work_entry", "invalid_project_id")
		reRenderWithError("Некорректный объект/проект")
		return
	}
	if _, err := getProject(a.db, projectID); err != nil {
		a.auditFail(r, s.User, "create", "work_entry", "project_not_found")
		reRenderWithError("Выбранный объект/проект не найден")
		return
	}
	if _, err := getEmployee(a.db, employeeID); err != nil {
		a.auditFail(r, s.User, "create", "work_entry", "employee_not_found")
		reRenderWithError("Сотрудник не найден")
		return
	}
	dup, err := workEntryExistsAt(a.db, employeeID, 0, workDate, startTime)
	if err != nil {
		log.Printf("ошибка проверки дубликата записи: %v", err)
		a.auditFailF(r, s.User, "create", "work_entry", "db_error: %v", err)
		reRenderWithError("Не удалось проверить запись")
		return
	}
	if dup {
		a.auditFail(r, s.User, "create",
			"work_entry(employee_id="+strconv.FormatInt(employeeID, 10)+
				", date="+workDate+", start="+startTime+")",
			"duplicate_start_time")
		reRenderWithError("Запись с таким временем начала уже существует")
		return
	}
	prev, next, err := getPrevAndNextWorkEntries(a.db, employeeID, 0, workDate, startTime)
	if err != nil {
		log.Printf("ошибка чтения соседних записей табеля: %v", err)
		a.auditFailF(r, s.User, "create", "work_entry", "db_error: %v", err)
		reRenderWithError("Не удалось проверить соседние записи")
		return
	}
	if prev != nil {
		if workDate < prev.WorkDate ||
			(workDate == prev.WorkDate && startTime < prev.StartTime) {
			a.auditFail(r, s.User, "create",
				"work_entry(employee_id="+strconv.FormatInt(employeeID, 10)+
					", date="+workDate+", start="+startTime+")",
				"before_previous")
			reRenderWithError("Дата и время новой записи не могут быть раньше предыдущей записи (" +
				prev.WorkDate + " " + prev.StartTime + ")")
			return
		}
	}
	if next != nil {
		if workDate > next.WorkDate ||
			(workDate == next.WorkDate && startTime > next.StartTime) {
			a.auditFail(r, s.User, "create",
				"work_entry(employee_id="+strconv.FormatInt(employeeID, 10)+
					", date="+workDate+", start="+startTime+")",
				"after_next")
			reRenderWithError("Дата и время новой записи не могут быть позже следующей записи (" +
				next.WorkDate + " " + next.StartTime + ")")
			return
		}
	}
	durationMinutes, errMsg := computeDurationMinutes(startTime, mode, endTime, durHStr, durMStr)
	if errMsg != "" {
		a.auditFail(r, s.User, "create", "work_entry", "invalid_duration")
		reRenderWithError(errMsg)
		return
	}
	newStartMin, _ := parseHHMM(startTime)
	newEndMin := newStartMin + int(durationMinutes)
	if prev != nil && workDate == prev.WorkDate {
		prevStartMin, ok := parseHHMM(prev.StartTime)
		if ok {
			prevEndMin := prevStartMin + int(prev.DurationMinutes)
			if newStartMin < prevEndMin {
				a.auditFail(r, s.User, "create",
					"work_entry(employee_id="+strconv.FormatInt(employeeID, 10)+
						", date="+workDate+", start="+startTime+")",
					"overlaps_previous")
				reRenderWithError("Новая запись пересекается по времени с предыдущей (" +
					prev.WorkDate + " " + prev.StartTime + ", длительность " +
					strconv.FormatInt(prev.DurationMinutes, 10) + " мин.)")
				return
			}
		}
	}
	if next != nil && workDate == next.WorkDate {
		nextStartMin, ok := parseHHMM(next.StartTime)
		if ok && newEndMin > nextStartMin {
			a.auditFail(r, s.User, "create",
				"work_entry(employee_id="+strconv.FormatInt(employeeID, 10)+
					", date="+workDate+", start="+startTime+")",
				"overlaps_next")
			reRenderWithError("Новая запись пересекается по времени со следующей (" +
				next.WorkDate + " " + next.StartTime + ")")
			return
		}
	}
	entry := WorkEntry{
		EmployeeID:      employeeID,
		ProjectID:       projectID,
		WorkDate:        workDate,
		StartTime:       startTime,
		DurationMinutes: durationMinutes,
		Comment:         comment,
	}
	id, err := addWorkEntry(a.db, entry)
	if err != nil {
		if errors.Is(err, errWorkEntryInvalidRef) {
			a.auditFail(r, s.User, "create", "work_entry", "invalid_ref")
			reRenderWithError("Некорректная ссылка на сотрудника или проект")
			return
		}
		log.Printf("ошибка вставки записи табеля: %v", err)
		a.auditFailF(r, s.User, "create", "work_entry", "db_error: %v", err)
		reRenderWithError("Не удалось сохранить запись")
		return
	}
	a.auditOKWorkEntry(r, s.User, "create", id, employeeID, projectID, workDate, startTime, durationMinutes)
	month := normalizeWorksMonth(monthFromWorkDate(workDate))
	redirect := "/timesheets?works_month=" + month
	if s.Role == RoleAdmin {
		redirect = "/timesheets?employee_id=" + strconv.FormatInt(employeeID, 10) + "&works_month=" + month
	}
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

func (a *App) editWorkEntryHandler(w http.ResponseWriter, r *http.Request) {
	s, ok := sessionFromContext(r)
	if !ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	idStr := strings.TrimSpace(r.FormValue("id"))
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		a.renderTimesheetsError(w, r, s, 0, "", "Некорректный идентификатор записи")
		return
	}
	existing, err := getWorkEntry(a.db, id)
	if err != nil {
		if errors.Is(err, errWorkEntryNotFound) {
			a.renderTimesheetsError(w, r, s, 0, "", "Запись табеля не найдена")
			return
		}
		log.Printf("ошибка чтения записи табеля: %v", err)
		a.renderTimesheetsError(w, r, s, 0, "", "Не удалось сохранить изменения")
		return
	}
	if s.Role == RoleEmployee && existing.EmployeeID != s.EmployeeID {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if !a.isEditableWorkDate(s.Role, existing.WorkDate) {
		a.auditFail(r, s.User, "update", targetWorkEntry(existing), "record_locked")
		a.renderTimesheetsError(w, r, s, existing.EmployeeID, existing.WorkDate, "Запись старше установленного срока нельзя редактировать")
		return
	}
	workDate := strings.TrimSpace(r.FormValue("work_date"))
	startTime := strings.TrimSpace(r.FormValue("start_time"))
	mode := r.FormValue("mode")
	endTime := strings.TrimSpace(r.FormValue("end_time"))
	durHStr := strings.TrimSpace(r.FormValue("duration_h"))
	durMStr := strings.TrimSpace(r.FormValue("duration_m"))
	projectIDStr := strings.TrimSpace(r.FormValue("project_id"))
	comment := strings.TrimSpace(r.FormValue("comment"))
	if mode != "end" && mode != "duration" {
		mode = "end"
	}
	prefillEdit := func() TimesheetsData {
		data := TimesheetsData{
			Username:   s.User,
			Role:       s.Role,
			EmployeeID: s.EmployeeID,
			EditWork: &WorkEntry{
				ID:         id,
				EmployeeID: existing.EmployeeID,
				ProjectID:  parseOrZero(projectIDStr),
				WorkDate:   workDate,
				StartTime:  startTime,
				Comment:    comment,
			},
			EditWorkEnd:       endTime,
			EditWorkDurationH: durHStr,
			EditWorkDurationM: durMStr,
			EditWorkMode:      mode,
			CSRFToken:         a.csrfTokenForTemplate(r),
		}
		targetID := existing.EmployeeID
		if s.Role == RoleEmployee {
			targetID = s.EmployeeID
		}
		if targetID > 0 {
			if emp, err := getEmployee(a.db, targetID); err == nil {
				data.FullName = formatFullName(emp.LastName, emp.FirstName, emp.MiddleName)
				data.GroupName = emp.GroupName
				data.ViewedEmployeeID = emp.ID
				data.ViewedLogin = emp.Login
			}
		}
		month := monthFromWorkDate(workDate)
		if month == "" {
			month = existing.WorkDate[:7]
		}
		a.fillTimesheetsMonthData(&data, s.User, normalizeWorksMonth(month))
		return data
	}
	reRenderWithError := func(msg string) {
		data := prefillEdit()
		data.EditWorkError = msg
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := a.tmpl.Timesheets.Execute(w, data); err != nil {
			log.Printf("ошибка рендера timesheets (edit): %v", err)
		}
	}
	if workDate == "" {
		a.auditFail(r, s.User, "update", "work_entry(id="+idStr+")", "empty_date")
		reRenderWithError("Укажите дату работ")
		return
	}
	if !isWorkDateAllowed(workDate) {
		a.auditFail(r, s.User, "update", "work_entry(id="+idStr+")", "date_in_future")
		reRenderWithError("Дата работ не может быть позже, чем на один день от текущей")
		return
	}
	if !a.isEditableWorkDate(s.Role, workDate) {
		a.auditFail(r, s.User, "update", "work_entry(id="+idStr+")", "new_date_too_old")
		reRenderWithError("Дата работ не может быть старше установленного срока (" +
			strconv.Itoa(a.cfg.WorkEntriesEditDays) + " дн.)")
		return
	}
	if startTime == "" {
		a.auditFail(r, s.User, "update", "work_entry(id="+idStr+")", "empty_start_time")
		reRenderWithError("Укажите время начала работ")
		return
	}
	if projectIDStr == "" {
		a.auditFail(r, s.User, "update", "work_entry(id="+idStr+")", "empty_project")
		reRenderWithError("Выберите объект/проект")
		return
	}
	if comment == "" {
		a.auditFail(r, s.User, "update", "work_entry(id="+idStr+")", "empty_comment")
		reRenderWithError("Укажите вид работ")
		return
	}
	if len([]rune(comment)) > 512 {
		a.auditFail(r, s.User, "update", "work_entry(id="+idStr+")", "comment_too_long")
		reRenderWithError("Вид работ не должен превышать 512 символов")
		return
	}
	projectID, err := strconv.ParseInt(projectIDStr, 10, 64)
	if err != nil || projectID <= 0 {
		a.auditFail(r, s.User, "update", "work_entry(id="+idStr+")", "invalid_project_id")
		reRenderWithError("Некорректный объект/проект")
		return
	}
	if _, err := getProject(a.db, projectID); err != nil {
		a.auditFail(r, s.User, "update", "work_entry(id="+idStr+")", "project_not_found")
		reRenderWithError("Выбранный объект/проект не найден")
		return
	}
	dup, err := workEntryExistsAt(a.db, existing.EmployeeID, id, workDate, startTime)
	if err != nil {
		log.Printf("ошибка проверки дубликата записи: %v", err)
		a.auditFailF(r, s.User, "update", "work_entry(id="+idStr+")", "db_error: %v", err)
		reRenderWithError("Не удалось проверить запись")
		return
	}
	if dup {
		a.auditFail(r, s.User, "update",
			"work_entry(id="+idStr+", employee_id="+strconv.FormatInt(existing.EmployeeID, 10)+
				", date="+workDate+", start="+startTime+")",
			"duplicate_start_time")
		reRenderWithError("Запись с таким временем начала уже существует")
		return
	}
	prev, next, err := getPrevAndNextWorkEntries(a.db, existing.EmployeeID, id, workDate, startTime)
	if err != nil {
		log.Printf("ошибка чтения соседних записей табеля: %v", err)
		a.auditFailF(r, s.User, "update", "work_entry(id="+idStr+")", "db_error: %v", err)
		reRenderWithError("Не удалось проверить соседние записи")
		return
	}
	newKey := workDate + " " + startTime
	if prev != nil {
		prevKey := prev.WorkDate + " " + prev.StartTime
		if newKey <= prevKey {
			a.auditFail(r, s.User, "update", "work_entry(id="+idStr+")", "before_previous")
			reRenderWithError("Дата и время записи должны быть позже предыдущей записи (" +
				prev.WorkDate + " " + prev.StartTime + ")")
			return
		}
	}
	if next != nil {
		nextKey := next.WorkDate + " " + next.StartTime
		if newKey >= nextKey {
			a.auditFail(r, s.User, "update", "work_entry(id="+idStr+")", "after_next")
			reRenderWithError("Дата и время записи должны быть раньше следующей записи (" +
				next.WorkDate + " " + next.StartTime + ")")
			return
		}
	}
	durationMinutes, errMsg := computeDurationMinutes(startTime, mode, endTime, durHStr, durMStr)
	if errMsg != "" {
		a.auditFail(r, s.User, "update", "work_entry(id="+idStr+")", "invalid_duration")
		reRenderWithError(errMsg)
		return
	}
	newStartMin, _ := parseHHMM(startTime)
	newEndMin := newStartMin + int(durationMinutes)
	if prev != nil && workDate == prev.WorkDate {
		prevStartMin, ok := parseHHMM(prev.StartTime)
		if ok {
			prevEndMin := prevStartMin + int(prev.DurationMinutes)
			if newStartMin < prevEndMin {
				a.auditFail(r, s.User, "update", "work_entry(id="+idStr+")", "overlaps_previous")
				reRenderWithError("Запись пересекается по времени с предыдущей (" +
					prev.WorkDate + " " + prev.StartTime + ", длительность " +
					strconv.FormatInt(prev.DurationMinutes, 10) + " мин.)")
				return
			}
		}
	}
	if next != nil && workDate == next.WorkDate {
		nextStartMin, ok := parseHHMM(next.StartTime)
		if ok && newEndMin > nextStartMin {
			a.auditFail(r, s.User, "update", "work_entry(id="+idStr+")", "overlaps_next")
			reRenderWithError("Запись пересекается по времени со следующей (" +
				next.WorkDate + " " + next.StartTime + ")")
			return
		}
	}
	entry := WorkEntry{
		ID:              id,
		EmployeeID:      existing.EmployeeID,
		ProjectID:       projectID,
		WorkDate:        workDate,
		StartTime:       startTime,
		DurationMinutes: durationMinutes,
		Comment:         comment,
	}
	err = updateWorkEntry(a.db, entry)
	if err != nil {
		if errors.Is(err, errWorkEntryInvalidRef) {
			a.auditFail(r, s.User, "update", "work_entry(id="+idStr+")", "invalid_ref")
			reRenderWithError("Некорректная ссылка на проект")
			return
		}
		if errors.Is(err, errWorkEntryNotFound) {
			a.renderTimesheetsError(w, r, s, existing.EmployeeID, existing.WorkDate, "Запись табеля не найдена")
			return
		}
		log.Printf("ошибка обновления записи табеля: %v", err)
		a.auditFailF(r, s.User, "update", "work_entry(id="+idStr+")", "db_error: %v", err)
		reRenderWithError("Не удалось сохранить изменения")
		return
	}
	a.auditOKWorkEntry(r, s.User, "update", id, entry.EmployeeID, projectID, workDate, startTime, durationMinutes)
	month := normalizeWorksMonth(monthFromWorkDate(workDate))
	redirect := "/timesheets?works_month=" + month
	if s.Role == RoleAdmin {
		redirect = "/timesheets?employee_id=" + strconv.FormatInt(entry.EmployeeID, 10) + "&works_month=" + month
	}
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

func (a *App) deleteWorkEntryHandler(w http.ResponseWriter, r *http.Request) {
	s, ok := sessionFromContext(r)
	if !ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	idStr := strings.TrimSpace(r.FormValue("id"))
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		a.renderTimesheetsError(w, r, s, 0, "", "Некорректный идентификатор записи")
		return
	}
	existing, err := getWorkEntry(a.db, id)
	if err != nil {
		if errors.Is(err, errWorkEntryNotFound) {
			a.renderTimesheetsError(w, r, s, 0, "", "Запись табеля не найдена")
			return
		}
		log.Printf("ошибка чтения записи табеля: %v", err)
		a.renderTimesheetsError(w, r, s, 0, "", "Не удалось удалить запись")
		return
	}
	if s.Role == RoleEmployee && existing.EmployeeID != s.EmployeeID {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if !a.isEditableWorkDate(s.Role, existing.WorkDate) {
		a.auditFail(r, s.User, "delete", targetWorkEntry(existing), "record_locked")
		a.renderTimesheetsError(w, r, s, existing.EmployeeID, existing.WorkDate, "Запись старше установленного срока нельзя удалить")
		return
	}
	err = deleteWorkEntry(a.db, id)
	if err != nil {
		if errors.Is(err, errWorkEntryNotFound) {
			a.renderTimesheetsError(w, r, s, existing.EmployeeID, existing.WorkDate, "Запись табеля не найдена")
			return
		}
		log.Printf("ошибка удаления записи табеля: %v", err)
		a.renderTimesheetsError(w, r, s, existing.EmployeeID, existing.WorkDate, "Не удалось удалить запись")
		return
	}
	a.auditOKWorkEntry(r, s.User, "delete", id, existing.EmployeeID, existing.ProjectID, existing.WorkDate, existing.StartTime, existing.DurationMinutes)
	month := normalizeWorksMonth(monthFromWorkDate(existing.WorkDate))
	redirect := "/timesheets?works_month=" + month
	if s.Role == RoleAdmin {
		redirect = "/timesheets?employee_id=" + strconv.FormatInt(existing.EmployeeID, 10) + "&works_month=" + month
	}
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

func (a *App) renderTimesheetsError(w http.ResponseWriter, r *http.Request, s Session, employeeID int64, month, msg string) {
	if employeeID <= 0 {
		employeeID = a.viewedEmployeeIDFromRequest(s, r)
	}
	if month == "" {
		month = normalizeWorksMonth("")
	} else {
		month = normalizeWorksMonth(month)
	}
	data := TimesheetsData{
		Username:   s.User,
		Role:       s.Role,
		EmployeeID: s.EmployeeID,
		CSRFToken:  a.csrfTokenForTemplate(r),
	}
	if employeeID > 0 {
		if emp, err := getEmployee(a.db, employeeID); err == nil {
			data.FullName = formatFullName(emp.LastName, emp.FirstName, emp.MiddleName)
			data.GroupName = emp.GroupName
			data.ViewedEmployeeID = emp.ID
			data.ViewedLogin = emp.Login
		} else {
			log.Printf("renderTimesheetsError: ошибка чтения сотрудника %d: %v", employeeID, err)
		}
	}
	a.fillTimesheetsMonthData(&data, s.User, month)
	data.WorkError = msg
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := a.tmpl.Timesheets.Execute(w, data); err != nil {
		log.Printf("ошибка рендера timesheets: %v", err)
	}
}

func (a *App) viewedEmployeeIDFromRequest(s Session, r *http.Request) int64 {
	if s.Role != RoleAdmin {
		return s.EmployeeID
	}
	if v := strings.TrimSpace(r.FormValue("employee_id")); v != "" {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil && id > 0 {
			return id
		}
	}
	if v := strings.TrimSpace(r.URL.Query().Get("employee_id")); v != "" {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil && id > 0 {
			return id
		}
	}
	return 0
}

func (a *App) renderTimesheets(w http.ResponseWriter, r *http.Request, data TimesheetsData) {
	data.CSRFToken = a.csrfTokenForTemplate(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := a.tmpl.Timesheets.Execute(w, data); err != nil {
		log.Printf("ошибка рендера timesheets: %v", err)
	}
}

func (a *App) isEditableWorkDate(role Role, workDate string) bool {
	if role == RoleAdmin {
		return true
	}
	d, err := time.Parse("2006-01-02", workDate)
	if err != nil {
		return false
	}
	limit := time.Now().AddDate(0, 0, -a.cfg.WorkEntriesEditDays)
	dDate := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.Local)
	limitDate := time.Date(limit.Year(), limit.Month(), limit.Day(), 0, 0, 0, 0, time.Local)
	return !dDate.Before(limitDate)
}

func (a *App) minWorkDate() string {
	return time.Now().AddDate(0, 0, -a.cfg.WorkEntriesEditDays).Format("2006-01-02")
}

func isWorkDateAllowed(workDate string) bool {
	d, err := time.Parse("2006-01-02", workDate)
	if err != nil {
		return false
	}
	limit := time.Now().AddDate(0, 0, 1)
	dDate := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.Local)
	limitDate := time.Date(limit.Year(), limit.Month(), limit.Day(), 0, 0, 0, 0, time.Local)
	return !dDate.After(limitDate)
}

func computeDurationMinutes(startTime, mode, endTime, durHStr, durMStr string) (int64, string) {
	startMin, ok := parseHHMM(startTime)
	if !ok {
		return 0, "Некорректное время начала работ (формат ЧЧ:ММ)"
	}
	var duration int64
	switch mode {
	case "end":
		if endTime == "" {
			return 0, "Укажите время окончания работ"
		}
		endMin, ok := parseHHMM(endTime)
		if !ok {
			return 0, "Некорректное время окончания работ (формат ЧЧ:ММ)"
		}
		if endMin <= startMin {
			return 0, "Время окончания должно быть больше времени начала (перенос на следующие сутки не допускается)"
		}
		duration = int64(endMin - startMin)
	case "duration":
		h, err1 := strconv.ParseInt(durHStr, 10, 64)
		m, err2 := strconv.ParseInt(durMStr, 10, 64)
		if err1 != nil || err2 != nil {
			return 0, "Некорректная длительность"
		}
		if h < 0 || m < 0 || m > 59 {
			return 0, "Некорректная длительность"
		}
		duration = h*60 + m
	default:
		return 0, "Некорректный режим ввода длительности"
	}
	if duration <= 0 {
		return 0, "Длительность работ должна быть больше нуля"
	}
	if duration > 8*60 {
		return 0, "Длительность работ не может превышать 8 часов (480 минут)"
	}
	if int64(startMin)+duration > 24*60 {
		return 0, "Время начала работ плюс длительность не должно переходить через полночь"
	}
	return duration, ""
}

func formatFullName(last, first, middle string) string {
	s := last
	if first != "" {
		if s != "" {
			s += " "
		}
		s += first
	}
	if middle != "" {
		if s != "" {
			s += " "
		}
		s += middle
	}
	return s
}

func targetWorkEntry(w *WorkEntry) string {
	return "work_entry(id=" + strconv.FormatInt(w.ID, 10) +
		", employee_id=" + strconv.FormatInt(w.EmployeeID, 10) +
		", project_id=" + strconv.FormatInt(w.ProjectID, 10) +
		", date=" + w.WorkDate +
		", start=" + w.StartTime +
		", duration_min=" + strconv.FormatInt(w.DurationMinutes, 10) + ")"
}

func workEntryExistsAt(db *sql.DB, employeeID, excludeID int64, workDate, startTime string) (bool, error) {
	var exists int
	err := db.QueryRow(`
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

func getPrevWorkEntry(db *sql.DB, employeeID, excludeID int64, workDate, startTime string) (*WorkEntry, error) {
	var w WorkEntry
	err := db.QueryRow(`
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

func getPrevAndNextWorkEntries(db *sql.DB, employeeID, excludeID int64, workDate, startTime string) (prev, next *WorkEntry, err error) {
	prev, err = getPrevWorkEntry(db, employeeID, excludeID, workDate, startTime)
	if err != nil {
		return nil, nil, err
	}
	var n WorkEntry
	err = db.QueryRow(`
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