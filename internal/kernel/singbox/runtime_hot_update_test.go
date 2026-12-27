package singbox

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"testing"
	"time"

	M "github.com/sagernet/sing/common/metadata"
)

func TestRuntimeHotUpdatePolicyAndRevocationPreservesHealthyUsers(t *testing.T) {
	echoPort := startEchoServer(t)
	proxyPort := freePort(t)

	bothConfig := []byte(fmt.Sprintf(`{
  "log": {"disabled": true},
  "inbounds": [{
    "type": "http",
    "tag": "http-7",
    "listen": "127.0.0.1",
    "listen_port": %d,
    "users": [
      {"username": "u-1", "password": "p1"},
      {"username": "u-2", "password": "p2"}
    ]
  }],
  "outbounds": [{"type": "direct", "tag": "direct"}]
}`, proxyPort))

	onlyUser1Config := []byte(fmt.Sprintf(`{
  "log": {"disabled": true},
  "inbounds": [{
    "type": "http",
    "tag": "http-7",
    "listen": "127.0.0.1",
    "listen_port": %d,
    "users": [
      {"username": "u-1", "password": "p1"}
    ]
  }],
  "outbounds": [{"type": "direct", "tag": "direct"}]
}`, proxyPort))

	nodeRef := []NodeRef{{ID: 7, Protocol: "http", Port: proxyPort}}
	bothUsers := []UserRef{
		{ID: 1, SpeedLimit: 0, DeviceLimit: 0, Nodes: nodeRef},
		{ID: 2, SpeedLimit: 0, DeviceLimit: 0, Nodes: nodeRef},
	}

	runtime := NewRuntime()
	if err := runtime.Start(bothConfig, bothUsers); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = runtime.Stop() })

	runtime.mu.Lock()
	initialInst := runtime.inst
	initialTracker := runtime.tracker
	runtime.mu.Unlock()

	t1 := httpProxyTunnel(t, proxyPort, echoPort, "u-1", "p1", []byte("hello-1"))
	t2 := httpProxyTunnel(t, proxyPort, echoPort, "u-2", "p2", []byte("hello-2"))

	// 1. Changing speed_limit / device_limit produces identical sing-box JSON
	// and must update ConnTracker in place without restarting box.Box.
	updatedLimits := []UserRef{
		{ID: 1, SpeedLimit: 50, DeviceLimit: 3, Nodes: nodeRef},
		{ID: 2, SpeedLimit: 20, DeviceLimit: 1, Nodes: nodeRef},
	}
	if err := runtime.Start(bothConfig, updatedLimits); err != nil {
		t.Fatalf("hot policy update: %v", err)
	}
	runtime.mu.Lock()
	if runtime.inst != initialInst || runtime.tracker != initialTracker {
		runtime.mu.Unlock()
		t.Fatal("policy-only update must not restart box.Box or replace tracker")
	}
	runtime.mu.Unlock()

	// Both existing tunnels must survive intact.
	for name, conn := range map[string]net.Conn{"u-1": t1, "u-2": t2} {
		msg := []byte("still-alive-" + name)
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := conn.Write(msg); err != nil {
			t.Fatalf("%s write after policy update: %v", name, err)
		}
		buf := make([]byte, len(msg))
		if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != string(msg) {
			t.Fatalf("%s echo after policy update: %q, %v", name, buf, err)
		}
	}

	// 2. Revoking u-2 must close u-2's live tunnel and deny new u-2
	// connections while keeping u-1's tunnel completely uninterrupted.
	onlyUser1 := []UserRef{{ID: 1, SpeedLimit: 50, DeviceLimit: 3, Nodes: nodeRef}}
	if err := runtime.Start(onlyUser1Config, onlyUser1); err != nil {
		t.Fatalf("hot revoke u-2: %v", err)
	}
	runtime.mu.Lock()
	if runtime.inst != initialInst || runtime.tracker != initialTracker {
		runtime.mu.Unlock()
		t.Fatal("revocation-only update must not restart box.Box")
	}
	runtime.mu.Unlock()

	_ = t2.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := t2.Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
		t.Fatalf("revoked user u-2 tunnel must close immediately, got err=%v", err)
	}

	// Healthy user u-1 must still echo on the original TCP connection.
	msg := []byte("u1-survives-revoke")
	_ = t1.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := t1.Write(msg); err != nil {
		t.Fatalf("u-1 write after u-2 revoke: %v", err)
	}
	echo := make([]byte, len(msg))
	if _, err := io.ReadFull(t1, echo); err != nil || string(echo) != string(msg) {
		t.Fatalf("u-1 echo after u-2 revoke: %q, %v", echo, err)
	}

	// New connection from revoked u-2 must be denied.
	if err := tryHTTPConnectEcho(proxyPort, echoPort, "u-2", "p2", []byte("blocked")); err == nil {
		t.Fatal("revoked user u-2 must not be able to establish new proxy traffic")
	}

	// 3. Re-enabling u-2 with the same credential must also hot-apply without
	// disrupting u-1's still-open tunnel.
	if err := runtime.Start(bothConfig, bothUsers); err != nil {
		t.Fatalf("hot re-enable u-2: %v", err)
	}
	runtime.mu.Lock()
	if runtime.inst != initialInst {
		runtime.mu.Unlock()
		t.Fatal("re-enabling previously running credential must not restart box.Box")
	}
	runtime.mu.Unlock()

	if err := tryHTTPConnectEcho(proxyPort, echoPort, "u-2", "p2", []byte("restored")); err != nil {
		t.Fatalf("re-enabled u-2 should work: %v", err)
	}
	msg2 := []byte("u1-still-open")
	_ = t1.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := t1.Write(msg2); err != nil {
		t.Fatalf("u-1 write after u-2 re-enable: %v", err)
	}
	echo2 := make([]byte, len(msg2))
	if _, err := io.ReadFull(t1, echo2); err != nil || string(echo2) != string(msg2) {
		t.Fatalf("u-1 echo after u-2 re-enable: %q, %v", echo2, err)
	}
}

func tryHTTPConnectEcho(proxyPort, echoPort int, username, password string, payload []byte) error {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", proxyPort), time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	req := fmt.Sprintf("CONNECT 127.0.0.1:%d HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nProxy-Authorization: Basic %s\r\n\r\n",
		echoPort, echoPort, encodeBasicAuth(username, password))
	if _, err := conn.Write([]byte(req)); err != nil {
		return err
	}
	buf := make([]byte, 256)
	n, err := conn.Read(buf)
	if err != nil {
		return err
	}
	if n == 0 || string(buf[:min(n, 12)]) != "HTTP/1.1 200" {
		return fmt.Errorf("unexpected status: %q", buf[:n])
	}
	if _, err := conn.Write(payload); err != nil {
		return err
	}
	echo := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, echo); err != nil {
		return err
	}
	if string(echo) != string(payload) {
		return fmt.Errorf("echo mismatch: %q", echo)
	}
	return nil
}

func encodeBasicAuth(user, pass string) string {
	const table = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	src := []byte(user + ":" + pass)
	var out []byte
	for i := 0; i < len(src); i += 3 {
		var n uint32
		rem := len(src) - i
		n |= uint32(src[i]) << 16
		if rem > 1 {
			n |= uint32(src[i+1]) << 8
		}
		if rem > 2 {
			n |= uint32(src[i+2])
		}
		out = append(out, table[(n>>18)&63], table[(n>>12)&63])
		if rem > 1 {
			out = append(out, table[(n>>6)&63])
		} else {
			out = append(out, '=')
		}
		if rem > 2 {
			out = append(out, table[n&63])
		} else {
			out = append(out, '=')
		}
	}
	return string(out)
}

func TestTrackerDeviceLimitO1AndCrossServerPeerIPs(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := NewConnTracker([]UserRef{{
		ID:          1,
		DeviceLimit: 2,
		Nodes:       []NodeRef{{ID: 7, Protocol: "vless", Port: 443}},
	}})
	tracker.now = func() time.Time { return now }

	// Another server already sees 10.0.0.1 for user 1.
	tracker.SetPeerDeviceIPs(map[int64][]string{1: {"10.0.0.1"}})

	// Same IP 10.0.0.1 connecting locally must be allowed (still 1 distinct IP).
	c1, s1 := net.Pipe()
	defer s1.Close()
	w1, ok := tracker.RoutedConnection(context.Background(), c1, testMetadata("u-1", "vless-7", "10.0.0.1"), nil, nil).(*trackedConn)
	if !ok {
		t.Fatal("same IP active on peer server must be admitted")
	}

	// Second distinct IP 10.0.0.2 fills the limit (2 distinct IPs).
	c2, s2 := net.Pipe()
	defer s2.Close()
	w2, ok := tracker.RoutedConnection(context.Background(), c2, testMetadata("u-1", "vless-7", "10.0.0.2"), nil, nil).(*trackedConn)
	if !ok {
		t.Fatal("second distinct IP within limit=2 must be admitted")
	}
	// Another connection from 10.0.0.2 shares the same IP slot (refcount=2).
	c2b, s2b := net.Pipe()
	defer s2b.Close()
	w2b, ok := tracker.RoutedConnection(context.Background(), c2b, testMetadata("u-1", "vless-7", "10.0.0.2"), nil, nil).(*trackedConn)
	if !ok {
		t.Fatal("second connection from already-active local IP must be admitted")
	}

	// Third distinct IP 10.0.0.3 must be denied.
	c3, s3 := net.Pipe()
	defer s3.Close()
	if _, ok := tracker.RoutedConnection(context.Background(), c3, testMetadata("u-1", "vless-7", "10.0.0.3"), nil, nil).(*trackedConn); ok {
		t.Fatal("third distinct IP over limit=2 must be denied")
	}

	// Closing one of the two 10.0.0.2 connections keeps 10.0.0.2 active.
	_ = w2.Close()
	c3b, s3b := net.Pipe()
	defer s3b.Close()
	if _, ok := tracker.RoutedConnection(context.Background(), c3b, testMetadata("u-1", "vless-7", "10.0.0.3"), nil, nil).(*trackedConn); ok {
		t.Fatal("closing 1 of 2 conns on 10.0.0.2 must not free the IP slot")
	}

	// Closing the second 10.0.0.2 connection frees the slot (now only 10.0.0.1).
	_ = w2b.Close()
	c3c, s3c := net.Pipe()
	defer s3c.Close()
	w3, ok := tracker.RoutedConnection(context.Background(), c3c, testMetadata("u-1", "vless-7", "10.0.0.3"), nil, nil).(*trackedConn)
	if !ok {
		t.Fatal("10.0.0.3 must be admitted once 10.0.0.2 has no live connections")
	}
	_ = w1.Close()

	// Even with w1 closed locally, peer IP 10.0.0.1 still occupies 1 slot while
	// fresh, so 10.0.0.4 is denied until peer TTL expires.
	c4, s4 := net.Pipe()
	defer s4.Close()
	if _, ok := tracker.RoutedConnection(context.Background(), c4, testMetadata("u-1", "vless-7", "10.0.0.4"), nil, nil).(*trackedConn); ok {
		t.Fatal("fresh peer IP 10.0.0.1 + local 10.0.0.3 must block 10.0.0.4")
	}

	// Advance clock past peerDeviceTTL: stale peer IP expires automatically.
	now = now.Add(peerDeviceTTL + time.Second)
	c4b, s4b := net.Pipe()
	defer s4b.Close()
	w4, ok := tracker.RoutedConnection(context.Background(), c4b, testMetadata("u-1", "vless-7", "10.0.0.4"), nil, nil).(*trackedConn)
	if !ok {
		t.Fatal("expired peer IP must not block new device")
	}
	_ = w3.Close()
	_ = w4.Close()
}

func TestTrackerSetVisitsEnabled(t *testing.T) {
	tracker := testTracker()
	meta := testMetadata("u-1", "vless-7", "10.0.0.1")
	meta.Destination = M.Socksaddr{Fqdn: "example.com", Port: 443}
	meta.Network = "tcp"

	// Record one visit while enabled, then disable — buffer must clear and
	// subsequent closes must not record.
	c1, s1 := net.Pipe()
	defer s1.Close()
	w1 := tracker.RoutedConnection(context.Background(), c1, meta, nil, nil).(*trackedConn)
	_ = w1.Close()

	tracker.SetVisitsEnabled(false)
	if got := tracker.drainVisits(); len(got) != 0 {
		t.Fatalf("disabling visits must clear buffered visits, got %d", len(got))
	}

	c2, s2 := net.Pipe()
	defer s2.Close()
	w2 := tracker.RoutedConnection(context.Background(), c2, meta, nil, nil).(*trackedConn)
	_ = w2.Close()
	if got := tracker.drainVisits(); len(got) != 0 {
		t.Fatalf("disabled tracker must not record new visits, got %d", len(got))
	}

	// Re-enable and verify recording resumes.
	tracker.SetVisitsEnabled(true)
	c3, s3 := net.Pipe()
	defer s3.Close()
	w3 := tracker.RoutedConnection(context.Background(), c3, meta, nil, nil).(*trackedConn)
	_ = w3.Close()
	if got := tracker.drainVisits(); len(got) != 1 || got[0].DestHost != "example.com" {
		t.Fatalf("re-enabled tracker must record visits, got %+v", got)
	}
}
