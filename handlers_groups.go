package main

import (
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type configParams struct {
	groupsDir        string
	groupsPage       int
	projectsSort     string
	projectsDir      string
	projectsPage     int
	projectsSearch   string
	employeesSort    string
	employeesDir     string
	employeesPage    int
	employeesGroupID int64
	employeesSearch  string
}

func configParamsFromQuery(r *http.Request) configParams {
	return configParams{
		groupsDir:        normalizeGroupsDir(r.URL.Query().Get("groups_dir")),
		groupsPage:       normalizeGroupsPage(r.URL.Query().Get("groups_page")),
		projectsSort:     normalizeProjectsSort(r.URL.Query().Get("projects_sort")),
		projectsDir:      normalizeProjectsDir(r.URL.Query().Get("projects_dir")),
		projectsPage:     normalizeProjectsPage(r.URL.Query().Get("projects_page")),
		projectsSearch:   normalizeProjectsSearch(r.URL.Query().Get("projects_search")),
		employeesSort:    normalizeEmployeesSort(r.URL.Query().Get("employees_sort")),
		employeesDir:     normalizeEmployeesDir(r.URL.Query().Get("employees_dir")),
		employeesPage:    normalizeEmployeesPage(r.URL.Query().Get("employees_page")),
		employeesGroupID: normalizeEmployeesGroupID(r.URL.Query().Get("employees_group_id")),
		employeesSearch:  normalizeEmployeesSearch(r.URL.Query().Get("employees_search")),
	}
}

func configRedirectURL(p configParams) string {
	v := url.Values{}
	v.Set("groups_dir", p.groupsDir)
	v.Set("groups_page", strconv.Itoa(p.groupsPage))
	v.Set("projects_sort", p.projectsSort)
	v.Set("projects_dir", p.projectsDir)
	v.Set("projects_page", strconv.Itoa(p.projectsPage))
	v.Set("projects_search", p.projectsSearch)
	v.Set("employees_sort", p.employeesSort)
	v.Set("employees_dir", p.employeesDir)
	v.Set("employees_page", strconv.Itoa(p.employeesPage))
	v.Set("employees_group_id", strconv.FormatInt(p.employeesGroupID, 10))
	v.Set("employees_search", p.employeesSearch)
	return "/config?" + v.Encode()
}

func (a *App) addGroupHandler(w http.ResponseWriter, r *http.Request) {
	s, ok := sessionFromContext(r)
	if !ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	user := s.User
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	params := configParamsFromQuery(r)
	name := strings.TrimSpace(r.FormValue("name"))
	target := targetGroup(0, name)
	reRenderWithError := func(errMsg string) {
		a.renderConfigError(w, r, user, params, func(d *ConfigPageData) {
			d.GroupError = errMsg
		})
	}
	if name == "" {
		a.auditFail(r, user, "create", target, "empty_name")
		reRenderWithError("Наименование не может быть пустым")
		return
	}
	if len([]rune(name)) > 200 {
		a.auditFail(r, user, "create", target, "name_too_long")
		reRenderWithError("Наименование слишком длинное (макс. 200 символов)")
		return
	}
	id, err := addGroup(a.db, name)
	switch {
	case err == nil:
		a.auditOK(r, user, "create", targetGroup(id, name))
		http.Redirect(w, r, configRedirectURL(params), http.StatusSeeOther)
	case errors.Is(err, errDuplicateGroup):
		a.auditFail(r, user, "create", target, "duplicate_name")
		reRenderWithError("Группа с таким наименованием уже существует")
	default:
		log.Printf("ошибка вставки группы: %v", err)
		a.auditFailF(r, user, "create", target, "db_error: %v", err)
		reRenderWithError("Не удалось сохранить группу")
	}
}

func (a *App) editGroupHandler(w http.ResponseWriter, r *http.Request) {
	s, ok := sessionFromContext(r)
	if !ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	user := s.User
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	params := configParamsFromQuery(r)
	idStr := strings.TrimSpace(r.FormValue("id"))
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		a.auditFail(r, user, "update", "group(id="+idStr+")", "invalid_id")
		a.renderConfigError(w, r, user, params, func(d *ConfigPageData) {
			d.PageError = "Некорректный идентификатор группы"
		})
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	target := targetGroup(id, name)
	reRenderWithEdit := func(errMsg string) {
		a.renderConfigError(w, r, user, params, func(d *ConfigPageData) {
			d.EditGroup = &Group{ID: id, Name: name}
			d.EditGroupError = errMsg
		})
	}
	if name == "" {
		a.auditFail(r, user, "update", target, "empty_name")
		reRenderWithEdit("Наименование не может быть пустым")
		return
	}
	if len([]rune(name)) > 200 {
		a.auditFail(r, user, "update", target, "name_too_long")
		reRenderWithEdit("Наименование слишком длинное (макс. 200 символов)")
		return
	}
	err = updateGroup(a.db, Group{ID: id, Name: name})
	switch {
	case err == nil:
		a.auditOK(r, user, "update", target)
		http.Redirect(w, r, configRedirectURL(params), http.StatusSeeOther)
	case errors.Is(err, errDuplicateGroup):
		a.auditFail(r, user, "update", target, "duplicate_name")
		reRenderWithEdit("Группа с таким наименованием уже существует")
	case errors.Is(err, errGroupNotFound):
		a.auditFail(r, user, "update", target, "not_found")
		a.renderConfigError(w, r, user, params, func(d *ConfigPageData) {
			d.PageError = "Группа не найдена"
		})
	default:
		log.Printf("ошибка обновления группы: %v", err)
		a.auditFailF(r, user, "update", target, "db_error: %v", err)
		reRenderWithEdit("Не удалось сохранить изменения")
	}
}

func (a *App) deleteGroupHandler(w http.ResponseWriter, r *http.Request) {
	s, ok := sessionFromContext(r)
	if !ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	user := s.User
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	params := configParamsFromQuery(r)
	idStr := strings.TrimSpace(r.FormValue("id"))
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		a.auditFail(r, user, "delete", "group(id="+idStr+")", "invalid_id")
		a.renderConfigError(w, r, user, params, func(d *ConfigPageData) {
			d.PageError = "Некорректный идентификатор группы"
		})
		return
	}
	g, err := getGroup(a.db, id)
	if err != nil {
		if errors.Is(err, errGroupNotFound) {
			a.auditFail(r, user, "delete", targetGroup(id, ""), "not_found")
			a.renderConfigError(w, r, user, params, func(d *ConfigPageData) {
				d.PageError = "Группа не найдена"
			})
			return
		}
		log.Printf("ошибка чтения группы: %v", err)
		a.auditFailF(r, user, "delete", targetGroup(id, ""), "db_error: %v", err)
		a.renderConfigError(w, r, user, params, func(d *ConfigPageData) {
			d.PageError = "Не удалось удалить группу"
		})
		return
	}
	target := targetGroup(g.ID, g.Name)
	err = deleteGroup(a.db, id)
	switch {
	case err == nil:
		a.auditOK(r, user, "delete", target)
		http.Redirect(w, r, configRedirectURL(params), http.StatusSeeOther)
	case errors.Is(err, errGroupHasEmployees):
		a.auditFail(r, user, "delete", target, "has_employees")
		a.renderConfigError(w, r, user, params, func(d *ConfigPageData) {
			d.PageError = "Нельзя удалить отдел: к нему прикреплены сотрудники"
		})
	case errors.Is(err, errGroupNotFound):
		a.auditFail(r, user, "delete", target, "not_found")
		a.renderConfigError(w, r, user, params, func(d *ConfigPageData) {
			d.PageError = "Группа не найдена"
		})
	default:
		log.Printf("ошибка удаления группы: %v", err)
		a.auditFailF(r, user, "delete", target, "db_error: %v", err)
		a.renderConfigError(w, r, user, params, func(d *ConfigPageData) {
			d.PageError = "Не удалось удалить группу"
		})
	}
}