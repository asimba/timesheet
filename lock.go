package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
)

type fileLocker interface {
	TryLock() (bool, error)
	Unlock() error
	WriteFile(data []byte) error
	Close() error
}

type lockFile struct {
	path   string
	locker fileLocker
}

func acquireLock(path string) (*lockFile, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("не удалось создать каталог для lock-файла %q: %w", path, err)
		}
	}
	locker, err := newFileLocker(path)
	if err != nil {
		return nil, fmt.Errorf("не удалось открыть lock-файл %q: %w", path, err)
	}
	locked, err := locker.TryLock()
	if err != nil {
		_ = locker.Close()
		return nil, fmt.Errorf("не удалось заблокировать %q: %w", path, err)
	}
	if !locked {
		data, _ := os.ReadFile(path)
		_ = locker.Close()
		return nil, fmt.Errorf("lock-файл %q уже заблокирован другим экземпляром приложения.\n"+
			"Содержимое lock-файла:\n%s\n"+
			"Если приложение не запущено (аварийное завершение), блокировка должна сняться автоматически; "+
			"если файл всё же мешает — удалите его вручную: rm %q",
			path, string(data), path)
	}
	content := fmt.Sprintf("pid=%d\nstarted=%s\nhost=%s\n",
		os.Getpid(), time.Now().Format(time.RFC3339), hostnameOrUnknown())
	if err := locker.WriteFile([]byte(content)); err != nil {
		_ = locker.Unlock()
		_ = locker.Close()
		return nil, fmt.Errorf("не удалось записать в lock-файл %q: %w", path, err)
	}
	log.Printf("lock-файл создан: %s (pid=%d)", path, os.Getpid())
	return &lockFile{path: path, locker: locker}, nil
}

func (l *lockFile) Release() {
	if l == nil || l.locker == nil {
		return
	}
	if err := l.locker.Unlock(); err != nil {
		log.Printf("lock-файл: не удалось снять блокировку %q: %v", l.path, err)
	}
	if err := l.locker.Close(); err != nil {
		log.Printf("lock-файл: не удалось закрыть %q: %v", l.path, err)
	}
	if err := os.Remove(l.path); err != nil && !os.IsNotExist(err) {
		log.Printf("lock-файл: не удалось удалить %q: %v", l.path, err)
		return
	}
	log.Printf("lock-файл удалён: %s", l.path)
}

func hostnameOrUnknown() string {
	h, err := os.Hostname()
	if err != nil {
		return "unknown"
	}
	return h
}
