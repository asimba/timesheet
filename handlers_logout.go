package main

import (
	"net/http"
)

func (a *App) logoutHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if user, ok := a.currentUser(r); ok {
		a.auditOK(r, user, "logout", "session")
		if err := forgetUserDevices(a.db, user); err != nil {
			a.auditFailF(r, user, "logout_all_devices", "devices", "db_error: %v", err)
		} else {
			a.auditOK(r, user, "logout_all_devices", "devices")
		}
	}
	a.destroySession(w, r)
	http.SetCookie(w, &http.Cookie{
		Name:     deviceCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
