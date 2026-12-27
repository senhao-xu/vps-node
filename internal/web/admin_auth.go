package web

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"vps-node/internal/adminauth"
	"vps-node/internal/httpx"
	"vps-node/internal/repo"
)

type adminCredentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req adminCredentials
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Username == "" || req.Password == "" {
		writeErr(w, errInvalid("username and password are required"))
		return
	}
	if len(req.Username) > 128 {
		writeErr(w, errInvalid("username is too long"))
		return
	}

	ip := rateLimitIPKey(h.clientIP(r))
	key := ip + "|" + req.Username
	now := time.Now()
	if h.limiter != nil {
		if !h.limiter.Begin(key, now) {
			writeErr(w, &apiError{Status: http.StatusTooManyRequests, Code: "rate_limited", Message: "too many login attempts, try again later"})
			return
		}
	}
	keyDone := h.limiter == nil
	defer func() {
		if !keyDone {
			h.limiter.Release(key)
		}
	}()
	ipDone := h.ipLimiter == nil
	if h.ipLimiter != nil {
		if !h.ipLimiter.Begin(ip, now) {
			writeErr(w, &apiError{Status: http.StatusTooManyRequests, Code: "rate_limited", Message: "too many login attempts, try again later"})
			return
		}
		defer func() {
			if !ipDone {
				h.ipLimiter.Release(ip)
			}
		}()
	}

	admin, err := h.repo.GetAdminByUsername(r.Context(), req.Username)
	if errors.Is(err, repo.ErrNotFound) {
		adminauth.CheckDummyPassword(req.Password)
		failNow := time.Now()
		if !keyDone {
			keyDone = true
			h.limiter.FailAttempt(key, failNow)
		}
		if !ipDone {
			ipDone = true
			h.ipLimiter.FailAttempt(ip, failNow)
		}
		writeErr(w, errUnauthorized("invalid username or password"))
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	if !adminauth.CheckPassword(admin.PasswordHash, req.Password) {
		failNow := time.Now()
		if !keyDone {
			keyDone = true
			h.limiter.FailAttempt(key, failNow)
		}
		if !ipDone {
			ipDone = true
			h.ipLimiter.FailAttempt(ip, failNow)
		}
		writeErr(w, errUnauthorized("invalid username or password"))
		return
	}

	if !keyDone {
		keyDone = true
		h.limiter.SucceedAttempt(key)
	}
	if !ipDone {
		ipDone = true
		h.ipLimiter.SucceedAttempt(ip)
	}
	token, err := h.sessions.Create(r.Context(), admin.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	h.writeAdminSession(w, r, http.StatusOK, token, admin.ID, admin.Username)
}

func (handler *Handler) writeAdminSession(writer http.ResponseWriter, request *http.Request, status int, token string, adminID int64, username string) {
	adminauth.SetSessionCookie(writer, token, handler.cookieSecure(request), handler.sessions.TTL)
	httpx.WriteJSON(writer, status, map[string]any{
		"admin": map[string]any{"id": adminID, "username": username},
	})
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(adminauth.CookieName); err == nil {
		if err := h.sessions.Revoke(r.Context(), cookie.Value); err != nil {
			writeErr(w, err)
			return
		}
		h.events.revokeSession(adminauth.HashToken(cookie.Value))
	}
	adminauth.ClearSessionCookie(w, h.cookieSecure(r))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) handleMe(w http.ResponseWriter, r *http.Request) {
	admin, err := h.repo.GetAdmin(r.Context(), adminIDFrom(r.Context()))
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"admin": map[string]any{"id": admin.ID, "username": admin.Username},
	})
}

func (h *Handler) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.CurrentPassword == "" {
		writeErr(w, errValidation("请输入当前密码"))
		return
	}
	if !utf8.ValidString(req.NewPassword) || len(req.NewPassword) > 72 || utf8.RuneCountInString(req.NewPassword) < 8 || strings.TrimSpace(req.NewPassword) == "" {
		writeErr(w, errValidation("新密码需至少 8 个字符且不超过 72 字节，不能全为空白"))
		return
	}
	if weakPasswords[strings.ToLower(req.NewPassword)] {
		writeErr(w, errValidation("新密码过于简单，请更换更强的密码"))
		return
	}
	if req.NewPassword == req.CurrentPassword {
		writeErr(w, errValidation("新密码不能与当前密码相同"))
		return
	}

	adminID := adminIDFrom(r.Context())
	key := strconv.FormatInt(adminID, 10)
	limiter := h.passwordLimiter
	if limiter != nil && !limiter.Begin(key, time.Now()) {
		writeErr(w, &apiError{Status: http.StatusTooManyRequests, Code: "rate_limited", Message: "尝试次数过多，请稍后再试"})
		return
	}
	limiterDone := limiter == nil
	defer func() {
		if !limiterDone {
			limiter.Release(key)
		}
	}()

	admin, err := h.repo.GetAdmin(r.Context(), adminID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if len(req.CurrentPassword) > 72 || !adminauth.CheckPassword(admin.PasswordHash, req.CurrentPassword) {
		if !limiterDone {
			limiterDone = true
			limiter.FailAttempt(key, time.Now())
		}
		writeErr(w, errForbidden("当前密码错误"))
		return
	}
	if !limiterDone {
		limiterDone = true
		limiter.SucceedAttempt(key)
	}

	hash, err := adminauth.HashPassword(req.NewPassword)
	if err != nil {
		writeErr(w, err)
		return
	}
	var token string
	revoked, err := h.repo.UpdateAdminPasswordAndRotateSessions(r.Context(), adminID, hash, func(tx *sql.Tx) error {
		var sessionErr error
		token, sessionErr = h.sessions.CreateWith(r.Context(), tx, adminID)
		return sessionErr
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	for _, revokedHash := range revoked {
		h.events.revokeSession(revokedHash)
	}
	adminauth.SetSessionCookie(w, token, h.cookieSecure(r), h.sessions.TTL)
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
