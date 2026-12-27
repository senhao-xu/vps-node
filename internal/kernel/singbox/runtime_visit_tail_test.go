package singbox

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	M "github.com/sagernet/sing/common/metadata"
)

// openHTTPProxyConn dials the HTTP inbound, completes an authenticated CONNECT
// to the echo port, round-trips one payload, and returns with the connection
// still open (the inbound tracked connection stays live on the tracker).
func openHTTPProxyConn(t *testing.T, proxyPort, echoPort int, payload []byte) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", proxyPort), time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	auth := base64.StdEncoding.EncodeToString([]byte("u-1:p1"))
	request := fmt.Sprintf("CONNECT 127.0.0.1:%d HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nProxy-Authorization: Basic %s\r\n\r\n",
		echoPort, echoPort, auth)
	if _, err := conn.Write([]byte(request)); err != nil {
		t.Fatalf("connect write: %v", err)
	}
	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil || status != "HTTP/1.1 200 Connection established\r\n" {
		t.Fatalf("connect status: %q, %v", status, err)
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("connect headers: %v", err)
		}
		if line == "\r\n" {
			break
		}
	}
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("payload write: %v", err)
	}
	echo := make([]byte, len(payload))
	if _, err := io.ReadFull(reader, echo); err != nil || string(echo) != string(payload) {
		t.Fatalf("echo: %q, %v", echo, err)
	}
	return conn, reader
}

func testRuntimeConfig(t *testing.T, proxyPort int) []byte {
	t.Helper()
	return []byte(fmt.Sprintf(`{
  "log": {"disabled": true},
  "inbounds": [{
    "type": "http",
    "tag": "http-7",
    "listen": "127.0.0.1",
    "listen_port": %d,
    "users": [{"username": "u-1", "password": "p1"}]
  }],
  "outbounds": [{"type": "direct", "tag": "direct"}]
}`, proxyPort))
}

// A close-time visit recorded on the previous tracker generation must survive
// a config swap: Start() drains the old tracker's buffer into visitTail before
// swapping r.tracker, so DrainVisits() on the new generation still returns the
// old connection's record.
func TestRuntimeSwapPreservesOpenConnectionVisit(t *testing.T) {
	echoPort := startEchoServer(t)
	proxyPort := freePort(t)
	users := []UserRef{{ID: 1, Nodes: []NodeRef{{ID: 7, Protocol: "http", Port: proxyPort}}}}

	runtime := NewRuntime()
	if err := runtime.Start(testRuntimeConfig(t, proxyPort), users); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = runtime.Stop() })

	payload := []byte("tail-visit-payload")
	conn, _ := openHTTPProxyConn(t, proxyPort, echoPort, payload)
	if visits := runtime.DrainVisits(); len(visits) != 0 {
		t.Fatalf("open connection must not have produced a visit yet, got %+v", visits)
	}

	// Swap the tracker via a real config reload (adding a second user forces a
	// box.Box restart). Closing the previous instance batch-closes the
	// still-open tracked connection; its close-time record must move into
	// visitTail, not be lost with the old tracker.
	reloadedConfig := []byte(fmt.Sprintf(`{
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
	if err := runtime.Start(reloadedConfig, users); err != nil {
		t.Fatalf("reload: %v", err)
	}
	_ = conn.Close()

	visits := runtime.DrainVisits()
	if len(visits) != 1 {
		t.Fatalf("tracker swap must preserve the old connection's close record, got %d visits", len(visits))
	}
	v := visits[0]
	if v.UserID != 1 || v.NodeID != 7 || v.DestHost != "127.0.0.1" || v.DestPort != echoPort || v.Network != "tcp" {
		t.Fatalf("unexpected visit %+v (want dest 127.0.0.1:%d)", v, echoPort)
	}
	if v.Upload != int64(len(payload)) || v.Download != int64(len(payload)) {
		t.Fatalf("visit must carry the connection's byte counts, got upload=%d download=%d", v.Upload, v.Download)
	}
	if again := runtime.DrainVisits(); len(again) != 0 {
		t.Fatalf("tail must be cleared after drain, got %d visits", len(again))
	}
}

// Stop() must move the tracker's buffered close-time visits into the tail so a
// post-Stop DrainVisits (shutdown flush) still returns them.
func TestRuntimeStopPreservesBufferedVisits(t *testing.T) {
	runtime := NewRuntime()
	tracker := testTracker()
	client, server := net.Pipe()

	meta := testMetadata("u-1", "vless-7", "203.0.113.9")
	meta.Destination = M.Socksaddr{Fqdn: "stop.example.com", Port: 443}
	meta.Network = "tcp"
	tracked := tracker.RoutedConnection(context.Background(), client, meta, nil, nil).(*trackedConn)
	if err := tracked.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	_ = server.Close()

	runtime.mu.Lock()
	runtime.tracker = tracker
	runtime.mu.Unlock()

	if err := runtime.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}

	visits := runtime.DrainVisits()
	if len(visits) != 1 {
		t.Fatalf("post-Stop drain must return the close-time records, got %d visits", len(visits))
	}
	if visits[0].DestHost != "stop.example.com" {
		t.Fatalf("unexpected visit %+v", visits[0])
	}
	if again := runtime.DrainVisits(); len(again) != 0 {
		t.Fatalf("tail must be cleared after drain, got %d visits", len(again))
	}
}

func TestRuntimeCloseTimeVisitRoundTrip(t *testing.T) {
	// End-to-end over a real proxy hop: the visit record must appear only
	// after the connection closes and carry the transferred byte counts.
	echoPort := startEchoServer(t)
	proxyPort := freePort(t)

	runtime := NewRuntime()
	if err := runtime.Start(testRuntimeConfig(t, proxyPort), []UserRef{{
		ID:    1,
		Nodes: []NodeRef{{ID: 7, Protocol: "http", Port: proxyPort}},
	}}); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() {
		if err := runtime.Stop(); err != nil {
			t.Fatalf("stop: %v", err)
		}
	}()

	payload := []byte("close-time-bytes")
	conn, _ := openHTTPProxyConn(t, proxyPort, echoPort, payload)
	if visits := runtime.DrainVisits(); len(visits) != 0 {
		t.Fatalf("open connection must not have produced a visit yet, got %+v", visits)
	}

	// The relay closes the tracked connection asynchronously after the client
	// disconnects; accumulate drains until the close-time record shows up.
	_ = conn.Close()
	visits := waitForRuntimeVisits(t, runtime, 1)
	v := visits[0]
	if v.UserID != 1 || v.NodeID != 7 || v.DestHost != "127.0.0.1" || v.DestPort != echoPort {
		t.Fatalf("unexpected visit %+v (want dest 127.0.0.1:%d)", v, echoPort)
	}
	if v.Upload != int64(len(payload)) || v.Download != int64(len(payload)) {
		t.Fatalf("visit must carry the byte counts, got upload=%d download=%d", v.Upload, v.Download)
	}
	if v.ClientIP != "127.0.0.1" {
		t.Fatalf("visit must carry the source ip, got %q", v.ClientIP)
	}
}

// DrainTraffic must preserve bytes accumulated on a retired tracker across
// config reloads and Stop — including bytes counted after DrainVisits prunes
// the idle retired tracker — without dropping or double-counting.
func TestRuntimeDrainTrafficPreservesRetiredAcrossReloadAndStop(t *testing.T) {
	runtime := NewRuntime()
	pair := Pair{UserID: 1, NodeID: 7}

	// Generation 1 tracker with an open connection.
	t1 := testTracker()
	c1, s1 := net.Pipe()
	defer func() { _ = s1.Close() }()
	meta := testMetadata("u-1", "vless-7", "203.0.113.9")
	meta.Destination = M.Socksaddr{Fqdn: "reload.example.com", Port: 443}
	meta.Network = "tcp"
	tracked1 := t1.RoutedConnection(context.Background(), c1, meta, nil, nil).(*trackedConn)

	// Simulate bytes transferred before reload.
	tracked1.entry.addUpload(100)
	tracked1.entry.addDownload(200)

	runtime.mu.Lock()
	runtime.tracker = t1
	runtime.mu.Unlock()

	// Drain initial traffic (simulating pre-reload telemetry).
	d1 := runtime.DrainTraffic()
	if d1[pair] != (Traffic{Upload: 100, Download: 200}) {
		t.Fatalf("first drain = %+v, want 100/200", d1[pair])
	}
	if dEmpty := runtime.DrainTraffic(); len(dEmpty) != 0 {
		t.Fatalf("second drain without new traffic must be empty, got %+v", dEmpty)
	}

	// Simulate bytes transferred during buildInstance() before swap, then swap
	// to generation 2 tracker while tracked1 is still open (retired).
	tracked1.entry.addUpload(30)
	tracked1.entry.addDownload(40)

	t2 := testTracker()
	runtime.mu.Lock()
	runtime.pendingTrackers = append(runtime.pendingTrackers, t1)
	runtime.tracker = t2
	runtime.mu.Unlock()

	// Simulate bytes transferred during async teardown on retired t1 AND new
	// traffic on active t2.
	tracked1.entry.addUpload(15)
	tracked1.entry.addDownload(25)
	if err := tracked1.Close(); err != nil {
		t.Fatalf("close tracked1: %v", err)
	}

	c2, s2 := net.Pipe()
	defer func() { _ = s2.Close() }()
	tracked2 := t2.RoutedConnection(context.Background(), c2, meta, nil, nil).(*trackedConn)
	tracked2.entry.addUpload(70)
	tracked2.entry.addDownload(80)

	// DrainVisits prunes the now-idle retired tracker t1; its undrained bytes
	// (30+15=45 up, 40+25=65 down) must be preserved in retiredTraffic.
	visits := runtime.DrainVisits()
	if len(visits) != 1 {
		t.Fatalf("expected 1 visit from retired tracker, got %d", len(visits))
	}

	// DrainTraffic must combine pruned retired traffic (45/65) + active t2 (70/80).
	d2 := runtime.DrainTraffic()
	if d2[pair] != (Traffic{Upload: 115, Download: 145}) {
		t.Fatalf("post-reload drain = %+v, want 115/145", d2[pair])
	}
	if dEmpty := runtime.DrainTraffic(); len(dEmpty) != 0 {
		t.Fatalf("must not double-count after reload drain, got %+v", dEmpty)
	}

	// Now Stop() retires t2; bytes counted right before close must survive Stop.
	if err := runtime.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	tracked2.entry.addUpload(11)
	tracked2.entry.addDownload(22)
	if err := tracked2.Close(); err != nil {
		t.Fatalf("close tracked2: %v", err)
	}
	if !runtime.TrackersIdle() {
		t.Fatal("retired tracker must be idle after close")
	}
	if visits := runtime.DrainVisits(); len(visits) != 1 {
		t.Fatalf("expected 1 post-stop visit, got %d", len(visits))
	}
	d3 := runtime.DrainTraffic()
	if d3[pair] != (Traffic{Upload: 11, Download: 22}) {
		t.Fatalf("post-stop drain = %+v, want 11/22", d3[pair])
	}
	if dEmpty := runtime.DrainTraffic(); len(dEmpty) != 0 {
		t.Fatalf("must not double-count after stop drain, got %+v", dEmpty)
	}
}
