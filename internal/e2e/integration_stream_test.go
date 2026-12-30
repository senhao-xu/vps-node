//go:build integration && with_quic && with_utls && with_naive_outbound

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	box "github.com/sagernet/sing-box"
	"github.com/sagernet/sing-box/include"
	"github.com/sagernet/sing-box/option"
	singJSON "github.com/sagernet/sing/common/json"
	M "github.com/sagernet/sing/common/metadata"

	"vps-node/internal/singbox"
	"vps-node/internal/subscription"
)

// Exercise both relay credentials and user share links against a multi-user
// listener, including the TLS handshake and transport negotiation.
func TestManagedRelayRoundTrip(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.Write(body)
			return
		}
		io.WriteString(w, "relay ok")
	}))
	defer origin.Close()
	udpOrigin, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udpOrigin.Close()
	go func() {
		buffer := make([]byte, 4096)
		for {
			n, addr, err := udpOrigin.ReadFrom(buffer)
			if err != nil {
				return
			}
			udpOrigin.WriteTo(append([]byte("udp "), buffer[:n]...), addr)
		}
	}()
	handshake := httptest.NewUnstartedServer(http.NotFoundHandler())
	handshake.EnableHTTP2 = true
	handshake.StartTLS()
	defer handshake.Close()
	realityKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert, key := e2eTLSMaterial(t, "relay.example.com", time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	for _, tc := range []struct{ protocol, network, security string }{
		{"vless", "tcp", "tls"}, {"vless", "ws", "tls"}, {"vless", "httpupgrade", "tls"}, {"vless", "grpc", "tls"},
		{"trojan", "tcp", "tls"}, {"trojan", "ws", "tls"}, {"trojan", "grpc", "tls"},
		{"vmess", "tcp", "tls"}, {"vmess", "ws", "tls"}, {"vmess", "grpc", "tls"},
		{"naive", "tcp", "tls"}, {"naive", "udp", "tls"},
		{"hysteria2", "udp", "tls"},
		{"vless", "tcp", "reality"}, {"vless", "ws", "reality"},
		{"vless", "httpupgrade", "reality"}, {"vless", "grpc", "reality"},
		{"vless", "tcp", "vision"},
		{"vless", "tcp", "plain"}, {"vless", "ws", "plain"}, {"vless", "httpupgrade", "plain"}, {"vless", "grpc", "plain"},
		{"vmess", "tcp", "plain"}, {"vmess", "ws", "plain"}, {"vmess", "grpc", "plain"},
	} {
		t.Run(tc.protocol+"/"+tc.network+"/"+tc.security, func(t *testing.T) {
			tls := map[string]any{"server_name": "relay.example.com"}
			settings := map[string]any{"network": tc.network, "tls": tls}
			if tc.protocol == "vless" {
				settings["tls"] = 1
				settings["tls_settings"] = tls
			}
			secret := map[string]any{"certificate": cert, "private_key": key}
			switch tc.security {
			case "reality":
				settings = map[string]any{
					"network": tc.network,
					"reality_settings": map[string]any{
						"server_name": "relay.example.com",
						"server_port": handshake.Listener.Addr().(*net.TCPAddr).Port,
						"short_id":    "abcd",
					},
				}
				secret = map[string]any{"private_key": base64.RawURLEncoding.EncodeToString(realityKey.Bytes())}
			case "plain":
				secret = nil
				settings = map[string]any{"network": tc.network}
				if tc.protocol == "vless" {
					settings["tls"] = singbox.VLESSPlain
				}
			case "vision":
				settings["flow"] = "xtls-rprx-vision"
			}
			switch tc.network {
			case "grpc":
				settings["network_settings"] = map[string]any{"service_name": "relay"}
			case "ws", "httpupgrade":
				settings["network_settings"] = map[string]any{"path": "/relay", "host": "relay.example.com"}
			}
			node := singbox.Node{
				ID: 1, Protocol: tc.protocol, Port: streamPort(t, tc.network),
				Settings: settings, Secret: secret,
				Users:  []singbox.User{{ID: 2, UUID: "32d38d6a-66b7-42ba-8620-3e0d3196a838"}},
				Relays: []singbox.Relay{{EntryServerID: 3}},
			}
			exit := singbox.ExitOutbound{
				Target: singbox.ExitTarget{Type: singbox.ExitManaged, NodeID: node.ID},
				Exit:   node, EntryServerID: 3, DialAddress: "127.0.0.1",
			}
			cfg, err := singbox.Render([]byte("test"), []singbox.Node{node}, []singbox.ExitOutbound{exit}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			inbound := cfg["inbounds"].([]map[string]any)[0]
			inbound["listen"] = "127.0.0.1"
			if tc.security == "reality" {
				// Keep the SNI, but route the handshake to the local TLS fixture.
				reality := singbox.SettingMap(singbox.SettingMap(inbound, "tls"), "reality")
				singbox.SettingMap(reality, "handshake")["server"] = "127.0.0.1"
			}
			client := shareClient(t, node)
			outbounds := cfg["outbounds"].([]map[string]any)
			cfg["outbounds"] = append(outbounds, client)
			raw, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			ctx := include.Context(context.Background())
			opts, err := singJSON.UnmarshalExtendedContext[option.Options](ctx, raw)
			if err != nil {
				t.Fatal(err)
			}
			instance, err := box.New(box.Options{Context: ctx, Options: opts})
			if err != nil {
				t.Fatal(err)
			}
			defer instance.Close()
			if err = instance.Start(); err != nil {
				t.Fatal(err)
			}
			for _, tag := range []string{outbounds[1]["tag"].(string), "share"} {
				t.Run(tag, func(t *testing.T) {
					dialer, ok := instance.Outbound().Outbound(tag)
					if !ok {
						t.Fatal("missing test outbound")
					}
					// Naive share links omit UDP-over-TCP. Only managed relays enable it.
					if tc.protocol == "hysteria2" || (tc.protocol == "naive" && tag != "share") {
						t.Run("udp", func(t *testing.T) {
							if !containsString(dialer.Network(), "udp") {
								t.Fatalf("outbound must advertise UDP: %v", dialer.Network())
							}
							ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
							defer cancel()
							dest := udpOrigin.LocalAddr()
							conn, err := dialer.ListenPacket(ctx, M.ParseSocksaddr(dest.String()))
							if err != nil {
								t.Fatal(err)
							}
							defer conn.Close()
							checkUDPEcho(t, conn, dest)
						})
					}
					ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
					defer cancel()
					conn, err := dialer.DialContext(ctx, "tcp", M.ParseSocksaddr(origin.Listener.Addr().String()))
					if err != nil {
						t.Fatal(err)
					}
					defer conn.Close()
					conn.SetDeadline(time.Now().Add(8 * time.Second))
					want := []byte("relay ok")
					if tc.protocol == "naive" {
						// Exceed all eight padded frames even at the maximum frame size.
						want = bytes.Repeat([]byte("0123456789abcdef"), 1<<16)
						req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://local/", bytes.NewReader(want))
						if err != nil {
							t.Fatal(err)
						}
						if err := req.Write(conn); err != nil {
							t.Fatal(err)
						}
					} else if _, err = io.WriteString(conn, "GET / HTTP/1.0\r\nHost: local\r\n\r\n"); err != nil {
						t.Fatal(err)
					}
					response, err := http.ReadResponse(bufio.NewReader(conn), nil)
					if err != nil {
						t.Fatal(err)
					}
					defer response.Body.Close()
					body, err := io.ReadAll(response.Body)
					if err != nil || response.StatusCode != http.StatusOK || !bytes.Equal(body, want) {
						t.Fatalf("relay response status %d, got %d bytes, want %d, error %v", response.StatusCode, len(body), len(want), err)
					}
				})
			}
		})
	}
}

func checkUDPEcho(t *testing.T, conn net.PacketConn, dest net.Addr) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(8 * time.Second)); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 4096)
	for i, payload := range [][]byte{[]byte("ping"), bytes.Repeat([]byte("abcd"), 300), []byte("pong")} {
		if _, err := conn.WriteTo(payload, dest); err != nil {
			t.Fatalf("write datagram %d: %v", i, err)
		}
		n, _, err := conn.ReadFrom(buffer)
		if err != nil {
			t.Fatalf("read datagram %d: %v", i, err)
		}
		if !bytes.Equal(buffer[:n], append([]byte("udp "), payload...)) {
			t.Fatalf("unexpected echo for datagram %d (%d bytes)", i, n)
		}
	}
}

func streamPort(t *testing.T, network string) int {
	t.Helper()
	if network != "udp" {
		return freePort(t)
	}
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).Port
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func shareClient(t *testing.T, node singbox.Node) map[string]any {
	t.Helper()
	user := node.Users[0]
	links, err := subscription.RenderNodeLinks(nil, subscription.User{ID: user.ID, UUID: user.UUID}, subscription.Node{
		ID: node.ID, Name: "share", Address: "127.0.0.1", Port: node.Port,
		Protocol: node.Protocol, Settings: node.Settings, Secret: node.Secret,
	})
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := subscription.ParseShareURI(links[0])
	if err != nil {
		t.Fatal(err)
	}
	client, err := singbox.ProxyToOutbound(proxy)
	if err != nil {
		t.Fatal(err)
	}
	client["tag"] = "share"
	// Trust the local test certificate as a client with a configured CA would.
	if cert := singbox.SettingString(node.Secret, "certificate"); cert != "" {
		singbox.SettingMap(client, "tls")["certificate"] = []string{cert}
	}
	return client
}
