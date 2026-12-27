package singbox

import (
	"cmp"
	"context"
	"errors"
	"net"
	"slices"
	"time"

	"github.com/sagernet/sing-box/adapter"
	M "github.com/sagernet/sing/common/metadata"

	"vps-node/internal/agentstate"
)

func (t *ConnTracker) attach(e *connEntry, closeConn func() error) {
	t.mu.Lock()
	e.closeConn = closeConn
	closing := e.closing
	t.mu.Unlock()
	if closing && closeConn != nil {
		_ = closeConn()
	}
}

func (r *Runtime) currentTracker() *ConnTracker {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tracker
}

// A snapshot is requested only while an administrator is watching. Keep
// counters for every connection even when the detail view reaches its cap.
func (r *Runtime) Activity(watch, targets bool) agentstate.LiveReport {
	t := r.currentTracker()
	var report agentstate.LiveReport
	if watch {
		report.Connections = []agentstate.Connection{}
	}
	if t == nil {
		return report
	}
	var entries []*connEntry
	t.mu.Lock()
	for _, e := range t.live {
		if e.network == "udp" {
			report.UDP++
		} else {
			report.TCP++
		}
		if watch && e.closeConn != nil {
			entries = append(entries, e)
		}
	}
	t.mu.Unlock()
	// IDs increase in creation order. Sort outside the lock and copy only
	// the entries we will send, even on hosts with many live connections.
	slices.SortFunc(entries, func(a, b *connEntry) int { return cmp.Compare(b.id, a.id) })
	for _, e := range entries[:min(len(entries), agentstate.MaxSessions)] {
		c := agentstate.Connection{ID: e.key, UserID: e.userID, NodeID: e.nodeID, IP: e.ip, Network: e.network,
			Upload: e.upload.Load(), Download: e.download.Load(), Started: e.connectedAt.Unix(), Active: max(e.connectedAt.Unix(), e.lastActive.Load())}
		if targets {
			c.Host, c.Port = e.destHost, e.destPort
		}
		report.Connections = append(report.Connections, c)
	}
	return report
}

func (r *Runtime) Disconnect(ids []string) {
	t := r.currentTracker()
	if t == nil || len(ids) == 0 {
		return
	}
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	var closeList []func() error
	var cancelList []context.CancelFunc
	t.mu.Lock()
	for _, e := range t.live {
		if wanted[e.key] {
			e.closing = true
			cancelList = append(cancelList, e.cancel)
			if e.closeConn != nil {
				closeList = append(closeList, e.closeConn)
			}
		}
	}
	t.mu.Unlock()
	for _, cancel := range cancelList {
		cancel()
	}
	// Closing a connection re-enters the tracker to release its counters.
	for _, closeConn := range closeList {
		_ = closeConn()
	}
}

// Route the probe through this inbound's live policy without borrowing any
// subscriber credentials or attributing test traffic to a customer.
func (r *Runtime) DialProbe(ctx context.Context, tag, addr string) (net.Conn, error) {
	r.mu.Lock()
	inst := r.inst
	r.mu.Unlock()
	if inst == nil {
		return nil, errors.New("proxy stopped")
	}
	in, ok := inst.Inbound().Get(tag)
	if !ok {
		return nil, errors.New("inbound unavailable")
	}
	client, server := net.Pipe()
	meta := adapter.InboundContext{Inbound: tag, InboundType: in.Type(), Destination: M.ParseSocksaddr(addr), Source: M.ParseSocksaddr("127.0.0.1:0")}
	probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	stop := context.AfterFunc(probeCtx, func() { _ = server.Close() })
	go inst.Router().RouteConnectionEx(probeCtx, server, meta, func(error) {
		stop()
		cancel()
		_ = server.Close()
	})
	return client, nil
}
