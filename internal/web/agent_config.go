package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"vps-node/internal/agentclient"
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
	now := h.repo.CurrentTime()
	const maxSnapshotAttempts = 3
	var (
		revision   int64
		generation string
		payload    agentConfigPayload
	)
	for attempt := 0; attempt < maxSnapshotAttempts; attempt++ {
		now = h.repo.CurrentTime()
		revision, err = h.repo.ReconcileServerExpiry(r.Context(), serverID, now)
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
		generation, err = h.configGeneration(r.Context())
		if err != nil {
			writeErr(w, err)
			return
		}
		query := r.URL.Query()
		if applied == revision && (revision == 0 || !query.Has("generation") || query.Get("generation") == generation) {
			httpx.WriteJSON(w, http.StatusOK, map[string]any{
				"status":         "current",
				"hy2_forwarding": agentclient.HopConfig{Backend: server.HopBackend},
				"revision":       revision,
			})
			return
		}

		payload, err = h.buildAgentConfigPayload(r.Context(), server, now)
		if err != nil {
			writeErr(w, err)
			return
		}
		// Verify that neither the server revision nor config generation moved
		// while assembling the multi-query snapshot; otherwise retry to avoid
		// serving a torn configuration stamped with an outdated revision.
		afterRev, revErr := h.repo.GetServerRevision(r.Context(), serverID)
		afterGen, genErr := h.configGeneration(r.Context())
		if revErr == nil && genErr == nil && afterRev == revision && afterGen == generation {
			break
		}
		if attempt == maxSnapshotAttempts-1 {
			writeErr(w, errUnavailable("configuration changed concurrently, please retry"))
			return
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"status":           "updated",
		"revision":         revision,
		"generation":       generation,
		"renderer_version": singbox.ContractVersion,
		"config":           map[string]any{"singbox": payload.Config},
		"hy2_forwarding":   payload.Hopping,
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
	Hopping agentclient.HopConfig
	Config  map[string]any
	Users   []agentUserDTO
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

	exits, warp, rulesets, err := h.routingConfig(ctx, server, active, renderNodes)
	if err != nil {
		return agentConfigPayload{}, err
	}

	config, err := singbox.Render(h.identityKey, renderNodes, exits, warp, rulesets)
	if err != nil {
		return agentConfigPayload{}, err
	}

	out := make([]agentUserDTO, 0, len(users))
	for _, u := range users {
		nodeDTOs := make([]agentUserNodeDTO, 0, len(nodesByUser[u.ID]))
		for _, nodeID := range nodesByUser[u.ID] {
			sbNode := renderByID[nodeID]
			credential, err := agentCredential(h.identityKey, sbNode, u.ID, u.UUID)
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

	hopping := agentclient.HopConfig{Backend: server.HopBackend, Rules: serverHopRules(active, server.HopBackend)}
	return agentConfigPayload{Config: config, Users: out, Hopping: hopping}, nil
}

// routingConfig resolves the effective routing rulesets for one server and
// assembles the Render inputs: the resolved exit outbounds, the server's WARP
// exit (nil when no applicable ruleset routes through WARP or the account is
// missing/paused), the applicable rulesets with their inbound tags, and the
// relay pseudo users injected into this server's exit inbounds. Exit targets
// that cannot resolve (missing/inactive managed node, unresolvable custom
// line) are skipped so their rules fall through; building never performs
// network IO — custom lines are read from stored content only.
func (h *Handler) routingConfig(ctx context.Context, server repo.Server, active []repo.Node, renderNodes []singbox.Node) ([]singbox.ExitOutbound, *singbox.WarpExit, []singbox.RuleSetRender, error) {
	allRuleSets, err := h.repo.ListRuleSetsWithNodes(ctx)
	if err != nil {
		return nil, nil, nil, err
	}

	// Parse each enabled ruleset once; position order decides effectiveness.
	type parsed struct {
		id      int64
		targets singbox.ExitTarget
		rules   []singbox.RuleSetRule
	}
	ordered := make([]parsed, 0, len(allRuleSets))
	nodeRulesets := map[int64][]parsed{}
	for _, rs := range allRuleSets {
		if !rs.Enabled {
			continue
		}
		var targetRaw any
		if err := json.Unmarshal([]byte(rs.DefaultExit), &targetRaw); err != nil {
			return nil, nil, nil, fmt.Errorf("ruleset %d: invalid default_exit: %w", rs.ID, err)
		}
		target, err := singbox.ParseExitTarget(targetRaw)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("ruleset %d: %w", rs.ID, err)
		}
		var rulesRaw any
		if err := json.Unmarshal([]byte(rs.Rules), &rulesRaw); err != nil {
			return nil, nil, nil, fmt.Errorf("ruleset %d: invalid rules: %w", rs.ID, err)
		}
		rules, err := singbox.ParseRuleSetRules(rulesRaw)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("ruleset %d: %w", rs.ID, err)
		}
		entry := parsed{id: rs.ID, targets: target, rules: rules}
		ordered = append(ordered, entry)
		for _, nodeID := range rs.NodeIDs {
			nodeRulesets[nodeID] = append(nodeRulesets[nodeID], entry)
		}
	}

	// A node's effective policy is the first enabled ruleset containing it.
	renderTagByID := make(map[int64]string, len(renderNodes))
	for _, rn := range renderNodes {
		renderTagByID[rn.ID] = singbox.InboundTag(rn)
	}
	grouped := map[int64][]string{} // rulesetID -> inbound tags on this server
	groupOrder := []int64{}         // stable ruleset order for deterministic output
	for _, n := range active {
		tag, ok := renderTagByID[n.ID]
		if !ok {
			continue
		}
		for _, entry := range nodeRulesets[n.ID] {
			grouped[entry.id] = append(grouped[entry.id], tag)
			groupOrder = appendUniqueInt64(groupOrder, entry.id)
			break
		}
	}
	// No ruleset applies to this server's nodes: still inject relay users,
	// because this server's nodes may be managed exits of other servers'
	// rulesets.
	exits, warp, rulesets := ([]singbox.ExitOutbound)(nil), (*singbox.WarpExit)(nil), ([]singbox.RuleSetRender)(nil)
	if len(grouped) > 0 {
		parsedByID := make(map[int64]parsed, len(ordered))
		for _, entry := range ordered {
			parsedByID[entry.id] = entry
		}

		// Resolve exit targets across applicable rulesets.
		exits = []singbox.ExitOutbound{}
		seenTargets := map[string]bool{}
		needsWarp := false
		addTarget := func(target singbox.ExitTarget) error {
			key := target.Key()
			if target.Type == singbox.ExitWarp {
				needsWarp = true
				return nil
			}
			if target.Type != singbox.ExitManaged && target.Type != singbox.ExitCustom {
				return nil
			}
			if seenTargets[key] {
				return nil
			}
			seenTargets[key] = true
			switch target.Type {
			case singbox.ExitManaged:
				exitNode, err := h.getNodeActive(ctx, target.NodeID)
				if err != nil {
					if errors.Is(err, repo.ErrNotFound) {
						h.logger.Warn("routing exit node missing; skipping its rules", "node_id", target.NodeID)
						return nil
					}
					return err
				}
				sbExit, err := h.singboxNode(exitNode, nil)
				if err != nil {
					return err
				}
				exits = append(exits, singbox.ExitOutbound{
					Target:        target,
					EntryServerID: server.ID,
					Exit:          sbExit,
					DialAddress:   exitNode.Address,
				})
			case singbox.ExitCustom:
				outbound, err := h.customLineOutbound(ctx, target)
				if err != nil {
					return err
				}
				if outbound == nil {
					h.logger.Warn("routing custom exit unresolvable; skipping its rules",
						"custom_node_id", target.CustomNodeID)
					return nil
				}
				exits = append(exits, *outbound)
			}
			return nil
		}

		for _, rulesetID := range groupOrder {
			entry := parsedByID[rulesetID]
			if err := addTarget(entry.targets); err != nil {
				return nil, nil, nil, err
			}
			for _, rule := range entry.rules {
				if err := addTarget(rule.Exit); err != nil {
					return nil, nil, nil, err
				}
			}
		}

		if needsWarp {
			var err error
			warp, err = h.warpExitForServer(ctx, server.ID)
			if err != nil {
				return nil, nil, nil, err
			}
		}

		rulesets = make([]singbox.RuleSetRender, 0, len(groupOrder))
		for _, rulesetID := range groupOrder {
			entry := parsedByID[rulesetID]
			rulesets = append(rulesets, singbox.RuleSetRender{
				RulesetID:   entry.id,
				InboundTags: grouped[rulesetID],
				DefaultExit: entry.targets,
				Rules:       entry.rules,
			})
		}
	}

	if err := h.injectRelayUsers(ctx, server.ID, renderNodes); err != nil {
		return nil, nil, nil, err
	}
	return exits, warp, rulesets, nil
}

// getNodeActive fetches a node for exit resolution; a missing or disabled
// node surfaces as ErrNotFound so the caller can skip the rules referencing
// it (traffic falls through to the next rule / default / direct).
func (h *Handler) getNodeActive(ctx context.Context, nodeID int64) (repo.Node, error) {
	n, err := h.repo.GetNode(ctx, nodeID)
	if err != nil {
		return repo.Node{}, err
	}
	if n.Status != repo.NodeStatusActive {
		return repo.Node{}, repo.ErrNotFound
	}
	return n, nil
}

// customLineOutbound resolves a line from stored content without fetching upstream.
func (h *Handler) customLineOutbound(ctx context.Context, target singbox.ExitTarget) (*singbox.ExitOutbound, error) {
	sourceID := target.CustomNodeID
	cn, err := h.repo.GetCustomNode(ctx, sourceID)
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if cn.Status != repo.CustomNodeStatusActive {
		return nil, nil
	}
	overrides, err := h.repo.ListCustomNodeEntryOverrides(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	resolved, err := h.resolveCustomNodeEntries(cn, overrides)
	if err != nil {
		h.logger.Error("resolve custom routing source failed", "custom_node_id", sourceID)
		return &singbox.ExitOutbound{Target: target, Reject: true}, nil
	}
	for _, entry := range resolved {
		if entry.Key != target.EntryKey {
			continue
		}
		outbound, err := singbox.ProxyToOutbound(entry.Proxy)
		if err != nil {
			if singbox.SettingString(entry.Proxy, "type") == singbox.ProtocolNaive {
				h.logger.Warn("rejecting traffic to unsupported NaiveProxy exit", "custom_node_id", sourceID)
				return &singbox.ExitOutbound{Target: target, Reject: true}, nil
			}
			return nil, nil
		}
		return &singbox.ExitOutbound{Target: target, Outbound: outbound}, nil
	}
	return nil, nil
}

// injectRelayUsers appends one relay pseudo user per (exit node on this
// server, entry server) pair so entry servers routing through this server's
// nodes can authenticate. Relay names never map to a panel user, so the agent
// tracker leaves their traffic unattributed.
func (h *Handler) injectRelayUsers(ctx context.Context, serverID int64, renderNodes []singbox.Node) error {
	pairs, err := h.repo.ListRuleSetRelayPairsForServer(ctx, serverID)
	if err != nil {
		return err
	}
	if len(pairs) == 0 {
		return nil
	}
	renderIdx := make(map[int64]int, len(renderNodes))
	for i, n := range renderNodes {
		renderIdx[n.ID] = i
	}
	seen := map[relayKey]bool{}
	for _, pair := range pairs {
		idx, ok := renderIdx[pair.ExitNodeID]
		if !ok {
			continue
		}
		key := relayKey{exitNodeID: pair.ExitNodeID, entryServerID: pair.EntryServerID}
		if seen[key] {
			continue
		}
		seen[key] = true
		renderNodes[idx].Relays = append(renderNodes[idx].Relays, singbox.Relay{EntryServerID: pair.EntryServerID})
	}
	return nil
}

type relayKey struct {
	exitNodeID    int64
	entryServerID int64
}

func appendUniqueInt64(list []int64, id int64) []int64 {
	for _, existing := range list {
		if existing == id {
			return list
		}
	}
	return append(list, id)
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
		credential := map[string]any{"contract": "uuid-v1", "uuid": userUUID}
		if flow := singbox.VLESSFlow(n.Settings); flow != "" {
			credential["flow"] = flow
		}
		return credential, nil
	case singbox.ProtocolVMess:
		return map[string]any{"contract": "uuid-v1", "uuid": userUUID}, nil
	case singbox.ProtocolHysteria2, singbox.ProtocolAnyTLS, singbox.ProtocolTrojan:
		return map[string]any{"contract": "uuid-v1", "password": userUUID}, nil
	case singbox.ProtocolSocks:
		return map[string]any{"contract": "socks-v1", "username": singbox.NameForUser(userID), "password": userUUID}, nil
	case singbox.ProtocolHTTP, singbox.ProtocolNaive:
		return map[string]any{"contract": n.Protocol + "-v1", "username": singbox.NameForUser(userID), "password": userUUID}, nil
	case singbox.ProtocolSnell:
		return map[string]any{"contract": "snell-v1", "userkey": userUUID}, nil
	default:
		return nil, fmt.Errorf("unknown protocol %q", n.Protocol)
	}
}
