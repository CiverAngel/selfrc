//go:build !linux

package main

import "errors"

func lockFile(path string) (func(), error) { return func() {}, nil }

func startDetached(name string, args ...string) error {
	return errors.New("only supported on the phone")
}
