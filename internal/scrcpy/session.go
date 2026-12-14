package scrcpy

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Version must match the bundled scrcpy-server exactly; the server refuses
// to start when the client version differs.
const Version = "3.3.4"

const (
	codecH264      = 0x68323634 // "h264"
	flagConfig     = uint64(1) << 63
	flagKeyFrame   = uint64(1) << 62
	maxPacketSize  = 16 << 20
	deviceNameSize = 64
)

// Options describes one server launch.
type Options struct {
	AppProcess string // default /system/bin/app_process
	Jar        string // bundled scrcpy-server, copied to RunDir before every launch
	RunDir     string // private, root-only directory
	LogPath    string // server stdout/stderr; truncated on every launch

	MaxSize int // long side of the video, pixels
	BitRate int // bits per second
	MaxFPS  int

	PowerOffOnClose bool // turn the screen off when the session ends

	ConnectTimeout time.Duration // default 15 s
}

// Packet is one unit read from the video socket.
type Packet struct {
	PTS    uint64 // microseconds; meaningless for config packets
	Config bool   // SPS/PPS
	Key    bool
	Data   []byte // Annex B
}

// Session is a running scrcpy server with both sockets connected.
type Session struct {
	DeviceName string
	Width      int // size announced at start; later config packets may change it
	Height     int

	cmd     *exec.Cmd
	done    chan struct{}
	video   net.Conn
	vr      *bufio.Reader
	control net.Conn

	wmu       sync.Mutex
	closeOnce sync.Once
	pidPath   string
}

// Start launches the server and connects to it.
func Start(ctx context.Context, o Options) (*Session, error) {
	if o.AppProcess == "" {
		o.AppProcess = "/system/bin/app_process"
	}
	if o.ConnectTimeout == 0 {
		o.ConnectTimeout = 15 * time.Second
	}
	if err := os.MkdirAll(o.RunDir, 0o700); err != nil {
		return nil, err
	}
	pidPath := filepath.Join(o.RunDir, "scrcpy.pid")
	killStale(pidPath)

	jar := filepath.Join(o.RunDir, "scrcpy-server.jar")
	if err := copyFile(o.Jar, jar, 0o600); err != nil {
		return nil, fmt.Errorf("copy server: %w", err)
	}

	scid, err := randomSCID()
	if err != nil {
		return nil, err
	}
	args := []string{
		"/", "com.genymobile.scrcpy.Server", Version,
		fmt.Sprintf("scid=%08x", scid),
		"log_level=info",
		"video_codec=h264",
		"audio=false",
		"control=true",
		"max_size=" + strconv.Itoa(o.MaxSize),
		"video_bit_rate=" + strconv.Itoa(o.BitRate),
		"max_fps=" + strconv.Itoa(o.MaxFPS),
		"tunnel_forward=true",
		"send_device_meta=true",
		"send_frame_meta=true",
		"send_codec_meta=true",
		"send_dummy_byte=true",
		"stay_awake=true",
		"power_on=true",
		"power_off_on_close=" + strconv.FormatBool(o.PowerOffOnClose),
		"cleanup=true",
		"clipboard_autosync=false",
		"downsize_on_error=true",
	}
	cmd := exec.Command(o.AppProcess, args...)
	cmd.Env = append(os.Environ(), "CLASSPATH="+jar)
	cmd.Dir = "/"
	if o.LogPath != "" {
		if f, err := os.OpenFile(o.LogPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
			cmd.Stdout, cmd.Stderr = f, f
			defer f.Close() // the child keeps its own copy
		}
	}
	setProcAttr(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start server: %w", err)
	}
	_ = os.WriteFile(pidPath, []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)

	s := &Session{cmd: cmd, done: make(chan struct{}), pidPath: pidPath}
	go func() { _ = cmd.Wait(); close(s.done) }()

	if err := s.connect(ctx, fmt.Sprintf("@scrcpy_%08x", scid), o.ConnectTimeout); err != nil {
		s.Close()
		if tail := logTail(o.LogPath, 600); tail != "" {
			err = fmt.Errorf("%w; server log: %s", err, tail)
		}
		return nil, err
	}
	go s.drainDeviceMessages()
	return s, nil
}

func (s *Session) connect(ctx context.Context, name string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dial := func() (net.Conn, error) {
		for {
			c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: name, Net: "unix"})
			if err == nil {
				return c, nil
			}
			select {
			case <-s.done:
				return nil, errors.New("scrcpy server exited before accepting")
			case <-ctx.Done():
				return nil, fmt.Errorf("connect %s: %w", name, err)
			case <-time.After(100 * time.Millisecond):
			}
		}
	}

	// Order matters: the server accepts video first, writes the dummy byte
	// on it, then accepts control, and only then sends the device name.
	video, err := dial()
	if err != nil {
		return err
	}
	s.video = video
	deadline, _ := ctx.Deadline()
	_ = video.SetReadDeadline(deadline)
	s.vr = bufio.NewReaderSize(video, 256<<10)
	if _, err := s.vr.ReadByte(); err != nil {
		return fmt.Errorf("read dummy byte: %w", err)
	}

	control, err := dial()
	if err != nil {
		return err
	}
	s.control = control

	var meta [deviceNameSize + 12]byte
	if _, err := io.ReadFull(s.vr, meta[:]); err != nil {
		return fmt.Errorf("read stream header: %w", err)
	}
	s.DeviceName = strings.TrimRight(string(meta[:deviceNameSize]), "\x00")
	codec := binary.BigEndian.Uint32(meta[deviceNameSize:])
	if codec != codecH264 {
		return fmt.Errorf("unexpected codec %#x", codec)
	}
	s.Width = int(binary.BigEndian.Uint32(meta[deviceNameSize+4:]))
	s.Height = int(binary.BigEndian.Uint32(meta[deviceNameSize+8:]))
	_ = video.SetReadDeadline(time.Time{})
	return nil
}

// ReadPacket blocks until the next packet. It is not safe for concurrent use.
func (s *Session) ReadPacket() (Packet, error) {
	var hdr [12]byte
	if _, err := io.ReadFull(s.vr, hdr[:]); err != nil {
		return Packet{}, err
	}
	pts := binary.BigEndian.Uint64(hdr[:8])
	size := binary.BigEndian.Uint32(hdr[8:])
	if size == 0 || size > maxPacketSize {
		return Packet{}, fmt.Errorf("bad packet size %d", size)
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(s.vr, data); err != nil {
		return Packet{}, err
	}
	return Packet{
		PTS:    pts &^ (flagConfig | flagKeyFrame),
		Config: pts&flagConfig != 0,
		Key:    pts&flagKeyFrame != 0,
		Data:   data,
	}, nil
}

// Send writes one control message. Safe for concurrent use.
func (s *Session) Send(msg []byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_ = s.control.SetWriteDeadline(time.Now().Add(3 * time.Second))
	_, err := s.control.Write(msg)
	return err
}

// Done is closed when the server process exits.
func (s *Session) Done() <-chan struct{} { return s.done }

// Close disconnects; the server exits on its own when its sockets close,
// and its cleanup process restores the screen and settings.
func (s *Session) Close() {
	s.closeOnce.Do(func() {
		if s.video != nil {
			s.video.Close()
		}
		if s.control != nil {
			s.control.Close()
		}
		select {
		case <-s.done:
		case <-time.After(3 * time.Second):
			_ = s.cmd.Process.Kill()
			<-s.done
		}
		_ = os.Remove(s.pidPath)
	})
}

// drainDeviceMessages reads what the server sends back on the control socket
// (clipboard, acks, UHID output). None of it is used, but it must be read.
func (s *Session) drainDeviceMessages() {
	r := bufio.NewReader(s.control)
	var b [8]byte
	for {
		typ, err := r.ReadByte()
		if err != nil {
			return
		}
		var skip int64
		switch typ {
		case 0: // clipboard: u32 length + text
			if _, err := io.ReadFull(r, b[:4]); err != nil {
				return
			}
			skip = int64(binary.BigEndian.Uint32(b[:4]))
		case 1: // ack clipboard: u64 sequence
			skip = 8
		case 2: // uhid output: u16 id, u16 size, data
			if _, err := io.ReadFull(r, b[:4]); err != nil {
				return
			}
			skip = int64(binary.BigEndian.Uint16(b[2:4]))
		default:
			return
		}
		if _, err := io.CopyN(io.Discard, r, skip); err != nil {
			return
		}
	}
}

func randomSCID() (uint32, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(b[:]) & 0x7fffffff, nil
}

// killStale stops a server left over from a previous daemon run.
func killStale(pidPath string) {
	raw, err := os.ReadFile(pidPath)
	if err != nil {
		return
	}
	_ = os.Remove(pidPath)
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		return
	}
	cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil || !strings.Contains(string(cmdline), "com.genymobile.scrcpy.Server") {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func logTail(path string, n int) string {
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return strings.TrimSpace(strings.ReplaceAll(string(b), "\n", " | "))
}
