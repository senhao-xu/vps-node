package adminauth

import (
	"sync"
	"time"
)

const defaultMaxLimiterEntries = 10000

type limiterEntry struct {
	failures    int
	windowStart time.Time
	lockedUntil time.Time
}

type Limiter struct {
	mu         sync.Mutex
	entries    map[string]*limiterEntry
	Max        int
	Window     time.Duration
	Lockout    time.Duration
	MaxEntries int
}

func NewLimiter(max int, window, lockout time.Duration) *Limiter {
	return &Limiter{
		entries:    map[string]*limiterEntry{},
		Max:        max,
		Window:     window,
		Lockout:    lockout,
		MaxEntries: defaultMaxLimiterEntries,
	}
}

func (l *Limiter) isExpired(e *limiterEntry, now time.Time) bool {
	return now.Sub(e.windowStart) >= l.Window && !now.Before(e.lockedUntil)
}

func (l *Limiter) pruneLocked(now time.Time) {
	maxEntries := l.MaxEntries
	if maxEntries <= 0 {
		maxEntries = defaultMaxLimiterEntries
	}
	if len(l.entries) < maxEntries {
		return
	}
	for k, e := range l.entries {
		if l.isExpired(e, now) {
			delete(l.entries, k)
		}
	}
	for len(l.entries) >= maxEntries {
		var oldestKey string
		var oldestTime time.Time
		first := true
		for k, e := range l.entries {
			if first || e.windowStart.Before(oldestTime) {
				oldestKey = k
				oldestTime = e.windowStart
				first = false
			}
		}
		if first {
			break
		}
		delete(l.entries, oldestKey)
	}
}

func (l *Limiter) Blocked(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if !ok {
		return false
	}
	if now.Before(e.lockedUntil) {
		return true
	}
	if l.isExpired(e, now) {
		delete(l.entries, key)
	}
	return false
}

func (l *Limiter) Fail(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if !ok {
		l.pruneLocked(now)
		e = &limiterEntry{windowStart: now}
		l.entries[key] = e
	} else if now.Sub(e.windowStart) >= l.Window {
		e = &limiterEntry{windowStart: now}
		l.entries[key] = e
	}
	e.failures++
	if e.failures >= l.Max {
		e.lockedUntil = now.Add(l.Lockout)
	}
}

func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}
