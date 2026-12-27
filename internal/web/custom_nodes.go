package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"vps-node/internal/httpx"
	"vps-node/internal/repo"
	"vps-node/internal/secrets"
	"vps-node/internal/subscription"
)

type customNodeTrafficDTO struct {
	UploadBytes   int64   `json:"upload_bytes"`
	DownloadBytes int64   `json:"download_bytes"`
	UsedBytes     int64   `json:"used_bytes"`
	TotalBytes    int64   `json:"total_bytes"`
	ExpiresAt     *string `json:"expires_at"`
}

func toCustomNodeTrafficDTO(sourceType, cachedUserinfo string) *customNodeTrafficDTO {
	if sourceType != repo.CustomNodeSourceSubscription || cachedUserinfo == "" {
		return nil
	}
	u, ok := subscription.ParseUserinfo(cachedUserinfo)
	if !ok || u == nil {
		return nil
	}
	var expiresAt *string
	if u.Expire != nil {
		t := time.Unix(*u.Expire, 0).UTC()
		expiresAt = rfc3339Ptr(&t)
	}
	return &customNodeTrafficDTO{
		UploadBytes:   u.Upload,
		DownloadBytes: u.Download,
		UsedBytes:     u.UsedBytes(),
		TotalBytes:    u.Total,
		ExpiresAt:     expiresAt,
	}
}

type customNodeDTO struct {
	ID                         int64                 `json:"id"`
	Name                       string                `json:"name"`
	SourceType                 string                `json:"source_type"`
	UserAgent                  string                `json:"user_agent"`
	InsecureSkipVerify         bool                  `json:"insecure_skip_verify"`
	AutoRefreshEnabled         bool                  `json:"auto_refresh_enabled"`
	AutoRefreshIntervalMinutes int                   `json:"auto_refresh_interval_minutes"`
	Status                     string                `json:"status"`
	HasCache                   bool                  `json:"has_cache"`
	FetchedAt                  *string               `json:"fetched_at"`
	Traffic                    *customNodeTrafficDTO `json:"traffic"`
	CreatedAt                  string                `json:"created_at"`
	UpdatedAt                  string                `json:"updated_at"`
}

// customNodeResultDTO is the create/update response: the DTO plus non-fatal
// parse warnings for links-type content.
type customNodeResultDTO struct {
	customNodeDTO
	Warnings []string `json:"warnings,omitempty"`
}

func toCustomNodeDTO(n repo.CustomNode) customNodeDTO {
	var fetchedAt *string
	if !n.FetchedAt.IsZero() {
		fetchedAt = rfc3339Ptr(&n.FetchedAt)
	}
	hasCache := n.SourceType == repo.CustomNodeSourceSubscription && n.CachedContent != ""
	var traffic *customNodeTrafficDTO
	if hasCache {
		traffic = toCustomNodeTrafficDTO(n.SourceType, n.CachedUserinfo)
	}
	return customNodeDTO{
		ID:                         n.ID,
		Name:                       n.Name,
		SourceType:                 n.SourceType,
		UserAgent:                  n.UserAgent,
		InsecureSkipVerify:         n.InsecureSkipVerify,
		AutoRefreshEnabled:         n.AutoRefreshEnabled,
		AutoRefreshIntervalMinutes: n.AutoRefreshIntervalMinutes,
		Status:                     n.Status,
		HasCache:                   hasCache,
		FetchedAt:                  fetchedAt,
		Traffic:                    traffic,
		CreatedAt:                  rfc3339(n.CreatedAt),
		UpdatedAt:                  rfc3339(n.UpdatedAt),
	}
}

func toCustomNodeDTOs(nodes []repo.CustomNode) []customNodeDTO {
	out := make([]customNodeDTO, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, toCustomNodeDTO(n))
	}
	return out
}

type customNodeEntryDTO struct {
	Key            string `json:"key"`
	Name           string `json:"name"`
	OriginalName   string `json:"original_name"`
	Type           string `json:"type"`
	Server         string `json:"server"`
	OriginalServer string `json:"original_server"`
	Port           int    `json:"port"`
	// ChainSupported includes the entry's transport and TLS options.
	ChainSupported bool `json:"chain_supported"`
	HasOverride    bool `json:"has_override"`
}

// customNodeEntriesResponse is the parsed digest of a custom node's stored
// content. It never carries secrets or the raw upstream payload.
type customNodeEntriesResponse struct {
	SourceType string                `json:"source_type"`
	HasCache   bool                  `json:"has_cache"`
	FetchedAt  *string               `json:"fetched_at"`
	Traffic    *customNodeTrafficDTO `json:"traffic"`
	Entries    []customNodeEntryDTO  `json:"entries"`
	Skipped    []string              `json:"skipped,omitempty"`
}

func buildCustomNodeEntryDTO(s subscription.EntrySummary, ov repo.CustomNodeEntryOverride) customNodeEntryDTO {
	name := s.Name
	if ov.NameOverride != "" {
		name = ov.NameOverride
	}
	server := s.Server
	if ov.ServerOverride != "" {
		server = ov.ServerOverride
	}
	return customNodeEntryDTO{
		Key:            s.Key,
		Name:           name,
		OriginalName:   s.Name,
		Type:           s.Type,
		Server:         server,
		OriginalServer: s.Server,
		Port:           s.Port,
		ChainSupported: s.ChainSupported,
		HasOverride:    ov.NameOverride != "" || ov.ServerOverride != "",
	}
}

func toCustomNodeEntryDTOs(summaries []subscription.EntrySummary, overrides map[string]repo.CustomNodeEntryOverride) []customNodeEntryDTO {
	out := make([]customNodeEntryDTO, 0, len(summaries))
	for _, s := range summaries {
		out = append(out, buildCustomNodeEntryDTO(s, overrides[s.Key]))
	}
	return out
}

func toSubscriptionEntryOverrides(src map[string]repo.CustomNodeEntryOverride) map[string]subscription.EntryOverride {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]subscription.EntryOverride, len(src))
	for key, ov := range src {
		if ov.NameOverride == "" && ov.ServerOverride == "" {
			continue
		}
		out[key] = subscription.EntryOverride{Name: ov.NameOverride, Server: ov.ServerOverride}
	}
	return out
}

// customNodeSourceContent decodes the content already stored for a custom node
// source without any network IO: links live in the encrypted column and
// subscription sources are read from the fetch cache only (an empty cache
// yields no content).
func (h *Handler) customNodeSourceContent(cn repo.CustomNode) (links []string, proxies []map[string]any, err error) {
	switch cn.SourceType {
	case repo.CustomNodeSourceLinks:
		plain, err := secrets.Decrypt(h.appKey, cn.ContentEnc)
		if err != nil {
			return nil, nil, err
		}
		return subscription.SplitLinkLines(string(plain)), nil, nil
	case repo.CustomNodeSourceSubscription:
		if cn.CachedContent == "" {
			return nil, nil, nil
		}
		links, proxies = subscription.NormalizeFetchedContent(cn.CachedContent)
		return links, proxies, nil
	default:
		return nil, nil, nil
	}
}

// resolveCustomNodeEntries parses a source's stored content into entries with
// their stable original keys and applies any admin name/server overrides to the
// returned proxy maps.
func (h *Handler) resolveCustomNodeEntries(cn repo.CustomNode, overrides map[string]repo.CustomNodeEntryOverride) ([]subscription.ResolvedEntry, error) {
	links, proxies, err := h.customNodeSourceContent(cn)
	if err != nil {
		return nil, err
	}
	resolved, err := subscription.ResolveEntries(h.identityKey, links, proxies)
	if err != nil {
		return nil, err
	}
	if len(overrides) == 0 {
		return resolved, nil
	}
	for i, entry := range resolved {
		ov, ok := overrides[entry.Key]
		if !ok || (ov.NameOverride == "" && ov.ServerOverride == "") {
			continue
		}
		subOv := subscription.EntryOverride{Name: ov.NameOverride, Server: ov.ServerOverride}
		resolved[i].Proxy = subscription.CloneProxyWithOverride(entry.Proxy, subOv)
		if ov.NameOverride != "" {
			resolved[i].Name = ov.NameOverride
		}
	}
	return resolved, nil
}

// customNodeEntries parses a custom node's own stored content into display
// entries with per-entry overrides applied. It performs no network IO:
// subscription sources are read from the fetch cache only, and a cache miss
// yields an empty list.
func (h *Handler) customNodeEntries(ctx context.Context, cn repo.CustomNode) (customNodeEntriesResponse, error) {
	hasCache := cn.SourceType == repo.CustomNodeSourceSubscription && cn.CachedContent != ""
	resp := customNodeEntriesResponse{
		SourceType: cn.SourceType,
		HasCache:   hasCache,
		Entries:    []customNodeEntryDTO{},
	}
	if hasCache {
		if !cn.FetchedAt.IsZero() {
			resp.FetchedAt = rfc3339Ptr(&cn.FetchedAt)
		}
		resp.Traffic = toCustomNodeTrafficDTO(cn.SourceType, cn.CachedUserinfo)
	}
	links, proxies, err := h.customNodeSourceContent(cn)
	if err != nil {
		return customNodeEntriesResponse{}, err
	}
	overrides, err := h.repo.ListCustomNodeEntryOverrides(ctx, cn.ID)
	if err != nil {
		return customNodeEntriesResponse{}, err
	}
	entries, skipped := subscription.SummarizeEntries(h.identityKey, links, proxies)
	resp.Entries = toCustomNodeEntryDTOs(entries, overrides)
	resp.Skipped = skipped
	return resp, nil
}

func (h *Handler) handleCustomNodeNodesGet(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	cn, err := h.repo.GetCustomNode(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	resp, err := h.customNodeEntries(r.Context(), cn)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

type customNodeEntryOverrideRequest struct {
	Name   string `json:"name"`
	Server string `json:"server"`
}

func validateEntryNameOverride(name string) error {
	if utf8.RuneCountInString(name) > 128 {
		return errValidation("name must be at most 128 characters")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return errValidation("name must not contain control characters")
		}
	}
	return nil
}

// maxHostnameLength is the longest presentation-format DNS name (RFC 1035:
// 255 wire octets minus the root label byte).
const maxHostnameLength = 253

// normalizeAndValidateEntryServerOverride accepts a strict whitelist: a
// bracketed IPv6 literal (normalized to the bare address), a bare IPv4/IPv6
// address (no zone), or a strict DNS hostname (RFC 1035 labels). Everything
// else — scheme, port, path, whitespace, control characters, zones, embedded
// brackets/quotes/angle brackets/percent — is rejected.
func normalizeAndValidateEntryServerOverride(raw string) (string, error) {
	server := strings.TrimSpace(raw)
	if server == "" {
		return "", nil
	}
	if strings.HasPrefix(server, "[") || strings.HasSuffix(server, "]") {
		if !(strings.HasPrefix(server, "[") && strings.HasSuffix(server, "]")) {
			return "", errValidation("bracketed server must be a valid IPv6 address")
		}
		inner := server[1 : len(server)-1]
		addr, err := netip.ParseAddr(inner)
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return "", errValidation("bracketed server must be a valid IPv6 address")
		}
		return addr.Unmap().String(), nil
	}
	if addr, err := netip.ParseAddr(server); err == nil {
		if addr.Zone() != "" {
			return "", errValidation("server must not carry an IPv6 zone identifier")
		}
		// Canonicalize (IPv4-mapped IPv6 collapses to its IPv4 form).
		return addr.Unmap().String(), nil
	}
	if err := validateDNSHostname(server); err != nil {
		return "", err
	}
	return server, nil
}

// validateDNSHostname enforces the strict hostname whitelist: total length
// ≤ 253 ASCII characters, dot-separated labels of 1–63 characters from
// [A-Za-z0-9-] with no leading/trailing hyphen, and no embedded brackets,
// percent, quotes, angle brackets, Unicode whitespace, or control characters.
func validateDNSHostname(host string) error {
	if host == "" {
		return errValidation("server must be a valid IP address or hostname")
	}
	if len(host) > maxHostnameLength {
		return errValidation("server hostname must be at most 253 characters")
	}
	for _, r := range host {
		if r <= 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return errValidation("server must be a hostname without whitespace or control characters")
		}
		switch r {
		case '[', ']', '%', '"', '<', '>':
			return errValidation("server must be a valid IP address or hostname")
		}
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) < 1 || len(label) > 63 {
			return errValidation("server hostname labels must be 1-63 characters")
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return errValidation("server hostname labels must not start or end with a hyphen")
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-') {
				return errValidation("server must be a valid IP address or hostname")
			}
		}
	}
	return nil
}

func (h *Handler) customEntrySummary(cn repo.CustomNode, key string) (subscription.EntrySummary, error) {
	links, proxies, err := h.customNodeSourceContent(cn)
	if err != nil {
		return subscription.EntrySummary{}, err
	}
	summaries, _ := subscription.SummarizeEntries(h.identityKey, links, proxies)
	for _, entry := range summaries {
		if entry.Key == key {
			return entry, nil
		}
	}
	return subscription.EntrySummary{}, repo.ErrNotFound
}

func (h *Handler) handleCustomNodeEntryOverridePut(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	key := r.PathValue("key")
	if !isEntryKey(key) {
		writeErr(w, errValidation("entry key must be a 64-character lowercase hexadecimal string"))
		return
	}
	cn, err := h.repo.GetCustomNode(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req customNodeEntryOverrideRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	name := strings.TrimSpace(req.Name)
	if err := validateEntryNameOverride(name); err != nil {
		writeErr(w, err)
		return
	}
	server, err := normalizeAndValidateEntryServerOverride(req.Server)
	if err != nil {
		writeErr(w, err)
		return
	}
	target, err := h.customEntrySummary(cn, key)
	if errors.Is(err, repo.ErrNotFound) {
		writeErr(w, errNotFound("custom node entry not found"))
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}

	nameOverride := name
	if nameOverride == target.Name {
		nameOverride = ""
	}
	serverOverride := server
	if serverOverride == target.Server {
		serverOverride = ""
	}
	// Write + chained-server revision bump share one transaction; a parent
	// custom node deleted concurrently maps to 404 not_found, never 500.
	if err := h.repo.UpsertCustomNodeEntryOverrideAndBump(r.Context(), cn.ID, target.Key, nameOverride, serverOverride); err != nil {
		writeErr(w, err)
		return
	}
	dto := buildCustomNodeEntryDTO(target, repo.CustomNodeEntryOverride{
		CustomNodeID:   cn.ID,
		EntryKey:       target.Key,
		NameOverride:   nameOverride,
		ServerOverride: serverOverride,
	})
	httpx.WriteJSON(w, http.StatusOK, dto)
}

func (h *Handler) handleCustomNodeEntryOverrideDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	key := r.PathValue("key")
	if !isEntryKey(key) {
		writeErr(w, errValidation("entry key must be a 64-character lowercase hexadecimal string"))
		return
	}
	cn, err := h.repo.GetCustomNode(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	target, err := h.customEntrySummary(cn, key)
	if errors.Is(err, repo.ErrNotFound) {
		// Removed lines can still have stale overrides.
		target.Key = key
	} else if err != nil {
		writeErr(w, err)
		return
	}
	if err := h.repo.UpsertCustomNodeEntryOverrideAndBump(r.Context(), id, target.Key, "", ""); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// customNodeShareDTO is the admin share/export payload for one custom node: a
// Clash `proxies:` fragment plus the plaintext link lines and the items that
// could not be converted.
type customNodeShareDTO struct {
	SourceType string   `json:"source_type"`
	HasCache   bool     `json:"has_cache"`
	FetchedAt  *string  `json:"fetched_at"`
	Clash      string   `json:"clash"`
	Links      []string `json:"links"`
	Skipped    []string `json:"skipped,omitempty"`
}

// handleCustomNodeShare renders one custom node's content for admin copy
// without a user. links sources decrypt content_enc; subscription sources use
// the render-path lazy fetch (TTL cache with stale fallback).
func (h *Handler) handleCustomNodeShare(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !h.repo.Maintenance.TryRLock() {
		writeErr(w, errUnavailable("panel restore in progress"))
		return
	}
	cn, err := h.repo.GetCustomNode(r.Context(), id)
	h.repo.Maintenance.RUnlock()
	if err != nil {
		writeErr(w, err)
		return
	}
	links := []string{}
	var proxies []map[string]any
	switch cn.SourceType {
	case repo.CustomNodeSourceLinks:
		plain, err := secrets.Decrypt(h.appKey, cn.ContentEnc)
		if err != nil {
			writeErr(w, errInternal("failed to decrypt custom node content"))
			return
		}
		links = subscription.SplitLinkLines(string(plain))
	case repo.CustomNodeSourceSubscription:
		upstream, err := secrets.Decrypt(h.appKey, cn.ContentEnc)
		if err != nil {
			writeErr(w, errInternal("failed to decrypt custom node content"))
			return
		}
		content := h.fetchCustomNodeContentUnlocked(r.Context(), cn, strings.TrimSpace(string(upstream)))
		if content != "" {
			links, proxies = subscription.NormalizeFetchedContent(content)
		}
		if links == nil {
			links = []string{}
		}
	}
	if !h.repo.Maintenance.TryRLock() {
		writeErr(w, errUnavailable("panel restore in progress"))
		return
	}
	if cn.SourceType == repo.CustomNodeSourceSubscription {
		if updated, err := h.repo.GetCustomNode(r.Context(), cn.ID); err == nil {
			cn = updated
		}
	}
	overrides, err := h.repo.ListCustomNodeEntryOverrides(r.Context(), cn.ID)
	identityKey := h.identityKey
	h.repo.Maintenance.RUnlock()
	if err != nil {
		writeErr(w, err)
		return
	}
	links, proxies = subscription.ApplyEntryOverrides(identityKey, links, proxies, toSubscriptionEntryOverrides(overrides))
	skipped := []string{}
	source := subscription.CustomSource{ID: cn.ID, Name: cn.Name, Links: links, Proxies: proxies}
	rendered := subscription.RenderCustomProxies(source, func(_ int64, item string, _ error) {
		skipped = append(skipped, item)
	})
	clash, err := subscription.RenderProxiesFragment(rendered)
	if err != nil {
		writeErr(w, errInternal("failed to render clash proxies: "+err.Error()))
		return
	}
	resp := customNodeShareDTO{
		SourceType: cn.SourceType,
		HasCache:   cn.SourceType == repo.CustomNodeSourceSubscription && cn.CachedContent != "",
		Clash:      string(clash),
		Links:      links,
		Skipped:    skipped,
	}
	if resp.HasCache && !cn.FetchedAt.IsZero() {
		resp.FetchedAt = rfc3339Ptr(&cn.FetchedAt)
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

type customNodeContentDTO struct {
	Content string `json:"content"`
}

// handleCustomNodeContentGet echoes the decrypted stored content of one custom
// node so the edit form can prefill it. The list endpoint never returns it.
func (h *Handler) handleCustomNodeContentGet(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	cn, err := h.repo.GetCustomNode(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	plain, err := secrets.Decrypt(h.appKey, cn.ContentEnc)
	if err != nil {
		writeErr(w, errInternal("failed to decrypt custom node content"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, customNodeContentDTO{Content: string(plain)})
}

// handleCustomNodeRefresh force-fetches a subscription source, ignoring the
// render-path cache TTL. On upstream failure the previous cache and
// fetched_at are left untouched so later renders keep serving stale data.
func (h *Handler) handleCustomNodeRefresh(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !h.repo.Maintenance.TryRLock() {
		writeErr(w, errUnavailable("panel restore in progress"))
		return
	}
	cn, err := h.repo.GetCustomNode(r.Context(), id)
	h.repo.Maintenance.RUnlock()
	if err != nil {
		writeErr(w, err)
		return
	}
	if cn.SourceType != repo.CustomNodeSourceSubscription {
		writeErr(w, errValidation("refresh is only supported for subscription sources"))
		return
	}
	upstream, err := secrets.Decrypt(h.appKey, cn.ContentEnc)
	if err != nil {
		writeErr(w, err)
		return
	}
	fetched, err := subscription.FetchSubscriptionWithMeta(r.Context(), strings.TrimSpace(string(upstream)), cn.UserAgent, cn.InsecureSkipVerify)
	if err != nil {
		writeErr(w, errInternal("failed to fetch upstream subscription: "+err.Error()))
		return
	}
	userinfo := ""
	if fetched.Userinfo != nil {
		userinfo = fetched.Userinfo.Format()
	}
	if !h.repo.Maintenance.TryRLock() {
		writeErr(w, errUnavailable("panel restore in progress"))
		return
	}
	defer h.repo.Maintenance.RUnlock()
	// Cache write + chained-server revision bump share one transaction guarded
	// by an optimistic condition on the snapshot loaded above, exactly like
	// the lazy render fetch and the background auto-refresh: the revision only
	// advances when the fetched content actually changed, and a concurrent
	// fresher write (another refresh / lazy fetch) or admin edit skips the
	// write instead of clobbering it. The response re-reads the winning row.
	if err := h.repo.UpdateCustomNodeCacheAndBump(r.Context(), cn.ID, cn, fetched.Content, userinfo, time.Now().Unix()); err != nil && !errors.Is(err, repo.ErrStaleCustomNodeCache) {
		writeErr(w, err)
		return
	}
	updated, err := h.repo.GetCustomNode(r.Context(), cn.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	resp, err := h.customNodeEntries(r.Context(), updated)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleCustomNodeList(w http.ResponseWriter, r *http.Request) {
	nodes, err := h.repo.ListCustomNodes(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": toCustomNodeDTOs(nodes)})
}

type customNodeRequest struct {
	Name                       string  `json:"name"`
	Content                    *string `json:"content"`
	Status                     string  `json:"status"`
	UserAgent                  *string `json:"user_agent"`
	InsecureSkipVerify         *bool   `json:"insecure_skip_verify"`
	AutoRefreshEnabled         *bool   `json:"auto_refresh_enabled"`
	AutoRefreshIntervalMinutes *int    `json:"auto_refresh_interval_minutes"`
}

type createCustomNodeRequest struct {
	Name                       string `json:"name"`
	SourceType                 string `json:"source_type"`
	Content                    string `json:"content"`
	UserAgent                  string `json:"user_agent"`
	InsecureSkipVerify         bool   `json:"insecure_skip_verify"`
	AutoRefreshEnabled         bool   `json:"auto_refresh_enabled"`
	AutoRefreshIntervalMinutes *int   `json:"auto_refresh_interval_minutes"`
}

func validateAutoRefreshInterval(minutes int) error {
	if minutes < repo.MinCustomNodeAutoRefreshMinutes || minutes > repo.MaxCustomNodeAutoRefreshMinutes {
		return errValidation(fmt.Sprintf("auto_refresh_interval_minutes must be between %d and %d", repo.MinCustomNodeAutoRefreshMinutes, repo.MaxCustomNodeAutoRefreshMinutes))
	}
	return nil
}

func validateCustomNodeName(name string) error {
	if name == "" || utf8.RuneCountInString(name) > 128 {
		return errValidation("name must be 1-128 characters")
	}
	return nil
}

// validateUserAgent rejects values that could inject extra HTTP headers and
// caps the length. An empty value is valid and means "use the default".
func validateUserAgent(ua string) error {
	if len(ua) > 255 {
		return errValidation("user_agent must be at most 255 characters")
	}
	for _, r := range ua {
		if r < 0x20 || r == 0x7f {
			return errValidation("user_agent must not contain control characters")
		}
	}
	return nil
}

func validateCustomNodeStatus(status string) error {
	if status != repo.CustomNodeStatusActive && status != repo.CustomNodeStatusDisabled {
		return errValidation("status must be active or disabled")
	}
	return nil
}

func validateCustomNodeContent(sourceType, content string) error {
	if strings.TrimSpace(content) == "" {
		return errValidation("content is required")
	}
	if sourceType == repo.CustomNodeSourceSubscription {
		u, err := url.Parse(strings.TrimSpace(content))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return errValidation("content must be a valid http(s) subscription URL")
		}
	}
	return nil
}

// linkWarnings parses each link line and reports the ones that cannot be
// converted into a Clash proxy. The entry is still stored; general-format
// subscriptions pass unparseable lines through unchanged.
func linkWarnings(content string) []string {
	warnings := []string{}
	for _, line := range subscription.SplitLinkLines(content) {
		if _, err := subscription.ParseShareURI(line); err != nil {
			warnings = append(warnings, line+": "+err.Error())
		}
	}
	return warnings
}

func (h *Handler) handleCustomNodeCreate(w http.ResponseWriter, r *http.Request) {
	var req createCustomNodeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if err := validateCustomNodeName(req.Name); err != nil {
		writeErr(w, err)
		return
	}
	if req.SourceType != repo.CustomNodeSourceLinks && req.SourceType != repo.CustomNodeSourceSubscription {
		writeErr(w, errValidation("source_type must be links or subscription"))
		return
	}
	if err := validateCustomNodeContent(req.SourceType, req.Content); err != nil {
		writeErr(w, err)
		return
	}
	content := strings.TrimSpace(req.Content)
	enc, err := secrets.Encrypt(h.appKey, []byte(content))
	if err != nil {
		writeErr(w, err)
		return
	}
	userAgent := ""
	insecureSkipVerify := false
	autoRefreshEnabled := false
	autoRefreshInterval := repo.DefaultCustomNodeAutoRefreshMinutes
	if req.SourceType == repo.CustomNodeSourceSubscription {
		userAgent = strings.TrimSpace(req.UserAgent)
		if err := validateUserAgent(userAgent); err != nil {
			writeErr(w, err)
			return
		}
		insecureSkipVerify = req.InsecureSkipVerify
		autoRefreshEnabled = req.AutoRefreshEnabled
		if req.AutoRefreshIntervalMinutes != nil {
			if err := validateAutoRefreshInterval(*req.AutoRefreshIntervalMinutes); err != nil {
				writeErr(w, err)
				return
			}
			autoRefreshInterval = *req.AutoRefreshIntervalMinutes
		}
	}
	id, err := h.repo.CreateCustomNode(r.Context(), repo.NewCustomNode{
		Name:                       req.Name,
		SourceType:                 req.SourceType,
		UserAgent:                  userAgent,
		InsecureSkipVerify:         insecureSkipVerify,
		AutoRefreshEnabled:         autoRefreshEnabled,
		AutoRefreshIntervalMinutes: autoRefreshInterval,
		ContentEnc:                 enc,
	})
	if err != nil {
		if err == repo.ErrConflict {
			writeErr(w, errConflict("a custom node with this name already exists"))
			return
		}
		writeErr(w, err)
		return
	}
	n, err := h.repo.GetCustomNode(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	result := customNodeResultDTO{customNodeDTO: toCustomNodeDTO(n)}
	if req.SourceType == repo.CustomNodeSourceLinks {
		result.Warnings = linkWarnings(content)
	}
	httpx.WriteJSON(w, http.StatusCreated, result)
}

func (h *Handler) handleCustomNodeUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	existing, err := h.repo.GetCustomNode(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req customNodeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	name := existing.Name
	if trimmed := strings.TrimSpace(req.Name); trimmed != "" {
		if err := validateCustomNodeName(trimmed); err != nil {
			writeErr(w, err)
			return
		}
		name = trimmed
	}
	status := existing.Status
	if req.Status != "" {
		if err := validateCustomNodeStatus(req.Status); err != nil {
			writeErr(w, err)
			return
		}
		status = req.Status
	}
	var contentEnc []byte
	var warnings []string
	if req.Content != nil {
		if err := validateCustomNodeContent(existing.SourceType, *req.Content); err != nil {
			writeErr(w, err)
			return
		}
		content := strings.TrimSpace(*req.Content)
		contentEnc, err = secrets.Encrypt(h.appKey, []byte(content))
		if err != nil {
			writeErr(w, err)
			return
		}
		if existing.SourceType == repo.CustomNodeSourceLinks {
			warnings = linkWarnings(content)
		}
	}
	// links sources never carry a User-Agent, so their stored value stays empty.
	userAgent := existing.UserAgent
	if existing.SourceType == repo.CustomNodeSourceSubscription && req.UserAgent != nil {
		userAgent = strings.TrimSpace(*req.UserAgent)
		if err := validateUserAgent(userAgent); err != nil {
			writeErr(w, err)
			return
		}
	}
	insecureSkipVerify := existing.InsecureSkipVerify
	autoRefreshEnabled := existing.AutoRefreshEnabled
	autoRefreshInterval := existing.AutoRefreshIntervalMinutes
	if existing.SourceType == repo.CustomNodeSourceSubscription {
		if req.InsecureSkipVerify != nil {
			insecureSkipVerify = *req.InsecureSkipVerify
		}
		if req.AutoRefreshEnabled != nil {
			autoRefreshEnabled = *req.AutoRefreshEnabled
		}
		if req.AutoRefreshIntervalMinutes != nil {
			if err := validateAutoRefreshInterval(*req.AutoRefreshIntervalMinutes); err != nil {
				writeErr(w, err)
				return
			}
			autoRefreshInterval = *req.AutoRefreshIntervalMinutes
		}
	} else {
		insecureSkipVerify = false
		autoRefreshEnabled = false
		autoRefreshInterval = repo.DefaultCustomNodeAutoRefreshMinutes
	}
	invalidateCache := contentEnc != nil || userAgent != existing.UserAgent || insecureSkipVerify != existing.InsecureSkipVerify
	// DB write + chained-server revision bump share one transaction; a node
	// deleted concurrently surfaces as 404 not_found.
	if err := h.repo.UpdateCustomNodeAndBump(r.Context(), id, repo.UpdateCustomNodeParams{
		Name:                       name,
		ContentEnc:                 contentEnc,
		Status:                     status,
		UserAgent:                  userAgent,
		InsecureSkipVerify:         insecureSkipVerify,
		AutoRefreshEnabled:         autoRefreshEnabled,
		AutoRefreshIntervalMinutes: autoRefreshInterval,
		InvalidateCache:            invalidateCache,
	}); err != nil {
		if err == repo.ErrConflict {
			writeErr(w, errConflict("a custom node with this name already exists"))
			return
		}
		writeErr(w, err)
		return
	}
	n, err := h.repo.GetCustomNode(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	result := customNodeResultDTO{customNodeDTO: toCustomNodeDTO(n), Warnings: warnings}
	httpx.WriteJSON(w, http.StatusOK, result)
}

func (h *Handler) handleCustomNodeDelete(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	// The routing-exit reference check lives inside the repo's write
	// transaction (ErrChainTargetReferenced).
	if err := h.repo.DeleteCustomNode(r.Context(), id); err != nil {
		if errors.Is(err, repo.ErrChainTargetReferenced) {
			writeErr(w, errConflict("custom node is a routing exit of active rulesets; retarget those rulesets first"))
			return
		}
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// customNodeEntrySelectionDTO is one source's entry-key whitelist. It is
// returned (and accepted) only for sources whose whitelist is non-empty; a
// source with no entry is authorized for every entry it contains.
type customNodeEntrySelectionDTO struct {
	CustomNodeID int64    `json:"custom_node_id"`
	EntryKeys    []string `json:"entry_keys"`
}

type userCustomNodesResponse struct {
	CustomNodeIDs     []int64                       `json:"custom_node_ids"`
	CustomNodes       []customNodeDTO               `json:"custom_nodes"`
	CustomNodeEntries []customNodeEntrySelectionDTO `json:"custom_node_entries"`
	// GroupCustomNodeIDs are inherited from permission groups (read-only).
	GroupCustomNodeIDs []int64 `json:"group_custom_node_ids"`
	// GroupCustomNodeEntries is the per-source entry scope the user's groups
	// impose (union of restricting groups, sources some group leaves
	// unrestricted are omitted = all entries). Read-only; managed in the group.
	GroupCustomNodeEntries []customNodeEntrySelectionDTO `json:"group_custom_node_entries"`
}

// toEntrySelections renders the per-source whitelists in a stable order,
// omitting sources with no whitelist.
func toEntrySelections(entries map[int64]map[string]struct{}) []customNodeEntrySelectionDTO {
	ids := make([]int64, 0, len(entries))
	for id, keys := range entries {
		if len(keys) > 0 {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	out := make([]customNodeEntrySelectionDTO, 0, len(ids))
	for _, id := range ids {
		keys := make([]string, 0, len(entries[id]))
		for key := range entries[id] {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out = append(out, customNodeEntrySelectionDTO{CustomNodeID: id, EntryKeys: keys})
	}
	return out
}

func (h *Handler) handleUserCustomNodesGet(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err := h.repo.GetUser(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	customNodeIDs, err := h.repo.ListCustomNodeIDsByUser(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	nodes, err := h.repo.ListCustomNodesByIDs(r.Context(), customNodeIDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	entryKeys, err := h.repo.ListCustomNodeEntryKeysByUser(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	groupCustomNodeIDs, err := h.repo.ListGroupCustomNodeIDsByUser(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	groupEntries, err := h.repo.ListGroupCustomNodeEntryScopeByUser(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, userCustomNodesResponse{
		CustomNodeIDs:          customNodeIDs,
		CustomNodes:            toCustomNodeDTOs(nodes),
		CustomNodeEntries:      toEntrySelections(entryKeys),
		GroupCustomNodeIDs:     groupCustomNodeIDs,
		GroupCustomNodeEntries: toEntrySelections(groupEntries),
	})
}

func (h *Handler) handleUserCustomNodesPut(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		CustomNodeIDs     []int64                       `json:"custom_node_ids"`
		CustomNodeEntries []customNodeEntrySelectionDTO `json:"custom_node_entries"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.CustomNodeIDs == nil {
		writeErr(w, errInvalid("custom_node_ids is required"))
		return
	}
	if req.CustomNodeEntries == nil {
		writeErr(w, errInvalid("custom_node_entries is required"))
		return
	}
	if _, err := h.repo.GetUser(r.Context(), id); err != nil {
		writeErr(w, err)
		return
	}
	customNodeIDs, err := h.validateCustomNodeIDs(r.Context(), req.CustomNodeIDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	entries, err := validateCustomNodeEntries(req.CustomNodeEntries, customNodeIDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	// Custom nodes never reach the agent config, so no server revision bump.
	if err := h.repo.SetUserCustomNodesAndEntries(r.Context(), id, customNodeIDs, entries); err != nil {
		writeErr(w, err)
		return
	}
	nodes, err := h.repo.ListCustomNodesByIDs(r.Context(), customNodeIDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	entryKeys, err := h.repo.ListCustomNodeEntryKeysByUser(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	groupCustomNodeIDs, err := h.repo.ListGroupCustomNodeIDsByUser(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	groupEntries, err := h.repo.ListGroupCustomNodeEntryScopeByUser(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, userCustomNodesResponse{
		CustomNodeIDs:          customNodeIDs,
		CustomNodes:            toCustomNodeDTOs(nodes),
		CustomNodeEntries:      toEntrySelections(entryKeys),
		GroupCustomNodeIDs:     groupCustomNodeIDs,
		GroupCustomNodeEntries: toEntrySelections(groupEntries),
	})
}

// validateCustomNodeEntries normalizes the optional per-source entry
// whitelists: every referenced source must itself be authorized, every key must
// be a 64-character lowercase hex digest, and duplicates/blanks are dropped.
// An empty resulting whitelist is omitted, which means "all entries".
func validateCustomNodeEntries(selections []customNodeEntrySelectionDTO, customNodeIDs []int64) (map[int64][]string, error) {
	authorized := make(map[int64]bool, len(customNodeIDs))
	for _, id := range customNodeIDs {
		authorized[id] = true
	}
	out := map[int64][]string{}
	seen := map[int64]map[string]bool{}
	for _, selection := range selections {
		if !authorized[selection.CustomNodeID] {
			return nil, errValidation("custom_node_entries custom_node_id must also appear in custom_node_ids")
		}
		if seen[selection.CustomNodeID] == nil {
			seen[selection.CustomNodeID] = map[string]bool{}
		}
		for _, key := range selection.EntryKeys {
			if key == "" {
				continue
			}
			if !isEntryKey(key) {
				return nil, errValidation("entry_key must be a 64-character lowercase hexadecimal string")
			}
			if seen[selection.CustomNodeID][key] {
				continue
			}
			seen[selection.CustomNodeID][key] = true
			// Repeated selections for one source merge instead of replacing,
			// so duplicates can never reach the composite primary key.
			out[selection.CustomNodeID] = append(out[selection.CustomNodeID], key)
		}
	}
	return out, nil
}

func isEntryKey(key string) bool {
	if len(key) != 64 {
		return false
	}
	for _, r := range key {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

func (h *Handler) validateCustomNodeIDs(ctx context.Context, customNodeIDs []int64) ([]int64, error) {
	unique := dedupeIDs(customNodeIDs)
	if len(unique) == 0 {
		return []int64{}, nil
	}
	nodes, err := h.repo.ListCustomNodesByIDs(ctx, unique)
	if err != nil {
		return nil, err
	}
	seen := make(map[int64]bool, len(nodes))
	for _, n := range nodes {
		seen[n.ID] = true
	}
	for _, id := range unique {
		if !seen[id] {
			return nil, errValidation("unknown custom_node_id")
		}
	}
	return unique, nil
}
