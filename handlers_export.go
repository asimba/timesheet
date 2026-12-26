package main
import (
	"encoding/csv"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)
func setAttachmentHeaders(w http.ResponseWriter, filename string, contentLength int, contentType string) {
	safe := sanitizeFilename(filename)
	ascii := make([]byte, 0, len(safe))
	for _, r := range safe {
		if r < 0x80 {
			ascii = append(ascii, byte(r))
		} else {
			ascii = append(ascii, '_')
		}
	}
	asciiName := string(ascii)
	if asciiName == "" {
		asciiName = "file"
	}
	encoded := url.PathEscape(safe)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+asciiName+`"; filename*=UTF-8''`+encoded)
	w.Header().Set("Content-Length", strconv.Itoa(contentLength))
	w.Header().Set("Cache-Control", "no-store")
}
func requireGetMethod(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return true
	}
	return false
}
func (a *App) exportTimesheetsHandler(w http.ResponseWriter, r *http.Request, s Session) {
	if requireGetMethod(w,r) {
		return
	}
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
	emp, err := getEmployee(a.db, employeeID)
	if err != nil {
		if errors.Is(err, errEmployeeNotFound) {
			http.Error(w, "Employee not found", http.StatusNotFound)
			return
		}
		log.Printf("экспорт: ошибка чтения сотрудника %d: %v", employeeID, err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	projects, err := listProjects(a.db, "name", "asc", "")
	if err != nil {
		log.Printf("экспорт: ошибка чтения проектов: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	projectKeywords := make(map[int64]string, len(projects))
	for _, p := range projects {
		projectKeywords[p.ID] = p.Keyword
	}
	worksMonth := normalizeWorksMonth(r.URL.Query().Get("works_month"))
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	if scope != "all" {
		scope = "month"
	}
	var (
		xlsxBytes []byte
		filename  string
	)
	if scope == "all" {
		months, err := listWorkEntryMonths(a.db, employeeID)
		if err != nil {
			log.Printf("экспорт: ошибка чтения списка месяцев: %v", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		if len(months) == 0 {
			months = []string{worksMonth}
		}
		allEntries, err := listWorkEntriesByEmployee(a.db, employeeID)
		if err != nil {
			log.Printf("экспорт: ошибка чтения записей: %v", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		byMonth := make(map[string][]WorkEntry)
		for _, e := range allEntries {
			if len(e.WorkDate) >= 7 {
				m := e.WorkDate[:7]
				byMonth[m] = append(byMonth[m], e)
			}
		}
		all := make([]sheetData, 0, len(months))
		for _, m := range months {
			all = append(all, sheetData{month: m, entries: byMonth[m]})
		}
		xlsxBytes, err = buildTimesheetXLSXAll(emp, all, projectKeywords)
		if err != nil {
			log.Printf("экспорт: ошибка сборки xlsx (все месяцы): %v", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		filename = "timesheet_" + emp.Login + "_all.xlsx"
	} else {
		entries, err := listWorkEntriesByMonth(a.db, employeeID, worksMonth)
		if err != nil {
			log.Printf("экспорт: ошибка чтения записей табеля: %v", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		xlsxBytes, err = buildTimesheetXLSX(emp, worksMonth, entries, projectKeywords)
		if err != nil {
			log.Printf("экспорт: ошибка сборки xlsx: %v", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		filename = "timesheet_" + emp.Login + "_" + worksMonth + ".xlsx"
	}
	setAttachmentHeaders(w, filename, len(xlsxBytes), "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	if _, err := w.Write(xlsxBytes); err != nil {
		log.Printf("экспорт: ошибка записи ответа: %v", err)
	}
	a.auditOK(r, s.User, "export_timesheets",
		targetEmployee(emp.ID, emp.Login)+" scope="+scope+" month="+worksMonth)
}
func (a *App) groupStatsExportHandler(w http.ResponseWriter, r *http.Request, s Session) {
	if requireGetMethod(w,r) {
		return
	}
	idStr := strings.TrimSpace(r.URL.Query().Get("group_id"))
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid group_id", http.StatusBadRequest)
		return
	}
	group, err := getGroup(a.db, id)
	if err != nil {
		if errors.Is(err, errGroupNotFound) {
			http.Error(w, "Group not found", http.StatusNotFound)
			return
		}
		log.Printf("экспорт статистики отдела: ошибка чтения отдела %d: %v", id, err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	worksMonth := normalizeWorksMonth(r.URL.Query().Get("works_month"))
	months, err := listGroupWorkMonths(a.db, id)
	if err != nil {
		log.Printf("экспорт статистики отдела: ошибка чтения списка месяцев: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	if len(months) == 0 {
		months = []string{worksMonth}
	}
	var targetMonths []string
	if scope == "all" {
		targetMonths = months
	} else {
		targetMonths = []string{worksMonth}
	}
	sheets := make([]sheetData, 0, len(targetMonths))
	if scope == "all" {
		allEntries, err := listWorkEntriesByGroup(a.db, id)
		if err != nil {
			log.Printf("экспорт статистики отдела: ошибка чтения записей: %v", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		byMonth := make(map[string][]WorkEntry)
		for _, e := range allEntries {
			if len(e.WorkDate) >= 7 {
				m := e.WorkDate[:7]
				byMonth[m] = append(byMonth[m], e)
			}
		}
		for _, m := range targetMonths {
			sheets = append(sheets, sheetData{month: m, entries: byMonth[m]})
		}
	} else {
		entries, err := listWorkEntriesByGroupAndMonth(a.db, id, worksMonth)
		if err != nil {
			log.Printf("экспорт статистики отдела: ошибка чтения записей за %s: %v", worksMonth, err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		sheets = append(sheets, sheetData{month: worksMonth, entries: entries})
	}
	xlsxBytes, err := buildGroupStatsXLSX(group, sheets)
	if err != nil {
		log.Printf("экспорт статистики отдела: ошибка сборки xlsx: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	suffix := "all"
	if scope != "all" {
		suffix = worksMonth
	}
	filename := "group_stats_" + group.Name + "_" + suffix + ".xlsx"
	setAttachmentHeaders(w, filename, len(xlsxBytes), "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	if _, err := w.Write(xlsxBytes); err != nil {
		log.Printf("экспорт статистики отдела: ошибка записи ответа: %v", err)
	}
	a.auditOK(r, s.User, "export_group_stats", targetGroup(group.ID, group.Name)+" scope="+scope)
}
func (a *App) employeeStatsExportHandler(w http.ResponseWriter, r *http.Request, s Session) {
	if requireGetMethod(w,r) {
		return
	}
	idStr := strings.TrimSpace(r.URL.Query().Get("group_id"))
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid group_id", http.StatusBadRequest)
		return
	}
	group, err := getGroup(a.db, id)
	if err != nil {
		if errors.Is(err, errGroupNotFound) {
			http.Error(w, "Group not found", http.StatusNotFound)
			return
		}
		log.Printf("экспорт статистики сотрудников: ошибка чтения отдела %d: %v", id, err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	worksMonth := normalizeWorksMonth(r.URL.Query().Get("works_month"))
	months, err := listGroupWorkMonths(a.db, id)
	if err != nil {
		log.Printf("экспорт статистики сотрудников: ошибка чтения списка месяцев: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	if len(months) == 0 {
		months = []string{worksMonth}
	}
	var targetMonths []string
	if scope == "all" {
		targetMonths = months
	} else {
		targetMonths = []string{worksMonth}
	}
	sheets := make([]sheetData, 0, len(targetMonths))
	if scope == "all" {
		allEntries, err := listWorkEntriesByGroup(a.db, id)
		if err != nil {
			log.Printf("экспорт статистики сотрудников: ошибка чтения записей: %v", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		byMonth := make(map[string][]WorkEntry)
		for _, e := range allEntries {
			if len(e.WorkDate) >= 7 {
				m := e.WorkDate[:7]
				byMonth[m] = append(byMonth[m], e)
			}
		}
		for _, m := range targetMonths {
			sheets = append(sheets, sheetData{month: m, entries: byMonth[m]})
		}
	} else {
		entries, err := listWorkEntriesByGroupAndMonth(a.db, id, worksMonth)
		if err != nil {
			log.Printf("экспорт статистики сотрудников: ошибка чтения записей за %s: %v", worksMonth, err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		sheets = append(sheets, sheetData{month: worksMonth, entries: entries})
	}
	xlsxBytes, err := buildEmployeeStatsXLSX(group.Name, sheets)
	if err != nil {
		log.Printf("экспорт статистики сотрудников: ошибка сборки xlsx: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	suffix := "all"
	if scope != "all" {
		suffix = worksMonth
	}
	filename := "employees_stats_" + group.Name + "_" + suffix + ".xlsx"
	setAttachmentHeaders(w, filename, len(xlsxBytes), "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	if _, err := w.Write(xlsxBytes); err != nil {
		log.Printf("экспорт статистики сотрудников: ошибка записи ответа: %v", err)
	}
	a.auditOK(r, s.User, "export_employee_stats", targetGroup(group.ID, group.Name)+" scope="+scope)
}
func (a *App) projectStatsExportHandler(w http.ResponseWriter, r *http.Request, s Session) {
	if requireGetMethod(w,r) {
		return
	}
	idStr := strings.TrimSpace(r.URL.Query().Get("project_id"))
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid project_id", http.StatusBadRequest)
		return
	}
	project, err := getProject(a.db, id)
	if err != nil {
		if errors.Is(err, errProjectNotFound) {
			http.Error(w, "Project not found", http.StatusNotFound)
			return
		}
		log.Printf("экспорт статистики проекта: ошибка чтения проекта %d: %v", id, err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	worksMonth := normalizeWorksMonth(r.URL.Query().Get("works_month"))
	months, err := listProjectWorkMonths(a.db, id)
	if err != nil {
		log.Printf("экспорт статистики проекта: ошибка чтения списка месяцев: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	if len(months) == 0 {
		months = []string{worksMonth}
	}
	var targetMonths []string
	if scope == "all" {
		targetMonths = months
	} else {
		targetMonths = []string{worksMonth}
	}
	sheets := make([]sheetData, 0, len(targetMonths))
	if scope == "all" {
		allEntries, err := listWorkEntriesByProject(a.db, id)
		if err != nil {
			log.Printf("экспорт статистики проекта: ошибка чтения записей: %v", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		byMonth := make(map[string][]WorkEntry)
		for _, e := range allEntries {
			if len(e.WorkDate) >= 7 {
				m := e.WorkDate[:7]
				byMonth[m] = append(byMonth[m], e)
			}
		}
		for _, m := range targetMonths {
			sheets = append(sheets, sheetData{month: m, entries: byMonth[m]})
		}
	} else {
		entries, err := listWorkEntriesByProjectAndMonth(a.db, id, worksMonth)
		if err != nil {
			log.Printf("экспорт статистики проекта: ошибка чтения записей за %s: %v", worksMonth, err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		sheets = append(sheets, sheetData{month: worksMonth, entries: entries})
	}
	xlsxBytes, err := buildProjectStatsXLSX(project, sheets)
	if err != nil {
		log.Printf("экспорт статистики проекта: ошибка сборки xlsx: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	suffix := "all"
	if scope != "all" {
		suffix = worksMonth
	}
	code := project.Code
	if code == "" {
		code = "project"
	}
	filename := "project_stats_" + code + "_" + suffix + ".xlsx"
	setAttachmentHeaders(w, filename, len(xlsxBytes), "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	if _, err := w.Write(xlsxBytes); err != nil {
		log.Printf("экспорт статистики проекта: ошибка записи ответа: %v", err)
	}
	a.auditOK(r, s.User, "export_project_stats", targetProject(project.ID, project.Name, project.Code)+" scope="+scope)
}
func buildSheetXML(emp *Employee, worksMonth string, entries []WorkEntry, projectKeywords map[int64]string) string {
	projectLabel := func(e WorkEntry) string {
		code := e.ProjectCode
		kw := projectKeywords[e.ProjectID]
		if kw != "" {
			return code + " (" + kw + ")"
		}
		return code
	}
	maxB := len([]rune("Дата"))
	maxC := len([]rune("Начало"))
	maxD := len([]rune("Окончание"))
	maxF := len([]rune("Объект/проект"))
	for _, e := range entries {
		if n := len([]rune(e.WorkDate)); n > maxB {
			maxB = n
		}
		if n := len([]rune(e.StartTime)); n > maxC {
			maxC = n
		}
		end := endTimeStr(e.StartTime, e.DurationMinutes)
		if n := len([]rune(end)); n > maxD {
			maxD = n
		}
		if n := len([]rune(projectLabel(e))); n > maxF {
			maxF = n
		}
	}
	var b strings.Builder
	b.WriteString(headerXML)
	b.WriteString(`<col min="1" max="1" width="8.43" customWidth="0" bestFit="1"/>`)
	fmt.Fprintf(&b, `<col min="2" max="2" width="%.2f" customWidth="1"/>`, colWidthFromMaxLen(maxB))
	fmt.Fprintf(&b, `<col min="3" max="3" width="%.2f" customWidth="1"/>`, colWidthFromMaxLen(maxC))
	fmt.Fprintf(&b, `<col min="4" max="4" width="%.2f" customWidth="1"/>`, colWidthFromMaxLen(maxD))
	fmt.Fprintf(&b, `<col min="5" max="5" width="%.2f" customWidth="1"/>`,
		colWidthFromMaxLen(len([]rune("Длительность"))))
	fmt.Fprintf(&b, `<col min="6" max="6" width="%.2f" customWidth="1"/>`, colWidthFromMaxLen(maxF))
	b.WriteString(`<col min="7" max="7" width="40" customWidth="1"/></cols><sheetData>`)
	fmt.Fprintf(&b, `<row r="1">`)
	fmt.Fprintf(&b, `<c r="A1" t="inlineStr" s="6"><is><t xml:space="preserve">%s</t></is></c>`,
		xmlEscape("Сотрудник"))
	fmt.Fprintf(&b, `<c r="C1" t="inlineStr" s="0"><is><t xml:space="preserve">%s</t></is></c>`,
		xmlEscape(formatFullName(emp.LastName, emp.FirstName, emp.MiddleName)))
	b.WriteString(`</row>`)
	fmt.Fprintf(&b, `<row r="2">`)
	fmt.Fprintf(&b, `<c r="A2" t="inlineStr" s="6"><is><t xml:space="preserve">%s</t></is></c>`,
		xmlEscape("Отдел"))
	fmt.Fprintf(&b, `<c r="C2" t="inlineStr" s="0"><is><t xml:space="preserve">%s</t></is></c>`,
			xmlEscape(emp.GroupName))
	b.WriteString(`</row>`)
	fmt.Fprintf(&b, `<row r="3">`)
	fmt.Fprintf(&b, `<c r="A3" t="inlineStr" s="6"><is><t xml:space="preserve">%s</t></is></c>`,
		xmlEscape("Месяц"))
	fmt.Fprintf(&b, `<c r="C3" t="inlineStr" s="0"><is><t xml:space="preserve">%s</t></is></c>`,
		xmlEscape(worksMonth+" ("+monthLabel(worksMonth)+")"))
	b.WriteString(`</row>`)
	headerCells := []cell{
		{v: "№"},
		{v: "Дата"},
		{v: "Начало"},
		{v: "Окончание"},
		{v: "Длительность\n(ЧЧ:ММ)", style: 9, hasStyle: true},
		{v: "Объект/проект"},
		{v: "Вид работ"},
	}
	writeRow(&b, 5, headerCells, 3, true)
	var groups []dateGroup
	rowNum := 6
	for idx, e := range entries {
		start := e.StartTime
		end := endTimeStr(start, e.DurationMinutes)
		durValue := float64(e.DurationMinutes) / 1440.0
		dateCellValue := e.WorkDate
		if idx > 0 && entries[idx-1].WorkDate == e.WorkDate {
			dateCellValue = ""
		}
		cells := []cell{
			{v: strconv.Itoa(idx + 1), style: 11, hasStyle: true},
			{v: dateCellValue},
			{v: start},
			{v: end},
			{style: 10, hasStyle: true, numeric: &durValue},
			{v: projectLabel(e), style: 8, hasStyle: true},
			{v: e.Comment, style: 8, hasStyle: true},
		}
		writeRow(&b, rowNum, cells, 2, true)
		if idx == 0 || entries[idx-1].WorkDate != e.WorkDate {
			groups = append(groups, dateGroup{start: rowNum, end: rowNum})
		} else {
			groups[len(groups)-1].end = rowNum
		}
		rowNum++
	}
	totalRow := rowNum
	total := int64(0)
	for _, e := range entries {
		total += e.DurationMinutes
	}
	fmt.Fprintf(&b, `<row r="%d">`, totalRow)
	fmt.Fprintf(&b, `<c r="A%d" t="inlineStr" s="3"><is><t xml:space="preserve">%s</t></is></c>`,
		totalRow, xmlEscape("Общая длительность работ (ЧЧ:ММ)"))
	fmt.Fprintf(&b, `<c r="B%d" s="3"/>`, totalRow)
	fmt.Fprintf(&b, `<c r="C%d" s="3"/>`, totalRow)
	fmt.Fprintf(&b, `<c r="D%d" s="3"/>`, totalRow)
	if len(entries) > 0 {
		firstDataRow := 6
		lastDataRow := totalRow - 1
		cachedValue := float64(total) / 1440.0
		fmt.Fprintf(&b, `<c r="E%d" s="10"><f>SUM(E%d:E%d)</f><v>%s</v></c>`,
			totalRow, firstDataRow, lastDataRow,
			strconv.FormatFloat(cachedValue, 'f', -1, 64))
	} else {
		fmt.Fprintf(&b, `<c r="E%d" s="10"><v>0</v></c>`, totalRow)
	}
	b.WriteString(`</row>`)
	shiftRow := totalRow + 1
	fmt.Fprintf(&b, `<row r="%d">`, shiftRow)
	fmt.Fprintf(&b, `<c r="A%d" t="inlineStr" s="3"><is><t xml:space="preserve">%s</t></is></c>`,
		shiftRow, xmlEscape("Общая длительность работ (раб.дн.)"))
	fmt.Fprintf(&b, `<c r="B%d" s="3"/>`, shiftRow)
	fmt.Fprintf(&b, `<c r="C%d" s="3"/>`, shiftRow)
	fmt.Fprintf(&b, `<c r="D%d" s="3"/>`, shiftRow)
	if len(entries) > 0 {
		cachedShifts := float64(total) / 480.0
		fmt.Fprintf(&b, `<c r="E%d" s="12"><f>E%d*1440/480</f><v>%s</v></c>`,
			shiftRow, totalRow,
			strconv.FormatFloat(cachedShifts, 'f', -1, 64))
	} else {
		fmt.Fprintf(&b, `<c r="E%d" s="12"><v>0</v></c>`, shiftRow)
	}
	b.WriteString(`</row></sheetData>`)
	dateMergesCount := 0
	for _, g := range groups {
		if g.end > g.start {
			dateMergesCount++
		}
	}
	totalMerges := 6 + 2 + dateMergesCount
	fmt.Fprintf(&b, `<mergeCells count="%d">`, totalMerges)
	b.WriteString(`<mergeCell ref="A1:B1"/><mergeCell ref="C1:F1"/><mergeCell ref="A2:B2"/><mergeCell ref="C2:F2"/><mergeCell ref="A3:B3"/><mergeCell ref="C3:F3"/>`)
	for _, g := range groups {
		if g.end > g.start {
			fmt.Fprintf(&b, `<mergeCell ref="B%d:B%d"/>`, g.start, g.end)
		}
	}
	fmt.Fprintf(&b, `<mergeCell ref="A%d:D%d"/>`, totalRow, totalRow)
	fmt.Fprintf(&b, `<mergeCell ref="A%d:D%d"/>`, shiftRow, shiftRow)
	b.WriteString(`</mergeCells></worksheet>`)
	return b.String()
}
func buildGroupStatsSheetXML(group *Group, worksMonth string, entries []WorkEntry) string {
	var b strings.Builder
	b.WriteString(headerXML)
	b.WriteString(`<col min="1" max="1" width="8" customWidth="1"/>`+
		`<col min="2" max="2" width="60" customWidth="1"/>`+
		`<col min="3" max="3" width="22" customWidth="1"/>`+
		`<col min="4" max="4" width="25" customWidth="1"/>`+
		`<col min="5" max="5" width="50" customWidth="1"/>`+
		`</cols><sheetData>`)
	fmt.Fprintf(&b, `<row r="1" ht="20" customHeight="1">`)
	fmt.Fprintf(&b, `<c r="A1" t="inlineStr" s="13"><is><t xml:space="preserve">%s</t></is></c>`,
		xmlEscape("Количество времени затраченного на объекты"))
	b.WriteString(`</row>`)
	fmt.Fprintf(&b, `<row r="2">`)
	fmt.Fprintf(&b, `<c r="A2" t="inlineStr" s="6"><is><t xml:space="preserve">%s</t></is></c>`, xmlEscape("Отдел"))
	fmt.Fprintf(&b, `<c r="B2" t="inlineStr" s="0"><is><t xml:space="preserve">%s</t></is></c>`, xmlEscape(group.Name))
	b.WriteString(`</row>`)
	fmt.Fprintf(&b, `<row r="3">`)
	fmt.Fprintf(&b, `<c r="A3" t="inlineStr" s="6"><is><t xml:space="preserve">%s</t></is></c>`, xmlEscape("Месяц"))
	fmt.Fprintf(&b, `<c r="B3" t="inlineStr" s="0"><is><t xml:space="preserve">%s</t></is></c>`,
		xmlEscape(worksMonth+" ("+monthLabel(worksMonth)+")"))
	b.WriteString(`</row>`)
	headerCells := []cell{
		{v: "№", style: 3, hasStyle: true},
		{v: "Объект/проект\n(Кодовое обозначение/шифр)", style: 9, hasStyle: true},
		{v: "Общая длительность\nработ\n(ЧЧ:ММ)", style: 9, hasStyle: true},
		{v: "Общая длительность работ\n(раб.дн.)", style: 9, hasStyle: true},
		{v: "Задействованные\nсотрудники", style: 9, hasStyle: true},
	}
	writeRow(&b, 5, headerCells, 3, true)
	agg := make(map[string]*rowData)
	var keys []string
	for _, e := range entries {
		key := e.ProjectName + "|" + e.ProjectCode
		if _, ok := agg[key]; !ok {
			agg[key] = &rowData{
				projectName: e.ProjectName,
				projectCode: e.ProjectCode,
				empSeen:     make(map[string]bool),
				empDuration: make(map[string]int64),
			}
			keys = append(keys, key)
		}
		agg[key].duration += e.DurationMinutes
		empName := formatFullName(e.EmployeeLastName, e.EmployeeFirstName, e.EmployeeMiddleName)
		if empName == "" {
			empName = e.EmployeeLogin
		}
		if empName != "" {
			agg[key].empDuration[empName] += e.DurationMinutes
			if !agg[key].empSeen[empName] {
				agg[key].empSeen[empName] = true
				agg[key].employees = append(agg[key].employees, empName)
			}
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		pi, pj := agg[keys[i]], agg[keys[j]]
		if pi.projectName != pj.projectName {
			return pi.projectName < pj.projectName
		}
		return pi.projectCode < pj.projectCode
	})
	rowNum := 6
	idx := 1
	for _, k := range keys {
		rd := agg[k]
		fmt.Fprintf(&b, `<row r="%d">`, rowNum)
		fmt.Fprintf(&b, `<c r="A%d" t="inlineStr" s="11"><is><t>%d</t></is></c>`, rowNum, idx)
		projText := rd.projectName
		if rd.projectCode != "" {
			projText += " (" + rd.projectCode + ")"
		}
		fmt.Fprintf(&b, `<c r="B%d" t="inlineStr" s="8"><is><t xml:space="preserve">%s</t></is></c>`, rowNum, xmlEscape(projText))
		durVal := float64(rd.duration) / 1440.0
		fmt.Fprintf(&b, `<c r="C%d" s="10"><v>%s</v></c>`, rowNum, strconv.FormatFloat(durVal, 'f', -1, 64))
		shifts := float64(rd.duration) / 480.0
		fmt.Fprintf(&b, `<c r="D%d" s="12"><f>C%d*1440/480</f><v>%s</v></c>`, rowNum, rowNum, strconv.FormatFloat(shifts, 'f', -1, 64))
		sort.SliceStable(rd.employees, func(i, j int) bool {
		    di, dj := rd.empDuration[rd.employees[i]], rd.empDuration[rd.employees[j]]
		    if di != dj {
		        return di > dj
		    }
		    return rd.employees[i] < rd.employees[j]
		})
		empList := make([]string, 0, len(rd.employees))
		for _, name := range rd.employees {
		    days := float64(rd.empDuration[name]) / 480.0
		    empList = append(empList, fmt.Sprintf("%s (%.2f раб.дн.)", name, days))
		}
		fmt.Fprintf(&b, `<c r="E%d" t="inlineStr" s="14"><is><t xml:space="preserve">%s</t></is></c>`,
			rowNum, xmlEscape(strings.Join(empList, ",\n")))
		b.WriteString(`</row>`)
		rowNum++
		idx++
	}
	totalRow := rowNum
	totalDuration := int64(0)
	for _, k := range keys {
		totalDuration += agg[k].duration
	}
	fmt.Fprintf(&b, `<row r="%d">`, totalRow)
	fmt.Fprintf(&b, `<c r="A%d" t="inlineStr" s="3"><is><t xml:space="preserve">%s</t></is></c>`,
		totalRow, xmlEscape("Общая длительность работ"))
	fmt.Fprintf(&b, `<c r="B%d" s="3"/>`, totalRow)
	totalDurVal := float64(totalDuration) / 1440.0
	if len(entries) > 0 {
		fmt.Fprintf(&b, `<c r="C%d" s="10"><f>SUM(C6:C%d)</f><v>%s</v></c>`,
			totalRow, totalRow-1, strconv.FormatFloat(totalDurVal, 'f', -1, 64))
	} else {
		fmt.Fprintf(&b, `<c r="C%d" s="10"><v>0</v></c>`, totalRow)
	}
	totalShiftVal := float64(totalDuration) / 480.0
	if len(entries) > 0 {
		fmt.Fprintf(&b, `<c r="D%d" s="12"><f>C%d*1440/480</f><v>%s</v></c>`,
			totalRow, totalRow, strconv.FormatFloat(totalShiftVal, 'f', -1, 64))
	} else {
		fmt.Fprintf(&b, `<c r="D%d" s="12"><v>0</v></c>`, totalRow)
	}
	fmt.Fprintf(&b, `<c r="E%d" s="0"/>`, totalRow)
	b.WriteString(`</row></sheetData><mergeCells count="2"><mergeCell ref="A1:E1"/>`)
	fmt.Fprintf(&b, `<mergeCell ref="A%d:B%d"/>`, totalRow, totalRow)
	b.WriteString(`</mergeCells></worksheet>`)
	return b.String()
}
func buildEmployeeStatsSheetXML(groupName, worksMonth string, entries []WorkEntry) string {
	var b strings.Builder
	b.WriteString(headerXML)
	b.WriteString(`<col min="1" max="1" width="8" customWidth="1"/>`+
		`<col min="2" max="2" width="40" customWidth="1"/>`+
		`<col min="3" max="3" width="22" customWidth="1"/>`+
		`<col min="4" max="4" width="25" customWidth="1"/>`+
		`</cols><sheetData>`)
	fmt.Fprintf(&b, `<row r="1" ht="20" customHeight="1">`)
	fmt.Fprintf(&b, `<c r="A1" t="inlineStr" s="13"><is><t xml:space="preserve">%s</t></is></c>`,
		xmlEscape("Количество времени затраченного сотрудниками"))
	b.WriteString(`</row>`)
	fmt.Fprintf(&b, `<row r="2">`)
	fmt.Fprintf(&b, `<c r="A2" t="inlineStr" s="6"><is><t xml:space="preserve">%s</t></is></c>`, xmlEscape("Отдел"))
	fmt.Fprintf(&b, `<c r="B2" t="inlineStr" s="0"><is><t xml:space="preserve">%s</t></is></c>`, xmlEscape(groupName))
	fmt.Fprintf(&b, `<c r="C2" s="0"/>`)
	b.WriteString(`</row>`)
	fmt.Fprintf(&b, `<row r="3">`)
	fmt.Fprintf(&b, `<c r="A3" t="inlineStr" s="6"><is><t xml:space="preserve">%s</t></is></c>`, xmlEscape("Месяц"))
	fmt.Fprintf(&b, `<c r="B3" t="inlineStr" s="0"><is><t xml:space="preserve">%s</t></is></c>`,
		xmlEscape(worksMonth+" ("+monthLabel(worksMonth)+")"))
	fmt.Fprintf(&b, `<c r="C3" s="0"/>`)
	b.WriteString(`</row>`)
	headerCells := []cell{
		{v: "№", style: 3, hasStyle: true},
		{v: "Сотрудник", style: 9, hasStyle: true},
		{v: "Общая длительность\nработ\n(ЧЧ:ММ)", style: 9, hasStyle: true},
		{v: "Общая длительность работ\n(раб.дн.)", style: 9, hasStyle: true},
	}
	writeRow(&b, 5, headerCells, 3, true)
	agg := make(map[string]*rowData)
	var keys []string
	for _, e := range entries {
		empName := formatFullName(e.EmployeeLastName, e.EmployeeFirstName, e.EmployeeMiddleName)
		if empName == "" {
			empName = e.EmployeeLogin
		}
		if _, ok := agg[empName]; !ok {
			agg[empName] = &rowData{empName: empName}
			keys = append(keys, empName)
		}
		agg[empName].duration += e.DurationMinutes
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	rowNum := 6
	idx := 1
	for _, k := range keys {
		rd := agg[k]
		fmt.Fprintf(&b, `<row r="%d">`, rowNum)
		fmt.Fprintf(&b, `<c r="A%d" t="inlineStr" s="11"><is><t>%d</t></is></c>`, rowNum, idx)
		fmt.Fprintf(&b, `<c r="B%d" t="inlineStr" s="8"><is><t xml:space="preserve">%s</t></is></c>`, rowNum, xmlEscape(rd.empName))
		durVal := float64(rd.duration) / 1440.0
		fmt.Fprintf(&b, `<c r="C%d" s="10"><v>%s</v></c>`, rowNum, strconv.FormatFloat(durVal, 'f', -1, 64))
		shifts := float64(rd.duration) / 480.0
		fmt.Fprintf(&b, `<c r="D%d" s="12"><f>C%d*1440/480</f><v>%s</v></c>`, rowNum, rowNum, strconv.FormatFloat(shifts, 'f', -1, 64))
		b.WriteString(`</row>`)
		rowNum++
		idx++
	}
	totalRow := rowNum
	totalDuration := int64(0)
	for _, k := range keys {
		totalDuration += agg[k].duration
	}
	fmt.Fprintf(&b, `<row r="%d">`, totalRow)
	fmt.Fprintf(&b, `<c r="A%d" t="inlineStr" s="3"><is><t xml:space="preserve">%s</t></is></c>`,
		totalRow, xmlEscape("Общая длительность работ"))
	fmt.Fprintf(&b, `<c r="B%d" s="3"/>`, totalRow)
	totalDurVal := float64(totalDuration) / 1440.0
	if len(entries) > 0 {
		fmt.Fprintf(&b, `<c r="C%d" s="10"><f>SUM(C6:C%d)</f><v>%s</v></c>`,
			totalRow, totalRow-1, strconv.FormatFloat(totalDurVal, 'f', -1, 64))
	} else {
		fmt.Fprintf(&b, `<c r="C%d" s="10"><v>0</v></c>`, totalRow)
	}
	totalShiftVal := float64(totalDuration) / 480.0
	if len(entries) > 0 {
		fmt.Fprintf(&b, `<c r="D%d" s="12"><f>C%d*1440/480</f><v>%s</v></c>`,
			totalRow, totalRow, strconv.FormatFloat(totalShiftVal, 'f', -1, 64))
	} else {
		fmt.Fprintf(&b, `<c r="D%d" s="12"><v>0</v></c>`, totalRow)
	}
	b.WriteString(`</row></sheetData><mergeCells count="4"><mergeCell ref="A1:D1"/><mergeCell ref="B2:C2"/><mergeCell ref="B3:C3"/>`)
	fmt.Fprintf(&b, `<mergeCell ref="A%d:B%d"/>`, totalRow, totalRow)
	b.WriteString(`</mergeCells></worksheet>`)
	return b.String()
}
func buildProjectStatsSheetXML(project *Project, worksMonth string, entries []WorkEntry) string {
	var b strings.Builder
	b.WriteString(headerXML)
	b.WriteString(`<col min="1" max="1" width="15" customWidth="1"/>`+
		`<col min="2" max="2" width="40" customWidth="1"/>`+
		`<col min="3" max="3" width="22" customWidth="1"/>`+
		`<col min="4" max="4" width="25" customWidth="1"/>`+
		`<col min="5" max="5" width="50" customWidth="1"/>`+
		`</cols><sheetData>`)
	fmt.Fprintf(&b, `<row r="1" ht="20" customHeight="1">`)
	fmt.Fprintf(&b, `<c r="A1" t="inlineStr" s="13"><is><t xml:space="preserve">%s</t></is></c>`,
		xmlEscape("Количество времени затраченного отделами на проект"))
	b.WriteString(`</row>`)
	fmt.Fprintf(&b, `<row r="2" ht="30" customHeight="1">`)
	fmt.Fprintf(&b, `<c r="A2" t="inlineStr" s="6"><is><t xml:space="preserve">%s</t></is></c>`, xmlEscape("Объект/проект:"))
	projText := project.Name
	if project.Code != "" {
		projText += " (" + project.Code + ")"
	}
	fmt.Fprintf(&b, `<c r="B2" t="inlineStr" s="16"><is><t xml:space="preserve">%s</t></is></c>`, xmlEscape(projText))
	b.WriteString(`</row>`)
	fmt.Fprintf(&b, `<row r="3">`)
	fmt.Fprintf(&b, `<c r="A3" t="inlineStr" s="6"><is><t xml:space="preserve">%s</t></is></c>`, xmlEscape("Месяц:"))
	fmt.Fprintf(&b, `<c r="B3" t="inlineStr" s="16"><is><t xml:space="preserve">%s</t></is></c>`,
		xmlEscape(worksMonth+" ("+monthLabel(worksMonth)+")"))
	b.WriteString(`</row>`)
	headerCells := []cell{
		{v: "№", style: 3, hasStyle: true},
		{v: "Отдел", style: 9, hasStyle: true},
		{v: "Общая длительность\nработ\n(ЧЧ:ММ)", style: 9, hasStyle: true},
		{v: "Общая длительность работ\n(раб.дн.)", style: 9, hasStyle: true},
		{v: "Задействованные\nсотрудники", style: 9, hasStyle: true},
	}
	writeRow(&b, 5, headerCells, 3, true)
	agg := make(map[string]*rowData)
	var keys []string
	for _, e := range entries {
		g := e.GroupName
		if _, ok := agg[g]; !ok {
			agg[g] = &rowData{
				groupName:   g,
				empSeen:     make(map[string]bool),
				empDuration: make(map[string]int64),
			}
			keys = append(keys, g)
		}
		agg[g].duration += e.DurationMinutes
		empName := formatFullName(e.EmployeeLastName, e.EmployeeFirstName, e.EmployeeMiddleName)
		if empName == "" {
			empName = e.EmployeeLogin
		}
		if empName != "" {
			agg[g].empDuration[empName] += e.DurationMinutes
			if !agg[g].empSeen[empName] {
				agg[g].empSeen[empName] = true
				agg[g].employees = append(agg[g].employees, empName)
			}
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	rowNum := 6
	idx := 1
	totalDuration := int64(0)
	for _, k := range keys {
		rd := agg[k]
		totalDuration += rd.duration
		fmt.Fprintf(&b, `<row r="%d">`, rowNum)
		fmt.Fprintf(&b, `<c r="A%d" t="inlineStr" s="11"><is><t>%d</t></is></c>`, rowNum, idx)
		fmt.Fprintf(&b, `<c r="B%d" t="inlineStr" s="8"><is><t xml:space="preserve">%s</t></is></c>`, rowNum, xmlEscape(rd.groupName))
		durVal := float64(rd.duration) / 1440.0
		fmt.Fprintf(&b, `<c r="C%d" s="10"><v>%s</v></c>`, rowNum, strconv.FormatFloat(durVal, 'f', -1, 64))
		shifts := float64(rd.duration) / 480.0
		fmt.Fprintf(&b, `<c r="D%d" s="12"><f>C%d*1440/480</f><v>%s</v></c>`, rowNum, rowNum, strconv.FormatFloat(shifts, 'f', -1, 64))
		sort.SliceStable(rd.employees, func(i, j int) bool {
		    di, dj := rd.empDuration[rd.employees[i]], rd.empDuration[rd.employees[j]]
		    if di != dj {
		        return di > dj
		    }
		    return rd.employees[i] < rd.employees[j]
		})
		empList := make([]string, 0, len(rd.employees))
		for _, name := range rd.employees {
		    days := float64(rd.empDuration[name]) / 480.0
		    empList = append(empList, fmt.Sprintf("%s (%.2f раб.дн.)", name, days))
		}
		fmt.Fprintf(&b, `<c r="E%d" t="inlineStr" s="14"><is><t xml:space="preserve">%s</t></is></c>`,
			rowNum, xmlEscape(strings.Join(empList, ",\n")))
		b.WriteString(`</row>`)
		rowNum++
		idx++
	}
	totalRow := rowNum
	fmt.Fprintf(&b, `<row r="%d">`, totalRow)
	fmt.Fprintf(&b, `<c r="A%d" t="inlineStr" s="3"><is><t xml:space="preserve">%s</t></is></c>`,
		totalRow, xmlEscape("Общая длительность работ"))
	fmt.Fprintf(&b, `<c r="B%d" s="3"/>`, totalRow)
	totalDurVal := float64(totalDuration) / 1440.0
	if len(entries) > 0 {
		fmt.Fprintf(&b, `<c r="C%d" s="10"><f>SUM(C6:C%d)</f><v>%s</v></c>`,
			totalRow, totalRow-1, strconv.FormatFloat(totalDurVal, 'f', -1, 64))
	} else {
		fmt.Fprintf(&b, `<c r="C%d" s="10"><v>0</v></c>`, totalRow)
	}
	totalShiftVal := float64(totalDuration) / 480.0
	if len(entries) > 0 {
		fmt.Fprintf(&b, `<c r="D%d" s="12"><f>C%d*1440/480</f><v>%s</v></c>`,
			totalRow, totalRow, strconv.FormatFloat(totalShiftVal, 'f', -1, 64))
	} else {
		fmt.Fprintf(&b, `<c r="D%d" s="12"><v>0</v></c>`, totalRow)
	}
	fmt.Fprintf(&b, `<c r="E%d" s="0"/>`, totalRow)
	b.WriteString(`</row></sheetData><mergeCells count="4"><mergeCell ref="A1:E1"/><mergeCell ref="B2:E2"/><mergeCell ref="B3:E3"/>`)
	fmt.Fprintf(&b, `<mergeCell ref="A%d:B%d"/>`, totalRow, totalRow)
	b.WriteString(`</mergeCells></worksheet>`)
	return b.String()
}
func (a *App) individualEmployeeStatsExportHandler(w http.ResponseWriter, r *http.Request, s Session) {
	if requireGetMethod(w,r) {
		return
	}
	idStr := strings.TrimSpace(r.URL.Query().Get("employee_id"))
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid employee_id", http.StatusBadRequest)
		return
	}
	emp, err := getEmployee(a.db, id)
	if err != nil {
		if errors.Is(err, errEmployeeNotFound) {
			http.Error(w, "Employee not found", http.StatusNotFound)
			return
		}
		log.Printf("экспорт статистики сотрудника: ошибка чтения сотрудника %d: %v", id, err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	worksMonth := normalizeWorksMonth(r.URL.Query().Get("works_month"))
	months, err := listEmployeeWorkMonths(a.db, id)
	if err != nil {
		log.Printf("экспорт статистики сотрудника: ошибка чтения списка месяцев: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	if len(months) == 0 {
		months = []string{worksMonth}
	}
	var targetMonths []string
	if scope == "all" {
		targetMonths = months
	} else {
		targetMonths = []string{worksMonth}
	}
	sheets := make([]sheetData, 0, len(targetMonths))
	if scope == "all" {
		allEntries, err := listWorkEntriesByEmployee(a.db, id)
		if err != nil {
			log.Printf("экспорт статистики сотрудника: ошибка чтения записей: %v", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		byMonth := make(map[string][]WorkEntry)
		for _, e := range allEntries {
			if len(e.WorkDate) >= 7 {
				m := e.WorkDate[:7]
				byMonth[m] = append(byMonth[m], e)
			}
		}
		for _, m := range targetMonths {
			sheets = append(sheets, sheetData{month: m, entries: byMonth[m]})
		}
	} else {
		entries, err := listWorkEntriesByEmployeeAndMonth(a.db, id, worksMonth)
		if err != nil {
			log.Printf("экспорт статистики сотрудника: ошибка чтения записей за %s: %v", worksMonth, err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		sheets = append(sheets, sheetData{month: worksMonth, entries: entries})
	}
	fullName := formatFullName(emp.LastName, emp.FirstName, emp.MiddleName)
	xlsxBytes, err := buildIndividualEmployeeStatsXLSX(emp.GroupName, fullName, sheets)
	if err != nil {
		log.Printf("экспорт статистики сотрудника: ошибка сборки xlsx: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	suffix := "all"
	if scope != "all" {
		suffix = worksMonth
	}
	filename := "employee_stats_" + fullName + "_" + suffix + ".xlsx"
	setAttachmentHeaders(w, filename, len(xlsxBytes), "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	if _, err := w.Write(xlsxBytes); err != nil {
		log.Printf("экспорт статистики сотрудника: ошибка записи ответа: %v", err)
	}
	a.auditOK(r, s.User, "export_individual_employee_stats", targetEmployee(emp.ID, emp.Login)+" scope="+scope)
}
func buildIndividualEmployeeStatsSheetXML(groupName, empName, worksMonth string, entries []WorkEntry) string {
	var b strings.Builder
	b.WriteString(headerXML)
	b.WriteString(`<col min="1" max="1" width="15" customWidth="1"/>`+
`<col min="2" max="2" width="60" customWidth="1"/>`+
`<col min="3" max="3" width="22" customWidth="1"/>`+
`<col min="4" max="4" width="25" customWidth="1"/>`+
`</cols><sheetData>`)
	fmt.Fprintf(&b, `<row r="1">`)
	fmt.Fprintf(&b, `<c r="A1" t="inlineStr" s="6"><is><t xml:space="preserve">%s</t></is></c>`, xmlEscape("Сотрудник:"))
	fmt.Fprintf(&b, `<c r="B1" t="inlineStr" s="0"><is><t xml:space="preserve">%s</t></is></c>`, xmlEscape(empName))
	fmt.Fprintf(&b, `<c r="C1" s="0"/>`)
	b.WriteString(`</row>`)
	fmt.Fprintf(&b, `<row r="2">`)
	fmt.Fprintf(&b, `<c r="A2" t="inlineStr" s="6"><is><t xml:space="preserve">%s</t></is></c>`, xmlEscape("Отдел:"))
	fmt.Fprintf(&b, `<c r="B2" t="inlineStr" s="0"><is><t xml:space="preserve">%s</t></is></c>`, xmlEscape(groupName))
	fmt.Fprintf(&b, `<c r="C2" s="0"/>`)
	b.WriteString(`</row>`)
	fmt.Fprintf(&b, `<row r="3">`)
	fmt.Fprintf(&b, `<c r="A3" t="inlineStr" s="6"><is><t xml:space="preserve">%s</t></is></c>`, xmlEscape("Месяц:"))
	fmt.Fprintf(&b, `<c r="B3" t="inlineStr" s="0"><is><t xml:space="preserve">%s</t></is></c>`,
		xmlEscape(worksMonth+" ("+monthLabel(worksMonth)+")"))
	fmt.Fprintf(&b, `<c r="C3" s="0"/>`)
	b.WriteString(`</row>`)
	headerCells := []cell{
		{v: "№", style: 3, hasStyle: true},
		{v: "Объект/проект\n(Кодовое обозначение/шифр)", style: 9, hasStyle: true},
		{v: "Общая длительность\nработ\n(ЧЧ:ММ)", style: 9, hasStyle: true},
		{v: "Общая длительность работ\n(раб.дн.)", style: 9, hasStyle: true},
	}
	writeRow(&b, 5, headerCells, 3, true)
	agg := make(map[string]*rowData)
	var keys []string
	for _, e := range entries {
		key := e.ProjectName + "|" + e.ProjectCode
		if _, ok := agg[key]; !ok {
			agg[key] = &rowData{
				projectName: e.ProjectName,
				projectCode: e.ProjectCode,
			}
			keys = append(keys, key)
		}
		agg[key].duration += e.DurationMinutes
	}
	sort.Slice(keys, func(i, j int) bool {
		pi, pj := agg[keys[i]], agg[keys[j]]
		if pi.projectName != pj.projectName {
			return pi.projectName < pj.projectName
		}
		return pi.projectCode < pj.projectCode
	})
	rowNum := 6
	idx := 1
	totalDuration := int64(0)
	for _, k := range keys {
		rd := agg[k]
		totalDuration += rd.duration
		fmt.Fprintf(&b, `<row r="%d">`, rowNum)
		fmt.Fprintf(&b, `<c r="A%d" t="inlineStr" s="11"><is><t>%d</t></is></c>`, rowNum, idx)
		projText := rd.projectName
		if rd.projectCode != "" {
			projText += " (" + rd.projectCode + ")"
		}
		fmt.Fprintf(&b, `<c r="B%d" t="inlineStr" s="8"><is><t xml:space="preserve">%s</t></is></c>`, rowNum, xmlEscape(projText))
		durVal := float64(rd.duration) / 1440.0
		fmt.Fprintf(&b, `<c r="C%d" s="10"><v>%s</v></c>`, rowNum, strconv.FormatFloat(durVal, 'f', -1, 64))
		shifts := float64(rd.duration) / 480.0
		fmt.Fprintf(&b, `<c r="D%d" s="12"><f>C%d*1440/480</f><v>%s</v></c>`, rowNum, rowNum, strconv.FormatFloat(shifts, 'f', -1, 64))
		b.WriteString(`</row>`)
		rowNum++
		idx++
	}
	totalRow := rowNum
	fmt.Fprintf(&b, `<row r="%d">`, totalRow)
	fmt.Fprintf(&b, `<c r="A%d" t="inlineStr" s="3"><is><t xml:space="preserve">%s</t></is></c>`,
		totalRow, xmlEscape("Общая длительность работ"))
	fmt.Fprintf(&b, `<c r="B%d" s="3"/>`, totalRow)
	totalDurVal := float64(totalDuration) / 1440.0
	if len(entries) > 0 {
		fmt.Fprintf(&b, `<c r="C%d" s="10"><f>SUM(C6:C%d)</f><v>%s</v></c>`,
			totalRow, totalRow-1, strconv.FormatFloat(totalDurVal, 'f', -1, 64))
	} else {
		fmt.Fprintf(&b, `<c r="C%d" s="10"><v>0</v></c>`, totalRow)
	}
	totalShiftVal := float64(totalDuration) / 480.0
	if len(entries) > 0 {
		fmt.Fprintf(&b, `<c r="D%d" s="12"><f>C%d*1440/480</f><v>%s</v></c>`,
			totalRow, totalRow, strconv.FormatFloat(totalShiftVal, 'f', -1, 64))
	} else {
		fmt.Fprintf(&b, `<c r="D%d" s="12"><v>0</v></c>`, totalRow)
	}
	b.WriteString(`</row></sheetData><mergeCells count="4"><mergeCell ref="B1:C1"/><mergeCell ref="B2:C2"/><mergeCell ref="B3:C3"/>`)
	fmt.Fprintf(&b, `<mergeCell ref="A%d:B%d"/>`, totalRow, totalRow)
	b.WriteString(`</mergeCells></worksheet>`)
	return b.String()
}
func (a *App) exportEmployeesCSVHandler(w http.ResponseWriter, r *http.Request, s Session) {
	if requireGetMethod(w,r) {
		return
	}
	employees, err := listEmployees(a.db, "last_name", "asc", 0, "")
	if err != nil {
		log.Printf("экспорт сотрудников (csv): ошибка чтения: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	filename := "employees.csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+sanitizeFilename(filename)+`"`)
	w.Header().Set("Cache-Control", "no-store")
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	if err := cw.Write([]string{"№", "ID", "Фамилия", "Имя", "Отчество", "Группа/отдел"}); err != nil {
		log.Printf("экспорт сотрудников (csv): ошибка заголовка: %v", err)
		return
	}
	for idx, e := range employees {
		if err := cw.Write([]string{
			strconv.Itoa(idx + 1),
			strconv.FormatInt(e.ID, 10),
			sanitizeCSVCell(e.LastName),
			sanitizeCSVCell(e.FirstName),
			sanitizeCSVCell(e.MiddleName),
			sanitizeCSVCell(e.GroupName),
		}); err != nil {
			log.Printf("экспорт сотрудников (csv): ошибка строки: %v", err)
			return
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		log.Printf("экспорт сотрудников (csv): ошибка flush: %v", err)
	}
	a.auditOK(r, s.User, "export_employees_csv", "employees(count="+strconv.Itoa(len(employees))+")")
}
func (a *App) exportEmployeesXLSXHandler(w http.ResponseWriter, r *http.Request, s Session) {
	if requireGetMethod(w,r) {
		return
	}
	employees, err := listEmployees(a.db, "last_name", "asc", 0, "")
	if err != nil {
		log.Printf("экспорт сотрудников (xlsx): ошибка чтения: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	data, err := buildEmployeesXLSX(employees)
	if err != nil {
		log.Printf("экспорт сотрудников (xlsx): ошибка сборки: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	filename := "employees.xlsx"
	setAttachmentHeaders(w, filename, len(data), "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	if _, err := w.Write(data); err != nil {
		log.Printf("экспорт сотрудников (xlsx): ошибка записи ответа: %v", err)
	}
	a.auditOK(r, s.User, "export_employees_xlsx", "employees(count="+strconv.Itoa(len(employees))+")")
}
func buildEmployeesSheetXML(employees []Employee) string {
	maxLast := len([]rune("Фамилия"))
	maxFirst := len([]rune("Имя"))
	maxMiddle := len([]rune("Отчество"))
	maxGroup := len([]rune("Группа/отдел"))
	maxID := len([]rune("ID"))
	for _, e := range employees {
		if n := len([]rune(e.LastName)); n > maxLast {
			maxLast = n
		}
		if n := len([]rune(e.FirstName)); n > maxFirst {
			maxFirst = n
		}
		if n := len([]rune(e.MiddleName)); n > maxMiddle {
			maxMiddle = n
		}
		if n := len([]rune(e.GroupName)); n > maxGroup {
			maxGroup = n
		}
		if n := len(strconv.FormatInt(e.ID, 10)); n > maxID {
			maxID = n
		}
	}
	if maxLast > 60 {
		maxLast = 60
	}
	if maxFirst > 60 {
		maxFirst = 60
	}
	if maxMiddle > 60 {
		maxMiddle = 60
	}
	if maxGroup > 100 {
		maxGroup = 100
	}
	if maxID > 20 {
		maxID = 20
	}
	var b strings.Builder
	b.WriteString(headerXML)
	b.WriteString(`<col min="1" max="1" width="8" customWidth="1"/>`)
	fmt.Fprintf(&b, `<col min="2" max="2" width="%.2f" customWidth="1"/>`, colWidthFromMaxLen(maxID))
	fmt.Fprintf(&b, `<col min="3" max="3" width="%.2f" customWidth="1"/>`, colWidthFromMaxLen(maxLast))
	fmt.Fprintf(&b, `<col min="4" max="4" width="%.2f" customWidth="1"/>`, colWidthFromMaxLen(maxFirst))
	fmt.Fprintf(&b, `<col min="5" max="5" width="%.2f" customWidth="1"/>`, colWidthFromMaxLen(maxMiddle))
	fmt.Fprintf(&b, `<col min="6" max="6" width="%.2f" customWidth="1"/>`, colWidthFromMaxLen(maxGroup))
	b.WriteString(`</cols><sheetData>`)
	headerCells := []cell{
		{v: "№", style: 3, hasStyle: true},
		{v: "ID", style: 9, hasStyle: true},
		{v: "Фамилия", style: 9, hasStyle: true},
		{v: "Имя", style: 9, hasStyle: true},
		{v: "Отчество", style: 9, hasStyle: true},
		{v: "Группа/отдел", style: 9, hasStyle: true},
	}
	writeRow(&b, 1, headerCells, 3, true)
	rowNum := 2
	for idx, e := range employees {
		idVal := float64(e.ID)
		cells := []cell{
			{v: strconv.Itoa(idx + 1), style: 11, hasStyle: true},
			{style: 11, hasStyle: true, numeric: &idVal},
			{v: e.LastName, style: 8, hasStyle: true},
			{v: e.FirstName, style: 8, hasStyle: true},
			{v: e.MiddleName, style: 8, hasStyle: true},
			{v: e.GroupName, style: 8, hasStyle: true},
		}
		writeRow(&b, rowNum, cells, 8, true)
		rowNum++
	}
	b.WriteString(`</sheetData></worksheet>`)
	return b.String()
}
func (a *App) exportGroupsCSVHandler(w http.ResponseWriter, r *http.Request, s Session) {
	if requireGetMethod(w,r) {
		return
	}
	groups, err := listGroups(a.db, "asc")
	if err != nil {
		log.Printf("экспорт отделов (csv): ошибка чтения: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	filename := "groups.csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+sanitizeFilename(filename)+`"`)
	w.Header().Set("Cache-Control", "no-store")
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	if err := cw.Write([]string{"№", "ID", "Наименование", "Количество сотрудников"}); err != nil {
		log.Printf("экспорт отделов (csv): ошибка заголовка: %v", err)
		return
	}
	for idx, g := range groups {
		if err := cw.Write([]string{
			strconv.Itoa(idx + 1),
			strconv.FormatInt(g.ID, 10),
			sanitizeCSVCell(g.Name),
			strconv.FormatInt(g.EmployeeCount, 10),
		}); err != nil {
			log.Printf("экспорт отделов (csv): ошибка строки: %v", err)
			return
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		log.Printf("экспорт отделов (csv): ошибка flush: %v", err)
	}
	a.auditOK(r, s.User, "export_groups_csv", "groups(count="+strconv.Itoa(len(groups))+")")
}
func (a *App) exportGroupsXLSXHandler(w http.ResponseWriter, r *http.Request, s Session) {
	if requireGetMethod(w,r) {
		return
	}
	groups, err := listGroups(a.db, "asc")
	if err != nil {
		log.Printf("экспорт отделов (xlsx): ошибка чтения: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	data, err := buildGroupsXLSX(groups)
	if err != nil {
		log.Printf("экспорт отделов (xlsx): ошибка сборки: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	filename := "groups.xlsx"
	setAttachmentHeaders(w, filename, len(data), "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	if _, err := w.Write(data); err != nil {
		log.Printf("экспорт отделов (xlsx): ошибка записи ответа: %v", err)
	}
	a.auditOK(r, s.User, "export_groups_xlsx", "groups(count="+strconv.Itoa(len(groups))+")")
}
func buildGroupsSheetXML(groups []Group) string {
	maxName := len([]rune("Наименование"))
	maxCount := len([]rune("Количество сотрудников"))
	maxID := len([]rune("ID"))
	for _, g := range groups {
		if n := len([]rune(g.Name)); n > maxName {
			maxName = n
		}
		if n := len(strconv.FormatInt(g.ID, 10)); n > maxID {
			maxID = n
		}
	}
	if maxName > 100 {
		maxName = 100
	}
	if maxID > 20 {
		maxID = 20
	}
	var b strings.Builder
	b.WriteString(headerXML)
	b.WriteString(`<col min="1" max="1" width="8" customWidth="1"/>`)
	fmt.Fprintf(&b, `<col min="2" max="2" width="%.2f" customWidth="1"/>`, colWidthFromMaxLen(maxID))
	fmt.Fprintf(&b, `<col min="3" max="3" width="%.2f" customWidth="1"/>`, colWidthFromMaxLen(maxName))
	fmt.Fprintf(&b, `<col min="4" max="4" width="%.2f" customWidth="1"/>`, colWidthFromMaxLen(maxCount))
	b.WriteString(`</cols><sheetData>`)
	headerCells := []cell{
		{v: "№", style: 3, hasStyle: true},
		{v: "ID", style: 9, hasStyle: true},
		{v: "Наименование", style: 9, hasStyle: true},
		{v: "Количество сотрудников", style: 9, hasStyle: true},
	}
	writeRow(&b, 1, headerCells, 3, true)
	rowNum := 2
	for idx, g := range groups {
		idVal := float64(g.ID)
		countVal := float64(g.EmployeeCount)
		cells := []cell{
			{v: strconv.Itoa(idx + 1), style: 11, hasStyle: true},
			{style: 11, hasStyle: true, numeric: &idVal},
			{v: g.Name, style: 8, hasStyle: true},
			{style: 8, hasStyle: true, numeric: &countVal},
		}
		writeRow(&b, rowNum, cells, 8, true)
		rowNum++
	}
	b.WriteString(`</sheetData></worksheet>`)
	return b.String()
}
func (a *App) exportProjectsCSVHandler(w http.ResponseWriter, r *http.Request, s Session) {
	if requireGetMethod(w,r) {
		return
	}
	projects, err := listProjects(a.db, "name", "asc", "")
	if err != nil {
		log.Printf("экспорт проектов (csv): ошибка чтения: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	filename := "projects.csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+sanitizeFilename(filename)+`"`)
	w.Header().Set("Cache-Control", "no-store")
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	if err := cw.Write([]string{"№", "ID", "Наименование", "Кодовое обозначение (шифр)", "Ключевое слово"}); err != nil {
		log.Printf("экспорт проектов (csv): ошибка заголовка: %v", err)
		return
	}
	for idx, p := range projects {
		if err := cw.Write([]string{
			strconv.Itoa(idx + 1),
			strconv.FormatInt(p.ID, 10),
			sanitizeCSVCell(p.Name),
			sanitizeCSVCell(p.Code),
			sanitizeCSVCell(p.Keyword),
		}); err != nil {
			log.Printf("экспорт проектов (csv): ошибка строки: %v", err)
			return
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		log.Printf("экспорт проектов (csv): ошибка flush: %v", err)
	}
	a.auditOK(r, s.User, "export_projects_csv", "projects(count="+strconv.Itoa(len(projects))+")")
}
func (a *App) exportProjectsXLSXHandler(w http.ResponseWriter, r *http.Request, s Session) {
	if requireGetMethod(w,r) {
		return
	}
	projects, err := listProjects(a.db, "name", "asc", "")
	if err != nil {
		log.Printf("экспорт проектов (xlsx): ошибка чтения: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	data, err := buildProjectsXLSX(projects)
	if err != nil {
		log.Printf("экспорт проектов (xlsx): ошибка сборки: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	filename := "projects.xlsx"
	setAttachmentHeaders(w, filename, len(data), "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	if _, err := w.Write(data); err != nil {
		log.Printf("экспорт проектов (xlsx): ошибка записи ответа: %v", err)
	}
	a.auditOK(r, s.User, "export_projects_xlsx", "projects(count="+strconv.Itoa(len(projects))+")")
}
func buildProjectsSheetXML(projects []Project) string {
	maxName := len([]rune("Наименование"))
	maxCode := len([]rune("Кодовое обозначение (шифр)"))
	maxKeyword := len([]rune("Ключевое слово"))
	maxID := len([]rune("ID"))
	for _, p := range projects {
		if n := len([]rune(p.Name)); n > maxName {
			maxName = n
		}
		if n := len([]rune(p.Code)); n > maxCode {
			maxCode = n
		}
		if n := len([]rune(p.Keyword)); n > maxKeyword {
			maxKeyword = n
		}
		if n := len(strconv.FormatInt(p.ID, 10)); n > maxID {
			maxID = n
		}
	}
	if maxName > 100 {
		maxName = 100
	}
	if maxCode > 40 {
		maxCode = 40
	}
	if maxKeyword > 100 {
		maxKeyword = 100
	}
	if maxID > 20 {
		maxID = 20
	}
	var b strings.Builder
	b.WriteString(headerXML)
	b.WriteString(`<col min="1" max="1" width="8" customWidth="1"/>`)
	fmt.Fprintf(&b, `<col min="2" max="2" width="%.2f" customWidth="1"/>`, colWidthFromMaxLen(maxID))
	fmt.Fprintf(&b, `<col min="3" max="3" width="%.2f" customWidth="1"/>`, colWidthFromMaxLen(maxName))
	fmt.Fprintf(&b, `<col min="4" max="4" width="%.2f" customWidth="1"/>`, colWidthFromMaxLen(maxCode))
	fmt.Fprintf(&b, `<col min="5" max="5" width="%.2f" customWidth="1"/>`, colWidthFromMaxLen(maxKeyword))
	b.WriteString(`</cols><sheetData>`)
	headerCells := []cell{
		{v: "№", style: 3, hasStyle: true},
		{v: "ID", style: 9, hasStyle: true},
		{v: "Наименование", style: 9, hasStyle: true},
		{v: "Кодовое обозначение (шифр)", style: 9, hasStyle: true},
		{v: "Ключевое слово", style: 9, hasStyle: true},
	}
	writeRow(&b, 1, headerCells, 3, true)
	rowNum := 2
	for idx, p := range projects {
		idVal := float64(p.ID)
		cells := []cell{
			{v: strconv.Itoa(idx + 1), style: 11, hasStyle: true},
			{style: 11, hasStyle: true, numeric: &idVal},
			{v: p.Name, style: 8, hasStyle: true},
			{v: p.Code, style: 8, hasStyle: true},
			{v: p.Keyword, style: 8, hasStyle: true},
		}
		writeRow(&b, rowNum, cells, 8, true)
		rowNum++
	}
	b.WriteString(`</sheetData></worksheet>`)
	return b.String()
}
