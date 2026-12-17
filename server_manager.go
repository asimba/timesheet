package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

type managedServer struct {
	addr       string
	handler    http.Handler
	alive      atomic.Bool
	stop       chan struct{}
	stopOnce   sync.Once
	done       chan struct{}
	firstDone  chan struct{}
	firstOnce  sync.Once
	srv        atomic.Pointer[http.Server]
}

func newManagedServer(addr string, handler http.Handler) *managedServer {
	return &managedServer{
		addr:      addr,
		handler:   handler,
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
		firstDone: make(chan struct{}),
	}
}

func (m *managedServer) IsAlive() bool {
	return m.alive.Load()
}

func (m *managedServer) waitFirstAttempt() {
	<-m.firstDone
}

func (m *managedServer) markFirstAttempt() {
	m.firstOnce.Do(func() {
		close(m.firstDone)
	})
}

func (m *managedServer) Start(ctx context.Context, onStateChange func()) {
	go func() {
		defer close(m.done)
		backoff := time.Second
		const maxBackoff = time.Minute
		firstTry := true
		for {
			select {
			case <-m.stop:
				return
			case <-ctx.Done():
				return
			default:
			}
			ln, err := net.Listen("tcp", m.addr)
			if err != nil {
				log.Printf("не удалось привязаться к %s: %v (повтор через %s)", m.addr, err, backoff)
				if firstTry {
					m.markFirstAttempt()
					firstTry = false
				}
				select {
				case <-m.stop:
					return
				case <-ctx.Done():
					return
				case <-time.After(backoff):
				}
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
				continue
			}
			if firstTry {
				m.markFirstAttempt()
				firstTry = false
			}
			srv := &http.Server{
				Addr:              m.addr,
				Handler:           m.handler,
				ReadTimeout:       15 * time.Second,
				ReadHeaderTimeout: 5 * time.Second,
				WriteTimeout:      60 * time.Second,
				IdleTimeout:       120 * time.Second,
			}
			m.srv.Store(srv)
			wasAlive := m.alive.Swap(true)
			if !wasAlive && onStateChange != nil {
				onStateChange()
			}
			log.Printf("Сервер запущен: http://%s", m.addr)
			backoff = time.Second
			err = srv.Serve(ln)
			m.srv.Store(nil)
			m.alive.Store(false)
			if onStateChange != nil {
				onStateChange()
			}
			if errors.Is(err, http.ErrServerClosed) {
				return
			}
			log.Printf("HTTP-сервер %s завершился с ошибкой: %v (перезапуск через %s)", m.addr, err, backoff)
			select {
			case <-m.stop:
				return
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}()
}

func (m *managedServer) Shutdown(ctx context.Context) error {
	m.stopOnce.Do(func() {
		close(m.stop)
	})
	if srv := m.srv.Load(); srv != nil {
		if err := srv.Shutdown(ctx); err != nil {
			_ = srv.Close()
			return err
		}
	}
	select {
	case <-m.done:
	case <-ctx.Done():
	}
	return nil
}