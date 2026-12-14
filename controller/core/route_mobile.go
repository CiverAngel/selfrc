//go:build android || ios

package core

import "tailscale.com/net/netmon"

func setDefaultRoute(ifName string) { netmon.UpdateLastKnownDefaultRouteInterface(ifName) }
