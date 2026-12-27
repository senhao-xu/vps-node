package web

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"vps-node/internal/adminauth"
	"vps-node/internal/httpx"
	"vps-node/internal/repo"
)

var validUserStatuses = map[string]bool{
	repo.UserStatusActive:   true,
	repo.UserStatusDisabled: true,
	repo.UserStatusExpired:  true,
}

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

func validateUsername(raw string) (string, error) {
	username := strings.TrimSpace(raw)
	if username == "" {
		return "", errValidation("username is required")
	}
	if !usernamePattern.MatchString(username) {
		return "", errValidation("username must be 1-64 characters of letters, digits, '_', '-' or '.'")
	}
	return username, nil
}

type optInt64 struct {
	Set   bool
	Value int64
}

func (o *optInt64) UnmarshalJSON(data []byte) error {
	o.Set = true
	if string(data) == "null" {
		o.Value = 0
		return nil
	}
	return json.Unmarshal(data, &o.Value)
}

type optString struct {
	Set   bool
	Value *string
}

func (o *optString) UnmarshalJSON(data []byte) error {
	o.Set = true
	if string(data) == "null" {
		o.Value = nil
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	o.Value = &s
	return nil
}

func newUUIDv4() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", buf[0:4], buf[4:6], buf[6:8], buf[8:10], buf[10:16]), nil
}

var validUserSortBy = map[string]bool{
	"id":           true,
	"username":     true,
	"traffic":      true,
	"expires_at":   true,
	"online_count": true,
	"created_at":   true,
}

func (h *Handler) handleUserList(w http.ResponseWriter, r *http.Request) {
	page, err := parsePageQuery(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	q := r.URL.Query()
	status := q.Get("status")
	if status != "" && !validUserStatuses[status] {
		writeErr(w, errInvalid("invalid status filter"))
		return
	}
	expiry := q.Get("expiry")
	if expiry != "" && expiry != "valid" && expiry != "expired" {
		writeErr(w, errInvalid("invalid expiry filter"))
		return
	}
	groupID, err := queryID(r, "group_id")
	if err != nil {
		writeErr(w, err)
		return
	}
	var online *bool
	if raw := q.Get("online"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			writeErr(w, errInvalid("invalid online filter"))
			return
		}
		online = &v
	}
	expiringDays := 0
	if raw := q.Get("expiring_days"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 3650 {
			writeErr(w, errInvalid("invalid expiring_days filter"))
			return
		}
		expiringDays = n
	}
	nearQuota := false
	if raw := q.Get("near_quota"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			writeErr(w, errInvalid("invalid near_quota filter"))
			return
		}
		nearQuota = v
	}
	sortBy := q.Get("sort_by")
	if sortBy != "" && !validUserSortBy[sortBy] {
		writeErr(w, errInvalid("invalid sort_by parameter"))
		return
	}
	sortDir := q.Get("sort_dir")
	if sortDir != "" && sortDir != "asc" && sortDir != "desc" {
		writeErr(w, errInvalid("invalid sort_dir parameter"))
		return
	}

	query := strings.TrimSpace(q.Get("query"))
	filter := repo.UserFilter{
		Query:        query,
		Status:       status,
		Expiry:       expiry,
		GroupID:      groupID,
		Online:       online,
		ExpiringDays: expiringDays,
		NearQuota:    nearQuota,
		SortBy:       sortBy,
		SortDir:      sortDir,
		Page:         page.Page,
		PageSize:     page.PageSize,
	}
	if query != "" {
		filter.TokenHash = adminauth.HashToken(query)
	}

	users, total, err := h.repo.ListUsers(r.Context(), filter)
	if err != nil {
		writeErr(w, err)
		return
	}

	ids := make([]int64, 0, len(users))
	for _, u := range users {
		ids = append(ids, u.ID)
	}
	nodeCounts, err := h.repo.CountNodesByUserIDs(r.Context(), ids)
	if err != nil {
		writeErr(w, err)
		return
	}

	groupIDs, err := h.repo.ListGroupIDsByUserIDs(r.Context(), ids)
	if err != nil {
		writeErr(w, err)
		return
	}

	items := make([]userDTO, 0, len(users))
	for _, u := range users {
		dto := toUserDTO(u, nodeCounts[u.ID])
		if g := groupIDs[u.ID]; g != nil {
			dto.GroupIDs = g
		}
		items = append(items, dto)
	}
	writePage(w, items, total, page)
}

type createUserRequest struct {
	Username         string  `json:"username"`
	TransferEnable   *int64  `json:"transfer_enable"`
	SpeedLimit       *int64  `json:"speed_limit"`
	DeviceLimit      *int64  `json:"device_limit"`
	TrafficResetMode string  `json:"traffic_reset_mode"`
	TrafficSource    string  `json:"traffic_source"`
	StartedAt        *string `json:"started_at"`
	ExpiresAt        *string `json:"expires_at"`
	NodeIDs          []int64 `json:"node_ids"`
	GroupIDs         []int64 `json:"group_ids"`
}

type userCreatedDTO struct {
	userDetailDTO
	Token           string `json:"token"`
	SubscriptionURL string `json:"subscription_url"`
}

func (h *Handler) handleUserCreate(w http.ResponseWriter, r *http.Request) {
	var req createUserRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}

	transferEnable := int64(0)
	if req.TransferEnable != nil {
		if *req.TransferEnable < 0 {
			writeErr(w, errValidation("transfer_enable must be >= 0"))
			return
		}
		transferEnable = *req.TransferEnable
	}
	speedLimit, err := nonNegativeLimit(req.SpeedLimit, "speed_limit")
	if err != nil {
		writeErr(w, err)
		return
	}
	deviceLimit, err := nonNegativeLimit(req.DeviceLimit, "device_limit")
	if err != nil {
		writeErr(w, err)
		return
	}
	if req.TrafficResetMode != "" && !repo.ValidTrafficResetMode(req.TrafficResetMode) {
		writeErr(w, errValidation("traffic_reset_mode must be one of none, monthly_calendar, monthly_anniversary, yearly"))
		return
	}
	username, err := validateUsername(req.Username)
	if err != nil {
		writeErr(w, err)
		return
	}
	startedAt, err := parseTimeBody(req.StartedAt, "started_at")
	if err != nil {
		writeErr(w, err)
		return
	}
	expiresAt, err := parseTimeBody(req.ExpiresAt, "expires_at")
	if err != nil {
		writeErr(w, err)
		return
	}
	nodeIDs, err := h.validateNodeIDs(r.Context(), req.NodeIDs)
	if err != nil {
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
	trafficSource, err := resolveTrafficSource(req.TrafficSource, len(groupIDs) > 0,
		req.TransferEnable != nil, req.SpeedLimit != nil, req.DeviceLimit != nil, req.TrafficResetMode != "")
	if err != nil {
		writeErr(w, err)
		return
	}

	uuid, err := newUUIDv4()
	if err != nil {
		writeErr(w, err)
		return
	}
	token, err := adminauth.NewToken()
	if err != nil {
		writeErr(w, err)
		return
	}

	subToken, subHash, subEnc, err := h.newSubscriptionCredential()
	if err != nil {
		writeErr(w, err)
		return
	}
	id, err := h.repo.CreateUserWithGrantsAndSubscription(r.Context(), repo.NewUser{
		UUID:             uuid,
		Username:         username,
		TokenHash:        adminauth.HashToken(token),
		Status:           repo.UserStatusActive,
		TransferEnable:   transferEnable,
		SpeedLimit:       speedLimit,
		DeviceLimit:      deviceLimit,
		TrafficResetMode: req.TrafficResetMode,
		TrafficSource:    trafficSource,
		StartedAt:        startedAt,
		ExpiresAt:        expiresAt,
	}, nodeIDs, groupIDs, subHash, subEnc)
	if err != nil {
		writeErr(w, err)
		return
	}

	dto, err := h.userDetail(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	subURL, err := h.subscriptionURL(r, subToken)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, userCreatedDTO{userDetailDTO: dto, Token: token, SubscriptionURL: subURL})
}

func nonNegativeLimit(v *int64, field string) (int64, error) {
	if v == nil {
		return 0, nil
	}
	if *v < 0 {
		return 0, errValidation(field + " must be >= 0")
	}
	return *v, nil
}

// resolveTrafficSource validates an explicit traffic_source ("" = default:
// group when the user has a group, custom otherwise) and rejects combining
// the group source with explicit template-covered fields.
func resolveTrafficSource(raw string, hasGroup, hasTransfer, hasSpeed, hasDevice, hasResetMode bool) (string, error) {
	if raw == "" {
		if hasGroup {
			return repo.TrafficSourceGroup, nil
		}
		return repo.TrafficSourceCustom, nil
	}
	if !repo.ValidTrafficSource(raw) {
		return "", errValidation("traffic_source must be one of custom, group")
	}
	if raw == repo.TrafficSourceGroup {
		if !hasGroup {
			return "", errValidation("traffic_source=group requires a permission group")
		}
		if hasTransfer || hasSpeed || hasDevice || hasResetMode {
			return "", errValidation("traffic_source=group cannot be combined with explicit quota, speed, device or reset fields")
		}
	}
	return raw, nil
}

func (h *Handler) userDetail(ctx context.Context, id int64) (userDetailDTO, error) {
	u, err := h.repo.GetUser(ctx, id)
	if err != nil {
		return userDetailDTO{}, err
	}
	nodeMap, err := h.repo.CountNodesByUserIDs(ctx, []int64{id})
	if err != nil {
		return userDetailDTO{}, err
	}
	groupIDs, err := h.repo.ListGroupIDsByUser(ctx, id)
	if err != nil {
		return userDetailDTO{}, err
	}
	dto := toUserDetailDTO(u, nodeMap[id])
	dto.GroupIDs = groupIDs
	return dto, nil
}

func (h *Handler) handleUserGet(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	dto, err := h.userDetail(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, dto)
}

type updateUserRequest struct {
	Status           *string   `json:"status"`
	Username         optString `json:"username"`
	TransferEnable   optInt64  `json:"transfer_enable"`
	SpeedLimit       optInt64  `json:"speed_limit"`
	DeviceLimit      optInt64  `json:"device_limit"`
	TrafficResetMode optString `json:"traffic_reset_mode"`
	TrafficSource    *string   `json:"traffic_source"`
	StartedAt        optString `json:"started_at"`
	ExpiresAt        optString `json:"expires_at"`
}

func (h *Handler) handleUserUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req updateUserRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}

	patch := repo.UserPatch{}
	if req.Status != nil {
		if !validUserStatuses[*req.Status] {
			writeErr(w, errInvalid("invalid status"))
			return
		}
		patch.SetStatus = true
		patch.Status = *req.Status
	}
	if req.Username.Set {
		if req.Username.Value == nil {
			writeErr(w, errValidation("username cannot be null"))
			return
		}
		username, err := validateUsername(*req.Username.Value)
		if err != nil {
			writeErr(w, err)
			return
		}
		patch.SetUsername = true
		patch.Username = username
	}
	if req.TransferEnable.Set {
		if req.TransferEnable.Value < 0 {
			writeErr(w, errValidation("transfer_enable must be >= 0"))
			return
		}
		patch.SetTransferEnable = true
		patch.TransferEnable = req.TransferEnable.Value
	}
	if req.SpeedLimit.Set {
		if req.SpeedLimit.Value < 0 {
			writeErr(w, errValidation("speed_limit must be >= 0"))
			return
		}
		patch.SetSpeedLimit = true
		patch.SpeedLimit = req.SpeedLimit.Value
	}
	if req.DeviceLimit.Set {
		if req.DeviceLimit.Value < 0 {
			writeErr(w, errValidation("device_limit must be >= 0"))
			return
		}
		patch.SetDeviceLimit = true
		patch.DeviceLimit = req.DeviceLimit.Value
	}
	if req.TrafficResetMode.Set {
		mode := repo.TrafficResetNone
		if req.TrafficResetMode.Value != nil {
			mode = *req.TrafficResetMode.Value
		}
		if !repo.ValidTrafficResetMode(mode) {
			writeErr(w, errValidation("traffic_reset_mode must be one of none, monthly_calendar, monthly_anniversary, yearly"))
			return
		}
		patch.SetTrafficResetMode = true
		patch.TrafficResetMode = mode
	}
	if req.TrafficSource != nil {
		groupIDs, err := h.repo.ListGroupIDsByUser(r.Context(), id)
		if err != nil {
			writeErr(w, err)
			return
		}
		source, err := resolveTrafficSource(*req.TrafficSource, len(groupIDs) == 1,
			req.TransferEnable.Set, req.SpeedLimit.Set, req.DeviceLimit.Set, req.TrafficResetMode.Set)
		if err != nil {
			writeErr(w, err)
			return
		}
		patch.SetTrafficSource = true
		patch.TrafficSource = source
	}
	if req.StartedAt.Set {
		t, err := parseTimeBody(req.StartedAt.Value, "started_at")
		if err != nil {
			writeErr(w, err)
			return
		}
		patch.SetStartedAt = true
		patch.StartedAt = t
	}
	if req.ExpiresAt.Set {
		t, err := parseTimeBody(req.ExpiresAt.Value, "expires_at")
		if err != nil {
			writeErr(w, err)
			return
		}
		patch.SetExpiresAt = true
		patch.ExpiresAt = t
	}

	if _, err := h.repo.UpdateUserAndBump(r.Context(), id, patch); err != nil {
		writeErr(w, err)
		return
	}
	dto, err := h.userDetail(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, dto)
}

func (h *Handler) handleUserDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := h.repo.DeleteUserAndBump(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{})
}

func (h *Handler) handleUserResetToken(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err := h.repo.GetUser(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	token, err := adminauth.NewToken()
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := h.repo.ResetUserTokenHash(r.Context(), id, adminauth.HashToken(token)); err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"token": token})
}

func (h *Handler) handleUserResetTraffic(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err := h.repo.ResetUserTrafficAndBump(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	dto, err := h.userDetail(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, dto)
}

func (h *Handler) handleUserExpireNow(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	now := time.Now()
	if _, err := h.repo.UpdateUserAndBump(r.Context(), id, repo.UserPatch{
		SetStatus:    true,
		Status:       repo.UserStatusExpired,
		SetExpiresAt: true,
		ExpiresAt:    &now,
	}); err != nil {
		writeErr(w, err)
		return
	}
	dto, err := h.userDetail(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, dto)
}

func (h *Handler) validateNodeIDs(ctx context.Context, nodeIDs []int64) ([]int64, error) {
	unique := dedupeIDs(nodeIDs)
	if len(unique) == 0 {
		return []int64{}, nil
	}
	nodes, err := h.repo.ListNodesByIDs(ctx, unique)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]repo.Node, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	for _, id := range unique {
		n, ok := byID[id]
		if !ok {
			return nil, errValidation("unknown node_id")
		}
		if n.Status != repo.NodeStatusActive {
			return nil, errValidation("node is not active")
		}
	}
	return unique, nil
}
