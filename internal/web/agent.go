package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"vps-node/internal/adminauth"
	"vps-node/internal/agentclient"
	"vps-node/internal/agentstate"
	"vps-node/internal/agentupdate"
	"vps-node/internal/httpx"
	"vps-node/internal/repo"
)

const (
	defaultHeartbeatIntervalSeconds = 30
	defaultSyncIntervalSeconds      = 30
	defaultTrafficIntervalSeconds   = 60

	maxVersionLength = 64
)

func errForbidden(msg string) *apiError {
	return &apiError{Status: http.StatusForbidden, Code: "forbidden", Message: msg}
}

func (h *Handler) authenticateAgent(r *http.Request) (repo.Agent, error) {
	key := bearerToken(r)
	if key == "" {
		return repo.Agent{}, errUnauthorized("agent key required")
	}
	agent, err := h.repo.GetAgentByKeyHash(r.Context(), adminauth.HashToken(key))
	if err != nil {
		if err == repo.ErrNotFound {
			return repo.Agent{}, errUnauthorized("invalid agent key")
		}
		return repo.Agent{}, err
	}
	return agent, nil
}

func (h *Handler) requireAgent(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		agent, err := h.authenticateAgent(r)
		if err != nil {
			writeErr(w, err)
			return
		}
		ctx := context.WithValue(r.Context(), ctxKeyAgentID, agent.ID)
		ctx = context.WithValue(ctx, ctxKeyAgentServerID, agent.ServerID)
		next(w, r.WithContext(ctx))
	}
}

func bearerToken(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if !strings.HasPrefix(auth, prefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(auth, prefix))
}

func agentIDFrom(ctx context.Context) int64 {
	id, _ := ctx.Value(ctxKeyAgentID).(int64)
	return id
}

func agentServerIDFrom(ctx context.Context) int64 {
	id, _ := ctx.Value(ctxKeyAgentServerID).(int64)
	return id
}

type heartbeatRequest struct {
	Activity   *agentstate.Activity   `json:"activity"`
	Instance   string                 `json:"instance"`
	Stopped    bool                   `json:"stopped"`
	HopStatus  *agentclient.HopStatus `json:"hy2_status"`
	Version    string                 `json:"version"`
	CPUPercent *float64               `json:"cpu_percent"`
	// Digest identifies the Agent code (deploy/agent-digest.sh); empty for
	// Agents built without one.
	Digest         string   `json:"digest"`
	MemoryPercent  *float64 `json:"memory_percent"`
	DiskPercent    *float64 `json:"disk_percent"`
	UptimeSeconds  *int64   `json:"uptime_seconds"`
	ReportedIP     string   `json:"public_ip"`
	ReportedIPv6   string   `json:"public_ipv6"`
	LastApplyError string   `json:"last_apply_error,omitempty"`
	// ServerID is the server the Agent believes it serves (from its config).
	// It is never trusted for authorization — the key decides — but a value
	// that disagrees with the key's server means the Agent runs with another
	// server's key, and the heartbeat must be refused before it writes
	// anything. Agents that predate the field omit it (nil).
	ServerID *int64 `json:"server_id,omitempty"`

	AppliedRevision   *int64 `json:"applied_revision"`
	AppliedGeneration string `json:"applied_generation"`
	LastSyncAt        int64  `json:"last_sync_at"`
	LastSyncError     string `json:"last_sync_error"`

	// ReportedIPv6ProbeFailed marks an inconclusive IPv6 lookup on the agent:
	// an IPv6 route exists but the probe could not confirm an address.
	ReportedIPv6ProbeFailed bool `json:"public_ipv6_probe_failed"`
	// ReportedIPRefreshed marks the addresses of this heartbeat as the outcome
	// of a forced re-probe the panel requested through refresh_public_ip.
	ReportedIPRefreshed bool `json:"public_ip_refreshed"`

	UpdateArch   string              `json:"update_arch"`
	UpdateStatus *agentupdate.Status `json:"update_status"`
}

// maxLastApplyErrorBytes bounds the heartbeat-reported apply error stored on
// the server row.
const maxLastApplyErrorBytes = 1024

func truncateUTF8Bytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	end := max
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func (h *Handler) handleAgentHeartbeat(w http.ResponseWriter, r *http.Request) {
	agentID, serverID := agentIDFrom(r.Context()), agentServerIDFrom(r.Context())
	var req heartbeatRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	// Must run before anything below touches the server row: metrics, observed
	// addresses, liveness and the session report all belong to the key's
	// server, and an Agent configured for another server must not move them.
	if req.ServerID != nil && *req.ServerID != serverID {
		writeErr(w, &apiError{
			Status:  http.StatusConflict,
			Code:    agentclient.ServerIDMismatchCode,
			Message: fmt.Sprintf("agent key belongs to server %d but the agent is configured for server %d", serverID, *req.ServerID),
		})
		return
	}
	if len(req.Instance) > 64 || (req.Activity != nil && !validActivity(*req.Activity)) {
		writeErr(w, errValidation("invalid agent activity"))
		return
	}
	version := strings.TrimSpace(req.Version)
	if version == "" || len(version) > maxVersionLength {
		writeErr(w, errValidation("version must be 1-64 characters"))
		return
	}
	if req.CPUPercent == nil || req.MemoryPercent == nil || req.DiskPercent == nil || req.UptimeSeconds == nil {
		writeErr(w, errValidation("cpu_percent, memory_percent, disk_percent and uptime_seconds are required"))
		return
	}
	if !validPercent(*req.CPUPercent) || !validPercent(*req.MemoryPercent) || !validPercent(*req.DiskPercent) {
		writeErr(w, errValidation("percent metrics must be between 0 and 100"))
		return
	}
	if *req.UptimeSeconds < 0 {
		writeErr(w, errValidation("uptime_seconds must be non-negative"))
		return
	}
	if (req.AppliedRevision != nil && *req.AppliedRevision < 0) || req.LastSyncAt < 0 {
		writeErr(w, errValidation("applied_revision and last_sync_at must be non-negative"))
		return
	}

	generation, err := h.configGeneration(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	seenAt := time.Now().UTC()
	offlineAfter := h.offlineAfter(r.Context())
	beforeStatus, afterStatus := "", ""
	serverDisabled := false
	if server, err := h.repo.GetServer(r.Context(), serverID); err == nil {
		serverDisabled = server.Status == repo.ServerStatusDisabled
		beforeStatus = effectiveServerStatus(server, offlineAfter, seenAt)
		server.LastSeenAt = &seenAt
		afterStatus = effectiveServerStatus(server, offlineAfter, seenAt)
	}
	if err := h.repo.RecordHeartbeat(r.Context(), agentID, serverID, version,
		*req.CPUPercent, *req.MemoryPercent, *req.DiskPercent, *req.UptimeSeconds, seenAt,
		observedIP(r, req.ReportedIP), observedIPv6Update(req.ReportedIPv6, req.ReportedIPv6ProbeFailed), truncateUTF8Bytes(req.LastApplyError, maxLastApplyErrorBytes), repo.HeartbeatSample{Instance: req.Instance, Activity: req.Activity, OfflineAfter: offlineAfter}); err != nil {
		writeErr(w, err)
		return
	}
	if !serverDisabled {
		h.hopping.set(serverID, req.HopStatus)
	} else {
		h.hopping.set(serverID, nil)
		h.live.forget(serverID)
	}
	h.configReports.record(serverID, generation, req)
	if serverStatusFlipped(beforeStatus, afterStatus) {
		h.events.publish()
	}
	if req.ReportedIPRefreshed {
		h.publicIPRefresh.markRefreshed(serverID, time.Now().UTC())
	}
	revision, err := h.repo.GetServerRevision(r.Context(), serverID)
	if err != nil {
		writeErr(w, err)
		return
	}
	trafficSeq, err := h.repo.LastTrafficSeq(r.Context(), agentID)
	if err != nil {
		writeErr(w, err)
		return
	}
	deviceSeq, err := h.repo.LastDeviceSeq(r.Context(), agentID)
	if err != nil {
		writeErr(w, err)
		return
	}
	visitSeq, err := h.repo.LastVisitSeq(r.Context(), agentID)
	if err != nil {
		writeErr(w, err)
		return
	}
	detectionEpoch, err := h.repo.GetDetectionEpoch(r.Context(), serverID)
	if err != nil {
		writeErr(w, err)
		return
	}
	collectionVisits := h.visitsCollectionEnabled(r.Context())
	resp := map[string]any{
		"ok":                         true,
		"live":                       !serverDisabled,
		"disabled":                   serverDisabled,
		"generation":                 generation,
		"server_id":                  serverID,
		"server_revision":            revision,
		"heartbeat_interval_seconds": h.agentHeartbeatIntervalSeconds,
		"traffic_seq":                trafficSeq,
		"device_seq":                 deviceSeq,
		"visit_seq":                  visitSeq,
		"detection_epoch":            detectionEpoch,
		"collection_visits":          collectionVisits,
		"panel_version":              h.panelVersion,
		"expected_agent_digest":      h.agentDigest,
	}
	if !serverDisabled {
		if peerIPs, err := h.repo.ListPeerDeviceIPsForServer(r.Context(), serverID, seenAt.Add(-offlineAfter)); err == nil && len(peerIPs) > 0 {
			resp["peer_device_ips"] = peerIPs
		}
	}
	if h.publicIPRefresh.deliver(serverID) {
		resp["refresh_public_ip"] = true
	}
	if afterStatus != "" {
		req.Version = version
		if command := h.agentUpdates.heartbeat(serverID, afterStatus == repo.ServerStatusActive, req); command != nil {
			resp["update"] = command
		}
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func validPercent(v float64) bool {
	return v >= 0 && v <= 100
}

func serverStatusFlipped(before, after string) bool {
	return (before == repo.ServerStatusActive) != (after == repo.ServerStatusActive)
}
