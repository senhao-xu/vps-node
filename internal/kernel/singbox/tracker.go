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

	// peerDeviceTTL bounds how long remote-server device IPs reported by the
	// panel remain active for cross-server device_limit enforcement. If the
	// panel becomes unreachable, stale remote IPs expire automatically instead
	// of permanently locking out subscribers.
	peerDeviceTTL = 3 * time.Minute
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
	mbps int64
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
	rl := newUserRateLimitersBPS(bps)
	if rl != nil {
		rl.mbps = mbps
	}
	return rl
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
	closing     bool
	lastActive  atomic.Int64
	userID      int64
	nodeID      int64
	inboundTag  string
	ip          string
	destHost    string
	destPort    int
	network     string
	connectedAt time.Time
	ctx         context.Context
	cancel      context.CancelFunc
	limiters    atomic.Pointer[userRateLimiters]
	upload      atomic.Int64
	download    atomic.Int64
	pairUp      *atomic.Int64
	pairDown    *atomic.Int64
}

func (e *connEntry) addUpload(n int64) {
	e.lastActive.Store(time.Now().Unix())
	e.upload.Add(n)
	e.pairUp.Add(n)
	if rl := e.limiters.Load(); rl != nil {
		waitRateLimit(e.ctx, rl.up, n)
	}
}

func (e *connEntry) addDownload(n int64) {
	e.lastActive.Store(time.Now().Unix())
	e.download.Add(n)
	e.pairDown.Add(n)
	if rl := e.limiters.Load(); rl != nil {
		waitRateLimit(e.ctx, rl.down, n)
	}
}

func (e *connEntry) countUp(n int64)   { e.addUpload(n) }
func (e *connEntry) countDown(n int64) { e.addDownload(n) }

type Table struct {
	usersByName  map[string]int64
	nodesByTag   map[string]int64
	allowedPairs map[Pair]bool
	limits       map[int64]int64
	rateLimiters map[int64]*userRateLimiters
}

func buildTable(users []UserRef) *Table {
	return buildTableWithReuse(users, nil)
}

func buildTableWithReuse(users []UserRef, prev *Table) *Table {
	t := &Table{
		usersByName:  map[string]int64{},
		nodesByTag:   map[string]int64{},
		allowedPairs: map[Pair]bool{},
		limits:       map[int64]int64{},
		rateLimiters: map[int64]*userRateLimiters{},
	}
	for _, u := range users {
		t.usersByName[userName(u.ID)] = u.ID
		t.limits[u.ID] = u.DeviceLimit
		if u.SpeedLimit > 0 {
			if prev != nil {
				if existing := prev.rateLimiters[u.ID]; existing != nil && existing.mbps == u.SpeedLimit {
					t.rateLimiters[u.ID] = existing
				}
			}
			if t.rateLimiters[u.ID] == nil {
				if rl := newUserRateLimitersMbps(u.SpeedLimit); rl != nil {
					t.rateLimiters[u.ID] = rl
				}
			}
		}
		for _, n := range u.Nodes {
			t.nodesByTag[inboundTag(n.Protocol, n.ID)] = n.ID
			t.allowedPairs[Pair{UserID: u.ID, NodeID: n.ID}] = true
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

func (t *Table) isAllowed(userID, nodeID int64) bool {
	return t.allowedPairs[Pair{UserID: userID, NodeID: nodeID}]
}

func (t *Table) deviceLimit(userID int64) int64 {
	return t.limits[userID]
}

func userName(id int64) string {
	return "u-" + strconv.FormatInt(id, 10)
}

func isPanelUserName(name string) bool {
	rest, ok := strings.CutPrefix(name, "u-")
	if !ok || rest == "" {
		return false
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] < '0' || rest[i] > '9' {
			return false
		}
	}
	return true
}

func inboundTag(protocol string, id int64) string {
	return protocol + "-" + strconv.FormatInt(id, 10)
}

type revokedGrant struct {
	user    string
	inbound string
}

type ConnTracker struct {
	mu      sync.Mutex
	table   *Table
	revoked map[revokedGrant]bool
	nextID  uint64
	pairs   map[Pair]*pairCounters
	drained map[Pair]Traffic
	live    map[uint64]*connEntry
	userIPs map[int64]map[string]int

	peerIPs          map[int64]map[string]struct{}
	peerIPsUpdatedAt time.Time
	now              func() time.Time

	visitsDisabled atomic.Bool
	visitMu        sync.Mutex
	visits         []Visit
	visitHead      int
	visitCount     int
	visitsDropped  int64
}

func NewConnTracker(users []UserRef) *ConnTracker {
	return &ConnTracker{
		table:   buildTable(users),
		pairs:   map[Pair]*pairCounters{},
		drained: map[Pair]Traffic{},
		live:    map[uint64]*connEntry{},
		userIPs: map[int64]map[string]int{},
		now:     time.Now,
	}
}

func (t *ConnTracker) nowTime() time.Time {
	if t.now != nil {
		return t.now()
	}
	return time.Now()
}

// SetVisitsEnabled toggles close-time visit recording on this tracker. When
// disabled, recordVisit becomes a zero-allocation no-op and any buffered visits
// are discarded immediately.
func (t *ConnTracker) SetVisitsEnabled(enabled bool) {
	t.visitsDisabled.Store(!enabled)
	if !enabled {
		t.visitMu.Lock()
		t.visits = nil
		t.visitHead = 0
		t.visitCount = 0
		t.visitMu.Unlock()
	}
}

// SetPeerDeviceIPs replaces the snapshot of active device IPs observed on other
// servers for cross-server device_limit enforcement.
func (t *ConnTracker) SetPeerDeviceIPs(byUser map[int64][]string) {
	t.setPeerDeviceIPs(byUser, t.nowTime())
}

// SetPeerDeviceIPsAt is SetPeerDeviceIPs with an explicit capture instant. A
// tracker rebuilt from a remembered snapshot must keep that snapshot's age:
// stamping it as observed now would revive remote IPs that already outlived
// peerDeviceTTL and let them block new devices again.
func (t *ConnTracker) SetPeerDeviceIPsAt(byUser map[int64][]string, at time.Time) {
	t.setPeerDeviceIPs(byUser, at)
}

func (t *ConnTracker) setPeerDeviceIPs(byUser map[int64][]string, at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(byUser) == 0 {
		t.peerIPs = nil
		t.peerIPsUpdatedAt = time.Time{}
		return
	}
	next := make(map[int64]map[string]struct{}, len(byUser))
	for userID, ips := range byUser {
		if len(ips) == 0 {
			continue
		}
		set := make(map[string]struct{}, len(ips))
		for _, ip := range ips {
			if ip != "" {
				set[ip] = struct{}{}
			}
		}
		if len(set) > 0 {
			next[userID] = set
		}
	}
	t.peerIPs = next
	t.peerIPsUpdatedAt = at
}

// UpdateUsers hot-swaps user authorization, speed limits, and device limits on
// the running tracker without restarting the sing-box instance. Any grant
// listed in revoked is denied for new connections immediately, and live
// connections whose (user, node) grant was revoked are closed immediately;
// surviving connections pick up updated speed limiters in place.
func (t *ConnTracker) UpdateUsers(users []UserRef, revoked []revokedGrant) {
	t.mu.Lock()
	nextTable := buildTableWithReuse(users, t.table)
	t.table = nextTable
	if len(revoked) == 0 {
		t.revoked = nil
	} else {
		rev := make(map[revokedGrant]bool, len(revoked))
		for _, g := range revoked {
			rev[g] = true
		}
		t.revoked = rev
	}

	var toClose []func() error
	var toCancel []context.CancelFunc
	for _, e := range t.live {
		if t.revoked[revokedGrant{user: userName(e.userID), inbound: e.inboundTag}] || !nextTable.isAllowed(e.userID, e.nodeID) {
			e.closing = true
			toCancel = append(toCancel, e.cancel)
			if e.closeConn != nil {
				toClose = append(toClose, e.closeConn)
			}
			continue
		}
		e.limiters.Store(nextTable.userRateLimiters(e.userID))
	}
	t.mu.Unlock()

	for _, cancel := range toCancel {
		cancel()
	}
	for _, closeConn := range toClose {
		_ = closeConn()
	}
}

func (t *ConnTracker) activePeerIPsLocked(userID int64) map[string]struct{} {
	if len(t.peerIPs) == 0 || t.peerIPsUpdatedAt.IsZero() {
		return nil
	}
	if t.nowTime().Sub(t.peerIPsUpdatedAt) > peerDeviceTTL {
		return nil
	}
	return t.peerIPs[userID]
}

func (t *ConnTracker) exceedsDeviceLimitLocked(userID int64, ip string, limit int64) bool {
	if limit <= 0 || ip == "" {
		return false
	}
	local := t.userIPs[userID]
	if local[ip] > 0 {
		return false
	}
	peer := t.activePeerIPsLocked(userID)
	if len(peer) == 0 {
		return int64(len(local)) >= limit
	}
	// If this IP is already active on another server, admitting it locally does
	// not add a distinct device.
	if _, ok := peer[ip]; ok {
		return false
	}
	distinct := int64(len(local))
	for peerIP := range peer {
		if local[peerIP] == 0 {
			distinct++
		}
	}
	return distinct >= limit
}

func (t *ConnTracker) entry(metadata adapter.InboundContext) (*connEntry, admission) {
	ip := sourceAddr(metadata.Source)

	t.mu.Lock()
	defer t.mu.Unlock()

	if len(t.revoked) > 0 && t.revoked[revokedGrant{user: metadata.User, inbound: metadata.Inbound}] {
		return nil, admissionDenied
	}

	userID, ok := t.table.userID(metadata.User)
	if !ok {
		return nil, admissionUntracked
	}
	nodeID, ok := t.table.nodeID(metadata)
	if !ok {
		return nil, admissionUntracked
	}
	if !t.table.isAllowed(userID, nodeID) {
		return nil, admissionDenied
	}

	if limit := t.table.deviceLimit(userID); t.exceedsDeviceLimitLocked(userID, ip, limit) {
		return nil, admissionDenied
	}

	pair := Pair{UserID: userID, NodeID: nodeID}
	counters := t.pairs[pair]
	if counters == nil {
		counters = &pairCounters{}
		t.pairs[pair] = counters
	}
	t.nextID++
	connCtx, cancel := context.WithCancel(context.Background())
	e := &connEntry{
		id:          t.nextID,
		key:         rand.Text(),
		userID:      userID,
		nodeID:      nodeID,
		inboundTag:  metadata.Inbound,
		ip:          ip,
		destHost:    destinationHost(metadata.Destination),
		destPort:    int(metadata.Destination.Port),
		network:     metadata.Network,
		connectedAt: time.Now(),
		ctx:         connCtx,
		cancel:      cancel,
		pairUp:      &counters.upload,
		pairDown:    &counters.download,
	}
	e.limiters.Store(t.table.userRateLimiters(userID))
	t.live[e.id] = e
	if ip != "" {
		ips := t.userIPs[userID]
		if ips == nil {
			ips = map[string]int{}
			t.userIPs[userID] = ips
		}
		ips[ip]++
	}
	return e, admissionTracked
}

// recordVisit buffers one close-time visit. Connections only produce a record
// when they are released, so the entry carries the connection's final byte
// counters; entries without a destination (host == "") are skipped. The host
// was already lowercased and truncated at entry time.
func (t *ConnTracker) recordVisit(e *connEntry) {
	if t.visitsDisabled.Load() || e.destHost == "" {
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
	// SetVisitsEnabled may have landed between the check above and this lock;
	// a record buffered after it cleared the buffer would still be reported
	// for a collection the panel has already turned off.
	if t.visitsDisabled.Load() {
		return
	}
	if len(t.visits) < maxVisits {
		t.visits = append(t.visits, visit)
		t.visitCount = len(t.visits)
		return
	}
	t.visits[t.visitHead] = visit
	t.visitHead = (t.visitHead + 1) % maxVisits
	t.visitsDropped++
}

func (t *ConnTracker) drainVisits() []Visit {
	t.visitMu.Lock()
	defer t.visitMu.Unlock()
	if t.visitCount == 0 {
		return nil
	}
	var visits []Visit
	if t.visitHead == 0 {
		visits = t.visits[:t.visitCount]
	} else {
		visits = make([]Visit, t.visitCount)
		n := copy(visits, t.visits[t.visitHead:])
		copy(visits[n:], t.visits[:t.visitHead])
	}
	t.visits = nil
	t.visitHead = 0
	t.visitCount = 0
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
	if _, existed := t.live[e.id]; existed {
		delete(t.live, e.id)
		if e.ip != "" {
			if ips := t.userIPs[e.userID]; ips != nil {
				if ips[e.ip] <= 1 {
					delete(ips, e.ip)
					if len(ips) == 0 {
						delete(t.userIPs, e.userID)
					}
				} else {
					ips[e.ip]--
				}
			}
		}
	}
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
