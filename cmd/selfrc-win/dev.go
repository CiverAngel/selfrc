//go:build windows && selfrcdev

// Dev mode exists only in builds with -tags selfrcdev (testing on this
// computer in a local browser).
// It serves the console on a loopback address without Tailscale; the
// passcode is still required. Release builds do not contain this file.

package main

import (
	"context"
	"errors"
	"flag"
	"net"
	"strings"

	"selfrc/internal/web"
)

func init() {
	devListen = func(fs *flag.FlagSet) *string {
		return fs.String("dev-listen", "", "DEV ONLY: serve the console on this loopback address without Tailscale")
	}
}

func devSetup(addr string, deps *web.Deps) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, errors.New("dev listener must be on a loopback address")
	}
	deps.Identify = func(ctx context.Context, remote string) (web.Identity, error) {
		return web.Identity{NodeID: "dev", NodeName: "调试浏览器", User: "dev", IP: "127.0.0.1"}, nil
	}
	deps.HostAllowed = func(h string) bool {
		if hh, _, err := net.SplitHostPort(h); err == nil {
			h = hh
		}
		return h == "127.0.0.1" || strings.EqualFold(h, "localhost")
	}
	deps.Route = func(context.Context, string) string { return "直连 · 调试" }
	return net.Listen("tcp", addr)
}
