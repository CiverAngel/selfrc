package core

import (
	"net"
	"testing"
)

func TestTitle(t *testing.T) {
	for in, want := range map[string]string{
		"selfrc-redmi-k40-gaming": "Redmi K40 Gaming",
		"selfrc-pixel":            "Pixel",
		"selfrc-":                 "selfrc-",
	} {
		if got := Title(in); got != want {
			t.Errorf("Title(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseInterfaces(t *testing.T) {
	in := "wlan0 30 1500 true true false false | 192.168.1.5/24 fe80::1%wlan0/64\n" +
		"lo 1 65536 true false true false | 127.0.0.1/8\n" +
		"rmnet0 12 1400 false false false true |\n"
	got, err := parseInterfaces(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d interfaces", len(got))
	}
	w := got[0]
	if w.Name != "wlan0" || w.Index != 30 || w.MTU != 1500 || w.Flags&net.FlagUp == 0 || w.Flags&net.FlagMulticast == 0 {
		t.Errorf("wlan0 = %+v", *w.Interface)
	}
	addrs, _ := w.Addrs()
	if len(addrs) != 2 || addrs[0].String() != "192.168.1.5/24" || addrs[1].String() != "fe80::1/64" {
		t.Errorf("wlan0 addrs = %v", addrs)
	}
	if !got[1].IsLoopback() {
		t.Error("lo not loopback")
	}
	if got[2].IsUp() || got[2].Flags&net.FlagPointToPoint == 0 {
		t.Errorf("rmnet0 = %+v", *got[2].Interface)
	}
	if _, err := parseInterfaces("broken line"); err == nil {
		t.Error("bad line accepted")
	}
}

func TestProxyPortStable(t *testing.T) {
	a, b := proxyPort("selfrc-a.tail1234.ts.net"), proxyPort("selfrc-a.tail1234.ts.net")
	if a != b || a < 21000 || a >= 41000 {
		t.Errorf("port %d %d", a, b)
	}
}

func TestStartRefusesPhoneName(t *testing.T) {
	if err := Start(t.TempDir(), "selfrc-oops"); err == nil {
		t.Error("app accepted a phone hostname")
	}
}
