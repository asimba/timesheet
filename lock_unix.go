//go:build !windows

package main

import (
	"errors"
	"os"
	"syscall"
)

type unixFileLocker struct {
	f *os.File
}

func newFileLocker(path string) (fileLocker, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	return &unixFileLocker{f: f}, nil
}

func (u *unixFileLocker) TryLock() (bool, error) {
	err := syscall.Flock(int(u.f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return false, nil
	}
	return false, err
}

func (u *unixFileLocker) Unlock() error {
	return syscall.Flock(int(u.f.Fd()), syscall.LOCK_UN)
}

func (u *unixFileLocker) WriteFile(data []byte) error {
	if err := u.f.Truncate(0); err != nil {
		return err
	}
	if _, err := u.f.Seek(0, 0); err != nil {
		return err
	}
	_, err := u.f.Write(data)
	return err
}

func (u *unixFileLocker) Close() error {
	return u.f.Close()
}
