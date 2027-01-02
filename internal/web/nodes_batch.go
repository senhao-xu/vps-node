package web

import (
	"net/http"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
)

const maxBatchNodeIDs = 500

func normalizeBatchNodeIDs(ids []int64) ([]int64, error) {
	unique := dedupeIDs(ids)
	if len(unique) == 0 {
		return nil, errValidation("ids must not be empty")
	}
	if len(unique) > maxBatchNodeIDs {
		return nil, errValidation("ids must contain at most 500 entries")
	}
	return unique, nil
}

func (h *Handler) handleNodesBatchStatus(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs    []int64 `json:"ids"`
		Status string  `json:"status"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Status != repo.NodeStatusActive && req.Status != repo.NodeStatusDisabled {
		writeErr(w, errInvalid("invalid status, want active or disabled"))
		return
	}
	ids, err := normalizeBatchNodeIDs(req.IDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	updated, skipped, missing, err := h.repo.BatchSetNodeStatusAndBump(r.Context(), ids, req.Status)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"updated":     updated,
		"skipped":     skipped,
		"missing_ids": missing,
	})
}

func (h *Handler) handleNodesBatchRate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs  []int64  `json:"ids"`
		Rate *float64 `json:"rate"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Rate == nil {
		writeErr(w, errValidation("rate must be a positive number"))
		return
	}
	if err := validateNodeRate(*req.Rate); err != nil {
		writeErr(w, err)
		return
	}
	ids, err := normalizeBatchNodeIDs(req.IDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	updated, missing, err := h.repo.BatchSetNodeRateAndBump(r.Context(), ids, *req.Rate)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"updated":     updated,
		"missing_ids": missing,
	})
}

func (h *Handler) handleNodesBatchDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []int64 `json:"ids"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	ids, err := normalizeBatchNodeIDs(req.IDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	deleted, skipped, missing, err := h.repo.BatchDeleteNodesAndBump(r.Context(), ids)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"deleted":     deleted,
		"skipped":     skipped,
		"missing_ids": missing,
	})
}
