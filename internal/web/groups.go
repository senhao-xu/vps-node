package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
)

const (
	maxGroupNameLen        = 64
	maxGroupDescriptionLen = 256
)

type groupDTO struct {
	ID                int64                         `json:"id"`
	Name              string                        `json:"name"`
	Description       string                        `json:"description"`
	NodeIDs           []int64                       `json:"node_ids"`
	CustomNodeIDs     []int64                       `json:"custom_node_ids"`
	CustomNodeEntries []customNodeEntrySelectionDTO `json:"custom_node_entries"`
	TransferEnable    int64                         `json:"transfer_enable"`
	TrafficResetMode  string                        `json:"traffic_reset_mode"`
	SpeedLimit        int64                         `json:"speed_limit"`
	DeviceLimit       int64                         `json:"device_limit"`
	UserCount         int64                         `json:"user_count"`
	CreatedAt         string                        `json:"created_at"`
	UpdatedAt         string                        `json:"updated_at"`
}

// toEntrySelectionDTOs converts the repo's source → keys map into the stable
// echo shape (only non-empty whitelists, sorted).
func toEntrySelectionDTOs(entries map[int64][]string) []customNodeEntrySelectionDTO {
	sets := make(map[int64]map[string]struct{}, len(entries))
	for id, keys := range entries {
		set := make(map[string]struct{}, len(keys))
		for _, key := range keys {
			set[key] = struct{}{}
		}
		sets[id] = set
	}
	return toEntrySelections(sets)
}

func toGroupDTO(g repo.Group) groupDTO {
	nodeIDs := g.NodeIDs
	if nodeIDs == nil {
		nodeIDs = []int64{}
	}
	customNodeIDs := g.CustomNodeIDs
	if customNodeIDs == nil {
		customNodeIDs = []int64{}
	}
	return groupDTO{
		ID:                g.ID,
		Name:              g.Name,
		Description:       g.Description,
		NodeIDs:           nodeIDs,
		CustomNodeIDs:     customNodeIDs,
		CustomNodeEntries: toEntrySelectionDTOs(g.CustomNodeEntries),
		TransferEnable:    g.TransferEnable,
		TrafficResetMode:  g.TrafficResetMode,
		SpeedLimit:        g.SpeedLimit,
		DeviceLimit:       g.DeviceLimit,
		UserCount:         g.UserCount,
		CreatedAt:         rfc3339(g.CreatedAt),
		UpdatedAt:         rfc3339(g.UpdatedAt),
	}
}

func toGroupDTOs(groups []repo.Group) []groupDTO {
	out := make([]groupDTO, 0, len(groups))
	for _, g := range groups {
		out = append(out, toGroupDTO(g))
	}
	return out
}

type groupRequest struct {
	Name              string                        `json:"name"`
	Description       string                        `json:"description"`
	NodeIDs           []int64                       `json:"node_ids"`
	CustomNodeIDs     []int64                       `json:"custom_node_ids"`
	CustomNodeEntries []customNodeEntrySelectionDTO `json:"custom_node_entries"`
	TransferEnable    int64                         `json:"transfer_enable"`
	TrafficResetMode  string                        `json:"traffic_reset_mode"`
	SpeedLimit        int64                         `json:"speed_limit"`
	DeviceLimit       int64                         `json:"device_limit"`
}

func (h *Handler) parseGroupRequest(ctx context.Context, req groupRequest) (repo.GroupParams, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return repo.GroupParams{}, errValidation("name is required")
	}
	if utf8.RuneCountInString(name) > maxGroupNameLen {
		return repo.GroupParams{}, errValidation("name must be at most 64 characters")
	}
	description := strings.TrimSpace(req.Description)
	if utf8.RuneCountInString(description) > maxGroupDescriptionLen {
		return repo.GroupParams{}, errValidation("description must be at most 256 characters")
	}
	nodeIDs, err := h.validateGroupNodeIDs(ctx, req.NodeIDs)
	if err != nil {
		return repo.GroupParams{}, err
	}
	customNodeIDs, err := h.validateCustomNodeIDs(ctx, req.CustomNodeIDs)
	if err != nil {
		return repo.GroupParams{}, err
	}
	// Optional field: omitted (nil) yields an empty map, which the full-replace
	// write path treats as "clear every entry whitelist".
	customNodeEntries, err := validateCustomNodeEntries(req.CustomNodeEntries, customNodeIDs)
	if err != nil {
		return repo.GroupParams{}, err
	}
	if req.TransferEnable < 0 {
		return repo.GroupParams{}, errValidation("transfer_enable must be >= 0")
	}
	if req.SpeedLimit < 0 {
		return repo.GroupParams{}, errValidation("speed_limit must be >= 0")
	}
	if req.DeviceLimit < 0 {
		return repo.GroupParams{}, errValidation("device_limit must be >= 0")
	}
	resetMode := req.TrafficResetMode
	if resetMode == "" {
		resetMode = repo.TrafficResetNone
	}
	if !repo.ValidTrafficResetMode(resetMode) {
		return repo.GroupParams{}, errValidation("traffic_reset_mode must be one of none, monthly_calendar, monthly_anniversary, yearly")
	}
	return repo.GroupParams{
		Name:              name,
		Description:       description,
		NodeIDs:           nodeIDs,
		CustomNodeIDs:     customNodeIDs,
		CustomNodeEntries: customNodeEntries,
		TransferEnable:    req.TransferEnable,
		TrafficResetMode:  resetMode,
		SpeedLimit:        req.SpeedLimit,
		DeviceLimit:       req.DeviceLimit,
	}, nil
}

// validateGroupNodeIDs only requires existence: disabled nodes may be
// pre-provisioned into a group (runtime read paths filter them), mirroring the
// node-side authorization semantics rather than the stricter user-side PUT.
func (h *Handler) validateGroupNodeIDs(ctx context.Context, nodeIDs []int64) ([]int64, error) {
	unique := dedupeIDs(nodeIDs)
	if len(unique) == 0 {
		return []int64{}, nil
	}
	nodes, err := h.repo.ListNodesByIDs(ctx, unique)
	if err != nil {
		return nil, err
	}
	seen := make(map[int64]bool, len(nodes))
	for _, n := range nodes {
		seen[n.ID] = true
	}
	for _, id := range unique {
		if !seen[id] {
			return nil, errValidation("unknown node_id")
		}
	}
	return unique, nil
}

func (h *Handler) validateGroupIDs(ctx context.Context, groupIDs []int64) ([]int64, error) {
	unique := dedupeIDs(groupIDs)
	if len(unique) == 0 {
		return []int64{}, nil
	}
	groups, err := h.repo.ListGroupsByIDs(ctx, unique)
	if err != nil {
		return nil, err
	}
	if len(groups) != len(unique) {
		return nil, errValidation("unknown group_id")
	}
	return unique, nil
}

func groupWriteErr(w http.ResponseWriter, err error) {
	if errors.Is(err, repo.ErrConflict) {
		writeErr(w, errConflict("group name already exists"))
		return
	}
	writeErr(w, err)
}

func (h *Handler) handleGroupList(w http.ResponseWriter, r *http.Request) {
	groups, err := h.repo.ListGroups(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": toGroupDTOs(groups)})
}

func (h *Handler) handleGroupGet(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	g, err := h.repo.GetGroup(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toGroupDTO(g))
}

func (h *Handler) handleGroupCreate(w http.ResponseWriter, r *http.Request) {
	var req groupRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	params, err := h.parseGroupRequest(r.Context(), req)
	if err != nil {
		writeErr(w, err)
		return
	}
	id, err := h.repo.CreateGroup(r.Context(), params)
	if err != nil {
		groupWriteErr(w, err)
		return
	}
	g, err := h.repo.GetGroup(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, toGroupDTO(g))
}

func (h *Handler) handleGroupUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req groupRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	// Full update contract: both grant sets must be explicit (pass [] to
	// clear). A nil field would otherwise be silently interpreted as "clear
	// every grant" and bump the affected servers.
	if req.NodeIDs == nil {
		writeErr(w, errInvalid("node_ids is required"))
		return
	}
	if req.CustomNodeIDs == nil {
		writeErr(w, errInvalid("custom_node_ids is required"))
		return
	}
	if _, err := h.repo.GetGroup(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	params, err := h.parseGroupRequest(r.Context(), req)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := h.repo.UpdateGroupAndBump(r.Context(), id, params); err != nil {
		groupWriteErr(w, err)
		return
	}
	g, err := h.repo.GetGroup(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toGroupDTO(g))
}

func (h *Handler) handleGroupDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := h.repo.DeleteGroupAndBump(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type groupUsersResponse struct {
	UserIDs []int64   `json:"user_ids"`
	Users   []userDTO `json:"users"`
}

func (h *Handler) groupUsersPayload(ctx context.Context, groupID int64) (groupUsersResponse, error) {
	userIDs, err := h.repo.ListUserIDsByGroup(ctx, groupID)
	if err != nil {
		return groupUsersResponse{}, err
	}
	items, err := h.listAllUserDTOs(ctx)
	if err != nil {
		return groupUsersResponse{}, err
	}
	return groupUsersResponse{UserIDs: userIDs, Users: items}, nil
}

func (h *Handler) handleGroupUsersGet(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err := h.repo.GetGroup(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	payload, err := h.groupUsersPayload(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, payload)
}

func (h *Handler) handleGroupUsersPut(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		UserIDs []int64 `json:"user_ids"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.UserIDs == nil {
		writeErr(w, errInvalid("user_ids is required"))
		return
	}
	if _, err := h.repo.GetGroup(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	if err := h.validateUserIDs(r.Context(), req.UserIDs); err != nil {
		writeErr(w, err)
		return
	}
	if _, err := h.repo.SetGroupUsersAndBump(r.Context(), id, req.UserIDs); err != nil {
		writeErr(w, err)
		return
	}
	payload, err := h.groupUsersPayload(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, payload)
}

type userGroupsResponse struct {
	GroupIDs []int64    `json:"group_ids"`
	Groups   []groupDTO `json:"groups"`
}

func (h *Handler) userGroupsPayload(ctx context.Context, userID int64) (userGroupsResponse, error) {
	groupIDs, err := h.repo.ListGroupIDsByUser(ctx, userID)
	if err != nil {
		return userGroupsResponse{}, err
	}
	groups, err := h.repo.ListGroupsByIDs(ctx, groupIDs)
	if err != nil {
		return userGroupsResponse{}, err
	}
	return userGroupsResponse{GroupIDs: groupIDs, Groups: toGroupDTOs(groups)}, nil
}

func (h *Handler) handleUserGroupsGet(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err := h.repo.GetUser(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	payload, err := h.userGroupsPayload(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, payload)
}

func (h *Handler) handleUserGroupsPut(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		GroupIDs []int64 `json:"group_ids"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.GroupIDs == nil {
		writeErr(w, errInvalid("group_ids is required"))
		return
	}
	// Check the user before validating group_ids so a missing user surfaces
	// as 404 not_found instead of 422 for the unknown groups.
	if _, err := h.repo.GetUser(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	groupIDs, err := h.validateGroupIDs(r.Context(), req.GroupIDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	if len(groupIDs) > 1 {
		writeErr(w, errValidation("a user may belong to at most one permission group"))
		return
	}
	if _, err := h.repo.SetUserGroupsAndBump(r.Context(), id, groupIDs); err != nil {
		writeErr(w, err)
		return
	}
	payload, err := h.userGroupsPayload(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, payload)
}
