package singbox

import (
	"context"
	"crypto/rand"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-tun"
	"github.com/sagernet/sing/common/buf"
	singbufio "github.com/sagernet/sing/common/bufio"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"golang.org/x/time/rate"
)

const (
	maxVisits    = 10000
	maxVisitHost = 253

	// Speed limits are configured in Mbps (decimal megabits/s = 125,000 B/s).
	bytesPerMbps   = int64(125_000)
	maxBytesPerSec = int64(1 << 50)
	minRateBurst   = int64(32 * 1024)
	maxRateBurst   = int64(1 << 20)
)

type admission int

const (
	admissionTracked admission = iota
	admissionUntracked
	admissionDenied
)

type pairCounters struct {
	upload   atomic.Int64
	download atomic.Int64
}

type userRateLimiters struct {
	up   *rate.Limiter
	down *rate.Limiter
}

func newUserRateLimitersMbps(mbps int64) *userRateLimiters {
	if mbps <= 0 {
		return nil
	}
	var bps int64
	if mbps >= maxBytesPerSec/bytesPerMbps {
		bps = maxBytesPerSec
	} else {
		bps = mbps * bytesPerMbps
	}
	return newUserRateLimitersBPS(bps)
}

func newUserRateLimitersBPS(bytesPerSec int64) *userRateLimiters {
	if bytesPerSec <= 0 {
		return nil
	}
	burst := bytesPerSec / 4
	if burst < minRateBurst {
		burst = minRateBurst
	}
	if burst > maxRateBurst {
		burst = maxRateBurst
	}
	if burst > bytesPerSec {
		burst = bytesPerSec
	}
	return &userRateLimiters{
		up:   rate.NewLimiter(rate.Limit(bytesPerSec), int(burst)),
		down: rate.NewLimiter(rate.Limit(bytesPerSec), int(burst)),
	}
}

func waitRateLimit(ctx context.Context, limiter *rate.Limiter, n int64) {
	if limiter == nil || n <= 0 {
		return
	}
	burst := int64(limiter.Burst())
	if burst <= 0 {
		return
	}
	for n > 0 {
		step := int(min(n, burst))
		if err := limiter.WaitN(ctx, step); err != nil {
			return
		}
		n -= int64(step)
	}
}

type connEntry struct {
	id          uint64
	key         string
	closeConn   func() error
	lastActive  atomic.Int64
	userID      int64
	nodeID      int64
	ip          string
	destHost    string
	destPort    int
	network     string
	connectedAt time.Time
	ctx         context.Context
	cancel      context.CancelFunc
	upLimit     *rate.Limiter
	downLimit   *rate.Limiter
	upload      atomic.Int64
	download    atomic.Int64
	pairUp      *atomic.Int64
	pairDown    *atomic.Int64
}

func (e *connEntry) addUpload(n int64) {
	e.lastActive.Store(time.Now().Unix())
	e.upload.Add(n)
	e.pairUp.Add(n)
	waitRateLimit(e.ctx, e.upLimit, n)
}

func (e *connEntry) addDownload(n int64) {
	e.lastActive.Store(time.Now().Unix())
	e.download.Add(n)
	e.pairDown.Add(n)
	waitRateLimit(e.ctx, e.downLimit, n)
}

func (e *connEntry) countUp(n int64)   { e.addUpload(n) }
func (e *connEntry) countDown(n int64) { e.addDownload(n) }

type Table struct {
	usersByName  map[string]int64
	nodesByTag   map[string]int64
	limits       map[int64]int64
	rateLimiters map[int64]*userRateLimiters
}

func buildTable(users []UserRef) *Table {
	t := &Table{
		usersByName:  map[string]int64{},
		nodesByTag:   map[string]int64{},
		limits:       map[int64]int64{},
		rateLimiters: map[int64]*userRateLimiters{},
	}
	for _, u := range users {
		t.usersByName[userName(u.ID)] = u.ID
		t.limits[u.ID] = u.DeviceLimit
		if rl := newUserRateLimitersMbps(u.SpeedLimit); rl != nil {
			t.rateLimiters[u.ID] = rl
		}
		for _, n := range u.Nodes {
			t.nodesByTag[inboundTag(n.Protocol, n.ID)] = n.ID
		}
	}
	return t
}

func (t *Table) userRateLimiters(userID int64) *userRateLimiters {
	return t.rateLimiters[userID]
}

func (t *Table) userID(name string) (int64, bool) {
	id, ok := t.usersByName[name]
	return id, ok
}

func (t *Table) nodeID(metadata adapter.InboundContext) (int64, bool) {
	id, ok := t.nodesByTag[metadata.Inbound]
	return id, ok
}

func (t *Table) deviceLimit(userID int64) int64 {
	return t.limits[userID]
}

func userName(id int64) string {
	return "u-" + strconv.FormatInt(id, 10)
}

func inboundTag(protocol string, id int64) string {
	return protocol + "-" + strconv.FormatInt(id, 10)
}

type ConnTracker struct {
	table *Table

	mu      sync.Mutex
	nextID  uint64
	pairs   map[Pair]*pairCounters
	drained map[Pair]Traffic
	live    map[uint64]*connEntry

	visitMu       sync.Mutex
	visits        []Visit
	visitsDropped int64
}

func NewConnTracker(users []UserRef) *ConnTracker {
	return &ConnTracker{
		table:   buildTable(users),
		pairs:   map[Pair]*pairCounters{},
		drained: map[Pair]Traffic{},
		live:    map[uint64]*connEntry{},
	}
}

func (t *ConnTracker) entry(metadata adapter.InboundContext) (*connEntry, admission) {
	userID, ok := t.table.userID(metadata.User)
	if !ok {
		return nil, admissionUntracked
	}
	nodeID, ok := t.table.nodeID(metadata)
	if !ok {
		return nil, admissionUntracked
	}
	ip := sourceAddr(metadata.Source)

	t.mu.Lock()
	defer t.mu.Unlock()

	if limit := t.table.deviceLimit(userID); limit > 0 && ip != "" {
		alive := map[string]bool{}
		for _, e := range t.live {
			if e.userID == userID && e.ip != "" {
				alive[e.ip] = true
			}
		}
		if !alive[ip] && int64(len(alive)) >= limit {
			return nil, admissionDenied
		}
	}

	pair := Pair{UserID: userID, NodeID: nodeID}
	counters := t.pairs[pair]
	if counters == nil {
		counters = &pairCounters{}
		t.pairs[pair] = counters
	}
	t.nextID++
	connCtx, cancel := context.WithCancel(context.Background())
	var upLimit, downLimit *rate.Limiter
	if rl := t.table.userRateLimiters(userID); rl != nil {
		upLimit, downLimit = rl.up, rl.down
	}
	e := &connEntry{
		id:          t.nextID,
		key:         rand.Text(),
		userID:      userID,
		nodeID:      nodeID,
		ip:          ip,
		destHost:    destinationHost(metadata.Destination),
		destPort:    int(metadata.Destination.Port),
		network:     metadata.Network,
		connectedAt: time.Now(),
		ctx:         connCtx,
		cancel:      cancel,
		upLimit:     upLimit,
		downLimit:   downLimit,
		pairUp:      &counters.upload,
		pairDown:    &counters.download,
	}
	t.live[e.id] = e
	return e, admissionTracked
}

// recordVisit buffers one close-time visit. Connections only produce a record
// when they are released, so the entry carries the connection's final byte
// counters; entries without a destination (host == "") are skipped. The host
// was already lowercased and truncated at entry time.
func (t *ConnTracker) recordVisit(e *connEntry) {
	if e.destHost == "" {
		return
	}
	visit := Visit{
		UserID:   e.userID,
		NodeID:   e.nodeID,
		DestHost: e.destHost,
		DestPort: e.destPort,
		Network:  e.network,
		ClientIP: e.ip,
		Upload:   e.upload.Load(),
		Download: e.download.Load(),
		At:       time.Now(),
	}

	t.visitMu.Lock()
	defer t.visitMu.Unlock()
	if len(t.visits) >= maxVisits {
		t.visits = t.visits[1:]
		t.visitsDropped++
	}
	t.visits = append(t.visits, visit)
}

func (t *ConnTracker) drainVisits() []Visit {
	t.visitMu.Lock()
	defer t.visitMu.Unlock()
	visits := t.visits
	t.visits = nil
	return visits
}

func (t *ConnTracker) droppedVisits() int64 {
	t.visitMu.Lock()
	defer t.visitMu.Unlock()
	return t.visitsDropped
}

func destinationHost(destination M.Socksaddr) string {
	host := strings.TrimSpace(destination.Fqdn)
	if host == "" && destination.Addr.IsValid() {
		host = destination.Addr.Unmap().String()
	}
	host = strings.ToLower(strings.TrimSpace(host))
	return truncateUTF8(host, maxVisitHost)
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for i, r := range s {
		size := utf8.RuneLen(r)
		if i+size > maxBytes {
			break
		}
		n = i + size
	}
	return s[:n]
}

// drainTraffic returns incremental per-pair byte deltas since the previous
// drainTraffic call on this tracker. Counters are monotonic per tracker, so
// repeated drains never double-count.
func (t *ConnTracker) drainTraffic() map[Pair]Traffic {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.pairs) == 0 {
		return nil
	}
	var deltas map[Pair]Traffic
	for pair, counters := range t.pairs {
		cur := Traffic{
			Upload:   counters.upload.Load(),
			Download: counters.download.Load(),
		}
		prev := t.drained[pair]
		up := cur.Upload - prev.Upload
		down := cur.Download - prev.Download
		if up > 0 || down > 0 {
			if deltas == nil {
				deltas = make(map[Pair]Traffic, len(t.pairs))
			}
			deltas[pair] = Traffic{Upload: up, Download: down}
			t.drained[pair] = cur
		}
	}
	return deltas
}

func (t *ConnTracker) release(e *connEntry) {
	e.cancel()
	// Buffer the close-time visit before the entry leaves the live set: an
	// empty live set then guarantees every release has finished recordVisit,
	// which is what lets Runtime prune retired trackers without losing
	// straggler records.
	t.recordVisit(e)
	t.mu.Lock()
	delete(t.live, e.id)
	t.mu.Unlock()
}

// cancelLive cancels the rate-limiter wait contexts of all currently active
// connections without retiring the tracker itself, so teardown or config reload
// never stalls waiting for token refills while still allowing rollback to reuse
// this tracker for subsequent connections.
func (t *ConnTracker) cancelLive() {
	t.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(t.live))
	for _, e := range t.live {
		cancels = append(cancels, e.cancel)
	}
	t.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// hasLive reports whether any tracked connection has not been released yet.
func (t *ConnTracker) hasLive() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.live) > 0
}

func (t *ConnTracker) RoutedConnection(_ context.Context, conn net.Conn, metadata adapter.InboundContext, _ adapter.Rule, _ adapter.Outbound) net.Conn {
	e, status := t.entry(metadata)
	if status == admissionDenied {
		_ = conn.Close()
		return conn
	}
	if status != admissionTracked {
		return conn
	}
	tracked := &trackedConn{
		ExtendedConn: singbufio.NewExtendedConn(conn),
		entry:        e,
		tracker:      t,
	}
	t.attach(e, tracked.Close)
	return tracked
}

func (t *ConnTracker) RoutedPacketConnection(_ context.Context, conn N.PacketConn, metadata adapter.InboundContext, _ adapter.Rule, _ adapter.Outbound) N.PacketConn {
	e, status := t.entry(metadata)
	if status == admissionDenied {
		_ = conn.Close()
		return conn
	}
	if status != admissionTracked {
		return conn
	}
	tracked := &trackedPacketConn{PacketConn: conn, entry: e, tracker: t}
	t.attach(e, tracked.Close)
	return tracked
}

func (t *ConnTracker) RoutedFlow(_ context.Context, _ adapter.InboundContext, _ adapter.Rule, _ adapter.Outbound) tun.FlowTracker {
	return nil
}

func (t *ConnTracker) Snapshot() Snapshot {
	t.mu.Lock()
	defer t.mu.Unlock()

	snap := Snapshot{
		Traffic: make(map[Pair]Traffic, len(t.pairs)),
	}
	for pair, counters := range t.pairs {
		snap.Traffic[pair] = Traffic{
			Upload:   counters.upload.Load(),
			Download: counters.download.Load(),
		}
	}

	type deviceKey struct {
		Pair
		ip string
	}
	byIP := make(map[deviceKey]int)
	for _, e := range t.live {
		byIP[deviceKey{Pair{e.userID, e.nodeID}, e.ip}]++
	}
	for key, count := range byIP {
		device := Device{UserID: key.UserID, NodeID: key.NodeID, Online: count}
		if key.ip != "" {
			device.IPs = []string{key.ip}
		}
		snap.Devices = append(snap.Devices, device)
	}
	return snap
}

type trackedConn struct {
	N.ExtendedConn
	entry   *connEntry
	tracker *ConnTracker
	once    sync.Once
}

func (c *trackedConn) Read(p []byte) (int, error) {
	n, err := c.ExtendedConn.Read(p)
	if n > 0 {
		c.entry.addUpload(int64(n))
	}
	return n, err
}

func (c *trackedConn) ReadBuffer(buffer *buf.Buffer) error {
	before := buffer.Len()
	err := c.ExtendedConn.ReadBuffer(buffer)
	if delta := buffer.Len() - before; err == nil && delta > 0 {
		c.entry.addUpload(int64(delta))
	}
	return err
}

func (c *trackedConn) Write(p []byte) (int, error) {
	n, err := c.ExtendedConn.Write(p)
	if n > 0 {
		c.entry.addDownload(int64(n))
	}
	return n, err
}

func (c *trackedConn) WriteBuffer(buffer *buf.Buffer) error {
	length := int64(buffer.Len())
	err := c.ExtendedConn.WriteBuffer(buffer)
	if err == nil && length > 0 {
		c.entry.addDownload(length)
	}
	return err
}

func (c *trackedConn) Close() error {
	var err error
	c.once.Do(func() {
		c.entry.cancel()
		err = c.ExtendedConn.Close()
		c.tracker.release(c.entry)
	})
	return err
}

func (c *trackedConn) Upstream() any {
	return c.ExtendedConn
}

func (c *trackedConn) UnwrapReader() (io.Reader, []N.CountFunc) {
	return c.ExtendedConn, []N.CountFunc{c.entry.countUp}
}

func (c *trackedConn) UnwrapWriter() (io.Writer, []N.CountFunc) {
	return c.ExtendedConn, []N.CountFunc{c.entry.countDown}
}

type trackedPacketConn struct {
	N.PacketConn
	entry   *connEntry
	tracker *ConnTracker
	once    sync.Once
}

func (c *trackedPacketConn) ReadPacket(buffer *buf.Buffer) (M.Socksaddr, error) {
	before := buffer.Len()
	destination, err := c.PacketConn.ReadPacket(buffer)
	if delta := buffer.Len() - before; err == nil && delta > 0 {
		c.entry.addUpload(int64(delta))
	}
	return destination, err
}

func (c *trackedPacketConn) WritePacket(buffer *buf.Buffer, destination M.Socksaddr) error {
	length := int64(buffer.Len())
	err := c.PacketConn.WritePacket(buffer, destination)
	if err == nil && length > 0 {
		c.entry.addDownload(length)
	}
	return err
}

func (c *trackedPacketConn) Close() error {
	var err error
	c.once.Do(func() {
		c.entry.cancel()
		err = c.PacketConn.Close()
		c.tracker.release(c.entry)
	})
	return err
}

func (c *trackedPacketConn) Upstream() any {
	return c.PacketConn
}

func (c *trackedPacketConn) UnwrapPacketReader() (N.PacketReader, []N.CountFunc) {
	return c.PacketConn, []N.CountFunc{c.entry.countUp}
}

func (c *trackedPacketConn) UnwrapPacketWriter() (N.PacketWriter, []N.CountFunc) {
	return c.PacketConn, []N.CountFunc{c.entry.countDown}
}

func sourceAddr(addr M.Socksaddr) string {
	if addr.Addr.IsValid() {
		return addr.Addr.Unmap().String()
	}
	return addr.AddrString()
}
