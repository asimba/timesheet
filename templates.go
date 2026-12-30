package main

import (
	"embed"
	"html/template"
	"net/url"
	"strconv"
	"time"
)

//go:embed web/login.html web/config.html web/timesheets.html
var templatesFS embed.FS
var baseTemplateFuncs = template.FuncMap{
	"inc": func(n int) int { return n + 1 },
	"globalIndex": func(page, i, perPage int) int {
		if page < 1 {
			page = 1
		}
		if perPage < 1 {
			perPage = 1
		}
		return (page-1)*perPage + i + 1
	},
	"endTime": endTimeStr,
	"durationHHMM": func(minutes int64) string {
		if minutes < 0 {
			minutes = 0
		}
		return formatHHMM(int(minutes))
	},
	"maxWorkDate": func() string {
		return time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	},
	"isWeekend": func(workDate string) bool {
		d, err := time.Parse("2006-01-02", workDate)
		if err != nil {
			return false
		}
		wd := d.Weekday()
		return wd == time.Saturday || wd == time.Sunday
	},
	"add": func(a, b int) int { return a + b },
	"sub": func(a, b int) int { return a - b },
	"pagesRange": func(total int) []int {
		if total < 1 {
			return nil
		}
		out := make([]int, 0, total)
		for i := 1; i <= total; i++ {
			out = append(out, i)
		}
		return out
	},
	"toggleDir": func(dir string) string {
		if dir == "asc" {
			return "desc"
		}
		return "asc"
	},
	"sortDir": func(currentSort, currentDir, field string) string {
		if currentSort == field && currentDir == "asc" {
			return "desc"
		}
		return "asc"
	},
	"configQuery": configQuery,
}

type configQueryParams struct {
	GroupsDir        string
	GroupsPage       int
	ProjectsSort     string
	ProjectsDir      string
	ProjectsPage     int
	ProjectsSearch   string
	EmployeesSort    string
	EmployeesDir     string
	EmployeesPage    int
	EmployeesGroupID int64
	EmployeesSearch  string
}

func configQueryFromData(d *ConfigPageData) configQueryParams {
	return configQueryParams{
		GroupsDir:        d.GroupsDir,
		GroupsPage:       d.GroupsPage,
		ProjectsSort:     d.ProjectsSort,
		ProjectsDir:      d.ProjectsDir,
		ProjectsPage:     d.ProjectsPage,
		ProjectsSearch:   d.ProjectsSearch,
		EmployeesSort:    d.EmployeesSort,
		EmployeesDir:     d.EmployeesDir,
		EmployeesPage:    d.EmployeesPage,
		EmployeesGroupID: d.EmployeesGroupID,
		EmployeesSearch:  d.EmployeesSearch,
	}
}
func (p configQueryParams) values() url.Values {
	v := url.Values{}
	v.Set("groups_dir", p.GroupsDir)
	v.Set("groups_page", strconv.Itoa(p.GroupsPage))
	v.Set("projects_sort", p.ProjectsSort)
	v.Set("projects_dir", p.ProjectsDir)
	v.Set("projects_page", strconv.Itoa(p.ProjectsPage))
	v.Set("projects_search", p.ProjectsSearch)
	v.Set("employees_sort", p.EmployeesSort)
	v.Set("employees_dir", p.EmployeesDir)
	v.Set("employees_page", strconv.Itoa(p.EmployeesPage))
	v.Set("employees_group_id", strconv.FormatInt(p.EmployeesGroupID, 10))
	v.Set("employees_search", p.EmployeesSearch)
	return v
}
func configQuery(data *ConfigPageData, overrides ...any) template.URL {
	p := configQueryFromData(data)
	for i := 0; i+1 < len(overrides); i += 2 {
		key, _ := overrides[i].(string)
		switch key {
		case "groups_dir":
			p.GroupsDir, _ = overrides[i+1].(string)
		case "groups_page":
			p.GroupsPage = toInt(overrides[i+1])
		case "projects_sort":
			p.ProjectsSort, _ = overrides[i+1].(string)
		case "projects_dir":
			p.ProjectsDir, _ = overrides[i+1].(string)
		case "projects_page":
			p.ProjectsPage = toInt(overrides[i+1])
		case "projects_search":
			p.ProjectsSearch, _ = overrides[i+1].(string)
		case "employees_sort":
			p.EmployeesSort, _ = overrides[i+1].(string)
		case "employees_dir":
			p.EmployeesDir, _ = overrides[i+1].(string)
		case "employees_page":
			p.EmployeesPage = toInt(overrides[i+1])
		case "employees_group_id":
			p.EmployeesGroupID = toInt64(overrides[i+1])
		case "employees_search":
			p.EmployeesSearch, _ = overrides[i+1].(string)
		}
	}
	return template.URL(p.values().Encode())
}
func toInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(x)
		return n
	}
	return 0
}
func toInt64(v any) int64 {
	switch x := v.(type) {
	case int:
		return int64(x)
	case int64:
		return x
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}

type Templates struct {
	Login      *template.Template
	Config     *template.Template
	Timesheets *template.Template
}

func buildTemplates(a *App) (*Templates, error) {
	funcs := template.FuncMap{
		"isEditableWorkDate": a.isEditableWorkDate,
		"minWorkDate":        a.minWorkDate,
	}
	for k, v := range baseTemplateFuncs {
		funcs[k] = v
	}
	login, err := template.New("login.html").Funcs(funcs).ParseFS(templatesFS, "web/login.html")
	if err != nil {
		return nil, err
	}
	config, err := template.New("config.html").Funcs(funcs).ParseFS(templatesFS, "web/config.html")
	if err != nil {
		return nil, err
	}
	timesheets, err := template.New("timesheets.html").Funcs(funcs).ParseFS(templatesFS, "web/timesheets.html")
	if err != nil {
		return nil, err
	}
	return &Templates{Login: login, Config: config, Timesheets: timesheets}, nil
}

type LoginData struct {
	Error               string
	WorkEntriesEditDays int
	CSRFToken           string
}
type ConfigPageData struct {
	Username            string
	Groups              []Group
	AllGroups           []Group
	Projects            []Project
	Employees           []Employee
	GroupsDir           string
	ProjectsSort        string
	ProjectsDir         string
	EmployeesSort       string
	EmployeesDir        string
	GroupsPage          int
	GroupsTotalPages    int
	GroupsTotal         int
	ProjectsPage        int
	ProjectsTotalPages  int
	ProjectsTotal       int
	ProjectsSearch      string
	EmployeesPage       int
	EmployeesTotalPages int
	EmployeesTotal      int
	EmployeesGroupID    int64
	EmployeesSearch     string
	ActiveSessions      map[int64]int
	PageError           string
	GroupError          string
	EmployeeError       string
	ProjectError        string
	EditEmployee        *Employee
	EditError           string
	AddLogin            string
	AddLastName         string
	AddFirstName        string
	AddMiddleName       string
	AddGroupID          int64
	EditGroup           *Group
	EditGroupError      string
	AddProjectName      string
	AddProjectCode      string
	AddProjectKeyword   string
	EditProject         *Project
	EditProjectError    string
	CSRFToken           string
}
type TimesheetsData struct {
	Username          string
	Role              Role
	EmployeeID        int64
	FullName          string
	GroupName         string
	ViewedEmployeeID  int64
	ViewedLogin       string
	Projects          []Project
	ProjectKeywords   map[int64]string
	WorkEntries       []WorkEntry
	WorkError         string
	WorksMonth        string
	WorksMonthLabel   string
	WorksPrevMonth    string
	WorksNextMonth    string
	WorksFirstMonth   string
	WorksLastMonth    string
	WorksCanPrev      bool
	WorksCanNext      bool
	WorksCanFirst     bool
	WorksCanLast      bool
	WorksMonths       []worksMonthOption
	AddWorkDate       string
	AddWorkStart      string
	AddWorkEnd        string
	AddWorkDurationH  string
	AddWorkDurationM  string
	AddWorkProjectID  int64
	AddWorkComment    string
	AddWorkMode       string
	EditWork          *WorkEntry
	EditWorkError     string
	EditWorkEnd       string
	EditWorkDurationH string
	EditWorkDurationM string
	EditWorkMode      string
	CSRFToken         string
}
