package singbox

import (
	"fmt"
	"net/netip"
	"strings"
)

const (
	egressExitWarp   = "warp"
	egressExitDirect = "direct"

	egressDefaultMTU = 1280
)

// egressRuleSetPresets is the allowlist of remote rule-set categories an
// admin may reference. URLs point at MetaCubeX/meta-rules-dat's sing branch
// (.srs binary rule sets consumed natively by sing-box); all entries were
// verified live when the allowlist was written. Anything outside the
// allowlist is rejected — open URLs would let a rule silently route all
// traffic anywhere.
var egressRuleSetPresets = map[string]string{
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

// egressGeoIPPresets mirrors the geosite allowlist for country-code IP rules.
var egressGeoIPPresets = map[string]string{
	"cn": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/cn.srs",
	"us": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/us.srs",
	"jp": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/jp.srs",
	"hk": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/hk.srs",
	"tw": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/tw.srs",
	"sg": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/sg.srs",
}

// EgressRule is one ordered egress rule: the first rule whose matchers hit
// decides the exit; unmatched traffic follows the node's Egress default.
// Matcher fields are OR-ed within a rule (sing-box semantics).
type EgressRule struct {
	Exit          string
	DomainsSuffix []string
	RuleSets      []string
	GeoIP         []string
	IPCIDR        []string
	IPIsPrivate   bool
}

// Egress is the node-level egress policy stored in protocol_settings.egress.
// Empty rules with default_exit "warp" reproduces the unscoped full-tunnel
// mode; an absent Egress on a warp-bound node means full tunnel too.
type Egress struct {
	DefaultExit string
	Rules       []EgressRule
}

// NeedsDNS reports whether any matcher evaluates destination IPs, which
// requires resolving domain-based connections before IP matchers run.
func (e Egress) NeedsDNS() bool {
	for _, rule := range e.Rules {
		if len(rule.GeoIP) > 0 || len(rule.IPCIDR) > 0 || rule.IPIsPrivate {
			return true
		}
	}
	return false
}

func normalizeEgressExit(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case egressExitDirect:
		return egressExitDirect, nil
	case egressExitWarp:
		return egressExitWarp, nil
	default:
		return "", fmt.Errorf("egress exit must be \"direct\" or \"warp\"")
	}
}

// Normalize returns the canonical storage form of a validated policy: presets
// lower-cased, empty matchers dropped, default_exit always present.
func (e Egress) Normalize() map[string]any {
	out := map[string]any{"default_exit": e.DefaultExit}
	if len(e.Rules) == 0 {
		return out
	}
	rules := make([]map[string]any, 0, len(e.Rules))
	for _, rule := range e.Rules {
		item := map[string]any{"exit": rule.Exit}
		if len(rule.DomainsSuffix) > 0 {
			item["domains_suffix"] = rule.DomainsSuffix
		}
		if len(rule.RuleSets) > 0 {
			item["rule_sets"] = rule.RuleSets
		}
		if len(rule.GeoIP) > 0 {
			item["geoip"] = rule.GeoIP
		}
		if len(rule.IPCIDR) > 0 {
			item["ip_cidr"] = rule.IPCIDR
		}
		if rule.IPIsPrivate {
			item["ip_is_private"] = true
		}
		rules = append(rules, item)
	}
	out["rules"] = rules
	return out
}

// ReferencesWarp reports whether the policy ever routes to the WARP exit
// (a rule exit or the default), so callers can enforce the warp-binding
// dependency.
func (e Egress) ReferencesWarp() bool {
	if e.DefaultExit == egressExitWarp {
		return true
	}
	for _, rule := range e.Rules {
		if rule.Exit == egressExitWarp {
			return true
		}
	}
	return false
}

// ParseEgressMap is the map-entry helper used by callers holding a decoded
// settings object; nil yields the zero policy (full tunnel on warp binding).
func ParseEgressMap(raw map[string]any) (Egress, error) {
	if raw == nil {
		return Egress{}, nil
	}
	return ParseEgress(raw)
}

// ParseEgress validates the raw settings value into an Egress policy. Called
// from the settings schema validator, so every problem is an admin-facing
// validation message.
func ParseEgress(raw any) (Egress, error) {
	egress := Egress{DefaultExit: egressExitDirect}
	obj, ok := raw.(map[string]any)
	if !ok {
		return egress, fmt.Errorf("egress must be an object")
	}
	for key := range obj {
		if key != "default_exit" && key != "rules" {
			return egress, fmt.Errorf("unknown egress field %q", key)
		}
	}
	if value, ok := obj["default_exit"]; ok {
		text, ok := value.(string)
		if !ok {
			return egress, fmt.Errorf("egress.default_exit must be a string")
		}
		exit, err := normalizeEgressExit(text)
		if err != nil {
			return egress, err
		}
		egress.DefaultExit = exit
	}
	rawRules := []any{}
	if value, exists := obj["rules"]; exists {
		var ok bool
		rawRules, ok = value.([]any)
		if !ok {
			return egress, fmt.Errorf("egress.rules must be an array")
		}
	}
	if len(rawRules) > 32 {
		return egress, fmt.Errorf("egress rules accept at most 32 entries")
	}
	for i, rawRule := range rawRules {
		ruleObj, ok := rawRule.(map[string]any)
		if !ok {
			return egress, fmt.Errorf("egress rules[%d] must be an object", i)
		}
		for key := range ruleObj {
			switch key {
			case "exit", "domains_suffix", "rule_sets", "geoip", "ip_cidr", "ip_is_private":
			default:
				return egress, fmt.Errorf("egress rules[%d]: unknown field %q", i, key)
			}
		}
		exitValue, exists := ruleObj["exit"]
		exitText, ok := exitValue.(string)
		if !exists || !ok {
			return egress, fmt.Errorf("egress rules[%d].exit must be \"direct\" or \"warp\"", i)
		}
		exit, err := normalizeEgressExit(exitText)
		if err != nil {
			return egress, fmt.Errorf("egress rules[%d]: %w", i, err)
		}
		rule := EgressRule{Exit: exit}
		if value, exists := ruleObj["domains_suffix"]; exists {
			items, err := egressStringSlice(value, fmt.Sprintf("rules[%d].domains_suffix", i), 256)
			if err != nil {
				return egress, err
			}
			for _, item := range items {
				if err := validateEgressDomainSuffix(item); err != nil {
					return egress, fmt.Errorf("egress rules[%d]: %w", i, err)
				}
			}
			rule.DomainsSuffix = items
		}
		if value, exists := ruleObj["ip_cidr"]; exists {
			items, err := egressStringSlice(value, fmt.Sprintf("rules[%d].ip_cidr", i), 256)
			if err != nil {
				return egress, err
			}
			rule.IPCIDR = make([]string, 0, len(items))
			for _, item := range items {
				prefix, err := netip.ParsePrefix(item)
				if err != nil {
					return egress, fmt.Errorf("egress rules[%d].ip_cidr has invalid prefix %q", i, item)
				}
				rule.IPCIDR = append(rule.IPCIDR, prefix.Masked().String())
			}
		}
		if value, exists := ruleObj["rule_sets"]; exists {
			rule.RuleSets, err = egressStringSlice(value, fmt.Sprintf("rules[%d].rule_sets", i), 32)
			if err != nil {
				return egress, err
			}
		}
		if value, exists := ruleObj["geoip"]; exists {
			rule.GeoIP, err = egressStringSlice(value, fmt.Sprintf("rules[%d].geoip", i), 32)
			if err != nil {
				return egress, err
			}
		}
		if value, exists := ruleObj["ip_is_private"]; exists {
			var ok bool
			rule.IPIsPrivate, ok = value.(bool)
			if !ok {
				return egress, fmt.Errorf("egress rules[%d].ip_is_private must be a boolean", i)
			}
		}
		if len(rule.DomainsSuffix)+len(rule.RuleSets)+len(rule.GeoIP)+len(rule.IPCIDR) == 0 && !rule.IPIsPrivate {
			return egress, fmt.Errorf("egress rules[%d] must carry at least one matcher", i)
		}
		for j, name := range rule.RuleSets {
			if _, ok := egressRuleSetPresets[name]; !ok {
				return egress, fmt.Errorf("egress rules[%d]: unknown rule_set preset %q", i, name)
			}
			rule.RuleSets[j] = name
		}
		for j, code := range rule.GeoIP {
			if _, ok := egressGeoIPPresets[code]; !ok {
				return egress, fmt.Errorf("egress rules[%d]: unknown geoip code %q", i, code)
			}
			rule.GeoIP[j] = code
		}
		egress.Rules = append(egress.Rules, rule)
	}
	return egress, nil
}

func egressStringSlice(value any, field string, limit int) ([]string, error) {
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("egress %s must be an array of strings", field)
	}
	if len(items) > limit {
		return nil, fmt.Errorf("egress %s accepts at most %d values", field, limit)
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok || strings.TrimSpace(text) == "" {
			return nil, fmt.Errorf("egress %s values must be non-empty strings", field)
		}
		values = append(values, strings.ToLower(strings.TrimSpace(text)))
	}
	return values, nil
}

func validateEgressDomainSuffix(value string) error {
	if value == "" || len(value) > 253 || strings.ContainsAny(value, "/:*?@[]\\") {
		return fmt.Errorf("egress domains_suffix contains invalid domain %q", value)
	}
	for _, label := range strings.Split(value, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("egress domains_suffix contains invalid domain %q", value)
		}
		for _, r := range label {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
				continue
			}
			return fmt.Errorf("egress domains_suffix contains invalid domain %q", value)
		}
	}
	return nil
}

// renderEgress turns one warp-bound node's egress policy into ordered route
// rules (scoped to the entry inbound, first match wins), shared remote
// rule-set definitions, and a DNS-required flag for IP-based matchers. When
// disabled is true (paused/revoked WARP account), WARP-targeted rules
// fail-close with action "reject" while explicit direct rules stay active.
func renderEgress(entryTag string, egress Egress, warpTag string, disabled bool) (rules []map[string]any, ruleSets []map[string]any, needsDNS bool) {
	needsDNS = egress.NeedsDNS()
	if needsDNS {
		rules = append(rules, map[string]any{
			"inbound": []string{entryTag},
			"action":  "resolve",
		})
	}

	addRuleSet := func(kind, name string) string {
		tag := "egress-" + kind + "-" + name
		for _, existing := range ruleSets {
			if existing["tag"] == tag {
				return tag
			}
		}
		var url string
		if kind == "geosite" {
			url = egressRuleSetPresets[name]
		} else {
			url = egressGeoIPPresets[name]
		}
		ruleSets = append(ruleSets, map[string]any{
			"type":            "remote",
			"tag":             tag,
			"format":          "binary",
			"url":             url,
			"download_detour": "direct",
			"update_interval": "24h",
		})
		return tag
	}

	for _, rule := range egress.Rules {
		item := map[string]any{"inbound": []string{entryTag}}
		if len(rule.DomainsSuffix) > 0 {
			item["domain_suffix"] = rule.DomainsSuffix
		}
		var setTags []string
		if len(rule.RuleSets) > 0 {
			for _, name := range rule.RuleSets {
				setTags = append(setTags, addRuleSet("geosite", name))
			}
		}
		if len(rule.GeoIP) > 0 {
			for _, code := range rule.GeoIP {
				setTags = append(setTags, addRuleSet("geoip", code))
			}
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
		if rule.Exit == egressExitWarp {
			if disabled {
				item["action"] = "reject"
			} else {
				item["outbound"] = warpTag
			}
		} else {
			item["outbound"] = "direct"
		}
		rules = append(rules, item)
	}
	if egress.DefaultExit == egressExitWarp {
		if disabled {
			rules = append(rules, map[string]any{
				"inbound": []string{entryTag},
				"action":  "reject",
			})
		} else {
			rules = append(rules, map[string]any{
				"inbound":  []string{entryTag},
				"outbound": warpTag,
			})
		}
	}
	return rules, ruleSets, needsDNS
}
