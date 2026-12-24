package adminauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vps-node/internal/db"
)

func newTestDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := d.Migrate(context.Background()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return d
}

func TestHashPasswordAndCheck(t *testing.T) {
	hash, err := HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if hash == "correct-horse-battery" {
		t.Fatal("hash must not equal plaintext")
	}
	if !CheckPassword(hash, "correct-horse-battery") {
		t.Fatal("expected password to verify")
	}
	if CheckPassword(hash, "wrong-password") {
		t.Fatal("expected wrong password to fail")
	}
	if CheckPassword("not-a-bcrypt-hash", "anything") {
		t.Fatal("expected malformed hash to fail")
	}
}

func TestNewTokenAndHash(t *testing.T) {
	a, err := NewToken()
	if err != nil {
		t.Fatalf("new token: %v", err)
	}
	b, _ := NewToken()
	if a == b {
		t.Fatal("expected unique tokens")
	}
	if len(a) != 64 {
		t.Fatalf("expected 64-char hex token, got %d", len(a))
	}
	if HashToken(a) == a || len(HashToken(a)) != 64 {
		t.Fatal("token hash must be a hex sha256 digest")
	}
	if HashToken(a) != HashToken(a) {
		t.Fatal("token hash must be deterministic")
	}
}

func TestNewURLToken(t *testing.T) {
	a, err := NewURLToken(16)
	if err != nil {
		t.Fatalf("new url token: %v", err)
	}
	b, _ := NewURLToken(16)
	if a == b {
		t.Fatal("expected unique tokens")
	}
	if len(a) != 22 {
		t.Fatalf("expected 22-char base64url token, got %d (%q)", len(a), a)
	}
	for _, r := range a {
		if !('A' <= r && r <= 'Z' || 'a' <= r && r <= 'z' || '0' <= r && r <= '9' || r == '-' || r == '_') {
			t.Fatalf("token contains non-URL-safe character %q", r)
		}
	}
	if _, err := NewURLToken(15); err == nil {
		t.Fatal("expected error below 16 bytes of entropy")
	}
	long, err := NewURLToken(32)
	if err != nil || len(long) != 43 {
		t.Fatalf("32-byte token: len=%d err=%v", len(long), err)
	}
}

func TestSessionCookieLifetime(t *testing.T) {
	w := httptest.NewRecorder()
	SetSessionCookie(w, "token", false, 24*time.Hour)

	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != CookieName {
		t.Fatalf("expected one %s cookie, got %v", CookieName, cookies)
	}
	if cookies[0].MaxAge != 24*60*60 {
		t.Fatalf("session cookie must persist for the session TTL, got Max-Age %d", cookies[0].MaxAge)
	}

	w = httptest.NewRecorder()
	ClearSessionCookie(w, false)
	if cookies = w.Result().Cookies(); len(cookies) != 1 || cookies[0].MaxAge >= 0 {
		t.Fatalf("cleared session cookie must be expired, got %v", cookies)
	}
}

func TestSessionsLifecycle(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()

	if _, err := d.ExecContext(ctx,
		`INSERT INTO admins (username, password_hash, created_at, updated_at) VALUES ('root', 'hash', 1, 1)`); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	var adminID int64
	if err := d.QueryRowContext(ctx, `SELECT id FROM admins WHERE username = 'root'`).Scan(&adminID); err != nil {
		t.Fatalf("load admin: %v", err)
	}

	s := NewSessions(d.DB, time.Hour, false)
	token, err := s.Create(ctx, adminID)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	gotID, err := s.Resolve(ctx, token)
	if err != nil {
		t.Fatalf("resolve session: %v", err)
	}
	if gotID != adminID {
		t.Fatalf("expected admin %d, got %d", adminID, gotID)
	}

	if _, err := s.Resolve(ctx, "bogus-token"); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("expected invalid session for bogus token, got %v", err)
	}
	if _, err := s.Resolve(ctx, ""); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("expected invalid session for empty token, got %v", err)
	}

	if err := s.Revoke(ctx, token); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := s.Resolve(ctx, token); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("expected revoked session to be invalid, got %v", err)
	}
}

func TestSessionsExpire(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()

	if _, err := d.ExecContext(ctx,
		`INSERT INTO admins (username, password_hash, created_at, updated_at) VALUES ('root', 'hash', 1, 1)`); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	var adminID int64
	_ = d.QueryRowContext(ctx, `SELECT id FROM admins WHERE username = 'root'`).Scan(&adminID)

	s := NewSessions(d.DB, -time.Second, false)
	token, err := s.Create(ctx, adminID)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if _, err := s.Resolve(ctx, token); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("expected expired session, got %v", err)
	}
}

func TestSessionsSlidingRefresh(t *testing.T) {
	d := newTestDB(t)
	ctx := context.Background()

	if _, err := d.ExecContext(ctx,
		`INSERT INTO admins (username, password_hash, created_at, updated_at) VALUES ('root', 'hash', 1, 1)`); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	var adminID int64
	_ = d.QueryRowContext(ctx, `SELECT id FROM admins WHERE username = 'root'`).Scan(&adminID)

	s := NewSessions(d.DB, 2*time.Hour, false)
	token, _ := s.Create(ctx, adminID)
	hash := HashToken(token)

	var firstExpiry int64
	if err := d.QueryRowContext(ctx, `SELECT expires_at FROM admin_sessions WHERE token_hash = ?`, hash).Scan(&firstExpiry); err != nil {
		t.Fatalf("read expiry: %v", err)
	}

	// Within TouchInterval, Resolve must not issue unnecessary write updates.
	if _, err := s.Resolve(ctx, token); err != nil {
		t.Fatalf("resolve within touch window: %v", err)
	}
	var throttledExpiry int64
	if err := d.QueryRowContext(ctx, `SELECT expires_at FROM admin_sessions WHERE token_hash = ?`, hash).Scan(&throttledExpiry); err != nil {
		t.Fatalf("read throttled expiry: %v", err)
	}
	if throttledExpiry != firstExpiry {
		t.Fatalf("expected expiry unchanged within TouchInterval, got %d vs %d", throttledExpiry, firstExpiry)
	}

	// Once TouchInterval elapses, Resolve advances the sliding expiry.
	s.TouchInterval = time.Second
	time.Sleep(1100 * time.Millisecond)
	if _, err := s.Resolve(ctx, token); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	var secondExpiry int64
	if err := d.QueryRowContext(ctx, `SELECT expires_at FROM admin_sessions WHERE token_hash = ?`, hash).Scan(&secondExpiry); err != nil {
		t.Fatalf("read expiry: %v", err)
	}
	if secondExpiry <= firstExpiry {
		t.Fatalf("expected sliding expiry to advance, %d <= %d", secondExpiry, firstExpiry)
	}
}

func TestLimiterLockout(t *testing.T) {
	l := NewLimiter(3, time.Minute, time.Minute)
	now := time.Now()
	key := "1.2.3.4|root"

	l.Fail(key, now)
	l.Fail(key, now.Add(time.Second))
	if l.Blocked(key, now.Add(2*time.Second)) {
		t.Fatal("expected not blocked below max failures")
	}

	l.Fail(key, now.Add(2*time.Second))
	if !l.Blocked(key, now.Add(3*time.Second)) {
		t.Fatal("expected blocked at max failures")
	}
	if !l.Blocked(key, now.Add(61*time.Second)) {
		t.Fatal("expected still blocked within lockout window")
	}
	if l.Blocked(key, now.Add(63*time.Second)) {
		t.Fatal("expected lockout to expire")
	}
}

func TestLimiterWindowReset(t *testing.T) {
	l := NewLimiter(3, time.Minute, time.Minute)
	now := time.Now()
	key := "1.2.3.4|root"

	l.Fail(key, now)
	l.Fail(key, now.Add(10*time.Second))
	l.Fail(key, now.Add(2*time.Minute))
	if l.Blocked(key, now.Add(2*time.Minute)) {
		t.Fatal("expected failure window to reset, old failures must not count")
	}
}

func TestLimiterReset(t *testing.T) {
	l := NewLimiter(1, time.Minute, time.Minute)
	now := time.Now()
	key := "k"
	l.Fail(key, now)
	if !l.Blocked(key, now) {
		t.Fatal("expected blocked")
	}
	l.Reset(key)
	if l.Blocked(key, now) {
		t.Fatal("expected reset to clear block")
	}
}

func TestLimiterKeysIndependent(t *testing.T) {
	l := NewLimiter(2, time.Minute, time.Minute)
	now := time.Now()
	l.Fail("a|root", now)
	l.Fail("b|root", now)
	l.Fail("a|root", now.Add(time.Second))
	if l.Blocked("b|root", now.Add(2*time.Second)) {
		t.Fatal("keys must be tracked independently")
	}
	if !l.Blocked("a|root", now.Add(2*time.Second)) {
		t.Fatal("expected first key blocked")
	}
}

func TestLimiterBoundsEntriesAndPrunesExpired(t *testing.T) {
	l := NewLimiter(2, time.Minute, time.Minute)
	l.MaxEntries = 3
	now := time.Now()

	l.Fail("ip|u1", now)
	l.Fail("ip|u2", now.Add(time.Second))
	l.Fail("ip|u3", now.Add(2*time.Second))
	l.Fail("ip|u4", now.Add(3*time.Second))
	if got := len(l.entries); got > 3 {
		t.Fatalf("expected at most 3 entries, got %d", got)
	}

	later := now.Add(5 * time.Minute)
	l.Fail("ip|fresh", later)
	if got := len(l.entries); got != 1 {
		t.Fatalf("expected expired entries to be pruned, got %d", got)
	}
}

func TestLimiterBeginPreventsConcurrentBurstBypass(t *testing.T) {
	const maxAttempts = 5
	const burst = 32
	l := NewLimiter(maxAttempts, time.Minute, time.Minute)
	now := time.Now()
	key := "1.2.3.4|admin"

	var allowed atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < burst; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if !l.Begin(key, now) {
				return
			}
			allowed.Add(1)
			// Simulate slow password verification before recording failure.
			time.Sleep(10 * time.Millisecond)
			l.FailAttempt(key, now)
		}()
	}
	close(start)
	wg.Wait()

	if got := allowed.Load(); got != maxAttempts {
		t.Fatalf("concurrent burst allowed %d attempts, want exactly %d", got, maxAttempts)
	}
	if !l.Blocked(key, now.Add(time.Second)) {
		t.Fatal("key must be locked out after failed burst")
	}
	if l.Begin(key, now.Add(time.Second)) {
		t.Fatal("Begin must reject while locked out")
	}
	if !l.Begin(key, now.Add(2*time.Minute)) {
		t.Fatal("Begin must succeed after lockout expires")
	}
	l.SucceedAttempt(key)
	if l.Blocked(key, now.Add(2*time.Minute)) {
		t.Fatal("SucceedAttempt must leave key unblocked")
	}
}

func TestLimiterReleaseFreesSlotWithoutCountingFailure(t *testing.T) {
	l := NewLimiter(2, time.Minute, time.Minute)
	now := time.Now()
	key := "1.2.3.4|admin"

	if !l.Begin(key, now) {
		t.Fatal("first Begin must succeed")
	}
	if !l.Begin(key, now) {
		t.Fatal("second Begin must succeed")
	}
	if l.Begin(key, now) {
		t.Fatal("third concurrent Begin must be blocked")
	}
	l.Release(key)
	l.Release(key)

	if l.Blocked(key, now) {
		t.Fatal("released slots must not block")
	}
	if !l.Begin(key, now) {
		t.Fatal("Begin after Release must succeed")
	}
	l.SucceedAttempt(key)
}

func TestSameOriginRequest(t *testing.T) {
	newReq := func(method string, headers map[string]string) *http.Request {
		r := httptest.NewRequest(method, "https://panel.example.com/api/admin/me", nil)
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		return r
	}
	cases := []struct {
		name string
		req  *http.Request
		want bool
	}{
		{"headerless non-browser passes", newReq(http.MethodPost, nil), true},
		{"same-origin passes", newReq(http.MethodPost, map[string]string{"Origin": "https://panel.example.com", "Sec-Fetch-Site": "same-origin"}), true},
		{"fetch-site none passes", newReq(http.MethodPost, map[string]string{"Sec-Fetch-Site": "none"}), true},
		{"cross-site origin rejected", newReq(http.MethodPost, map[string]string{"Origin": "https://evil.example.com"}), false},
		{"cross-site fetch-site rejected", newReq(http.MethodPost, map[string]string{"Sec-Fetch-Site": "cross-site"}), false},
		{"same-site fetch-site rejected", newReq(http.MethodPost, map[string]string{"Sec-Fetch-Site": "same-site"}), false},
		{"null origin rejected", newReq(http.MethodPost, map[string]string{"Origin": "null"}), false},
		{"scheme difference on same host passes", newReq(http.MethodPost, map[string]string{"Origin": "http://panel.example.com"}), true},
		{"port mismatch rejected", newReq(http.MethodPost, map[string]string{"Origin": "https://panel.example.com:8443"}), false},
		{"GET exempt", newReq(http.MethodGet, map[string]string{"Origin": "https://evil.example.com", "Sec-Fetch-Site": "cross-site"}), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SameOriginRequest(tc.req); got != tc.want {
				t.Fatalf("SameOriginRequest() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSameOriginMiddlewareRejectsWithEnvelope(t *testing.T) {
	called := false
	h := SameOrigin(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	r := httptest.NewRequest(http.MethodPost, "https://panel.example.com/api/servers", nil)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusForbidden || called {
		t.Fatalf("cross-site request must be 403 without invoking the handler, got %d", rec.Code)
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Error.Code != "forbidden" {
		t.Fatalf("expected forbidden code, got %q", body.Error.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "https://panel.example.com/api/servers", nil))
	if rec.Code != http.StatusOK || !called {
		t.Fatalf("headerless request must pass, got %d", rec.Code)
	}
}
