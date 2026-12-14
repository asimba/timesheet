package main

import (
	"net/http"
	"time"
)

const exportWriteTimeout = 10 * time.Minute

func withExportWriteTimeout(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rc := http.NewResponseController(w)
		if err := rc.SetWriteDeadline(time.Now().Add(exportWriteTimeout)); err != nil {
			// не удалось установить дедлайн — работаем с дефолтным
		}
		next(w, r)
	}
}