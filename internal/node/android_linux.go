//go:build linux

package node

// Make a raw linux binary work on Android: interface discovery without
// netlink, DNS without resolv.conf, Android's CA store. It is inert on
// regular Linux.
import _ "tailscale.com/feature/androidbin"
