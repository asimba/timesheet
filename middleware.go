package main

import (
	"net/http"
)

type authedHandler func(w http.ResponseWriter, r *http.Request, s Session)

func (a *App) requireAuth(next authedHandler) http.HandlerFunc {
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
		next(w, r, s)
	}
}

func (a *App) requireAdmin(next authedHandler) http.HandlerFunc {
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
		next(w, r, s)
	}
}

func (a *App) requirePost(next authedHandler) authedHandler {
	return func(w http.ResponseWriter, r *http.Request, s Session) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		next(w, r, s)
	}
}
