package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	sseSnapshotInterval  = 15 * time.Second
	sseSignalCoalesce    = time.Second
	sseWriteTimeout      = 30 * time.Second
	sseMaxClientsDefault = 8
)

func errUnavailable(msg string) *apiError {
	return &apiError{Status: http.StatusServiceUnavailable, Code: "unavailable", Message: msg}
}

func (h *Handler) handleEvents(w http.ResponseWriter, r *http.Request) {
	if !h.events.acquire() {
		writeErr(w, errUnavailable("too many concurrent event streams"))
		return
	}
	defer h.events.release()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	sessionHash := sessionHashFrom(r.Context())
	signals, revoked, unsubscribe := h.events.subscribeSession(sessionHash)
	defer unsubscribe()

	var shutdownDone <-chan struct{}
	if h.shutdownCtx != nil {
		shutdownDone = h.shutdownCtx.Done()
	}

	if !h.writeSSESnapshot(w, rc, r) {
		return
	}

	tickInterval := h.eventsTickInterval
	if tickInterval <= 0 {
		tickInterval = sseSnapshotInterval
	}
	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()

	var (
		coalesce  *time.Timer
		coalesceC <-chan time.Time
		pending   bool
	)
	defer func() {
		if coalesce != nil {
			coalesce.Stop()
		}
	}()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-shutdownDone:
			return
		case <-revoked:
			return
		case <-ticker.C:
			if sessionHash != "" && h.sessions != nil {
				valid, err := h.sessions.ValidHash(r.Context(), sessionHash)
				if err != nil {
					h.logger.Warn("events session revalidation failed", "error", err)
					return
				}
				if !valid {
					return
				}
			}
			if !writeSSE(w, rc, ": ping\n\n") || !h.writeSSESnapshot(w, rc, r) {
				return
			}
		case <-signals:
			if coalesceC == nil {
				if !h.writeSSESnapshot(w, rc, r) {
					return
				}
				coalesce = time.NewTimer(sseSignalCoalesce)
				coalesceC = coalesce.C
			} else {
				pending = true
			}
		case <-coalesceC:
			coalesce.Stop()
			coalesce, coalesceC = nil, nil
			if pending {
				pending = false
				if !h.writeSSESnapshot(w, rc, r) {
					return
				}
			}
		}
	}
}

func (h *Handler) writeSSESnapshot(w http.ResponseWriter, rc *http.ResponseController, r *http.Request) bool {
	dto, err := h.dashboardSnapshot(r.Context())
	if err != nil {
		h.logger.Warn("events snapshot build failed", "error", err)
		return true
	}
	payload, err := json.Marshal(dto)
	if err != nil {
		h.logger.Warn("events snapshot encode failed", "error", err)
		return true
	}
	return writeSSE(w, rc, fmt.Sprintf("event: snapshot\ndata: %s\n\n", payload))
}

func writeSSE(w http.ResponseWriter, rc *http.ResponseController, frame string) bool {
	_ = rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
	if _, err := io.WriteString(w, frame); err != nil {
		return false
	}
	return rc.Flush() == nil
}
