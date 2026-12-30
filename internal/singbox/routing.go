package singbox

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// ExitType enumerates the ruleset exit target kinds: direct, a managed exit
// node (protocol-client outbound with relay credentials), a custom-node line
// (pre-built external outbound), the server's own WARP tunnel, or reject (the
// node refuses matching connections; no outbound is rendered).
type ExitType string

const (
	ExitDirect  ExitType = "direct"
	ExitManaged ExitType = "managed"
	ExitCustom  ExitType = "custom"
	ExitWarp    ExitType = "warp"
	ExitReject  ExitType = "reject"
)

// ExitTarget identifies one exit target inside a ruleset. The zero fields of
// unused kinds must stay empty so the storage form stays canonical.
type ExitTarget struct {
	Type         ExitType `json:"type"`
	NodeID       int64    `json:"node_id,omitempty"`        // managed
	CustomNodeID int64    `json:"custom_node_id,omitempty"` // custom
	EntryKey     string   `json:"entry_key,omitempty"`      // custom
}

// RuleSetRule is one ordered egress rule: the first rule whose matchers hit
// decides the exit; unmatched traffic follows the ruleset's default exit.
// Matcher fields are OR-ed within a rule (sing-box semantics).
type RuleSetRule struct {
	Exit          ExitTarget `json:"exit"`
	DomainsSuffix []string   `json:"domains_suffix"`
	RuleSets      []string   `json:"rule_sets"`
	GeoIP         []string   `json:"geoip"`
	IPCIDR        []string   `json:"ip_cidr"`
	IPIsPrivate   bool       `json:"ip_is_private"`
}

// maxRuleSetRules caps each ruleset's ordered rule list.
const maxRuleSetRules = 32

// geositePresets is the allowlist of remote rule-set categories an admin may
// reference. URLs point at MetaCubeX/meta-rules-dat's sing branch (.srs binary
// rule sets consumed natively by sing-box); all entries were verified live
// when the allowlist was written. Anything outside the allowlist is rejected —
// open URLs would let a rule silently route all traffic anywhere.
var geositePresets = map[string]string{
	"openai":    "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/openai.srs",
	"netflix":   "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/netflix.srs",
	"youtube":   "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/youtube.srs",
	"telegram":  "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/telegram.srs",
	"google":    "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/google.srs",
	"microsoft": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/microsoft.srs",
	"apple":     "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/apple.srs",
	"github":    "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/github.srs",
	"spotify":   "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/spotify.srs",
	"tiktok":    "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/tiktok.srs",
	"twitter":   "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/twitter.srs",
	"cn":        "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/cn.srs",
}

// geoIPPresets mirrors the geosite allowlist for country-code IP rules.
var geoIPPresets = map[string]string{
	"cn": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/cn.srs",
	"us": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/us.srs",
	"jp": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/jp.srs",
	"hk": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/hk.srs",
	"tw": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/tw.srs",
	"sg": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/sg.srs",
}

// decodeStrict marshals the decoded-any storage form back to JSON and decodes
// it with unknown-field rejection, so misspelled keys surface as validation
// errors instead of being silently ignored.
func decodeStrict(raw any, out any) error {
	buf, err := json.Marshal(raw)
	if err != nil {
		return fmt.Errorf("value is not valid JSON: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(buf))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	// Reject trailing content (a second JSON value in the same document).
	if dec.More() {
		return fmt.Errorf("unexpected trailing JSON content")
	}
	return nil
}

// ParseExitTarget validates the raw storage value into an ExitTarget. Called
// from the ruleset settings validator, so every problem is an admin-facing
// validation message.
func ParseExitTarget(raw any) (ExitTarget, error) {
	var target ExitTarget
	if err := decodeStrict(raw, &target); err != nil {
		return ExitTarget{}, fmt.Errorf("exit: %w", err)
	}
	switch target.Type {
	case ExitDirect, ExitWarp, ExitReject:
		if target.NodeID != 0 || target.CustomNodeID != 0 || target.EntryKey != "" {
			return ExitTarget{}, fmt.Errorf("exit %q carries no target fields", target.Type)
		}
	case ExitManaged:
		if target.NodeID < 1 || target.CustomNodeID != 0 || target.EntryKey != "" {
			return ExitTarget{}, fmt.Errorf(`exit "managed" requires a positive node_id`)
		}
	case ExitCustom:
		if target.CustomNodeID < 1 || target.NodeID != 0 {
			return ExitTarget{}, fmt.Errorf(`exit "custom" requires a positive custom_node_id`)
		}
		if !isEntryKeyShape(target.EntryKey) {
			return ExitTarget{}, fmt.Errorf(`exit "custom" entry_key must be a 64-character lowercase hexadecimal string`)
		}
	default:
		return ExitTarget{}, fmt.Errorf(`exit type must be "direct", "managed", "custom", "warp" or "reject"`)
	}
	return target, nil
}

// isEntryKeyShape mirrors the entry-digest shape the custom-node share layer
// produces: 64 lowercase hex characters.
func isEntryKeyShape(key string) bool {
	if len(key) != 64 {
		return false
	}
	for _, r := range key {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') {
			continue
		}
		return false
	}
	return true
}

// ParseRuleSetRules validates the raw rules array. Empty matchers, unknown
// presets and oversized lists are admin-facing validation errors.
func ParseRuleSetRules(raw any) ([]RuleSetRule, error) {
	if raw == nil {
		return []RuleSetRule{}, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("rules must be an array")
	}
	if len(list) > maxRuleSetRules {
		return nil, fmt.Errorf("rules accept at most %d entries", maxRuleSetRules)
	}
	rules := make([]RuleSetRule, 0, len(list))
	for i, item := range list {
		var rule RuleSetRule
		if err := decodeStrict(item, &rule); err != nil {
			return nil, fmt.Errorf("rules[%d]: %w", i, err)
		}
		if _, err := ParseExitTarget(rule.Exit); err != nil {
			return nil, fmt.Errorf("rules[%d]: %w", i, err)
		}
		if value, exists := item.(map[string]any); exists {
			if err := validateRuleMatchers(value, &rule, fmt.Sprintf("rules[%d]", i)); err != nil {
				return nil, err
			}
		}
		if rule.DomainsSuffix == nil {
			rule.DomainsSuffix = []string{}
		}
		if rule.RuleSets == nil {
			rule.RuleSets = []string{}
		}
		if rule.GeoIP == nil {
			rule.GeoIP = []string{}
		}
		if rule.IPCIDR == nil {
			rule.IPCIDR = []string{}
		}
		if len(rule.DomainsSuffix)+len(rule.RuleSets)+len(rule.GeoIP)+len(rule.IPCIDR) == 0 && !rule.IPIsPrivate {
			return nil, fmt.Errorf("rules[%d] must carry at least one matcher", i)
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

// validateRuleMatchers validates and canonicalizes the matcher arrays of one
// decoded rule against its raw map (array lengths, domain/CIDR shapes, preset
// allowlists).
func validateRuleMatchers(raw map[string]any, rule *RuleSetRule, prefix string) error {
	if value, exists := raw["domains_suffix"]; exists {
		items, err := presetStringSlice(value, prefix+".domains_suffix", 256)
		if err != nil {
			return err
		}
		for _, item := range items {
			if err := validateDomainSuffix(item); err != nil {
				return fmt.Errorf("%s: %w", prefix, err)
			}
		}
		rule.DomainsSuffix = items
	}
	if value, exists := raw["ip_cidr"]; exists {
		items, err := presetStringSlice(value, prefix+".ip_cidr", 256)
		if err != nil {
			return err
		}
		rule.IPCIDR = make([]string, 0, len(items))
		for _, item := range items {
			prefixParsed, err := netip.ParsePrefix(item)
			if err != nil {
				return fmt.Errorf("%s.ip_cidr has invalid prefix %q", prefix, item)
			}
			rule.IPCIDR = append(rule.IPCIDR, prefixParsed.Masked().String())
		}
	}
	if value, exists := raw["rule_sets"]; exists {
		items, err := presetStringSlice(value, prefix+".rule_sets", 32)
		if err != nil {
			return err
		}
		for j, name := range items {
			if _, ok := geositePresets[name]; !ok {
				return fmt.Errorf("%s: unknown rule_set preset %q", prefix, name)
			}
			items[j] = name
		}
		rule.RuleSets = items
	}
	if value, exists := raw["geoip"]; exists {
		items, err := presetStringSlice(value, prefix+".geoip", 32)
		if err != nil {
			return err
		}
		for j, code := range items {
			if _, ok := geoIPPresets[code]; !ok {
				return fmt.Errorf("%s: unknown geoip code %q", prefix, code)
			}
			items[j] = code
		}
		rule.GeoIP = items
	}
	if value, exists := raw["ip_is_private"]; exists {
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("%s.ip_is_private must be a boolean", prefix)
		}
	}
	return nil
}

func presetStringSlice(value any, field string, limit int) ([]string, error) {
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("%s must be an array of strings", field)
	}
	if len(items) > limit {
		return nil, fmt.Errorf("%s accepts at most %d values", field, limit)
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok || strings.TrimSpace(text) == "" {
			return nil, fmt.Errorf("%s values must be non-empty strings", field)
		}
		values = append(values, strings.ToLower(strings.TrimSpace(text)))
	}
	return values, nil
}

func validateDomainSuffix(value string) error {
	if value == "" || len(value) > 253 || strings.ContainsAny(value, "/:*?@[]\\") {
		return fmt.Errorf("domains_suffix contains invalid domain %q", value)
	}
	for _, label := range strings.Split(value, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("domains_suffix contains invalid domain %q", value)
		}
		for _, r := range label {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
				continue
			}
			return fmt.Errorf("domains_suffix contains invalid domain %q", value)
		}
	}
	return nil
}

// ruleNeedsDNS reports whether the rule evaluates destination IPs, which
// requires resolving domain-based connections before IP matchers run.
func ruleNeedsDNS(rule RuleSetRule) bool {
	return len(rule.GeoIP) > 0 || len(rule.IPCIDR) > 0 || rule.IPIsPrivate
}

// ExitOutbound carries one resolved ruleset exit target for Render: a managed
// exit node (Exit + DialAddress; Render builds the protocol-client outbound
// with relay credentials) or a pre-built external-route outbound (custom line).
type ExitOutbound struct {
	Target        ExitTarget
	Reject        bool // A configured exit that must reject matching traffic.
	EntryServerID int64
	Exit          Node
	DialAddress   string
	Outbound      map[string]any
}

func exitTargetKey(t ExitTarget) string {
	return fmt.Sprintf("%s:%d:%d:%s", t.Type, t.NodeID, t.CustomNodeID, t.EntryKey)
}

// Key exposes the dedupe key of one exit target (used by render and callers
// assembling exit lists) so identity comparisons never drift.
func (t ExitTarget) Key() string {
	return exitTargetKey(t)
}

func exitOutboundTag(t ExitTarget) string {
	switch t.Type {
	case ExitManaged:
		return "exit-managed-" + strconv.FormatInt(t.NodeID, 10)
	case ExitCustom:
		return "exit-custom-" + strconv.FormatInt(t.CustomNodeID, 10) + "-" + t.EntryKey
	default:
		return "exit-" + string(t.Type)
	}
}

// RuleSetRender is one applicable routing ruleset for the server being
// rendered: InboundTags carries the entry inbounds whose effective policy is
// this ruleset (first enabled ruleset in position order containing the node).
type RuleSetRender struct {
	RulesetID   int64
	InboundTags []string
	DefaultExit ExitTarget
	Rules       []RuleSetRule
}

// renderExitOutbound builds the protocol-client outbound for one managed exit
// target. Custom targets never reach here (their Outbound is pre-built).
func renderExitOutbound(appKey []byte, e ExitOutbound, tag string) (map[string]any, error) {
	if strings.TrimSpace(e.DialAddress) == "" {
		return nil, fmt.Errorf("%w: node %d: missing exit dial address", ErrUnrenderable, e.Exit.ID)
	}
	switch e.Exit.Protocol {
	case ProtocolShadowsocks:
		return renderShadowsocksOutbound(appKey, e, tag)
	case ProtocolVLESS, ProtocolTrojan, ProtocolVMess:
		return renderStreamOutbound(appKey, e, tag)
	case ProtocolHysteria2:
		return renderHysteria2Outbound(appKey, e, tag)
	case ProtocolAnyTLS:
		return renderAnyTLSOutbound(appKey, e, tag)
	case ProtocolSocks:
		return renderSOCKSOutbound(appKey, e, tag)
	case ProtocolHTTP, ProtocolNaive:
		return renderHTTPOutbound(appKey, e, tag)
	case ProtocolSnell:
		return renderSnellOutbound(appKey, e, tag)
	default:
		return nil, fmt.Errorf("%w: node %d: unknown protocol %q", ErrUnrenderable, e.Exit.ID, e.Exit.Protocol)
	}
}

func renderCustomOutbound(outbound map[string]any, tag string) map[string]any {
	clone := maps.Clone(outbound)
	clone["tag"] = tag

	// sing-box 1.14.12 defaults WSS Host to the TLS server name. Preserve
	// the previous dial address and port for existing virtual host routes.
	transport := SettingMap(outbound, "transport")
	if transport["type"] != "ws" || SettingMap(outbound, "tls")["enabled"] != true {
		return clone
	}
	headers := SettingMap(transport, "headers")
	hostKey := "Host"
	for key, value := range headers {
		if strings.EqualFold(key, "Host") {
			if value != "" {
				return clone
			}
			hostKey = key
		}
	}
	server := SettingString(outbound, "server")
	port, ok := settingInt(outbound, "server_port")
	if !ok || server == "" {
		return clone
	}
	if addr, err := netip.ParseAddr(strings.Trim(server, "[]")); err == nil {
		server = addr.String()
	}
	// Do not modify the original transport or its headers.
	transport = maps.Clone(transport)
	withHost := make(map[string]any, len(headers)+1)
	maps.Copy(withHost, headers)
	withHost[hostKey] = net.JoinHostPort(server, strconv.FormatInt(port, 10))
	transport["headers"] = withHost
	clone["transport"] = transport
	return clone
}
