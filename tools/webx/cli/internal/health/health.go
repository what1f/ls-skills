package health

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	stateFileName    = "health.json"
	strikesToTrip    = 2
	strikeWindow     = 10 * time.Minute
	serverCooldown   = 5 * time.Minute
	anonRateCooldown = 10 * time.Minute
	keyRateCooldown  = 5 * time.Minute
	authCooldown     = 5 * time.Minute
)

// FailureKind categorizes a provider error for circuit breaking.
type FailureKind string

const (
	FailureNone      FailureKind = ""
	FailureRateLimit FailureKind = "rate_limit"
	FailureQuota     FailureKind = "quota"
	FailureAuth      FailureKind = "auth"
	FailureServer    FailureKind = "server"
	FailureTimeout   FailureKind = "timeout"
	FailureNetwork   FailureKind = "network"
)

// Entry tracks persisted failure state for one provider.
type Entry struct {
	Strikes      int       `json:"strikes,omitempty"`
	LastStrikeAt time.Time `json:"last_strike_at,omitempty"`
	Until        time.Time `json:"until,omitempty"`
	Reason       string    `json:"reason,omitempty"`
}

// CooldownInfo describes an active cooldown for a provider.
type CooldownInfo struct {
	Until     time.Time     `json:"until"`
	Remaining time.Duration `json:"-"`
	Reason    string        `json:"reason"`
	Strikes   int           `json:"strikes"`
}

// Store persists cross-process provider health in cacheDir/health.json.
type Store struct {
	mu   sync.Mutex
	path string
	now  func() time.Time
}

// NewStore creates a health store in cacheDir.
func NewStore(cacheDir string) *Store {
	return &Store{
		path: filepath.Join(cacheDir, stateFileName),
		now:  time.Now,
	}
}

// WithClock overrides the clock (used in tests).
func (s *Store) WithClock(fn func() time.Time) *Store {
	s.now = fn
	return s
}

// Cooldown returns active cooldown info for provider, or nil if healthy.
func (s *Store) Cooldown(provider string) *CooldownInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.readLocked()
	entry, ok := state[provider]
	if !ok {
		return nil
	}
	now := s.now()
	if entry.Until.IsZero() || !entry.Until.After(now) {
		return nil
	}
	strikes := entry.Strikes
	if strikes <= 0 {
		strikes = 1
	}
	return &CooldownInfo{
		Until:     entry.Until,
		Remaining: entry.Until.Sub(now),
		Reason:    entry.Reason,
		Strikes:   strikes,
	}
}

// RecordSuccess clears any failure state for provider.
func (s *Store) RecordSuccess(provider string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.readLocked()
	if _, ok := state[provider]; !ok {
		return
	}
	delete(state, provider)
	_ = s.writeLocked(state)
}

// RecordFailure records a failure and opens the breaker when thresholds are met.
func (s *Store) RecordFailure(provider string, kind FailureKind, reason string, keyless bool, retryAfter time.Duration) {
	if kind == FailureNone {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	state := s.readLocked()
	entry := state[provider]

	switch kind {
	case FailureRateLimit, FailureQuota:
		d := keyRateCooldown
		if keyless {
			d = anonRateCooldown
		}
		if retryAfter > 0 {
			if retryAfter > 30*time.Minute {
				retryAfter = 30 * time.Minute
			}
			d = retryAfter
		}
		entry.Strikes++
		entry.LastStrikeAt = now
		entry.Until = now.Add(d)
		entry.Reason = reason
	case FailureAuth:
		entry.Strikes++
		entry.LastStrikeAt = now
		entry.Until = now.Add(authCooldown)
		entry.Reason = reason
	case FailureServer, FailureTimeout, FailureNetwork:
		if !entry.LastStrikeAt.IsZero() && now.Sub(entry.LastStrikeAt) <= strikeWindow {
			entry.Strikes++
		} else {
			entry.Strikes = 1
		}
		entry.LastStrikeAt = now
		entry.Reason = reason
		if entry.Strikes >= strikesToTrip {
			entry.Until = now.Add(serverCooldown)
		}
	}

	state[provider] = entry
	_ = s.writeLocked(state)
}

// Describe formats a concise human-readable cooldown summary.
func (c *CooldownInfo) Describe() string {
	if c == nil {
		return ""
	}
	mins := int(math.Ceil(c.Remaining.Minutes()))
	if mins < 1 {
		mins = 1
	}
	return fmt.Sprintf("cooling down (%s, %dm left)", c.Reason, mins)
}

func (s *Store) readLocked() map[string]Entry {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return map[string]Entry{}
	}
	var out map[string]Entry
	if err := json.Unmarshal(data, &out); err != nil || out == nil {
		return map[string]Entry{}
	}
	return out
}

func (s *Store) writeLocked(state map[string]Entry) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".health-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, s.path)
}
