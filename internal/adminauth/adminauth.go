package adminauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"vps-node/internal/httpx"

	"golang.org/x/crypto/bcrypt"
)

const CookieName = "panel_session"

var ErrInvalidSession = errors.New("invalid admin session")

const defaultSessionTouchInterval = time.Minute

type Sessions struct {
	DB            *sql.DB
	TTL           time.Duration
	Secure        bool
	TouchInterval time.Duration
}

func NewSessions(db *sql.DB, ttl time.Duration, secure bool) *Sessions {
	return &Sessions{DB: db, TTL: ttl, Secure: secure, TouchInterval: defaultSessionTouchInterval}
}

func NewToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// NewURLToken returns a base64url token carrying n bytes of entropy
// (n must be at least 16). Use it for public secret links where a shorter
// URL matters; it is still hashed with HashToken before storage.
func NewURLToken(n int) (string, error) {
	if n < 16 {
		return "", errors.New("url token entropy must be at least 16 bytes")
	}
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// PasswordCost is the bcrypt cost used by HashPassword. Production leaves it at
// bcrypt.DefaultCost; HTTP test suites may lower it to bcrypt.MinCost to avoid
// spending minutes hashing fixture passwords under -race.
var PasswordCost = bcrypt.DefaultCost

func HashPassword(password string) (string, error) {
	cost := PasswordCost
	if cost < bcrypt.MinCost {
		cost = bcrypt.DefaultCost
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), cost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

var dummyHash, dummyHashErr = bcrypt.GenerateFromPassword([]byte("panel-dummy-password"), bcrypt.DefaultCost)

func CheckDummyPassword(password string) bool {
	if dummyHashErr != nil {
		return false
	}
	return bcrypt.CompareHashAndPassword(dummyHash, []byte(password)) == nil
}

func CheckPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

func (s *Sessions) Create(ctx context.Context, adminID int64) (string, error) {
	return s.CreateWith(ctx, s.DB, adminID)
}

func (sessions *Sessions) CreateWith(ctx context.Context, writer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, adminID int64) (string, error) {
	token, err := NewToken()
	if err != nil {
		return "", err
	}
	now := time.Now().Unix()
	_, err = writer.ExecContext(ctx,
		`INSERT INTO admin_sessions (token_hash, admin_id, created_at, last_seen_at, expires_at) VALUES (?, ?, ?, ?, ?)`,
		HashToken(token), adminID, now, now, now+int64(sessions.TTL/time.Second))
	if err != nil {
		return "", err
	}
	return token, nil
}

func (s *Sessions) Resolve(ctx context.Context, token string) (int64, error) {
	if token == "" {
		return 0, ErrInvalidSession
	}
	hash := HashToken(token)
	var adminID, lastSeenAt, expiresAt int64
	err := s.DB.QueryRowContext(ctx,
		`SELECT admin_id, last_seen_at, expires_at FROM admin_sessions WHERE token_hash = ?`, hash).Scan(&adminID, &lastSeenAt, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrInvalidSession
	}
	if err != nil {
		return 0, err
	}
	now := time.Now().Unix()
	if now >= expiresAt {
		_, _ = s.DB.ExecContext(ctx, `DELETE FROM admin_sessions WHERE token_hash = ?`, hash)
		return 0, ErrInvalidSession
	}
	// Throttle sliding session UPDATEs to avoid SQLite write-lock contention on
	// every authenticated GET request.
	touchSeconds := int64(s.TouchInterval / time.Second)
	if touchSeconds <= 0 || now-lastSeenAt >= touchSeconds {
		_, err = s.DB.ExecContext(ctx,
			`UPDATE admin_sessions SET last_seen_at = ?, expires_at = ? WHERE token_hash = ?`,
			now, now+int64(s.TTL/time.Second), hash)
		if err != nil {
			return 0, err
		}
	}
	return adminID, nil
}

// ResolveReadOnly validates token and returns the owning admin ID without
// issuing a SQLite write, useful when the database may be under an active
// maintenance write transaction.
func (s *Sessions) ResolveReadOnly(ctx context.Context, token string) (int64, error) {
	if token == "" {
		return 0, ErrInvalidSession
	}
	hash := HashToken(token)
	var adminID, expiresAt int64
	err := s.DB.QueryRowContext(ctx,
		`SELECT admin_id, expires_at FROM admin_sessions WHERE token_hash = ?`, hash).Scan(&adminID, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrInvalidSession
	}
	if err != nil {
		return 0, err
	}
	if time.Now().Unix() >= expiresAt {
		return 0, ErrInvalidSession
	}
	return adminID, nil
}

func (s *Sessions) Revoke(ctx context.Context, token string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM admin_sessions WHERE token_hash = ?`, HashToken(token))
	return err
}

// Valid reports whether token still maps to an active, unexpired session
// without extending its sliding expiry.
func (s *Sessions) Valid(ctx context.Context, token string) (bool, error) {
	if token == "" {
		return false, nil
	}
	return s.ValidHash(ctx, HashToken(token))
}

// ValidHash reports whether a SHA-256 token hash still maps to an active,
// unexpired session without extending its sliding expiry.
func (s *Sessions) ValidHash(ctx context.Context, tokenHash string) (bool, error) {
	if tokenHash == "" {
		return false, nil
	}
	var expiresAt int64
	err := s.DB.QueryRowContext(ctx,
		`SELECT expires_at FROM admin_sessions WHERE token_hash = ?`, tokenHash).Scan(&expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if time.Now().Unix() >= expiresAt {
		return false, nil
	}
	return true, nil
}

// SameOrigin rejects state-changing browser requests that do not originate
// from the panel itself: a request advertising Sec-Fetch-Site must declare
// same-origin or none, and a present Origin header must carry the request's
// own host (host:port only — schemes legitimately differ behind TLS-terminating
// proxies). Non-browser clients send neither header and pass.
func SameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !SameOriginRequest(r) {
			httpx.WriteError(w, http.StatusForbidden, "forbidden", "cross-site request rejected")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// SameOriginRequest reports whether r may perform a state-changing request.
func SameOriginRequest(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	return true
}

func SetSessionCookie(w http.ResponseWriter, token string, secure bool, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		MaxAge:   int(ttl / time.Second),
	})
}

func ClearSessionCookie(w http.ResponseWriter, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		MaxAge:   -1,
	})
}
