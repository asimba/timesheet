package main

import (
	"net/http"
)

func (a *App) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := sessionFromContext(r); !ok {
			s, okCur := a.currentSession(w, r, a.cfg.SessionTTLMinutes*60)
			if !okCur {
				http.Redirect(w, r, "/", http.StatusSeeOther)
				return
			}
			r = withSession(r, s)
		}
		next(w, r)
	}
}

func (a *App) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s, ok := sessionFromContext(r)
		if !ok {
			var okCur bool
			s, okCur = a.currentSession(w, r, a.cfg.SessionTTLMinutes*60)
			if !okCur {
				http.Redirect(w, r, "/", http.StatusSeeOther)
				return
			}
			r = withSession(r, s)
		}
		if s.Role != RoleAdmin {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}