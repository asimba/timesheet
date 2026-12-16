package main

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
)

func isIP(s string) bool {
	return net.ParseIP(s) != nil
}

func ipInNets(ip net.IP, nets []*net.IPNet) bool {
	for _, n := range nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func remoteHost(r *http.Request) string {
	addr := strings.TrimSpace(r.RemoteAddr)
	if addr == "" {
		return ""
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		if isIP(addr) {
			return addr
		}
		return ""
	}
	if isIP(host) {
		return host
	}
	return ""
}

func (a *App) clientIP(r *http.Request) string {
	if r == nil {
		return "unknown"
	}
	remote := remoteHost(r)
	if remote == "" {
		return "unknown"
	}
	remoteIP := net.ParseIP(remote)
	if remoteIP == nil {
		return "unknown"
	}
	if len(a.cfg.TrustedNets) == 0 || !ipInNets(remoteIP, a.cfg.TrustedNets) {
		return remote
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		parts := strings.Split(xff, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			candidate := strings.TrimSpace(parts[i])
			if candidate == "" {
				continue
			}
			ip := net.ParseIP(candidate)
			if ip == nil {
				continue
			}
			if ipInNets(ip, a.cfg.TrustedNets) {
				continue
			}
			return candidate
		}
	}
	if xrip := strings.TrimSpace(r.Header.Get("X-Real-IP")); xrip != "" {
		if ip := net.ParseIP(xrip); ip != nil && !ipInNets(ip, a.cfg.TrustedNets) {
			return xrip
		}
	}
	return remote
}

func sanitizeLogValue(s string) string {
	if s == "" {
		return s
	}
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' {
			return ' '
		}
		return r
	}, s)
}

func (a *App) auditOK(r *http.Request, user, action, target string) {
	log.Printf("[AUDIT] ip=%s user=%s action=%s target=%s result=ok",
		a.clientIP(r), sanitizeLogValue(user), sanitizeLogValue(action), sanitizeLogValue(target))
}

func (a *App) auditFail(r *http.Request, user, action, target, reason string) {
	log.Printf("[AUDIT] ip=%s user=%s action=%s target=%s result=fail reason=%s",
		a.clientIP(r), sanitizeLogValue(user), sanitizeLogValue(action), sanitizeLogValue(target), sanitizeLogValue(reason))
}

func (a *App) auditFailF(r *http.Request, user, action, target, format string, args ...any) {
	a.auditFail(r, user, action, target, fmt.Sprintf(format, args...))
}

func targetGroup(id int64, name string) string {
	if id == 0 {
		return fmt.Sprintf("group(name=%q)", name)
	}
	return fmt.Sprintf("group(id=%d, name=%q)", id, name)
}

func targetProject(id int64, name, code string) string {
	if id == 0 {
		return fmt.Sprintf("project(name=%q, code=%q)", name, code)
	}
	return fmt.Sprintf("project(id=%d, name=%q, code=%q)", id, name, code)
}

func targetEmployee(id int64, login string) string {
	if id == 0 {
		return fmt.Sprintf("employee(login=%q)", login)
	}
	return fmt.Sprintf("employee(id=%d, login=%q)", id, login)
}

func (a *App) auditOKWorkEntry(r *http.Request, user, action string, id, employeeID, projectID int64, workDate, startTime string, duration int64) {
	log.Printf("[AUDIT] ip=%s user=%s action=%s target=work_entry(id=%d, employee_id=%d, project_id=%d, date=%s, start=%s, duration_min=%d) result=ok",
		a.clientIP(r), sanitizeLogValue(user), sanitizeLogValue(action), id, employeeID, projectID,
		sanitizeLogValue(workDate), sanitizeLogValue(startTime), duration)
}

func (a *App) auditFailWorkEntry(r *http.Request, user, action, target, reason string) {
	log.Printf("[AUDIT] ip=%s user=%s action=%s target=%s result=fail reason=%s",
		a.clientIP(r), sanitizeLogValue(user), sanitizeLogValue(action), sanitizeLogValue(target), sanitizeLogValue(reason))
}

func (a *App) auditFailWorkEntryF(r *http.Request, user, action, target, format string, args ...any) {
	log.Printf("[AUDIT] ip=%s user=%s action=%s target=%s result=fail reason=%s",
		a.clientIP(r), sanitizeLogValue(user), sanitizeLogValue(action), sanitizeLogValue(target),
		sanitizeLogValue(fmt.Sprintf(format, args...)))
}