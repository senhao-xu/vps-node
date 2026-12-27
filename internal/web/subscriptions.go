package web

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"vps-node/internal/adminauth"
	"vps-node/internal/httpx"
	"vps-node/internal/repo"
	"vps-node/internal/secrets"
	"vps-node/internal/singbox"
	"vps-node/internal/subscription"
)

type subscriptionDTO struct {
	Configured bool    `json:"configured"`
	URL        *string `json:"url"`
}

func (h *Handler) handleSubscriptionGet(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err := h.repo.GetUser(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	s, err := h.repo.GetUserSubscription(r.Context(), id)
	if err == repo.ErrNotFound {
		httpx.WriteJSON(w, http.StatusOK, subscriptionDTO{})
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	value, err := secrets.Decrypt(h.appKey, s.TokenEnc)
	if err != nil {
		writeErr(w, err)
		return
	}
	link, err := h.subscriptionURL(r, string(value))
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, subscriptionDTO{Configured: true, URL: &link})
}

func (h *Handler) handleSubscriptionCreate(w http.ResponseWriter, r *http.Request) {
	h.saveSubscription(w, r, false)
}
func (h *Handler) handleSubscriptionRotate(w http.ResponseWriter, r *http.Request) {
	h.saveSubscription(w, r, true)
}

func (h *Handler) saveSubscription(w http.ResponseWriter, r *http.Request, rotate bool) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err := h.repo.GetUser(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	token, hash, enc, err := h.newSubscriptionCredential()
	if err != nil {
		writeErr(w, err)
		return
	}
	if rotate {
		err = h.repo.RotateUserSubscription(r.Context(), id, hash, enc)
	} else {
		err = h.repo.CreateUserSubscription(r.Context(), id, hash, enc)
	}
	if err == repo.ErrConflict {
		writeErr(w, errConflict("subscription is already configured"))
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	link, err := h.subscriptionURL(r, token)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, subscriptionDTO{Configured: true, URL: &link})
}

func (h *Handler) newSubscriptionCredential() (string, string, []byte, error) {
	token, err := adminauth.NewURLToken(16)
	if err != nil {
		return "", "", nil, err
	}
	enc, err := secrets.Encrypt(h.appKey, []byte(token))
	if err != nil {
		return "", "", nil, err
	}
	return token, adminauth.HashToken(token), enc, nil
}

func (h *Handler) subscriptionURL(r *http.Request, token string) (string, error) {
	settings, err := h.settingsDTO(r.Context())
	if err != nil {
		return "", err
	}
	origins := []string{}
	for _, raw := range strings.Split(settings.SubscribeURLs, ",") {
		if value := strings.TrimSpace(raw); value != "" {
			origins = append(origins, strings.TrimSuffix(value, "/"))
		}
	}
	origin := ""
	if len(origins) > 0 {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(origins))))
		if err != nil {
			return "", err
		}
		origin = origins[n.Int64()]
	} else {
		scheme := "http"
		if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
			scheme = "https"
		}
		origin = scheme + "://" + r.Host
	}
	return origin + "/" + settings.SubscribePath + "/" + url.PathEscape(token), nil
}

func (h *Handler) handlePublicSubscription(w http.ResponseWriter, r *http.Request, token string) {
	ctx := r.Context()
	flag := subscriptionFormat(r)
	if flag == "" {
		writeErr(w, errInvalid("unknown subscription format"))
		return
	}
	tokenHash := adminauth.HashToken(token)

	// Phase 1: snapshot all DB state under Maintenance.RLock, then release the
	// lock before any upstream custom-node HTTP fetch so a backup restore can
	// proceed immediately without waiting on slow external upstreams.
	if !h.repo.Maintenance.TryRLock() {
		writeErr(w, errUnavailable("panel restore in progress"))
		return
	}
	u, err := h.repo.ResolveSubscription(ctx, tokenHash)
	if err != nil {
		h.repo.Maintenance.RUnlock()
		if errors.Is(err, repo.ErrNotFound) {
			writeErr(w, errNotFound("subscription not found"))
			return
		}
		writeErr(w, err)
		return
	}
	access := &subscriptionResponse{ResponseWriter: w, status: http.StatusOK}
	w = access
	defer h.recordSubscription(r, u.ID, tokenHash, flag, access, h.subCache)
	now := time.Now()
	if u.Status != repo.UserStatusActive || (u.StartedAt != nil && u.StartedAt.After(now)) || (u.ExpiresAt != nil && !u.ExpiresAt.After(now)) || (u.TransferEnable > 0 && u.UsedBytes() >= u.TransferEnable) {
		h.repo.Maintenance.RUnlock()
		writeErr(w, errForbidden("subscription is unavailable"))
		return
	}
	name, err := h.repo.GetSettingOr(ctx, settingSubscribeName, "")
	if err != nil {
		h.repo.Maintenance.RUnlock()
		writeErr(w, err)
		return
	}
	// The epoch is read once per request so get and put share one key; a bump
	// landing mid-request invalidates this entry on the next request.
	epoch := repo.ContentEpoch()
	key := subscriptionCacheKey(tokenHash, flag, epoch)
	cache := h.subCache
	entry, ok := cache.get(key)
	var snap subscriptionSnapshot
	if !ok {
		snap, err = h.loadSubscriptionSnapshot(ctx, u.ID, flag)
		if err != nil {
			h.repo.Maintenance.RUnlock()
			writeErr(w, err)
			return
		}
	}
	h.repo.Maintenance.RUnlock()

	if !ok {
		// Phase 2: decrypt, deduplicated upstream fetches (without holding
		// Maintenance.RLock), and pure CPU rendering.
		body, count, err := h.renderSubscriptionFromSnapshot(ctx, u, flag, snap)
		if err != nil {
			writeErr(w, err)
			return
		}
		// Phase 3: commit to subCache only if no restore swapped the cache and
		// the content epoch did not advance while rendering (avoiding dead keys).
		if !h.repo.Maintenance.TryRLock() {
			writeErr(w, errUnavailable("panel restore in progress"))
			return
		}
		if h.subCache != cache {
			h.repo.Maintenance.RUnlock()
			writeErr(w, errUnavailable("panel restore in progress"))
			return
		}
		if repo.ContentEpoch() == epoch {
			entry = cache.putCounted(key, body, count)
		} else {
			entry = subscriptionCacheEntry{nodes: count, body: body, etag: strongETag(body)}
		}
		h.repo.Maintenance.RUnlock()
	}
	// Credential-bearing responses must never be stored by shared proxies/CDNs,
	// while still allowing private client ETag/304 revalidation.
	w.Header().Set("Cache-Control", "private, no-cache")
	// Quota and naming headers are computed fresh on every request, including
	// 304 and cache-hit responses; only the rendered body is cached.
	w.Header().Set("Subscription-Userinfo", subscriptionUserinfo(u))
	if name != "" {
		w.Header().Set("Profile-Title", "base64:"+base64.StdEncoding.EncodeToString([]byte(name)))
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
	}
	w.Header().Set("Content-Type", subscriptionContentType(flag))
	w.Header().Set("ETag", entry.etag)
	if ifNoneMatchMatches(r.Header.Get("If-None-Match"), entry.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(entry.body)))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	access.nodes = entry.nodes
	_, _ = w.Write(entry.body)
}

// subscriptionFormat resolves the requested output format: the explicit flag
// query parameter, or UA negotiation when absent. An empty result means the
// requested format is unknown.
func subscriptionFormat(r *http.Request) string {
	flag := r.URL.Query().Get("flag")
	if flag == "" {
		ua := strings.ToLower(strings.TrimSpace(r.UserAgent()))
		if strings.Contains(ua, "sing-box") ||
			strings.HasPrefix(ua, "sfa/") || strings.HasPrefix(ua, "sfi/") || strings.HasPrefix(ua, "sfm/") {
			return "sing-box"
		}
		if strings.Contains(ua, "clash") || strings.Contains(ua, "mihomo") || strings.Contains(ua, "flclash") || strings.Contains(ua, "nekobox") {
			return "clash-meta"
		}
		return "general"
	}
	if flag != "general" && flag != "clash-meta" && flag != "sing-box" {
		return ""
	}
	return flag
}

func subscriptionContentType(flag string) string {
	switch flag {
	case "clash-meta":
		return "text/yaml; charset=utf-8"
	case "sing-box":
		return "application/json; charset=utf-8"
	default:
		return "text/plain; charset=utf-8"
	}
}

type subscriptionSnapshot struct {
	identityKey       []byte
	nodes             []repo.SubscriptionNode
	customNodes       []repo.CustomNode
	whitelists        map[int64]map[string]struct{}
	overridesBySource map[int64]map[string]repo.CustomNodeEntryOverride
	clashTemplate     string
	singBoxTemplate   string
}

func (h *Handler) loadSubscriptionSnapshot(ctx context.Context, userID int64, flag string) (subscriptionSnapshot, error) {
	repoNodes, err := h.repo.ListSubscriptionNodes(ctx, userID)
	if err != nil {
		return subscriptionSnapshot{}, err
	}
	customNodes, err := h.repo.ListActiveCustomNodesByUser(ctx, userID)
	if err != nil {
		return subscriptionSnapshot{}, err
	}
	var whitelists map[int64]map[string]struct{}
	var overridesBySource map[int64]map[string]repo.CustomNodeEntryOverride
	if len(customNodes) > 0 {
		whitelists, err = h.repo.ListEffectiveCustomNodeEntryKeysByUser(ctx, userID)
		if err != nil {
			return subscriptionSnapshot{}, err
		}
		customNodeIDs := make([]int64, 0, len(customNodes))
		for _, cn := range customNodes {
			customNodeIDs = append(customNodeIDs, cn.ID)
		}
		overridesBySource, err = h.repo.ListCustomNodeEntryOverridesByIDs(ctx, customNodeIDs)
		if err != nil {
			return subscriptionSnapshot{}, err
		}
	}
	clashTemplate := ""
	singBoxTemplate := ""
	switch flag {
	case "clash-meta":
		clashTemplate, err = h.repo.GetSettingOr(ctx, settingClashTemplate, subscription.DefaultClashMetaTemplate)
		if err != nil {
			return subscriptionSnapshot{}, err
		}
	case "sing-box":
		singBoxTemplate, err = h.repo.GetSettingOr(ctx, settingSingBoxTemplate, subscription.DefaultSingBoxTemplate)
		if err != nil {
			return subscriptionSnapshot{}, err
		}
	}
	return subscriptionSnapshot{
		identityKey:       h.identityKey,
		nodes:             repoNodes,
		customNodes:       customNodes,
		whitelists:        whitelists,
		overridesBySource: overridesBySource,
		clashTemplate:     clashTemplate,
		singBoxTemplate:   singBoxTemplate,
	}, nil
}

// renderSubscriptionFromSnapshot performs the full subscription render using a
// previously loaded DB snapshot without holding Maintenance.RLock across
// upstream custom-node fetches.
func (h *Handler) renderSubscriptionFromSnapshot(ctx context.Context, u repo.User, flag string, snap subscriptionSnapshot) ([]byte, int, error) {
	nodes := make([]subscription.Node, 0, len(snap.nodes))
	for _, n := range snap.nodes {
		subNode, ok, err := h.renderableSubscriptionNode(n.Node, n.HopBackend)
		if err != nil {
			return nil, 0, err
		}
		if !ok {
			continue
		}
		nodes = append(nodes, subNode)
	}
	customSources := h.buildCustomSources(ctx, snap)
	skipNode := func(n subscription.Node, err error) {
		h.logger.Warn("skipping unrenderable node in subscription", "user_id", u.ID, "node_id", n.ID, "error", err)
	}
	skipCustom := func(sourceID int64, item string, err error) {
		h.logger.Warn("skipping unrenderable custom node entry in subscription", "user_id", u.ID, "custom_node_id", sourceID, "error", err)
	}
	user := subscription.User{ID: u.ID, UUID: u.UUID}
	switch flag {
	case "general":
		body, count := subscription.RenderGeneralLinksCounted(snap.identityKey, user, nodes, customSources, skipNode, skipCustom)
		return []byte(body), count, nil
	case "sing-box":
		return subscription.RenderSingBoxFilteredCounted(snap.identityKey, user, snap.singBoxTemplate, nodes, customSources, skipNode, skipCustom)
	default:
		return subscription.RenderClashFilteredCounted(snap.identityKey, user, snap.clashTemplate, nodes, customSources, skipNode, skipCustom)
	}
}

// renderableSubscriptionNode converts a stored node into the subscription
// renderer's input, decrypting its secret material. ok is false when a TLS
// protocol is missing its server name or a complete
// certificate/private-key pair, matching the renderer's skip rule.
func (h *Handler) renderableSubscriptionNode(n repo.Node, backend string) (subscription.Node, bool, error) {
	settings, secret := map[string]any{}, map[string]any{}
	if err := json.Unmarshal([]byte(n.ProtocolSettings), &settings); err != nil {
		return subscription.Node{}, false, err
	}
	if len(n.SecretEnc) > 0 {
		plain, err := secrets.Decrypt(h.appKey, n.SecretEnc)
		if err != nil {
			return subscription.Node{}, false, err
		}
		if err := json.Unmarshal(plain, &secret); err != nil {
			return subscription.Node{}, false, err
		}
	}
	tlsSettings := singbox.StreamTLS(n.Protocol, settings)
	sni, _ := tlsSettings["server_name"].(string)
	needsTLS := n.Protocol == repo.ProtocolHysteria2 ||
		n.Protocol == repo.ProtocolAnyTLS ||
		n.Protocol == repo.ProtocolTrojan ||
		n.Protocol == repo.ProtocolNaive ||
		(n.Protocol == repo.ProtocolVMess && tlsSettings != nil) ||
		(n.Protocol == repo.ProtocolVLESS && singbox.VLESSMode(settings) == singbox.VLESSTLS)
	if needsTLS && (sni == "" || secret["certificate"] == nil || secret["private_key"] == nil) {
		return subscription.Node{}, false, nil
	}
	node := subscription.Node{ID: n.ID, Name: n.Name, Protocol: n.Protocol, Address: n.Address, Port: n.Port, Settings: settings, Secret: secret}
	if n.IPv6Enabled {
		node.IPv6Address = n.IPv6Address
	}
	if n.Protocol == repo.ProtocolHysteria2 && backend != "manual" {
		if rule, ok := managedHop(n.ID, n.Port, settings); ok {
			ipv4, ipv6 := h.hopping.ready(n.ServerID, backend, rule)
			// A hostname carries no address family, so both families must be
			// confirmed before its link advertises hopping. An IP literal
			// follows its own family. An explicit ipv6_address is always the
			// IPv6 target per the API contract.
			primary := ipv4 && ipv6
			if ip := net.ParseIP(n.Address); ip != nil {
				primary = ipv4
				if ip.To4() == nil {
					primary = ipv6
				}
			}
			if n.IPv6Enabled && primary != ipv6 {
				node.IPv6Settings = maps.Clone(settings)
				if !ipv6 {
					delete(node.IPv6Settings, "hop_interval")
				}
			}
			if !primary {
				delete(settings, "hop_interval")
			}
		}
	}
	return node, true, nil
}

func subscriptionUserinfo(u repo.User) string {
	value := fmt.Sprintf("upload=%d; download=%d; total=%d", u.U, u.D, u.TransferEnable)
	if u.ExpiresAt != nil {
		value += fmt.Sprintf("; expire=%d", u.ExpiresAt.Unix())
	}
	return value
}

type customFetchKey struct {
	id                 int64
	upstreamURL        string
	userAgent          string
	insecureSkipVerify bool
}

type customFetchCall struct {
	done   chan struct{}
	result subscription.FetchResult
	err    error
}

// customFetchGroup deduplicates concurrent upstream fetches sharing identical
// fetch parameters so simultaneous public subscription requests cannot amplify
// load, without coalescing across URL edits or backup restores.
type customFetchGroup struct {
	mu    sync.Mutex
	calls map[customFetchKey]*customFetchCall
}

func (g *customFetchGroup) reset() {
	g.mu.Lock()
	g.calls = make(map[customFetchKey]*customFetchCall)
	g.mu.Unlock()
}

func (g *customFetchGroup) do(ctx context.Context, key customFetchKey, fn func(context.Context) (subscription.FetchResult, error)) (subscription.FetchResult, error) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[customFetchKey]*customFetchCall)
	}
	if call, ok := g.calls[key]; ok {
		g.mu.Unlock()
		select {
		case <-call.done:
			return call.result, call.err
		case <-ctx.Done():
			return subscription.FetchResult{}, ctx.Err()
		}
	}
	call := &customFetchCall{done: make(chan struct{})}
	g.calls[key] = call
	g.mu.Unlock()

	go func() {
		// Use a detached timeout so one cancelled client does not abort the
		// shared upstream request for other concurrent subscribers.
		fetchCtx, cancel := context.WithTimeout(context.Background(), subscription.FetchTimeout)
		defer cancel()
		call.result, call.err = fn(fetchCtx)
		g.mu.Lock()
		if g.calls[key] == call {
			delete(g.calls, key)
		}
		g.mu.Unlock()
		close(call.done)
	}()

	select {
	case <-call.done:
		return call.result, call.err
	case <-ctx.Done():
		return subscription.FetchResult{}, ctx.Err()
	}
}

func (h *Handler) buildCustomSources(ctx context.Context, snap subscriptionSnapshot) []subscription.CustomSource {
	if len(snap.customNodes) == 0 {
		return nil
	}
	sources := make([]subscription.CustomSource, 0, len(snap.customNodes))
	for _, cn := range snap.customNodes {
		plain, err := secrets.Decrypt(h.appKey, cn.ContentEnc)
		if err != nil {
			h.logger.Warn("skipping custom node with undecryptable content", "custom_node_id", cn.ID, "error", err)
			continue
		}
		source := subscription.CustomSource{ID: cn.ID, Name: cn.Name}
		switch cn.SourceType {
		case repo.CustomNodeSourceLinks:
			source.Links = subscription.SplitLinkLines(string(plain))
		case repo.CustomNodeSourceSubscription:
			content := h.fetchCustomNodeContentUnlocked(ctx, cn, strings.TrimSpace(string(plain)))
			if content == "" {
				continue
			}
			source.Links, source.Proxies = subscription.NormalizeFetchedContent(content)
		default:
			continue
		}
		source.Links, source.Proxies = subscription.SelectEntries(
			snap.identityKey, source.Links, source.Proxies, snap.whitelists[cn.ID], toSubscriptionEntryOverrides(snap.overridesBySource[cn.ID]),
		)
		if len(source.Links) == 0 && len(source.Proxies) == 0 {
			continue
		}
		sources = append(sources, source)
	}
	return sources
}

// fetchCustomNodeContent returns fresh upstream content when the cache is
// stale (caller already holds Maintenance.RLock).
func (h *Handler) fetchCustomNodeContent(ctx context.Context, cn repo.CustomNode, upstreamURL string) string {
	return h.fetchCustomNodeContentWithLock(ctx, cn, upstreamURL, true)
}

// fetchCustomNodeContentUnlocked performs the same deduplicated upstream fetch
// when the caller does not hold Maintenance.RLock, acquiring it only for the
// brief cache-write transaction.
func (h *Handler) fetchCustomNodeContentUnlocked(ctx context.Context, cn repo.CustomNode, upstreamURL string) string {
	return h.fetchCustomNodeContentWithLock(ctx, cn, upstreamURL, false)
}

func (h *Handler) fetchCustomNodeContentWithLock(ctx context.Context, cn repo.CustomNode, upstreamURL string, lockHeld bool) string {
	ttl := subscription.CacheTTL
	if cn.AutoRefreshEnabled && cn.AutoRefreshIntervalMinutes >= repo.MinCustomNodeAutoRefreshMinutes {
		ttl = time.Duration(cn.AutoRefreshIntervalMinutes) * time.Minute
	}
	if cn.CachedContent != "" && time.Since(cn.FetchedAt) < ttl {
		return cn.CachedContent
	}
	fetchKey := customFetchKey{
		id:                 cn.ID,
		upstreamURL:        upstreamURL,
		userAgent:          cn.UserAgent,
		insecureSkipVerify: cn.InsecureSkipVerify,
	}
	fetched, err := h.customFetch.do(ctx, fetchKey, func(fetchCtx context.Context) (subscription.FetchResult, error) {
		return subscription.FetchSubscriptionWithMeta(fetchCtx, upstreamURL, cn.UserAgent, cn.InsecureSkipVerify)
	})
	if err != nil {
		h.logger.Warn("custom node subscription fetch failed", "custom_node_id", cn.ID, "error", err)
		return cn.CachedContent
	}
	userinfo := ""
	if fetched.Userinfo != nil {
		userinfo = fetched.Userinfo.Format()
	}
	if !lockHeld {
		if !h.repo.Maintenance.TryRLock() {
			return fetched.Content
		}
		defer h.repo.Maintenance.RUnlock()
	}
	// The optimistic transactional write keeps lazy, manual, and background
	// refreshes consistent: exactly one of them wins the cache write and the
	// chained-server revision bump, so a slow in-flight render can never
	// swallow the background refresher's bump or clobber a fresher cache or a
	// concurrent admin edit. Losing the race is not an error.
	if err := h.repo.UpdateCustomNodeCacheAndBump(ctx, cn.ID, cn, fetched.Content, userinfo, time.Now().Unix()); err != nil && !errors.Is(err, repo.ErrStaleCustomNodeCache) {
		h.logger.Warn("custom node cache write failed", "custom_node_id", cn.ID, "error", err)
	}
	return fetched.Content
}
