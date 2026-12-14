package auth

import (
	"errors"
	"testing"
	"time"
)

func TestSetupLoginLockout(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return clock }

	if s.HasPasscode() {
		t.Fatal("fresh store has a passcode")
	}
	if _, err := s.Login("pc", "whatever"); !errors.Is(err, ErrNoPasscode) {
		t.Fatalf("login before setup: %v", err)
	}
	if _, err := s.Setup("pc", "12345"); !errors.Is(err, ErrBadLength) {
		t.Fatalf("short passcode: %v", err)
	}
	tok, err := s.Setup("pc", "圣诞快乐2026")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Setup("pc", "another-one"); !errors.Is(err, ErrHasPasscode) {
		t.Fatalf("second setup: %v", err)
	}
	if !s.Check(tok, "pc") {
		t.Fatal("setup token rejected")
	}
	if s.Check(tok, "phone") {
		t.Fatal("token accepted from another device")
	}

	// Reopen from disk: passcode and session survive a restart.
	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s2.now = s.now
	if !s2.HasPasscode() || !s2.Check(tok, "pc") {
		t.Fatal("state lost after reopen")
	}

	for i := 1; i < freeTries; i++ {
		var we WrongError
		if _, err := s2.Login("phone", "wrong-pass"); !errors.As(err, &we) || we.Left != freeTries-i {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	var le LockedError
	if _, err := s2.Login("phone", "wrong-pass"); !errors.As(err, &le) {
		t.Fatalf("expected lockout, got %v", err)
	}
	if _, err := s2.Login("phone", "圣诞快乐2026"); !errors.As(err, &le) {
		t.Fatalf("right passcode during lockout must still be refused, got %v", err)
	}
	// Another device is not affected by the first one's lockout.
	tok2, err := s2.Login("laptop", "圣诞快乐2026")
	if err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(baseLock + time.Second)
	if _, err := s2.Login("phone", "圣诞快乐2026"); err != nil {
		t.Fatalf("after lockout: %v", err)
	}

	s2.Logout(tok2)
	if s2.Check(tok2, "laptop") {
		t.Fatal("logged-out token still valid")
	}

	clock = clock.Add(SessionTTL + time.Hour)
	if s2.Check(tok, "pc") {
		t.Fatal("expired token accepted")
	}

	if err := s2.Reset(); err != nil {
		t.Fatal(err)
	}
	s3, _ := Open(dir)
	if s3.HasPasscode() {
		t.Fatal("reset did not remove the passcode")
	}
}

func TestGlobalLimit(t *testing.T) {
	s, _ := Open(t.TempDir())
	clock := time.Now()
	s.now = func() time.Time { return clock }
	if _, err := s.Setup("a", "correct-horse"); err != nil {
		t.Fatal(err)
	}
	// Spread misses over many "devices" so no single one is locked.
	for i := 0; i < globalTries; i++ {
		_, _ = s.Login(string(rune('a'+i%26))+"x", "nope-nope")
	}
	var le LockedError
	if _, err := s.Login("fresh-device", "correct-horse"); !errors.As(err, &le) {
		t.Fatalf("global limit not applied: %v", err)
	}
	clock = clock.Add(globalWindow + time.Minute)
	if _, err := s.Login("fresh-device", "correct-horse"); err != nil {
		t.Fatalf("global limit should expire: %v", err)
	}
}
