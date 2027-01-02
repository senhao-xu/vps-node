package singbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	box "github.com/sagernet/sing-box"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/include"
	"github.com/sagernet/sing-box/option"
	singJSON "github.com/sagernet/sing/common/json"
	"github.com/sagernet/sing/service"
)

type Runtime struct {
	mu              sync.Mutex
	inst            *box.Box
	tracker         *ConnTracker
	pendingTrackers []*ConnTracker
	retiredTraffic  map[Pair]Traffic
	runningConfig   []byte
	lastConfig      []byte
	lastUsers       []UserRef
	peerDeviceIPs   map[int64][]string
	peerDeviceIPsAt time.Time
	visitsDisabled  atomic.Bool
	stopGen         uint64
	cachePath       string
	cacheTempDir    string
	cachePathIsTemp bool
}

func NewRuntime() *Runtime {
	return &Runtime{}
}

// SetVisitsEnabled toggles close-time visit recording for the active tracker,
// every retired tracker still draining its connections, and any future tracker
// created by Start/Reload. A retired tracker keeps recording close-time visits
// for connections that wind down asynchronously, so leaving it on would report
// visits for a collection the panel has already turned off.
func (r *Runtime) SetVisitsEnabled(enabled bool) {
	r.visitsDisabled.Store(!enabled)
	r.mu.Lock()
	trackers := make([]*ConnTracker, 0, len(r.pendingTrackers)+1)
	trackers = append(trackers, r.pendingTrackers...)
	if r.tracker != nil {
		trackers = append(trackers, r.tracker)
	}
	r.mu.Unlock()
	for _, tracker := range trackers {
		tracker.SetVisitsEnabled(enabled)
	}
}

// SetPeerDeviceIPs updates remote-server active device IPs on the active
// tracker and remembers them, with their capture instant, across future
// reloads.
func (r *Runtime) SetPeerDeviceIPs(byUser map[int64][]string) {
	cloned := clonePeerDeviceIPs(byUser)
	r.mu.Lock()
	r.peerDeviceIPs = cloned
	tracker := r.tracker
	if tracker != nil {
		r.peerDeviceIPsAt = tracker.nowTime()
	} else {
		r.peerDeviceIPsAt = time.Now()
	}
	at := r.peerDeviceIPsAt
	r.mu.Unlock()
	if tracker != nil {
		tracker.SetPeerDeviceIPsAt(cloned, at)
	}
}

func clonePeerDeviceIPs(in map[int64][]string) map[int64][]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[int64][]string, len(in))
	for id, ips := range in {
		if len(ips) > 0 {
			out[id] = append([]string(nil), ips...)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (r *Runtime) Start(configJSON []byte, users []UserRef) error {
	r.mu.Lock()
	gen := r.stopGen
	cachePath := r.ensureCachePathLocked()
	r.mu.Unlock()

	prepared, err := prepareConfigWithCachePath(bytes.Clone(configJSON), cachePath)
	if err != nil {
		return err
	}
	userSnapshot := cloneUserRefs(users)

	// Fast zero-disruption path: when the running sing-box instance already
	// matches the desired config (e.g. speed_limit / device_limit updates) or
	// differs only by removed panel users (disable / expire / quota / revoke),
	// update the tracker in place and close only revoked user connections
	// without tearing down box.Box for healthy subscribers.
	r.mu.Lock()
	if r.stopGen == gen && r.inst != nil && r.tracker != nil {
		if compatible, revoked := hotUpdateDiff(r.runningConfig, prepared); compatible {
			tracker := r.tracker
			r.lastConfig = prepared
			r.lastUsers = userSnapshot
			r.mu.Unlock()
			tracker.UpdateUsers(userSnapshot, revoked)
			return nil
		}
	}
	peerIPs := clonePeerDeviceIPs(r.peerDeviceIPs)
	peerIPsAt := r.peerDeviceIPsAt
	r.mu.Unlock()

	tracker := NewConnTracker(userSnapshot)
	tracker.SetVisitsEnabled(!r.visitsDisabled.Load())
	if len(peerIPs) > 0 {
		tracker.SetPeerDeviceIPsAt(peerIPs, peerIPsAt)
	}
	inst, err := buildInstance(prepared, tracker)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopGen != gen {
		_ = inst.Close()
		return errors.New("sing-box runtime stopped concurrently")
	}
	// A heartbeat can flip visits or replace the peer snapshot while the
	// instance was building. Adopt the latest values before this tracker
	// starts serving, otherwise it keeps the build-time snapshot until the
	// next explicit update.
	tracker.SetVisitsEnabled(!r.visitsDisabled.Load())
	if len(r.peerDeviceIPs) > 0 {
		tracker.SetPeerDeviceIPsAt(r.peerDeviceIPs, r.peerDeviceIPsAt)
	}
	previousTracker := r.tracker
	_ = r.stopLocked()
	// stopLocked() closed the previous instance. Its tracked connections wind
	// down asynchronously (the relay goroutines close the inbound side after
	// the batch close of remote conns), so retire the old tracker instead of
	// dropping it: DrainVisits keeps collecting its buffered close-time
	// records until every connection has released and drained. The
	// restore-on-failure path below un-retires previousTracker and reuses it.
	if previousTracker != nil {
		r.pendingTrackers = append(r.pendingTrackers, previousTracker)
	}
	if err := inst.Start(); err != nil {
		_ = inst.Close()
		applyErr := fmt.Errorf("start sing-box: %w", err)
		if len(r.lastConfig) == 0 {
			return applyErr
		}
		restoreTracker := previousTracker
		if restoreTracker == nil {
			restoreTracker = NewConnTracker(r.lastUsers)
			restoreTracker.SetVisitsEnabled(!r.visitsDisabled.Load())
			if len(r.peerDeviceIPs) > 0 {
				restoreTracker.SetPeerDeviceIPsAt(r.peerDeviceIPs, r.peerDeviceIPsAt)
			}
		}
		restored, restoreErr := buildInstance(r.lastConfig, restoreTracker)
		if restoreErr == nil {
			restoreErr = restored.Start()
			if restoreErr != nil {
				_ = restored.Close()
			}
		}
		if restoreErr != nil {
			r.runningConfig = nil
			return errors.Join(applyErr, fmt.Errorf("restore previous sing-box config: %w", restoreErr))
		}
		if previousTracker != nil {
			r.unretireTracker(previousTracker)
		}
		r.tracker = restoreTracker
		r.inst = restored
		r.runningConfig = r.lastConfig
		return applyErr
	}
	r.inst = inst
	r.tracker = tracker
	r.runningConfig = prepared
	r.lastConfig = prepared
	r.lastUsers = userSnapshot
	return nil
}

// hotUpdateDiff reports whether desiredJSON can be served by the currently
// running sing-box instance (started with runningJSON) via an in-place
// ConnTracker update instead of restarting box.Box. It returns true when both
// configs are identical, or when every section and inbound matches except for
// panel users (u-<id>) removed from inbounds[*].users, along with the list of
// revoked (user, inbound tag) grants.
func hotUpdateDiff(runningJSON, desiredJSON []byte) (bool, []revokedGrant) {
	if len(runningJSON) == 0 || len(desiredJSON) == 0 {
		return false, nil
	}
	if bytes.Equal(runningJSON, desiredJSON) {
		return true, nil
	}
	var runningTop, desiredTop map[string]json.RawMessage
	if json.Unmarshal(runningJSON, &runningTop) != nil || json.Unmarshal(desiredJSON, &desiredTop) != nil {
		return false, nil
	}
	if len(runningTop) != len(desiredTop) {
		return false, nil
	}
	for k, rv := range runningTop {
		dv, ok := desiredTop[k]
		if !ok {
			return false, nil
		}
		if k == "inbounds" {
			continue
		}
		if !canonicalJSONEqual(rv, dv) {
			return false, nil
		}
	}
	return inboundsHotDiff(runningTop["inbounds"], desiredTop["inbounds"])
}

func inboundsHotDiff(runningRaw, desiredRaw json.RawMessage) (bool, []revokedGrant) {
	if len(runningRaw) == 0 && len(desiredRaw) == 0 {
		return true, nil
	}
	var runningInbounds, desiredInbounds []map[string]json.RawMessage
	if json.Unmarshal(runningRaw, &runningInbounds) != nil || json.Unmarshal(desiredRaw, &desiredInbounds) != nil {
		return false, nil
	}
	if len(runningInbounds) != len(desiredInbounds) {
		return false, nil
	}
	var revoked []revokedGrant
	for i := range runningInbounds {
		ri, di := runningInbounds[i], desiredInbounds[i]
		if len(ri) != len(di) {
			return false, nil
		}
		for k, rv := range ri {
			dv, ok := di[k]
			if !ok {
				return false, nil
			}
			if k == "users" {
				continue
			}
			if !canonicalJSONEqual(rv, dv) {
				return false, nil
			}
		}
		var tag string
		if rawTag, ok := ri["tag"]; ok {
			_ = json.Unmarshal(rawTag, &tag)
		}
		ok, removed := inboundUsersHotDiff(ri["users"], di["users"])
		if !ok {
			return false, nil
		}
		if len(removed) > 0 && tag == "" {
			return false, nil
		}
		for _, name := range removed {
			revoked = append(revoked, revokedGrant{user: name, inbound: tag})
		}
	}
	return true, revoked
}

func inboundUsersHotDiff(runningRaw, desiredRaw json.RawMessage) (bool, []string) {
	if len(runningRaw) == 0 && len(desiredRaw) == 0 {
		return true, nil
	}
	var runningUsers, desiredUsers []map[string]any
	if json.Unmarshal(runningRaw, &runningUsers) != nil || json.Unmarshal(desiredRaw, &desiredUsers) != nil {
		return false, nil
	}
	runningMap := make(map[string]string, len(runningUsers))
	for _, u := range runningUsers {
		key, ok := canonicalUserEntry(u)
		if !ok {
			return false, nil
		}
		runningMap[key] = inboundUserName(u)
	}
	desiredSet := make(map[string]bool, len(desiredUsers))
	for _, u := range desiredUsers {
		key, ok := canonicalUserEntry(u)
		if !ok {
			return false, nil
		}
		if _, exists := runningMap[key]; !exists {
			// A new user was added or an existing user's credential changed.
			return false, nil
		}
		desiredSet[key] = true
	}
	var removed []string
	for key, name := range runningMap {
		if desiredSet[key] {
			continue
		}
		// Only panel users (u-<id>) can be hot-revoked by ConnTracker; relay or
		// unnamed entries require a full reload.
		if !isPanelUserName(name) {
			return false, nil
		}
		removed = append(removed, name)
	}
	return true, removed
}

func inboundUserName(u map[string]any) string {
	if s, ok := u["name"].(string); ok && s != "" {
		return s
	}
	if s, ok := u["username"].(string); ok && s != "" {
		return s
	}
	return ""
}

func canonicalUserEntry(u map[string]any) (string, bool) {
	b, err := json.Marshal(u)
	if err != nil {
		return "", false
	}
	return string(b), true
}

func canonicalJSONEqual(a, b json.RawMessage) bool {
	if bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b)) {
		return true
	}
	var va, vb any
	if json.Unmarshal(a, &va) != nil || json.Unmarshal(b, &vb) != nil {
		return false
	}
	ba, err1 := json.Marshal(va)
	bb, err2 := json.Marshal(vb)
	return err1 == nil && err2 == nil && bytes.Equal(ba, bb)
}

func buildInstance(configJSON []byte, tracker *ConnTracker) (*box.Box, error) {
	ctx := include.Context(context.Background())
	opts, err := singJSON.UnmarshalExtendedContext[option.Options](ctx, configJSON)
	if err != nil {
		return nil, fmt.Errorf("parse sing-box config: %w", err)
	}
	inst, err := box.New(box.Options{Context: ctx, Options: opts})
	if err != nil {
		return nil, fmt.Errorf("build sing-box instance: %w", err)
	}
	router := service.FromContext[adapter.Router](ctx)
	if router == nil {
		_ = inst.Close()
		return nil, errors.New("sing-box router unavailable")
	}
	router.AppendTracker(tracker)
	return inst, nil
}

func cloneUserRefs(users []UserRef) []UserRef {
	cloned := append([]UserRef(nil), users...)
	for i := range cloned {
		cloned[i].Nodes = append([]NodeRef(nil), users[i].Nodes...)
	}
	return cloned
}

func (r *Runtime) Reload(configJSON []byte, users []UserRef) error {
	return r.Start(configJSON, users)
}

func (r *Runtime) Stop() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopGen++
	if tracker := r.tracker; tracker != nil {
		// Retire the tracker so a post-Stop DrainVisits (shutdown flush)
		// still returns buffered close-time records, including any that land
		// while connections wind down asynchronously.
		r.pendingTrackers = append(r.pendingTrackers, tracker)
	}
	err := r.stopLocked()
	r.tracker = nil
	r.runningConfig = nil
	r.lastConfig = nil
	r.lastUsers = nil
	if r.cachePathIsTemp {
		if r.cacheTempDir != "" {
			_ = os.RemoveAll(r.cacheTempDir)
		} else if r.cachePath != "" {
			_ = os.Remove(r.cachePath)
		}
		r.cachePath = ""
		r.cacheTempDir = ""
		r.cachePathIsTemp = false
	}
	return err
}

// unretireTracker removes a tracker from the pending list when it becomes the
// active tracker again (restore-on-failure path), so its buffered records are
// drained exactly once via r.tracker.
func (r *Runtime) unretireTracker(t *ConnTracker) {
	for i, pt := range r.pendingTrackers {
		if pt == t {
			r.pendingTrackers = append(r.pendingTrackers[:i], r.pendingTrackers[i+1:]...)
			return
		}
	}
}

func (r *Runtime) stopLocked() error {
	if r.inst == nil {
		return nil
	}
	if r.tracker != nil {
		r.tracker.cancelLive()
	}
	err := r.inst.Close()
	r.inst = nil
	r.tracker = nil
	return err
}

func (r *Runtime) Snapshot() Snapshot {
	r.mu.Lock()
	tracker := r.tracker
	r.mu.Unlock()
	if tracker == nil {
		return Snapshot{Traffic: map[Pair]Traffic{}}
	}
	return tracker.Snapshot()
}

// DrainVisits returns every close-time visit recorded since the previous
// call: records buffered on the active tracker plus records still winding down
// on trackers retired by a config swap or Stop. Retired trackers are dropped
// once all their connections have released and their buffers are drained.
func (r *Runtime) DrainVisits() []Visit {
	r.mu.Lock()
	tracker := r.tracker
	pending := append([]*ConnTracker(nil), r.pendingTrackers...)
	r.mu.Unlock()

	var visits []Visit
	var idle []*ConnTracker
	for _, pt := range pending {
		// hasLive must be observed before the final drain of a retired
		// tracker: release() buffers the visit before removing the entry
		// from the live set, so an empty live set here guarantees every
		// straggler record is already buffered and the drain below returns
		// it exactly once. Draining first would drop a record released in
		// between.
		live := pt.hasLive()
		visits = append(visits, pt.drainVisits()...)
		if !live {
			idle = append(idle, pt)
		}
	}
	if len(idle) > 0 {
		r.mu.Lock()
		for _, pt := range idle {
			if !r.removePendingTrackerLocked(pt) {
				continue
			}
			// Preserve any undrained bytes from this idle retired tracker
			// atomically as it leaves pendingTrackers so DrainTraffic never
			// loses reload/teardown accounting.
			if rem := pt.drainTraffic(); len(rem) > 0 {
				if r.retiredTraffic == nil {
					r.retiredTraffic = make(map[Pair]Traffic, len(rem))
				}
				addTrafficMap(r.retiredTraffic, rem)
			}
		}
		r.mu.Unlock()
	}
	if tracker != nil {
		visits = append(visits, tracker.drainVisits()...)
	}
	return visits
}

func (r *Runtime) removePendingTrackerLocked(target *ConnTracker) bool {
	for i, pt := range r.pendingTrackers {
		if pt == target {
			r.pendingTrackers = append(r.pendingTrackers[:i], r.pendingTrackers[i+1:]...)
			return true
		}
	}
	return false
}

// DrainTraffic returns incremental per-pair byte deltas accumulated since the
// previous DrainTraffic call across both the active tracker and any retired
// trackers (including retired trackers already pruned by DrainVisits).
func (r *Runtime) DrainTraffic() map[Pair]Traffic {
	r.mu.Lock()
	acc := r.retiredTraffic
	r.retiredTraffic = nil
	pending := append([]*ConnTracker(nil), r.pendingTrackers...)
	active := r.tracker
	r.mu.Unlock()

	if acc == nil {
		acc = map[Pair]Traffic{}
	}
	for _, pt := range pending {
		if delta := pt.drainTraffic(); len(delta) > 0 {
			addTrafficMap(acc, delta)
		}
	}
	if active != nil {
		if delta := active.drainTraffic(); len(delta) > 0 {
			addTrafficMap(acc, delta)
		}
	}
	return acc
}

func addTrafficMap(dst, src map[Pair]Traffic) {
	for pair, delta := range src {
		cur := dst[pair]
		cur.Upload += delta.Upload
		cur.Download += delta.Download
		dst[pair] = cur
	}
}

// TrackersIdle reports whether every retired tracker has released all of its
// connections. While false, retired trackers still hold live connections whose
// close-time records only the next DrainVisits can return.
func (r *Runtime) TrackersIdle() bool {
	r.mu.Lock()
	pending := r.pendingTrackers
	r.mu.Unlock()
	for _, pt := range pending {
		if pt.hasLive() {
			return false
		}
	}
	return true
}

func Validate(configJSON []byte) error {
	prepared, err := prepareConfig(configJSON)
	if err != nil {
		return err
	}
	ctx := include.Context(context.Background())
	_, err = singJSON.UnmarshalExtendedContext[option.Options](ctx, prepared)
	return err
}

func (r *Runtime) ensureCachePathLocked() string {
	if r.cachePath != "" {
		return r.cachePath
	}
	if stateDir := strings.TrimSpace(os.Getenv("STATE_DIRECTORY")); stateDir != "" {
		if first, _, _ := strings.Cut(stateDir, ":"); first != "" {
			r.cachePath = filepath.Join(first, "singbox-cache.db")
			r.cacheTempDir = ""
			r.cachePathIsTemp = false
			return r.cachePath
		}
	}
	dir, err := os.MkdirTemp("", "panel-agent-singbox-*")
	if err != nil {
		return ""
	}
	_ = os.Chmod(dir, 0o700)
	r.cacheTempDir = dir
	r.cachePath = filepath.Join(dir, "cache.db")
	r.cachePathIsTemp = true
	return r.cachePath
}

func prepareConfig(configJSON []byte) ([]byte, error) {
	return prepareConfigWithCachePath(configJSON, "")
}

func prepareConfigWithCachePath(configJSON []byte, cachePath string) ([]byte, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(configJSON, &raw); err != nil {
		return nil, fmt.Errorf("decode sing-box config: %w", err)
	}
	expRaw, ok := raw["experimental"]
	if !ok {
		return configJSON, nil
	}
	var exp map[string]json.RawMessage
	if err := json.Unmarshal(expRaw, &exp); err != nil {
		delete(raw, "experimental")
		return json.Marshal(raw)
	}
	cacheRaw, hasCache := exp["cache_file"]
	if !hasCache {
		delete(raw, "experimental")
		return json.Marshal(raw)
	}
	var cacheCfg map[string]any
	if err := json.Unmarshal(cacheRaw, &cacheCfg); err != nil {
		delete(raw, "experimental")
		return json.Marshal(raw)
	}
	if enabled, _ := cacheCfg["enabled"].(bool); enabled {
		pathVal, _ := cacheCfg["path"].(string)
		if strings.TrimSpace(pathVal) == "" {
			if cachePath == "" || !ensureWritableDir(filepath.Dir(cachePath)) {
				delete(raw, "experimental")
				return json.Marshal(raw)
			}
			cacheCfg["path"] = cachePath
		}
	}
	encodedCache, err := json.Marshal(cacheCfg)
	if err != nil {
		return nil, err
	}
	encodedExp, err := json.Marshal(map[string]json.RawMessage{"cache_file": encodedCache})
	if err != nil {
		return nil, err
	}
	raw["experimental"] = encodedExp
	return json.Marshal(raw)
}

func ensureWritableDir(dir string) bool {
	if dir == "" {
		return false
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	probe, err := os.CreateTemp(dir, ".singbox-cache-probe-*")
	if err != nil {
		return false
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return true
}
