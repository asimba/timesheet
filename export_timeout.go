package main

import (
	"errors"
	"log"
	"net/http"
	"time"
)

const exportWriteTimeout = 10 * time.Minute

func withExportWriteTimeout(next authedHandler) authedHandler {
	return func(w http.ResponseWriter, r *http.Request, s Session) {
		rc := http.NewResponseController(w)
		if err := rc.SetWriteDeadline(time.Now().Add(exportWriteTimeout)); err != nil {
			if !errors.Is(err, http.ErrNotSupported) {
				log.Printf("withExportWriteTimeout: не удалось установить write deadline: %v", err)
			}
		}
		next(w, r, s)
	}
}
