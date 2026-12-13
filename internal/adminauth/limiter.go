package adminauth

import (
	"sync"
	"time"
)

const defaultMaxLimiterEntries = 10000

type limiterEntry struct {
	failures    int
	inFlight    int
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
	return e.inFlight == 0 && now.Sub(e.windowStart) >= l.Window && !now.Before(e.lockedUntil)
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
		var oldestIdleKey, oldestAnyKey string
		var oldestIdleTime, oldestAnyTime time.Time
		hasIdle := false
		hasAny := false
		for k, e := range l.entries {
			if !hasAny || e.windowStart.Before(oldestAnyTime) {
				oldestAnyKey = k
				oldestAnyTime = e.windowStart
				hasAny = true
			}
			if e.inFlight == 0 && (!hasIdle || e.windowStart.Before(oldestIdleTime)) {
				oldestIdleKey = k
				oldestIdleTime = e.windowStart
				hasIdle = true
			}
		}
		if hasIdle {
			delete(l.entries, oldestIdleKey)
		} else if hasAny {
			delete(l.entries, oldestAnyKey)
		} else {
			break
		}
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
		return false
	}
	if !e.lockedUntil.IsZero() && e.inFlight == 0 {
		delete(l.entries, key)
		return false
	}
	return e.failures+e.inFlight >= l.Max
}

// Begin atomically reserves an in-flight login attempt slot for key. It
// returns false if key is locked out or already at Max (failures + in-flight),
// preventing concurrent requests from bypassing the rate limit before slow
// password hashing completes. Callers must finalize a true return with
// FailAttempt, SucceedAttempt, or Release.
func (l *Limiter) Begin(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Max <= 0 {
		return false
	}
	e, ok := l.entries[key]
	if !ok {
		l.pruneLocked(now)
		l.entries[key] = &limiterEntry{inFlight: 1, windowStart: now}
		return true
	}
	if now.Before(e.lockedUntil) {
		return false
	}
	if e.inFlight == 0 && (now.Sub(e.windowStart) >= l.Window || !e.lockedUntil.IsZero()) {
		e.failures = 0
		e.windowStart = now
		e.lockedUntil = time.Time{}
	}
	if e.failures+e.inFlight >= l.Max {
		return false
	}
	e.inFlight++
	return true
}

// Release frees an in-flight reservation without recording a failure (e.g. on
// a transient DB error or when a secondary limiter rejected the request).
func (l *Limiter) Release(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if !ok {
		return
	}
	if e.inFlight > 0 {
		e.inFlight--
	}
	if e.inFlight == 0 && e.failures == 0 && e.lockedUntil.IsZero() {
		delete(l.entries, key)
	}
}

// FailAttempt converts one reserved in-flight attempt into a recorded failure,
// locking out key once failures reach Max.
func (l *Limiter) FailAttempt(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if !ok {
		l.pruneLocked(now)
		e = &limiterEntry{windowStart: now}
		l.entries[key] = e
	} else {
		if e.inFlight > 0 {
			e.inFlight--
		}
		if e.inFlight == 0 && e.failures == 0 && now.Sub(e.windowStart) >= l.Window {
			e.windowStart = now
		}
	}
	e.failures++
	if e.failures >= l.Max {
		e.lockedUntil = now.Add(l.Lockout)
	}
}

// SucceedAttempt completes a reserved in-flight attempt on successful login,
// clearing recorded failures and any lockout for key.
func (l *Limiter) SucceedAttempt(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if !ok {
		return
	}
	if e.inFlight > 0 {
		e.inFlight--
	}
	e.failures = 0
	e.lockedUntil = time.Time{}
	if e.inFlight == 0 {
		delete(l.entries, key)
	}
}

func (l *Limiter) Fail(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if !ok {
		l.pruneLocked(now)
		e = &limiterEntry{windowStart: now}
		l.entries[key] = e
	} else if e.inFlight == 0 && now.Sub(e.windowStart) >= l.Window {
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
