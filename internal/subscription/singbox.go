package subscription

import (
	"encoding/json"
	"fmt"
	"strings"

	"vps-node/internal/singbox"
)

const DefaultSingBoxTemplate = `{
  "log": {
    "level": "info",
    "timestamp": true
  },
  "dns": {
    "servers": [
      {
        "type": "https",
        "tag": "dns-remote",
        "server": "1.1.1.1",
        "detour": "Proxy"
      },
      {
        "type": "https",
        "tag": "dns-direct",
        "server": "223.5.5.5"
      },
      {
        "type": "local",
        "tag": "dns-local"
      }
    ],
    "rules": [
      {
        "rule_set": [
          "geosite-cn"
        ],
        "server": "dns-direct"
      }
    ],
    "final": "dns-remote",
    "strategy": "prefer_ipv4"
  },
  "inbounds": [
    {
      "type": "tun",
      "tag": "tun-in",
      "address": [
        "172.19.0.1/30",
        "fdfe:dcba:9876::1/126"
      ],
      "auto_route": true,
      "strict_route": true
    }
  ],
  "outbounds": [
    {
      "type": "selector",
      "tag": "Proxy",
      "outbounds": [
        "AutoSelect",
        "__ALL_PROXIES__",
        "direct"
      ]
    },
    {
      "type": "urltest",
      "tag": "AutoSelect",
      "outbounds": [
        "__ALL_PROXIES__"
      ],
      "url": "https://www.gstatic.com/generate_204",
      "interval": "5m",
      "tolerance": 50
    },
    {
      "type": "selector",
      "tag": "OpenAI",
      "outbounds": [
        "Proxy",
        "__ALL_PROXIES__"
      ]
    },
    {
      "type": "direct",
      "tag": "direct"
    }
  ],
  "route": {
    "auto_detect_interface": true,
    "default_domain_resolver": "dns-direct",
    "final": "Proxy",
    "rules": [
      {
        "action": "sniff"
      },
      {
        "protocol": "dns",
        "action": "hijack-dns"
      },
      {
        "ip_is_private": true,
        "outbound": "direct"
      },
      {
        "rule_set": [
          "geosite-category-ads-all"
        ],
        "action": "reject"
      },
      {
        "rule_set": [
          "geosite-openai"
        ],
        "outbound": "OpenAI"
      },
      {
        "rule_set": [
          "geosite-cn",
          "geoip-cn"
        ],
        "outbound": "direct"
      }
    ],
    "rule_set": [
      {
        "type": "remote",
        "tag": "geosite-category-ads-all",
        "format": "binary",
        "url": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/category-ads-all.srs",
        "download_detour": "direct"
      },
      {
        "type": "remote",
        "tag": "geosite-openai",
        "format": "binary",
        "url": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/openai.srs",
        "download_detour": "direct"
      },
      {
        "type": "remote",
        "tag": "geosite-cn",
        "format": "binary",
        "url": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geosite/cn.srs",
        "download_detour": "direct"
      },
      {
        "type": "remote",
        "tag": "geoip-cn",
        "format": "binary",
        "url": "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/sing/geo/geoip/cn.srs",
        "download_detour": "direct"
      }
    ]
  },
  "experimental": {
    "cache_file": {
      "enabled": true
    }
  }
}
`

var allowedSingBoxTopLevel = map[string]bool{
	"log":          true,
	"dns":          true,
	"inbounds":     true,
	"outbounds":    true,
	"route":        true,
	"experimental": true,
	"ntp":          true,
}

var allowedSingBoxTemplateOutboundTypes = map[string]bool{
	"selector": true,
	"urltest":  true,
	"direct":   true,
	"block":    true,
}

var singBoxPlaceholders = map[string]string{
	"__ALL_PROXIES__":         "all",
	"__SHADOWSOCKS_PROXIES__": singbox.ProtocolShadowsocks,
	"__VLESS_PROXIES__":       singbox.ProtocolVLESS,
	"__TROJAN_PROXIES__":      singbox.ProtocolTrojan,
	"__VMESS_PROXIES__":       singbox.ProtocolVMess,
	"__NAIVE_PROXIES__":       singbox.ProtocolNaive,
	"__HYSTERIA2_PROXIES__":   singbox.ProtocolHysteria2,
	"__ANYTLS_PROXIES__":      singbox.ProtocolAnyTLS,
	"__SOCKS_PROXIES__":       singbox.ProtocolSocks,
	"__HTTP_PROXIES__":        singbox.ProtocolHTTP,
	"__SNELL_PROXIES__":       singbox.ProtocolSnell,
}

// ValidateSingBoxTemplate checks that text is a safe sing-box JSON profile
// template: only allowed top-level keys, no exposed control APIs in
// experimental, and valid group/direct outbounds with known placeholders.
func ValidateSingBoxTemplate(text string) error {
	var config map[string]any
	if err := json.Unmarshal([]byte(text), &config); err != nil {
		return fmt.Errorf("invalid sing-box JSON template: %w", err)
	}
	if len(config) == 0 {
		return fmt.Errorf("sing-box template must be a non-empty JSON object")
	}
	for key := range config {
		if !allowedSingBoxTopLevel[key] {
			return fmt.Errorf("sing-box template field %q is not allowed", key)
		}
	}
	if exp, ok := config["experimental"]; ok && exp != nil {
		expMap, ok := exp.(map[string]any)
		if !ok {
			return fmt.Errorf("sing-box template experimental must be an object")
		}
		for key := range expMap {
			lower := strings.ToLower(key)
			if lower == "clash_api" || lower == "v2ray_api" {
				return fmt.Errorf("sing-box template experimental.%s is not allowed", key)
			}
		}
	}
	_, _, err := expandSingBoxOutbounds(config, nil, nil, true)
	return err
}

// RenderSingBoxFilteredMerged renders a native sing-box JSON client profile
// combining managed nodes (including NaiveProxy and IPv6 variants) and custom
// node sources (share links and upstream Clash proxies converted into sing-box
// outbounds).
func RenderSingBoxFilteredMerged(
	appKey []byte,
	user User,
	template string,
	nodes []Node,
	custom []CustomSource,
	onSkip func(Node, error),
	onSkipCustom func(sourceID int64, item string, err error),
) ([]byte, error) {
	body, _, err := RenderSingBoxFilteredCounted(appKey, user, template, nodes, custom, onSkip, onSkipCustom)
	return body, err
}

// RenderSingBoxFilteredCounted counts emitted entries after filtering and IPv6 expansion.
func RenderSingBoxFilteredCounted(
	appKey []byte,
	user User,
	template string,
	nodes []Node,
	custom []CustomSource,
	onSkip func(Node, error),
	onSkipCustom func(sourceID int64, item string, err error),
) ([]byte, int, error) {
	if err := ValidateSingBoxTemplate(template); err != nil {
		return nil, 0, err
	}
	var config map[string]any
	if err := json.Unmarshal([]byte(template), &config); err != nil {
		return nil, 0, err
	}

	usedTags := reservedSingBoxTags(config)
	dynamicOutbounds := make([]map[string]any, 0, len(nodes))
	names := map[string][]string{"all": {}}

	for _, n := range expandNodes(nodes) {
		outbound, err := renderSingBoxOutbound(appKey, user, n)
		if err != nil {
			if onSkip != nil {
				onSkip(n, err)
			}
			continue
		}
		tag := uniqueProxyName(usedTags, n.Name, n.ID)
		outbound["tag"] = tag
		dynamicOutbounds = append(dynamicOutbounds, outbound)
		names["all"] = append(names["all"], tag)
		names[n.Protocol] = append(names[n.Protocol], tag)
	}

	for _, source := range custom {
		for _, outbound := range renderCustomSingBoxOutbounds(source, usedTags, onSkipCustom) {
			tag, _ := outbound["tag"].(string)
			dynamicOutbounds = append(dynamicOutbounds, outbound)
			names["all"] = append(names["all"], tag)
		}
	}

	outbounds, _, err := expandSingBoxOutbounds(config, dynamicOutbounds, names, false)
	if err != nil {
		return nil, 0, err
	}
	config["outbounds"] = outbounds
	body, err := json.MarshalIndent(config, "", "  ")
	return body, len(dynamicOutbounds), err
}

func reservedSingBoxTags(config map[string]any) map[string]bool {
	used := map[string]bool{
		"direct": true,
		"block":  true,
	}
	raw, _ := config["outbounds"].([]any)
	for _, item := range raw {
		if m, ok := item.(map[string]any); ok {
			if tag, _ := m["tag"].(string); tag != "" {
				used[tag] = true
			}
		}
	}
	return used
}

func expandSingBoxOutbounds(
	config map[string]any,
	dynamic []map[string]any,
	names map[string][]string,
	validating bool,
) ([]any, bool, error) {
	raw, ok := config["outbounds"]
	if !ok {
		return nil, false, fmt.Errorf("sing-box template requires outbounds")
	}
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return nil, false, fmt.Errorf("sing-box template outbounds must be a non-empty array")
	}

	tags := map[string]bool{}
	directTag := ""
	for i, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, false, fmt.Errorf("outbounds[%d] must be an object", i)
		}
		tag, _ := m["tag"].(string)
		if tag == "" || tags[tag] {
			return nil, false, fmt.Errorf("outbound tags must be non-empty and unique")
		}
		typ, _ := m["type"].(string)
		if !allowedSingBoxTemplateOutboundTypes[typ] {
			return nil, false, fmt.Errorf("sing-box template outbound type %q is not allowed", typ)
		}
		tags[tag] = true
		if typ == "direct" && directTag == "" {
			directTag = tag
		}
	}

	needFallbackDirect := false
	result := make([]any, 0, len(list)+len(dynamic)+1)
	for _, item := range list {
		m := item.(map[string]any)
		typ, _ := m["type"].(string)
		if typ != "selector" && typ != "urltest" {
			result = append(result, m)
			continue
		}
		rawMembers, ok := m["outbounds"].([]any)
		if !ok || len(rawMembers) == 0 {
			return nil, false, fmt.Errorf("outbound group %q requires non-empty outbounds", m["tag"])
		}
		expanded := make([]string, 0, len(rawMembers))
		seen := make(map[string]bool, len(rawMembers))
		appendUnique := func(tag string) {
			if tag == "" || seen[tag] {
				return
			}
			seen[tag] = true
			expanded = append(expanded, tag)
		}
		for _, rawMember := range rawMembers {
			member, ok := rawMember.(string)
			if !ok || member == "" {
				return nil, false, fmt.Errorf("outbound group %q entries must be non-empty strings", m["tag"])
			}
			if kind, found := singBoxPlaceholders[member]; found {
				if !validating {
					for _, dynTag := range names[kind] {
						appendUnique(dynTag)
					}
				}
				continue
			}
			if strings.HasPrefix(member, "__") && strings.HasSuffix(member, "__") {
				return nil, false, fmt.Errorf("unknown sing-box proxy placeholder %q", member)
			}
			if !tags[member] {
				return nil, false, fmt.Errorf("outbound group %q references unknown outbound %q", m["tag"], member)
			}
			appendUnique(member)
		}
		if defVal, hasDefault := m["default"]; hasDefault {
			defStr, ok := defVal.(string)
			if !ok {
				return nil, false, fmt.Errorf("outbound group %q default must be a string", m["tag"])
			}
			if defStr != "" && !tags[defStr] {
				return nil, false, fmt.Errorf("outbound group %q default references unknown outbound %q", m["tag"], defStr)
			}
		}
		if !validating {
			if len(expanded) == 0 {
				fallback := directTag
				if fallback == "" {
					fallback = "direct"
					needFallbackDirect = true
				}
				expanded = append(expanded, fallback)
			}
			if defStr, _ := m["default"].(string); defStr != "" {
				found := false
				for _, entry := range expanded {
					if entry == defStr {
						found = true
						break
					}
				}
				if !found {
					delete(m, "default")
				}
			}
			m["outbounds"] = expanded
		}
		result = append(result, m)
	}

	if !validating {
		if needFallbackDirect {
			result = append(result, map[string]any{"type": "direct", "tag": "direct"})
		}
		for _, outbound := range dynamic {
			result = append(result, outbound)
		}
	}
	return result, needFallbackDirect, nil
}

func renderSingBoxOutbound(appKey []byte, user User, n Node) (map[string]any, error) {
	switch n.Protocol {
	case singbox.ProtocolShadowsocks:
		cipher := singbox.SettingString(n.Settings, "cipher")
		password, err := ssClientPassword(appKey, n, user.UUID, cipher)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"type":        singbox.ProtocolShadowsocks,
			"server":      n.Address,
			"server_port": n.Port,
			"method":      cipher,
			"password":    password,
		}, nil

	case singbox.ProtocolVLESS, singbox.ProtocolTrojan, singbox.ProtocolVMess:
		return renderSingBoxStreamOutbound(user, n)

	case singbox.ProtocolNaive:
		serverName := singbox.SettingString(singbox.SettingMap(n.Settings, "tls"), "server_name")
		if serverName == "" {
			return nil, fmt.Errorf("naive node %d has no server name", n.ID)
		}
		out := map[string]any{
			"type":        singbox.ProtocolNaive,
			"server":      n.Address,
			"server_port": n.Port,
			"username":    singbox.NameForUser(user.ID),
			"password":    user.UUID,
			"tls": map[string]any{
				"enabled":     true,
				"server_name": serverName,
			},
		}
		if singbox.NaiveNetwork(n.Settings) == "udp" {
			out["quic"] = true
		}
		return out, nil

	case singbox.ProtocolHysteria2:
		serverName := singbox.SettingString(singbox.SettingMap(n.Settings, "tls"), "server_name")
		if serverName == "" {
			return nil, fmt.Errorf("hysteria2 node %d has no server name", n.ID)
		}
		tlsCfg := map[string]any{
			"enabled":     true,
			"server_name": serverName,
		}
		if tlsAllowInsecure(n) {
			tlsCfg["insecure"] = true
		}
		out := map[string]any{
			"type":        singbox.ProtocolHysteria2,
			"server":      n.Address,
			"server_port": n.Port,
			"password":    user.UUID,
			"tls":         tlsCfg,
		}
		obfs := singbox.SettingMap(n.Settings, "obfs")
		if obfsPassword := singbox.SettingString(obfs, "password"); obfsPassword != "" && obfsEnabled(obfs) {
			out["obfs"] = map[string]any{
				"type":     "salamander",
				"password": obfsPassword,
			}
		}
		if hopPorts := singbox.SettingString(n.Settings, "hop_interval"); hopPorts != "" {
			if converted := toSingBoxPortRange(hopPorts); converted != "" {
				out["server_ports"] = []string{converted}
			}
		}
		return out, nil

	case singbox.ProtocolAnyTLS:
		serverName := singbox.SettingString(singbox.SettingMap(n.Settings, "tls"), "server_name")
		if serverName == "" {
			return nil, fmt.Errorf("anytls node %d has no server name", n.ID)
		}
		tlsCfg := map[string]any{
			"enabled":     true,
			"server_name": serverName,
		}
		if tlsAllowInsecure(n) {
			tlsCfg["insecure"] = true
		}
		return map[string]any{
			"type":        singbox.ProtocolAnyTLS,
			"server":      n.Address,
			"server_port": n.Port,
			"password":    user.UUID,
			"tls":         tlsCfg,
		}, nil

	case singbox.ProtocolSocks:
		return map[string]any{
			"type":        singbox.ProtocolSocks,
			"server":      n.Address,
			"server_port": n.Port,
			"username":    singbox.NameForUser(user.ID),
			"password":    user.UUID,
		}, nil

	case singbox.ProtocolHTTP:
		out := map[string]any{
			"type":        singbox.ProtocolHTTP,
			"server":      n.Address,
			"server_port": n.Port,
			"username":    singbox.NameForUser(user.ID),
			"password":    user.UUID,
		}
		tlsSettings := singbox.SettingMap(n.Settings, "tls")
		serverName := singbox.SettingString(tlsSettings, "server_name")
		if serverName != "" || singbox.SettingString(n.Secret, "certificate") != "" {
			tlsCfg := map[string]any{"enabled": true}
			if serverName != "" {
				tlsCfg["server_name"] = serverName
			}
			if allow, _ := tlsSettings["allow_insecure"].(bool); allow {
				tlsCfg["insecure"] = true
			}
			out["tls"] = tlsCfg
		}
		return out, nil

	case singbox.ProtocolSnell:
		psk := singbox.SettingString(n.Secret, "psk")
		if psk == "" {
			return nil, fmt.Errorf("snell node %d has no psk", n.ID)
		}
		out := map[string]any{
			"type":        singbox.ProtocolSnell,
			"server":      n.Address,
			"server_port": n.Port,
			"version":     6,
			"psk":         psk,
			"userkey":     user.UUID,
		}
		if mode := snellMode(n); mode != "" && mode != singbox.SnellModeDefault {
			out["mode"] = mode
		}
		return out, nil

	default:
		return nil, fmt.Errorf("unsupported protocol %q", n.Protocol)
	}
}

func renderSingBoxStreamOutbound(user User, n Node) (map[string]any, error) {
	out := map[string]any{
		"type":        n.Protocol,
		"server":      n.Address,
		"server_port": n.Port,
	}
	switch n.Protocol {
	case singbox.ProtocolTrojan:
		out["password"] = user.UUID
	case singbox.ProtocolVMess:
		out["uuid"] = user.UUID
		out["security"] = "auto"
		out["alter_id"] = 0
	case singbox.ProtocolVLESS:
		out["uuid"] = user.UUID
		if flow := singbox.VLESSFlow(n.Settings); flow != "" {
			out["flow"] = flow
		}
	}

	network := singbox.SettingString(n.Settings, "network")
	opts := singbox.SettingMap(n.Settings, "network_settings")
	switch network {
	case "", "tcp":
	case "ws":
		transport := map[string]any{"type": "ws"}
		if path := singbox.SettingString(opts, "path"); path != "" {
			transport["path"] = path
		}
		if host := singbox.SettingString(opts, "host"); host != "" {
			transport["headers"] = map[string]string{"Host": host}
		}
		out["transport"] = transport
	case "httpupgrade":
		transport := map[string]any{"type": "httpupgrade"}
		if path := singbox.SettingString(opts, "path"); path != "" {
			transport["path"] = path
		}
		if host := singbox.SettingString(opts, "host"); host != "" {
			transport["host"] = host
		}
		out["transport"] = transport
	case "grpc":
		transport := map[string]any{"type": "grpc"}
		if svc := singbox.SettingString(opts, "service_name"); svc != "" {
			transport["service_name"] = svc
		}
		out["transport"] = transport
	default:
		return nil, fmt.Errorf("unknown transport %q", network)
	}

	if n.Protocol == singbox.ProtocolVLESS {
		switch singbox.VLESSMode(n.Settings) {
		case singbox.VLESSPlain:
			return out, nil
		case singbox.VLESSReality:
			reality := singbox.SettingMap(n.Settings, "reality_settings")
			serverName := singbox.SettingString(reality, "server_name")
			if serverName == "" {
				return nil, fmt.Errorf("vless node %d has no server name", n.ID)
			}
			publicKey := singbox.SettingString(reality, "public_key")
			if publicKey == "" {
				derived, err := singbox.RealityPublicKey(singbox.SettingString(n.Secret, "private_key"))
				if err != nil {
					return nil, err
				}
				publicKey = derived
			}
			realityOut := map[string]any{
				"enabled":    true,
				"public_key": publicKey,
			}
			if shortID := singbox.SettingString(reality, "short_id"); shortID != "" {
				realityOut["short_id"] = shortID
			}
			out["tls"] = map[string]any{
				"enabled":     true,
				"server_name": serverName,
				"utls":        map[string]any{"enabled": true, "fingerprint": "chrome"},
				"reality":     realityOut,
			}
			return out, nil
		}
	}

	tlsSettings := singbox.StreamTLS(n.Protocol, n.Settings)
	if n.Protocol == singbox.ProtocolVMess && tlsSettings == nil {
		return out, nil
	}
	serverName := singbox.SettingString(tlsSettings, "server_name")
	if serverName == "" {
		return nil, fmt.Errorf("%s node %d has no TLS server name", n.Protocol, n.ID)
	}
	tlsCfg := map[string]any{
		"enabled":     true,
		"server_name": serverName,
	}
	if allow, _ := tlsSettings["allow_insecure"].(bool); allow {
		tlsCfg["insecure"] = true
	}
	out["tls"] = tlsCfg
	return out, nil
}

func renderCustomSingBoxOutbounds(
	source CustomSource,
	usedTags map[string]bool,
	onSkip func(sourceID int64, item string, err error),
) []map[string]any {
	outbounds := []map[string]any{}
	convert := func(proxy map[string]any, label string) {
		outbound, err := customProxyToSingBoxOutbound(proxy)
		if err != nil {
			if onSkip != nil {
				onSkip(source.ID, label, err)
			}
			return
		}
		name, _ := proxy["name"].(string)
		if name == "" {
			if onSkip != nil {
				onSkip(source.ID, label, fmt.Errorf("upstream proxy without a name"))
			}
			return
		}
		outbound["tag"] = uniqueProxyName(usedTags, name, source.ID)
		outbounds = append(outbounds, outbound)
	}
	for _, link := range source.Links {
		proxy, err := ParseShareURI(link)
		if err != nil {
			if onSkip != nil {
				onSkip(source.ID, link, err)
			}
			continue
		}
		convert(proxy, link)
	}
	for i, proxy := range source.Proxies {
		convert(proxy, proxyLabel(proxy, i))
	}
	return outbounds
}

func customProxyToSingBoxOutbound(proxy map[string]any) (map[string]any, error) {
	outbound, err := singbox.ProxyToOutbound(proxy)
	if err != nil {
		return nil, err
	}
	if outbound["type"] == singbox.ProtocolHysteria2 {
		if ports := singbox.SettingString(proxy, "ports"); ports != "" {
			if converted := toSingBoxPortRange(ports); converted != "" {
				outbound["server_ports"] = []string{converted}
			}
		}
	}
	return outbound, nil
}

// toSingBoxPortRange converts a Clash/panel port hopping range ("start-end")
// into sing-box's colon-separated format ("start:end").
func toSingBoxPortRange(hop string) string {
	start, end, ok := strings.Cut(strings.TrimSpace(hop), "-")
	if !ok || start == "" || end == "" || strings.Contains(end, "-") {
		return ""
	}
	return start + ":" + end
}
