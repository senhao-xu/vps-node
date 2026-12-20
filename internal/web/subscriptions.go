package web

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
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
	tokenHash := adminauth.HashToken(token)
	u, err := h.repo.ResolveSubscription(r.Context(), tokenHash)
	if err != nil {
		writeErr(w, errNotFound("subscription not found"))
		return
	}
	now := time.Now()
	if u.Status != repo.UserStatusActive || (u.StartedAt != nil && u.StartedAt.After(now)) || (u.ExpiresAt != nil && !u.ExpiresAt.After(now)) || (u.TransferEnable > 0 && u.UsedBytes() >= u.TransferEnable) {
		writeErr(w, errForbidden("subscription is unavailable"))
		return
	}
	flag := subscriptionFormat(r)
	if flag == "" {
		writeErr(w, errInvalid("unknown subscription format"))
		return
	}
	// Quota and naming headers are computed fresh on every request, including
	// 304 and cache-hit responses; only the rendered body is cached.
	w.Header().Set("Subscription-Userinfo", subscriptionUserinfo(u))
	name, err := h.repo.GetSettingOr(r.Context(), settingSubscribeName, "")
	if err != nil {
		writeErr(w, err)
		return
	}
	if name != "" {
		w.Header().Set("Profile-Title", "base64:"+base64.StdEncoding.EncodeToString([]byte(name)))
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
	}
	// The epoch is read once per request so get and put share one key; a bump
	// landing mid-request invalidates this entry on the next request.
	key := subscriptionCacheKey(tokenHash, flag, repo.ContentEpoch())
	entry, ok := h.subCache.get(key)
	if !ok {
		body, err := h.renderSubscriptionBody(r.Context(), u, flag)
		if err != nil {
			writeErr(w, err)
			return
		}
		entry = h.subCache.put(key, body)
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
	_, _ = w.Write(entry.body)
}

// subscriptionFormat resolves the requested output format: the explicit flag
// query parameter, or UA negotiation when absent. An empty result means the
// requested format is unknown.
func subscriptionFormat(r *http.Request) string {
	flag := r.URL.Query().Get("flag")
	if flag == "" {
		ua := strings.ToLower(r.UserAgent())
		if strings.Contains(ua, "clash") || strings.Contains(ua, "mihomo") || strings.Contains(ua, "flclash") || strings.Contains(ua, "nekobox") {
			return "clash-meta"
		}
		return "general"
	}
	if flag != "general" && flag != "clash-meta" {
		return ""
	}
	return flag
}

func subscriptionContentType(flag string) string {
	if flag == "clash-meta" {
		return "text/yaml; charset=utf-8"
	}
	return "text/plain; charset=utf-8"
}

// renderSubscriptionBody performs the full subscription render: authorized
// nodes, custom sources, then the format-specific renderer. Unrenderable
// nodes and custom entries are skipped with a warning; a returned error must
// fail the response instead of reaching the cache.
func (h *Handler) renderSubscriptionBody(ctx context.Context, u repo.User, flag string) ([]byte, error) {
	repoNodes, err := h.repo.ListSubscriptionNodes(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	nodes := make([]subscription.Node, 0, len(repoNodes))
	for _, n := range repoNodes {
		subNode, ok, err := h.renderableSubscriptionNode(n.Node)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		nodes = append(nodes, subNode)
	}
	customSources, err := h.customSourcesForUser(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	skipNode := func(n subscription.Node, err error) {
		h.logger.Warn("skipping unrenderable node in subscription", "user_id", u.ID, "node_id", n.ID, "error", err)
	}
	skipCustom := func(sourceID int64, item string, err error) {
		h.logger.Warn("skipping unrenderable custom node entry in subscription", "user_id", u.ID, "custom_node_id", sourceID, "error", err)
	}
	user := subscription.User{ID: u.ID, UUID: u.UUID}
	if flag == "general" {
		return []byte(subscription.RenderGeneralLinksMerged(h.identityKey, user, nodes, customSources, skipNode, skipCustom)), nil
	}
	template, err := h.repo.GetSettingOr(ctx, settingClashTemplate, subscription.DefaultClashMetaTemplate)
	if err != nil {
		return nil, err
	}
	return subscription.RenderClashFilteredMerged(h.identityKey, user, template, nodes, customSources, skipNode, skipCustom)
}

// renderableSubscriptionNode converts a stored node into the subscription
// renderer's input, decrypting its secret material. ok is false when a TLS
// protocol is missing its server name or a complete
// certificate/private-key pair, matching the renderer's skip rule.
func (h *Handler) renderableSubscriptionNode(n repo.Node) (subscription.Node, bool, error) {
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
	ipv6Address := ""
	if n.IPv6Enabled {
		ipv6Address = n.IPv6Address
	}
	return subscription.Node{ID: n.ID, Name: n.Name, Protocol: n.Protocol, Address: n.Address, IPv6Address: ipv6Address, Port: n.Port, Settings: settings, Secret: secret}, true, nil
}

func subscriptionUserinfo(u repo.User) string {
	value := fmt.Sprintf("upload=%d; download=%d; total=%d", u.U, u.D, u.TransferEnable)
	if u.ExpiresAt != nil {
		value += fmt.Sprintf("; expire=%d", u.ExpiresAt.Unix())
	}
	return value
}

// customSourcesForUser resolves the active custom nodes authorized for the
// user into renderable sources. links-type content is decrypted and split
// into lines; subscription-type content is fetched upstream with a short TTL
// cache (stale cache is served when the fetch fails, and the source is
// skipped when no cache exists).
func (h *Handler) customSourcesForUser(ctx context.Context, userID int64) ([]subscription.CustomSource, error) {
	customNodes, err := h.repo.ListActiveCustomNodesByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(customNodes) == 0 {
		return nil, nil
	}
	whitelists, err := h.repo.ListEffectiveCustomNodeEntryKeysByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	customNodeIDs := make([]int64, 0, len(customNodes))
	for _, cn := range customNodes {
		customNodeIDs = append(customNodeIDs, cn.ID)
	}
	overridesBySource, err := h.repo.ListCustomNodeEntryOverridesByIDs(ctx, customNodeIDs)
	if err != nil {
		return nil, err
	}
	sources := make([]subscription.CustomSource, 0, len(customNodes))
	for _, cn := range customNodes {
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
			content := h.fetchCustomNodeContent(ctx, cn, strings.TrimSpace(string(plain)))
			if content == "" {
				continue
			}
			source.Links, source.Proxies = subscription.NormalizeFetchedContent(content)
		default:
			continue
		}
		// A non-empty whitelist keeps only the authorized entries; the empty
		// case leaves both slices untouched so the output stays byte-identical
		// to the pre-whitelist behavior.
		if keySet := whitelists[cn.ID]; len(keySet) > 0 {
			allowed := make(map[string]bool, len(keySet))
			for key := range keySet {
				allowed[key] = true
			}
			source.Links = filterAllowedLinks(h.identityKey, source.Links, allowed)
			source.Proxies = filterAllowedProxies(h.identityKey, source.Proxies, allowed)
		}
		source.Links, source.Proxies = subscription.ApplyEntryOverrides(
			h.identityKey, source.Links, source.Proxies, toSubscriptionEntryOverrides(overridesBySource[cn.ID]),
		)
		if len(source.Links) == 0 && len(source.Proxies) == 0 {
			continue
		}
		sources = append(sources, source)
	}
	return sources, nil
}

// filterAllowedLinks drops share links whose stable entry key is not in the
// whitelist. Links that cannot be parsed have no key and are dropped (they can
// never be authorized individually).
func filterAllowedLinks(appKey []byte, links []string, allowed map[string]bool) []string {
	filtered := make([]string, 0, len(links))
	for _, link := range links {
		if key, ok := subscription.LinkEntryKey(appKey, link); ok && allowed[key] {
			filtered = append(filtered, link)
		}
	}
	return filtered
}

// filterAllowedProxies drops upstream Clash proxies whose stable entry key is
// not in the whitelist.
func filterAllowedProxies(appKey []byte, proxies []map[string]any, allowed map[string]bool) []map[string]any {
	filtered := make([]map[string]any, 0, len(proxies))
	for _, proxy := range proxies {
		if key, err := subscription.EntryKey(appKey, proxy); err == nil && allowed[key] {
			filtered = append(filtered, proxy)
		}
	}
	return filtered
}

// fetchCustomNodeContent returns fresh upstream content when the cache is
// stale, falling back to the cached content when the fetch fails. When
// auto-refresh is enabled, the cache freshness window aligns with the
// configured auto-refresh interval; otherwise it keeps the default 5-minute
// CacheTTL. An empty result means the source must be skipped for this render.
func (h *Handler) fetchCustomNodeContent(ctx context.Context, cn repo.CustomNode, upstreamURL string) string {
	ttl := subscription.CacheTTL
	if cn.AutoRefreshEnabled && cn.AutoRefreshIntervalMinutes >= repo.MinCustomNodeAutoRefreshMinutes {
		ttl = time.Duration(cn.AutoRefreshIntervalMinutes) * time.Minute
	}
	if cn.CachedContent != "" && time.Since(cn.FetchedAt) < ttl {
		return cn.CachedContent
	}
	fetched, err := subscription.FetchSubscriptionWithMeta(ctx, upstreamURL, cn.UserAgent, cn.InsecureSkipVerify)
	if err != nil {
		h.logger.Warn("custom node subscription fetch failed", "custom_node_id", cn.ID, "error", err)
		return cn.CachedContent
	}
	userinfo := ""
	if fetched.Userinfo != nil {
		userinfo = fetched.Userinfo.Format()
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
