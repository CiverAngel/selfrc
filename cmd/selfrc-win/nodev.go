//go:build windows && !selfrcdev

package main

import (
	"errors"
	"net"

	"selfrc/internal/web"
)

func devSetup(string, *web.Deps) (net.Listener, error) {
	return nil, errors.New("not a dev build")
}
