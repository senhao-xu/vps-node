package singbox

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

// ProxyToOutbound converts a Clash Meta (mihomo) proxy mapping into a sing-box
// outbound mapping without a tag. It is the client-side counterpart of the
// share-link importer and is used to dial an external custom-node line as a
// chain exit. Unsupported types or missing required fields return an error so
// the caller can fall back to a direct outbound instead of failing the whole
// config.
func ProxyToOutbound(proxy map[string]any) (map[string]any, error) {
	clashType := SettingString(proxy, "type")
	server := SettingString(proxy, "server")
	port, ok := settingInt(proxy, "port")
	if server == "" || !ok || port < 1 || port > 65535 {
		return nil, fmt.Errorf("%w: custom proxy has no valid server/port", ErrUnrenderable)
	}
	switch clashType {
	case "ss":
		return shadowsocksProxyOutbound(proxy, server, int(port))
	case "vless":
		return vlessProxyOutbound(proxy, server, int(port))
	case "naive":
		if proxyBool(proxy, "skip-cert-verify") {
			return nil, fmt.Errorf("%w: NaiveProxy requires certificate verification", ErrUnrenderable)
		}
		network := SettingString(proxy, "network")
		if network != "" && network != "tcp" && network != "udp" {
			return nil, fmt.Errorf("%w: unsupported NaiveProxy network %q", ErrUnrenderable, network)
		}
		tls := map[string]any{"enabled": true}
		if name := proxyServerName(proxy); name != "" {
			tls["server_name"] = name
		}
		return map[string]any{"type": ProtocolNaive, "server": server, "server_port": port,
			"username": settingScalarString(proxy, "username"), "password": settingScalarString(proxy, "password"),
			"quic": network == "udp", "tls": tls}, nil
	case "trojan":
		return trojanProxyOutbound(proxy, server, int(port))
	case "vmess":
		return vmessProxyOutbound(proxy, server, int(port))
	case "hysteria2":
		return hysteria2ProxyOutbound(proxy, server, int(port))
	case "anytls":
		return anytlsProxyOutbound(proxy, server, int(port))
	case "snell":
		return snellProxyOutbound(proxy, server, int(port))
	case "socks5":
		return socksProxyOutbound(proxy, server, int(port))
	case "http":
		return httpProxyOutbound(proxy, server, int(port))
	default:
		return nil, fmt.Errorf("%w: unsupported custom proxy type %q", ErrUnrenderable, clashType)
	}
}

// OutboundSupported reports whether a Clash proxy type can be rendered into a
// sing-box chain outbound. The API uses it to grey out unsupported entries.
func OutboundSupported(clashType string) bool {
	switch clashType {
	case "ss", "vless", "trojan", "vmess", "naive", "hysteria2", "anytls", "snell", "socks5", "http":
		return true
	default:
		return false
	}
}

// clashSSCiphers mirrors the AEAD methods the embedded sing-box shadowsocks
// client accepts; anything else fails at box.New and must be rejected here so
// the chain degrades to direct instead.
var clashSSCiphers = map[string]bool{
	"aes-128-gcm":             true,
	"aes-256-gcm":             true,
	"chacha20-ietf-poly1305":  true,
	"xchacha20-ietf-poly1305": true,
	SSMethod2022Aes128Gcm:     true,
	SSMethod2022Aes256Gcm:     true,
	SSMethod2022Chacha20:      true,
	"none":                    true,
}

// vmessCiphers mirrors the security values the embedded sing-box vmess client
// accepts.
var vmessCiphers = map[string]bool{
	"auto":              true,
	"none":              true,
	"zero":              true,
	"aes-128-cfb":       true,
	"aes-128-gcm":       true,
	"chacha20-poly1305": true,
}

// vlessFlows are the flow values sing-box vless clients accept.
const vlessFlowVision = "xtls-rprx-vision"

// uTLSClients mirrors the sing-box uTLS fingerprint enum (loose subset).
var uTLSClients = map[string]bool{
	"chrome": true, "firefox": true, "safari": true, "ios": true, "android": true,
	"edge": true, "360": true, "qq": true, "random": true, "randomized": true,
}

// snellV6Modes mirrors snellv6.ParseMode of the pinned sing-snell version.
var snellV6Modes = map[string]bool{
	"": true, "default": true, SnellModeUnshaped: true, SnellModeUnsafeRaw: true,
}

// snellV4ObfsModes mirrors snellprotocol.ParseObfsMode (case-insensitive).
var snellV4ObfsModes = map[string]bool{
	"": true, "none": true, "http": true, "tls": true,
}

func shadowsocksProxyOutbound(proxy map[string]any, server string, port int) (map[string]any, error) {
	if plugin := SettingString(proxy, "plugin"); plugin != "" {
		return nil, fmt.Errorf("%w: unsupported ss plugin %q", ErrUnrenderable, plugin)
	}
	method := SettingString(proxy, "cipher")
	password := settingScalarString(proxy, "password")
	if method == "" || password == "" {
		return nil, fmt.Errorf("%w: ss proxy requires cipher and password", ErrUnrenderable)
	}
	if !clashSSCiphers[method] {
		return nil, fmt.Errorf("%w: unsupported ss cipher %q", ErrUnrenderable, method)
	}
	if IsSS2022(method) {
		if err := validateSS2022Password(method, password); err != nil {
			return nil, err
		}
	}
	return map[string]any{
		"type":        ProtocolShadowsocks,
		"server":      server,
		"server_port": port,
		"method":      method,
		"password":    password,
	}, nil
}

func validateSS2022Password(method, password string) error {
	keyLen, ok := ssKeyLens[method]
	if !ok {
		return fmt.Errorf("%w: unsupported ss2022 cipher %q", ErrUnrenderable, method)
	}
	if method == SSMethod2022Chacha20 && strings.Contains(password, ":") {
		return fmt.Errorf("%w: %s does not support multi-key passwords", ErrUnrenderable, method)
	}
	segments := strings.Split(password, ":")
	for _, seg := range segments {
		raw, err := base64.StdEncoding.DecodeString(seg)
		if err != nil || len(raw) != keyLen {
			return fmt.Errorf("%w: invalid %s password key (must be standard base64 of %d bytes)", ErrUnrenderable, method, keyLen)
		}
	}
	return nil
}

func vlessProxyOutbound(proxy map[string]any, server string, port int) (map[string]any, error) {
	uuid := SettingString(proxy, "uuid")
	if uuid == "" {
		return nil, fmt.Errorf("%w: vless proxy requires uuid", ErrUnrenderable)
	}
	outbound := map[string]any{
		"type":        ProtocolVLESS,
		"server":      server,
		"server_port": port,
		"uuid":        uuid,
	}
	if flow := SettingString(proxy, "flow"); flow != "" {
		if flow != vlessFlowVision {
			return nil, fmt.Errorf("%w: unsupported vless flow %q", ErrUnrenderable, flow)
		}
		outbound["flow"] = flow
	}
	tls, err := v2rayTLS(proxy)
	if err != nil {
		return nil, err
	}
	if tls != nil {
		outbound["tls"] = tls
	}
	transport, err := v2rayTransport(proxy)
	if err != nil {
		return nil, err
	}
	if transport != nil {
		outbound["transport"] = transport
	}
	return outbound, nil
}

func trojanProxyOutbound(proxy map[string]any, server string, port int) (map[string]any, error) {
	password := settingScalarString(proxy, "password")
	if password == "" {
		return nil, fmt.Errorf("%w: trojan proxy requires password", ErrUnrenderable)
	}
	tls := map[string]any{"enabled": true}
	if serverName := proxyServerName(proxy); serverName != "" {
		tls["server_name"] = serverName
	}
	if proxyBool(proxy, "skip-cert-verify") {
		tls["insecure"] = true
	}
	outbound := map[string]any{
		"type":        "trojan",
		"server":      server,
		"server_port": port,
		"password":    password,
		"tls":         tls,
	}
	transport, err := v2rayTransport(proxy)
	if err != nil {
		return nil, err
	}
	if transport != nil {
		outbound["transport"] = transport
	}
	return outbound, nil
}

func vmessProxyOutbound(proxy map[string]any, server string, port int) (map[string]any, error) {
	uuid := SettingString(proxy, "uuid")
	if uuid == "" {
		return nil, fmt.Errorf("%w: vmess proxy requires uuid", ErrUnrenderable)
	}
	security := SettingString(proxy, "cipher")
	if security == "" {
		security = "auto"
	}
	if !vmessCiphers[security] {
		return nil, fmt.Errorf("%w: unsupported vmess cipher %q", ErrUnrenderable, security)
	}
	outbound := map[string]any{
		"type":        "vmess",
		"server":      server,
		"server_port": port,
		"uuid":        uuid,
		"security":    security,
	}
	if alterID, ok := settingInt(proxy, "alterId"); ok {
		outbound["alter_id"] = int(alterID)
	} else if alterID, ok := settingInt(proxy, "alter-id"); ok {
		outbound["alter_id"] = int(alterID)
	}
	tls, err := v2rayTLS(proxy)
	if err != nil {
		return nil, err
	}
	if tls != nil {
		outbound["tls"] = tls
	}
	transport, err := v2rayTransport(proxy)
	if err != nil {
		return nil, err
	}
	if transport != nil {
		outbound["transport"] = transport
	}
	return outbound, nil
}

func hysteria2ProxyOutbound(proxy map[string]any, server string, port int) (map[string]any, error) {
	password := settingScalarString(proxy, "password")
	if password == "" {
		return nil, fmt.Errorf("%w: hysteria2 proxy requires password", ErrUnrenderable)
	}
	tls := map[string]any{"enabled": true}
	if serverName := proxyServerName(proxy); serverName != "" {
		tls["server_name"] = serverName
	}
	if proxyBool(proxy, "skip-cert-verify") {
		tls["insecure"] = true
	}
	outbound := map[string]any{
		"type":        ProtocolHysteria2,
		"server":      server,
		"server_port": port,
		"password":    password,
		"tls":         tls,
	}
	if obfs := SettingString(proxy, "obfs"); obfs == "salamander" {
		if obfsPassword := settingScalarString(proxy, "obfs-password"); obfsPassword != "" {
			outbound["obfs"] = map[string]any{"type": "salamander", "password": obfsPassword}
		}
	}
	return outbound, nil
}

func anytlsProxyOutbound(proxy map[string]any, server string, port int) (map[string]any, error) {
	password := settingScalarString(proxy, "password")
	if password == "" {
		return nil, fmt.Errorf("%w: anytls proxy requires password", ErrUnrenderable)
	}
	tls := map[string]any{"enabled": true}
	if serverName := proxyServerName(proxy); serverName != "" {
		tls["server_name"] = serverName
	}
	if proxyBool(proxy, "skip-cert-verify") {
		tls["insecure"] = true
	}
	return map[string]any{
		"type":        ProtocolAnyTLS,
		"server":      server,
		"server_port": port,
		"password":    password,
		"tls":         tls,
	}, nil
}

// snellProxyOutbound converts a Clash snell proxy into a sing-box snell
// outbound. Version 4 and 6 are accepted (missing defaults to 4, mihomo's
// default); only v6 carries the mode field, and only v4 carries the obfs
// options.
func snellProxyOutbound(proxy map[string]any, server string, port int) (map[string]any, error) {
	psk := settingScalarString(proxy, "psk")
	if psk == "" {
		return nil, fmt.Errorf("%w: snell proxy requires psk", ErrUnrenderable)
	}
	if len(psk) < 8 {
		return nil, fmt.Errorf("%w: snell psk must be at least 8 bytes", ErrUnrenderable)
	}
	version := 4
	if v, ok := settingInt(proxy, "version"); ok {
		if v != 4 && v != 6 {
			return nil, fmt.Errorf("%w: unsupported snell version %d", ErrUnrenderable, v)
		}
		version = int(v)
	}
	outbound := map[string]any{
		"type":        ProtocolSnell,
		"server":      server,
		"server_port": port,
		"version":     version,
		"psk":         psk,
	}
	if userkey := settingScalarString(proxy, "userkey"); userkey != "" {
		if version == 6 && len(userkey) > 255 {
			return nil, fmt.Errorf("%w: snell v6 userkey exceeds 255 bytes", ErrUnrenderable)
		}
		outbound["userkey"] = userkey
	}
	if proxyBool(proxy, "reuse") {
		outbound["reuse"] = true
	}
	if version == 6 {
		if mode := SettingString(proxy, "mode"); mode != "" {
			if !snellV6Modes[mode] {
				return nil, fmt.Errorf("%w: unsupported snell v6 mode %q", ErrUnrenderable, mode)
			}
			outbound["mode"] = mode
		}
	} else if obfs := SettingMap(proxy, "obfs-opts"); obfs != nil {
		if obfsMode := SettingString(obfs, "mode"); obfsMode != "" {
			if !snellV4ObfsModes[strings.ToLower(obfsMode)] {
				return nil, fmt.Errorf("%w: unsupported snell obfs mode %q", ErrUnrenderable, obfsMode)
			}
			outbound["obfs_mode"] = obfsMode
		}
		if obfsHost := SettingString(obfs, "host"); obfsHost != "" {
			outbound["obfs_host"] = obfsHost
		}
	}
	return outbound, nil
}

func socksProxyOutbound(proxy map[string]any, server string, port int) (map[string]any, error) {
	outbound := map[string]any{
		"type":        ProtocolSocks,
		"server":      server,
		"server_port": port,
	}
	if username := settingScalarString(proxy, "username"); username != "" {
		outbound["username"] = username
	}
	if password := settingScalarString(proxy, "password"); password != "" {
		outbound["password"] = password
	}
	return outbound, nil
}

// httpProxyOutbound converts a Clash `http` proxy into a plaintext HTTP proxy
// outbound, adding a TLS block when the proxy sets `tls: true`.
func httpProxyOutbound(proxy map[string]any, server string, port int) (map[string]any, error) {
	outbound := map[string]any{
		"type":        ProtocolHTTP,
		"server":      server,
		"server_port": port,
	}
	if username := settingScalarString(proxy, "username"); username != "" {
		outbound["username"] = username
	}
	if password := settingScalarString(proxy, "password"); password != "" {
		outbound["password"] = password
	}
	if proxyBool(proxy, "tls") {
		tls := map[string]any{"enabled": true}
		if serverName := proxyServerName(proxy); serverName != "" {
			tls["server_name"] = serverName
		}
		if proxyBool(proxy, "skip-cert-verify") {
			tls["insecure"] = true
		}
		outbound["tls"] = tls
	}
	return outbound, nil
}

// v2rayTLS builds the client TLS block shared by the vless/trojan/vmess
// outbounds. It returns nil when the proxy does not use TLS. Reality options
// map to tls.reality; the server name comes from "servername" (vless) or "sni".
func v2rayTLS(proxy map[string]any) (map[string]any, error) {
	if !proxyBool(proxy, "tls") {
		return nil, nil
	}
	tls := map[string]any{"enabled": true}
	if serverName := proxyServerName(proxy); serverName != "" {
		tls["server_name"] = serverName
	}
	if proxyBool(proxy, "skip-cert-verify") {
		tls["insecure"] = true
	}
	if reality := SettingMap(proxy, "reality-opts"); reality != nil {
		publicKey := SettingString(reality, "public-key")
		if publicKey == "" {
			return nil, fmt.Errorf("%w: reality proxy requires public-key", ErrUnrenderable)
		}
		if key, err := base64.RawURLEncoding.DecodeString(publicKey); err != nil || len(key) != 32 {
			return nil, fmt.Errorf("%w: reality public-key must be a 43-character base64url x25519 key", ErrUnrenderable)
		}
		realityOut := map[string]any{
			"enabled":    true,
			"public_key": publicKey,
		}
		if shortID := settingScalarString(reality, "short-id"); shortID != "" {
			if len(shortID) > 16 {
				return nil, fmt.Errorf("%w: reality short-id must be at most 16 hexadecimal characters", ErrUnrenderable)
			}
			if _, err := hex.DecodeString(shortID); err != nil {
				return nil, fmt.Errorf("%w: reality short-id must be hexadecimal", ErrUnrenderable)
			}
			realityOut["short_id"] = shortID
		}
		tls["reality"] = realityOut
		// sing-box refuses to build a reality client without uTLS (it lives
		// under tls), so attach it using the proxy fingerprint or a default.
		fingerprint := SettingString(proxy, "client-fingerprint")
		if fingerprint == "" {
			fingerprint = "chrome"
		} else if !uTLSClients[fingerprint] {
			return nil, fmt.Errorf("%w: unsupported client-fingerprint %q", ErrUnrenderable, fingerprint)
		}
		tls["utls"] = map[string]any{"enabled": true, "fingerprint": fingerprint}
	}
	return tls, nil
}

// v2rayTransport maps the Clash transport options (network + ws-opts /
// grpc-opts) onto a sing-box v2ray transport. Plain TCP maps to nil.
func v2rayTransport(proxy map[string]any) (map[string]any, error) {
	switch SettingString(proxy, "network") {
	case "ws", "httpupgrade":
		ws := SettingMap(proxy, "ws-opts")
		transport := map[string]any{"type": "ws"}
		if path := SettingString(ws, "path"); path != "" {
			transport["path"] = path
		}
		headers, err := wsHeaders(ws)
		if err != nil {
			return nil, err
		}
		if proxyBool(ws, "v2ray-http-upgrade") || proxy["network"] == "httpupgrade" {
			transport["type"] = "httpupgrade"
			for key, value := range headers {
				if strings.EqualFold(key, "Host") {
					transport["host"] = value
					delete(headers, key)
					break
				}
			}
		}
		if len(headers) > 0 {
			transport["headers"] = headers
		}
		return transport, nil
	case "grpc":
		grpc := SettingMap(proxy, "grpc-opts")
		transport := map[string]any{"type": "grpc"}
		if service := SettingString(grpc, "grpc-service-name"); service != "" {
			transport["service_name"] = service
		}
		return transport, nil
	case "", "tcp":
		return nil, nil
	default:
		return nil, fmt.Errorf("%w: unsupported transport network %q", ErrUnrenderable, SettingString(proxy, "network"))
	}
}

// wsHeaders normalizes ws-opts.headers into a string map: strings pass
// through, numbers and booleans (YAML parse artifacts) stringify, and
// composite values are rejected instead of reaching sing-box as invalid
// header options.
func wsHeaders(ws map[string]any) (map[string]any, error) {
	raw := SettingMap(ws, "headers")
	if len(raw) == 0 {
		return nil, nil
	}
	headers := make(map[string]any, len(raw))
	for key, value := range raw {
		switch v := value.(type) {
		case string:
			headers[key] = v
		case bool:
			headers[key] = strconv.FormatBool(v)
		case int:
			headers[key] = strconv.Itoa(v)
		case int64:
			headers[key] = strconv.FormatInt(v, 10)
		case float64:
			headers[key] = strconv.FormatFloat(v, 'f', -1, 64)
		default:
			return nil, fmt.Errorf("%w: ws-opts header %q is not a scalar value", ErrUnrenderable, key)
		}
	}
	return headers, nil
}

func proxyServerName(proxy map[string]any) string {
	if serverName := SettingString(proxy, "servername"); serverName != "" {
		return serverName
	}
	return SettingString(proxy, "sni")
}

// settingScalarString reads a scalar YAML value as a string. Unquoted numeric
// passwords and usernames arrive from YAML as numbers, so string-only reads
// would silently drop them. Booleans and numbers follow the textual form the
// client expects, nil means absent, and composite values stay unsupported.
func settingScalarString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	switch value := m[key].(type) {
	case string:
		return value
	case bool:
		return strconv.FormatBool(value)
	case int:
		return strconv.Itoa(value)
	case int32:
		return strconv.FormatInt(int64(value), 10)
	case int64:
		return strconv.FormatInt(value, 10)
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	case nil:
		return ""
	default:
		return ""
	}
}

func proxyBool(proxy map[string]any, key string) bool {
	value, _ := proxy[key].(bool)
	return value
}
