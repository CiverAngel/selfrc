//go:build windows

// Package winapi holds the few raw Windows calls SelfRC needs without cgo:
// COM objects are plain pointers and their methods are called through the
// vtable by index. The indexes come from the Windows SDK headers (the C
// "Vtbl" structs); each call site names the method it calls.
package winapi

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// GUID is a COM GUID / IID / CLSID.
type GUID = windows.GUID

// MustGUID parses "xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx"; it panics on a typo.
func MustGUID(s string) GUID {
	g, err := windows.GUIDFromString("{" + s + "}")
	if err != nil {
		panic("bad GUID " + s)
	}
	return g
}

// HRESULTError is a failed COM call.
type HRESULTError struct {
	Op   string
	Code uint32
}

func (e *HRESULTError) Error() string { return fmt.Sprintf("%s: 0x%08X", e.Op, e.Code) }

// Is lets errors.Is match on the code alone.
func (e *HRESULTError) Is(target error) bool {
	t, ok := target.(*HRESULTError)
	return ok && t.Op == "" && t.Code == e.Code
}

// Code returns a sentinel for errors.Is(err, winapi.Code(0x887A0027)).
func Code(c uint32) error { return &HRESULTError{Code: c} }

// Check turns an HRESULT into an error (nil for S_OK, S_FALSE and other
// success codes).
func Check(op string, r uintptr) error {
	if int32(r) < 0 {
		return &HRESULTError{Op: op, Code: uint32(r)}
	}
	return nil
}

// Obj is a COM interface pointer.
type Obj uintptr

// Call invokes vtable method i with this as the first argument.
// Call is marked go:uintptrescapes, like syscall.Proc.Call: callers pass
// pointers to their own variables as uintptr, and without the mark Go may
// move the caller's stack during the call (the answer then lands in the old
// copy: Map "succeeded" with a nil pointer, 2026-12-15).
//
//go:uintptrescapes
func (o Obj) Call(i int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(o))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(i)*unsafe.Sizeof(uintptr(0))))
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, uintptr(o))
	all = append(all, args...)
	r, _, _ := syscall.SyscallN(fn, all...)
	return r
}

// QueryInterface asks for another interface of the same object.
func (o Obj) QueryInterface(iid *GUID) (Obj, error) {
	var out Obj
	if err := Check("QueryInterface", o.Call(0, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))); err != nil {
		return 0, err
	}
	return out, nil
}

// Release drops one reference; it is a no-op on a nil pointer.
func (o Obj) Release() {
	if o != 0 {
		o.Call(2)
	}
}

// ReleaseAll releases every non-nil pointer and zeroes them.
func ReleaseAll(objs ...*Obj) {
	for _, p := range objs {
		if p != nil && *p != 0 {
			p.Release()
			*p = 0
		}
	}
}

// Proc is a lazily loaded DLL export.
type Proc struct{ p *windows.LazyProc }

// NewProc looks up name in a System32 DLL on first use.
func NewProc(dll, name string) Proc {
	return Proc{windows.NewLazySystemDLL(dll).NewProc(name)}
}

// Call returns the raw result; use Check for HRESULT functions.
// Marked go:uintptrescapes for the same reason as Obj.Call.
//
//go:uintptrescapes
func (p Proc) Call(args ...uintptr) uintptr {
	r, _, _ := p.p.Call(args...)
	return r
}

// CallErr returns the result and GetLastError for Win32 functions.
//
//go:uintptrescapes
func (p Proc) CallErr(args ...uintptr) (uintptr, error) {
	r, _, err := p.p.Call(args...)
	return r, err
}

// Find reports whether the export exists.
func (p Proc) Find() error { return p.p.Find() }

var (
	procCoInitializeEx   = NewProc("ole32.dll", "CoInitializeEx")
	procCoUninitialize   = NewProc("ole32.dll", "CoUninitialize")
	procCoCreateInstance = NewProc("ole32.dll", "CoCreateInstance")
)

// COM apartment flags.
const (
	CoinitMultithreaded = 0x0
	ClsctxInprocServer  = 0x1
)

// CoInitialize joins the multithreaded apartment on the calling thread. The
// caller must keep the goroutine on this OS thread (runtime.LockOSThread).
func CoInitialize() error {
	r := procCoInitializeEx.Call(0, CoinitMultithreaded)
	if r == 0x80010106 { // RPC_E_CHANGED_MODE: already in another apartment
		return nil
	}
	return Check("CoInitializeEx", r)
}

// CoUninitialize leaves the apartment.
func CoUninitialize() { procCoUninitialize.Call() }

// CoCreateInstance creates an in-process COM object.
func CoCreateInstance(clsid, iid *GUID) (Obj, error) {
	var out Obj
	r := procCoCreateInstance.Call(uintptr(unsafe.Pointer(clsid)), 0, ClsctxInprocServer, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	if err := Check("CoCreateInstance", r); err != nil {
		return 0, err
	}
	return out, nil
}
