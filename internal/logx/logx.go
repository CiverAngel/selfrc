// Package logx has a size-capped log file and the access log.
package logx

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"sync"
	"time"
)

// File is an append-only log that keeps one older copy when it grows past Max.
type File struct {
	Path string
	Max  int64

	mu sync.Mutex
	f  *os.File
	n  int64
}

// Open opens (or creates) the log.
func Open(path string, max int64) (*File, error) {
	l := &File{Path: path, Max: max}
	if err := l.open(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *File) open() error {
	f, err := os.OpenFile(l.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.n = f, st.Size()
	return nil
}

func (l *File) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.n+int64(len(p)) > l.Max {
		l.f.Close()
		_ = os.Rename(l.Path, l.Path+".1")
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(p)
	l.n += int64(n)
	return n, err
}

// Tail returns up to n last lines of path (and its rotated copy if needed).
func Tail(path string, n int) []string {
	var lines []string
	for _, p := range []string{path, path + ".1"} {
		b, err := readTail(p, 256<<10)
		if err != nil {
			continue
		}
		var chunk []string
		sc := bufio.NewScanner(bytes.NewReader(b))
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			if t := sc.Text(); t != "" {
				chunk = append(chunk, t)
			}
		}
		lines = append(chunk, lines...)
		if len(lines) >= n {
			break
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

func readTail(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	off := st.Size() - max
	if off < 0 {
		off = 0
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	if off > 0 {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:] // drop the partial first line
		}
	}
	return b, nil
}

// Entry is one access-log line.
type Entry struct {
	Time   time.Time `json:"time"`
	Kind   string    `json:"kind"` // setup, login, logout, open, close, denied
	Node   string    `json:"node,omitempty"`
	User   string    `json:"user,omitempty"`
	IP     string    `json:"ip,omitempty"`
	OK     bool      `json:"ok"`
	Detail string    `json:"detail,omitempty"`
}

// Access writes the audit trail and remembers the latest connection.
type Access struct {
	f *File

	mu   sync.Mutex
	last *Entry
}

// OpenAccess opens the access log and recovers the latest connection from it.
func OpenAccess(path string) (*Access, error) {
	f, err := Open(path, 512<<10)
	if err != nil {
		return nil, err
	}
	a := &Access{f: f}
	lines := Tail(path, 200)
	for i := len(lines) - 1; i >= 0; i-- {
		var e Entry
		if json.Unmarshal([]byte(lines[i]), &e) == nil && e.Kind == "open" {
			a.last = &e
			break
		}
	}
	return a, nil
}

// Add records one event.
func (a *Access) Add(e Entry) {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	b, _ := json.Marshal(e)
	_, _ = a.f.Write(append(b, '\n'))
	if e.Kind == "open" {
		a.mu.Lock()
		a.last = &e
		a.mu.Unlock()
	}
}

// Last returns the latest console connection, if any.
func (a *Access) Last() *Entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.last == nil {
		return nil
	}
	e := *a.last
	return &e
}

// Recent returns up to n entries, newest last.
func (a *Access) Recent(n int) []Entry {
	var out []Entry
	for _, l := range Tail(a.f.Path, n) {
		var e Entry
		if json.Unmarshal([]byte(l), &e) == nil {
			out = append(out, e)
		}
	}
	return out
}
