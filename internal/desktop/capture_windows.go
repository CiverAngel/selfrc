//go:build windows

package desktop

import (
	"errors"
	"fmt"
	"unsafe"

	"selfrc/internal/winapi"
)

// Screen capture with DXGI Desktop Duplication: the system hands over each
// new desktop image as a GPU texture, which is copied into a CPU-readable
// texture and from there into img. Vtable indexes are from dxgi.h,
// dxgi1_2.h and d3d11.h (Windows SDK 10.0.26100).

var (
	iidIDXGIFactory1   = winapi.MustGUID("770aae78-f26f-4dba-a829-253c83d1b387")
	iidIDXGIOutput1    = winapi.MustGUID("00cddea8-939b-4b83-a340-a685226666cc")
	iidID3D11Texture2D = winapi.MustGUID("6f15aaf2-d208-4e89-9ab4-489535d34f9c")

	procCreateDXGIFactory1 = winapi.NewProc("dxgi.dll", "CreateDXGIFactory1")
	procD3D11CreateDevice  = winapi.NewProc("d3d11.dll", "D3D11CreateDevice")
)

// HRESULTs the capture loop handles.
var (
	errWaitTimeout = winapi.Code(0x887A0027) // DXGI_ERROR_WAIT_TIMEOUT
	errAccessLost  = winapi.Code(0x887A0026) // DXGI_ERROR_ACCESS_LOST
	errNotFound    = winapi.Code(0x887A0002) // DXGI_ERROR_NOT_FOUND
)

// ErrCaptureLost means the duplication must be set up again (desktop
// switch, mode change, full-screen app); call newDuplicator again.
var ErrCaptureLost = errors.New("screen capture lost")

const (
	dxgiFormatB8G8R8A8 = 87
	d3d11UsageStaging  = 3
	d3d11CPUAccessRead = 0x20000
	d3d11MapRead       = 1
	d3dCreateBGRA      = 0x20
	d3d11SDKVersion    = 7
)

type rect struct{ Left, Top, Right, Bottom int32 }

type outputDesc struct {
	DeviceName [32]uint16
	Desktop    rect
	Attached   int32
	Rotation   uint32
	Monitor    uintptr
}

type outduplDesc struct {
	Width, Height      uint32
	RefreshNum, RefDen uint32
	Format             uint32
	Scanline, Scaling  uint32
	Rotation           uint32
	InSystemMemory     int32
}

type frameInfo struct {
	LastPresentTime     int64
	LastMouseUpdateTime int64
	AccumulatedFrames   uint32
	RectsCoalesced      int32
	ProtectedMaskedOut  int32
	PointerX, PointerY  int32
	PointerVisible      int32
	TotalMetadataSize   uint32
	PointerShapeSize    uint32
}

type pointerShapeInfo struct {
	Type, Width, Height, Pitch uint32
	HotX, HotY                 int32
}

type texture2DDesc struct {
	Width, Height, MipLevels, ArraySize, Format uint32
	SampleCount, SampleQuality                  uint32
	Usage, BindFlags, CPUAccessFlags, MiscFlags uint32
}

type mappedSubresource struct {
	Data       uintptr
	RowPitch   uint32
	DepthPitch uint32
}

// Display is one monitor attached to the desktop.
type Display struct {
	Index   int // position in the enumeration
	Name    string
	X, Y    int // top-left on the virtual desktop
	W, H    int
	Primary bool
}

// Displays lists the monitors attached to the desktop, primary first.
func Displays() ([]Display, error) {
	var out []Display
	err := eachOutput(func(i int, adapter, output winapi.Obj, d *outputDesc) bool {
		out = append(out, displayOf(i, d))
		return true
	})
	for i := 1; i < len(out); i++ {
		if out[i].Primary {
			out[0], out[i] = out[i], out[0]
		}
	}
	return out, err
}

func displayOf(i int, d *outputDesc) Display {
	return Display{
		Index:   i,
		Name:    winapiString(d.DeviceName[:]),
		X:       int(d.Desktop.Left),
		Y:       int(d.Desktop.Top),
		W:       int(d.Desktop.Right - d.Desktop.Left),
		H:       int(d.Desktop.Bottom - d.Desktop.Top),
		Primary: d.Desktop.Left == 0 && d.Desktop.Top == 0,
	}
}

func winapiString(u []uint16) string {
	n := 0
	for n < len(u) && u[n] != 0 {
		n++
	}
	r := make([]rune, n)
	for i := 0; i < n; i++ {
		r[i] = rune(u[i])
	}
	return string(r)
}

// eachOutput walks every desktop-attached output of every adapter. fn gets
// borrowed pointers (released after it returns) and returns false to stop.
func eachOutput(fn func(i int, adapter, output winapi.Obj, d *outputDesc) bool) error {
	var factory winapi.Obj
	if err := winapi.Check("CreateDXGIFactory1", procCreateDXGIFactory1.Call(uintptr(unsafe.Pointer(&iidIDXGIFactory1)), uintptr(unsafe.Pointer(&factory)))); err != nil {
		return err
	}
	defer factory.Release()
	n := 0
	for a := 0; ; a++ {
		var adapter winapi.Obj
		r := factory.Call(12, uintptr(a), uintptr(unsafe.Pointer(&adapter))) // IDXGIFactory1::EnumAdapters1
		if errors.Is(winapi.Check("EnumAdapters1", r), errNotFound) {
			return nil
		}
		if err := winapi.Check("EnumAdapters1", r); err != nil {
			return err
		}
		goOn := true
		for o := 0; goOn; o++ {
			var output winapi.Obj
			r := adapter.Call(7, uintptr(o), uintptr(unsafe.Pointer(&output))) // IDXGIAdapter::EnumOutputs
			if winapi.Check("EnumOutputs", r) != nil {
				break
			}
			var d outputDesc
			if winapi.Check("GetDesc", output.Call(7, uintptr(unsafe.Pointer(&d)))) == nil && d.Attached != 0 { // IDXGIOutput::GetDesc
				goOn = fn(n, adapter, output, &d)
				n++
			}
			output.Release()
		}
		adapter.Release()
		if !goOn {
			return nil
		}
	}
}

// duplicator captures one monitor.
type duplicator struct {
	device, ctx, dup, staging winapi.Obj

	Display Display
	W, H    int    // desktop image size
	img     []byte // BGRA, W*4 per row, without the pointer
	haveImg bool

	// mouse pointer, in desktop image pixels
	ptrX, ptrY   int
	ptrVisible   bool
	shape        []byte
	shapeInfo    pointerShapeInfo
	shapeVersion int
}

// newDuplicator starts duplicating the display with the given index (-1:
// the primary one).
func newDuplicator(index int) (*duplicator, error) {
	d := &duplicator{}
	var found bool
	var setupErr error
	err := eachOutput(func(i int, adapter, output winapi.Obj, od *outputDesc) bool {
		disp := displayOf(i, od)
		if (index >= 0 && i != index) || (index < 0 && !disp.Primary) {
			return true
		}
		found = true
		d.Display = disp
		setupErr = d.setup(adapter, output)
		return false
	})
	if err == nil && !found && index >= 0 {
		return newDuplicator(-1) // that monitor went away: fall back to the primary one
	}
	if err == nil && !found {
		err = errors.New("没有找到显示器")
	}
	if err == nil {
		err = setupErr
	}
	if err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

func (d *duplicator) setup(adapter, output winapi.Obj) error {
	var fl uint32
	r := procD3D11CreateDevice.Call(uintptr(adapter), 0 /* D3D_DRIVER_TYPE_UNKNOWN */, 0, d3dCreateBGRA, 0, 0, d3d11SDKVersion,
		uintptr(unsafe.Pointer(&d.device)), uintptr(unsafe.Pointer(&fl)), uintptr(unsafe.Pointer(&d.ctx)))
	if err := winapi.Check("D3D11CreateDevice", r); err != nil {
		return err
	}
	out1, err := output.QueryInterface(&iidIDXGIOutput1)
	if err != nil {
		return fmt.Errorf("IDXGIOutput1: %w", err)
	}
	defer out1.Release()
	if err := winapi.Check("DuplicateOutput", out1.Call(22, uintptr(d.device), uintptr(unsafe.Pointer(&d.dup)))); err != nil { // IDXGIOutput1::DuplicateOutput
		return err
	}
	var desc outduplDesc
	d.dup.Call(7, uintptr(unsafe.Pointer(&desc))) // IDXGIOutputDuplication::GetDesc (void)
	if desc.Format != dxgiFormatB8G8R8A8 {
		return fmt.Errorf("不支持的桌面格式 %d（HDR 显示器？）", desc.Format)
	}
	d.W, d.H = int(desc.Width), int(desc.Height)
	td := texture2DDesc{
		Width: desc.Width, Height: desc.Height, MipLevels: 1, ArraySize: 1,
		Format: dxgiFormatB8G8R8A8, SampleCount: 1,
		Usage: d3d11UsageStaging, CPUAccessFlags: d3d11CPUAccessRead,
	}
	if err := winapi.Check("CreateTexture2D", d.device.Call(5, uintptr(unsafe.Pointer(&td)), 0, uintptr(unsafe.Pointer(&d.staging)))); err != nil { // ID3D11Device::CreateTexture2D
		return err
	}
	d.img = make([]byte, d.W*d.H*4)
	return nil
}

// Close releases everything.
func (d *duplicator) Close() {
	winapi.ReleaseAll(&d.staging, &d.dup, &d.ctx, &d.device)
}

// Next waits up to timeoutMs for a change. It reports whether the image or
// the pointer changed. ErrCaptureLost means: close and start over.
func (d *duplicator) Next(timeoutMs uint32) (bool, error) {
	var info frameInfo
	var res winapi.Obj
	r := d.dup.Call(8, uintptr(timeoutMs), uintptr(unsafe.Pointer(&info)), uintptr(unsafe.Pointer(&res))) // AcquireNextFrame
	err := winapi.Check("AcquireNextFrame", r)
	switch {
	case errors.Is(err, errWaitTimeout):
		return false, nil
	case errors.Is(err, errAccessLost):
		return false, ErrCaptureLost
	case err != nil:
		return false, err
	}
	defer func() {
		res.Release()
		d.dup.Call(14) // IDXGIOutputDuplication::ReleaseFrame
	}()

	changed := false
	if info.LastMouseUpdateTime != 0 {
		vis := info.PointerVisible != 0
		if vis != d.ptrVisible || int(info.PointerX) != d.ptrX || int(info.PointerY) != d.ptrY {
			changed = true
		}
		d.ptrVisible = vis
		d.ptrX, d.ptrY = int(info.PointerX), int(info.PointerY)
	}
	if info.PointerShapeSize > 0 {
		buf := make([]byte, info.PointerShapeSize)
		var need uint32
		var si pointerShapeInfo
		r := d.dup.Call(11, uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&need)), uintptr(unsafe.Pointer(&si))) // GetFramePointerShape
		if winapi.Check("GetFramePointerShape", r) == nil {
			d.shape, d.shapeInfo = buf, si
			d.shapeVersion++
			changed = true
		}
	}
	if info.LastPresentTime != 0 && res != 0 {
		tex, err := res.QueryInterface(&iidID3D11Texture2D)
		if err != nil {
			return changed, err
		}
		d.ctx.Call(47, uintptr(d.staging), uintptr(tex)) // ID3D11DeviceContext::CopyResource
		tex.Release()
		var m mappedSubresource
		if err := winapi.Check("Map", d.ctx.Call(14, uintptr(d.staging), 0, d3d11MapRead, 0, uintptr(unsafe.Pointer(&m)))); err != nil { // Map
			return changed, err
		}
		if m.Data == 0 || int(m.RowPitch) < d.W*4 {
			d.ctx.Call(15, uintptr(d.staging), 0) // Unmap
			return changed, ErrCaptureLost
		}
		row := d.W * 4
		for y := 0; y < d.H; y++ {
			src := unsafe.Slice((*byte)(unsafe.Pointer(m.Data+uintptr(y)*uintptr(m.RowPitch))), row)
			copy(d.img[y*row:(y+1)*row], src)
		}
		d.ctx.Call(15, uintptr(d.staging), 0) // Unmap
		d.haveImg = true
		changed = true
	}
	return changed, nil
}
