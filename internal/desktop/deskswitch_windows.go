//go:build windows

package desktop

import (
	"time"
	"unsafe"

	"selfrc/internal/winapi"
)

// Windows has more than one desktop: the normal one ("Default"), and
// "Winlogon" for the lock screen, the sign-in screen and the
// "allow changes?" prompts. Screen capture and SendInput only work on the
// desktop that has the input right now, from a thread attached to it.
// Only SYSTEM (the installed service's engine) may open Winlogon; for
// anyone else follow does nothing and the picture stops at the lock screen.

var (
	procOpenInputDesktop   = winapi.NewProc("user32.dll", "OpenInputDesktop")
	procSetThreadDesktop   = winapi.NewProc("user32.dll", "SetThreadDesktop")
	procGetThreadDesktop   = winapi.NewProc("user32.dll", "GetThreadDesktop")
	procCloseDesktop       = winapi.NewProc("user32.dll", "CloseDesktop")
	procGetUserObjectInfo  = winapi.NewProc("user32.dll", "GetUserObjectInformationW")
	procGetCurrentThreadID = winapi.NewProc("kernel32.dll", "GetCurrentThreadId")
	desktopAccess          = uintptr(0x01FF | 0x10000000) // every DESKTOP_* right | GENERIC_ALL
)

// deskFollower keeps one locked OS thread on the input desktop. That thread
// must never go back to Go's pool: whoever uses it must not unlock it.
type deskFollower struct {
	cur  uintptr // the desktop this thread was moved to (0: its own)
	name string
	last time.Time
}

func deskName(h uintptr) string {
	buf := make([]uint16, 64)
	var n uint32
	if procGetUserObjectInfo.Call(h, 2, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), uintptr(unsafe.Pointer(&n))) == 0 { // UOI_NAME
		return ""
	}
	return winapiString(buf)
}

// follow moves the calling (locked) thread to the input desktop if that is
// another one now, and reports whether it moved.
func (f *deskFollower) follow() bool {
	f.last = time.Now()
	h := procOpenInputDesktop.Call(0, 0, desktopAccess)
	if h == 0 {
		return false // not ours to open (not SYSTEM), or in the middle of a switch
	}
	name := deskName(h)
	if f.name == "" {
		f.name = deskName(procGetThreadDesktop.Call(procGetCurrentThreadID.Call()))
	}
	if name == "" || name == f.name {
		procCloseDesktop.Call(h)
		return false
	}
	if procSetThreadDesktop.Call(h) == 0 {
		procCloseDesktop.Call(h)
		return false
	}
	if f.cur != 0 {
		procCloseDesktop.Call(f.cur)
	}
	f.cur, f.name = h, name
	return true
}

// due reports whether it is time to look again (input: at most 4 times a second).
func (f *deskFollower) due() bool { return time.Since(f.last) > 250*time.Millisecond }

// onWinlogon reports whether the thread is on the lock screen / prompt desktop.
func (f *deskFollower) onWinlogon() bool { return f.name == "Winlogon" }

// SendSAS presses Ctrl+Alt+Del. The installed service sets it (only a
// service may do this); otherwise sas.dll is tried directly.
var SendSAS func() error
