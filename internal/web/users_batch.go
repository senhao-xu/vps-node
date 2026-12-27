package web

import (
	"net/http"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
)

const maxBatchUserIDs = 500

type usersBatchStatusRequest struct {
	IDs    []int64 `json:"ids"`
	Status string  `json:"status"`
}

type usersBatchIDsRequest struct {
	IDs []int64 `json:"ids"`
}

type usersBatchStatusDTO struct {
	Updated    int64   `json:"updated"`
	MissingIDs []int64 `json:"missing_ids"`
}

type usersBatchDeleteDTO struct {
	Deleted    int64   `json:"deleted"`
	MissingIDs []int64 `json:"missing_ids"`
}

func normalizeBatchUserIDs(ids []int64) ([]int64, error) {
	unique := dedupeIDs(ids)
	if len(unique) == 0 {
		return nil, errValidation("ids must not be empty")
	}
	if len(unique) > maxBatchUserIDs {
		return nil, errValidation("ids must contain at most 500 entries")
	}
	return unique, nil
}

func (h *Handler) handleUsersBatchStatus(w http.ResponseWriter, r *http.Request) {
	var req usersBatchStatusRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Status != repo.UserStatusActive && req.Status != repo.UserStatusDisabled {
		writeErr(w, errInvalid("invalid status"))
		return
	}
	ids, err := normalizeBatchUserIDs(req.IDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	updated, missing, err := h.repo.BatchSetUserStatusAndBump(r.Context(), ids, req.Status)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, usersBatchStatusDTO{Updated: updated, MissingIDs: missing})
}

func (h *Handler) handleUsersBatchDelete(w http.ResponseWriter, r *http.Request) {
	var req usersBatchIDsRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	ids, err := normalizeBatchUserIDs(req.IDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	deleted, missing, err := h.repo.BatchDeleteUsersAndBump(r.Context(), ids)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, usersBatchDeleteDTO{Deleted: deleted, MissingIDs: missing})
}

func (h *Handler) handleUsersBatchExtend(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs  []int64 `json:"ids"`
		Days int     `json:"days"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Days < 1 || req.Days > 3650 {
		writeErr(w, errValidation("days must be between 1 and 3650"))
		return
	}
	ids, err := normalizeBatchUserIDs(req.IDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	updated, missing, err := h.repo.BatchExtendUserExpiryAndBump(r.Context(), ids, req.Days)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, usersBatchStatusDTO{Updated: updated, MissingIDs: missing})
}

func (h *Handler) handleUsersBatchResetTraffic(w http.ResponseWriter, r *http.Request) {
	var req usersBatchIDsRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	ids, err := normalizeBatchUserIDs(req.IDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	updated, missing, err := h.repo.BatchResetUserTrafficAndBump(r.Context(), ids)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, usersBatchStatusDTO{Updated: updated, MissingIDs: missing})
}

func (h *Handler) handleUsersBatchGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs     []int64 `json:"ids"`
		GroupID *int64  `json:"group_id"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	ids, err := normalizeBatchUserIDs(req.IDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	if req.GroupID != nil {
		if *req.GroupID < 1 {
			writeErr(w, errValidation("group_id must be a positive integer"))
			return
		}
		if _, err := h.repo.GetGroup(r.Context(), *req.GroupID); err != nil {
			if err == repo.ErrNotFound {
				writeErr(w, errValidation("unknown group_id"))
				return
			}
			writeErr(w, err)
			return
		}
	}
	updated, missing, err := h.repo.BatchSetUserGroupAndBump(r.Context(), ids, req.GroupID)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, usersBatchStatusDTO{Updated: updated, MissingIDs: missing})
}
