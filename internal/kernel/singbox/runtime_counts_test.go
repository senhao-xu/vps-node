package singbox

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func startEchoServer(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("echo listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func httpProxyEcho(t *testing.T, proxyPort, echoPort int, payload []byte) {
	t.Helper()
	httpProxyEchoWithAuth(t, proxyPort, echoPort, "u-1", "p1", payload)
}

func httpProxyEchoWithAuth(t *testing.T, proxyPort, echoPort int, username, password string, payload []byte) {
	t.Helper()
	_ = httpProxyTunnel(t, proxyPort, echoPort, username, password, payload).Close()
}

// httpProxyTunnel opens an authenticated CONNECT tunnel through the proxy,
// exchanges payload with the echo server and returns the connection still
// open, so the caller decides when the tracked connection ends.
func httpProxyTunnel(t *testing.T, proxyPort, echoPort int, username, password string, payload []byte) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", proxyPort), 3*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	auth := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
	request := fmt.Sprintf("CONNECT 127.0.0.1:%d HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nProxy-Authorization: Basic %s\r\n\r\n",
		echoPort, echoPort, auth)
	if _, err := conn.Write([]byte(request)); err != nil {
		t.Fatalf("connect write: %v", err)
	}
	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("connect status: %v", err)
	}
	if status != "HTTP/1.1 200 Connection established\r\n" {
		t.Fatalf("connect rejected: %q", status)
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
	if _, err := io.ReadFull(reader, echo); err != nil {
		t.Fatalf("echo read: %v", err)
	}
	if string(echo) != string(payload) {
		t.Fatalf("echo mismatch %q", echo)
	}
	return conn
}

func TestRuntimeCountsRealTrafficPerUser(t *testing.T) {
	echoPort := startEchoServer(t)
	proxyPort := freePort(t)

	config := fmt.Sprintf(`{
  "log": {"disabled": true},
  "inbounds": [{
    "type": "http",
    "tag": "http-7",
    "listen": "127.0.0.1",
    "listen_port": %d,
    "users": [{"username": "u-1", "password": "p1"}]
  }],
  "outbounds": [{"type": "direct", "tag": "direct"}]
}`, proxyPort)

	runtime := NewRuntime()
	if err := runtime.Start([]byte(config), []UserRef{{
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

	payload := []byte("hello-embedded-traffic")
	// The tunnel stays open until the devices were inspected: the tracker
	// lists the source IPs of live connections only, so closing it first
	// raced with the tracker's close handling.
	tunnel := httpProxyTunnel(t, proxyPort, echoPort, "u-1", "p1", payload)
	defer tunnel.Close()

	pair := Pair{UserID: 1, NodeID: 7}
	want := int64(len(payload))
	deadline := time.Now().Add(2 * time.Second)
	for {
		traffic := runtime.Snapshot().Traffic[pair]
		if traffic.Upload == want && traffic.Download == want {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("tracker did not count payload %d/%d, got %+v", want, want, traffic)
		}
		time.Sleep(20 * time.Millisecond)
	}

	snapshot := runtime.Snapshot()
	device := findDevice(snapshot.Devices, pair)
	if !hasIP(device, "127.0.0.1") {
		t.Fatalf("expected source ip to be tracked, got %+v", snapshot.Devices)
	}
	report := runtime.Activity(true, true)
	if report.TCP != 1 || len(report.Connections) != 1 || report.Connections[0].Port != echoPort {
		t.Fatalf("live snapshot: %+v", report)
	}
	session := report.Connections[0]
	if runtime.Activity(true, false).Connections[0].Host != "" || runtime.Activity(false, true).Connections != nil {
		t.Fatal("unexpected target or unsolicited detail")
	}

	// Exercise the actual route used by the speed test against a local target.
	probe, err := runtime.DialProbe(t.Context(), "http-7", fmt.Sprintf("127.0.0.1:%d", echoPort))
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	_ = probe.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err = probe.Write(payload); err != nil {
		t.Fatal(err)
	}
	echo := make([]byte, len(payload))
	if _, err = io.ReadFull(probe, echo); err != nil || string(echo) != string(payload) {
		t.Fatalf("probe echo: %q, %v", echo, err)
	}
	if runtime.Activity(false, false).TCP != 1 || runtime.Snapshot().Traffic[pair].Upload != want {
		t.Fatal("probe attributed to subscriber")
	}

	other := httpProxyTunnel(t, proxyPort, echoPort, "u-1", "p1", payload)
	defer other.Close()
	runtime.Disconnect([]string{session.ID})
	runtime.Disconnect([]string{session.ID})
	_ = tunnel.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := tunnel.Read(make([]byte, 1)); err == nil || os.IsTimeout(err) {
		t.Fatalf("selected tunnel did not close: %v", err)
	}
	report = runtime.Activity(true, false)
	if report.TCP != 1 || len(report.Connections) != 1 || report.Connections[0].ID == session.ID {
		t.Fatalf("unrelated connection should survive: %+v", report)
	}
	if got := runtime.Snapshot().Traffic[pair]; got.Upload != 2*want || got.Download != 2*want {
		t.Fatalf("traffic after disconnect: %+v", got)
	}
}
