package web

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/sagernet/quic-go"

	"vps-node/internal/db"
	"vps-node/internal/repo"
)

func TestHealthHysteresisAndStaleResults(t *testing.T) {
	ctx := t.Context()
	database, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	store := repo.New(database.DB)
	now := time.Now()
	store.Now = func() time.Time { return now }
	server, err := store.CreateServer(ctx, "server", "active")
	if err != nil {
		t.Fatal(err)
	}
	node, err := store.CreateNode(ctx, repo.NewNode{ServerID: server, Name: "entry", Address: "example.com", Protocol: "socks", Port: 1080})
	if err != nil {
		t.Fatal(err)
	}
	user, err := store.CreateUser(ctx, repo.NewUser{Username: "one", UUID: "id", TokenHash: "hash", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AuthorizeUserNode(ctx, user, node); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec("INSERT INTO node_health(node_id,interval_minutes,auto_hide,notify,due) VALUES(?,1,1,1,1)", node); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{false, false, true, true, false} {
		tasks, err := pendingHealth(ctx, store)
		if err != nil || len(tasks) != 1 {
			t.Fatalf("tasks: %v %v", tasks, err)
		}
		sample := healthSample{Mode: "TCP", Latency: 10}
		if i < 3 {
			sample.Error = "timeout"
			sample.Latency = 0
		}
		if err := saveHealth(ctx, store, tasks[0], sample); err != nil {
			t.Fatal(err)
		}
		if err := saveHealth(ctx, store, tasks[0], sample); err != nil {
			t.Fatal(err)
		}
		nodes, err := store.ListSubscriptionNodes(ctx, user)
		if err != nil || (len(nodes) == 0) != want {
			t.Fatalf("step %d expected hidden=%t, got %d %v", i, want, len(nodes), err)
		}
		events, err := healthAlerts(ctx, store)
		if err != nil || len(events) != 1 || (events[0].Event == "node_down") != want {
			t.Fatalf("alert %v %v", events, err)
		}
		now = now.Add(time.Minute)
	}
	h := Handler{repo: store, db: database.DB}
	health, err := h.healthByNode(ctx, []int64{node})
	if err != nil || health[node].Week == nil || *health[node].Week != 40 {
		t.Fatalf("health stats %+v %v", health, err)
	}
	tasks, err := pendingHealth(ctx, store)
	if err != nil || len(tasks) != 1 {
		t.Fatal(err)
	}
	if _, err := database.Exec("UPDATE nodes SET port=1081 WHERE id=?", node); err != nil {
		t.Fatal(err)
	}
	if err := saveHealth(ctx, store, tasks[0], healthSample{Error: "stale"}); err != nil {
		t.Fatal(err)
	}
	health, err = h.healthByNode(ctx, []int64{node})
	if err != nil || health[node].CheckedAt != 0 {
		t.Fatalf("stale check saved: %+v %v", health, err)
	}
}

func TestHealthTCPAndTLS(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()
	addr := server.Listener.Addr().(*net.TCPAddr)
	ip := netip.MustParseAddr(addr.IP.String())
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	tcp := healthProbe{mode: "TCP"}
	if err := tcp.dial(ctx, ip, addr.Port); err != nil {
		t.Fatal(err)
	}
	config := server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	config.ServerName = ip.String()
	secure := healthProbe{mode: "TLS", tls: config}
	if err := secure.dial(ctx, ip, addr.Port); err != nil {
		t.Fatal(err)
	}
	secure.tls = &tls.Config{ServerName: "incorrect.example.org", RootCAs: config.RootCAs}
	if err := secure.dial(ctx, ip, addr.Port); err == nil {
		t.Fatal("accepted wrong server name")
	}
}

func TestHealthQUIC(t *testing.T) {
	certs := httptest.NewTLSServer(http.NotFoundHandler())
	defer certs.Close()
	config := certs.TLS.Clone()
	config.NextProtos = []string{"h3"}
	listener, err := quic.ListenAddr("127.0.0.1:0", config, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	addr := listener.Addr().(*net.UDPAddr)
	p, err := nodeProbe(repo.Node{Protocol: repo.ProtocolHysteria2, SNI: "127.0.0.1", ProtocolSettings: "{}"}, nil)
	if err != nil || p.mode != "QUIC" {
		t.Fatalf("unexpected probe %s %v", p.mode, err)
	}
	p.tls.RootCAs = certs.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := p.dial(ctx, netip.MustParseAddr("127.0.0.1"), addr.Port); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateAddressExcludedFromHealth(t *testing.T) {
	n := repo.Node{Protocol: repo.ProtocolSocks, Address: "127.0.0.1", Port: 443, ProtocolSettings: "{}"}
	if result := probeNode(t.Context(), n, nil); !result.unavailable {
		t.Fatal("non-public endpoint counted as a failed connection")
	}
	if got := subscriptionSubnet("2001:db8:1234:5678::1"); got != "2001:db8:1234::/48" {
		t.Fatal(got)
	}
}
