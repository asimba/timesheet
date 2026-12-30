//go:build windows

package main

import (
	"os"

	"golang.org/x/sys/windows"
)

type windowsFileLocker struct {
	f *os.File
}

func newFileLocker(path string) (fileLocker, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	return &windowsFileLocker{f: f}, nil
}

func (w *windowsFileLocker) TryLock() (bool, error) {
	ol := new(windows.Overlapped)
	err := windows.LockFileEx(
		windows.Handle(w.f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0,
		1,
		0,
		ol,
	)
	if err == nil {
		return true, nil
	}
	if err == windows.ERROR_LOCK_VIOLATION {
		return false, nil
	}
	return false, err
}

func (w *windowsFileLocker) Unlock() error {
	ol := new(windows.Overlapped)
	return windows.UnlockFileEx(windows.Handle(w.f.Fd()), 0, 1, 0, ol)
}

func (w *windowsFileLocker) WriteFile(data []byte) error {
	if err := w.f.Truncate(0); err != nil {
		return err
	}
	if _, err := w.f.Seek(0, 0); err != nil {
		return err
	}
	_, err := w.f.Write(data)
	return err
}

func (w *windowsFileLocker) Close() error {
	return w.f.Close()
}
