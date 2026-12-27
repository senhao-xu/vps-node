package singbox

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing/common/buf"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

func testTracker() *ConnTracker {
	return NewConnTracker([]UserRef{{
		ID:    1,
		Nodes: []NodeRef{{ID: 7, Protocol: "vless", Port: 443}},
	}})
}

func testMetadata(user, tag, ip string) adapter.InboundContext {
	meta := adapter.InboundContext{User: user, Inbound: tag}
	if ip != "" {
		meta.Source = M.Socksaddr{Addr: netip.MustParseAddr(ip), Port: 4321}
	}
	return meta
}

func findDevice(devices []Device, pair Pair) *Device {
	for i := range devices {
		if devices[i].UserID == pair.UserID && devices[i].NodeID == pair.NodeID {
			return &devices[i]
		}
	}
	return nil
}

func hasIP(device *Device, ip string) bool {
	if device == nil {
		return false
	}
	for _, candidate := range device.IPs {
		if candidate == ip {
			return true
		}
	}
	return false
}

func TestSnapshotCountsEachIPSeparately(t *testing.T) {
	tracker := testTracker()
	for _, ip := range []string{"192.0.2.1", "192.0.2.2", "192.0.2.1"} {
		client, server := net.Pipe()
		defer server.Close()
		conn := tracker.RoutedConnection(t.Context(), client, testMetadata("u-1", "vless-7", ip), nil, nil)
		defer conn.Close()
	}
	counts := map[string]int{}
	for _, d := range tracker.Snapshot().Devices {
		if len(d.IPs) != 1 {
			t.Fatalf("expected a single IP per report: %+v", d)
		}
		counts[d.IPs[0]] = d.Online
	}
	if len(counts) != 2 || counts["192.0.2.1"] != 2 || counts["192.0.2.2"] != 1 {
		t.Fatalf("connection counts: %v", counts)
	}
}

func TestTrackerCountsTCPBytesAndDevices(t *testing.T) {
	tracker := testTracker()
	client, server := net.Pipe()
	defer server.Close()

	wrapped := tracker.RoutedConnection(context.Background(), client, testMetadata("u-1", "vless-7", "203.0.113.9"), nil, nil)
	tracked, ok := wrapped.(*trackedConn)
	if !ok {
		t.Fatal("known user/node connection must be tracked")
	}

	payload := []byte("hello")

	serverRead := make(chan error, 1)
	go func() {
		buffer := make([]byte, len(payload))
		_, err := io.ReadFull(server, buffer)
		serverRead <- err
	}()
	if _, err := tracked.Write(payload); err != nil {
		t.Fatalf("tracked write: %v", err)
	}
	if err := <-serverRead; err != nil {
		t.Fatalf("server read: %v", err)
	}

	serverWrite := make(chan error, 1)
	go func() {
		_, err := server.Write(payload)
		serverWrite <- err
	}()
	inbound := make([]byte, len(payload))
	if _, err := io.ReadFull(tracked, inbound); err != nil {
		t.Fatalf("tracked read: %v", err)
	}
	if err := <-serverWrite; err != nil {
		t.Fatalf("server write: %v", err)
	}

	snapshot := tracker.Snapshot()
	traffic := snapshot.Traffic[Pair{UserID: 1, NodeID: 7}]
	if traffic.Upload != int64(len(payload)) {
		t.Fatalf("read from inbound must be upload, got %d", traffic.Upload)
	}
	if traffic.Download != int64(len(payload)) {
		t.Fatalf("write to inbound must be download, got %d", traffic.Download)
	}
	device := findDevice(snapshot.Devices, Pair{UserID: 1, NodeID: 7})
	if !hasIP(device, "203.0.113.9") {
		t.Fatalf("source ip must be tracked, got %+v", snapshot.Devices)
	}
	if device.Online != 1 {
		t.Fatalf("expected 1 online connection, got %d", device.Online)
	}

	if err := tracked.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	after := tracker.Snapshot()
	if len(after.Devices) != 0 {
		t.Fatalf("closed connection must leave no live state, got %+v", after.Devices)
	}
	if after.Traffic[Pair{UserID: 1, NodeID: 7}].Upload != int64(len(payload)) {
		t.Fatalf("cumulative traffic must survive close, got %+v", after.Traffic)
	}
}

func TestTrackerAggregatesDevicesByIP(t *testing.T) {
	tracker := testTracker()
	firstClient, firstServer := net.Pipe()
	defer firstServer.Close()
	secondClient, secondServer := net.Pipe()
	defer secondServer.Close()

	first := tracker.RoutedConnection(context.Background(), firstClient, testMetadata("u-1", "vless-7", "198.51.100.4"), nil, nil).(*trackedConn)
	second := tracker.RoutedConnection(context.Background(), secondClient, testMetadata("u-1", "vless-7", "198.51.100.4"), nil, nil).(*trackedConn)

	snapshot := tracker.Snapshot()
	if len(snapshot.Devices) != 1 {
		t.Fatalf("connections sharing user/node/ip must aggregate into one device, got %+v", snapshot.Devices)
	}
	if snapshot.Devices[0].Online != 2 || len(snapshot.Devices[0].IPs) != 1 {
		t.Fatalf("expected 2 online connections on one ip, got %+v", snapshot.Devices[0])
	}

	if err := first.Close(); err != nil {
		t.Fatalf("close first: %v", err)
	}
	snapshot = tracker.Snapshot()
	if len(snapshot.Devices) != 1 || snapshot.Devices[0].Online != 1 {
		t.Fatalf("unexpected state after one close: %+v", snapshot.Devices)
	}
	_ = second
}

func TestTrackerEnforcesDeviceLimit(t *testing.T) {
	tracker := NewConnTracker([]UserRef{{
		ID:          1,
		DeviceLimit: 1,
		Nodes:       []NodeRef{{ID: 7, Protocol: "vless", Port: 443}},
	}})

	first, firstServer := net.Pipe()
	defer firstServer.Close()
	if _, ok := tracker.RoutedConnection(context.Background(), first, testMetadata("u-1", "vless-7", "10.0.0.1"), nil, nil).(*trackedConn); !ok {
		t.Fatal("first device must be admitted")
	}

	sameIP, sameServer := net.Pipe()
	defer sameServer.Close()
	if _, ok := tracker.RoutedConnection(context.Background(), sameIP, testMetadata("u-1", "vless-7", "10.0.0.1"), nil, nil).(*trackedConn); !ok {
		t.Fatal("existing device ip must not be counted twice against the limit")
	}

	secondIP, secondServer := net.Pipe()
	defer secondServer.Close()
	if _, ok := tracker.RoutedConnection(context.Background(), secondIP, testMetadata("u-1", "vless-7", "10.0.0.2"), nil, nil).(*trackedConn); ok {
		t.Fatal("new device ip over the limit must be denied")
	}
}

func TestTrackerSkipsUnknownAttribution(t *testing.T) {
	tracker := testTracker()

	unknownUser, closeUser := net.Pipe()
	defer closeUser.Close()
	if _, ok := tracker.RoutedConnection(context.Background(), unknownUser, testMetadata("u-99", "vless-7", "1.2.3.4"), nil, nil).(*trackedConn); ok {
		t.Fatal("unknown user must not be tracked")
	}

	unknownNode, closeNode := net.Pipe()
	defer closeNode.Close()
	if _, ok := tracker.RoutedConnection(context.Background(), unknownNode, testMetadata("u-1", "vless-8", "1.2.3.4"), nil, nil).(*trackedConn); ok {
		t.Fatal("unknown node must not be tracked")
	}

	snapshot := tracker.Snapshot()
	if len(snapshot.Traffic) != 0 || len(snapshot.Devices) != 0 {
		t.Fatalf("unattributed connections must not be reported, got %+v", snapshot)
	}
}

func TestTrackerCountsPacketBytes(t *testing.T) {
	tracker := testTracker()
	fake := &fakePacketConn{next: []byte("up")}
	wrapped := tracker.RoutedPacketConnection(context.Background(), fake, testMetadata("u-1", "vless-7", "203.0.113.9"), nil, nil)
	packet, ok := wrapped.(*trackedPacketConn)
	if !ok {
		t.Fatal("known user/node packet connection must be tracked")
	}

	buffer := buf.New()
	if _, err := packet.ReadPacket(buffer); err != nil {
		t.Fatalf("read packet: %v", err)
	}
	if string(buffer.Bytes()) != "up" {
		t.Fatalf("unexpected packet payload %q", buffer.Bytes())
	}
	buffer.Release()

	if err := packet.WritePacket(buf.As([]byte("down")), M.Socksaddr{}); err != nil {
		t.Fatalf("write packet: %v", err)
	}

	snapshot := tracker.Snapshot()
	traffic := snapshot.Traffic[Pair{UserID: 1, NodeID: 7}]
	if traffic.Upload != 2 || traffic.Download != 4 {
		t.Fatalf("unexpected packet traffic %+v", traffic)
	}
	if err := packet.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if after := tracker.Snapshot(); len(after.Devices) != 0 {
		t.Fatalf("closed packet connection must be released, got %+v", after.Devices)
	}
}

func TestTrackerRecordsVisitDestination(t *testing.T) {
	tracker := testTracker()
	client, server := net.Pipe()
	defer server.Close()

	meta := testMetadata("u-1", "vless-7", "203.0.113.9")
	meta.Destination = M.Socksaddr{Fqdn: "  Example.COM  ", Port: 8443}
	meta.Network = "tcp"
	wrapped := tracker.RoutedConnection(context.Background(), client, meta, nil, nil)
	tracked, ok := wrapped.(*trackedConn)
	if !ok {
		t.Fatal("known connection must be tracked")
	}

	// Visits are recorded at connection close, never at establishment.
	if visits := tracker.drainVisits(); len(visits) != 0 {
		t.Fatalf("open connection must not produce a visit yet, got %+v", visits)
	}
	if err := tracked.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	visits := tracker.drainVisits()
	if len(visits) != 1 {
		t.Fatalf("expected 1 visit, got %d", len(visits))
	}
	v := visits[0]
	if v.UserID != 1 || v.NodeID != 7 {
		t.Fatalf("unexpected attribution %+v", v)
	}
	if v.DestHost != "example.com" || v.DestPort != 8443 || v.Network != "tcp" || v.ClientIP != "203.0.113.9" {
		t.Fatalf("unexpected visit %+v", v)
	}
	if v.Upload != 0 || v.Download != 0 {
		t.Fatalf("connection without traffic must record zero bytes, got %+v", v)
	}
	if second := tracker.drainVisits(); second != nil {
		t.Fatal("drain must clear the queue")
	}
}

func TestTrackerVisitFallsBackToDestinationAddr(t *testing.T) {
	tracker := testTracker()
	client, server := net.Pipe()
	defer server.Close()

	meta := testMetadata("u-1", "vless-7", "203.0.113.9")
	meta.Destination = M.Socksaddr{Addr: netip.MustParseAddr("::ffff:1.2.3.4"), Port: 53}
	meta.Network = "udp"
	wrapped := tracker.RoutedConnection(context.Background(), client, meta, nil, nil)
	if err := wrapped.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	visits := tracker.drainVisits()
	if len(visits) != 1 || visits[0].DestHost != "1.2.3.4" || visits[0].Network != "udp" {
		t.Fatalf("expected mapped address fallback, got %+v", visits)
	}
}

func TestTrackerSkipsEmptyDestination(t *testing.T) {
	tracker := testTracker()
	client, server := net.Pipe()
	defer server.Close()
	wrapped := tracker.RoutedConnection(context.Background(), client, testMetadata("u-1", "vless-7", "203.0.113.9"), nil, nil)
	if err := wrapped.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if visits := tracker.drainVisits(); len(visits) != 0 {
		t.Fatalf("empty destination must be skipped, got %+v", visits)
	}
}

func TestTrackerVisitHostTruncated(t *testing.T) {
	tracker := testTracker()
	client, server := net.Pipe()
	defer server.Close()

	meta := testMetadata("u-1", "vless-7", "203.0.113.9")
	meta.Destination = M.Socksaddr{Fqdn: strings.Repeat("a", 300) + ".example.com", Port: 443}
	wrapped := tracker.RoutedConnection(context.Background(), client, meta, nil, nil)
	if err := wrapped.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	visits := tracker.drainVisits()
	if len(visits) != 1 || len(visits[0].DestHost) != maxVisitHost {
		t.Fatalf("host must be truncated to %d, got %+v", maxVisitHost, visits)
	}

	// Multi-byte UTF-8 host must truncate cleanly on rune boundaries and
	// never emit invalid UTF-8.
	utf8Host := strings.Repeat("中", 100) // 300 bytes, 3 bytes per rune
	got := destinationHost(M.Socksaddr{Fqdn: utf8Host, Port: 443})
	if len(got) > maxVisitHost || !utf8.ValidString(got) {
		t.Fatalf("utf8 host truncation invalid: len=%d valid=%v", len(got), utf8.ValidString(got))
	}
	if len(got) != 252 {
		t.Fatalf("3-byte runes truncated to <=253 must be 252 bytes, got %d", len(got))
	}

	// Invalid UTF-8 bytes must be sanitized before truncation.
	badHost := "bad\xff\xfe.example.com"
	sanitized := destinationHost(M.Socksaddr{Fqdn: badHost, Port: 443})
	if !utf8.ValidString(sanitized) {
		t.Fatalf("invalid utf8 host must be sanitized, got %q", sanitized)
	}
}

func TestTrackerVisitCarriesConnectionBytes(t *testing.T) {
	tracker := testTracker()
	client, server := net.Pipe()

	meta := testMetadata("u-1", "vless-7", "203.0.113.9")
	meta.Destination = M.Socksaddr{Fqdn: "bytes.example.com", Port: 443}
	meta.Network = "tcp"
	wrapped := tracker.RoutedConnection(context.Background(), client, meta, nil, nil)
	tracked, ok := wrapped.(*trackedConn)
	if !ok {
		t.Fatal("known connection must be tracked")
	}

	up := []byte("outbound-request")        // written by the tracked conn → download
	down := []byte("inbound-response-data") // read by the tracked conn → upload

	serverWrite := make(chan error, 1)
	go func() {
		_, err := server.Write(down)
		serverWrite <- err
	}()
	got := make([]byte, len(down))
	if _, err := io.ReadFull(tracked, got); err != nil {
		t.Fatalf("tracked read: %v", err)
	}
	if err := <-serverWrite; err != nil {
		t.Fatalf("server write: %v", err)
	}

	serverRead := make(chan error, 1)
	go func() {
		_, err := io.ReadFull(server, make([]byte, len(up)))
		serverRead <- err
	}()
	if _, err := tracked.Write(up); err != nil {
		t.Fatalf("tracked write: %v", err)
	}
	if err := <-serverRead; err != nil {
		t.Fatalf("server read: %v", err)
	}

	if err := tracked.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	_ = server.Close()

	visits := tracker.drainVisits()
	if len(visits) != 1 {
		t.Fatalf("expected 1 close-time visit, got %d", len(visits))
	}
	v := visits[0]
	// Tracker semantics: bytes read from the inbound side count as upload,
	// bytes written to it count as download.
	if v.Upload != int64(len(down)) || v.Download != int64(len(up)) {
		t.Fatalf("visit must carry the connection's final byte counts, got upload=%d download=%d", v.Upload, v.Download)
	}
	if again := tracker.drainVisits(); again != nil {
		t.Fatalf("second drain must be empty, got %+v", again)
	}
}

func TestTrackerVisitQueueDropsOldest(t *testing.T) {
	tracker := testTracker()
	for i := 0; i < maxVisits+5; i++ {
		client, server := net.Pipe()
		meta := testMetadata("u-1", "vless-7", "203.0.113.9")
		meta.Destination = M.Socksaddr{Fqdn: fmt.Sprintf("host-%d.example.com", i), Port: 443}
		tracked := tracker.RoutedConnection(context.Background(), client, meta, nil, nil)
		_ = server.Close()
		// Records are only produced when the tracked connection closes.
		_ = tracked.Close()
	}

	visits := tracker.drainVisits()
	if len(visits) != maxVisits {
		t.Fatalf("queue must be bounded to %d, got %d", maxVisits, len(visits))
	}
	if visits[0].DestHost != "host-5.example.com" {
		t.Fatalf("oldest visits must be dropped, first is %q", visits[0].DestHost)
	}
	if dropped := tracker.droppedVisits(); dropped != 5 {
		t.Fatalf("expected 5 dropped visits, got %d", dropped)
	}
}

type fakePacketConn struct {
	next []byte
	sent []byte
}

func (f *fakePacketConn) ReadPacket(buffer *buf.Buffer) (M.Socksaddr, error) {
	if f.next == nil {
		return M.Socksaddr{}, io.EOF
	}
	if _, err := buffer.Write(f.next); err != nil {
		return M.Socksaddr{}, err
	}
	f.next = nil
	return M.Socksaddr{}, nil
}

func (f *fakePacketConn) WritePacket(buffer *buf.Buffer, _ M.Socksaddr) error {
	f.sent = append(f.sent, buffer.Bytes()...)
	buffer.Release()
	return nil
}

func (f *fakePacketConn) Close() error                     { return nil }
func (f *fakePacketConn) LocalAddr() net.Addr              { return nil }
func (f *fakePacketConn) SetDeadline(time.Time) error      { return nil }
func (f *fakePacketConn) SetReadDeadline(time.Time) error  { return nil }
func (f *fakePacketConn) SetWriteDeadline(time.Time) error { return nil }

var _ N.PacketConn = (*fakePacketConn)(nil)

func TestTrackerSpeedLimitConfiguration(t *testing.T) {
	unlimited := NewConnTracker([]UserRef{{
		ID:         1,
		SpeedLimit: 0,
		Nodes:      []NodeRef{{ID: 7, Protocol: "vless", Port: 443}},
	}})
	if unlimited.table.userRateLimiters(1) != nil {
		t.Fatal("speed_limit=0 must not install rate limiters")
	}

	limited := NewConnTracker([]UserRef{{
		ID:         1,
		SpeedLimit: 10, // 10 Mbps = 1,250,000 B/s
		Nodes:      []NodeRef{{ID: 7, Protocol: "vless", Port: 443}},
	}})
	rl := limited.table.userRateLimiters(1)
	if rl == nil || rl.up == nil || rl.down == nil {
		t.Fatal("speed_limit>0 must configure both upload and download limiters")
	}
	wantRate := float64(10 * bytesPerMbps)
	if float64(rl.up.Limit()) != wantRate || float64(rl.down.Limit()) != wantRate {
		t.Fatalf("unexpected rate limit: up=%v down=%v want=%v", rl.up.Limit(), rl.down.Limit(), wantRate)
	}
	if rl.up == rl.down {
		t.Fatal("upload and download limiters must be independent")
	}

	// Overflow guard: huge speed limit must not wrap negative.
	huge := NewConnTracker([]UserRef{{
		ID:         2,
		SpeedLimit: 1 << 60,
		Nodes:      []NodeRef{{ID: 7, Protocol: "vless", Port: 443}},
	}})
	if hrl := huge.table.userRateLimiters(2); hrl == nil || hrl.up.Limit() <= 0 || hrl.up.Burst() <= 0 {
		t.Fatalf("huge speed limit must stay positive, got %+v", hrl)
	}
}

func TestTrackerEnforcesSpeedLimitAcrossConnectionsAndDirections(t *testing.T) {
	tracker := NewConnTracker([]UserRef{{
		ID:         1,
		SpeedLimit: 1,
		Nodes:      []NodeRef{{ID: 7, Protocol: "vless", Port: 443}},
	}})
	// Use a tight byte/s limiter so the test finishes quickly and deterministically:
	// 10 KiB/s with 1 KiB burst -> sending 2.5 KiB requires ~150ms of pacing.
	tracker.table.rateLimiters[1] = newUserRateLimitersBPS(10 * 1024)
	tracker.table.rateLimiters[1].up.SetBurst(1024)
	tracker.table.rateLimiters[1].down.SetBurst(1024)

	c1, s1 := net.Pipe()
	defer s1.Close()
	c2, s2 := net.Pipe()
	defer s2.Close()

	t1 := tracker.RoutedConnection(context.Background(), c1, testMetadata("u-1", "vless-7", "10.0.0.1"), nil, nil).(*trackedConn)
	t2 := tracker.RoutedConnection(context.Background(), c2, testMetadata("u-1", "vless-7", "10.0.0.1"), nil, nil).(*trackedConn)
	defer t1.Close()
	defer t2.Close()

	chunk := make([]byte, 1280)
	// Drain writes from server sides in background.
	go func() { _, _ = io.Copy(io.Discard, s1) }()
	go func() { _, _ = io.Copy(io.Discard, s2) }()

	// Two connections share the user's download limiter: 2 * 1280 = 2560 B.
	// First 1024 B comes from initial burst; remaining 1536 B takes ~150ms at 10 KiB/s.
	start := time.Now()
	errCh := make(chan error, 2)
	go func() {
		_, err := t1.Write(chunk)
		errCh <- err
	}()
	go func() {
		_, err := t2.Write(chunk)
		errCh <- err
	}()
	for range 2 {
		if err := <-errCh; err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Fatalf("shared download rate limit did not throttle: elapsed=%v", elapsed)
	}

	// Unwrapped CountFunc path (used by sing/common/bufio CopyExtended & splice)
	// must also enforce upload throttling independently of download.
	_, upCounters := t1.UnwrapReader()
	if len(upCounters) == 0 {
		t.Fatal("UnwrapReader must expose upload count func")
	}
	upStart := time.Now()
	upCounters[0](2560)
	if elapsed := time.Since(upStart); elapsed < 100*time.Millisecond {
		t.Fatalf("unwrapped upload count func did not throttle: elapsed=%v", elapsed)
	}
}

func TestTrackerSpeedLimitUnblocksOnClose(t *testing.T) {
	tracker := NewConnTracker([]UserRef{{
		ID:         1,
		SpeedLimit: 1,
		Nodes:      []NodeRef{{ID: 7, Protocol: "vless", Port: 443}},
	}})
	// 100 bytes/s with 100-byte burst: a 5000-byte transfer would wait ~49s unless canceled.
	tracker.table.rateLimiters[1] = newUserRateLimitersBPS(100)
	tracker.table.rateLimiters[1].down.SetBurst(100)

	client, server := net.Pipe()
	defer server.Close()
	go func() { _, _ = io.Copy(io.Discard, server) }()

	tracked := tracker.RoutedConnection(context.Background(), client, testMetadata("u-1", "vless-7", "10.0.0.1"), nil, nil).(*trackedConn)

	done := make(chan struct{})
	go func() {
		_, _ = tracked.Write(make([]byte, 5000))
		close(done)
	}()

	time.Sleep(25 * time.Millisecond)
	closeStart := time.Now()
	_ = tracked.Close()

	select {
	case <-done:
		if elapsed := time.Since(closeStart); elapsed > time.Second {
			t.Fatalf("Close took too long to unblock rate-limited write: %v", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("rate-limited write did not unblock after Close")
	}
}

func TestTrackerSpeedLimitPacketConn(t *testing.T) {
	tracker := NewConnTracker([]UserRef{{
		ID:         1,
		SpeedLimit: 1,
		Nodes:      []NodeRef{{ID: 7, Protocol: "hysteria2", Port: 443}},
	}})
	tracker.table.rateLimiters[1] = newUserRateLimitersBPS(10 * 1024)
	tracker.table.rateLimiters[1].down.SetBurst(1024)

	fake := &fakePacketConn{}
	packet := tracker.RoutedPacketConnection(context.Background(), fake, testMetadata("u-1", "hysteria2-7", "10.0.0.1"), nil, nil).(*trackedPacketConn)
	defer packet.Close()

	start := time.Now()
	for range 3 {
		if err := packet.WritePacket(buf.As(make([]byte, 800)), M.Socksaddr{}); err != nil {
			t.Fatalf("write packet: %v", err)
		}
	}
	if elapsed := time.Since(start); elapsed < 90*time.Millisecond {
		t.Fatalf("packet download rate limit did not throttle: elapsed=%v", elapsed)
	}
}
