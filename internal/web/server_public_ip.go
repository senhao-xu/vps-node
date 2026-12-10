package web

import (
	"net/http"
	"sync"
	"time"

	"vps-node/internal/httpx"
)

// publicIPRefreshTracker is the in-memory state of the on-demand public IP
// refresh: which servers have a request waiting for their agent's next
// heartbeat, and when each agent last reported a completed refresh. Nothing
// is persisted; both are lost on a panel restart.
type publicIPRefreshTracker struct {
	mu        sync.Mutex
	pending   map[int64]struct{}
	refreshed map[int64]time.Time
}

// request queues a refresh for serverID and reports whether it did; false
// means a request is already waiting for the agent.
func (t *publicIPRefreshTracker) request(serverID int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, waiting := t.pending[serverID]; waiting {
		return false
	}
	if t.pending == nil {
		t.pending = map[int64]struct{}{}
	}
	t.pending[serverID] = struct{}{}
	return true
}

// deliver takes the waiting request for serverID and reports whether there
// was one, so each request is handed to the agent exactly once.
func (t *publicIPRefreshTracker) deliver(serverID int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, waiting := t.pending[serverID]; !waiting {
		return false
	}
	delete(t.pending, serverID)
	return true
}

func (t *publicIPRefreshTracker) markRefreshed(serverID int64, at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.refreshed == nil {
		t.refreshed = map[int64]time.Time{}
	}
	t.refreshed[serverID] = at
}

func (t *publicIPRefreshTracker) refreshedAt(serverID int64) (time.Time, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	at, ok := t.refreshed[serverID]
	return at, ok
}

func (t *publicIPRefreshTracker) forget(serverID int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.pending, serverID)
	delete(t.refreshed, serverID)
}

func (h *Handler) handleServerPublicIPRefresh(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err := h.repo.GetServer(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	if !h.publicIPRefresh.request(id) {
		writeErr(w, errConflict("a public IP refresh is already waiting for the agent"))
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"queued": true})
}
