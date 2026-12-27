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
	lastConfig      []byte
	lastUsers       []UserRef
	stopGen         uint64
	cachePath       string
	cacheTempDir    string
	cachePathIsTemp bool
}

func NewRuntime() *Runtime {
	return &Runtime{}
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
	tracker := NewConnTracker(userSnapshot)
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
		if previousTracker == nil {
			previousTracker = NewConnTracker(r.lastUsers)
		} else {
			r.unretireTracker(previousTracker)
		}
		r.tracker = previousTracker
		restored, restoreErr := buildInstance(r.lastConfig, previousTracker)
		if restoreErr == nil {
			restoreErr = restored.Start()
			if restoreErr != nil {
				_ = restored.Close()
			}
		}
		if restoreErr != nil {
			return errors.Join(applyErr, fmt.Errorf("restore previous sing-box config: %w", restoreErr))
		}
		r.inst = restored
		return applyErr
	}
	r.inst = inst
	r.tracker = tracker
	r.lastConfig = prepared
	r.lastUsers = userSnapshot
	return nil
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
	pending := r.pendingTrackers
	r.pendingTrackers = nil
	r.mu.Unlock()

	var visits []Visit
	for _, pt := range pending {
		// hasLive must be observed before the final drain of a retired
		// tracker: release() buffers the visit before removing the entry
		// from the live set, so an empty live set here guarantees every
		// straggler record is already buffered and the drain below returns
		// it exactly once. Draining first would drop a record released in
		// between.
		live := pt.hasLive()
		visits = append(visits, pt.drainVisits()...)
		if live {
			// Connections from a previous generation are still closing;
			// keep the tracker for their remaining close records and traffic.
			r.mu.Lock()
			r.pendingTrackers = append(r.pendingTrackers, pt)
			r.mu.Unlock()
		} else if rem := pt.drainTraffic(); len(rem) > 0 {
			// Preserve any undrained bytes from this idle retired tracker
			// before dropping it so DrainTraffic never loses reload/teardown
			// accounting.
			r.mu.Lock()
			if r.retiredTraffic == nil {
				r.retiredTraffic = make(map[Pair]Traffic, len(rem))
			}
			addTrafficMap(r.retiredTraffic, rem)
			r.mu.Unlock()
		}
	}
	if tracker != nil {
		visits = append(visits, tracker.drainVisits()...)
	}
	return visits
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
