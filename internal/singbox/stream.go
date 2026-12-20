package singbox

import (
	"fmt"
	"strings"
)

const (
	VLESSPlain   = 0
	VLESSTLS     = 1
	VLESSReality = 2
)

// Nodes created before transport selection always used TCP Reality with Vision.
func VLESSMode(settings map[string]any) int {
	mode, ok := settingInt(settings, "tls")
	if !ok {
		return VLESSReality
	}
	return int(mode)
}

func VLESSFlow(settings map[string]any) string {
	network := SettingString(settings, "network")
	if network != "" && network != "tcp" {
		return ""
	}
	switch VLESSMode(settings) {
	case VLESSReality:
		return vlessFlowVision
	case VLESSTLS:
		return SettingString(settings, "flow")
	default:
		return ""
	}
}

func NaiveNetwork(settings map[string]any) string {
	if SettingString(settings, "network") == "udp" {
		return "udp"
	}
	return "tcp"
}

func StreamTLS(protocol string, settings map[string]any) map[string]any {
	if protocol == ProtocolVLESS {
		return SettingMap(settings, "tls_settings")
	}
	return SettingMap(settings, "tls")
}

func renderStreamInbound(appKey []byte, n Node) (map[string]any, error) {
	users := make([]map[string]any, 0, len(n.Users)+len(n.Relays))
	addUser := func(name, credential string) {
		user := map[string]any{"name": name}
		if n.Protocol == ProtocolTrojan {
			user["password"] = credential
		} else {
			user["uuid"] = credential
		}
		if n.Protocol == ProtocolVLESS {
			if flow := VLESSFlow(n.Settings); flow != "" {
				user["flow"] = flow
			}
		}
		users = append(users, user)
	}
	for _, u := range n.Users {
		addUser(NameForUser(u.ID), u.UUID)
	}
	for _, r := range n.Relays {
		addUser(RelayUserName(r.EntryServerID), streamRelayCredential(appKey, n, r.EntryServerID))
	}
	inbound := map[string]any{"type": n.Protocol, "tag": inboundTag(n), "listen": "::", "listen_port": n.Port, "users": users}
	return configureStream(n, inbound, false)
}

func streamRelayCredential(appKey []byte, n Node, entryID int64) string {
	if n.Protocol == ProtocolTrojan {
		return DeriveRelayPassword(appKey, n.ID, entryID)
	}
	return DeriveRelayUUID(appKey, n.ID, entryID)
}

func renderStreamOutbound(appKey []byte, e ExitOutbound, tag string) (map[string]any, error) {
	n := e.Exit
	outbound := map[string]any{"type": n.Protocol, "tag": tag, "server": e.DialAddress, "server_port": n.Port}
	credential := streamRelayCredential(appKey, n, e.EntryServerID)
	switch n.Protocol {
	case ProtocolTrojan:
		outbound["password"] = credential
	case ProtocolVMess:
		outbound["uuid"] = credential
		outbound["security"] = "auto"
	case ProtocolVLESS:
		outbound["uuid"] = credential
		if flow := VLESSFlow(n.Settings); flow != "" {
			outbound["flow"] = flow
		}
	}
	return configureStream(n, outbound, true)
}

func configureStream(n Node, config map[string]any, client bool) (map[string]any, error) {
	network := SettingString(n.Settings, "network")
	opts := SettingMap(n.Settings, "network_settings")
	path, host := SettingString(opts, "path"), SettingString(opts, "host")
	switch network {
	case "", "tcp":
	case "ws":
		transport := map[string]any{"type": "ws", "path": path}
		if client && host != "" {
			transport["headers"] = map[string]string{"Host": host}
		}
		config["transport"] = transport
	case "httpupgrade":
		config["transport"] = map[string]any{"type": "httpupgrade", "path": path, "host": host}
	case "grpc":
		config["transport"] = map[string]any{"type": "grpc", "service_name": SettingString(opts, "service_name")}
	default:
		return nil, fmt.Errorf("%w: invalid transport %q", ErrUnrenderable, network)
	}
	if n.Protocol == ProtocolVLESS {
		switch VLESSMode(n.Settings) {
		case VLESSPlain:
			return config, nil
		case VLESSReality:
			var tls map[string]any
			var err error
			if client {
				tls, err = realityClientTLS(n)
			} else {
				tls, err = realityServerTLS(n)
			}
			if err != nil {
				return nil, err
			}
			config["tls"] = tls
			return config, nil
		}
	}
	settings := StreamTLS(n.Protocol, n.Settings)
	if n.Protocol == ProtocolVMess && settings == nil {
		return config, nil
	}
	tls := certificateTLS(n, client)
	if tls == nil {
		return nil, fmt.Errorf("%w: node %d: missing %s TLS material", ErrUnrenderable, n.ID, n.Protocol)
	}
	config["tls"] = tls
	return config, nil
}

// A managed exit trusts the configured certificate. Only the listener receives
// the private key. Both sides require a complete pair before enabling TLS.
func certificateTLS(n Node, client bool) map[string]any {
	server := SettingString(StreamTLS(n.Protocol, n.Settings), "server_name")
	cert := SettingString(n.Secret, "certificate")
	key := SettingString(n.Secret, "private_key")
	if server == "" || cert == "" || key == "" {
		return nil
	}
	tls := map[string]any{
		"enabled":     true,
		"server_name": server,
		"certificate": strings.Split(cert, "\n"),
	}
	if !client {
		tls["key"] = strings.Split(key, "\n")
	}
	return tls
}
