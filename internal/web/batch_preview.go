package web

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"vps-node/internal/agentstate"
	"vps-node/internal/httpx"
)

func (h *Handler) handleBatchPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs    []int64 `json:"ids"`
		Action string  `json:"action"`
		Group  *int64  `json:"group_id"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	nodes := strings.HasPrefix(r.Pattern, "POST /api/nodes/")
	actions := []string{"active", "disabled", "delete", "group", "reset-traffic", "extend"}
	normalize := normalizeBatchUserIDs
	if nodes {
		actions = []string{"active", "disabled", "delete", "rate"}
		normalize = normalizeBatchNodeIDs
	}
	if !slices.Contains(actions, req.Action) || req.Group != nil && (req.Action != "group" || *req.Group < 1) {
		writeErr(w, errValidation("无效的批量操作"))
		return
	}
	ids, err := normalize(req.IDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err = h.configGeneration(r.Context()); err != nil {
		writeErr(w, err)
		return
	}
	impact, err := h.repo.BatchPreview(r.Context(), nodes, ids, req.Action, req.Group)
	if err != nil {
		writeErr(w, err)
		return
	}
	targets := impact.Users
	if nodes {
		targets = impact.Nodes
	}
	connections, waiting, partial := h.live.preview(impact.Servers, targets, nodes)
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, 200, map[string]any{"impact": impact, "connections": connections, "waiting": waiting, "partial": partial})
}

func (l *liveStore) preview(servers, ids []int64, nodes bool) (connections, waiting, partial int) {
	selected := make(map[int64]bool, len(ids))
	for _, id := range ids {
		selected[id] = true
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range servers {
		s := l.serverLocked(id)
		s.watched = now
		if now.Sub(s.at) > liveTTL {
			partial++
			continue
		}
		if now.Sub(s.snapshot) > liveTTL {
			waiting++
			continue
		}
		if s.activity.TCP+s.activity.UDP > agentstate.MaxSessions {
			partial++
		}
		for _, item := range s.items {
			if nodes && selected[item.NodeID] || !nodes && selected[item.UserID] {
				connections++
			}
		}
	}
	return
}
