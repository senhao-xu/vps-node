package subscription

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
	"vps-node/internal/singbox"
)

const DefaultClashMetaTemplate = `mixed-port: 7890
allow-lan: true
bind-address: "*"
mode: rule
log-level: info
ipv6: false
unified-delay: true
tcp-concurrent: true
find-process-mode: strict
dns:
  enable: true
  listen: 0.0.0.0:1053
  ipv6: false
  prefer-h3: false
  respect-rules: true
  use-hosts: true
  use-system-hosts: true
  cache-algorithm: arc
  cache-size: 8192
  enhanced-mode: fake-ip
  fake-ip-range: 198.18.0.1/16
  fake-ip-filter:
    - geosite:private
    - "*.lan"
    - "*.qq.com"
    - "*.qpic.cn"
    - "*.qlogo.cn"
    - "*.weixin.qq.com"
    - "*.wechat.com"
    - "*.push.apple.com"
    - "*.apple.com"
    - "*.icloud.com"
    - "*.mzstatic.com"
    - www.msftconnecttest.com
    - www.msftncsi.com
    - dns.msftncsi.com
    - "*.msftconnecttest.com"
    - "*.msftncsi.com"
    - "*.windows.com"
    - "*.onedrive.live.com"
  default-nameserver:
    - 223.5.5.5
    - 119.29.29.29
  nameserver:
    - https://cloudflare-dns.com/dns-query#Proxy
    - https://dns.google/dns-query#Proxy
  proxy-server-nameserver:
    - https://223.5.5.5/dns-query
    - https://doh.pub/dns-query
  direct-nameserver:
    - https://223.5.5.5/dns-query
    - https://doh.pub/dns-query
  direct-nameserver-follow-policy: true
  nameserver-policy:
    geosite:cn:
      - https://223.5.5.5/dns-query
      - https://doh.pub/dns-query
    geosite:tencent:
      - https://223.5.5.5/dns-query
      - https://doh.pub/dns-query
    geosite:apple-cn:
      - https://223.5.5.5/dns-query
    geosite:microsoft@cn:
      - https://223.5.5.5/dns-query
    geosite:onedrive:
      - https://223.5.5.5/dns-query
  fallback:
    - https://cloudflare-dns.com/dns-query#Proxy
    - https://dns.google/dns-query#Proxy
  fallback-filter:
    geoip: true
    geoip-code: CN
tun:
  enable: true
  stack: gvisor
  auto-route: true
  auto-detect-interface: true
  strict-route: true
  dns-hijack:
    - any:53
  mtu: 1500
proxy-groups:
  - name: AutoSelect
    type: url-test
    url: http://www.gstatic.com/generate_204
    interval: 300
    proxies:
      - __ALL_PROXIES__
  - name: Proxy
    type: select
    proxies:
      - AutoSelect
      - __ALL_PROXIES__
  - name: OpenAi
    type: select
    proxies:
      - __ALL_PROXIES__
  - name: Others
    type: select
    proxies:
      - Proxy
      - DIRECT
rules:
  - GEOSITE,private,DIRECT
  - GEOIP,private,DIRECT,no-resolve
  - GEOIP,lan,DIRECT,no-resolve
  - PROCESS-NAME,Weixin.exe,DIRECT
  - PROCESS-NAME,WeChat.exe,DIRECT
  - GEOSITE,category-ads-all,REJECT
  - GEOSITE,tencent,DIRECT
  - GEOSITE,openai,OpenAi
  - GEOSITE,anthropic,OpenAi
  - GEOSITE,cursor,OpenAi
  - DOMAIN-SUFFIX,models.dev,OpenAi
  - GEOSITE,huggingface,Proxy
  - GEOSITE,category-ai-!cn,OpenAi
  - GEOSITE,category-scholar-!cn,Proxy
  - GEOSITE,google,Proxy
  - GEOSITE,youtube,Proxy
  - GEOSITE,github,Proxy
  - GEOSITE,twitter,Proxy
  - GEOSITE,pixiv,Proxy
  - GEOSITE,discord,Proxy
  - GEOSITE,wallhaven,Proxy
  - GEOSITE,onedrive,DIRECT
  - GEOSITE,microsoft,DIRECT
  - GEOSITE,apple-cn,DIRECT
  - GEOSITE,steam@cn,DIRECT
  - GEOSITE,category-games@cn,DIRECT
  - GEOSITE,geolocation-cn,DIRECT
  - DOMAIN-SUFFIX,ipwho.is,Proxy
  - DOMAIN-SUFFIX,ipapi.co,Proxy
  - DOMAIN-SUFFIX,aloxaf.com,Proxy
  - GEOSITE,geolocation-!cn,Proxy
  - GEOSITE,cn,DIRECT
  - GEOIP,telegram,Proxy,no-resolve
  - GEOIP,google,Proxy,no-resolve
  - GEOIP,CN,DIRECT
  - MATCH,Others
`

type Node struct {
	ID           int64
	Name         string
	Protocol     string
	Address      string
	IPv6Address  string
	IPv6Settings map[string]any // Optional override when only one address family supports hopping.
	Port         int
	Settings     map[string]any
	Secret       map[string]any
}

// User carries the subscriber identity used to derive per-user credentials.
// UUID drives every protocol except socks, whose sing-box inbound
// authenticates with the username u-<id> instead.
type User struct {
	ID   int64
	UUID string
}

// expandIPv6 returns the render targets for a node: the node itself plus, when
// an IPv6 address is configured, a second entry for that address.
// Both entries share the sing-box inbound, so
// traffic and logs stay attributed to the same node.
func expandIPv6(n Node) []Node {
	if n.IPv6Address == "" || n.IPv6Address == n.Address {
		return []Node{n}
	}
	v6 := n
	v6.Address = n.IPv6Address
	if n.IPv6Settings != nil {
		v6.Settings = n.IPv6Settings
	}
	v6.Name = n.Name + "-v6"
	v6.IPv6Address = ""
	return []Node{n, v6}
}

func expandNodes(nodes []Node) []Node {
	out := make([]Node, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, expandIPv6(n)...)
	}
	return out
}

func RenderGeneral(appKey []byte, user User, nodes []Node) (string, error) {
	links := make([]string, 0, len(nodes))
	for _, node := range expandNodes(nodes) {
		link, err := renderURI(appKey, user, node)
		if err != nil {
			return "", err
		}
		links = append(links, link)
	}
	return base64.StdEncoding.EncodeToString([]byte(strings.Join(links, "\n"))), nil
}

// RenderNodeLinks renders one node's share link(s) for a user, expanding the
// IPv6 variant when the node advertises one. Unlike the subscription renderers
// it surfaces the render error instead of skipping, so the caller can report a
// node that cannot be shared (unknown protocol or missing required settings).
func RenderNodeLinks(appKey []byte, user User, node Node) ([]string, error) {
	links := make([]string, 0, 2)
	for _, n := range expandIPv6(node) {
		link, err := renderURI(appKey, user, n)
		if err != nil {
			return nil, err
		}
		links = append(links, link)
	}
	return links, nil
}

// CustomSource is one administrator-maintained external node source merged
// into subscription output after the managed nodes. Links are share URIs
// (one per entry); Proxies are Clash proxy mappings lifted from an upstream
// Clash subscription. Per-entry authorization is applied by the caller
// (customSourcesForUser) while building the source, so the render functions
// stay pure and an unfiltered source keeps the legacy "all entries" behavior.
type CustomSource struct {
	ID      int64
	Name    string
	Links   []string
	Proxies []map[string]any
}

// RenderGeneralLinks renders each node's share link, skipping nodes that
// cannot be rendered (reported via onSkip) so a single broken node does not
// break the whole subscription.
func RenderGeneralLinks(appKey []byte, user User, nodes []Node, onSkip func(Node, error)) string {
	return RenderGeneralLinksMerged(appKey, user, nodes, nil, onSkip, nil)
}

// RenderGeneralLinksMerged behaves like RenderGeneralLinks and then appends
// the custom sources: share links verbatim (including lines that would not
// parse — general clients ignore them), and Clash proxies re-encoded as share
// links so link-only clients see every entry. Proxies that cannot be encoded
// (unsupported type or missing fields) are reported via onSkipCustom.
func RenderGeneralLinksMerged(appKey []byte, user User, nodes []Node, custom []CustomSource, onSkip func(Node, error), onSkipCustom func(sourceID int64, item string, err error)) string {
	body, _ := RenderGeneralLinksCounted(appKey, user, nodes, custom, onSkip, onSkipCustom)
	return body
}

// RenderGeneralLinksCounted counts emitted entries after filtering and IPv6 expansion.
func RenderGeneralLinksCounted(appKey []byte, user User, nodes []Node, custom []CustomSource, onSkip func(Node, error), onSkipCustom func(sourceID int64, item string, err error)) (string, int) {
	links := make([]string, 0, len(nodes))
	for _, node := range expandNodes(nodes) {
		link, err := renderURI(appKey, user, node)
		if err != nil {
			if onSkip != nil {
				onSkip(node, err)
			}
			continue
		}
		links = append(links, link)
	}
	for _, source := range custom {
		links = append(links, source.Links...)
		for i, proxy := range source.Proxies {
			link, err := RenderProxyShareLink(proxy)
			if err != nil {
				if onSkipCustom != nil {
					onSkipCustom(source.ID, proxyLabel(proxy, i), err)
				}
				continue
			}
			links = append(links, link)
		}
	}
	return base64.StdEncoding.EncodeToString([]byte(strings.Join(links, "\n"))), len(links)
}

// RenderClashFiltered assembles the Clash Meta config from the renderable
// nodes, skipping broken nodes (reported via onSkip).
func RenderClashFiltered(appKey []byte, user User, template string, nodes []Node, onSkip func(Node, error)) ([]byte, error) {
	return RenderClashFilteredMerged(appKey, user, template, nodes, nil, onSkip, nil)
}

// RenderClashFilteredMerged behaves like RenderClashFiltered and then merges
// custom sources: share links are parsed into Clash proxies (unparseable
// lines are skipped and reported via onSkipCustom), upstream proxies are
// appended as-is. Custom proxy names colliding with an earlier name are
// suffixed with the source id so Clash proxy names stay unique. Custom
// proxies join the __ALL_PROXIES__ group only.
func RenderClashFilteredMerged(appKey []byte, user User, template string, nodes []Node, custom []CustomSource, onSkip func(Node, error), onSkipCustom func(sourceID int64, item string, err error)) ([]byte, error) {
	body, _, err := RenderClashFilteredCounted(appKey, user, template, nodes, custom, onSkip, onSkipCustom)
	return body, err
}

// RenderClashFilteredCounted counts emitted entries after filtering and IPv6 expansion.
func RenderClashFilteredCounted(appKey []byte, user User, template string, nodes []Node, custom []CustomSource, onSkip func(Node, error), onSkipCustom func(sourceID int64, item string, err error)) ([]byte, int, error) {
	proxies := make([]map[string]any, 0, len(nodes))
	names := map[string][]string{"all": {}}
	usedNames := reservedClashNames(template)
	for _, n := range expandNodes(nodes) {
		// Mihomo has no NaiveProxy adapter. Keep it in the general subscription.
		if n.Protocol == singbox.ProtocolNaive {
			continue
		}
		proxy, err := renderProxy(appKey, user, n)
		if err != nil {
			if onSkip != nil {
				onSkip(n, err)
			}
			continue
		}
		name := uniqueProxyName(usedNames, n.Name, n.ID)
		proxy["name"] = name
		proxies = append(proxies, proxy)
		names["all"] = append(names["all"], name)
		names[n.Protocol] = append(names[n.Protocol], name)
	}
	for _, source := range custom {
		for _, proxy := range renderCustomProxies(source, usedNames, onSkipCustom) {
			proxies = append(proxies, proxy)
			name, _ := proxy["name"].(string)
			names["all"] = append(names["all"], name)
		}
	}
	body, err := assembleClash(template, proxies, names)
	return body, len(proxies), err
}

func reservedClashNames(template string) map[string]bool {
	used := map[string]bool{
		"DIRECT": true,
		"REJECT": true,
		"PASS":   true,
	}
	var config map[string]any
	if err := yaml.Unmarshal([]byte(template), &config); err != nil {
		return used
	}
	groups, _ := config["proxy-groups"].([]any)
	for _, rawGroup := range groups {
		if group, ok := rawGroup.(map[string]any); ok {
			if name, _ := group["name"].(string); name != "" {
				used[name] = true
			}
		}
	}
	return used
}

// RenderCustomProxies converts one source's links and upstream proxies into
// Clash proxy maps, renaming each to a name unique within that source.
// Unparseable/nameless items are reported via onSkip (nil is allowed).
func RenderCustomProxies(source CustomSource, onSkip func(sourceID int64, item string, err error)) []map[string]any {
	return renderCustomProxies(source, map[string]bool{}, onSkip)
}

// renderCustomProxies is the shared conversion behind RenderCustomProxies and
// the merged subscription renderer. The merged path passes the node/source-wide
// used-name set so custom proxy names stay unique across managed nodes and
// earlier sources; the single-source export passes a fresh set.
func renderCustomProxies(source CustomSource, usedNames map[string]bool, onSkip func(sourceID int64, item string, err error)) []map[string]any {
	proxies := []map[string]any{}
	for _, link := range source.Links {
		proxy, err := ParseShareURI(link)
		if proxy["type"] == singbox.ProtocolNaive {
			err = fmt.Errorf("Clash does not support NaiveProxy")
		}
		if err != nil {
			if onSkip != nil {
				onSkip(source.ID, link, err)
			}
			continue
		}
		name, _ := proxy["name"].(string)
		name = uniqueProxyName(usedNames, name, source.ID)
		proxy["name"] = name
		proxies = append(proxies, proxy)
	}
	for i, proxy := range source.Proxies {
		if proxy["type"] == singbox.ProtocolNaive {
			if onSkip != nil {
				onSkip(source.ID, proxyLabel(proxy, i), fmt.Errorf("Clash does not support NaiveProxy"))
			}
			continue
		}
		name, _ := proxy["name"].(string)
		if name == "" {
			if onSkip != nil {
				onSkip(source.ID, "proxy #"+strconv.Itoa(i), fmt.Errorf("upstream proxy without a name"))
			}
			continue
		}
		cloned := make(map[string]any, len(proxy))
		for k, v := range proxy {
			cloned[k] = v
		}
		name = uniqueProxyName(usedNames, name, source.ID)
		cloned["name"] = name
		proxies = append(proxies, cloned)
	}
	return proxies
}

// RenderProxiesFragment marshals Clash proxy maps into a YAML `proxies:`
// fragment with each proxy on a single flow-style line; an empty input renders
// an empty sequence.
func RenderProxiesFragment(proxies []map[string]any) ([]byte, error) {
	seq := &yaml.Node{Kind: yaml.SequenceNode}
	for _, proxy := range proxies {
		item, err := orderedProxyMapping(proxy, []string{
			"name", "type", "server", "port", "uuid", "alterId", "cipher", "udp",
			"flow", "encryption", "tls", "skip-cert-verify", "servername",
			"reality-opts", "client-fingerprint", "network",
		})
		if err != nil {
			return nil, err
		}
		seq.Content = append(seq.Content, item)
	}
	root := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
		{Kind: yaml.ScalarNode, Value: "proxies"},
		seq,
	}}
	return yaml.Marshal(root)
}

func orderedProxyMapping(proxy map[string]any, preferred []string) (*yaml.Node, error) {
	item, err := orderedYAMLMapping(proxy, preferred)
	if err != nil {
		return nil, err
	}
	if reality, ok := proxy["reality-opts"].(map[string]any); ok {
		ordered, err := orderedYAMLMapping(reality, []string{"public-key", "short-id"})
		if err != nil {
			return nil, err
		}
		for i := 0; i < len(item.Content); i += 2 {
			if item.Content[i].Value == "reality-opts" {
				item.Content[i+1] = ordered
				break
			}
		}
	}
	return item, nil
}

func orderedYAMLMapping(values map[string]any, preferred []string) (*yaml.Node, error) {
	keys := make([]string, 0, len(values))
	seen := make(map[string]bool, len(preferred))
	for _, key := range preferred {
		if _, ok := values[key]; ok {
			keys = append(keys, key)
			seen[key] = true
		}
	}
	remaining := make([]string, 0, len(values)-len(keys))
	for key := range values {
		if !seen[key] {
			remaining = append(remaining, key)
		}
	}
	sort.Strings(remaining)
	keys = append(keys, remaining...)

	node := &yaml.Node{Kind: yaml.MappingNode, Style: yaml.FlowStyle}
	for _, key := range keys {
		keyNode := &yaml.Node{Kind: yaml.ScalarNode, Value: key}
		valueNode := &yaml.Node{}
		if err := valueNode.Encode(values[key]); err != nil {
			return nil, err
		}
		node.Content = append(node.Content, keyNode, valueNode)
	}
	return node, nil
}

// uniqueProxyName returns name, or "<name> <sourceID>" (with a numeric tie
// breaker) when name is already taken.
func uniqueProxyName(used map[string]bool, name string, sourceID int64) string {
	if !used[name] {
		used[name] = true
		return name
	}
	candidate := name + " " + strconv.FormatInt(sourceID, 10)
	for i := 2; used[candidate]; i++ {
		candidate = name + " " + strconv.FormatInt(sourceID, 10) + "-" + strconv.Itoa(i)
	}
	used[candidate] = true
	return candidate
}

func renderURI(appKey []byte, user User, n Node) (string, error) {
	host := net.JoinHostPort(n.Address, strconv.Itoa(n.Port))
	name := url.PathEscape(n.Name)
	switch n.Protocol {
	case singbox.ProtocolShadowsocks:
		cipher := singbox.SettingString(n.Settings, "cipher")
		password, err := ssClientPassword(appKey, n, user.UUID, cipher)
		if err != nil {
			return "", err
		}
		credential := base64.RawURLEncoding.EncodeToString([]byte(cipher + ":" + password))
		return "ss://" + credential + "@" + host + "#" + name, nil
	case singbox.ProtocolVLESS, singbox.ProtocolTrojan, singbox.ProtocolVMess, singbox.ProtocolNaive:
		proxy, err := renderProxy(appKey, user, n)
		if err != nil {
			return "", err
		}
		return RenderProxyShareLink(proxy)
	case singbox.ProtocolHysteria2:
		serverName := singbox.SettingString(singbox.SettingMap(n.Settings, "tls"), "server_name")
		if serverName == "" {
			return "", fmt.Errorf("hysteria2 node %d has no server name", n.ID)
		}
		q := url.Values{"sni": {serverName}}
		if tlsAllowInsecure(n) {
			q.Set("insecure", "1")
		}
		obfs := singbox.SettingMap(n.Settings, "obfs")
		if obfsPassword := singbox.SettingString(obfs, "password"); obfsPassword != "" && obfsEnabled(obfs) {
			q.Set("obfs", "salamander")
			q.Set("obfs-password", obfsPassword)
		}
		if hopPorts := singbox.SettingString(n.Settings, "hop_interval"); hopPorts != "" {
			q.Set("mport", hopPorts)
		}
		query := q.Encode()
		// pinSHA256 carries openssl-style colons, which are legal unencoded in
		// a query string but broken by Encode's %3A for lenient URI parsers.
		if tlsAllowInsecure(n) {
			if fingerprint := certFingerprint(n); fingerprint != "" {
				query += "&pinSHA256=" + fingerprint
			}
		}
		return "hysteria2://" + url.PathEscape(user.UUID) + "@" + host + "?" + query + "#" + name, nil
	case singbox.ProtocolAnyTLS:
		serverName := singbox.SettingString(singbox.SettingMap(n.Settings, "tls"), "server_name")
		if serverName == "" {
			return "", fmt.Errorf("anytls node %d has no server name", n.ID)
		}
		q := url.Values{"sni": {serverName}}
		if tlsAllowInsecure(n) {
			q.Set("insecure", "1")
		}
		return "anytls://" + url.PathEscape(user.UUID) + "@" + host + "?" + q.Encode() + "#" + name, nil
	case singbox.ProtocolSocks:
		credential := base64.RawURLEncoding.EncodeToString([]byte(singbox.NameForUser(user.ID) + ":" + user.UUID))
		return "socks://" + credential + "@" + host + "#" + name, nil
	case singbox.ProtocolHTTP:
		// HTTP proxy clients expect plaintext `user:pass` userinfo (base64url
		// userinfo, as used by socks, is not parsable as a proxy).
		userinfo := url.UserPassword(singbox.NameForUser(user.ID), user.UUID).String()
		link := "http://" + userinfo + "@" + host
		if query := httpTLSQuery(n); query != "" {
			link += "?" + query
		}
		return link + "#" + name, nil
	case singbox.ProtocolSnell:
		// Panel extension of the Potatso-style snell URI: `userkey` selects the
		// multi-user identity on sing-box/mihomo v6 clients (no official spec).
		psk := singbox.SettingString(n.Secret, "psk")
		if psk == "" {
			return "", fmt.Errorf("snell node %d has no psk", n.ID)
		}
		q := url.Values{"version": {"6"}, "mode": {snellMode(n)}, "userkey": {user.UUID}}
		return "snell://" + url.User(psk).String() + "@" + host + "?" + q.Encode() + "#" + name, nil
	default:
		return "", fmt.Errorf("unsupported protocol %q", n.Protocol)
	}
}

// snellMode resolves the configured v6 mode; an unset value is sing-box's
// default.
func snellMode(n Node) string {
	mode := singbox.SettingString(n.Settings, "mode")
	if mode == "" {
		return singbox.SnellModeDefault
	}
	return mode
}

var allowedTopLevel = map[string]bool{
	"mixed-port": true, "allow-lan": true, "bind-address": true, "mode": true, "log-level": true, "ipv6": true,
	"unified-delay": true, "tcp-concurrent": true, "find-process-mode": true,
	"global-client-fingerprint": true, "dns": true, "proxy-groups": true, "proxies": true, "rules": true,
	"rule-providers":  true,
	"proxy-providers": true, "listeners": true, "tun": true, "external-controller": true,
	"external-controller-tls": true, "secret": true, "authentication": true, "skip-auth-prefixes": true,
	"script": true,
}

// replacedTopLevel fields are accepted so a full Clash config can be pasted
// verbatim, but are rebuilt from panel-generated values during assembly.
// droppedTopLevel fields are accepted for paste compatibility, then removed
// before rendering because they would expose control-plane or resource-fetching
// capabilities to every subscriber. Neither set has its contents validated.
var replacedTopLevel = map[string]bool{
	"proxy-groups": true, "proxies": true,
}

var droppedTopLevel = map[string]bool{
	"proxy-providers": true, "listeners": true, "external-controller": true,
	"external-controller-tls": true, "secret": true, "authentication": true, "skip-auth-prefixes": true,
	"script": true,
}

var forbiddenRecursive = map[string]bool{
	"proxies": true, "proxy-providers": true, "listeners": true, "tun": true, "external-controller": true,
	"external-controller-tls": true, "secret": true, "authentication": true, "skip-auth-prefixes": true,
	"script": true, "path": true, "url": true, "header": true, "headers": true,
}

func ValidateTemplate(text string) error {
	var config map[string]any
	if err := yaml.Unmarshal([]byte(text), &config); err != nil {
		return fmt.Errorf("invalid Clash Meta YAML: %w", err)
	}
	if len(config) == 0 {
		return fmt.Errorf("Clash Meta template must be a non-empty mapping")
	}
	for key, value := range config {
		if !allowedTopLevel[key] {
			return fmt.Errorf("Clash Meta template field %q is not allowed", key)
		}
		if !replacedTopLevel[key] && !droppedTopLevel[key] && hasForbidden(value) {
			return fmt.Errorf("Clash Meta template field %q contains a forbidden capability", key)
		}
	}
	_, err := expandGroups(config, nil, true)
	return err
}

func hasForbidden(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			if forbiddenRecursive[strings.ToLower(key)] || hasForbidden(child) {
				return true
			}
		}
	case map[any]any:
		for key, child := range v {
			if forbiddenRecursive[strings.ToLower(fmt.Sprint(key))] || hasForbidden(child) {
				return true
			}
		}
	case []any:
		for _, child := range v {
			if hasForbidden(child) {
				return true
			}
		}
	}
	return false
}

func RenderClash(appKey []byte, user User, template string, nodes []Node) ([]byte, error) {
	proxies := make([]map[string]any, 0, len(nodes))
	names := map[string][]string{"all": {}}
	usedNames := reservedClashNames(template)
	for _, n := range expandNodes(nodes) {
		// Mihomo has no NaiveProxy adapter. Keep it in the general subscription.
		if n.Protocol == singbox.ProtocolNaive {
			continue
		}
		proxy, err := renderProxy(appKey, user, n)
		if err != nil {
			return nil, err
		}
		name := uniqueProxyName(usedNames, n.Name, n.ID)
		proxy["name"] = name
		proxies = append(proxies, proxy)
		names["all"] = append(names["all"], name)
		names[n.Protocol] = append(names[n.Protocol], name)
	}
	return assembleClash(template, proxies, names)
}

func assembleClash(template string, proxies []map[string]any, names map[string][]string) ([]byte, error) {
	var config map[string]any
	if err := yaml.Unmarshal([]byte(template), &config); err != nil {
		return nil, err
	}
	if err := ValidateTemplate(template); err != nil {
		return nil, err
	}
	groups, err := expandGroups(config, names, false)
	if err != nil {
		return nil, err
	}
	for key := range config {
		if droppedTopLevel[key] {
			delete(config, key)
		}
	}
	config["proxy-groups"] = groups
	return marshalClash(config, proxies)
}

func renderProxy(appKey []byte, user User, n Node) (map[string]any, error) {
	p := map[string]any{"name": n.Name, "server": n.Address, "port": n.Port, "type": n.Protocol}
	switch n.Protocol {
	case singbox.ProtocolShadowsocks:
		p["type"] = "ss"
		cipher := singbox.SettingString(n.Settings, "cipher")
		password, err := ssClientPassword(appKey, n, user.UUID, cipher)
		if err != nil {
			return nil, err
		}
		p["cipher"], p["password"], p["udp"] = cipher, password, true
	case singbox.ProtocolVLESS, singbox.ProtocolTrojan, singbox.ProtocolVMess:
		return renderStreamProxy(p, user, n)
	case singbox.ProtocolNaive:
		p["username"] = singbox.NameForUser(user.ID)
		p["password"] = user.UUID
		p["sni"] = singbox.SettingString(singbox.SettingMap(n.Settings, "tls"), "server_name")
		p["network"] = singbox.NaiveNetwork(n.Settings)
	case singbox.ProtocolHysteria2:
		serverName := singbox.SettingString(singbox.SettingMap(n.Settings, "tls"), "server_name")
		if serverName == "" {
			return nil, fmt.Errorf("hysteria2 node %d has no server name", n.ID)
		}
		p["password"], p["sni"] = user.UUID, serverName
		p["skip-cert-verify"] = tlsAllowInsecure(n)
		if tlsAllowInsecure(n) {
			if fingerprint := certFingerprint(n); fingerprint != "" {
				p["fingerprint"] = fingerprint
			}
		}
		obfs := singbox.SettingMap(n.Settings, "obfs")
		if obfsPassword := singbox.SettingString(obfs, "password"); obfsPassword != "" && obfsEnabled(obfs) {
			p["obfs"] = "salamander"
			p["obfs-password"] = obfsPassword
		}
		if hopPorts := singbox.SettingString(n.Settings, "hop_interval"); hopPorts != "" {
			p["ports"] = hopPorts
		}
	case singbox.ProtocolAnyTLS:
		serverName := singbox.SettingString(singbox.SettingMap(n.Settings, "tls"), "server_name")
		if serverName == "" {
			return nil, fmt.Errorf("anytls node %d has no server name", n.ID)
		}
		p["password"], p["sni"] = user.UUID, serverName
		p["skip-cert-verify"] = tlsAllowInsecure(n)
		p["udp"] = true
	case singbox.ProtocolSocks:
		p["type"] = "socks5"
		p["username"] = singbox.NameForUser(user.ID)
		p["password"] = user.UUID
		p["udp"] = true
	case singbox.ProtocolHTTP:
		// Clash Meta type is `http` (same string as the panel protocol).
		p["username"] = singbox.NameForUser(user.ID)
		p["password"] = user.UUID
		p["udp"] = true
		tls := singbox.SettingMap(n.Settings, "tls")
		serverName := singbox.SettingString(tls, "server_name")
		if serverName != "" || singbox.SettingString(n.Secret, "certificate") != "" {
			p["tls"] = true
			if serverName != "" {
				p["sni"] = serverName
			}
			insecure := false
			if v, ok := tls["allow_insecure"].(bool); ok {
				insecure = v
			}
			p["skip-cert-verify"] = insecure
		}
	case singbox.ProtocolSnell:
		psk := singbox.SettingString(n.Secret, "psk")
		if psk == "" {
			return nil, fmt.Errorf("snell node %d has no psk", n.ID)
		}
		p["psk"] = psk
		p["version"] = 6
		p["userkey"] = user.UUID
		p["mode"] = snellMode(n)
		p["udp"] = true
	default:
		return nil, fmt.Errorf("unsupported protocol %q", n.Protocol)
	}
	return p, nil
}

// tlsAllowInsecure reads the client-side tls.allow_insecure flag so hy2 and
// anytls subscriptions can propagate the admin's certificate-verification
// choice (the http branch applies the same setting).
func tlsAllowInsecure(n Node) bool {
	tls := singbox.SettingMap(n.Settings, "tls")
	allow, _ := tls["allow_insecure"].(bool)
	return allow
}

// certFingerprint returns the leaf certificate's SHA-256 fingerprint in the
// uppercase colon-separated hex form (openssl style), or "" when the node has
// no parseable stored certificate. Hysteria2 clients pin this via the
// pinSHA256 URI parameter / Clash fingerprint field, keeping verification
// strict even when insecure is set for older clients.
func certFingerprint(n Node) string {
	certificate := singbox.SettingString(n.Secret, "certificate")
	if certificate == "" {
		return ""
	}
	block, _ := pem.Decode([]byte(certificate))
	if block == nil {
		return ""
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(cert.Raw)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

// httpTLSQuery returns the optional TLS query string for an HTTP proxy share
// link; an empty result means a plaintext proxy.
func httpTLSQuery(n Node) string {
	tls := singbox.SettingMap(n.Settings, "tls")
	serverName := singbox.SettingString(tls, "server_name")
	if serverName == "" && singbox.SettingString(n.Secret, "certificate") == "" {
		return ""
	}
	q := url.Values{"tls": {"1"}}
	if serverName != "" {
		q.Set("sni", serverName)
	}
	if v, ok := tls["allow_insecure"].(bool); ok && v {
		q.Set("allowInsecure", "1")
	}
	return q.Encode()
}

func ssClientPassword(appKey []byte, n Node, userUUID, cipher string) (string, error) {
	userKey, err := singbox.DeriveSSPassword(appKey, n.ID, userUUID, cipher)
	if err != nil {
		return "", err
	}
	if !singbox.IsSS2022(cipher) {
		return combineSSClientPassword(cipher, "", userKey), nil
	}
	serverKey := singbox.SettingString(n.Secret, "password")
	if serverKey == "" {
		if serverKey, err = singbox.DeriveSSServerPassword(appKey, n.ID, cipher); err != nil {
			return "", err
		}
	}
	return combineSSClientPassword(cipher, serverKey, userKey), nil
}

func combineSSClientPassword(cipher, serverKey, userKey string) string {
	return singbox.CombineSSClientPassword(cipher, serverKey, userKey)
}

func obfsEnabled(obfs map[string]any) bool {
	if v, ok := obfs["open"].(bool); ok {
		return v
	}
	return true
}

func expandGroups(config map[string]any, names map[string][]string, validating bool) ([]any, error) {
	raw, ok := config["proxy-groups"]
	if !ok {
		return nil, fmt.Errorf("Clash Meta template requires proxy-groups")
	}
	groups, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("proxy-groups must be a sequence")
	}
	groupNames := map[string]bool{}
	for _, rawGroup := range groups {
		group, ok := rawGroup.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("proxy-groups entries must be mappings")
		}
		name, _ := group["name"].(string)
		if name == "" || groupNames[name] {
			return nil, fmt.Errorf("proxy group names must be non-empty and unique")
		}
		groupNames[name] = true
		for key := range group {
			if key != "name" && key != "type" && key != "proxies" && key != "url" && key != "interval" && key != "tolerance" && key != "lazy" && key != "disable-udp" {
				return nil, fmt.Errorf("proxy group field %q is not allowed", key)
			}
		}
	}
	placeholders := map[string]string{
		"__ALL_PROXIES__":         "all",
		"__SHADOWSOCKS_PROXIES__": singbox.ProtocolShadowsocks,
		"__VLESS_PROXIES__":       singbox.ProtocolVLESS,
		"__TROJAN_PROXIES__":      singbox.ProtocolTrojan,
		"__VMESS_PROXIES__":       singbox.ProtocolVMess,
		"__HYSTERIA2_PROXIES__":   singbox.ProtocolHysteria2,
		"__ANYTLS_PROXIES__":      singbox.ProtocolAnyTLS,
		"__SOCKS_PROXIES__":       singbox.ProtocolSocks,
		"__HTTP_PROXIES__":        singbox.ProtocolHTTP,
		"__SNELL_PROXIES__":       singbox.ProtocolSnell,
	}
	for _, rawGroup := range groups {
		group := rawGroup.(map[string]any)
		items, ok := group["proxies"].([]any)
		if !ok {
			return nil, fmt.Errorf("proxy group %q requires proxies", group["name"])
		}
		expanded := []any{}
		for _, item := range items {
			name, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("proxy group entries must be strings")
			}
			if kind, found := placeholders[name]; found {
				if !validating {
					for _, dynamic := range names[kind] {
						expanded = append(expanded, dynamic)
					}
				}
				continue
			}
			if strings.HasPrefix(name, "__") && strings.HasSuffix(name, "__") {
				return nil, fmt.Errorf("unknown proxy placeholder %q", name)
			}
			if !groupNames[name] && name != "DIRECT" && name != "REJECT" {
				return nil, fmt.Errorf("proxy group references unknown target %q", name)
			}
			expanded = append(expanded, name)
		}
		group["proxies"] = expanded
	}
	return groups, nil
}
