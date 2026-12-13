package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
	"vps-node/internal/secrets"
	"vps-node/internal/warp"
)

// settingsKeyWarpAPIParams holds the owner's registration-constant overrides
// (JSON warp.Params). Cloudflare rotates these request constants across app
// releases; the override lets an admin fix a stale build without redeploying.
const settingsKeyWarpAPIParams = "warp_api_params"

// register429Backoff mirrors the observed Cloudflare /reg rate-limit window:
// two quick retries (3s, 9s) after the first refusal, then give up and point
// the admin at the wgcf import path.
var register429Backoff = []time.Duration{3 * time.Second, 9 * time.Second}

type registerWarpRequest struct {
	Name       string `json:"name"`
	LicenseKey string `json:"license_key"`
}

func (h *Handler) handleWarpAccountRegister(w http.ResponseWriter, r *http.Request) {
	var req registerWarpRequest
	if err := decodeJSON(w, r, &req); err != nil {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 128 {
		writeErr(w, errValidation("name must be 1-128 characters"))
		return
	}
	licenseKey := strings.TrimSpace(req.LicenseKey)

	params := warp.Defaults()
	if raw, err := h.repo.GetSettingOr(r.Context(), settingsKeyWarpAPIParams, ""); err == nil && raw != "" {
		var override warp.Params
		if jsonErr := json.Unmarshal([]byte(raw), &override); jsonErr != nil {
			writeErr(w, errValidation("stored warp_api_params is not valid JSON; fix it in the WARP settings"))
			return
		}
		params = override
	}
	if err := params.Validate(); err != nil {
		writeErr(w, errValidation("invalid warp_api_params: "+err.Error()))
		return
	}
	var client *warp.Client
	switch {
	case h.warpAPIURL != "":
		client = warp.NewClientFor(h.warpAPIURL, &http.Client{Timeout: 15 * time.Second}, params)
	case h.warpClientFactory != nil:
		client = h.warpClientFactory(params)
	default:
		client = warp.NewClient(params)
	}

	privateKey, publicKey, err := warp.GenerateKeyPair()
	if err != nil {
		writeErr(w, err)
		return
	}

	// /reg refuses bursts: two quick retries after a 429, then stop.
	var registration warp.Registration
	for attempt := 0; ; attempt++ {
		registration, err = client.Register(r.Context(), publicKey, time.Now().UTC())
		if err == nil {
			break
		}
		var apiErr *warp.APIError
		if !errors.As(err, &apiErr) || !apiErr.RateLimited() || attempt >= len(register429Backoff) {
			writeErr(w, err)
			return
		}
		select {
		case <-r.Context().Done():
			writeErr(w, err)
			return
		case <-time.After(register429Backoff[attempt]):
		}
	}

	// Everything past this point can fail without the admin ever seeing the
	// device. Remove the just-registered device best-effort so abandoned
	// registrations never accumulate on the Cloudflare account.
	persisted := false
	defer func() {
		if persisted {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
		defer cancel()
		_ = client.Delete(cleanupCtx, registration.ID, registration.Token)
	}()

	secretsMap := map[string]any{
		"private_key":  privateKey,
		"access_token": registration.Token,
	}
	licenseError := ""
	if licenseKey != "" {
		if err := client.SetLicense(r.Context(), registration.ID, registration.Token, licenseKey); err != nil {
			// The device exists regardless: persist the free-tier account and
			// surface the refusal next to it instead of throwing the
			// registration away.
			licenseError = err.Error()
		} else {
			secretsMap["license_key"] = licenseKey
		}
	}

	secretJSON, err := json.Marshal(secretsMap)
	if err != nil {
		writeErr(w, err)
		return
	}
	secretEnc, err := secrets.Encrypt(h.appKey, secretJSON)
	if err != nil {
		writeErr(w, err)
		return
	}

	reserved, err := reservedFromClientID(registration.ClientID)
	if err != nil {
		writeErr(w, errValidation(err.Error()))
		return
	}
	addressV4 := registration.AddressV4
	if addressV4 != "" && !strings.Contains(addressV4, "/") {
		addressV4 += "/32"
	}
	addressV6 := registration.AddressV6
	if addressV6 != "" && !strings.Contains(addressV6, "/") {
		addressV6 += "/128"
	}

	id, err := h.repo.CreateWarpAccount(r.Context(), repo.NewWarpAccount{
		Name:          name,
		DeviceID:      registration.ID,
		SecretEnc:     secretEnc,
		Reserved:      reserved,
		AddressV4:     addressV4,
		AddressV6:     addressV6,
		PeerPublicKey: registration.PeerPublicKey,
		Endpoint:      registration.EndpointHost,
		EndpointPort:  registration.EndpointPort,
		Status:        repo.WarpAccountStatusActive,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	persisted = true
	created, err := h.repo.GetWarpAccount(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	hasLicense := licenseKey != "" && licenseError == ""
	dto := toWarpAccountDTO(created, 0, hasLicense)
	dto.LicenseError = licenseError
	httpx.WriteJSON(w, http.StatusCreated, dto)
}

// handleWarpSettingsGet returns the registration request constants plus the
// built-in defaults for the settings UI (no secrets involved).
func (h *Handler) handleWarpSettingsGet(w http.ResponseWriter, r *http.Request) {
	current := warp.Params{}
	if raw, err := h.repo.GetSettingOr(r.Context(), settingsKeyWarpAPIParams, ""); err == nil && raw != "" {
		var override warp.Params
		if jsonErr := json.Unmarshal([]byte(raw), &override); jsonErr == nil {
			current = override
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"params":          current.WithFallbacks(),
		"defaults":        warp.Defaults(),
		"customised":      current.Customised(),
		"api_url":         warp.DefaultAPIURL,
		"tos_url":         "https://www.cloudflare.com/application/terms/",
		"rate_limit_note": "Cloudflare /reg 限制请求频率；被限流时请稍后重试或改用 wgcf profile 导入",
	})
}

// handleWarpSettingsPut stores validated registration-request overrides; an
// empty body resets to the built-in defaults.
func (h *Handler) handleWarpSettingsPut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		APIVersion      string `json:"api_version"`
		UserAgent       string `json:"user_agent"`
		CFClientVersion string `json:"cf_client_version"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		return
	}
	params := warp.Params{APIVersion: req.APIVersion, UserAgent: req.UserAgent, CFClientVersion: req.CFClientVersion}
	if err := params.Validate(); err != nil {
		writeErr(w, errValidation(err.Error()))
		return
	}
	value := ""
	if params.Customised() {
		buf, err := json.Marshal(params)
		if err != nil {
			writeErr(w, err)
			return
		}
		value = string(buf)
	}
	if err := h.repo.SetSetting(r.Context(), settingsKeyWarpAPIParams, value); err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"params": params.WithFallbacks()})
}
