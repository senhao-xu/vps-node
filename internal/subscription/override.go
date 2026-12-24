package subscription

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// EntryOverride replaces the display name and/or connection server (IP or
// hostname) of one parsed custom-node entry. Empty fields leave the original
// upstream value intact.
type EntryOverride struct {
	Name   string
	Server string
}

// ApplyEntryOverrides rewrites matching share links and shallow-clones matching
// Clash proxies using overrides keyed by each entry's ORIGINAL EntryKey.
// When overrides is empty, inputs are returned untouched.
func ApplyEntryOverrides(appKey []byte, links []string, proxies []map[string]any, overrides map[string]EntryOverride) ([]string, []map[string]any) {
	return SelectEntries(appKey, links, proxies, nil, overrides)
}

// SelectEntries filters links/proxies by allowed entry keys and applies
// per-entry overrides keyed by each entry's original EntryKey.
func SelectEntries(appKey []byte, links []string, proxies []map[string]any, allowed map[string]struct{}, overrides map[string]EntryOverride) ([]string, []map[string]any) {
	if len(allowed) == 0 && len(overrides) == 0 {
		return links, proxies
	}
	var outLinks []string
	if links != nil {
		outLinks = make([]string, 0, len(links))
		for _, link := range links {
			key, ok := LinkEntryKey(appKey, link)
			if len(allowed) > 0 {
				if _, match := allowed[key]; !ok || !match {
					continue
				}
			}
			if ok {
				if ov, hasOv := overrides[key]; hasOv && (ov.Name != "" || ov.Server != "") {
					if rewritten, err := RewriteShareURI(link, ov.Name, ov.Server); err == nil {
						link = rewritten
					}
				}
			}
			outLinks = append(outLinks, link)
		}
	}
	var outProxies []map[string]any
	if proxies != nil {
		outProxies = make([]map[string]any, 0, len(proxies))
		for _, proxy := range proxies {
			key, err := EntryKey(appKey, proxy)
			if _, ok := allowed[key]; len(allowed) > 0 && (err != nil || !ok) {
				continue
			}
			if ov, ok := overrides[key]; err == nil && ok {
				proxy = CloneProxyWithOverride(proxy, ov)
			}
			outProxies = append(outProxies, proxy)
		}
	}
	return outLinks, outProxies
}

// CloneProxyWithOverride returns a shallow copy of proxy with non-empty
// override fields applied. When overriding a non-IP hostname on a TLS-enabled
// proxy that has no explicit sni/servername, preserve the original hostname as
// SNI so TLS certificate verification still succeeds against the override IP.
func CloneProxyWithOverride(proxy map[string]any, ov EntryOverride) map[string]any {
	cloned := make(map[string]any, len(proxy)+1)
	for k, v := range proxy {
		cloned[k] = v
	}
	if ov.Name != "" {
		cloned["name"] = ov.Name
	}
	if ov.Server != "" {
		origServer := anyToString(proxy["server"])
		if origServer != "" && net.ParseIP(origServer) == nil && proxyServerName(cloned) == "" {
			switch anyToString(cloned["type"]) {
			case "naive", "trojan", "hysteria2", "anytls":
				cloned["sni"] = origServer
			case "http":
				if tls, _ := cloned["tls"].(bool); tls {
					cloned["sni"] = origServer
				}
			case "vless", "vmess":
				if tls, _ := cloned["tls"].(bool); tls {
					cloned["servername"] = origServer
				}
			}
		}
		cloned["server"] = ov.Server
	}
	return cloned
}

// RewriteShareURI replaces the display name and/or server host in a supported
// share link URI while keeping credentials, port, query parameters, and
// protocol-specific fields intact.
func RewriteShareURI(raw, nameOverride, serverOverride string) (string, error) {
	if nameOverride == "" && serverOverride == "" {
		return raw, nil
	}
	line := strings.TrimSpace(raw)
	if line == "" {
		return "", errors.New("empty share link")
	}
	scheme, _, found := strings.Cut(line, "://")
	if !found {
		return "", errors.New("share link has no scheme")
	}
	switch strings.ToLower(scheme) {
	case "ss":
		return rewriteShadowsocksURI(line, scheme, nameOverride, serverOverride)
	case "vmess":
		return rewriteVMessURI(line, nameOverride, serverOverride)
	case "naive+https", "naive+quic", "vless", "hysteria2", "hy2", "anytls", "http", "https", "socks", "socks5", "trojan", "snell":
		return rewriteURLShareURI(line, nameOverride, serverOverride)
	default:
		return "", fmt.Errorf("unsupported share link scheme %q", scheme)
	}
}

func rewriteShadowsocksURI(line, scheme, nameOverride, serverOverride string) (string, error) {
	_, rest, _ := strings.Cut(line, "://")
	origFrag := ""
	if i := strings.Index(rest, "#"); i >= 0 {
		origFrag = rest[i:]
		rest = rest[:i]
	}
	rawQuery := ""
	if i := strings.Index(rest, "?"); i >= 0 {
		rawQuery = rest[i:]
		rest = rest[:i]
	}

	core := rest
	if serverOverride != "" {
		if at := strings.LastIndex(rest, "@"); at >= 0 {
			userinfo, hostport := rest[:at], rest[at+1:]
			trailingSlash := ""
			if strings.HasSuffix(hostport, "/") {
				trailingSlash = "/"
				hostport = strings.TrimSuffix(hostport, "/")
			}
			_, port, err := splitHostPort(hostport)
			if err != nil {
				return "", fmt.Errorf("invalid ss link: %w", err)
			}
			core = userinfo + "@" + net.JoinHostPort(serverOverride, strconv.Itoa(port)) + trailingSlash
		} else {
			decoded, err := decodeBase64(rest)
			if err != nil {
				return "", fmt.Errorf("invalid ss link encoding: %w", err)
			}
			decodedStr := string(decoded)
			at := strings.LastIndex(decodedStr, "@")
			if at < 0 {
				return "", errors.New("invalid ss link: missing host")
			}
			userinfo, hostport := decodedStr[:at], decodedStr[at+1:]
			hostport = strings.TrimSuffix(hostport, "/")
			_, port, err := splitHostPort(hostport)
			if err != nil {
				return "", fmt.Errorf("invalid ss link: %w", err)
			}
			rebuilt := userinfo + "@" + net.JoinHostPort(serverOverride, strconv.Itoa(port))
			// Old-style ss:// links carry standard base64; emit the same
			// encoding so strict clients can decode the rewritten link.
			core = base64.StdEncoding.EncodeToString([]byte(rebuilt))
		}
	}

	frag := origFrag
	if nameOverride != "" {
		frag = "#" + url.PathEscape(nameOverride)
	}
	return scheme + "://" + core + rawQuery + frag, nil
}

func rewriteVMessURI(line, nameOverride, serverOverride string) (string, error) {
	_, raw, _ := strings.Cut(line, "://")
	decoded, err := decodeBase64(raw)
	if err != nil {
		return "", fmt.Errorf("invalid vmess link encoding: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(decoded))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return "", fmt.Errorf("invalid vmess link payload: %w", err)
	}
	if doc == nil {
		return "", errors.New("invalid vmess link payload: empty object")
	}
	if serverOverride != "" {
		if origAdd, _ := doc["add"].(string); origAdd != "" && net.ParseIP(origAdd) == nil {
			if tlsStr, _ := doc["tls"].(string); tlsStr == "tls" {
				if curSNI, _ := doc["sni"].(string); curSNI == "" {
					doc["sni"] = origAdd
				}
			}
		}
		doc["add"] = serverOverride
	}
	if nameOverride != "" {
		doc["ps"] = nameOverride
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}
	return "vmess://" + base64.StdEncoding.EncodeToString(encoded), nil
}

func rewriteURLShareURI(line, nameOverride, serverOverride string) (string, error) {
	u, err := url.Parse(line)
	if err != nil {
		return "", fmt.Errorf("invalid share link: %w", err)
	}
	if serverOverride != "" {
		originalHost := u.Hostname()
		scheme := strings.ToLower(u.Scheme)
		naive := scheme == "naive+https" || scheme == "naive+quic"
		if naive && u.Port() == "" {
			u.Host = net.JoinHostPort(originalHost, "443")
		}
		query := u.Query()
		usesTLS := false
		switch scheme {
		case "naive+https", "naive+quic", "trojan", "hysteria2", "hy2", "anytls", "https":
			usesTLS = true
		case "http":
			usesTLS = queryBool(query, "tls")
		case "vless":
			sec := strings.ToLower(query.Get("security"))
			usesTLS = sec == "tls" || sec == "reality"
		}
		if usesTLS && originalHost != "" && net.ParseIP(originalHost) == nil {
			// The TLS server name must keep pointing at the certificate
			// domain even when the dial address is overridden with an IP.
			if query.Get("sni") == "" && (scheme != "trojan" || query.Get("peer") == "") {
				query.Set("sni", originalHost)
				u.RawQuery = query.Encode()
			}
		}
		_, port, err := splitHostPort(u.Host)
		if err != nil {
			return "", fmt.Errorf("invalid share link: %w", err)
		}
		u.Host = net.JoinHostPort(serverOverride, strconv.Itoa(port))
	}
	if nameOverride != "" {
		u.Fragment = nameOverride
		u.RawFragment = ""
	}
	return u.String(), nil
}
