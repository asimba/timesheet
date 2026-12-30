package main

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"strconv"

	"golang.org/x/crypto/bcrypt"
)

const loginCSRFCookieName = "csrf_login"

func newLoginCSRFToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (a *App) ensureLoginCSRFCookie(w http.ResponseWriter, r *http.Request) (string, error) {
	if c, err := r.Cookie(loginCSRFCookieName); err == nil && c.Value != "" {
		return c.Value, nil
	}
	token, err := newLoginCSRFToken()
	if err != nil {
		return "", err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     loginCSRFCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   60 * 60 * 24,
	})
	return token, nil
}

func (a *App) validateLoginCSRF(r *http.Request) bool {
	c, err := r.Cookie(loginCSRFCookieName)
	if err != nil || c.Value == "" {
		return false
	}
	formToken := r.FormValue("csrf_token")
	if formToken == "" {
		return false
	}
	if len(formToken) != len(c.Value) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(formToken), []byte(c.Value)) == 1
}

func (a *App) loginHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		if s, ok := a.currentSession(w, r, a.cfg.SessionTTLMinutes*60); ok {
			redirectByRole(w, r, s.Role)
			return
		}
		deviceID, err := getOrCreateDeviceID(w, r)
		if err != nil {
			log.Printf("не удалось создать device_id: %v", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		login, err := findUserDevice(a.db, deviceID)
		if err == nil && login != "" {
			for _, admin := range a.cfg.Admins {
				if login == admin.User {
					if err := a.setSession(w, r, Session{User: admin.User, Role: RoleAdmin}, a.cfg.SessionTTLMinutes*60); err != nil {
						log.Printf("не удалось создать сессию: %v", err)
						http.Error(w, "Internal Server Error", http.StatusInternalServerError)
						return
					}
					a.auditOK(r, admin.User, "login_device", "session role=admin")
					http.Redirect(w, r, "/config", http.StatusSeeOther)
					return
				}
			}
			emp, err := getEmployeeByLogin(a.db, login)
			if err == nil {
				if err := a.setSession(w, r, Session{User: emp.Login, Role: RoleEmployee, EmployeeID: emp.ID}, a.cfg.SessionTTLMinutes*60); err != nil {
					log.Printf("не удалось создать сессию: %v", err)
					http.Error(w, "Internal Server Error", http.StatusInternalServerError)
					return
				}
				a.auditOK(r, emp.Login, "login_device", "session role=employee")
				http.Redirect(w, r, "/timesheets", http.StatusSeeOther)
				return
			}
		}
		csrfToken, err := a.ensureLoginCSRFCookie(w, r)
		if err != nil {
			log.Printf("не удалось создать csrf_login: %v", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := a.tmpl.Login.Execute(w, LoginData{
			WorkEntriesEditDays: a.cfg.WorkEntriesEditDays,
			CSRFToken:           csrfToken,
		}); err != nil {
			log.Printf("ошибка рендера login: %v", err)
		}
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if !a.validateLoginCSRF(r) {
		a.auditFail(r, "", "login", "session", "invalid_csrf")
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	username := r.FormValue("username")
	password := r.FormValue("password")
	if username == "" || password == "" {
		a.auditFail(r, username, "login", "session", "empty_credentials")
		csrfToken, _ := a.ensureLoginCSRFCookie(w, r)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		a.tmpl.Login.Execute(w, LoginData{
			Error:               "Заполните все поля",
			WorkEntriesEditDays: a.cfg.WorkEntriesEditDays,
			CSRFToken:           csrfToken,
		})
		return
	}
	ip := a.clientIP(r)
	if blocked, retryAfter := a.login.Check(ip, username); blocked {
		a.auditFail(r, username, "login", "session", "rate_limited")
		w.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())))
		http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
		return
	}
	for _, admin := range a.cfg.Admins {
		if username == admin.User {
			if constantTimeEqual(password, admin.Password) {
				if err := a.setSession(w, r, Session{User: admin.User, Role: RoleAdmin}, a.cfg.SessionTTLMinutes*60); err != nil {
					log.Printf("не удалось создать сессию: %v", err)
					http.Error(w, "Internal Server Error", http.StatusInternalServerError)
					return
				}
				deviceID, err := getOrCreateDeviceID(w, r)
				if err != nil {
					log.Printf("не удалось создать device_id: %v", err)
				} else {
					prevOwner, ownerErr := getUserDeviceOwner(a.db, deviceID)
					if ownerErr != nil {
						log.Printf("не удалось прочитать владельца device_id: %v", ownerErr)
					}
					if err := rememberUserDevice(a.db, admin.User, deviceID); err != nil {
						log.Printf("не удалось запомнить устройство: %v", err)
					} else if ownerErr == nil && prevOwner != "" && prevOwner != admin.User {
						a.auditOK(r, admin.User, "device_rebind",
							"device_id="+deviceID+" prev_owner="+prevOwner)
					}
				}
				a.login.Reset(ip, username)
				a.auditOK(r, admin.User, "login", "session role=admin")
				http.Redirect(w, r, "/config", http.StatusSeeOther)
				return
			}
			a.login.RecordFailure(ip, username)
			a.auditFail(r, username, "login", "session", "invalid_credentials")
			csrfToken, _ := a.ensureLoginCSRFCookie(w, r)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			a.tmpl.Login.Execute(w, LoginData{
				Error:               "Неверное имя пользователя или пароль",
				WorkEntriesEditDays: a.cfg.WorkEntriesEditDays,
				CSRFToken:           csrfToken,
			})
			return
		}
	}
	emp, err := getEmployeeByLogin(a.db, username)
	if err != nil {
		if errors.Is(err, errEmployeeNotFound) {
			bcrypt.CompareHashAndPassword(dummyBcryptHash, []byte(password))
			a.login.RecordFailure(ip, username)
			a.auditFail(r, username, "login", "session", "invalid_credentials")
			csrfToken, _ := a.ensureLoginCSRFCookie(w, r)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			a.tmpl.Login.Execute(w, LoginData{
				Error:               "Неверное имя пользователя или пароль",
				WorkEntriesEditDays: a.cfg.WorkEntriesEditDays,
				CSRFToken:           csrfToken,
			})
			return
		}
		log.Printf("ошибка чтения сотрудника при логине: %v", err)
		a.auditFailF(r, username, "login", "session", "db_error: %v", err)
		csrfToken, _ := a.ensureLoginCSRFCookie(w, r)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		a.tmpl.Login.Execute(w, LoginData{
			Error:               "Неверное имя пользователя или пароль",
			WorkEntriesEditDays: a.cfg.WorkEntriesEditDays,
			CSRFToken:           csrfToken,
		})
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(emp.PasswordHash), []byte(password)); err != nil {
		a.login.RecordFailure(ip, username)
		a.auditFail(r, username, "login", "session", "invalid_credentials")
		csrfToken, _ := a.ensureLoginCSRFCookie(w, r)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		a.tmpl.Login.Execute(w, LoginData{
			Error:               "Неверное имя пользователя или пароль",
			WorkEntriesEditDays: a.cfg.WorkEntriesEditDays,
			CSRFToken:           csrfToken,
		})
		return
	}
	if err := a.setSession(w, r, Session{User: emp.Login, Role: RoleEmployee, EmployeeID: emp.ID}, a.cfg.SessionTTLMinutes*60); err != nil {
		log.Printf("не удалось создать сессию: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	deviceID, err := getOrCreateDeviceID(w, r)
	if err != nil {
		log.Printf("не удалось создать device_id: %v", err)
	} else {
		prevOwner, ownerErr := getUserDeviceOwner(a.db, deviceID)
		if ownerErr != nil {
			log.Printf("не удалось прочитать владельца device_id: %v", ownerErr)
		}
		if err := rememberUserDevice(a.db, emp.Login, deviceID); err != nil {
			log.Printf("не удалось запомнить устройство: %v", err)
		} else if ownerErr == nil && prevOwner != "" && prevOwner != emp.Login {
			a.auditOK(r, emp.Login, "device_rebind",
				"device_id="+deviceID+" prev_owner="+prevOwner)
		}
	}
	a.login.Reset(ip, username)
	a.auditOK(r, emp.Login, "login", "session role=employee")
	http.Redirect(w, r, "/timesheets", http.StatusSeeOther)
}

func getUserDeviceOwner(db *sql.DB, deviceID string) (string, error) {
	var login string
	err := db.QueryRow(`SELECT user_login FROM user_devices WHERE device_id = ?`, deviceID).Scan(&login)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return login, nil
}

func redirectByRole(w http.ResponseWriter, r *http.Request, role Role) {
	switch role {
	case RoleAdmin:
		http.Redirect(w, r, "/config", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/timesheets", http.StatusSeeOther)
	}
}

var dummyBcryptHash = []byte("$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy")
