package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
	"vps-node/internal/secrets"
	"vps-node/internal/singbox"
)

func (h *Handler) handleAgentConfig(w http.ResponseWriter, r *http.Request) {
	serverID := agentServerIDFrom(r.Context())
	applied, err := parseAppliedVersion(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	server, err := h.repo.GetServer(r.Context(), serverID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if server.Status == repo.ServerStatusDisabled {
		writeErr(w, errForbidden("config sync is disabled for this server"))
		return
	}
	now := h.repo.CurrentTime()
	revision, err := h.repo.ReconcileServerExpiry(r.Context(), serverID, now)
	if err != nil {
		writeErr(w, err)
		return
	}
	if applied == revision {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"status":   "current",
			"revision": revision,
		})
		return
	}

	payload, err := h.buildAgentConfigPayload(r.Context(), server, now)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"status":           "updated",
		"revision":         revision,
		"renderer_version": singbox.ContractVersion,
		"config":           map[string]any{"singbox": payload.Config},
		"users":            payload.Users,
	})
}

func parseAppliedVersion(r *http.Request) (int64, error) {
	raw := r.URL.Query().Get("version")
	if raw == "" {
		return 0, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 {
		return 0, errInvalid("invalid version query parameter")
	}
	return v, nil
}

type agentUserNodeDTO struct {
	ID         int64          `json:"id"`
	Protocol   string         `json:"protocol"`
	Port       int            `json:"port"`
	Credential map[string]any `json:"credential"`
}

type agentUserDTO struct {
	ID             int64              `json:"id"`
	UUID           string             `json:"uuid"`
	Status         string             `json:"status"`
	TransferEnable int64              `json:"transfer_enable"`
	U              int64              `json:"u"`
	D              int64              `json:"d"`
	SpeedLimit     int64              `json:"speed_limit"`
	DeviceLimit    int64              `json:"device_limit"`
	ExpiresAt      *string            `json:"expires_at"`
	Nodes          []agentUserNodeDTO `json:"nodes"`
}

type agentConfigPayload struct {
	Config map[string]any
	Users  []agentUserDTO
}

func (h *Handler) buildAgentConfigPayload(ctx context.Context, server repo.Server, now time.Time) (agentConfigPayload, error) {
	nodes, err := h.repo.ListNodesByServer(ctx, server.ID)
	if err != nil {
		return agentConfigPayload{}, err
	}
	active := make([]repo.Node, 0, len(nodes))
	nodeByID := make(map[int64]repo.Node, len(nodes))
	for _, n := range nodes {
		if n.Status != repo.NodeStatusActive {
			continue
		}
		active = append(active, n)
		nodeByID[n.ID] = n
	}

	users, err := h.repo.ListEligibleUsersByServer(ctx, server.ID, now)
	if err != nil {
		return agentConfigPayload{}, err
	}

	userIDs := make([]int64, 0, len(users))
	for _, u := range users {
		userIDs = append(userIDs, u.ID)
	}
	effectiveNodeIDs, err := h.repo.ListEffectiveNodeIDsByUsers(ctx, userIDs)
	if err != nil {
		return agentConfigPayload{}, err
	}

	usersByNode := make(map[int64][]singbox.User, len(users))
	nodesByUser := make(map[int64][]int64, len(users))
	for _, u := range users {
		for _, nodeID := range effectiveNodeIDs[u.ID] {
			if _, ok := nodeByID[nodeID]; !ok {
				continue
			}
			usersByNode[nodeID] = append(usersByNode[nodeID], singbox.User{ID: u.ID, UUID: u.UUID})
			nodesByUser[u.ID] = append(nodesByUser[u.ID], nodeID)
		}
	}

	renderNodes := make([]singbox.Node, 0, len(active))
	renderByID := make(map[int64]singbox.Node, len(active))
	for _, n := range active {
		sbNode, err := h.singboxNode(n, usersByNode[n.ID])
		if err != nil {
			return agentConfigPayload{}, err
		}
		renderNodes = append(renderNodes, sbNode)
		renderByID[n.ID] = sbNode
	}

	chains, err := h.chainExits(ctx, server, active)
	if err != nil {
		return agentConfigPayload{}, err
	}
	warps, err := h.warpExits(ctx, active)
	if err != nil {
		return agentConfigPayload{}, err
	}
	if err := h.injectRelayUsers(ctx, server, renderNodes); err != nil {
		return agentConfigPayload{}, err
	}

	config, err := singbox.Render(h.appKey, renderNodes, chains, warps)
	if err != nil {
		return agentConfigPayload{}, err
	}

	out := make([]agentUserDTO, 0, len(users))
	for _, u := range users {
		nodeDTOs := make([]agentUserNodeDTO, 0, len(nodesByUser[u.ID]))
		for _, nodeID := range nodesByUser[u.ID] {
			sbNode := renderByID[nodeID]
			credential, err := agentCredential(h.appKey, sbNode, u.ID, u.UUID)
			if err != nil {
				return agentConfigPayload{}, err
			}
			n := nodeByID[nodeID]
			nodeDTOs = append(nodeDTOs, agentUserNodeDTO{
				ID:         n.ID,
				Protocol:   n.Protocol,
				Port:       n.Port,
				Credential: credential,
			})
		}
		out = append(out, agentUserDTO{
			ID:             u.ID,
			UUID:           u.UUID,
			Status:         u.Status,
			TransferEnable: u.TransferEnable,
			U:              u.U,
			D:              u.D,
			SpeedLimit:     u.SpeedLimit,
			DeviceLimit:    u.DeviceLimit,
			ExpiresAt:      rfc3339Ptr(u.ExpiresAt),
			Nodes:          nodeDTOs,
		})
	}

	return agentConfigPayload{Config: config, Users: out}, nil
}

// chainExits builds the entry-side chain outbounds for a server's active
// nodes. A chained node whose exit is missing, disabled, or (for an external
// custom-node line) unresolvable falls back to the direct outbound: no route
// rule is rendered. The external line is read from already-stored content, so
// building the agent config never performs network IO.
func (h *Handler) chainExits(ctx context.Context, server repo.Server, active []repo.Node) ([]singbox.ChainExit, error) {
	managedTargets := []int64{}
	customSourceIDs := []int64{}
	seenCustom := map[int64]bool{}
	for _, n := range active {
		// A node must carry at most one target (the API enforces it); if one
		// somehow carries both, the managed exit wins.
		if n.ChainNodeID != nil {
			managedTargets = append(managedTargets, *n.ChainNodeID)
			continue
		}
		if n.ChainCustomNodeID != nil && !seenCustom[*n.ChainCustomNodeID] {
			seenCustom[*n.ChainCustomNodeID] = true
			customSourceIDs = append(customSourceIDs, *n.ChainCustomNodeID)
		}
	}

	exits := map[int64]repo.Node{}
	if len(managedTargets) > 0 {
		exitNodes, err := h.repo.ListNodesByIDs(ctx, managedTargets)
		if err != nil {
			return nil, err
		}
		for _, e := range exitNodes {
			exits[e.ID] = e
		}
	}

	// Resolve each referenced source once: source id -> entry key -> proxy.
	overridesBySource, err := h.repo.ListCustomNodeEntryOverridesByIDs(ctx, customSourceIDs)
	if err != nil {
		return nil, err
	}
	customProxies := map[int64]map[string]map[string]any{}
	for _, sourceID := range customSourceIDs {
		cn, err := h.repo.GetCustomNode(ctx, sourceID)
		if err != nil || cn.Status != repo.CustomNodeStatusActive {
			continue
		}
		resolved, err := h.resolveCustomNodeEntries(cn, overridesBySource[sourceID])
		if err != nil {
			h.logger.Error("resolve custom chain source failed", "custom_node_id", sourceID)
			continue
		}
		byKey := make(map[string]map[string]any, len(resolved))
		for _, entry := range resolved {
			byKey[entry.Key] = entry.Proxy
		}
		customProxies[sourceID] = byKey
	}

	chains := make([]singbox.ChainExit, 0, len(active))
	for _, n := range active {
		if n.ChainNodeID != nil {
			exit, ok := exits[*n.ChainNodeID]
			if !ok || exit.Status != repo.NodeStatusActive {
				continue
			}
			sbExit, err := h.singboxNode(exit, nil)
			if err != nil {
				return nil, err
			}
			chains = append(chains, singbox.ChainExit{
				EntryNodeID:   n.ID,
				EntryServerID: server.ID,
				Exit:          sbExit,
				DialAddress:   exit.Address,
			})
			continue
		}
		if n.ChainCustomNodeID == nil {
			continue
		}
		byKey, ok := customProxies[*n.ChainCustomNodeID]
		if !ok {
			continue
		}
		proxy, ok := byKey[n.ChainCustomEntryKey]
		if !ok {
			continue
		}
		outbound, err := singbox.ProxyToOutbound(proxy)
		if err != nil {
			continue
		}
		chains = append(chains, singbox.ChainExit{
			EntryNodeID:   n.ID,
			EntryServerID: server.ID,
			Outbound:      outbound,
		})
	}
	return chains, nil
}

// injectRelayUsers appends one relay pseudo user per (exit node, entry
// server) pair so entry servers chaining into this server's nodes can
// authenticate. Relay names never map to a panel user, so the agent tracker
// leaves their traffic unattributed.
func (h *Handler) injectRelayUsers(ctx context.Context, server repo.Server, renderNodes []singbox.Node) error {
	entries, err := h.repo.ListChainEntriesTargetingServer(ctx, server.ID)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	renderIdx := make(map[int64]int, len(renderNodes))
	for i, n := range renderNodes {
		renderIdx[n.ID] = i
	}
	type relayKey struct {
		exitNodeID    int64
		entryServerID int64
	}
	seen := map[relayKey]bool{}
	for _, entry := range entries {
		if entry.ChainNodeID == nil || entry.Status != repo.NodeStatusActive {
			continue
		}
		idx, ok := renderIdx[*entry.ChainNodeID]
		if !ok {
			continue
		}
		key := relayKey{exitNodeID: *entry.ChainNodeID, entryServerID: entry.ServerID}
		if seen[key] {
			continue
		}
		seen[key] = true
		renderNodes[idx].Relays = append(renderNodes[idx].Relays, singbox.Relay{EntryServerID: entry.ServerID})
	}
	return nil
}

func (h *Handler) singboxNode(n repo.Node, users []singbox.User) (singbox.Node, error) {
	settings := map[string]any{}
	if err := json.Unmarshal([]byte(n.ProtocolSettings), &settings); err != nil {
		return singbox.Node{}, err
	}
	secret := map[string]any{}
	if len(n.SecretEnc) > 0 {
		plain, err := secrets.Decrypt(h.appKey, n.SecretEnc)
		if err != nil {
			h.logger.Error("decrypt node secret failed", "node_id", n.ID)
			return singbox.Node{}, err
		}
		if err := json.Unmarshal(plain, &secret); err != nil {
			return singbox.Node{}, err
		}
	}
	return singbox.Node{
		ID:       n.ID,
		Name:     n.Name,
		Protocol: n.Protocol,
		Port:     n.Port,
		Settings: settings,
		Secret:   secret,
		Users:    users,
	}, nil
}

func agentCredential(appKey []byte, n singbox.Node, userID int64, userUUID string) (map[string]any, error) {
	switch n.Protocol {
	case singbox.ProtocolShadowsocks:
		cipher := singbox.SettingString(n.Settings, "cipher")
		password, err := singbox.DeriveSSPassword(appKey, n.ID, userUUID, cipher)
		if err != nil {
			return nil, err
		}
		return map[string]any{"contract": "ss-cred-v1", "method": cipher, "password": password}, nil
	case singbox.ProtocolVLESS:
		return map[string]any{"contract": "uuid-v1", "uuid": userUUID, "flow": "xtls-rprx-vision"}, nil
	case singbox.ProtocolHysteria2, singbox.ProtocolAnyTLS:
		return map[string]any{"contract": "uuid-v1", "password": userUUID}, nil
	case singbox.ProtocolSocks:
		return map[string]any{"contract": "socks-v1", "username": singbox.NameForUser(userID), "password": userUUID}, nil
	case singbox.ProtocolHTTP:
		return map[string]any{"contract": "http-v1", "username": singbox.NameForUser(userID), "password": userUUID}, nil
	case singbox.ProtocolSnell:
		return map[string]any{"contract": "snell-v1", "userkey": userUUID}, nil
	default:
		return nil, fmt.Errorf("unknown protocol %q", n.Protocol)
	}
}
