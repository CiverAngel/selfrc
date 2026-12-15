//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Small Win32 helpers for the windows (app.go, view.go) and the installer.

var (
	user32  = windows.NewLazySystemDLL("user32.dll")
	shell32 = windows.NewLazySystemDLL("shell32.dll")
	ole32   = windows.NewLazySystemDLL("ole32.dll")
	kernel  = windows.NewLazySystemDLL("kernel32.dll")

	procGetWindowLongPtr    = user32.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtr    = user32.NewProc("SetWindowLongPtrW")
	procGetWindowPlacement  = user32.NewProc("GetWindowPlacement")
	procSetWindowPlacement  = user32.NewProc("SetWindowPlacement")
	procSetWindowPos        = user32.NewProc("SetWindowPos")
	procMonitorFromWindow   = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfo      = user32.NewProc("GetMonitorInfoW")
	procShowWindow          = user32.NewProc("ShowWindow")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procIsIconic            = user32.NewProc("IsIconic")
	procEnumWindows         = user32.NewProc("EnumWindows")
	procGetClassName        = user32.NewProc("GetClassNameW")
	procGetWindowText       = user32.NewProc("GetWindowTextW")
	procIsWindowVisible     = user32.NewProc("IsWindowVisible")
	procGetDpiForSystem     = user32.NewProc("GetDpiForSystem")
	procSystemParamsInfo    = user32.NewProc("SystemParametersInfoW")
	procMessageBox          = user32.NewProc("MessageBoxW")
	procShellExecuteEx      = shell32.NewProc("ShellExecuteExW")
	procCoCreateInstance    = ole32.NewProc("CoCreateInstance")
	procAttachConsole       = kernel.NewProc("AttachConsole")
)

const (
	gwlStyle          = ^uintptr(15) // GWL_STYLE (-16)
	wsOverlappedFrame = 0x00CF0000   // WS_OVERLAPPEDWINDOW
	swpNoZOrder       = 0x0004
	swpNoOwnerZOrder  = 0x0200
	swpFrameChanged   = 0x0020
	swpNoMove         = 0x0002
	swpNoSize         = 0x0001
	swpNoActivate     = 0x0010
	swMaximize        = 3
	swRestore         = 9
)

type rect struct{ Left, Top, Right, Bottom int32 }

type monitorInfo struct {
	Size    uint32
	Monitor rect
	Work    rect
	Flags   uint32
}

type windowPlacement struct {
	Length    uint32
	Flags     uint32
	ShowCmd   uint32
	MinPos    [2]int32
	MaxPos    [2]int32
	NormalPos rect
	Device    rect
}

// fullscreen makes a window cover its whole monitor without a frame, and
// back. Only ever called on the window's own thread.
type fullscreen struct {
	on    bool
	style uintptr
	place windowPlacement
}

func (f *fullscreen) set(hwnd uintptr, on bool) {
	if on == f.on {
		return
	}
	if on {
		f.style, _, _ = procGetWindowLongPtr.Call(hwnd, gwlStyle)
		f.place.Length = uint32(unsafe.Sizeof(f.place))
		procGetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&f.place)))
		mon, _, _ := procMonitorFromWindow.Call(hwnd, 2) // MONITOR_DEFAULTTONEAREST
		mi := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
		procGetMonitorInfo.Call(mon, uintptr(unsafe.Pointer(&mi)))
		procSetWindowLongPtr.Call(hwnd, gwlStyle, f.style&^wsOverlappedFrame)
		r := mi.Monitor
		procSetWindowPos.Call(hwnd, 0, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top),
			swpNoOwnerZOrder|swpFrameChanged)
	} else {
		procSetWindowLongPtr.Call(hwnd, gwlStyle, f.style)
		procSetWindowPlacement.Call(hwnd, uintptr(unsafe.Pointer(&f.place)))
		procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoZOrder|swpNoOwnerZOrder|swpFrameChanged)
	}
	f.on = on
}

// dpiScale is the system's scale factor (1.0 at 100 %).
func dpiScale() float64 {
	if procGetDpiForSystem.Find() == nil {
		if d, _, _ := procGetDpiForSystem.Call(); d > 0 {
			return float64(d) / 96
		}
	}
	return 1
}

// workArea is the primary monitor's area without the taskbar.
func workArea() rect {
	var r rect
	procSystemParamsInfo.Call(0x0030, 0, uintptr(unsafe.Pointer(&r)), 0) // SPI_GETWORKAREA
	return r
}

// fitSize turns a size in 100 %-pixels into screen pixels that fit the work area.
func fitSize(w, h int) (uint, uint) {
	s := dpiScale()
	pw, ph := int(float64(w)*s), int(float64(h)*s)
	wa := workArea()
	if aw := int(wa.Right-wa.Left) * 94 / 100; aw > 0 && pw > aw {
		pw = aw
	}
	if ah := int(wa.Bottom-wa.Top) * 94 / 100; ah > 0 && ph > ah {
		ph = ah
	}
	return uint(pw), uint(ph)
}

// raiseWindow brings this program's main window (made by another copy of
// it) to the front.
func raiseWindow(title string) bool {
	found := uintptr(0)
	want := windows.StringToUTF16(title)
	cb := syscall.NewCallback(func(h, _ uintptr) uintptr {
		buf := make([]uint16, 64)
		procGetClassName.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if windows.UTF16ToString(buf) != "webview" {
			return 1
		}
		if v, _, _ := procIsWindowVisible.Call(h); v == 0 {
			return 1
		}
		t := make([]uint16, 128)
		r, _, _ := procGetWindowText.Call(h, uintptr(unsafe.Pointer(&t[0])), uintptr(len(t)))
		n := int(r)
		if n > 0 && windows.UTF16ToString(t[:n]) == windows.UTF16ToString(want) {
			found = h
			return 0
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
	if found == 0 {
		return false
	}
	if ic, _, _ := procIsIconic.Call(found); ic != 0 {
		procShowWindow.Call(found, swRestore)
	}
	procSetForegroundWindow.Call(found)
	return true
}

// messageBox shows a plain Windows message box. flags: MB_* (0x40 info,
// 0x30 warning, 0x10 error, 0x4 yes/no). It returns the button pressed.
func messageBox(text string, flags uint32) int {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString("SelfRC")
	r, _, _ := procMessageBox.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), uintptr(flags|0x00010000)) // MB_SETFOREGROUND
	return int(r)
}

// attachConsole lets the commands for a terminal (host, version) print
// there: the program is built for the window subsystem, so it gets no
// console of its own. Output piped to a file or program already works.
func attachConsole() {
	if h, err := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE); err == nil && h != 0 && h != windows.InvalidHandle {
		return
	}
	if r, _, _ := procAttachConsole.Call(^uintptr(0)); r == 0 { // ATTACH_PARENT_PROCESS
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout, os.Stderr = f, f
	}
	if f, err := os.OpenFile("CONIN$", os.O_RDONLY, 0); err == nil {
		os.Stdin = f
	}
}

// ---------- running elevated ----------

type shellExecuteInfo struct {
	size       uint32
	mask       uint32
	hwnd       uintptr
	verb       *uint16
	file       *uint16
	parameters *uint16
	directory  *uint16
	show       int32
	instApp    uintptr
	idList     uintptr
	class      *uint16
	keyClass   uintptr
	hotKey     uint32
	icon       uintptr
	process    windows.Handle
}

var errCancelled = errors.New("你没有在弹出的窗口里点「是」")

// runElevated runs this program with args as administrator (Windows asks
// the user first) and waits for it; it returns the exit code.
func runElevated(hwnd uintptr, exe string, args []string) (uint32, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err == nil {
		defer windows.CoUninitialize()
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = windows.EscapeArg(a)
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	params, _ := windows.UTF16PtrFromString(strings.Join(quoted, " "))
	dir, _ := windows.UTF16PtrFromString(filepath.Dir(exe))
	info := shellExecuteInfo{
		mask:       0x00000040 | 0x00000100, // SEE_MASK_NOCLOSEPROCESS | SEE_MASK_NOASYNC
		hwnd:       hwnd,
		verb:       verb,
		file:       file,
		parameters: params,
		directory:  dir,
		show:       0, // SW_HIDE: the elevated copy has no window of its own
	}
	info.size = uint32(unsafe.Sizeof(info))
	if r, _, err := procShellExecuteEx.Call(uintptr(unsafe.Pointer(&info))); r == 0 {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return 0, errCancelled
		}
		return 0, err
	}
	if info.process == 0 {
		return 0, errors.New("没能启动安装程序")
	}
	defer windows.CloseHandle(info.process)
	if _, err := windows.WaitForSingleObject(info.process, windows.INFINITE); err != nil {
		return 0, err
	}
	var code uint32
	if err := windows.GetExitCodeProcess(info.process, &code); err != nil {
		return 0, err
	}
	return code, nil
}

// isAdmin reports whether this process runs elevated.
func isAdmin() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// ---------- shortcuts ----------

var (
	clsidShellLink = windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidShellLinkW  = windows.GUID{Data1: 0x000214F9, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidPersistFile = windows.GUID{Data1: 0x0000010b, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
)

// comCall calls method idx of a COM object's interface.
func comCall(obj unsafe.Pointer, idx int, args ...uintptr) uintptr {
	vtbl := *(*unsafe.Pointer)(obj)
	fn := *(*uintptr)(unsafe.Add(vtbl, idx*int(unsafe.Sizeof(uintptr(0)))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(obj)}, args...)...)
	return r
}

// makeShortcut writes a .lnk file that starts target.
func makeShortcut(lnk, target, desc string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err == nil {
		defer windows.CoUninitialize()
	}
	var sl unsafe.Pointer
	if r, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidShellLink)), 0, 1, // CLSCTX_INPROC_SERVER
		uintptr(unsafe.Pointer(&iidShellLinkW)), uintptr(unsafe.Pointer(&sl))); r != 0 || sl == nil {
		return syscall.Errno(r)
	}
	defer comCall(sl, 2) // Release
	t, _ := windows.UTF16PtrFromString(target)
	d, _ := windows.UTF16PtrFromString(desc)
	wd, _ := windows.UTF16PtrFromString(filepath.Dir(target))
	comCall(sl, 20, uintptr(unsafe.Pointer(t)))    // SetPath
	comCall(sl, 7, uintptr(unsafe.Pointer(d)))     // SetDescription
	comCall(sl, 9, uintptr(unsafe.Pointer(wd)))    // SetWorkingDirectory
	comCall(sl, 17, uintptr(unsafe.Pointer(t)), 0) // SetIconLocation: the program's own icon
	var pf unsafe.Pointer
	if r := comCall(sl, 0, uintptr(unsafe.Pointer(&iidPersistFile)), uintptr(unsafe.Pointer(&pf))); r != 0 || pf == nil {
		return syscall.Errno(r)
	}
	defer comCall(pf, 2)
	p, _ := windows.UTF16PtrFromString(lnk)
	if r := comCall(pf, 6, uintptr(unsafe.Pointer(p)), 1); r != 0 { // Save
		return syscall.Errno(r)
	}
	runtime.KeepAlive(t)
	runtime.KeepAlive(d)
	runtime.KeepAlive(wd)
	runtime.KeepAlive(p)
	return nil
}

// userDesktopLink is the shortcut on this user's own desktop.
func userDesktopLink() string {
	d, err := windows.KnownFolderPath(windows.FOLDERID_Desktop, 0)
	if err != nil {
		return ""
	}
	return filepath.Join(d, "SelfRC.lnk")
}
