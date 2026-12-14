// Package config holds the settings the owner can change on the phone.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Settings are stored as JSON in the state directory.
type Settings struct {
	Name        string `json:"name"`          // shown in the console; default: phone model
	Hostname    string `json:"hostname"`      // tailnet name; takes effect after a restart
	Tier        int    `json:"tier"`          // 120, 240, 360, 480 or 720
	ScreenOff   bool   `json:"screen_off"`    // turn the display off while someone controls the phone
	KeepAwake   bool   `json:"keep_awake"`    // hold a kernel wake lock
	IdleStopSec int    `json:"idle_stop_sec"` // stop capturing this long after the last viewer leaves
}

// Defaults for a fresh install.
func Defaults() Settings {
	return Settings{Tier: 240, ScreenOff: true, KeepAwake: true, IdleStopSec: 60}
}

// Store is safe for concurrent use.
type Store struct {
	path string
	mu   sync.Mutex
	s    Settings
}

// Open loads path. It always returns a usable store: on error the settings
// are the defaults and the next Set overwrites the damaged file.
func Open(path string) (*Store, error) {
	st := &Store{path: path, s: Defaults()}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	s := Defaults()
	if err := json.Unmarshal(b, &s); err != nil {
		return st, fmt.Errorf("%s: %w", path, err)
	}
	st.s = s.sanitized()
	return st, nil
}

func (s Settings) sanitized() Settings {
	switch s.Tier {
	case 120, 240, 360, 480, 720:
	default:
		s.Tier = 240
	}
	if s.IdleStopSec < 10 || s.IdleStopSec > 3600 {
		s.IdleStopSec = 60
	}
	return s
}

// Get returns a copy of the settings.
func (st *Store) Get() Settings {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.s
}

// IdleStop is IdleStopSec as a duration.
func (s Settings) IdleStop() time.Duration { return time.Duration(s.IdleStopSec) * time.Second }

// Set changes one setting by its JSON name and saves.
func (st *Store) Set(key, value string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	s := st.s
	switch key {
	case "name":
		value = strings.TrimSpace(value)
		if utf8.RuneCountInString(value) > 24 {
			return errors.New("名字最多 24 个字")
		}
		s.Name = value
	case "hostname":
		value = strings.ToLower(strings.TrimSpace(value))
		for _, r := range value {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return errors.New("设备名只能用小写字母、数字和 -")
			}
		}
		if len(value) > 40 {
			return errors.New("设备名最多 40 个字符")
		}
		s.Hostname = value
	case "tier":
		n, err := strconv.Atoi(strings.TrimSuffix(value, "p"))
		if err != nil || (n != 120 && n != 240 && n != 360 && n != 480 && n != 720) {
			return errors.New("画质只有 120p / 240p / 360p / 480p / 720p")
		}
		s.Tier = n
	case "screen_off", "keep_awake":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return errors.New("只能是 true 或 false")
		}
		if key == "screen_off" {
			s.ScreenOff = b
		} else {
			s.KeepAwake = b
		}
	case "idle_stop_sec":
		n, err := strconv.Atoi(value)
		if err != nil || n < 10 || n > 3600 {
			return errors.New("要在 10 到 3600 秒之间")
		}
		s.IdleStopSec = n
	default:
		return fmt.Errorf("没有这个设置：%s", key)
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := st.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, st.path); err != nil {
		return err
	}
	st.s = s
	return nil
}
