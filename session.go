package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"log"
	"net/http"
	"sync"
	"time"
)

type Role string

const (
	RoleAdmin    Role = "admin"
	RoleEmployee Role = "employee"
)

type Session struct {
	User       string
	Role       Role
	EmployeeID int64
	ExpiresAt  time.Time
	IP         string
	UserAgent  string
	CSRFToken  string
}

const deviceCookieName = "device_id"

const extendAuditInterval = 1 * time.Minute

type sessionStore struct {
	mu       sync.RWMutex
	sessions map[string]Session
}

func newSessionStore() *sessionStore {
	return &sessionStore{sessions: make(map[string]Session)}
}

func (s *sessionStore) get(token string) (Session, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sess, ok := s.sessions[token]
	return sess, ok
}

func (s *sessionStore) put(token string, sess Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[token] = sess
}

func (s *sessionStore) delete(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, token)
}

func (s *sessionStore) deleteByUser(user string, role Role) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tok, existing := range s.sessions {
		if existing.User == user && existing.Role == role {
			delete(s.sessions, tok)
		}
	}
}

func (s *sessionStore) deleteByEmployeeID(employeeID int64) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for tok, sess := range s.sessions {
		if sess.EmployeeID == employeeID && sess.Role == RoleEmployee {
			delete(s.sessions, tok)
			n++
		}
	}
	return n
}

func (s *sessionStore) countByEmployeeID(employeeID int64) int {
	now := time.Now()
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, sess := range s.sessions {
		if sess.EmployeeID == employeeID && sess.Role == RoleEmployee && sess.ExpiresAt.After(now) {
			n++
		}
	}
	return n
}

func (s *sessionStore) cleanupExpired() int {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for tok, sess := range s.sessions {
		if now.After(sess.ExpiresAt) {
			delete(s.sessions, tok)
			n++
		}
	}
	return n
}

type ctxKey int

const sessionCtxKey ctxKey = 0

func withSession(r *http.Request, s Session) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), sessionCtxKey, s))
}

func sessionFromContext(r *http.Request) (Session, bool) {
	s, ok := r.Context().Value(sessionCtxKey).(Session)
	return s, ok
}

func newToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func newDeviceID() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func newCSRFToken(sessionToken string) (string, error) {
	salt := make([]byte, 32)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, []byte(sessionToken))
	mac.Write(salt)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func (a *App) setSession(w http.ResponseWriter, r *http.Request, s Session, maxAge int) error {
	token, err := newToken()
	if err != nil {
		return err
	}
	csrf, err := newCSRFToken(token)
	if err != nil {
		return err
	}
	s.CSRFToken = csrf
	ttl := time.Duration(maxAge) * time.Second
	s.ExpiresAt = time.Now().Add(ttl)
	if a.cfg.SessionBindIP {
		s.IP = a.clientIP(r)
	} else {
		s.IP = ""
	}
	s.UserAgent = r.UserAgent()
	a.sessions.deleteByUser(s.User, s.Role)
	a.sessions.put(token, s)
	http.SetCookie(w, &http.Cookie{
		Name:     "session",
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	})
	return nil
}

func (a *App) currentSession(w http.ResponseWriter, r *http.Request, maxAge int) (Session, bool) {
	c, err := r.Cookie("session")
	if err != nil {
		return Session{}, false
	}
	s, ok := a.sessions.get(c.Value)
	if !ok {
		return Session{}, false
	}
	if time.Now().After(s.ExpiresAt) {
		a.sessions.delete(c.Value)
		return Session{}, false
	}
	if s.IP != "" && a.clientIP(r) != s.IP {
		a.sessions.delete(c.Value)
		log.Printf("[AUDIT] ip=%s user=%s action=extend_session target=session result=fail reason=ip_changed",
			sanitizeLogValue(a.clientIP(r)), sanitizeLogValue(s.User))
		return Session{}, false
	}
	if s.UserAgent != "" && r.UserAgent() != s.UserAgent {
		a.sessions.delete(c.Value)
		log.Printf("[AUDIT] ip=%s user=%s action=extend_session target=session result=fail reason=ua_changed",
			sanitizeLogValue(a.clientIP(r)), sanitizeLogValue(s.User))
		return Session{}, false
	}
	now := time.Now()
	shouldAudit := s.ExpiresAt.Sub(now) < time.Duration(maxAge)*time.Second-extendAuditInterval
	s.ExpiresAt = now.Add(time.Duration(maxAge) * time.Second)
	a.sessions.put(c.Value, s)
	if shouldAudit {
		log.Printf("[AUDIT] ip=%s user=%s action=extend_session target=session result=ok",
			sanitizeLogValue(a.clientIP(r)), sanitizeLogValue(s.User))
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "session",
		Value:    c.Value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	})
	return s, true
}

func (a *App) currentUser(r *http.Request) (string, bool) {
	c, err := r.Cookie("session")
	if err != nil {
		return "", false
	}
	s, ok := a.sessions.get(c.Value)
	if !ok || time.Now().After(s.ExpiresAt) {
		return "", false
	}
	return s.User, true
}

func (a *App) destroySession(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie("session"); err == nil {
		a.sessions.delete(c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "session",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func getOrCreateDeviceID(w http.ResponseWriter, r *http.Request) (string, error) {
	if c, err := r.Cookie(deviceCookieName); err == nil && c.Value != "" {
		return c.Value, nil
	}
	id, err := newDeviceID()
	if err != nil {
		return "", err
	}
	const deviceTTL = 30 * 24 * 60 * 60
	http.SetCookie(w, &http.Cookie{
		Name:     deviceCookieName,
		Value:    id,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   deviceTTL,
	})
	return id, nil
}

func (a *App) activeSessionCountByEmployeeID(employeeID int64) int {
	return a.sessions.countByEmployeeID(employeeID)
}

func (a *App) killSessionsByEmployeeID(employeeID int64) int {
	return a.sessions.deleteByEmployeeID(employeeID)
}

func (a *App) startSessionJanitor(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				removed := a.sessions.cleanupExpired()
				if removed > 0 {
					log.Printf("janitor сессий: удалено %d просроченных сессий", removed)
				}
			}
		}
	}()
}

func startUserDevicesJanitor(ctx context.Context, db *sql.DB, interval time.Duration) {
	if interval <= 0 {
		interval = 24 * time.Hour
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				n, err := cleanupExpiredUserDevices(db)
				if err != nil {
					log.Printf("janitor user_devices: ошибка очистки: %v", err)
					continue
				}
				if n > 0 {
					log.Printf("janitor user_devices: удалено %d просроченных записей", n)
				}
			}
		}
	}()
}

func cleanupExpiredUserDevices(db *sql.DB) (int64, error) {
	cutoff := time.Now().UTC().Add(-deviceDBTTL).Format(time.RFC3339)
	res, err := db.Exec(`DELETE FROM user_devices WHERE last_seen < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
