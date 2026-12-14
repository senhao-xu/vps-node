package singbox

import (
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const ContractVersion = "singbox-render-v4"

const ssCredDomain = "ss-cred-v1"

// RelayCredDomain is the derivation domain for chain relay credentials: pseudo
// users injected into exit-node inbounds and the matching client credentials
// rendered into entry-server outbounds. Relay credentials are never stored;
// both sides derive them from the panel app key.
const RelayCredDomain = "relay-cred-v1"

// RelayUserPrefix prefixes the pseudo-user names injected into exit-node
// inbounds for chained traffic. Agents never map these names to a panel user,
// so relay traffic is never attributed or reported.
const RelayUserPrefix = "relay-"

const (
	ProtocolShadowsocks = "shadowsocks"
	ProtocolVLESS       = "vless"
	ProtocolHysteria2   = "hysteria2"
	ProtocolAnyTLS      = "anytls"
	ProtocolSocks       = "socks"
	ProtocolHTTP        = "http"
	ProtocolSnell       = "snell"

	SSMethod2022Aes128Gcm = "2022-blake3-aes-128-gcm"
	SSMethod2022Aes256Gcm = "2022-blake3-aes-256-gcm"
	SSMethod2022Chacha20  = "2022-blake3-chacha20-poly1305"

	SnellModeDefault   = "default"
	SnellModeUnshaped  = "unshaped"
	SnellModeUnsafeRaw = "unsafe-raw"
)

// SnellModeSupported reports whether a Snell v6 mode enum value is valid.
func SnellModeSupported(mode string) bool {
	switch mode {
	case "", SnellModeDefault, SnellModeUnshaped, SnellModeUnsafeRaw:
		return true
	default:
		return false
	}
}

var ssKeyLens = map[string]int{
	SSMethod2022Aes128Gcm: 16,
	SSMethod2022Aes256Gcm: 32,
	SSMethod2022Chacha20:  32,
}

var ErrUnrenderable = errors.New("node configuration cannot be rendered")

func SSMethodSupported(method string) bool {
	return method == SSMethod2022Aes128Gcm || method == SSMethod2022Aes256Gcm
}

func IsSS2022(method string) bool {
	return strings.HasPrefix(method, "2022-blake3-")
}

func hmacSum(appKey []byte, message string) []byte {
	mac := hmac.New(sha256.New, appKey)
	mac.Write([]byte(message))
	return mac.Sum(nil)
}

func deriveSSKey(appKey []byte, message, method string) (string, error) {
	keyLen, ok := ssKeyLens[method]
	if !ok {
		return "", fmt.Errorf("%w: unsupported shadowsocks method %q", ErrUnrenderable, method)
	}
	sum := hmacSum(appKey, message)
	return base64.StdEncoding.EncodeToString(sum[:keyLen]), nil
}

func DeriveSSPassword(appKey []byte, nodeID int64, userUUID, method string) (string, error) {
	return deriveSSKey(appKey, fmt.Sprintf("%s:%d:%s", ssCredDomain, nodeID, userUUID), method)
}

func DeriveSSServerPassword(appKey []byte, nodeID int64, method string) (string, error) {
	return deriveSSKey(appKey, fmt.Sprintf("%s:server:%d", ssCredDomain, nodeID), method)
}

// CombineSSClientPassword joins the server and user keys the way sing-box
// 2022 multi-user clients expect; legacy methods use the user key alone.
func CombineSSClientPassword(cipher, serverKey, userKey string) string {
	if !IsSS2022(cipher) {
		return userKey
	}
	return serverKey + ":" + userKey
}

// RealityPublicKey derives the base64url X25519 public key from a base64url
// private key; subscriptions and chain outbounds share this derivation.
func RealityPublicKey(privateKeyB64 string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(privateKeyB64)
	if err != nil {
		return "", fmt.Errorf("derive reality key: %w", err)
	}
	key, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return "", fmt.Errorf("derive reality key: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), nil
}

// RelayUserName is the pseudo-user name an entry server authenticates with on
// the exit node's inbound. One name per (exit node, entry server) pair.
func RelayUserName(entryServerID int64) string {
	return RelayUserPrefix + strconv.FormatInt(entryServerID, 10)
}

// NameForUser is the sing-box user name for a panel user. Inbounds that expose
// an explicit username (socks) and the runtime tracker share this exact form
// so traffic stays attributed to the user.
func NameForUser(id int64) string {
	return "u-" + strconv.FormatInt(id, 10)
}

func relayCredSubject(entryServerID int64) string {
	return "relay:" + strconv.FormatInt(entryServerID, 10)
}

// DeriveRelaySSPassword derives the relay user key for a Shadowsocks exit
// node, reusing the ss-cred-v1 domain with a relay: pseudo-UUID.
func DeriveRelaySSPassword(appKey []byte, exitNodeID, entryServerID int64, method string) (string, error) {
	return DeriveSSPassword(appKey, exitNodeID, relayCredSubject(entryServerID), method)
}

// DeriveRelayUUID derives the deterministic relay UUID for a VLESS exit node
// (UUIDv5-shaped over the HMAC of the relay identity).
func DeriveRelayUUID(appKey []byte, exitNodeID, entryServerID int64) string {
	sum := hmacSum(appKey, fmt.Sprintf("%s:uuid:%d:%d", RelayCredDomain, exitNodeID, entryServerID))
	b := make([]byte, 16)
	copy(b, sum[:16])
	b[6] = (b[6] & 0x0f) | 0x50
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// DeriveRelayPassword derives the relay password for Hysteria2/AnyTLS exit
// nodes.
func DeriveRelayPassword(appKey []byte, exitNodeID, entryServerID int64) string {
	sum := hmacSum(appKey, fmt.Sprintf("%s:password:%d:%d", RelayCredDomain, exitNodeID, entryServerID))
	return hex.EncodeToString(sum[:16])
}

// DeriveRelayUserkey derives the relay user key for a Snell v6 exit node in
// the same domain as the other relay credentials but with a distinct subject,
// so a snell userkey never collides with a password or UUID derivation.
func DeriveRelayUserkey(appKey []byte, exitNodeID, entryServerID int64) string {
	sum := hmacSum(appKey, fmt.Sprintf("%s:userkey:%d:%d", RelayCredDomain, exitNodeID, entryServerID))
	return hex.EncodeToString(sum[:16])
}

type User struct {
	ID   int64
	UUID string
}

type Node struct {
	ID       int64
	Name     string
	Protocol string
	Port     int
	Settings map[string]any
	Secret   map[string]any
	Users    []User
	// Relays are pseudo users injected into this node's inbound so entry
	// servers chaining through this node can authenticate.
	Relays []Relay
}

// Relay identifies one entry server allowed to relay through an exit node.
type Relay struct {
	EntryServerID int64
}

// ExitOutbound and RuleSetRender live in routing.go; Render consumes them
// together with the server's WARP exit (nil when no ruleset on this server
// routes through WARP or the account is missing/paused).

// WarpExit describes a server whose rulesets route through the panel-managed
// WARP tunnel bound to that server. Render emits it as a wireguard endpoint
// (sing-box 1.11+ endpoints are addressable from route rules). When Disabled
// is true (no bound account, paused/revoked account), no endpoint is emitted
// and WARP-targeted rules fail-close with action "reject".
type WarpExit struct {
	ServerID      int64
	Disabled      bool
	Address       []string // tunnel local addresses, e.g. 172.16.0.2/32
	PrivateKey    string
	Reserved      []int // Cloudflare client_id bytes; empty to omit
	PeerPublicKey string
	PeerAddress   string // default engage.cloudflareclient.com
	PeerPort      int    // default 2408
	MTU           int    // default 1280
}

func Render(appKey []byte, nodes []Node, exits []ExitOutbound, warp *WarpExit, rulesets []RuleSetRender) (map[string]any, error) {
	inbounds := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		if (n.Protocol == ProtocolHTTP || n.Protocol == ProtocolSocks || n.Protocol == ProtocolSnell) && len(n.Users) == 0 && len(n.Relays) == 0 {
			continue
		}
		inbound, err := renderInbound(appKey, n)
		if err != nil {
			return nil, err
		}
		inbounds = append(inbounds, inbound)
	}

	// Exit outbounds: dedupe by tag (the same target referenced by several
	// rulesets yields one shared outbound with identical relay credentials).
	outbounds := []map[string]any{{"type": "direct", "tag": "direct"}}
	tagByTarget := make(map[string]string, len(exits))
	for _, e := range exits {
		if e.Target.Type != ExitManaged && e.Target.Type != ExitCustom {
			return nil, fmt.Errorf("%w: exit outbound carries non-outbound target %q", ErrUnrenderable, e.Target.Type)
		}
		tag := exitOutboundTag(e.Target)
		if _, seen := tagByTarget[exitTargetKey(e.Target)]; seen {
			continue
		}
		var outbound map[string]any
		if e.Outbound != nil {
			outbound = withExitOutboundTag(e.Outbound, tag)
		} else {
			var err error
			outbound, err = renderExitOutbound(appKey, e, tag)
			if err != nil {
				return nil, err
			}
		}
		outbounds = append(outbounds, outbound)
		tagByTarget[exitTargetKey(e.Target)] = tag
	}

	warpAvailable := warp != nil && !warp.Disabled
	warpTag := ""
	var endpoints []map[string]any
	if warpAvailable {
		endpoints = append(endpoints, renderWarpEndpoint(*warp))
		warpTag = warpOutboundTag(warp.ServerID)
	}

	// resolve maps one exit target to its route-rule fields. Managed/custom
	// targets that never resolved (exit missing, disabled, or the custom line
	// unavailable) return ok=false so the rule is skipped: the next matching
	// rule, the default exit, or route.final=direct takes over.
	resolve := func(t ExitTarget, inboundTags []string) (map[string]any, bool) {
		rule := map[string]any{"inbound": inboundTags}
		switch t.Type {
		case ExitDirect:
			rule["outbound"] = "direct"
		case ExitReject:
			// Reject is an action, not an egress: the node refuses matching
			// connections, so no outbound key may be rendered.
			rule["action"] = "reject"
		case ExitWarp:
			if warpAvailable {
				rule["outbound"] = warpTag
			} else {
				// Fail-close: no endpoint exists (or the account is paused),
				// so WARP-bound traffic must not silently fall back to direct.
				rule["action"] = "reject"
			}
		case ExitManaged, ExitCustom:
			tag, ok := tagByTarget[exitTargetKey(t)]
			if !ok {
				return nil, false
			}
			rule["outbound"] = tag
		default:
			return nil, false
		}
		return rule, true
	}

	var rules []map[string]any
	var ruleSetDefs []map[string]any
	dnsNeeded := false
	addRuleSet := func(kind, name string) string {
		tag := "ruleset-" + kind + "-" + name
		for _, existing := range ruleSetDefs {
			if existing["tag"] == tag {
				return tag
			}
		}
		var url string
		if kind == "geosite" {
			url = geositePresets[name]
		} else {
			url = geoIPPresets[name]
		}
		ruleSetDefs = append(ruleSetDefs, map[string]any{
			"type":            "remote",
			"tag":             tag,
			"format":          "binary",
			"url":             url,
			"download_detour": "direct",
			"update_interval": "24h",
		})
		return tag
	}

	for _, rs := range rulesets {
		for _, rule := range rs.Rules {
			if ruleNeedsDNS(rule) {
				dnsNeeded = true
			}
			r, ok := resolve(rule.Exit, rs.InboundTags)
			if !ok {
				continue
			}
			if matchers := buildRuleMatchers(rule, addRuleSet); len(matchers) > 0 {
				for key, value := range matchers {
					r[key] = value
				}
			}
			rules = append(rules, r)
		}
		// Default exit catch-all: direct needs no rule (route.final=direct);
		// an unresolved managed/custom default degrades to direct as well.
		// A stored reject default (rejected at save time; only reachable via a
		// hand-edited row) degrades to direct too instead of blackholing the
		// whole node.
		if rs.DefaultExit.Type == ExitDirect || rs.DefaultExit.Type == ExitReject {
			continue
		}
		if r, ok := resolve(rs.DefaultExit, rs.InboundTags); ok {
			rules = append(rules, r)
		}
	}

	route := map[string]any{"final": "direct"}
	if len(rules) > 0 {
		route["rules"] = rules
	}
	config := map[string]any{
		"log":       map[string]any{"level": "info", "timestamp": true},
		"inbounds":  inbounds,
		"outbounds": outbounds,
		"route":     route,
	}
	if len(ruleSetDefs) > 0 {
		sort.Slice(ruleSetDefs, func(i, j int) bool {
			return ruleSetDefs[i]["tag"].(string) < ruleSetDefs[j]["tag"].(string)
		})
		route["rule_set"] = ruleSetDefs
		// Remote rule-set cache persists across config reloads/restarts.
		config["experimental"] = map[string]any{
			"cache_file": map[string]any{"enabled": true, "store_fakeip": false},
		}
	}
	if dnsNeeded {
		config["dns"] = map[string]any{
			"servers": []map[string]any{
				{"type": "local", "tag": "dns-direct"},
			},
			"final": "dns-direct",
		}
		route["default_domain_resolver"] = map[string]any{"server": "dns-direct"}
	}
	if len(endpoints) > 0 {
		config["endpoints"] = endpoints
	}
	return config, nil
}

// buildRuleMatchers renders one rule's matcher fields into a partial route
// rule (domain/ip/rule_set keys), registering shared rule-set definitions as a
// side effect.
func buildRuleMatchers(rule RuleSetRule, addRuleSet func(kind, name string) string) map[string]any {
	item := map[string]any{}
	if len(rule.DomainsSuffix) > 0 {
		item["domain_suffix"] = rule.DomainsSuffix
	}
	var setTags []string
	for _, name := range rule.RuleSets {
		setTags = append(setTags, addRuleSet("geosite", name))
	}
	for _, code := range rule.GeoIP {
		setTags = append(setTags, addRuleSet("geoip", code))
	}
	if len(setTags) > 0 {
		item["rule_set"] = setTags
	}
	if len(rule.IPCIDR) > 0 {
		item["ip_cidr"] = rule.IPCIDR
	}
	if rule.IPIsPrivate {
		item["ip_is_private"] = true
	}
	return item
}

// renderWarpEndpoint builds the wireguard endpoint for one WARP egress. The
// default MTU of 1280 matches wgcf's generated profile (WARP drops oversized
// packets); reserved carries Cloudflare's client_id bytes without which the
// tunnel silently blackholes.
func renderWarpEndpoint(w WarpExit) map[string]any {
	peerAddress := strings.TrimSpace(w.PeerAddress)
	if peerAddress == "" {
		peerAddress = "engage.cloudflareclient.com"
	}
	peerPort := w.PeerPort
	if peerPort <= 0 {
		peerPort = 2408
	}
	mtu := w.MTU
	if mtu <= 0 {
		mtu = 1280
	}
	peer := map[string]any{
		"address":     peerAddress,
		"port":        peerPort,
		"public_key":  w.PeerPublicKey,
		"allowed_ips": []string{"0.0.0.0/0", "::/0"},
	}
	if len(w.Reserved) > 0 {
		peer["reserved"] = w.Reserved
	}
	endpoint := map[string]any{
		"type":        "wireguard",
		"tag":         warpOutboundTag(w.ServerID),
		"address":     w.Address,
		"private_key": w.PrivateKey,
		"peers":       []map[string]any{peer},
		"mtu":         mtu,
	}
	return endpoint
}

func warpOutboundTag(serverID int64) string {
	return "warp-" + strconv.FormatInt(serverID, 10)
}

func chainOutboundTag(entryNodeID int64) string {
	return "chain-" + strconv.FormatInt(entryNodeID, 10)
}

func renderInbound(appKey []byte, n Node) (map[string]any, error) {
	switch n.Protocol {
	case ProtocolShadowsocks:
		return renderShadowsocks(appKey, n)
	case ProtocolVLESS:
		return renderVLESS(appKey, n)
	case ProtocolHysteria2:
		return renderHysteria2(appKey, n)
	case ProtocolAnyTLS:
		return renderAnyTLS(appKey, n)
	case ProtocolSocks:
		return renderSOCKS(appKey, n)
	case ProtocolHTTP:
		return renderHTTP(appKey, n)
	case ProtocolSnell:
		return renderSnell(appKey, n)
	default:
		return nil, fmt.Errorf("%w: node %d: unknown protocol %q", ErrUnrenderable, n.ID, n.Protocol)
	}
}

func inboundTag(n Node) string {
	return n.Protocol + "-" + strconv.FormatInt(n.ID, 10)
}

// InboundTag exposes the inbound tag Render assigns to a node, so callers
// grouping nodes by ruleset reference the same tags without drift.
func InboundTag(n Node) string {
	return inboundTag(n)
}

func renderShadowsocks(appKey []byte, n Node) (map[string]any, error) {
	cipher := SettingString(n.Settings, "cipher")
	if !SSMethodSupported(cipher) {
		return nil, fmt.Errorf("%w: node %d: unsupported shadowsocks cipher %q", ErrUnrenderable, n.ID, cipher)
	}
	serverPassword := SettingString(n.Secret, "password")
	if serverPassword == "" {
		derived, err := DeriveSSServerPassword(appKey, n.ID, cipher)
		if err != nil {
			return nil, err
		}
		serverPassword = derived
	}
	users := make([]map[string]any, 0, len(n.Users)+len(n.Relays))
	for _, u := range n.Users {
		password, err := DeriveSSPassword(appKey, n.ID, u.UUID, cipher)
		if err != nil {
			return nil, err
		}
		users = append(users, map[string]any{
			"name":     "u-" + strconv.FormatInt(u.ID, 10),
			"password": password,
		})
	}
	for _, relay := range n.Relays {
		password, err := DeriveRelaySSPassword(appKey, n.ID, relay.EntryServerID, cipher)
		if err != nil {
			return nil, err
		}
		users = append(users, map[string]any{
			"name":     RelayUserName(relay.EntryServerID),
			"password": password,
		})
	}
	return map[string]any{
		"type":        ProtocolShadowsocks,
		"tag":         inboundTag(n),
		"listen":      "::",
		"listen_port": n.Port,
		"method":      cipher,
		"password":    serverPassword,
		"users":       users,
	}, nil
}

func renderVLESS(appKey []byte, n Node) (map[string]any, error) {
	privateKey := SettingString(n.Secret, "private_key")
	if privateKey == "" {
		return nil, fmt.Errorf("%w: node %d: missing vless private_key", ErrUnrenderable, n.ID)
	}
	reality := SettingMap(n.Settings, "reality_settings")
	serverName := SettingString(reality, "server_name")
	if serverName == "" {
		return nil, fmt.Errorf("%w: node %d: missing vless reality server_name", ErrUnrenderable, n.ID)
	}
	handshakePort := int64(443)
	if v, ok := settingInt(reality, "server_port"); ok {
		handshakePort = v
	}
	shortIDs := []string{}
	if shortID := SettingString(reality, "short_id"); shortID != "" {
		shortIDs = append(shortIDs, shortID)
	}
	users := make([]map[string]any, 0, len(n.Users)+len(n.Relays))
	for _, u := range n.Users {
		users = append(users, map[string]any{
			"name": "u-" + strconv.FormatInt(u.ID, 10),
			"uuid": u.UUID,
			"flow": "xtls-rprx-vision",
		})
	}
	for _, relay := range n.Relays {
		users = append(users, map[string]any{
			"name": RelayUserName(relay.EntryServerID),
			"uuid": DeriveRelayUUID(appKey, n.ID, relay.EntryServerID),
			"flow": "xtls-rprx-vision",
		})
	}
	return map[string]any{
		"type":        ProtocolVLESS,
		"tag":         inboundTag(n),
		"listen":      "::",
		"listen_port": n.Port,
		"users":       users,
		"tls": map[string]any{
			"enabled":     true,
			"server_name": serverName,
			"reality": map[string]any{
				"enabled":     true,
				"handshake":   map[string]any{"server": serverName, "server_port": handshakePort},
				"private_key": privateKey,
				"short_id":    shortIDs,
			},
		},
	}, nil
}

func renderHysteria2(appKey []byte, n Node) (map[string]any, error) {
	serverName := SettingString(SettingMap(n.Settings, "tls"), "server_name")
	certificate := SettingString(n.Secret, "certificate")
	privateKey := SettingString(n.Secret, "private_key")
	if serverName == "" || certificate == "" || privateKey == "" {
		return nil, fmt.Errorf("%w: node %d: missing hysteria2 tls material", ErrUnrenderable, n.ID)
	}
	users := make([]map[string]any, 0, len(n.Users)+len(n.Relays))
	for _, u := range n.Users {
		users = append(users, map[string]any{
			"name":     "u-" + strconv.FormatInt(u.ID, 10),
			"password": u.UUID,
		})
	}
	for _, relay := range n.Relays {
		users = append(users, map[string]any{
			"name":     RelayUserName(relay.EntryServerID),
			"password": DeriveRelayPassword(appKey, n.ID, relay.EntryServerID),
		})
	}
	tls := map[string]any{
		"enabled":     true,
		"server_name": serverName,
		"certificate": strings.Split(certificate, "\n"),
		"key":         strings.Split(privateKey, "\n"),
	}
	inbound := map[string]any{
		"type":        ProtocolHysteria2,
		"tag":         inboundTag(n),
		"listen":      "::",
		"listen_port": n.Port,
		"users":       users,
		"tls":         tls,
	}
	bandwidth := SettingMap(n.Settings, "bandwidth")
	if v, ok := settingInt(bandwidth, "up"); ok {
		inbound["up_mbps"] = v
	}
	if v, ok := settingInt(bandwidth, "down"); ok {
		inbound["down_mbps"] = v
	}
	obfs := SettingMap(n.Settings, "obfs")
	obfsPassword := SettingString(obfs, "password")
	obfsOpen := true
	if v, ok := obfs["open"].(bool); ok {
		obfsOpen = v
	}
	if obfsOpen && obfsPassword != "" {
		inbound["obfs"] = map[string]any{"type": "salamander", "password": obfsPassword}
	}
	return inbound, nil
}

func renderAnyTLS(appKey []byte, n Node) (map[string]any, error) {
	serverName := SettingString(SettingMap(n.Settings, "tls"), "server_name")
	certificate := SettingString(n.Secret, "certificate")
	privateKey := SettingString(n.Secret, "private_key")
	if serverName == "" || certificate == "" || privateKey == "" {
		return nil, fmt.Errorf("%w: node %d: missing anytls tls material", ErrUnrenderable, n.ID)
	}
	users := make([]map[string]any, 0, len(n.Users)+len(n.Relays))
	for _, u := range n.Users {
		users = append(users, map[string]any{
			"name":     "u-" + strconv.FormatInt(u.ID, 10),
			"password": u.UUID,
		})
	}
	for _, relay := range n.Relays {
		users = append(users, map[string]any{
			"name":     RelayUserName(relay.EntryServerID),
			"password": DeriveRelayPassword(appKey, n.ID, relay.EntryServerID),
		})
	}
	tls := map[string]any{
		"enabled":     true,
		"server_name": serverName,
		"certificate": strings.Split(certificate, "\n"),
		"key":         strings.Split(privateKey, "\n"),
	}
	inbound := map[string]any{
		"type":        ProtocolAnyTLS,
		"tag":         inboundTag(n),
		"listen":      "::",
		"listen_port": n.Port,
		"users":       users,
		"tls":         tls,
	}
	if scheme := nonEmptySetting(n.Settings, "padding_scheme"); scheme != nil {
		inbound["padding_scheme"] = scheme
	}
	return inbound, nil
}

// nonEmptySetting returns the setting value when it is a non-empty string or a
// non-empty slice (padding_scheme is stored as either), and nil otherwise.
func nonEmptySetting(m map[string]any, key string) any {
	value, ok := m[key]
	if !ok || value == nil {
		return nil
	}
	switch v := value.(type) {
	case string:
		if v == "" {
			return nil
		}
	case []any:
		if len(v) == 0 {
			return nil
		}
	case []string:
		if len(v) == 0 {
			return nil
		}
	default:
		return nil
	}
	return value
}

func renderSOCKS(appKey []byte, n Node) (map[string]any, error) {
	users := make([]map[string]any, 0, len(n.Users)+len(n.Relays))
	for _, u := range n.Users {
		users = append(users, map[string]any{
			"username": NameForUser(u.ID),
			"password": u.UUID,
		})
	}
	for _, relay := range n.Relays {
		users = append(users, map[string]any{
			"username": RelayUserName(relay.EntryServerID),
			"password": DeriveRelayPassword(appKey, n.ID, relay.EntryServerID),
		})
	}
	return map[string]any{
		"type":        ProtocolSocks,
		"tag":         inboundTag(n),
		"listen":      "::",
		"listen_port": n.Port,
		"users":       users,
	}, nil
}

// renderHTTP renders an HTTP proxy inbound. TLS is optional: it is attached
// only when the node carries a complete server_name + certificate/private_key
// set (the same inline-PEM shape as anytls/ hysteria2); otherwise the inbound
// is a plaintext HTTP proxy.
func renderHTTP(appKey []byte, n Node) (map[string]any, error) {
	users := make([]map[string]any, 0, len(n.Users)+len(n.Relays))
	for _, u := range n.Users {
		users = append(users, map[string]any{
			"username": NameForUser(u.ID),
			"password": u.UUID,
		})
	}
	for _, relay := range n.Relays {
		users = append(users, map[string]any{
			"username": RelayUserName(relay.EntryServerID),
			"password": DeriveRelayPassword(appKey, n.ID, relay.EntryServerID),
		})
	}
	inbound := map[string]any{
		"type":        ProtocolHTTP,
		"tag":         inboundTag(n),
		"listen":      "::",
		"listen_port": n.Port,
		"users":       users,
	}
	if tls := httpServerTLS(n); tls != nil {
		inbound["tls"] = tls
	}
	return inbound, nil
}

// httpServerTLS builds the server-side TLS block for an HTTP proxy inbound. It
// returns nil for a plaintext proxy; a TLS proxy needs all of server_name,
// certificate and private_key (validation enforces the complete set, so a
// partially configured legacy row stays plaintext).
func httpServerTLS(n Node) map[string]any {
	serverName := SettingString(SettingMap(n.Settings, "tls"), "server_name")
	certificate := SettingString(n.Secret, "certificate")
	privateKey := SettingString(n.Secret, "private_key")
	if serverName == "" || certificate == "" || privateKey == "" {
		return nil
	}
	return map[string]any{
		"enabled":     true,
		"server_name": serverName,
		"certificate": strings.Split(certificate, "\n"),
		"key":         strings.Split(privateKey, "\n"),
	}
}

// renderSnell renders a Snell v6 multi-user inbound. Every eligible user and
// relay entry becomes a named user so the tracker can attribute traffic via
// metadata.User; Render skips the inbound entirely when neither exists, so an
// empty users list (psk-only open mode) is never reachable from here.
func renderSnell(appKey []byte, n Node) (map[string]any, error) {
	psk := SettingString(n.Secret, "psk")
	if psk == "" {
		return nil, fmt.Errorf("%w: node %d: missing snell psk", ErrUnrenderable, n.ID)
	}
	inbound := map[string]any{
		"type":        ProtocolSnell,
		"tag":         inboundTag(n),
		"listen":      "::",
		"listen_port": n.Port,
		"version":     6,
		"psk":         psk,
	}
	users := make([]map[string]any, 0, len(n.Users)+len(n.Relays))
	for _, u := range n.Users {
		users = append(users, map[string]any{
			"name":    NameForUser(u.ID),
			"userkey": u.UUID,
		})
	}
	for _, relay := range n.Relays {
		users = append(users, map[string]any{
			"name":    RelayUserName(relay.EntryServerID),
			"userkey": DeriveRelayUserkey(appKey, n.ID, relay.EntryServerID),
		})
	}
	if len(users) > 0 {
		inbound["users"] = users
	}
	if mode := SettingString(n.Settings, "mode"); mode != "" && mode != SnellModeDefault {
		inbound["mode"] = mode
	}
	return inbound, nil
}

func renderShadowsocksOutbound(appKey []byte, e ExitOutbound, tag string) (map[string]any, error) {
	cipher := SettingString(e.Exit.Settings, "cipher")
	if !SSMethodSupported(cipher) {
		return nil, fmt.Errorf("%w: node %d: unsupported shadowsocks cipher %q", ErrUnrenderable, e.Exit.ID, cipher)
	}
	serverKey := SettingString(e.Exit.Secret, "password")
	if serverKey == "" {
		derived, err := DeriveSSServerPassword(appKey, e.Exit.ID, cipher)
		if err != nil {
			return nil, err
		}
		serverKey = derived
	}
	userKey, err := DeriveRelaySSPassword(appKey, e.Exit.ID, e.EntryServerID, cipher)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"type":        ProtocolShadowsocks,
		"tag":         tag,
		"server":      e.DialAddress,
		"server_port": e.Exit.Port,
		"method":      cipher,
		"password":    CombineSSClientPassword(cipher, serverKey, userKey),
	}, nil
}

func renderVLESSOutbound(appKey []byte, e ExitOutbound, tag string) (map[string]any, error) {
	reality := SettingMap(e.Exit.Settings, "reality_settings")
	serverName := SettingString(reality, "server_name")
	if serverName == "" {
		return nil, fmt.Errorf("%w: node %d: missing vless reality server_name", ErrUnrenderable, e.Exit.ID)
	}
	publicKey := SettingString(reality, "public_key")
	if publicKey == "" {
		privateKey := SettingString(e.Exit.Secret, "private_key")
		if privateKey == "" {
			return nil, fmt.Errorf("%w: node %d: missing vless private_key", ErrUnrenderable, e.Exit.ID)
		}
		derived, err := RealityPublicKey(privateKey)
		if err != nil {
			return nil, fmt.Errorf("%w: node %d: %v", ErrUnrenderable, e.Exit.ID, err)
		}
		publicKey = derived
	}
	return map[string]any{
		"type":        ProtocolVLESS,
		"tag":         tag,
		"server":      e.DialAddress,
		"server_port": e.Exit.Port,
		"uuid":        DeriveRelayUUID(appKey, e.Exit.ID, e.EntryServerID),
		"flow":        "xtls-rprx-vision",
		"tls": map[string]any{
			"enabled":     true,
			"server_name": serverName,
			"reality": map[string]any{
				"enabled":    true,
				"public_key": publicKey,
				"short_id":   SettingString(reality, "short_id"),
			},
			"utls": map[string]any{"enabled": true, "fingerprint": "chrome"},
		},
	}, nil
}

// chainTLS builds the client TLS block for relay outbounds. The exit node's
// certificate (when stored) is pinned as the trusted chain; otherwise the
// handshake falls back to insecure, matching the panel-generated self-signed
// default.
func chainTLS(n Node) map[string]any {
	tls := map[string]any{"enabled": true}
	if serverName := SettingString(SettingMap(n.Settings, "tls"), "server_name"); serverName != "" {
		tls["server_name"] = serverName
	}
	if certificate := SettingString(n.Secret, "certificate"); certificate != "" {
		tls["certificate"] = strings.Split(certificate, "\n")
	} else {
		tls["insecure"] = true
	}
	return tls
}

func renderHysteria2Outbound(appKey []byte, e ExitOutbound, tag string) (map[string]any, error) {
	outbound := map[string]any{
		"type":        ProtocolHysteria2,
		"tag":         tag,
		"server":      e.DialAddress,
		"server_port": e.Exit.Port,
		"password":    DeriveRelayPassword(appKey, e.Exit.ID, e.EntryServerID),
		"tls":         chainTLS(e.Exit),
	}
	obfs := SettingMap(e.Exit.Settings, "obfs")
	obfsPassword := SettingString(obfs, "password")
	obfsOpen := true
	if v, ok := obfs["open"].(bool); ok {
		obfsOpen = v
	}
	if obfsOpen && obfsPassword != "" {
		outbound["obfs"] = map[string]any{"type": "salamander", "password": obfsPassword}
	}
	return outbound, nil
}

func renderAnyTLSOutbound(appKey []byte, e ExitOutbound, tag string) (map[string]any, error) {
	return map[string]any{
		"type":        ProtocolAnyTLS,
		"tag":         tag,
		"server":      e.DialAddress,
		"server_port": e.Exit.Port,
		"password":    DeriveRelayPassword(appKey, e.Exit.ID, e.EntryServerID),
		"tls":         chainTLS(e.Exit),
	}, nil
}

func renderSOCKSOutbound(appKey []byte, e ExitOutbound, tag string) (map[string]any, error) {
	return map[string]any{
		"type":        ProtocolSocks,
		"tag":         tag,
		"server":      e.DialAddress,
		"server_port": e.Exit.Port,
		"username":    RelayUserName(e.EntryServerID),
		"password":    DeriveRelayPassword(appKey, e.Exit.ID, e.EntryServerID),
	}, nil
}

// httpChainTLS builds the optional client TLS block for an HTTP exit outbound.
// It returns nil for a plaintext exit. The completeness gate matches
// httpServerTLS so a partially configured exit stays plaintext on both ends.
func httpChainTLS(n Node) map[string]any {
	serverName := SettingString(SettingMap(n.Settings, "tls"), "server_name")
	certificate := SettingString(n.Secret, "certificate")
	privateKey := SettingString(n.Secret, "private_key")
	if serverName == "" || certificate == "" || privateKey == "" {
		return nil
	}
	return map[string]any{
		"enabled":     true,
		"server_name": serverName,
		"certificate": strings.Split(certificate, "\n"),
	}
}

func renderHTTPOutbound(appKey []byte, e ExitOutbound, tag string) (map[string]any, error) {
	outbound := map[string]any{
		"type":        ProtocolHTTP,
		"tag":         tag,
		"server":      e.DialAddress,
		"server_port": e.Exit.Port,
		"username":    RelayUserName(e.EntryServerID),
		"password":    DeriveRelayPassword(appKey, e.Exit.ID, e.EntryServerID),
	}
	if tls := httpChainTLS(e.Exit); tls != nil {
		outbound["tls"] = tls
	}
	return outbound, nil
}

// renderSnellOutbound builds the Snell v6 client outbound for a managed snell
// chain exit. Snell has no TLS layer, so the outbound must never go through
// chainTLS; the exit's mode is mirrored because v6 requires both ends to
// agree on it.
func renderSnellOutbound(appKey []byte, e ExitOutbound, tag string) (map[string]any, error) {
	psk := SettingString(e.Exit.Secret, "psk")
	if psk == "" {
		return nil, fmt.Errorf("%w: node %d: missing snell psk", ErrUnrenderable, e.Exit.ID)
	}
	outbound := map[string]any{
		"type":        ProtocolSnell,
		"tag":         tag,
		"server":      e.DialAddress,
		"server_port": e.Exit.Port,
		"version":     6,
		"psk":         psk,
		"userkey":     DeriveRelayUserkey(appKey, e.Exit.ID, e.EntryServerID),
	}
	if mode := SettingString(e.Exit.Settings, "mode"); mode != "" && mode != SnellModeDefault {
		outbound["mode"] = mode
	}
	return outbound, nil
}

func SettingString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func SettingMap(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	v, _ := m[key].(map[string]any)
	return v
}

func settingInt(m map[string]any, key string) (int64, bool) {
	if m == nil {
		return 0, false
	}
	switch v := m[key].(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case float64:
		if v == float64(int64(v)) {
			return int64(v), true
		}
		return 0, false
	default:
		return 0, false
	}
}
