package subscription

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

func isValidProxyServer(server string) bool {
	if server == "" {
		return false
	}
	for _, r := range server {
		if r <= 0x1f || r == 0x7f || unicode.IsSpace(r) {
			return false
		}
		switch r {
		case '@', '?', '#', '/':
			return false
		}
	}
	return true
}

func isSafePinSHA256(pin string) bool {
	if pin == "" {
		return false
	}
	for _, r := range pin {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r == ':', r == '-', r == '_', r == '/':
		default:
			return false
		}
	}
	return true
}

// RenderProxyShareLink converts a Clash proxy mapping back into a share link,
// inverting ParseShareURI for the schemes it understands. It is the general
// (base64 links) counterpart of renderCustomProxies: upstream Clash proxies
// become links so link-only clients see every custom entry. Unsupported proxy
// types return an error and the caller skips the entry; the clash-meta output
// still carries them verbatim.
func RenderProxyShareLink(proxy map[string]any) (string, error) {
	server, _ := proxy["server"].(string)
	port, err := looseInt(proxy["port"])
	if err != nil || port < 1 || port > 65535 {
		return "", fmt.Errorf("proxy has no usable port")
	}
	if !isValidProxyServer(server) {
		return "", fmt.Errorf("proxy has invalid server address")
	}
	host := net.JoinHostPort(server, strconv.Itoa(port))
	name := fallbackName(anyToString(proxy["name"]), server, port)
	escapedName := url.PathEscape(name)
	switch proxyType, _ := proxy["type"].(string); proxyType {
	case "ss":
		return renderSSLink(proxy, host, escapedName)
	case "vmess":
		return renderVMessLink(proxy, port, name)
	case "vless":
		return renderVLESSLink(proxy, host, escapedName)
	case "naive":
		scheme := "naive+https"
		if anyToString(proxy["network"]) == "udp" {
			scheme = "naive+quic"
		}
		link := url.URL{Scheme: scheme, Host: host, Fragment: name}
		if username := anyToString(proxy["username"]); username != "" {
			link.User = url.UserPassword(username, anyToString(proxy["password"]))
		}
		if sni := proxyServerName(proxy); sni != "" {
			link.RawQuery = url.Values{"sni": {sni}}.Encode()
		}
		return link.String(), nil
	case "trojan":
		return renderTrojanLink(proxy, host, escapedName)
	case "hysteria2":
		return renderHysteria2Link(proxy, host, escapedName)
	case "anytls":
		return renderAnyTLSLink(proxy, host, escapedName)
	case "socks5":
		return renderSOCKSLink(proxy, host, escapedName)
	case "http":
		return renderHTTPLink(proxy, host, escapedName)
	case "snell":
		return renderSnellLink(proxy, host, escapedName)
	default:
		return "", fmt.Errorf("unsupported proxy type %q", proxyType)
	}
}

func renderSSLink(proxy map[string]any, host, name string) (string, error) {
	cipher := anyToString(proxy["cipher"])
	password := anyToString(proxy["password"])
	if cipher == "" || password == "" {
		return "", fmt.Errorf("ss proxy missing cipher or password")
	}
	credential := base64.RawURLEncoding.EncodeToString([]byte(cipher + ":" + password))
	return "ss://" + credential + "@" + host + "#" + name, nil
}

func renderVMessLink(proxy map[string]any, port int, name string) (string, error) {
	uuid := anyToString(proxy["uuid"])
	if uuid == "" {
		return "", fmt.Errorf("vmess proxy missing uuid")
	}
	cipher := anyToString(proxy["cipher"])
	if cipher == "" {
		cipher = "auto"
	}
	network := anyToString(proxy["network"])
	if network == "" {
		network = "tcp"
	}
	if network != "tcp" && network != "ws" && network != "grpc" && network != "httpupgrade" {
		return "", fmt.Errorf("unsupported vmess network %q", network)
	}
	ws := anyToMap(proxy["ws-opts"])
	if network == "ws" && ws["v2ray-http-upgrade"] == true {
		network = "httpupgrade"
	}
	alterID, _ := looseInt(proxy["alterId"])
	doc := vmessShare{
		Version: "2",
		PS:      name,
		Add:     anyToString(proxy["server"]),
		Port:    port,
		ID:      uuid,
		Aid:     alterID,
		Scy:     cipher,
		Net:     network,
		SNI:     proxyServerName(proxy),
		FP:      anyToString(proxy["client-fingerprint"]),
	}
	if tls, _ := proxy["tls"].(bool); tls {
		doc.TLS = "tls"
		if skip, _ := proxy["skip-cert-verify"].(bool); skip {
			doc.Insecure = "1"
		}
	}
	switch network {
	case "ws", "httpupgrade":
		doc.Path = anyToString(ws["path"])
		doc.Host = headerValue(anyToMap(ws["headers"]), "Host")
	case "grpc":
		doc.Path = anyToString(anyToMap(proxy["grpc-opts"])["grpc-service-name"])
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}
	return "vmess://" + base64.StdEncoding.EncodeToString(encoded), nil
}

func renderVLESSLink(proxy map[string]any, host, name string) (string, error) {
	uuid := anyToString(proxy["uuid"])
	if uuid == "" {
		return "", fmt.Errorf("vless proxy missing uuid")
	}
	q := url.Values{"encryption": {"none"}, "type": {transportNetwork(proxy)}}
	if tls, _ := proxy["tls"].(bool); tls {
		if reality, ok := proxy["reality-opts"].(map[string]any); ok {
			q.Set("security", "reality")
			q.Set("pbk", anyToString(reality["public-key"]))
			if sid := anyToString(reality["short-id"]); sid != "" {
				q.Set("sid", sid)
			}
		} else {
			q.Set("security", "tls")
			if skip, _ := proxy["skip-cert-verify"].(bool); skip {
				q.Set("allowInsecure", "1")
			}
		}
		if sni := proxyServerName(proxy); sni != "" {
			q.Set("sni", sni)
		}
	} else {
		q.Set("security", "none")
	}
	if flow := anyToString(proxy["flow"]); flow != "" {
		q.Set("flow", flow)
	}
	if fp := anyToString(proxy["client-fingerprint"]); fp != "" {
		q.Set("fp", fp)
	}
	setTransportQuery(q, proxy)
	return "vless://" + url.PathEscape(uuid) + "@" + host + "?" + q.Encode() + "#" + name, nil
}

func renderTrojanLink(proxy map[string]any, host, name string) (string, error) {
	password := anyToString(proxy["password"])
	if password == "" {
		return "", fmt.Errorf("trojan proxy missing password")
	}
	q := url.Values{"type": {transportNetwork(proxy)}}
	if sni := proxyServerName(proxy); sni != "" {
		q.Set("sni", sni)
	}
	if v, _ := proxy["skip-cert-verify"].(bool); v {
		q.Set("allowInsecure", "1")
	}
	if fp := anyToString(proxy["client-fingerprint"]); fp != "" {
		q.Set("fp", fp)
	}
	setTransportQuery(q, proxy)
	return "trojan://" + url.User(password).String() + "@" + host + "?" + q.Encode() + "#" + name, nil
}

func renderHysteria2Link(proxy map[string]any, host, name string) (string, error) {
	password := anyToString(proxy["password"])
	if password == "" {
		return "", fmt.Errorf("hysteria2 proxy missing password")
	}
	q := url.Values{}
	if sni := proxyServerName(proxy); sni != "" {
		q.Set("sni", sni)
	}
	if v, _ := proxy["skip-cert-verify"].(bool); v {
		q.Set("insecure", "1")
	}
	if obfs := anyToString(proxy["obfs"]); obfs != "" {
		q.Set("obfs", obfs)
		if obfsPassword := anyToString(proxy["obfs-password"]); obfsPassword != "" {
			q.Set("obfs-password", obfsPassword)
		}
	}
	if ports := anyToString(proxy["ports"]); ports != "" {
		q.Set("mport", ports)
	}
	query := q.Encode()
	if fp := strings.TrimSpace(anyToString(proxy["fingerprint"])); fp != "" {
		if !isSafePinSHA256(fp) {
			return "", fmt.Errorf("hysteria2 proxy has invalid fingerprint")
		}
		if query != "" {
			query += "&"
		}
		query += "pinSHA256=" + fp
	}
	link := "hysteria2://" + url.User(password).String() + "@" + host
	if query != "" {
		link += "?" + query
	}
	return link + "#" + name, nil
}

func renderAnyTLSLink(proxy map[string]any, host, name string) (string, error) {
	password := anyToString(proxy["password"])
	if password == "" {
		return "", fmt.Errorf("anytls proxy missing password")
	}
	q := url.Values{}
	if sni := proxyServerName(proxy); sni != "" {
		q.Set("sni", sni)
	}
	if v, _ := proxy["skip-cert-verify"].(bool); v {
		q.Set("insecure", "1")
	}
	link := "anytls://" + url.User(password).String() + "@" + host
	if encoded := q.Encode(); encoded != "" {
		link += "?" + encoded
	}
	return link + "#" + name, nil
}

func renderSOCKSLink(proxy map[string]any, host, name string) (string, error) {
	username := anyToString(proxy["username"])
	password := anyToString(proxy["password"])
	link := "socks://"
	if username != "" || password != "" {
		link += base64.RawURLEncoding.EncodeToString([]byte(username+":"+password)) + "@"
	}
	return link + host + "#" + name, nil
}

func renderHTTPLink(proxy map[string]any, host, name string) (string, error) {
	scheme := "http"
	q := url.Values{}
	if tls, _ := proxy["tls"].(bool); tls {
		scheme = "https"
		if sni := proxyServerName(proxy); sni != "" {
			q.Set("sni", sni)
		}
		if v, _ := proxy["skip-cert-verify"].(bool); v {
			q.Set("allowInsecure", "1")
		}
	}
	link := scheme + "://"
	username := anyToString(proxy["username"])
	password := anyToString(proxy["password"])
	if username != "" || password != "" {
		link += url.UserPassword(username, password).String() + "@"
	}
	link += host
	if encoded := q.Encode(); encoded != "" {
		link += "?" + encoded
	}
	return link + "#" + name, nil
}

func renderSnellLink(proxy map[string]any, host, name string) (string, error) {
	psk := anyToString(proxy["psk"])
	if psk == "" {
		return "", fmt.Errorf("snell proxy missing psk")
	}
	q := url.Values{}
	if version, err := looseInt(proxy["version"]); err == nil && version > 0 {
		q.Set("version", strconv.Itoa(version))
	}
	if mode := anyToString(proxy["mode"]); mode != "" {
		q.Set("mode", mode)
	}
	if userkey := anyToString(proxy["userkey"]); userkey != "" {
		q.Set("userkey", userkey)
	}
	if reuse, _ := proxy["reuse"].(bool); reuse {
		q.Set("reuse", "1")
	}
	if obfs := anyToMap(proxy["obfs-opts"]); len(obfs) > 0 {
		if obfsMode := anyToString(obfs["mode"]); obfsMode != "" {
			q.Set("obfs", obfsMode)
		}
		if obfsHost := anyToString(obfs["host"]); obfsHost != "" {
			q.Set("obfs-host", obfsHost)
		}
	}
	link := "snell://" + url.User(psk).String() + "@" + host
	if encoded := q.Encode(); encoded != "" {
		link += "?" + encoded
	}
	return link + "#" + name, nil
}

// transportNetwork returns the share-link "type" query value for a proxy's
// transport options; tcp when unset. Only ws and grpc carry companions.
func transportNetwork(proxy map[string]any) string {
	network := anyToString(proxy["network"])
	if network == "" {
		return "tcp"
	}
	return network
}

// setTransportQuery writes the transport companions (ws path/host, grpc
// serviceName) mirroring applyTransport's parse direction.
func setTransportQuery(q url.Values, proxy map[string]any) {
	switch q.Get("type") {
	case "ws", "httpupgrade":
		if ws, ok := proxy["ws-opts"].(map[string]any); ok {
			if upgrade, _ := ws["v2ray-http-upgrade"].(bool); upgrade {
				q.Set("type", "httpupgrade")
			}
			if path := anyToString(ws["path"]); path != "" {
				q.Set("path", path)
			}
			if headers, ok := ws["headers"].(map[string]any); ok {
				if host := headerValue(headers, "Host"); host != "" {
					q.Set("host", host)
				}
			}
		}
	case "grpc":
		if grpc, ok := proxy["grpc-opts"].(map[string]any); ok {
			if service := anyToString(grpc["grpc-service-name"]); service != "" {
				q.Set("serviceName", service)
			}
		}
	}
}

func headerValue(headers map[string]any, name string) string {
	if v := anyToString(headers[name]); v != "" {
		return v
	}
	for k, v := range headers {
		if strings.EqualFold(k, name) {
			if s := anyToString(v); s != "" {
				return s
			}
		}
	}
	return ""
}

// anyToString coerces YAML scalars (a numeric short-id, a quoted cipher) so a
// proxy mapping that mihomo would decode into strings round-trips faithfully.
func anyToString(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case nil:
		return ""
	default:
		return fmt.Sprint(s)
	}
}

// proxyServerName returns the TLS server name of a Clash proxy mapping. Some
// upstream schemas call it "sni", others (NaiveProxy, VLESS) "servername".
func proxyServerName(proxy map[string]any) string {
	if name := anyToString(proxy["servername"]); name != "" {
		return name
	}
	return anyToString(proxy["sni"])
}

func anyToMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}
