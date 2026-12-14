//go:build linux

package main

import (
	"os"
	"syscall"
)

// lockFile takes an exclusive lock so only one daemon runs at a time.
func lockFile(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// startDetached starts a program in its own session, not waiting for it.
func startDetached(name string, args ...string) error {
	attr := &os.ProcAttr{Dir: "/", Files: []*os.File{nil, nil, nil}, Sys: &syscall.SysProcAttr{Setsid: true}}
	p, err := os.StartProcess(name, append([]string{name}, args...), attr)
	if err != nil {
		return err
	}
	return p.Release()
}
