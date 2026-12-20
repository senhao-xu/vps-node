package subscription

import (
	"fmt"

	"vps-node/internal/singbox"
)

func renderStreamProxy(p map[string]any, user User, n Node) (map[string]any, error) {
	network := singbox.SettingString(n.Settings, "network")
	opts := singbox.SettingMap(n.Settings, "network_settings")
	switch network {
	case "", "tcp":
		p["network"] = "tcp"
	case "grpc":
		p["network"] = "grpc"
		p["grpc-opts"] = map[string]any{"grpc-service-name": singbox.SettingString(opts, "service_name")}
	case "ws", "httpupgrade":
		ws := map[string]any{"path": singbox.SettingString(opts, "path")}
		if host := singbox.SettingString(opts, "host"); host != "" {
			ws["headers"] = map[string]any{"Host": host}
		}
		if network == "httpupgrade" {
			ws["v2ray-http-upgrade"] = true
		}
		p["network"], p["ws-opts"] = "ws", ws
	default:
		return nil, fmt.Errorf("unknown transport %q", network)
	}
	if n.Protocol != singbox.ProtocolVLESS {
		p["udp"] = true
	}
	serverKey := "servername"
	switch n.Protocol {
	case singbox.ProtocolTrojan:
		p["password"] = user.UUID
		serverKey = "sni"
	case singbox.ProtocolVMess:
		p["uuid"], p["alterId"], p["cipher"] = user.UUID, 0, "auto"
		if singbox.StreamTLS(n.Protocol, n.Settings) == nil {
			return p, nil
		}
	case singbox.ProtocolVLESS:
		p["uuid"] = user.UUID
		if flow := singbox.VLESSFlow(n.Settings); flow != "" {
			p["flow"] = flow
		}
		switch singbox.VLESSMode(n.Settings) {
		case singbox.VLESSPlain:
			return p, nil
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
			p["tls"], p["servername"], p["client-fingerprint"] = true, serverName, "chrome"
			p["reality-opts"] = map[string]any{"public-key": publicKey, "short-id": singbox.SettingString(reality, "short_id")}
			return p, nil
		}
	}
	tls := singbox.StreamTLS(n.Protocol, n.Settings)
	name := singbox.SettingString(tls, "server_name")
	if name == "" {
		return nil, fmt.Errorf("%s node %d has no TLS server name", n.Protocol, n.ID)
	}
	if n.Protocol != singbox.ProtocolTrojan {
		p["tls"] = true
	}
	p[serverKey] = name
	p["skip-cert-verify"], _ = tls["allow_insecure"].(bool)
	return p, nil
}
