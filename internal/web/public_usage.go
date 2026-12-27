package web

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"vps-node/internal/adminauth"
	"vps-node/internal/httpx"
	"vps-node/internal/repo"
)

type publicUsageRequest struct {
	Token string `json:"token"`
}

type publicUsageTrafficRequest struct {
	Token  string `json:"token"`
	From   string `json:"from"`
	To     string `json:"to"`
	Bucket string `json:"bucket"`
}

type publicUsageDTO struct {
	Username         string  `json:"username"`
	Status           string  `json:"status"`
	Availability     string  `json:"availability"`
	TransferEnable   int64   `json:"transfer_enable"`
	U                int64   `json:"u"`
	D                int64   `json:"d"`
	UsedBytes        int64   `json:"used_bytes"`
	RemainingBytes   int64   `json:"remaining_bytes"`
	UsedPercent      float64 `json:"used_percent"`
	SpeedLimit       int64   `json:"speed_limit"`
	DeviceLimit      int64   `json:"device_limit"`
	OnlineCount      int64   `json:"online_count"`
	LastOnlineAt     *string `json:"last_online_at"`
	StartedAt        *string `json:"started_at"`
	ExpiresAt        *string `json:"expires_at"`
	TrafficResetMode string  `json:"traffic_reset_mode"`
	NextResetAt      *string `json:"next_reset_at"`
	LastResetAt      *string `json:"last_reset_at"`
	ServiceName      string  `json:"service_name"`
	SubscriptionURL  string  `json:"subscription_url"`
	PublicStatus     bool    `json:"public_status"`
	At               int64   `json:"at"`
}

func publicUsageAvailability(u repo.User, now time.Time) string {
	switch u.EffectiveStatus(now) {
	case repo.UserStatusDisabled:
		return "disabled"
	case repo.UserStatusExpired:
		return "expired"
	}
	if u.StartedAt != nil && u.StartedAt.After(now) {
		return "not_started"
	}
	if u.TransferEnable > 0 && u.UsedBytes() >= u.TransferEnable {
		return "exhausted"
	}
	return "active"
}

func (h *Handler) resolvePublicUsageUser(r *http.Request, rawToken string) (repo.User, string, error) {
	token := strings.TrimSpace(rawToken)
	if token == "" {
		return repo.User{}, "", errInvalid("请输入订阅链接或令牌")
	}
	if len(token) > 128 {
		return repo.User{}, "", errInvalid("订阅令牌格式无效")
	}

	ip := rateLimitIPKey(h.clientIP(r))
	limiter := h.usageLimiter
	if limiter != nil && !limiter.Begin(ip, time.Now()) {
		return repo.User{}, "", &apiError{
			Status:  http.StatusTooManyRequests,
			Code:    "rate_limited",
			Message: "查询过于频繁，请稍后再试",
		}
	}
	done := limiter == nil
	defer func() {
		if !done {
			limiter.Release(ip)
		}
	}()

	u, err := h.repo.ResolveSubscription(r.Context(), adminauth.HashToken(token))
	if errors.Is(err, repo.ErrNotFound) {
		if !done {
			done = true
			limiter.FailAttempt(ip, time.Now())
		}
		return repo.User{}, "", errNotFound("未找到对应的订阅，请检查链接或令牌是否正确")
	}
	if err != nil {
		return repo.User{}, "", err
	}
	// Do not call SucceedAttempt here: any subscriber holds a valid token and
	// must not be able to reset failed-probe penalties for their IP. The
	// deferred Release frees the in-flight slot while preserving failure counts.
	return u, token, nil
}

func (h *Handler) handlePublicUsage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var req publicUsageRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	u, token, err := h.resolvePublicUsageUser(r, req.Token)
	if err != nil {
		writeErr(w, err)
		return
	}
	settings, err := h.settingsDTO(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	subURL, err := h.subscriptionURL(r, token)
	if err != nil {
		writeErr(w, err)
		return
	}

	now := time.Now()
	used := u.UsedBytes()
	var remaining int64
	if u.TransferEnable > 0 {
		remaining = u.TransferEnable - used
		if remaining < 0 {
			remaining = 0
		}
	}
	httpx.WriteJSON(w, http.StatusOK, publicUsageDTO{
		Username:         u.Username,
		Status:           u.EffectiveStatus(now),
		Availability:     publicUsageAvailability(u, now),
		TransferEnable:   u.TransferEnable,
		U:                u.U,
		D:                u.D,
		UsedBytes:        used,
		RemainingBytes:   remaining,
		UsedPercent:      roundPercent(used, u.TransferEnable),
		SpeedLimit:       u.SpeedLimit,
		DeviceLimit:      u.DeviceLimit,
		OnlineCount:      u.OnlineCount,
		LastOnlineAt:     rfc3339Ptr(u.LastOnlineAt),
		StartedAt:        rfc3339Ptr(u.StartedAt),
		ExpiresAt:        rfc3339Ptr(u.ExpiresAt),
		TrafficResetMode: u.TrafficResetMode,
		NextResetAt:      rfc3339Ptr(u.NextResetAt),
		LastResetAt:      rfc3339Ptr(u.LastResetAt),
		ServiceName:      settings.SubscribeName,
		SubscriptionURL:  subURL,
		PublicStatus:     settings.PublicStatus,
		At:               now.Unix(),
	})
}

func (h *Handler) handlePublicUsageTraffic(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var req publicUsageTrafficRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	bucketSeconds, err := trafficBucketSeconds(req.Bucket)
	if err != nil {
		writeErr(w, err)
		return
	}
	var from, to *time.Time
	if req.From != "" {
		parsed, err := time.Parse(time.RFC3339, req.From)
		if err != nil {
			writeErr(w, errInvalid("invalid from timestamp, want RFC3339"))
			return
		}
		from = &parsed
	}
	if req.To != "" {
		parsed, err := time.Parse(time.RFC3339, req.To)
		if err != nil {
			writeErr(w, errInvalid("invalid to timestamp, want RFC3339"))
			return
		}
		to = &parsed
	}
	u, _, err := h.resolvePublicUsageUser(r, req.Token)
	if err != nil {
		writeErr(w, err)
		return
	}
	if h.usageTrafficLimiter != nil {
		ipKey := rateLimitIPKey(h.clientIP(r))
		now := time.Now()
		if !h.usageTrafficLimiter.Begin(ipKey, now) {
			writeErr(w, &apiError{
				Status:  http.StatusTooManyRequests,
				Code:    "rate_limited",
				Message: "查询过于频繁，请稍后再试",
			})
			return
		}
		h.usageTrafficLimiter.FailAttempt(ipKey, now)
	}
	dto, err := h.buildTrafficSeries(r.Context(), repo.TrafficFilter{UserID: u.ID, From: from, To: to}, from, to, bucketSeconds)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, dto)
}
