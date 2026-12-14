// Package auth keeps the access passcode and login sessions.
//
// Tailscale already proves which of the owner's devices is connecting; the
// passcode is the second lock, for a phone or laptop that is lost while
// still logged in to the tailnet.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

const (
	MinLen = 6
	MaxLen = 64

	SessionTTL  = 30 * 24 * time.Hour
	maxSessions = 20

	freeTries    = 5                // wrong passcodes before a device is locked out
	baseLock     = 15 * time.Minute // first lockout; doubles after each further miss
	maxLock      = 6 * time.Hour
	globalWindow = time.Hour
	globalTries  = 20 // misses from all devices together per hour
)

var (
	ErrNoPasscode  = errors.New("还没设置访问口令")
	ErrHasPasscode = errors.New("访问口令已经设置过了")
	ErrBadLength   = fmt.Errorf("口令要 %d 到 %d 个字符", MinLen, MaxLen)
)

// WrongError is a wrong passcode; Left tries remain before a lockout.
type WrongError struct{ Left int }

func (e WrongError) Error() string { return fmt.Sprintf("口令不对，还能再试 %d 次", e.Left) }

// LockedError means too many wrong passcodes.
type LockedError struct{ Until time.Time }

func (e LockedError) Error() string {
	return fmt.Sprintf("输错太多次，%s 后再试", e.Until.Format("15:04"))
}

type passHash struct {
	Salt    []byte `json:"salt"`
	Hash    []byte `json:"hash"`
	Time    uint32 `json:"t"`
	Memory  uint32 `json:"m"`
	Threads uint8  `json:"p"`
	SetAt   int64  `json:"set_at"`
}

type session struct {
	Node    string `json:"node"`
	Created int64  `json:"created"`
	Expires int64  `json:"expires"`
}

type failState struct {
	count int
	until time.Time
}

// Store is safe for concurrent use.
type Store struct {
	dir string
	now func() time.Time

	mu       sync.Mutex
	pass     *passHash
	sessions map[string]session // key: hex sha256 of the token
	fails    map[string]*failState
	global   []time.Time

	hashMu sync.Mutex // one argon2 at a time keeps memory bounded
}

// Open loads (or initialises) the store in dir.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, now: time.Now, sessions: map[string]session{}, fails: map[string]*failState{}}
	if b, err := os.ReadFile(s.path("passcode.json")); err == nil {
		var p passHash
		if err := json.Unmarshal(b, &p); err != nil || len(p.Hash) == 0 {
			return nil, fmt.Errorf("passcode.json is damaged; reset the passcode")
		}
		s.pass = &p
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if b, err := os.ReadFile(s.path("sessions.json")); err == nil {
		_ = json.Unmarshal(b, &s.sessions)
		if s.sessions == nil {
			s.sessions = map[string]session{}
		}
	}
	return s, nil
}

func (s *Store) path(name string) string { return filepath.Join(s.dir, name) }

// HasPasscode reports whether a passcode has been set.
func (s *Store) HasPasscode() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pass != nil
}

// Setup sets the first passcode and returns a session token for node.
func (s *Store) Setup(node, pass string) (string, error) {
	if err := checkLen(pass); err != nil {
		return "", err
	}
	h, err := s.hash(pass, nil)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pass != nil {
		return "", ErrHasPasscode
	}
	if err := writeJSON(s.path("passcode.json"), h); err != nil {
		return "", err
	}
	s.pass = h
	return s.newSessionLocked(node)
}

// Login checks pass for node and returns a session token.
func (s *Store) Login(node, pass string) (string, error) {
	s.mu.Lock()
	if s.pass == nil {
		s.mu.Unlock()
		return "", ErrNoPasscode
	}
	if err := s.lockedLocked(node); err != nil {
		s.mu.Unlock()
		return "", err
	}
	stored := *s.pass
	s.mu.Unlock()

	got, err := s.hash(pass, &stored)
	if err != nil {
		return "", err
	}
	ok := subtle.ConstantTimeCompare(got.Hash, stored.Hash) == 1

	s.mu.Lock()
	defer s.mu.Unlock()
	if !ok {
		return "", s.failLocked(node)
	}
	delete(s.fails, node)
	return s.newSessionLocked(node)
}

func (s *Store) lockedLocked(node string) error {
	now := s.now()
	if f := s.fails[node]; f != nil && now.Before(f.until) {
		return LockedError{f.until}
	}
	s.pruneGlobalLocked(now)
	if len(s.global) >= globalTries {
		return LockedError{s.global[0].Add(globalWindow)}
	}
	return nil
}

func (s *Store) failLocked(node string) error {
	now := s.now()
	s.global = append(s.global, now)
	f := s.fails[node]
	if f == nil {
		f = &failState{}
		s.fails[node] = f
	}
	f.count++
	if f.count < freeTries {
		return WrongError{Left: freeTries - f.count}
	}
	lock := baseLock << (f.count - freeTries)
	if lock > maxLock || lock <= 0 {
		lock = maxLock
	}
	f.until = now.Add(lock)
	return LockedError{f.until}
}

func (s *Store) pruneGlobalLocked(now time.Time) {
	i := 0
	for i < len(s.global) && now.Sub(s.global[i]) > globalWindow {
		i++
	}
	s.global = s.global[i:]
}

// Check validates a session token for node.
func (s *Store) Check(token, node string) bool {
	if token == "" {
		return false
	}
	key := tokenKey(token)
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[key]
	if !ok {
		return false
	}
	if s.now().Unix() > sess.Expires {
		delete(s.sessions, key)
		_ = writeJSON(s.path("sessions.json"), s.sessions)
		return false
	}
	return subtle.ConstantTimeCompare([]byte(sess.Node), []byte(node)) == 1
}

// Logout ends one session.
func (s *Store) Logout(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sessions[tokenKey(token)]; ok {
		delete(s.sessions, tokenKey(token))
		_ = writeJSON(s.path("sessions.json"), s.sessions)
	}
}

// Reset removes the passcode and every session; the next visitor sets a new one.
func (s *Store) Reset() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pass = nil
	s.sessions = map[string]session{}
	s.fails = map[string]*failState{}
	s.global = nil
	if err := os.Remove(s.path("passcode.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeJSON(s.path("sessions.json"), s.sessions)
}

// SessionCount returns how many sessions are alive.
func (s *Store) SessionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, now := 0, s.now().Unix()
	for _, v := range s.sessions {
		if v.Expires >= now {
			n++
		}
	}
	return n
}

func (s *Store) newSessionLocked(node string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	now := s.now()
	// Drop expired sessions, then the oldest ones beyond the cap.
	for k, v := range s.sessions {
		if v.Expires < now.Unix() {
			delete(s.sessions, k)
		}
	}
	if len(s.sessions) >= maxSessions {
		keys := make([]string, 0, len(s.sessions))
		for k := range s.sessions {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return s.sessions[keys[i]].Created < s.sessions[keys[j]].Created })
		for _, k := range keys[:len(keys)-maxSessions+1] {
			delete(s.sessions, k)
		}
	}
	s.sessions[tokenKey(token)] = session{Node: node, Created: now.Unix(), Expires: now.Add(SessionTTL).Unix()}
	if err := writeJSON(s.path("sessions.json"), s.sessions); err != nil {
		return "", err
	}
	return token, nil
}

// hash derives the passcode hash; with ref it reuses ref's salt and costs.
func (s *Store) hash(pass string, ref *passHash) (*passHash, error) {
	s.hashMu.Lock()
	defer s.hashMu.Unlock()
	h := &passHash{Time: 2, Memory: 32 * 1024, Threads: 2, SetAt: s.now().Unix()}
	if ref != nil {
		h.Salt, h.Time, h.Memory, h.Threads = ref.Salt, ref.Time, ref.Memory, ref.Threads
	} else {
		h.Salt = make([]byte, 16)
		if _, err := rand.Read(h.Salt); err != nil {
			return nil, err
		}
	}
	h.Hash = argon2.IDKey([]byte(pass), h.Salt, h.Time, h.Memory, h.Threads, 32)
	return h, nil
}

func checkLen(pass string) error {
	n := utf8.RuneCountInString(pass)
	if n < MinLen || n > MaxLen {
		return ErrBadLength
	}
	return nil
}

func tokenKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
