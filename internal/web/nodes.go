package web

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
	"vps-node/internal/singbox"
	"vps-node/internal/subscription"
)

var validProtocols = map[string]bool{
	repo.ProtocolShadowsocks: true,
	repo.ProtocolVLESS:       true,
	repo.ProtocolHysteria2:   true,
	repo.ProtocolAnyTLS:      true,
	repo.ProtocolSocks:       true,
	repo.ProtocolHTTP:        true,
	repo.ProtocolSnell:       true,
}

const protocolListMessage = "invalid protocol, want shadowsocks, vless, hysteria2, anytls, socks, http or snell"

func (h *Handler) handleNodeList(w http.ResponseWriter, r *http.Request) {
	page, err := parsePageQuery(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var filter repo.NodeFilter
	if raw := r.URL.Query().Get("server_id"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id < 1 {
			writeErr(w, errInvalid("invalid server_id"))
			return
		}
		filter.ServerID = id
	}
	if raw := r.URL.Query().Get("protocol"); raw != "" {
		if !validProtocols[raw] {
			writeErr(w, errInvalid(protocolListMessage))
			return
		}
		filter.Protocol = raw
	}
	if raw := r.URL.Query().Get("status"); raw != "" {
		if raw != repo.NodeStatusActive && raw != repo.NodeStatusDisabled {
			writeErr(w, errInvalid("invalid status, want active or disabled"))
			return
		}
		filter.Status = raw
	}
	filter.Query = r.URL.Query().Get("q")
	filter.Page = page.Page
	filter.PageSize = page.PageSize
	nodes, total, err := h.repo.ListNodesPage(r.Context(), filter)
	if err != nil {
		writeErr(w, err)
		return
	}
	offlineAfter := h.offlineAfter(r.Context())
	now := time.Now()
	items := make([]nodeDTO, 0, len(nodes))
	for _, n := range nodes {
		dto := toNodeDTO(n)
		dto.ServerStatus = effectiveServerStatus(repo.Server{Status: n.ServerStatus, LastSeenAt: n.ServerLastSeenAt}, offlineAfter, now)
		items = append(items, dto)
	}
	writePage(w, items, total, page)
}

type createNodeRequest struct {
	ServerID    int64           `json:"server_id"`
	Address     string          `json:"address"`
	IPv6Enabled bool            `json:"ipv6_enabled"`
	IPv6Address string          `json:"ipv6_address"`
	Name        string          `json:"name"`
	Protocol    string          `json:"protocol"`
	Port        int             `json:"port"`
	Rate        *float64        `json:"rate"`
	Tags        *[]string       `json:"tags"`
	Settings    json.RawMessage `json:"settings"`
	// ChainNodeID / ChainCustomNodeID / ChainWarpAccountID select the managed,
	// external or WARP egress exit; the three are mutually exclusive.
	ChainNodeID         *int64 `json:"chain_node_id"`
	ChainCustomNodeID   *int64 `json:"chain_custom_node_id"`
	ChainCustomEntryKey string `json:"chain_custom_entry_key"`
	ChainWarpAccountID  *int64 `json:"chain_warp_account_id"`
}

// validateChainTarget verifies a chain exit reference: it must exist, be
// active, and not close a chain loop. nodeID == 0 on create.
func (h *Handler) validateChainTarget(ctx context.Context, nodeID, chainNodeID int64) error {
	target, err := h.repo.ValidateNodeChain(ctx, nodeID, chainNodeID)
	if err == repo.ErrNotFound {
		return errValidation("chain_node_id refers to a node that does not exist")
	}
	if errors.Is(err, repo.ErrChainCycle) {
		return errValidation("chain_node_id would create a node chain cycle")
	}
	if err != nil {
		return err
	}
	if target.Status != repo.NodeStatusActive {
		return errValidation("chain_node_id refers to a disabled node")
	}
	return nil
}

// validateCustomChainTarget verifies an external chain exit reference: the
// source must exist and be active and the entry key must be a stable entry
// digest. The entry itself is resolved at config-build time (and falls back to
// direct when missing), so it is not looked up here.
func (h *Handler) validateCustomChainTarget(ctx context.Context, customNodeID int64, entryKey string) error {
	cn, err := h.repo.GetCustomNode(ctx, customNodeID)
	if err != nil {
		if err == repo.ErrNotFound {
			return errValidation("chain_custom_node_id refers to a custom node that does not exist")
		}
		return err
	}
	if cn.Status != repo.CustomNodeStatusActive {
		return errValidation("chain_custom_node_id refers to a disabled custom node")
	}
	if !isEntryKey(entryKey) {
		return errValidation("chain_custom_entry_key must be a 64-character lowercase hexadecimal string")
	}
	return nil
}

func (h *Handler) handleNodeCreate(w http.ResponseWriter, r *http.Request) {
	var req createNodeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.ServerID < 1 {
		writeErr(w, errValidation("server_id is required"))
		return
	}
	server, err := h.repo.GetServer(r.Context(), req.ServerID)
	if err != nil {
		if err == repo.ErrNotFound {
			writeErr(w, errValidation("unknown server_id"))
			return
		}
		writeErr(w, err)
		return
	}
	if err := validateNodeSpec(req.Address, req.Name, req.Protocol, req.Port); err != nil {
		writeErr(w, err)
		return
	}
	req.IPv6Address = strings.TrimSpace(req.IPv6Address)
	if err := validateNodeIPv6(req.IPv6Enabled, req.IPv6Address); err != nil {
		writeErr(w, err)
		return
	}
	rate := 1.0
	if req.Rate != nil {
		rate = *req.Rate
	}
	tags := []string{}
	if req.Tags != nil {
		tags = *req.Tags
	}
	if err := validateNodeMeta(rate, tags); err != nil {
		writeErr(w, err)
		return
	}
	tagsJSON, err := json.Marshal(tags)
	if err != nil {
		writeErr(w, err)
		return
	}
	settingsJSON, secretEnc, err := h.buildNodeSettings(req.Protocol, req.Settings, "", nil)
	if err != nil {
		writeErr(w, err)
		return
	}
	if req.ChainNodeID != nil && req.ChainCustomNodeID != nil {
		writeErr(w, errValidation("chain_node_id and chain_custom_node_id are mutually exclusive"))
		return
	}
	targets := 0
	for _, id := range []*int64{req.ChainNodeID, req.ChainCustomNodeID, req.ChainWarpAccountID} {
		if id != nil {
			targets++
		}
	}
	if targets > 1 {
		writeErr(w, errValidation("chain_node_id, chain_custom_node_id and chain_warp_account_id are mutually exclusive"))
		return
	}
	if req.ChainNodeID != nil {
		if *req.ChainNodeID < 1 {
			writeErr(w, errValidation("chain_node_id must be a node id"))
			return
		}
		if err := h.validateChainTarget(r.Context(), 0, *req.ChainNodeID); err != nil {
			writeErr(w, err)
			return
		}
	}
	chainCustomEntryKey := ""
	if req.ChainCustomNodeID != nil {
		if *req.ChainCustomNodeID < 1 {
			writeErr(w, errValidation("chain_custom_node_id must be a custom node id"))
			return
		}
		if err := h.validateCustomChainTarget(r.Context(), *req.ChainCustomNodeID, req.ChainCustomEntryKey); err != nil {
			writeErr(w, err)
			return
		}
		chainCustomEntryKey = req.ChainCustomEntryKey
	}
	if req.ChainWarpAccountID != nil {
		if *req.ChainWarpAccountID < 1 {
			writeErr(w, errValidation("chain_warp_account_id must be a warp account id"))
			return
		}
		if _, err := h.repo.GetWarpAccount(r.Context(), *req.ChainWarpAccountID); err != nil {
			if err == repo.ErrNotFound {
				writeErr(w, errValidation("chain_warp_account_id must reference an existing warp account"))
				return
			}
			writeErr(w, err)
			return
		}
	} else {
		// No binding on create: an egress policy that routes to WARP would
		// never match traffic, so reject the half configuration outright.
		needsWarp, err := egressNeedsWarp(settingsJSON)
		if err != nil {
			writeErr(w, err)
			return
		}
		if needsWarp {
			writeErr(w, errValidation("settings.egress routes traffic through WARP; set chain_warp_account_id to bind an account"))
			return
		}
	}

	id, err := h.repo.CreateNodeAndBump(r.Context(), repo.NewNode{
		ServerID:            req.ServerID,
		Address:             req.Address,
		IPv6Enabled:         req.IPv6Enabled,
		IPv6Address:         req.IPv6Address,
		Name:                req.Name,
		Protocol:            req.Protocol,
		Port:                req.Port,
		ProtocolSettings:    settingsJSON,
		Rate:                rate,
		Tags:                string(tagsJSON),
		SecretEnc:           secretEnc,
		ChainNodeID:         req.ChainNodeID,
		ChainCustomNodeID:   req.ChainCustomNodeID,
		ChainCustomEntryKey: chainCustomEntryKey,
		ChainWarpAccountID:  req.ChainWarpAccountID,
	})
	if err != nil {
		if errors.Is(err, repo.ErrWarpAccountBound) {
			writeErr(w, errConflict("this warp account is already bound to another node"))
			return
		}
		if err == repo.ErrConflict {
			writeErr(w, errConflict("a node with this port is already enabled on this server"))
			return
		}
		writeErr(w, err)
		return
	}
	n, err := h.repo.GetNode(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	populateServerRef(&n, server)
	h.populateChainRef(r.Context(), &n)
	httpx.WriteJSON(w, http.StatusCreated, toNodeDTO(n))
}

func (h *Handler) handleRealityKeypairGenerate(w http.ResponseWriter, _ *http.Request) {
	privateKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		writeErr(w, err)
		return
	}
	shortID := make([]byte, 8)
	if _, err := io.ReadFull(rand.Reader, shortID); err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{
		"private_key": base64.RawURLEncoding.EncodeToString(privateKey.Bytes()),
		"public_key":  base64.RawURLEncoding.EncodeToString(privateKey.PublicKey().Bytes()),
		"short_id":    hex.EncodeToString(shortID),
	})
}

func validateNodeSpec(address, name, protocol string, port int) error {
	if address == "" || len(address) > 255 {
		return errValidation("address must be 1-255 characters")
	}
	if name == "" || utf8.RuneCountInString(name) > 128 {
		return errValidation("name must be 1-128 characters")
	}
	if !validProtocols[protocol] {
		return errInvalid(protocolListMessage)
	}
	if port < 1 || port > 65535 {
		return errValidation("port must be 1-65535")
	}
	return nil
}

func validateNodeMeta(rate float64, tags []string) error {
	if !(rate > 0) || math.IsInf(rate, 0) || math.IsNaN(rate) {
		return errValidation("rate must be a positive number")
	}
	if len(tags) > 20 {
		return errValidation("tags must contain at most 20 entries")
	}
	for _, tag := range tags {
		if tag == "" || len(tag) > 32 {
			return errValidation("each tag must be 1-32 characters")
		}
	}
	return nil
}

func validateNodeIPv6(enabled bool, address string) error {
	address = strings.TrimSpace(address)
	if address == "" {
		if enabled {
			return errValidation("ipv6_address is required when ipv6_enabled is true")
		}
		return nil
	}
	if len(address) > 255 {
		return errValidation("ipv6_address must be at most 255 characters")
	}
	return nil
}

func (h *Handler) handleNodeGet(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	n, err := h.repo.GetNode(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	userCount, err := h.repo.CountUsersByNode(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	onlineUsers, err := h.repo.CountOnlineUsersByNodeIDs(r.Context(), []int64{id})
	if err != nil {
		writeErr(w, err)
		return
	}
	server, err := h.repo.GetServer(r.Context(), n.ServerID)
	if err != nil {
		writeErr(w, err)
		return
	}
	h.populateChainRef(r.Context(), &n)
	settings := json.RawMessage(n.ProtocolSettings)
	if len(settings) == 0 {
		settings = json.RawMessage("{}")
	}
	httpx.WriteJSON(w, http.StatusOK, nodeDetailDTO{
		nodeDTO:     toNodeDTO(n),
		UserCount:   userCount,
		OnlineUsers: onlineUsers[id],
		Server:      nodeRefDTO{ID: server.ID, Name: server.Name, IP: server.IP, IPv6: server.IPv6, ObservedIP: server.ObservedIP, ObservedIPv6: server.ObservedIPv6},
		Settings:    settings,
	})
}

type updateNodeRequest struct {
	Address     *string         `json:"address"`
	IPv6Enabled *bool           `json:"ipv6_enabled"`
	IPv6Address *string         `json:"ipv6_address"`
	Name        *string         `json:"name"`
	Protocol    *string         `json:"protocol"`
	Port        *int            `json:"port"`
	Rate        *float64        `json:"rate"`
	Tags        *[]string       `json:"tags"`
	Settings    json.RawMessage `json:"settings"`
	Status      *string         `json:"status"`
	// ChainNodeID / ChainCustomNodeID / ChainWarpAccountID are tri-state:
	// absent keeps the current target, JSON null unlinks, and an id
	// retargets the exit. The three targets are mutually exclusive.
	ChainNodeID         json.RawMessage `json:"chain_node_id"`
	ChainCustomNodeID   json.RawMessage `json:"chain_custom_node_id"`
	ChainCustomEntryKey string          `json:"chain_custom_entry_key"`
	ChainWarpAccountID  json.RawMessage `json:"chain_warp_account_id"`
}

// egressNeedsWarp reports whether the final merged settings route any
// traffic to the WARP exit (a rule exit or the default). Such settings are
// only meaningful with a bound warp account.
func egressNeedsWarp(settingsJSON string) (bool, error) {
	if settingsJSON == "" {
		return false, nil
	}
	plain := map[string]any{}
	if err := json.Unmarshal([]byte(settingsJSON), &plain); err != nil {
		return false, errValidation("settings must be a JSON object")
	}
	egress, err := singbox.ParseEgressMap(singbox.SettingMap(plain, "egress"))
	if err != nil {
		return false, errValidation(err.Error())
	}
	return egress.ReferencesWarp(), nil
}

// resolveOptionalID decodes a tri-state id field: absent keeps the current
// value, JSON null clears it, and a positive id replaces it.
func resolveOptionalID(raw json.RawMessage, current *int64, field string) (*int64, error) {
	if len(raw) == 0 {
		return current, nil
	}
	if string(raw) == "null" {
		return nil, nil
	}
	var id int64
	if err := json.Unmarshal(raw, &id); err != nil || id < 1 {
		return current, errValidation(field + " must be a node id or null")
	}
	return &id, nil
}

func (h *Handler) handleNodeUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	current, err := h.repo.GetNode(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req updateNodeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}

	address, name, port := current.Address, current.Name, current.Port
	protocol := current.Protocol
	ipv6Enabled, ipv6Address := current.IPv6Enabled, current.IPv6Address
	if req.Address != nil {
		address = *req.Address
	}
	if req.IPv6Enabled != nil {
		ipv6Enabled = *req.IPv6Enabled
	}
	if req.IPv6Address != nil {
		ipv6Address = strings.TrimSpace(*req.IPv6Address)
	}
	if req.Name != nil {
		name = *req.Name
	}
	if req.Protocol != nil {
		protocol = *req.Protocol
	}
	if req.Port != nil {
		port = *req.Port
	}
	rate := current.Rate
	if req.Rate != nil {
		rate = *req.Rate
	}
	tags := nodeTags(current.Tags)
	if req.Tags != nil {
		tags = *req.Tags
	}
	if req.Status != nil {
		if *req.Status != repo.NodeStatusActive && *req.Status != repo.NodeStatusDisabled {
			writeErr(w, errInvalid("invalid status, want active or disabled"))
			return
		}
	}
	if err := validateNodeSpec(address, name, protocol, port); err != nil {
		writeErr(w, err)
		return
	}
	if err := validateNodeIPv6(ipv6Enabled, ipv6Address); err != nil {
		writeErr(w, err)
		return
	}
	if err := validateNodeMeta(rate, tags); err != nil {
		writeErr(w, err)
		return
	}
	tagsJSON, err := json.Marshal(tags)
	if err != nil {
		writeErr(w, err)
		return
	}

	currentSettings, currentSecret := current.ProtocolSettings, current.SecretEnc
	if protocol != current.Protocol {
		// Settings and encrypted secrets belong to the old protocol and must
		// never be merged into the replacement protocol's configuration.
		currentSettings, currentSecret = "", nil
	}
	settingsJSON, secretEnc, err := h.buildNodeSettings(protocol, req.Settings, currentSettings, currentSecret)
	if err != nil {
		writeErr(w, err)
		return
	}

	chainNodeID, err := resolveOptionalID(req.ChainNodeID, current.ChainNodeID, "chain_node_id")
	if err != nil {
		writeErr(w, err)
		return
	}
	chainCustomNodeID, err := resolveOptionalID(req.ChainCustomNodeID, current.ChainCustomNodeID, "chain_custom_node_id")
	if err != nil {
		writeErr(w, err)
		return
	}
	chainWarpAccountID, err := resolveOptionalID(req.ChainWarpAccountID, current.ChainWarpAccountID, "chain_warp_account_id")
	if err != nil {
		writeErr(w, err)
		return
	}
	// A request that explicitly targets one mode clears the others, which may
	// still be retained from the current row. Explicitly targeting more than
	// one is a conflict; when none is explicit a (corrupt) multi target keeps
	// the managed exit, matching the renderer's precedence.
	managedExplicit := len(req.ChainNodeID) > 0 && chainNodeID != nil
	customExplicit := len(req.ChainCustomNodeID) > 0 && chainCustomNodeID != nil
	warpExplicit := len(req.ChainWarpAccountID) > 0 && chainWarpAccountID != nil
	if managedExplicit && customExplicit {
		writeErr(w, errValidation("chain_node_id and chain_custom_node_id are mutually exclusive"))
		return
	}
	if managedExplicit && warpExplicit {
		writeErr(w, errValidation("chain_node_id and chain_warp_account_id are mutually exclusive"))
		return
	}
	if customExplicit && warpExplicit {
		writeErr(w, errValidation("chain_custom_node_id and chain_warp_account_id are mutually exclusive"))
		return
	}
	// An explicit target wins over any target retained from the current row;
	// when none is explicit a (corrupt) multi target keeps the managed exit,
	// matching the renderer's precedence.
	if managedExplicit {
		chainCustomNodeID = nil
		chainWarpAccountID = nil
	}
	if customExplicit {
		chainNodeID = nil
		chainWarpAccountID = nil
	}
	if warpExplicit {
		chainNodeID = nil
		chainCustomNodeID = nil
	}
	chainCustomEntryKey := ""
	if chainCustomNodeID != nil {
		if customExplicit {
			chainCustomEntryKey = req.ChainCustomEntryKey
		} else {
			chainCustomEntryKey = current.ChainCustomEntryKey
		}
		// A partial update that neither changes the exit target nor the
		// bound entry (e.g. editing only the node's name or status) skips
		// target validation, so admins can keep editing an entry whose exit
		// is currently disabled. resolveOptionalID falls back to the current
		// value for absent fields — that is unchanged, never re-validated.
		changed := current.ChainCustomNodeID == nil || *chainCustomNodeID != *current.ChainCustomNodeID || chainCustomEntryKey != current.ChainCustomEntryKey
		if changed {
			if err := h.validateCustomChainTarget(r.Context(), *chainCustomNodeID, chainCustomEntryKey); err != nil {
				writeErr(w, err)
				return
			}
		}
	}
	if chainNodeID != nil && (current.ChainNodeID == nil || *chainNodeID != *current.ChainNodeID) {
		if err := h.validateChainTarget(r.Context(), id, *chainNodeID); err != nil {
			writeErr(w, err)
			return
		}
	}
	if chainWarpAccountID != nil && (current.ChainWarpAccountID == nil || *chainWarpAccountID != *current.ChainWarpAccountID) {
		if _, err := h.repo.GetWarpAccount(r.Context(), *chainWarpAccountID); err != nil {
			if err == repo.ErrNotFound {
				writeErr(w, errValidation("chain_warp_account_id must reference an existing warp account"))
				return
			}
			writeErr(w, err)
			return
		}
	}
	// The egress policy and the warp binding are one configuration unit:
	// rules routing to WARP need a bound account, and unbinding a node whose
	// retained egress still routes to WARP would silently change behavior
	// (settingsJSON carries the merged/retained section, so both directions
	// surface here as needsWarp without a binding).
	needsWarp, err := egressNeedsWarp(settingsJSON)
	if err != nil {
		writeErr(w, err)
		return
	}
	if needsWarp && chainWarpAccountID == nil {
		writeErr(w, errValidation("settings.egress routes traffic through WARP; bind chain_warp_account_id or remove the egress section"))
		return
	}

	if err := h.repo.UpdateNodeAndBump(r.Context(), id, current.ServerID, address, name, protocol, ipv6Address, ipv6Enabled, port, settingsJSON, secretEnc, rate, string(tagsJSON), chainNodeID, chainCustomNodeID, chainCustomEntryKey, chainWarpAccountID, req.Status); err != nil {
		if errors.Is(err, repo.ErrWarpAccountBound) {
			writeErr(w, errConflict("this warp account is already bound to another node"))
			return
		}
		if err == repo.ErrConflict {
			writeErr(w, errConflict("a node with this port is already enabled on this server"))
			return
		}
		writeErr(w, err)
		return
	}
	n, err := h.repo.GetNode(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	server, err := h.repo.GetServer(r.Context(), current.ServerID)
	if err != nil {
		writeErr(w, err)
		return
	}
	populateServerRef(&n, server)
	h.populateChainRef(r.Context(), &n)
	httpx.WriteJSON(w, http.StatusOK, toNodeDTO(n))
}

func (h *Handler) handleNodeDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	n, err := h.repo.GetNode(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	// The chain-exit reference check lives inside the repo's write transaction
	// (ErrChainTargetReferenced); the names here are display-only context for
	// the conflict message.
	if err := h.repo.DeleteNodeAndBump(r.Context(), id, n.ServerID); err != nil {
		if errors.Is(err, repo.ErrChainTargetReferenced) {
			writeErr(w, errConflict(fmt.Sprintf("node is the chain exit of %s; unlink those nodes first", h.chainExitReferencingNames(r.Context(), id))))
			return
		}
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{})
}

// chainExitReferencingNames lists the nodes that still use node id as their
// managed chain exit, for the delete-conflict message.
func (h *Handler) chainExitReferencingNames(ctx context.Context, id int64) string {
	referencing, err := h.repo.ListNodesByChainTarget(ctx, id)
	if err != nil {
		return "other nodes"
	}
	names := make([]string, 0, len(referencing))
	for _, ref := range referencing {
		names = append(names, ref.Name)
	}
	if len(names) == 0 {
		return "other nodes"
	}
	return strings.Join(names, ", ")
}

// populateChainRef fills the chain exit display names for handlers that read
// nodes through the plain (non-joined) select. Both the managed exit's
// server/name and the external source's name are best-effort.
func (h *Handler) populateChainRef(ctx context.Context, n *repo.Node) {
	if n.ChainNodeID != nil {
		if exit, err := h.repo.GetNode(ctx, *n.ChainNodeID); err == nil {
			if server, err := h.repo.GetServer(ctx, exit.ServerID); err == nil {
				n.ChainNodeName = exit.Name
				n.ChainServerName = server.Name
			}
		}
	}
	if n.ChainCustomNodeID != nil {
		if cn, err := h.repo.GetCustomNode(ctx, *n.ChainCustomNodeID); err == nil {
			n.ChainCustomNodeName = cn.Name
		}
	}
	if n.ChainWarpAccountID != nil {
		if acc, err := h.repo.GetWarpAccount(ctx, *n.ChainWarpAccountID); err == nil {
			n.ChainWarpName = acc.Name
		}
	}
}

// handleNodeCopy replicates a node verbatim (name, address, port, protocol
// settings and secrets) onto the same server. The copy starts disabled so it
// may temporarily reuse the source port; enabling it later requires freeing
// the port, which the partial unique index enforces.
func (h *Handler) handleNodeCopy(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	current, err := h.repo.GetNode(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	// The copy starts disabled so it may temporarily reuse the source port;
	// it does not inherit the 1:1 WARP binding, so strip any WARP egress
	// policy from the copied settings to keep the copy editable and valid.
	copiedSettings := current.ProtocolSettings
	if current.ChainWarpAccountID != nil {
		copiedSettings = stripEgressSetting(copiedSettings)
	}
	newID, err := h.repo.CreateNode(r.Context(), repo.NewNode{
		ServerID:         current.ServerID,
		Address:          current.Address,
		IPv6Enabled:      current.IPv6Enabled,
		IPv6Address:      current.IPv6Address,
		Name:             current.Name,
		Protocol:         current.Protocol,
		Port:             current.Port,
		ProtocolSettings: copiedSettings,
		Rate:             current.Rate,
		Tags:             current.Tags,
		SecretEnc:        current.SecretEnc,
		Status:           repo.NodeStatusDisabled,
	})
	if err != nil {
		if errors.Is(err, repo.ErrWarpAccountBound) {
			writeErr(w, errConflict("this warp account is already bound to another node"))
			return
		}
		if err == repo.ErrConflict {
			writeErr(w, errConflict("a node with this port is already enabled on this server"))
			return
		}
		writeErr(w, err)
		return
	}
	n, err := h.repo.GetNode(r.Context(), newID)
	if err != nil {
		writeErr(w, err)
		return
	}
	server, err := h.repo.GetServer(r.Context(), current.ServerID)
	if err != nil {
		writeErr(w, err)
		return
	}
	populateServerRef(&n, server)
	httpx.WriteJSON(w, http.StatusCreated, toNodeDTO(n))
}

func stripEgressSetting(settingsJSON string) string {
	if settingsJSON == "" {
		return settingsJSON
	}
	plain := map[string]any{}
	if err := json.Unmarshal([]byte(settingsJSON), &plain); err != nil {
		return settingsJSON
	}
	if _, ok := plain["egress"]; !ok {
		return settingsJSON
	}
	delete(plain, "egress")
	buf, err := json.Marshal(plain)
	if err != nil {
		return settingsJSON
	}
	return string(buf)
}

func populateServerRef(n *repo.Node, server repo.Server) {
	n.ServerName = server.Name
	n.ServerIP = server.IP
	n.ServerIPv6 = server.IPv6
	n.ServerObservedIP = server.ObservedIP
	n.ServerObservedIPv6 = server.ObservedIPv6
}

// handleNodeShare renders one node's share link(s) for a chosen user, using
// that user's credentials. It is a read-only admin preview: the user need not
// be authorized on the node (Authorized reports that so the UI can warn).
func (h *Handler) handleNodeShare(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	node, err := h.repo.GetNode(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	userID, err := strconv.ParseInt(r.URL.Query().Get("user_id"), 10, 64)
	if err != nil || userID < 1 {
		writeErr(w, errValidation("user_id is required"))
		return
	}
	u, err := h.repo.GetUser(r.Context(), userID)
	if err != nil {
		if err == repo.ErrNotFound {
			writeErr(w, errValidation("unknown user_id"))
			return
		}
		writeErr(w, err)
		return
	}
	subNode, ok, err := h.renderableSubscriptionNode(node)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !ok {
		writeErr(w, errValidation("node is missing required TLS settings and cannot be shared"))
		return
	}
	links, err := subscription.RenderNodeLinks(h.appKey, subscription.User{ID: u.ID, UUID: u.UUID}, subNode)
	if err != nil {
		writeErr(w, errValidation(err.Error()))
		return
	}
	authorized := false
	nodeIDs, err := h.repo.ListEffectiveNodeIDsByUser(r.Context(), userID)
	if err != nil {
		writeErr(w, err)
		return
	}
	for _, nodeID := range nodeIDs {
		if nodeID == id {
			authorized = true
			break
		}
	}
	httpx.WriteJSON(w, http.StatusOK, nodeShareDTO{NodeID: id, UserID: userID, Authorized: authorized, Links: links})
}
