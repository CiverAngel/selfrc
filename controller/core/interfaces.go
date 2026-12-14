package core

import (
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"tailscale.com/net/netmon"
)

// InterfaceSource is implemented by the Android app. Android forbids app
// processes from listing network interfaces over netlink, so Go's
// net.Interfaces fails with "netlinkrib: permission denied" and Tailscale
// cannot find a path. Java lists them with java.net.NetworkInterface instead
// (the official Tailscale Android app does the same).
type InterfaceSource interface {
	// Interfaces returns one line per interface:
	//   name index mtu up multicast loopback pointtopoint | 192.168.1.5/24 fe80::1/64
	Interfaces() string
}

// SetInterfaceSource must be called before Start on Android. iOS does not
// need it.
func SetInterfaceSource(src InterfaceSource) {
	netmon.RegisterInterfaceGetter(func() ([]netmon.Interface, error) {
		return parseInterfaces(src.Interfaces())
	})
}

func parseInterfaces(s string) ([]netmon.Interface, error) {
	var out []netmon.Interface
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		head, addrs, _ := strings.Cut(line, "|")
		f := strings.Fields(head)
		if len(f) != 7 {
			return nil, fmt.Errorf("bad interface line %q", line)
		}
		index, err1 := strconv.Atoi(f[1])
		mtu, err2 := strconv.Atoi(f[2])
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("bad interface line %q", line)
		}
		ni := &net.Interface{Index: index, MTU: mtu, Name: f[0]}
		for i, flag := range []net.Flags{net.FlagUp | net.FlagRunning, net.FlagMulticast, net.FlagLoopback, net.FlagPointToPoint} {
			if f[3+i] == "true" {
				ni.Flags |= flag
			}
		}
		iface := netmon.Interface{Interface: ni, AltAddrs: []net.Addr{}}
		for _, a := range strings.Fields(addrs) {
			if i := strings.IndexByte(a, '%'); i >= 0 { // fe80::1%wlan0/64
				if j := strings.IndexByte(a, '/'); j > i {
					a = a[:i] + a[j:]
				}
			}
			p, err := netip.ParsePrefix(a)
			if err != nil {
				continue
			}
			iface.AltAddrs = append(iface.AltAddrs, &net.IPNet{
				IP:   p.Addr().AsSlice(),
				Mask: net.CIDRMask(p.Bits(), p.Addr().BitLen()),
			})
		}
		out = append(out, iface)
	}
	return out, nil
}
