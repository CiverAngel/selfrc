// Package device reads phone state and pokes the system, using only files
// and stock Android commands available to root.
package device

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// run executes a system command with a timeout and returns trimmed stdout.
func run(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	return strings.TrimSpace(string(out)), err
}

// Prop reads a system property.
func Prop(name string) string {
	v, _ := run(3*time.Second, "/system/bin/getprop", name)
	return v
}

// Model is a human name for the phone, e.g. "Redmi K70".
func Model() string {
	for _, p := range []string{"ro.product.marketname", "ro.vendor.product.marketname", "ro.product.model"} {
		if v := Prop(p); v != "" {
			return v
		}
	}
	return "Android"
}

var nonHost = regexp.MustCompile(`[^a-z0-9-]+`)

// DefaultHostname builds a tailnet name like "selfrc-redmi-k70".
func DefaultHostname(model string) string {
	h := nonHost.ReplaceAllString(strings.ToLower(model), "-")
	h = strings.Trim(h, "-")
	if h == "" {
		h = "phone"
	}
	h = "selfrc-" + h
	if len(h) > 40 {
		h = strings.TrimRight(h[:40], "-")
	}
	return h
}

var sizeRe = regexp.MustCompile(`(Physical|Override) size: (\d+)x(\d+)`)

var screenCache struct {
	sync.Mutex
	w, h int
	at   time.Time
}

// ScreenSize returns the display size in pixels, honouring a size override.
func ScreenSize() (int, int, error) {
	screenCache.Lock()
	defer screenCache.Unlock()
	if screenCache.w > 0 && time.Since(screenCache.at) < time.Minute {
		return screenCache.w, screenCache.h, nil
	}
	out, err := run(5*time.Second, "/system/bin/wm", "size")
	if err != nil {
		return 0, 0, err
	}
	w, h := 0, 0
	for _, m := range sizeRe.FindAllStringSubmatch(out, -1) {
		w, _ = strconv.Atoi(m[2])
		h, _ = strconv.Atoi(m[3])
		if m[1] == "Override" {
			break
		}
	}
	if w == 0 || h == 0 {
		return 0, 0, errors.New("cannot read screen size")
	}
	screenCache.w, screenCache.h, screenCache.at = w, h, time.Now()
	return w, h, nil
}

// Battery returns the charge level and whether it is charging.
func Battery() (level int, charging, ok bool) {
	for _, dir := range []string{"/sys/class/power_supply/battery", "/sys/class/power_supply/Battery"} {
		b, err := os.ReadFile(dir + "/capacity")
		if err != nil {
			continue
		}
		level, err = strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil {
			continue
		}
		st, _ := os.ReadFile(dir + "/status")
		s := strings.TrimSpace(string(st))
		return level, s == "Charging" || s == "Full", true
	}
	return 0, false, false
}

// Unlock wakes the screen and dismisses a lock screen without a password.
func Unlock() error {
	if _, err := run(5*time.Second, "/system/bin/input", "keyevent", "224"); err != nil {
		return err
	}
	_, _ = run(5*time.Second, "/system/bin/wm", "dismiss-keyguard")
	return nil
}

const wakeLockName = "selfrc"

// HoldWakeLock keeps the CPU awake so the network connection survives deep
// sleep. It is a kernel wake lock, so no app is involved.
func HoldWakeLock(on bool) error {
	path := "/sys/power/wake_unlock"
	if on {
		path = "/sys/power/wake_lock"
	}
	return os.WriteFile(path, []byte(wakeLockName), 0)
}

// ProtectFromOOM asks the kernel to never pick this process when memory is low.
func ProtectFromOOM() error {
	return os.WriteFile("/proc/self/oom_score_adj", []byte("-1000"), 0)
}

// Notify posts (or replaces) a status notification from the shell user.
// It is best effort: some ROMs restrict "cmd notification".
func Notify(tag, title, text string) {
	_, _ = run(5*time.Second, "/system/bin/cmd", "notification", "post", "-S", "bigtext", "-t", title, tag, text)
}

// OpenURL opens a link in the phone's default browser.
func OpenURL(url string) error {
	_, err := run(5*time.Second, "/system/bin/am", "start", "-a", "android.intent.action.VIEW", "-d", url)
	return err
}
