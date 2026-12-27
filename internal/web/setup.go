package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"vps-node/internal/adminauth"
	"vps-node/internal/httpx"
)

func (handler *Handler) handleSetupStatus(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	state, err := handler.repo.SetupState(request.Context())
	if err != nil {
		writeErr(writer, err)
		return
	}
	httpx.WriteJSON(writer, http.StatusOK, map[string]bool{"required": state.Required()})
}

func (handler *Handler) handleInitialize(writer http.ResponseWriter, request *http.Request) {
	ctx := request.Context()
	state, err := handler.repo.SetupState(ctx)
	if err != nil {
		writeErr(writer, err)
		return
	}
	if !state.Required() {
		writeErr(writer, errConflict("setup already completed"))
		return
	}

	ip := rateLimitIPKey(handler.clientIP(request))
	limiter := handler.setupLimiter
	if limiter != nil && !limiter.Begin(ip, time.Now()) {
		writeErr(writer, &apiError{Status: http.StatusTooManyRequests, Code: "rate_limited", Message: "too many setup attempts, try again later"})
		return
	}
	var credentials adminCredentials
	if err := readSetupCredentials(writer, request, &credentials); err != nil {
		if limiter != nil {
			limiter.FailAttempt(ip, time.Now())
		}
		writeErr(writer, err)
		return
	}
	if limiter != nil {
		defer limiter.Release(ip)
	}

	hash, err := adminauth.HashPassword(credentials.Password)
	if err != nil {
		writeErr(writer, err)
		return
	}
	var token string
	adminID, err := handler.repo.CreateInitialAdmin(ctx, credentials.Username, hash, func(tx *sql.Tx, id int64) error {
		var sessionErr error
		token, sessionErr = handler.sessions.CreateWith(ctx, tx, id)
		return sessionErr
	})
	if err != nil {
		writeErr(writer, err)
		return
	}
	handler.writeAdminSession(writer, request, http.StatusCreated, token, adminID, credentials.Username)
}

func readSetupCredentials(writer http.ResponseWriter, request *http.Request, credentials *adminCredentials) error {
	if !hasJSONContentType(request) {
		return errInvalid("Content-Type must be application/json")
	}
	body, err := io.ReadAll(http.MaxBytesReader(writer, request.Body, maxBodyBytes))
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		return errTooLarge("request body too large")
	}
	if err != nil || json.Unmarshal(body, credentials) != nil {
		return errInvalid("malformed JSON body")
	}
	credentials.Username = strings.TrimSpace(credentials.Username)
	if credentials.Username == "" || len(credentials.Username) > 128 {
		return errValidation("username must be 1 to 128 bytes")
	}
	password := credentials.Password
	if len(password) > 72 || utf8.RuneCountInString(password) < 8 || strings.TrimSpace(password) == "" {
		return errValidation("password must be nonblank, at least 8 characters and at most 72 bytes")
	}
	if weakPasswords[strings.ToLower(password)] {
		return errValidation("choose a less common password")
	}
	return nil
}
