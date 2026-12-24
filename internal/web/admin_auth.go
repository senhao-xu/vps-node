package web

import (
	"errors"
	"net/http"
	"time"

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

	ip := h.clientIP(r)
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
