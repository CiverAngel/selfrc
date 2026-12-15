//go:build windows

package desktop

import (
	"errors"
	"fmt"
	"time"
	"unsafe"

	"selfrc/internal/winapi"
)

// H.264 encoding with the Media Foundation encoder that ships with Windows
// (CLSID_CMSH264EncoderMFT, synchronous, software). Vtable indexes are from
// mftransform.h, mfobjects.h and icodecapi.h (Windows SDK 10.0.26100).

var (
	clsidMSH264Encoder = winapi.MustGUID("6ca50344-051a-4ded-9779-a43305165e35")
	iidIMFTransform    = winapi.MustGUID("bf94c121-5b05-4e6f-8000-ba598961414d")
	iidICodecAPI       = winapi.MustGUID("901db4c7-31ce-41a2-85dc-8fa0bf41b8da")

	mfMTMajorType      = winapi.MustGUID("48eba18e-f8c9-4687-bf11-0a74c9f96a8f")
	mfMTSubtype        = winapi.MustGUID("f7e34c9a-42e8-4714-b74b-cb29d72c35e5")
	mfMediaTypeVideo   = winapi.MustGUID("73646976-0000-0010-8000-00aa00389b71")
	mfVideoFormatH264  = winapi.MustGUID("34363248-0000-0010-8000-00aa00389b71") // FOURCC "H264"
	mfVideoFormatNV12  = winapi.MustGUID("3231564e-0000-0010-8000-00aa00389b71") // FOURCC "NV12"
	mfMTFrameSize      = winapi.MustGUID("1652c33d-d6b2-4012-b834-72030849a37d")
	mfMTFrameRate      = winapi.MustGUID("c459a2e8-3d2c-4e44-b132-fee5156c7bb0")
	mfMTAvgBitrate     = winapi.MustGUID("20332624-fb0d-4d9e-bd0d-cbf6786c102e")
	mfMTInterlaceMode  = winapi.MustGUID("e2724bb8-e676-4806-b4b2-a8d6efb44ccd")
	mfMTPixelAspect    = winapi.MustGUID("c6376a1e-8d0a-4027-be45-6d9a0ad39bb6")
	mfMTMpeg2Profile   = winapi.MustGUID("ad76a80b-2d5c-4e0b-b375-64e520137036")
	mfMTYUVMatrix      = winapi.MustGUID("3e23d450-2c75-4d25-a00e-b91670d12327")
	mfMTNominalRange   = winapi.MustGUID("c21b8ee5-b956-4071-8daf-325edf5cab11")
	mfMTVideoPrimaries = winapi.MustGUID("dbfbe4d7-0740-4ee0-8192-850ab0e21935")
	mfMTTransferFunc   = winapi.MustGUID("5fb0fce9-be5c-4935-a811-ec838f8eed93")

	codecLowLatency     = winapi.MustGUID("9c27891a-ed7a-40e1-88e8-b22727a024ee")
	codecRateControl    = winapi.MustGUID("1c0608e9-370c-4710-8a58-cb6181c42423")
	codecMeanBitRate    = winapi.MustGUID("f7222374-2144-4815-b550-a37f8e12ee52")
	codecGOPSize        = winapi.MustGUID("95f31b26-95a4-41aa-9303-246a7fc6eef1")
	codecForceKeyFrame  = winapi.MustGUID("398c1b98-8353-475a-9ef2-8f265d260345")
	codecBPictureCount  = winapi.MustGUID("8d390aac-dc5c-4200-b57f-814d04babab2")
	codecQualityVsSpeed = winapi.MustGUID("98332df8-03cd-476b-89fa-3f9e442dec9f")

	procMFStartup         = winapi.NewProc("mfplat.dll", "MFStartup")
	procMFShutdown        = winapi.NewProc("mfplat.dll", "MFShutdown")
	procMFCreateMediaType = winapi.NewProc("mfplat.dll", "MFCreateMediaType")
	procMFCreateSample    = winapi.NewProc("mfplat.dll", "MFCreateSample")
	procMFCreateMemoryBuf = winapi.NewProc("mfplat.dll", "MFCreateMemoryBuffer")
)

const (
	mfVersion            = 0x00020070
	mftMsgBeginStreaming = 0x10000000
	mftMsgStartOfStream  = 0x10000003
	mftMsgCommandFlush   = 0x00000000
	mftProvidesSamples   = 0x100

	vtBool = 11
	vtUI4  = 19
)

var (
	errNeedMoreInput = winapi.Code(0xC00D6D72) // MF_E_TRANSFORM_NEED_MORE_INPUT
	errStreamChange  = winapi.Code(0xC00D6D61) // MF_E_TRANSFORM_STREAM_CHANGE
	errNotAccepting  = winapi.Code(0xC00D36B5) // MF_E_NOTACCEPTING
)

type variant struct {
	vt      uint16
	_, _, _ uint16
	val     uint64
	_       uint64
}

type outputStreamInfo struct {
	Flags, Size, Alignment uint32
}

type outputDataBuffer struct {
	StreamID uint32
	_        uint32
	Sample   winapi.Obj
	Status   uint32
	_        uint32
	Events   winapi.Obj
}

// encoder turns NV12 pictures into H.264 (Annex B).
type encoder struct {
	mft, codec winapi.Obj
	W, H, FPS  int
	outSize    int
	start      time.Time
	lastTS     int64 // 100 ns units since start
	keyNext    bool
}

func mfStartup() error { return winapi.Check("MFStartup", procMFStartup.Call(mfVersion, 0)) }
func mfShutdown()      { procMFShutdown.Call() }

func setGUID(t winapi.Obj, key, val *winapi.GUID) error {
	return winapi.Check("SetGUID", t.Call(24, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(val)))) // IMFAttributes::SetGUID
}

func setU32(t winapi.Obj, key *winapi.GUID, v uint32) error {
	return winapi.Check("SetUINT32", t.Call(21, uintptr(unsafe.Pointer(key)), uintptr(v))) // IMFAttributes::SetUINT32
}

func setU64(t winapi.Obj, key *winapi.GUID, v uint64) error {
	return winapi.Check("SetUINT64", t.Call(22, uintptr(unsafe.Pointer(key)), uintptr(v))) // IMFAttributes::SetUINT64
}

func (e *encoder) videoType(sub *winapi.GUID, bitrate int) (winapi.Obj, error) {
	var t winapi.Obj
	if err := winapi.Check("MFCreateMediaType", procMFCreateMediaType.Call(uintptr(unsafe.Pointer(&t)))); err != nil {
		return 0, err
	}
	err := errors.Join(
		setGUID(t, &mfMTMajorType, &mfMediaTypeVideo),
		setGUID(t, &mfMTSubtype, sub),
		setU64(t, &mfMTFrameSize, uint64(e.W)<<32|uint64(e.H)),
		setU64(t, &mfMTFrameRate, uint64(e.FPS)<<32|1),
		setU64(t, &mfMTPixelAspect, 1<<32|1),
		setU32(t, &mfMTInterlaceMode, 2), // progressive
		setU32(t, &mfMTYUVMatrix, 1),     // BT.709
		setU32(t, &mfMTNominalRange, 2),  // 16..235
		setU32(t, &mfMTVideoPrimaries, 2),
		setU32(t, &mfMTTransferFunc, 5),
	)
	if bitrate > 0 && err == nil {
		err = errors.Join(
			setU32(t, &mfMTAvgBitrate, uint32(bitrate)),
			setU32(t, &mfMTMpeg2Profile, 77), // Main
		)
	}
	if err != nil {
		t.Release()
		return 0, err
	}
	return t, nil
}

func (e *encoder) setCodec(key *winapi.GUID, vt uint16, val uint64) error {
	if e.codec == 0 {
		return nil
	}
	v := variant{vt: vt, val: val}
	return winapi.Check("ICodecAPI::SetValue", e.codec.Call(9, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&v))))
}

// newEncoder sets up a w x h encoder (both even). Call within a COM
// apartment with MF started.
func newEncoder(w, h, fps, bitrate int) (*encoder, error) {
	e := &encoder{W: w, H: h, FPS: fps, start: time.Now()}
	mft, err := winapi.CoCreateInstance(&clsidMSH264Encoder, &iidIMFTransform)
	if err != nil {
		return nil, fmt.Errorf("H.264 编码器（系统缺少媒体功能包？）：%w", err)
	}
	e.mft = mft
	if c, err := mft.QueryInterface(&iidICodecAPI); err == nil {
		e.codec = c
	}
	// Before the types: some settings are fixed once streaming starts.
	_ = e.setCodec(&codecLowLatency, vtBool, 0xFFFF)
	_ = e.setCodec(&codecRateControl, vtUI4, 0) // CBR
	_ = e.setCodec(&codecMeanBitRate, vtUI4, uint64(bitrate))
	_ = e.setCodec(&codecBPictureCount, vtUI4, 0)
	_ = e.setCodec(&codecGOPSize, vtUI4, uint64(fps*60))
	_ = e.setCodec(&codecQualityVsSpeed, vtUI4, 33)

	out, err := e.videoType(&mfVideoFormatH264, bitrate)
	if err != nil {
		e.Close()
		return nil, err
	}
	err = winapi.Check("SetOutputType", mft.Call(16, 0, uintptr(out), 0))
	out.Release()
	if err != nil {
		e.Close()
		return nil, err
	}
	in, err := e.videoType(&mfVideoFormatNV12, 0)
	if err != nil {
		e.Close()
		return nil, err
	}
	err = winapi.Check("SetInputType", mft.Call(15, 0, uintptr(in), 0))
	in.Release()
	if err != nil {
		e.Close()
		return nil, err
	}
	var si outputStreamInfo
	if err := winapi.Check("GetOutputStreamInfo", mft.Call(7, 0, uintptr(unsafe.Pointer(&si)))); err != nil {
		e.Close()
		return nil, err
	}
	if si.Flags&mftProvidesSamples != 0 {
		e.Close()
		return nil, errors.New("编码器自带输出缓冲，暂不支持")
	}
	e.outSize = int(si.Size)
	if e.outSize < w*h {
		e.outSize = w * h
	}
	_ = winapi.Check("BeginStreaming", mft.Call(23, mftMsgBeginStreaming, 0))
	_ = winapi.Check("StartOfStream", mft.Call(23, mftMsgStartOfStream, 0))
	e.keyNext = true
	return e, nil
}

// Close releases the encoder.
func (e *encoder) Close() {
	winapi.ReleaseAll(&e.codec, &e.mft)
}

// RequestKey makes the next frame a key frame.
func (e *encoder) RequestKey() { e.keyNext = true }

func newBuffer(n int) (winapi.Obj, error) {
	var b winapi.Obj
	err := winapi.Check("MFCreateMemoryBuffer", procMFCreateMemoryBuf.Call(uintptr(n), uintptr(unsafe.Pointer(&b))))
	return b, err
}

func newSample(buf winapi.Obj) (winapi.Obj, error) {
	var s winapi.Obj
	if err := winapi.Check("MFCreateSample", procMFCreateSample.Call(uintptr(unsafe.Pointer(&s)))); err != nil {
		return 0, err
	}
	if err := winapi.Check("AddBuffer", s.Call(42, uintptr(buf))); err != nil { // IMFSample::AddBuffer
		s.Release()
		return 0, err
	}
	return s, nil
}

// lockBuffer returns the buffer memory; call unlock when done.
func lockBuffer(b winapi.Obj) ([]byte, func(), error) {
	var p uintptr
	var maxLen, cur uint32
	if err := winapi.Check("Lock", b.Call(3, uintptr(unsafe.Pointer(&p)), uintptr(unsafe.Pointer(&maxLen)), uintptr(unsafe.Pointer(&cur)))); err != nil {
		return nil, nil, err
	}
	return unsafe.Slice((*byte)(unsafe.Pointer(p)), maxLen), func() { b.Call(4) }, nil
}

// Encode feeds one NV12 picture and returns the encoded frame (Annex B),
// possibly empty when the encoder holds it back.
func (e *encoder) Encode(nv12 []byte) ([]byte, error) {
	if e.keyNext {
		_ = e.setCodec(&codecForceKeyFrame, vtUI4, 1)
		e.keyNext = false
	}
	buf, err := newBuffer(len(nv12))
	if err != nil {
		return nil, err
	}
	mem, unlock, err := lockBuffer(buf)
	if err != nil {
		buf.Release()
		return nil, err
	}
	copy(mem, nv12)
	unlock()
	buf.Call(6, uintptr(len(nv12))) // SetCurrentLength
	sample, err := newSample(buf)
	buf.Release()
	if err != nil {
		return nil, err
	}
	// Frames come only when the screen changes, so stamp them with the
	// real time (rate control spreads the bits over time, not frames).
	dur := int64(10_000_000 / e.FPS)
	ts := int64(time.Since(e.start) / 100)
	if ts <= e.lastTS {
		ts = e.lastTS + 1
	}
	e.lastTS = ts
	sample.Call(36, uintptr(ts))  // SetSampleTime (100 ns units)
	sample.Call(38, uintptr(dur)) // SetSampleDuration
	err = winapi.Check("ProcessInput", e.mft.Call(24, 0, uintptr(sample), 0))
	sample.Release()
	if errors.Is(err, errNotAccepting) {
		// Output is pending: drain it, then try once more.
		out, derr := e.drain()
		if derr != nil {
			return nil, derr
		}
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	return e.drain()
}

// drain collects every output the encoder has ready.
func (e *encoder) drain() ([]byte, error) {
	var out []byte
	for {
		buf, err := newBuffer(e.outSize)
		if err != nil {
			return out, err
		}
		sample, err := newSample(buf)
		buf.Release()
		if err != nil {
			return out, err
		}
		db := outputDataBuffer{Sample: sample}
		var status uint32
		r := e.mft.Call(25, 0, 1, uintptr(unsafe.Pointer(&db)), uintptr(unsafe.Pointer(&status))) // ProcessOutput
		db.Events.Release()
		err = winapi.Check("ProcessOutput", r)
		if errors.Is(err, errNeedMoreInput) {
			sample.Release()
			return out, nil
		}
		if errors.Is(err, errStreamChange) {
			sample.Release()
			var t winapi.Obj
			if err := winapi.Check("GetOutputAvailableType", e.mft.Call(14, 0, 0, uintptr(unsafe.Pointer(&t)))); err != nil {
				return out, err
			}
			err = winapi.Check("SetOutputType", e.mft.Call(16, 0, uintptr(t), 0))
			t.Release()
			if err != nil {
				return out, err
			}
			continue
		}
		if err != nil {
			sample.Release()
			return out, err
		}
		var cb winapi.Obj
		if err := winapi.Check("ConvertToContiguousBuffer", db.Sample.Call(41, uintptr(unsafe.Pointer(&cb)))); err == nil {
			var n uint32
			cb.Call(5, uintptr(unsafe.Pointer(&n))) // GetCurrentLength
			if mem, unlock, err := lockBuffer(cb); err == nil {
				out = append(out, mem[:n]...)
				unlock()
			}
			cb.Release()
		}
		if db.Sample != sample {
			db.Sample.Release()
		}
		sample.Release()
	}
}
