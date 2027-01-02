package web

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
	"vps-node/internal/subscription"
)

var validProtocols = map[string]bool{
	repo.ProtocolShadowsocks: true,
	repo.ProtocolVLESS:       true,
	repo.ProtocolTrojan:      true,
	repo.ProtocolVMess:       true,
	repo.ProtocolNaive:       true,
	repo.ProtocolHysteria2:   true,
	repo.ProtocolAnyTLS:      true,
	repo.ProtocolSocks:       true,
	repo.ProtocolHTTP:        true,
	repo.ProtocolSnell:       true,
}

const protocolListMessage = "invalid protocol, want shadowsocks, vless, trojan, vmess, naive, hysteria2, anytls, socks, http or snell"

// populateRoutingRefs fills the display-only effective routing ruleset of
// each node: the first enabled ruleset in position order containing it.
// Best-effort — a lookup failure leaves the refs empty rather than failing
// the read path.
func (h *Handler) populateRoutingRefs(ctx context.Context, nodes []repo.Node) {
	ruleSets, err := h.repo.ListRuleSetsWithNodes(ctx)
	if err != nil {
		return
	}
	effective := map[int64]repo.RuleSet{} // nodeID -> first enabled containing ruleset
	for _, rs := range ruleSets {
		if !rs.Enabled {
			continue
		}
		for _, nodeID := range rs.NodeIDs {
			if _, seen := effective[nodeID]; !seen {
				effective[nodeID] = rs.RuleSet
			}
		}
	}
	for i := range nodes {
		if rs, ok := effective[nodes[i].ID]; ok {
			nodes[i].RoutingRulesetID = rs.ID
			nodes[i].RoutingRulesetName = rs.Name
			nodes[i].RoutingRulesetEnabled = rs.Enabled
		}
	}
}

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
	h.populateRoutingRefs(r.Context(), nodes)
	offlineAfter := h.offlineAfter(r.Context())
	now := time.Now()
	ids := make([]int64, 0, len(nodes))
	for _, n := range nodes {
		ids = append(ids, n.ID)
	}
	health, err := h.healthByNode(r.Context(), ids)
	if err != nil {
		writeErr(w, err)
		return
	}
	items := make([]nodeDTO, 0, len(nodes))
	for _, n := range nodes {
		dto := toNodeDTO(n)
		dto.Health = health[n.ID]
		dto.ServerStatus = effectiveServerStatus(repo.Server{Status: n.ServerStatus, LastSeenAt: n.ServerLastSeenAt}, offlineAfter, now)
		items = append(items, dto)
	}
	writePage(w, items, total, page)
}

type createNodeRequest struct {
	ServerID      int64           `json:"server_id"`
	Address       string          `json:"address"`
	IPv6Enabled   bool            `json:"ipv6_enabled"`
	IPv6Address   string          `json:"ipv6_address"`
	Name          string          `json:"name"`
	Protocol      string          `json:"protocol"`
	Port          int             `json:"port"`
	Rate          *float64        `json:"rate"`
	Tags          *[]string       `json:"tags"`
	Settings      json.RawMessage `json:"settings"`
	CertificateID *int64          `json:"certificate_id"`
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
	req.Address, err = normalizeAndValidateEntryServerOverride(req.Address)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := validateNodeSpec(req.Address, req.Name, req.Protocol, req.Port); err != nil {
		writeErr(w, err)
		return
	}
	req.IPv6Address, err = normalizeAndValidateEntryServerOverride(req.IPv6Address)
	if err != nil {
		writeErr(w, err)
		return
	}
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
	rawSettings, err := h.injectCertificateSettings(r.Context(), req.CertificateID, req.Settings)
	if err != nil {
		writeErr(w, err)
		return
	}
	settingsJSON, secretEnc, err := h.buildNodeSettings(req.Protocol, rawSettings, "", nil)
	if err != nil {
		writeErr(w, err)
		return
	}

	id, err := h.repo.CreateNodeAndBump(r.Context(), repo.NewNode{
		ServerID:         req.ServerID,
		Address:          req.Address,
		IPv6Enabled:      req.IPv6Enabled,
		IPv6Address:      req.IPv6Address,
		Name:             req.Name,
		Protocol:         req.Protocol,
		Port:             req.Port,
		ProtocolSettings: settingsJSON,
		Rate:             rate,
		Tags:             string(tagsJSON),
		SecretEnc:        secretEnc,
	})
	if err != nil {
		if errors.Is(err, repo.ErrHopConflict) {
			writeErr(w, errConflict(err.Error()))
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
	if err := validateNodeRate(rate); err != nil {
		return err
	}
	return validateNodeTags(tags)
}

func validateNodeTags(tags []string) error {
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

// validateNodeRate rejects multipliers that cannot be applied safely: a rate
// this large turns a single batch into an overflow of every byte counter it
// touches.
func validateNodeRate(rate float64) error {
	if !(rate > 0) || math.IsInf(rate, 0) || math.IsNaN(rate) {
		return errValidation("rate must be a positive number")
	}
	if rate > repo.MaxNodeRate {
		return errValidation("rate must be at most " + strconv.FormatFloat(repo.MaxNodeRate, 'g', -1, 64))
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
	withRefs := []repo.Node{n}
	h.populateRoutingRefs(r.Context(), withRefs)
	n = withRefs[0]
	settings := json.RawMessage(n.ProtocolSettings)
	if len(settings) == 0 {
		settings = json.RawMessage("{}")
	}
	httpx.WriteJSON(w, http.StatusOK, nodeDetailDTO{
		nodeDTO:     toNodeDTO(n),
		UserCount:   userCount,
		OnlineUsers: onlineUsers[id],
		Server:      nodeRefDTO{HopBackend: server.HopBackend, HopStatus: h.hopping.get(server.ID), ID: server.ID, Name: server.Name, IP: server.IP, IPv6: server.IPv6, ObservedIP: server.ObservedIP, ObservedIPv6: server.ObservedIPv6},
		Settings:    settings,
	})
}

type updateNodeRequest struct {
	Address       *string         `json:"address"`
	IPv6Enabled   *bool           `json:"ipv6_enabled"`
	IPv6Address   *string         `json:"ipv6_address"`
	Name          *string         `json:"name"`
	Protocol      *string         `json:"protocol"`
	Port          *int            `json:"port"`
	Rate          *float64        `json:"rate"`
	Tags          *[]string       `json:"tags"`
	Settings      json.RawMessage `json:"settings"`
	CertificateID *int64          `json:"certificate_id"`
	Status        *string         `json:"status"`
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
		normalized, err := normalizeAndValidateEntryServerOverride(*req.Address)
		if err != nil {
			writeErr(w, err)
			return
		}
		address = normalized
	}
	if req.IPv6Enabled != nil {
		ipv6Enabled = *req.IPv6Enabled
	}
	if req.IPv6Address != nil {
		normalized, err := normalizeAndValidateEntryServerOverride(*req.IPv6Address)
		if err != nil {
			writeErr(w, err)
			return
		}
		ipv6Address = normalized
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
		// Only what this request submits is checked. A rate stored before
		// the cap existed (a restored backup) must not block unrelated edits
		// such as renaming or disabling the node; the ingest path saturates
		// safely for whatever is already stored.
		if err := validateNodeRate(rate); err != nil {
			writeErr(w, err)
			return
		}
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
	if err := validateNodeTags(tags); err != nil {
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
	rawSettings, err := h.injectCertificateSettings(r.Context(), req.CertificateID, req.Settings)
	if err != nil {
		writeErr(w, err)
		return
	}
	var settingsJSON string
	var secretEnc []byte
	if len(rawSettings) == 0 && protocol == current.Protocol {
		// Metadata-only updates keep the persisted protocol settings and
		// secrets. Protocol fields are still validated, but TLS material may
		// have expired since the node was created.
		settingsJSON, secretEnc, err = h.buildNodeSettingsWithValidation(protocol, nil, currentSettings, currentSecret, true)
		if err != nil {
			writeErr(w, err)
			return
		}
	} else {
		settingsJSON, secretEnc, err = h.buildNodeSettings(protocol, rawSettings, currentSettings, currentSecret)
		if err != nil {
			writeErr(w, err)
			return
		}
	}

	if err := h.repo.UpdateNodeAndBump(r.Context(), id, current.ServerID, address, name, protocol, ipv6Address, ipv6Enabled, port, settingsJSON, secretEnc, rate, string(tagsJSON), req.Status); err != nil {
		if errors.Is(err, repo.ErrHopConflict) {
			writeErr(w, errConflict(err.Error()))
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
	// The routing-exit reference check lives inside the repo's write
	// transaction (ErrChainTargetReferenced): a node referenced as a managed
	// exit must not be deleted while rulesets point at it.
	if err := h.repo.DeleteNodeAndBump(r.Context(), id, n.ServerID); err != nil {
		if errors.Is(err, repo.ErrChainTargetReferenced) {
			writeErr(w, errConflict("node is a routing exit of active rulesets; retarget those rulesets first"))
			return
		}
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{})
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
	copiedSettings := current.ProtocolSettings
	if current.Protocol == repo.ProtocolHysteria2 && copiedSettings != "" {
		// Clear auto-allocated hopping ranges on the disabled copy so enabling
		// it later allocates a fresh non-conflicting block instead of 409ing.
		var fields map[string]json.RawMessage
		if json.Unmarshal([]byte(copiedSettings), &fields) == nil {
			var mode string
			if json.Unmarshal(fields["hop_mode"], &mode) == nil && mode == "auto" {
				delete(fields, "hop_interval")
				if encoded, encErr := json.Marshal(fields); encErr == nil {
					copiedSettings = string(encoded)
				}
			}
		}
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
		if errors.Is(err, repo.ErrHopConflict) {
			writeErr(w, errConflict(err.Error()))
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
	server, err := h.repo.GetServer(r.Context(), node.ServerID)
	if err != nil {
		writeErr(w, err)
		return
	}
	subNode, ok, err := h.renderableSubscriptionNode(node, server.HopBackend)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !ok {
		writeErr(w, errValidation("node is missing required TLS settings and cannot be shared"))
		return
	}
	links, err := subscription.RenderNodeLinks(h.identityKey, subscription.User{ID: u.ID, UUID: u.UUID}, subNode)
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
