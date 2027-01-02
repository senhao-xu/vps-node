package agentruntime

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"vps-node/internal/agentclient"
	"vps-node/internal/agentstate"
	"vps-node/internal/agentupdate"
	"vps-node/internal/config"
	kernelsingbox "vps-node/internal/kernel/singbox"
)

const (
	maxBatchRecords            = 1000
	maxPendingVisits           = 10000
	maxPermanentTrafficRetries = 2
	shutdownFlushTimeout       = 5 * time.Second
	trackerIdlePollInterval    = 100 * time.Millisecond
	publicIPRefreshMinInterval = 5 * time.Second
	failedApplyInitialBackoff  = 30 * time.Second
	failedApplyMaxBackoff      = 10 * time.Minute
)

type Kernel interface {
	Start(configJSON []byte, users []kernelsingbox.UserRef) error
	Stop() error
	Snapshot() kernelsingbox.Snapshot
	DrainVisits() []kernelsingbox.Visit
}

// idleTracker is an optional Kernel extension reporting whether retired
// trackers still hold live connections.
type idleTracker interface {
	TrackersIdle() bool
}

// trafficDrainer is an optional Kernel extension returning incremental per-pair
// traffic deltas across both the active tracker and retired trackers still
// winding down from config swaps or Stop.
type trafficDrainer interface {
	DrainTraffic() map[kernelsingbox.Pair]kernelsingbox.Traffic
}

// visitToggler is an optional Kernel extension that stops close-time visit
// buffering inside the tracker when visit collection is disabled.
type visitToggler interface {
	SetVisitsEnabled(enabled bool)
}

// peerDeviceTracker is an optional Kernel extension that feeds remote-server
// active device IPs into cross-server device_limit checks.
type peerDeviceTracker interface {
	SetPeerDeviceIPs(byUser map[int64][]string)
}

type Loop struct {
	hops     hopManager
	cfg      *config.Agent
	client   *agentclient.Client
	state    *agentstate.State
	kernel   Kernel
	metrics  MetricsSource
	logger   *slog.Logger
	version  string
	digest   string
	updates  *agentupdate.Manager
	publicIP *PublicIPProvider

	detections *DetectorRegistry

	mu                 sync.Mutex
	instance           string
	stopped            bool
	liveEnabled        bool
	liveGeneration     string
	activity           *agentstate.Activity
	lastSeen           map[kernelsingbox.Pair]kernelsingbox.Traffic
	pending            map[kernelsingbox.Pair]kernelsingbox.Traffic
	pairRejects        map[kernelsingbox.Pair]int
	isolatePending     bool
	awaitingHeartbeat  bool
	inflight           []agentclient.TrafficBatch
	inflightIdx        int
	deviceInflight     []agentclient.DeviceBatch
	deviceInflightIdx  int
	visitInflight      []agentclient.VisitBatch
	visitInflightIdx   int
	pendingVisits      []kernelsingbox.Visit
	panelVisitsEnabled *bool
	lastApplyError     string
	lastSyncAt         time.Time
	lastSyncError      string
	forceApply         bool
	lastFailedRevision int64
	failedAttempts     int
	retryFailedAfter   time.Time
	seenDetectionEpoch int64
	nudgeDetect        func()

	lastPanelVersion string
	lastPanelDigest  string

	// Bookkeeping for batches whose submission became unknown — an attempt
	// that may have reached the panel (lost ACK, timeout, 5xx). Such a batch
	// keeps replaying under the same sequence (idempotent), but a rejection
	// may only be acted on (split under fresh sequences, requeue deltas) once
	// a heartbeat says the panel never stored that sequence.
	//
	// heartbeatStarts counts heartbeats as they are sent and panelSeqHeartbeat
	// is the start number of the heartbeat that produced panelTrafficSeq /
	// panelVisitSeq. visitUncertainAt / trafficUncertainAt record heartbeatStarts
	// when the batch last became (or stayed) uncertain, so only a heartbeat
	// *started after* that moment counts as confirmation: it was sent after
	// every attempt that could have committed the batch. Counting completed
	// heartbeats instead would accept one that started earlier and read its
	// sequence before the panel committed the batch, yet returned after the
	// rejection.
	heartbeatStarts    uint64
	panelSeqHeartbeat  uint64
	panelTrafficSeq    int64
	panelVisitSeq      int64
	visitUncertain     bool
	visitUncertainAt   uint64
	trafficUncertain   bool
	trafficUncertainAt uint64

	publicIPRefreshPending    bool
	publicIPRefreshAckPending bool
	lastPublicIPRefresh       time.Time
	nudgeHeartbeat            func()
	now                       func() time.Time
}

type MetricsSource interface {
	Collect() (Metrics, error)
}

type LoopOptions struct {
	Config  *config.Agent
	Client  *agentclient.Client
	State   *agentstate.State
	Kernel  Kernel
	Metrics MetricsSource
	Logger  *slog.Logger
	Version string
	// Digest identifies the Agent code (deploy/agent-digest.sh); empty when
	// the build did not provide one.
	Digest     string
	Updates    *agentupdate.Manager
	PublicIP   *PublicIPProvider
	Detections *DetectorRegistry
}

func NewLoop(o LoopOptions) *Loop {
	if o.Logger == nil {
		o.Logger = discardLogger()
	}
	if o.Config == nil {
		o.Config = &config.Agent{}
	}
	if o.State == nil {
		o.State = &agentstate.State{}
	}
	l := &Loop{
		instance:    rand.Text(),
		hops:        hopManager{sync: syncHops},
		cfg:         o.Config,
		client:      o.Client,
		state:       o.State,
		kernel:      o.Kernel,
		metrics:     o.Metrics,
		logger:      o.Logger,
		version:     o.Version,
		digest:      o.Digest,
		updates:     o.Updates,
		publicIP:    o.PublicIP,
		detections:  o.Detections,
		lastSeen:    map[kernelsingbox.Pair]kernelsingbox.Traffic{},
		pending:     map[kernelsingbox.Pair]kernelsingbox.Traffic{},
		pairRejects: map[kernelsingbox.Pair]int{},
		forceApply:  true,
		now:         time.Now,
	}
	if toggler, ok := l.kernel.(visitToggler); ok {
		toggler.SetVisitsEnabled(l.cfg.Collection.Visits)
	}
	return l
}

func (l *Loop) visitsEnabledLocked() bool {
	if !l.cfg.Collection.Visits {
		return false
	}
	if l.panelVisitsEnabled != nil {
		return *l.panelVisitsEnabled
	}
	return true
}

func (l *Loop) visitsEnabled() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.visitsEnabledLocked()
}

func (l *Loop) nowTime() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

func failedApplyBackoff(attempts int) time.Duration {
	if attempts <= 1 {
		return failedApplyInitialBackoff
	}
	d := failedApplyInitialBackoff
	for i := 1; i < attempts; i++ {
		if d >= failedApplyMaxBackoff/2 {
			return failedApplyMaxBackoff
		}
		d *= 2
	}
	if d > failedApplyMaxBackoff {
		return failedApplyMaxBackoff
	}
	return d
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func (l *Loop) Run(ctx context.Context) error {
	if err := l.EnsureIdentity(ctx); err != nil {
		return err
	}
	l.logger.Info("agent identity ready", "server_id", l.state.ServerID)

	ctx, cancel := context.WithCancel(ctx)
	var worker sync.WaitGroup
	defer func() {
		cancel()
		worker.Wait()
	}()
	defer l.stopHops()
	l.startDetectionWorker(ctx, &worker)

	syncNow := make(chan struct{}, 1)
	nudge := func() {
		select {
		case syncNow <- struct{}{}:
		default:
		}
	}
	hbNow := make(chan struct{}, 1)

	l.mu.Lock()
	l.awaitingHeartbeat = true
	l.nudgeHeartbeat = func() {
		select {
		case hbNow <- struct{}{}:
		default:
		}
	}
	l.mu.Unlock()

	// A transient heartbeat error leaves awaitingHeartbeat set. The first
	// sync is unconditional once the credential-derived server ID is verified.
	for {
		if _, err := l.heartbeatPass(ctx, nil); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		l.mu.Lock()
		waiting := l.awaitingHeartbeat
		l.mu.Unlock()
		if !waiting {
			break
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(positiveDuration(l.cfg.HeartbeatInterval, 30*time.Second)):
		}
	}

	// A single worker owns kernel reloads, drains and batch replay. Join it
	// before stopping the kernel or flushing the last batches.
	worker.Go(func() { l.runSyncAndTelemetry(ctx, syncNow) })
	worker.Go(func() { l.runLive(ctx) })
	err := l.runHeartbeats(ctx, hbNow, nudge)
	cancel()
	worker.Wait()
	if err != nil {
		if l.kernel != nil {
			_ = l.kernel.Stop()
		}
		return err
	}
	l.shutdownFlush()
	l.logger.Info("agent stopped")
	return nil
}

func (l *Loop) runHeartbeats(ctx context.Context, hbNow <-chan struct{}, nudge func()) error {
	hbInterval := positiveDuration(l.cfg.HeartbeatInterval, 30*time.Second)
	hbTicker := time.NewTicker(hbInterval)
	defer hbTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-hbTicker.C:
			interval, err := l.heartbeatPass(ctx, nudge)
			if err != nil {
				return err
			}
			if interval > 0 && interval != hbInterval {
				hbInterval = interval
				hbTicker.Reset(interval)
			}
		case <-hbNow:
			if _, err := l.heartbeatPass(ctx, nudge); err != nil {
				return err
			}
		}
	}
}

func (l *Loop) runSyncAndTelemetry(ctx context.Context, syncNow <-chan struct{}) {
	l.syncPass(ctx)
	if ctx.Err() != nil {
		return
	}
	l.telemetryPass(ctx)

	syncTicker := time.NewTicker(positiveDuration(l.cfg.SyncInterval, 30*time.Second))
	defer syncTicker.Stop()
	telemetryTicker := time.NewTicker(positiveDuration(l.cfg.TrafficInterval, 60*time.Second))
	defer telemetryTicker.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-syncTicker.C:
			l.syncPass(ctx)
		case <-syncNow:
			l.syncPass(ctx)
		case <-telemetryTicker.C:
			l.telemetryPass(ctx)
		}
	}
}

func (l *Loop) EnsureIdentity(ctx context.Context) error {
	if l.cfg.AgentKey == "" {
		return errors.New("no agent key available: set agent_key in the agent config")
	}
	if l.state.ServerID != 0 && l.state.ServerID != l.cfg.ServerID {
		*l.state = agentstate.State{}
	}
	l.state.ServerID = l.cfg.ServerID
	l.client.SetKey(l.cfg.AgentKey)
	return nil
}

func (l *Loop) SyncOnce(ctx context.Context) {
	l.syncPass(ctx)
}

func (l *Loop) TelemetryOnce(ctx context.Context) {
	l.telemetryPass(ctx)
}

func (l *Loop) HeartbeatOnce(ctx context.Context) error {
	_, err := l.heartbeatPass(ctx, nil)
	return err
}

func positiveDuration(d, fallback time.Duration) time.Duration {
	if d <= 0 {
		return fallback
	}
	return d
}

func (l *Loop) shutdownFlush() {
	if l.kernel == nil {
		return
	}
	deadline := time.Now().Add(shutdownFlushTimeout)
	drainer, hasDrainer := l.kernel.(trafficDrainer)
	var preStopSnapshot kernelsingbox.Snapshot
	if !hasDrainer {
		preStopSnapshot = l.kernel.Snapshot()
	}
	// Stop() first: closing the instance batch-closes tracked connections and
	// their close-time records end up in the kernel's tail buffer, which only
	// a post-Stop DrainVisits can return. The closes wind down asynchronously,
	// so wait for the retired trackers to release their connections before the
	// final drain, or the straggler records are lost.
	_ = l.kernel.Stop()
	l.waitTrackersIdle(deadline)
	visits := l.kernel.DrainVisits()

	if hasDrainer {
		l.addTrafficDeltas(drainer.DrainTraffic())
	} else {
		l.collectDeltas(preStopSnapshot.Traffic)
	}
	if l.visitsEnabled() {
		l.appendPendingVisits(visits)
	}
	l.mu.Lock()
	waiting := l.awaitingHeartbeat
	visitsEnabled := l.visitsEnabledLocked()
	l.mu.Unlock()
	if waiting || l.client == nil {
		return
	}
	flushCtx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	now := time.Now().UTC()
	sendTraffic, sendVisits := l.cfg.Collection.Traffic, visitsEnabled
	for (sendTraffic || sendVisits) && flushCtx.Err() == nil {
		if sendTraffic {
			l.flushTraffic(flushCtx, now)
		}
		if sendVisits {
			l.flushVisits(flushCtx, nil)
		}

		// A replay leaves newly collected records pending. Continue each stream
		// only after its previous batches cleared, stopping on a retryable error.
		l.mu.Lock()
		sendTraffic = sendTraffic && len(l.inflight) == 0 && len(l.pending) > 0
		sendVisits = sendVisits && len(l.visitInflight) == 0 && len(l.pendingVisits) > 0
		l.mu.Unlock()
	}
}

// waitTrackersIdle polls the kernel until every retired tracker has released
// its connections, within the shutdown budget, so the final DrainVisits
// captures the last close-time records.
func (l *Loop) waitTrackersIdle(deadline time.Time) {
	tracker, ok := l.kernel.(idleTracker)
	if !ok {
		return
	}
	for !tracker.TrackersIdle() {
		remain := time.Until(deadline)
		if remain <= 0 {
			l.logger.Warn("shutdown flush timed out waiting for tracked connections to close; tail visits may be lost")
			return
		}
		delay := trackerIdlePollInterval
		if delay > remain {
			delay = remain
		}
		time.Sleep(delay)
	}
}

func (l *Loop) heartbeatPass(ctx context.Context, nudge func()) (time.Duration, error) {
	var m Metrics
	if l.metrics != nil {
		collected, err := l.metrics.Collect()
		if err != nil {
			l.logger.Warn("collect system metrics failed; continuing heartbeat with partial metrics", "error", err)
		}
		m = collected
	}
	now := l.nowTime()
	req := agentclient.HeartbeatRequest{
		Version:       l.version,
		Digest:        l.digest,
		CPUPercent:    m.CPUPercent,
		MemoryPercent: m.MemoryPercent,
		DiskPercent:   m.DiskPercent,
		UptimeSeconds: m.UptimeSeconds,
		ServerID:      l.cfg.ServerID,
	}
	l.mu.Lock()
	req.Stopped = l.stopped
	req.Instance = l.instance
	req.Activity = l.activity
	req.LastApplyError = l.lastApplyError
	req.LastSyncError = l.lastSyncError
	req.HopStatus = l.hops.status
	// A restored state alone cannot confirm what this process is running.
	if !l.lastSyncAt.IsZero() {
		revision := l.state.AppliedRevision
		req.AppliedRevision = &revision
		req.AppliedGeneration = l.state.AppliedGeneration
		req.LastSyncAt = l.lastSyncAt.Unix()
	}
	probe := l.publicIPRefreshPending && now.Sub(l.lastPublicIPRefresh) >= publicIPRefreshMinInterval
	if probe {
		l.publicIPRefreshPending = false
		l.lastPublicIPRefresh = now
	}
	refreshed := probe || l.publicIPRefreshAckPending
	l.publicIPRefreshAckPending = refreshed
	l.mu.Unlock()

	req.UpdateArch, req.UpdateStatus = l.updates.Report()
	if probe && l.publicIP != nil {
		l.publicIP.Invalidate()
	}
	if l.publicIP != nil {
		req.PublicIP = l.publicIP.Get(ctx)
		ipv6 := l.publicIP.Get6(ctx)
		req.PublicIPv6 = ipv6.Address
		req.PublicIPv6ProbeFailed = ipv6.ProbeFailed
	}
	req.PublicIPRefreshed = refreshed
	l.mu.Lock()
	l.heartbeatStarts++
	heartbeatStart := l.heartbeatStarts
	l.mu.Unlock()
	resp, err := l.client.Heartbeat(ctx, req)
	if err != nil {
		var apiErr *agentclient.APIError
		if errors.As(err, &apiErr) && apiErr.Code == agentclient.ServerIDMismatchCode {
			// The panel refused the heartbeat before recording anything: the
			// key belongs to another server. Retrying cannot fix a config
			// mistake, so stop instead of looping on a warning.
			return 0, fmt.Errorf("panel rejected the heartbeat: agent key belongs to another server; fix server_id (configured %d) or agent_key in the agent config: %w", l.cfg.ServerID, err)
		}
		l.logger.Warn("heartbeat failed", "error", err)
		return 0, nil
	}
	if resp.ServerID != l.cfg.ServerID {
		return 0, fmt.Errorf("heartbeat reports server_id %d but config expects %d; refusing to bind", resp.ServerID, l.cfg.ServerID)
	}
	l.reconcileSeq(resp, heartbeatStart)
	l.observeDetectionEpochForGeneration(resp.Generation, resp.DetectionEpoch)
	l.observePanelBuild(resp.PanelVersion, resp.ExpectedAgentDigest)
	if l.updates != nil && resp.OK {
		if req.LastApplyError == "" && l.updates.Heartbeat(resp.ServerRevision) && l.nudgeHeartbeat != nil {
			l.nudgeHeartbeat()
		}
		if task := resp.Update; task != nil {
			l.updates.Start(ctx, task.TaskID, resp.PanelVersion, task.Manifest, l.client.DownloadUpdate, l.nudgeHeartbeat)
		}
	}
	l.mu.Lock()
	l.liveEnabled = resp.Live && !resp.Disabled
	if !l.liveEnabled {
		l.activity = nil
	}
	l.liveGeneration = resp.Generation
	l.publicIPRefreshAckPending = false
	if resp.CollectionVisits != nil {
		enabled := *resp.CollectionVisits
		l.panelVisitsEnabled = &enabled
	}
	visitsEnabled := l.visitsEnabledLocked()
	if !visitsEnabled {
		l.pendingVisits = nil
		l.visitInflight = nil
		l.visitInflightIdx = 0
		l.visitUncertain = false
	}
	if l.failedAttempts > 0 && resp.ServerRevision != l.lastFailedRevision {
		l.lastFailedRevision = 0
		l.failedAttempts = 0
		l.retryFailedAfter = time.Time{}
	}
	inFailedBackoff := l.failedAttempts > 0 && resp.ServerRevision == l.lastFailedRevision && l.nowTime().Before(l.retryFailedAfter)
	needsConfig := resp.ServerRevision > l.state.AppliedRevision || (resp.Generation != "" && resp.ServerRevision > 0 && resp.Generation != l.state.AppliedGeneration)
	needsSync := resp.Disabled != l.stopped || (!resp.Disabled && needsConfig && !inFailedBackoff)
	l.mu.Unlock()
	if toggler, ok := l.kernel.(visitToggler); ok {
		toggler.SetVisitsEnabled(visitsEnabled)
	}
	if peerTracker, ok := l.kernel.(peerDeviceTracker); ok {
		peerTracker.SetPeerDeviceIPs(resp.PeerDeviceIPs)
	}
	if needsSync && nudge != nil {
		nudge()
	}
	if resp.RefreshPublicIP {
		l.requestPublicIPRefresh(time.Now())
	}
	if resp.HeartbeatIntervalSeconds > 0 {
		return time.Duration(resp.HeartbeatIntervalSeconds) * time.Second, nil
	}
	return 0, nil
}

// observePanelBuild warns once when the panel expects other Agent code than
// this agent runs. Digests decide whenever both sides know them, so an agent
// image that was not rebuilt for a panel-only release stays quiet although
// its version string differs; otherwise the build versions are compared.
// Either way the warning repeats only when the panel's expectation changes,
// so steady heartbeats stay quiet, and unknown "dev" panels are ignored.
func (l *Loop) observePanelBuild(panelVersion, expectedDigest string) {
	if expectedDigest != "" && l.digest != "" {
		l.mu.Lock()
		changed := expectedDigest != l.lastPanelDigest && expectedDigest != l.digest
		l.lastPanelDigest = expectedDigest
		l.mu.Unlock()
		if changed {
			l.logger.Warn("agent code differs from the code expected by the panel",
				"agent_version", l.version, "panel_version", panelVersion)
		}
		return
	}
	if panelVersion == "" || panelVersion == "dev" || panelVersion == l.version {
		return
	}
	l.mu.Lock()
	changed := panelVersion != l.lastPanelVersion
	l.lastPanelVersion = panelVersion
	l.mu.Unlock()
	if changed {
		l.logger.Warn("agent version differs from panel version",
			"agent_version", l.version, "panel_version", panelVersion)
	}
}

// requestPublicIPRefresh remembers a refresh command from the heartbeat
// response and asks Run for an immediate heartbeat, unless a forced probe
// started within publicIPRefreshMinInterval. A panel that commands on every
// response therefore cannot drive a tight heartbeat-probe loop: fast probes
// are limited to one per heartbeat period, and slow ones never overlap. The
// command is never dropped; a regular heartbeat takes it once the window has
// passed.
func (l *Loop) requestPublicIPRefresh(now time.Time) {
	l.mu.Lock()
	l.publicIPRefreshPending = true
	var nudge func()
	if now.Sub(l.lastPublicIPRefresh) >= publicIPRefreshMinInterval {
		nudge = l.nudgeHeartbeat
	}
	l.mu.Unlock()
	if nudge != nil {
		nudge()
	}
}

// reconcileSeq adopts the panel's resume points. start is the heartbeat's
// start number (see Loop.heartbeatStarts); it travels with the reported
// sequences so a later check can tell whether this heartbeat was sent after
// a given batch became uncertain.
func (l *Loop) reconcileSeq(resp *agentclient.HeartbeatResponse, start uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if resp.TrafficSeq > l.state.TrafficBatchSeq {
		l.state.TrafficBatchSeq = resp.TrafficSeq
	}
	if resp.DeviceSeq > l.state.DeviceBatchSeq {
		l.state.DeviceBatchSeq = resp.DeviceSeq
	}
	if resp.VisitSeq > l.state.VisitBatchSeq {
		l.state.VisitBatchSeq = resp.VisitSeq
	}
	l.panelTrafficSeq = resp.TrafficSeq
	l.panelVisitSeq = resp.VisitSeq
	l.panelSeqHeartbeat = start
	l.awaitingHeartbeat = false
}

// uncertainConfirmedLocked reports whether a heartbeat started after the
// batch became uncertain (marker = heartbeatStarts at that moment) has
// completed, so panelTrafficSeq / panelVisitSeq describe the panel's state
// after every attempt that could have committed the batch. Must hold l.mu.
func (l *Loop) uncertainConfirmedLocked(marker uint64) bool {
	return l.panelSeqHeartbeat > marker
}

// uncertainVerdict is what a definitive 4xx means for a frozen batch.
type uncertainVerdict int

const (
	// verdictNotUncertain: no unknown-outcome attempt is on record, so the
	// panel certainly did not store the sequence and the rejection is plain.
	verdictNotUncertain uncertainVerdict = iota
	// verdictUndecided: an attempt may have been stored and no heartbeat
	// started after it has completed yet; the rejection proves nothing.
	verdictUndecided
	// verdictStored: such a heartbeat saw the sequence — the panel holds it.
	verdictStored
	// verdictNotStored: such a heartbeat did not see the sequence.
	verdictNotStored
)

// rejectionVerdictLocked interprets a definitive rejection of a batch that
// may already have been stored under the same sequence. Must hold l.mu.
func (l *Loop) rejectionVerdictLocked(uncertain bool, marker uint64, panelSeq, batchSeq int64) uncertainVerdict {
	if !uncertain {
		return verdictNotUncertain
	}
	if !l.uncertainConfirmedLocked(marker) {
		return verdictUndecided
	}
	if panelSeq >= batchSeq {
		return verdictStored
	}
	return verdictNotStored
}

// Transport errors can include the full URL, and API errors include arbitrary
// response text. Only expose a fixed category or the HTTP status.
func configPollError(err error) string {
	var apiErr *agentclient.APIError
	switch {
	case errors.As(err, &apiErr):
		return fmt.Sprintf("config poll failed (HTTP %d)", apiErr.Status)
	case errors.Is(err, context.DeadlineExceeded):
		return "config poll timed out"
	default:
		return "config poll failed"
	}
}

func (l *Loop) syncPass(ctx context.Context) {
	l.mu.Lock()
	force := l.forceApply
	revision, generation := l.state.AppliedRevision, l.state.AppliedGeneration
	l.mu.Unlock()

	applied := revision
	if force {
		applied = 0
	}
	resp, err := l.client.ConfigWithGeneration(ctx, applied, generation)
	if err != nil {
		if ctx.Err() == context.Canceled {
			return
		}
		message := configPollError(err)
		var apiErr *agentclient.APIError
		rejected := errors.As(err, &apiErr) && (apiErr.Status == 401 || apiErr.Status == 403)
		if rejected && apiErr.Status == 403 && apiErr.Code == "forbidden" {
			l.stopDisabled()
			l.clearHops(!force || l.hops.desired == nil)
			return
		}
		l.mu.Lock()
		l.lastSyncError = message
		if rejected {
			l.forceApply = true
		}
		l.mu.Unlock()
		if rejected {
			l.clearHops(!force || l.hops.desired == nil)
		} else {
			l.refreshHops(ctx, false)
		}
		l.logger.Warn("config poll failed; keeping last applied revision", "applied_revision", revision, "error", message)
		return
	}
	if resp.Config == nil || len(resp.Config.Singbox) == 0 {
		l.mu.Lock()
		if resp.Status == "current" && resp.Revision == applied {
			// A versionless startup poll can confirm the empty revision.
			// Older panels omit generation on subsequent current responses.
			if l.lastSyncAt.IsZero() || resp.Generation != "" {
				l.state.AppliedGeneration = resp.Generation
			}
			l.state.AppliedRevision = resp.Revision
			if resp.Revision == 0 {
				l.stopped = false
			}
			l.lastSyncAt = l.nowTime()
			l.lastSyncError = ""
		} else {
			l.lastSyncError = "invalid config response"
		}
		l.mu.Unlock()
		if force && resp.Status == "current" && resp.Revision == 0 && resp.Hopping != nil {
			l.hops.desired = &agentclient.HopConfig{Backend: resp.Hopping.Backend}
		}
		l.refreshHops(ctx, false)
		if force && resp.Revision == 0 && resp.Status == "current" && l.updates != nil && l.updates.Applied(0) && l.nudgeHeartbeat != nil {
			l.nudgeHeartbeat()
		}
		return
	}
	if !force && resp.Status != "updated" {
		return
	}
	if l.kernel == nil {
		return
	}

	now := l.nowTime()
	l.mu.Lock()
	l.lastSyncError = ""
	if l.failedAttempts > 0 && resp.Revision != l.lastFailedRevision {
		l.lastFailedRevision = 0
		l.failedAttempts = 0
		l.retryFailedAfter = time.Time{}
	}
	if l.failedAttempts > 0 && resp.Revision == l.lastFailedRevision && now.Before(l.retryFailedAfter) {
		retryAfter := l.retryFailedAfter
		l.mu.Unlock()
		l.logger.Debug("skipping failed config revision during backoff",
			"revision", resp.Revision, "retry_after", retryAfter)
		l.refreshHops(ctx, false)
		return
	}
	l.mu.Unlock()

	drainer, hasDrainer := l.kernel.(trafficDrainer)
	if hasDrainer {
		l.addTrafficDeltas(drainer.DrainTraffic())
	} else {
		l.collectDeltas(l.kernel.Snapshot().Traffic)
	}
	if l.visitsEnabled() {
		l.appendPendingVisits(l.kernel.DrainVisits())
	} else {
		_ = l.kernel.DrainVisits()
	}
	if err := l.kernel.Start(resp.Config.Singbox, toUserRefs(resp.Users)); err != nil {
		failNow := l.nowTime()
		l.mu.Lock()
		if l.failedAttempts > 0 && l.lastFailedRevision == resp.Revision {
			l.failedAttempts++
		} else {
			l.lastFailedRevision = resp.Revision
			l.failedAttempts = 1
		}
		backoff := failedApplyBackoff(l.failedAttempts)
		l.retryFailedAfter = failNow.Add(backoff)
		l.lastApplyError = truncate(err.Error(), 256)
		l.mu.Unlock()
		l.logger.Error("start embedded sing-box failed; backing off retries for this revision",
			"revision", resp.Revision, "backoff", backoff.String(), "error", err)
		// Keep checking the running revision until the replacement starts.
		l.refreshHops(ctx, false)
		return
	}

	if hasDrainer {
		if l.visitsEnabled() {
			l.appendPendingVisits(l.kernel.DrainVisits())
		} else {
			_ = l.kernel.DrainVisits()
		}
		l.addTrafficDeltas(drainer.DrainTraffic())
	}

	l.mu.Lock()
	l.lastSeen = map[kernelsingbox.Pair]kernelsingbox.Traffic{}
	l.lastApplyError = ""
	resumed := l.stopped
	l.stopped = false
	l.forceApply = false
	l.lastFailedRevision = 0
	l.failedAttempts = 0
	l.retryFailedAfter = time.Time{}
	l.state.AppliedRevision = resp.Revision
	l.state.AppliedGeneration = resp.Generation
	l.lastSyncAt = l.nowTime()
	l.mu.Unlock()
	l.applyHops(ctx, resp)
	if resumed && l.nudgeHeartbeat != nil {
		l.nudgeHeartbeat()
	}
	if l.updates != nil && l.updates.Applied(resp.Revision) && l.nudgeHeartbeat != nil {
		l.nudgeHeartbeat()
	}
	l.logger.Info("sing-box config applied", "revision", resp.Revision, "renderer", resp.RendererVersion)
}

func (l *Loop) telemetryPass(ctx context.Context) {
	if l.kernel == nil {
		return
	}
	visits := l.kernel.DrainVisits()
	snapshot := l.kernel.Snapshot()
	now := time.Now().UTC()
	if drainer, ok := l.kernel.(trafficDrainer); ok {
		l.addTrafficDeltas(drainer.DrainTraffic())
	} else {
		l.collectDeltas(snapshot.Traffic)
	}
	visitsEnabled := l.visitsEnabled()
	if visitsEnabled {
		l.appendPendingVisits(visits)
	}
	l.mu.Lock()
	waiting := l.awaitingHeartbeat
	l.mu.Unlock()
	if waiting {
		return
	}
	if l.cfg.Collection.Traffic {
		l.flushTraffic(ctx, now)
	}
	l.flushDevices(ctx, snapshot.Devices, now)
	if visitsEnabled {
		l.flushVisits(ctx, nil)
	}
}

func (l *Loop) appendPendingVisits(visits []kernelsingbox.Visit) {
	if len(visits) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pendingVisits = append(l.pendingVisits, visits...)
	if excess := len(l.pendingVisits) - maxPendingVisits; excess > 0 {
		copy(l.pendingVisits, l.pendingVisits[excess:])
		clear(l.pendingVisits[maxPendingVisits:])
		l.pendingVisits = l.pendingVisits[:maxPendingVisits]
		l.logger.Warn("visit backlog overflow; dropping oldest pending visits", "dropped", excess)
	}
}

func (l *Loop) collectDeltas(current map[kernelsingbox.Pair]kernelsingbox.Traffic) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for pair, total := range current {
		prev := l.lastSeen[pair]
		upload := total.Upload - prev.Upload
		download := total.Download - prev.Download
		if upload < 0 {
			upload = 0
		}
		if download < 0 {
			download = 0
		}
		if upload != 0 || download != 0 {
			pending := l.pending[pair]
			pending.Upload += upload
			pending.Download += download
			l.pending[pair] = pending
		}
		l.lastSeen[pair] = total
	}
}

func (l *Loop) addTrafficDeltas(deltas map[kernelsingbox.Pair]kernelsingbox.Traffic) {
	if len(deltas) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for pair, delta := range deltas {
		if delta.Upload <= 0 && delta.Download <= 0 {
			continue
		}
		pending := l.pending[pair]
		if delta.Upload > 0 {
			pending.Upload += delta.Upload
		}
		if delta.Download > 0 {
			pending.Download += delta.Download
		}
		l.pending[pair] = pending
	}
}

// ackDescribesBatch reports whether a 2xx acknowledgement really describes
// the batch that was sent. Anything else — a body that decodes into a
// zero-valued ack, another sequence, accepted=false — comes from something
// that is not the panel answering this request, so the batch must not be
// treated as stored.
func ackDescribesBatch(accepted bool, ackSeq, batchSeq int64) bool {
	return accepted && ackSeq == batchSeq
}

func (l *Loop) flushTraffic(ctx context.Context, now time.Time) {
	l.mu.Lock()
	if len(l.inflight) == 0 {
		if len(l.pending) == 0 {
			l.mu.Unlock()
			return
		}
		chunkSize := maxBatchRecords
		if l.isolatePending {
			chunkSize = 1
			l.isolatePending = false
		}
		l.inflight = buildTrafficBatchesWithLimit(l.pending, l.state.TrafficBatchSeq, now, chunkSize)
		l.inflightIdx = 0
		l.pending = map[kernelsingbox.Pair]kernelsingbox.Traffic{}
	}
	batches := l.inflight
	idx := l.inflightIdx
	l.mu.Unlock()

	for idx < len(batches) {
		batch := batches[idx]

		// Uncertain, and a heartbeat started after that already saw this
		// sequence: the panel stored it, so the replay would be a no-op.
		l.mu.Lock()
		skip := l.trafficUncertain && l.uncertainConfirmedLocked(l.trafficUncertainAt) && l.panelTrafficSeq >= batch.BatchSeq
		if skip {
			l.trafficUncertain = false
			if batch.BatchSeq > l.state.TrafficBatchSeq {
				l.state.TrafficBatchSeq = batch.BatchSeq
			}
			l.inflightIdx = idx + 1
		}
		l.mu.Unlock()
		if skip {
			l.logger.Info("traffic batch was recorded by the panel; dropping its replay", "batch_seq", batch.BatchSeq)
			idx++
			continue
		}

		ack, err := l.client.Traffic(ctx, batch)
		if err == nil && !ackDescribesBatch(ack.Accepted, ack.BatchSeq, batch.BatchSeq) {
			// A 2xx that does not acknowledge this batch (an intercepting
			// proxy, a captive portal, an unrelated route) leaves the
			// outcome unknown: the panel may hold the payload. Freeze and
			// replay the same sequence until a heartbeat started after this
			// moment settles it, exactly like a lost ACK.
			l.mu.Lock()
			l.trafficUncertain = true
			l.trafficUncertainAt = l.heartbeatStarts
			l.inflightIdx = idx
			l.mu.Unlock()
			l.logger.Warn("traffic report was not acknowledged; frozen batch will be replayed with the same payload",
				"batch_seq", batch.BatchSeq, "ack_batch_seq", ack.BatchSeq, "accepted", ack.Accepted)
			return
		}
		if err != nil {
			var uncertainErr *agentclient.UncertainError
			if agentclient.Retryable(err) || errors.As(err, &uncertainErr) {
				// This attempt (or an earlier one inside the client's own
				// retry) may have reached the panel. Keep the batch: a replay
				// with the same sequence is idempotent, and a later rejection
				// may only be acted on once a heartbeat started after this
				// moment says the panel never stored the sequence.
				l.mu.Lock()
				l.trafficUncertain = true
				l.trafficUncertainAt = l.heartbeatStarts
				l.inflightIdx = idx
				l.mu.Unlock()
				l.logger.Warn("traffic report failed; frozen batch will be replayed with the same payload",
					"batch_seq", batch.BatchSeq, "error", err)
				return
			}
			// A definitive 4xx. Only a size limit or a record-level validation
			// error describes this payload: requeueing and isolating records
			// can fix those. Authentication, authorization and unknown-route
			// errors describe the endpoint, so keep the frozen batch and replay
			// the same payload and sequence — requeueing would let pairRejects
			// drop the deltas after maxPermanentTrafficRetries while the
			// endpoint is still misconfigured.
			var apiErr *agentclient.APIError
			splittable := errors.As(err, &apiErr) &&
				(apiErr.Status == http.StatusRequestEntityTooLarge ||
					(apiErr.Status == http.StatusUnprocessableEntity && apiErr.Code == "validation" &&
						!strings.HasPrefix(apiErr.Message, "batch_seq")))
			if !splittable {
				l.mu.Lock()
				l.inflightIdx = idx
				l.mu.Unlock()
				l.logger.Warn("traffic report failed; frozen batch will be replayed with the same payload",
					"batch_seq", batch.BatchSeq, "error", err)
				return
			}
			l.mu.Lock()
			verdict := l.rejectionVerdictLocked(l.trafficUncertain, l.trafficUncertainAt, l.panelTrafficSeq, batch.BatchSeq)
			if verdict != verdictUndecided {
				l.trafficUncertain = false
			}
			l.inflightIdx = idx + 1
			if verdict != verdictStored {
				l.inflightIdx = idx
			} else if batch.BatchSeq > l.state.TrafficBatchSeq {
				l.state.TrafficBatchSeq = batch.BatchSeq
			}
			l.mu.Unlock()
			switch verdict {
			case verdictUndecided:
				// An earlier cycle already lost the outcome of this sequence,
				// so this 4xx (e.g. a proxy's 413/422 on the first attempt of
				// this call) proves nothing until a heartbeat started after
				// that uncertainty has completed.
				l.logger.Warn("traffic batch rejected while the panel may already hold it; frozen until a heartbeat started after the uncertainty reports traffic_seq",
					"batch_seq", batch.BatchSeq, "error", err)
				return
			case verdictStored:
				l.logger.Info("traffic batch was recorded by the panel; dropping its replay", "batch_seq", batch.BatchSeq)
				idx++
				continue
			}
			// verdictNotUncertain or verdictNotStored: the rejection stands and
			// the deltas go back to pending under a fresh sequence.
			dropped := l.requeueTrafficBatch(batch)
			l.logger.Warn("traffic batch permanently rejected; deltas requeued under a fresh sequence",
				"batch_seq", batch.BatchSeq, "dropped_pairs", dropped, "error", err)
			idx++
			continue
		}
		accepted := batches[idx]
		idx++
		l.mu.Lock()
		l.trafficUncertain = false
		for _, rec := range accepted.Records {
			delete(l.pairRejects, kernelsingbox.Pair{UserID: rec.UserID, NodeID: rec.NodeID})
		}
		if accepted.BatchSeq > l.state.TrafficBatchSeq {
			l.state.TrafficBatchSeq = accepted.BatchSeq
		}
		l.inflightIdx = idx
		l.mu.Unlock()
		l.logger.Info("traffic reported", "batch_seq", ack.BatchSeq, "records", ack.Records)
	}

	l.mu.Lock()
	l.inflight = nil
	l.inflightIdx = 0
	l.mu.Unlock()
}

func (l *Loop) requeueTrafficBatch(batch agentclient.TrafficBatch) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(batch.Records) > 1 {
		l.isolatePending = true
	}
	dropped := 0
	for _, rec := range batch.Records {
		pair := kernelsingbox.Pair{UserID: rec.UserID, NodeID: rec.NodeID}
		l.pairRejects[pair]++
		if l.pairRejects[pair] >= maxPermanentTrafficRetries {
			delete(l.pairRejects, pair)
			dropped++
			continue
		}
		pending := l.pending[pair]
		pending.Upload += rec.U
		pending.Download += rec.D
		l.pending[pair] = pending
	}
	if batch.BatchSeq > l.state.TrafficBatchSeq {
		l.state.TrafficBatchSeq = batch.BatchSeq
	}
	return dropped
}

func buildTrafficBatches(pending map[kernelsingbox.Pair]kernelsingbox.Traffic, base int64, now time.Time) []agentclient.TrafficBatch {
	return buildTrafficBatchesWithLimit(pending, base, now, maxBatchRecords)
}

func buildTrafficBatchesWithLimit(pending map[kernelsingbox.Pair]kernelsingbox.Traffic, base int64, now time.Time, limit int) []agentclient.TrafficBatch {
	if limit < 1 {
		limit = maxBatchRecords
	}
	records := make([]agentclient.TrafficRecord, 0, len(pending))
	recordedAt := now.Format(time.RFC3339)
	for pair, total := range pending {
		records = append(records, agentclient.TrafficRecord{
			UserID:     pair.UserID,
			NodeID:     pair.NodeID,
			U:          total.Upload,
			D:          total.Download,
			RecordedAt: recordedAt,
		})
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].UserID != records[j].UserID {
			return records[i].UserID < records[j].UserID
		}
		return records[i].NodeID < records[j].NodeID
	})

	batches := make([]agentclient.TrafficBatch, 0, (len(records)+limit-1)/limit)
	for start := 0; start < len(records); start += limit {
		end := start + limit
		if end > len(records) {
			end = len(records)
		}
		batches = append(batches, agentclient.TrafficBatch{
			BatchSeq: base + int64(len(batches)) + 1,
			Records:  records[start:end],
		})
	}
	return batches
}

func (l *Loop) flushDevices(ctx context.Context, devices []kernelsingbox.Device, now time.Time) {
	l.mu.Lock()
	if len(l.deviceInflight) == 0 {
		l.deviceInflight = buildDeviceBatches(devices, l.state.DeviceBatchSeq, now)
		l.deviceInflightIdx = 0
	}
	batches := l.deviceInflight
	idx := l.deviceInflightIdx
	l.mu.Unlock()

	for idx < len(batches) {
		ack, err := l.client.Devices(ctx, batches[idx])
		if err == nil && !ackDescribesBatch(ack.Accepted, ack.BatchSeq, batches[idx].BatchSeq) {
			// A 2xx that does not acknowledge this snapshot leaves the
			// outcome unknown, so replay the same payload and sequence
			// instead of rebuilding from a state the panel may never have
			// applied.
			l.mu.Lock()
			l.deviceInflightIdx = idx
			l.mu.Unlock()
			l.logger.Warn("device report was not acknowledged; frozen batch will be replayed with the same payload",
				"batch_seq", batches[idx].BatchSeq, "ack_batch_seq", ack.BatchSeq, "accepted", ack.Accepted)
			return
		}
		if err != nil {
			if !agentclient.Retryable(err) {
				l.mu.Lock()
				if batches[idx].BatchSeq > l.state.DeviceBatchSeq {
					l.state.DeviceBatchSeq = batches[idx].BatchSeq
				}
				l.deviceInflight = nil
				l.deviceInflightIdx = 0
				l.mu.Unlock()
				l.logger.Warn("device snapshot permanently rejected; the latest snapshot will be resent",
					"batch_seq", batches[idx].BatchSeq, "error", err)
				return
			}
			l.mu.Lock()
			l.deviceInflightIdx = idx
			l.mu.Unlock()
			l.logger.Warn("device report failed; frozen batch will be replayed with the same payload",
				"batch_seq", batches[idx].BatchSeq, "error", err)
			return
		}
		idx++
		l.mu.Lock()
		if seq := batches[idx-1].BatchSeq; seq > l.state.DeviceBatchSeq {
			l.state.DeviceBatchSeq = seq
		}
		l.deviceInflightIdx = idx
		l.mu.Unlock()
		l.logger.Info("devices reported", "batch_seq", ack.BatchSeq, "devices", ack.Devices)
	}

	l.mu.Lock()
	l.deviceInflight = nil
	l.deviceInflightIdx = 0
	l.mu.Unlock()
}

func buildDeviceBatches(devices []kernelsingbox.Device, base int64, now time.Time) []agentclient.DeviceBatch {
	reports := make([]agentclient.DeviceReport, 0, len(devices))
	recordedAt := now.Format(time.RFC3339)
	for _, d := range devices {
		ips := append([]string{}, d.IPs...)
		sort.Strings(ips)
		reports = append(reports, agentclient.DeviceReport{
			UserID: d.UserID,
			NodeID: d.NodeID,
			IPs:    ips,
			Online: d.Online,
		})
	}
	sort.Slice(reports, func(i, j int) bool {
		if reports[i].UserID != reports[j].UserID {
			return reports[i].UserID < reports[j].UserID
		}
		if reports[i].NodeID != reports[j].NodeID {
			return reports[i].NodeID < reports[j].NodeID
		}
		return strings.Join(reports[i].IPs, ",") < strings.Join(reports[j].IPs, ",")
	})

	batches := make([]agentclient.DeviceBatch, 0, (len(reports)+maxBatchRecords-1)/maxBatchRecords)
	if len(reports) == 0 {
		return append(batches, agentclient.DeviceBatch{
			BatchSeq:   base + 1,
			RecordedAt: recordedAt,
			Devices:    []agentclient.DeviceReport{},
		})
	}
	for start := 0; start < len(reports); start += maxBatchRecords {
		end := start + maxBatchRecords
		if end > len(reports) {
			end = len(reports)
		}
		batches = append(batches, agentclient.DeviceBatch{
			BatchSeq:   base + int64(len(batches)) + 1,
			RecordedAt: recordedAt,
			Devices:    reports[start:end],
		})
	}
	return batches
}

func (l *Loop) flushVisits(ctx context.Context, visits []kernelsingbox.Visit) {
	l.mu.Lock()
	if len(visits) > 0 {
		l.pendingVisits = append(l.pendingVisits, visits...)
		if excess := len(l.pendingVisits) - maxPendingVisits; excess > 0 {
			l.pendingVisits = l.pendingVisits[excess:]
			l.logger.Warn("visit backlog overflow; dropping oldest pending visits", "dropped", excess)
		}
	}
	if len(l.visitInflight) == 0 {
		if len(l.pendingVisits) == 0 {
			l.mu.Unlock()
			return
		}
		l.visitInflight = buildVisitBatches(l.pendingVisits, l.state.VisitBatchSeq)
		l.pendingVisits = nil
		l.visitInflightIdx = 0
	}
	l.mu.Unlock()

	for {
		l.mu.Lock()
		if len(l.visitInflight) == 0 || l.visitInflightIdx >= len(l.visitInflight) {
			l.visitInflight = nil
			l.visitInflightIdx = 0
			l.mu.Unlock()
			return
		}
		idx := l.visitInflightIdx
		batch := l.visitInflight[idx]
		// Uncertain, and a heartbeat started after that already saw this
		// sequence: the panel stored it, so the replay would be a no-op.
		skip := l.visitUncertain && l.uncertainConfirmedLocked(l.visitUncertainAt) && l.panelVisitSeq >= batch.BatchSeq
		if skip {
			l.visitUncertain = false
			if seq := batch.BatchSeq; seq > l.state.VisitBatchSeq {
				l.state.VisitBatchSeq = seq
			}
			l.visitInflightIdx = idx + 1
		}
		l.mu.Unlock()
		if skip {
			l.logger.Info("visit batch was recorded by the panel; dropping its replay", "batch_seq", batch.BatchSeq)
			continue
		}

		ack, err := l.client.Visits(ctx, batch)
		if err == nil && !ackDescribesBatch(ack.Accepted, ack.BatchSeq, batch.BatchSeq) {
			// A 2xx that does not acknowledge this batch leaves the outcome
			// unknown. The panel answers accepted=false only while visit
			// collection is off, and the heartbeat that reports it clears
			// the frozen queue, so freezing here loses nothing and never
			// drops a batch on a misrouted response.
			l.mu.Lock()
			l.visitUncertain = true
			l.visitUncertainAt = l.heartbeatStarts
			l.mu.Unlock()
			l.logger.Warn("visit report was not acknowledged; frozen batch will be replayed with the same payload",
				"batch_seq", batch.BatchSeq, "ack_batch_seq", ack.BatchSeq, "accepted", ack.Accepted)
			return
		}
		if err != nil {
			var uncertainErr *agentclient.UncertainError
			if agentclient.Retryable(err) || errors.As(err, &uncertainErr) {
				// This attempt (or an earlier one inside the client's own
				// retry) may have reached the panel. Keep the batch: a replay
				// with the same sequence is idempotent, and a later rejection
				// may only be acted on once a heartbeat started after this
				// moment says the panel never stored the sequence.
				l.mu.Lock()
				l.visitUncertain = true
				l.visitUncertainAt = l.heartbeatStarts
				l.mu.Unlock()
				l.logger.Warn("visit report failed; frozen batch will be replayed with the same payload",
					"batch_seq", batch.BatchSeq, "error", err)
				return
			}
			// Splitting only helps with size limits and record-level
			// validation. Authentication, authorization and unknown-route
			// errors describe the endpoint: keep the frozen batch and replay
			// the same payload and sequence on the next cycle.
			var apiErr *agentclient.APIError
			splittable := errors.As(err, &apiErr) &&
				(apiErr.Status == http.StatusRequestEntityTooLarge ||
					(apiErr.Status == http.StatusUnprocessableEntity && apiErr.Code == "validation" &&
						!strings.HasPrefix(apiErr.Message, "batch_seq")))
			if !splittable {
				l.logger.Warn("visit report failed; frozen batch will be replayed with the same payload",
					"batch_seq", batch.BatchSeq, "error", err)
				return
			}
			// A split is only safe when the panel certainly did not store this
			// sequence. If an attempt with an unknown outcome is on record (from
			// this call or an earlier cycle), only a heartbeat started after it
			// may decide; until then the rejection proves nothing.
			l.mu.Lock()
			verdict := l.rejectionVerdictLocked(l.visitUncertain, l.visitUncertainAt, l.panelVisitSeq, batch.BatchSeq)
			if verdict != verdictUndecided {
				l.visitUncertain = false
			}
			if verdict == verdictStored {
				if seq := batch.BatchSeq; seq > l.state.VisitBatchSeq {
					l.state.VisitBatchSeq = seq
				}
				l.visitInflightIdx = idx + 1
			}
			l.mu.Unlock()
			switch verdict {
			case verdictUndecided:
				l.logger.Warn("visit batch rejected while the panel may already hold it; frozen until a heartbeat started after the uncertainty reports visit_seq",
					"batch_seq", batch.BatchSeq, "error", err)
				return
			case verdictStored:
				l.logger.Info("visit batch was recorded by the panel; dropping its replay", "batch_seq", batch.BatchSeq)
				continue
			}
			// verdictNotUncertain or verdictNotStored: the rejection stands.
			l.mu.Lock()
			handled := l.resolveRejectedVisitBatchLocked(idx, batch, err)
			l.mu.Unlock()
			if !handled {
				return
			}
			continue
		}
		l.mu.Lock()
		// Acknowledged: whatever earlier attempt was uncertain is settled.
		l.visitUncertain = false
		if seq := batch.BatchSeq; seq > l.state.VisitBatchSeq {
			l.state.VisitBatchSeq = seq
		}
		if idx < len(l.visitInflight) && l.visitInflight[idx].BatchSeq == batch.BatchSeq {
			l.visitInflightIdx = idx + 1
		}
		l.mu.Unlock()
		l.logger.Info("visits reported", "batch_seq", ack.BatchSeq, "records", ack.Records)
	}
}

// resolveRejectedVisitBatchLocked acts on a permanently rejected visit batch
// whose rejection verdict already stands. Callers hold l.mu. It reports false
// when the queue no longer holds this batch and nothing was done: the
// heartbeat clears visitInflight when the panel disables visit collection, and
// that reset can land between the verdict above and this call.
func (l *Loop) resolveRejectedVisitBatchLocked(idx int, batch agentclient.VisitBatch, err error) bool {
	if idx >= len(l.visitInflight) || l.visitInflight[idx].BatchSeq != batch.BatchSeq {
		return false
	}
	if len(batch.Records) == 1 {
		if seq := batch.BatchSeq; seq > l.state.VisitBatchSeq {
			l.state.VisitBatchSeq = seq
		}
		l.visitInflightIdx = idx + 1
		l.logger.Warn("visit record permanently rejected and dropped",
			"batch_seq", batch.BatchSeq, "dest_host", batch.Records[0].DestHost, "error", err)
		return true
	}
	// Replace the rejected batch with two fresh-sequence halves ahead of the
	// still-unsent tail, then resequence the tail past them. The queue stays
	// strictly ordered and every batch retains a unique sequence.
	if last := l.visitInflight[len(l.visitInflight)-1].BatchSeq; last > l.state.VisitBatchSeq {
		l.state.VisitBatchSeq = last
	}
	if batch.BatchSeq > l.state.VisitBatchSeq {
		l.state.VisitBatchSeq = batch.BatchSeq
	}
	mid := len(batch.Records) / 2
	l.state.VisitBatchSeq++
	left := agentclient.VisitBatch{BatchSeq: l.state.VisitBatchSeq, Records: batch.Records[:mid]}
	l.state.VisitBatchSeq++
	right := agentclient.VisitBatch{BatchSeq: l.state.VisitBatchSeq, Records: batch.Records[mid:]}
	tail := l.visitInflight[idx+1:]
	for i := range tail {
		l.state.VisitBatchSeq++
		tail[i].BatchSeq = l.state.VisitBatchSeq
	}
	next := make([]agentclient.VisitBatch, 0, 2+len(tail))
	next = append(next, left, right)
	next = append(next, tail...)
	l.visitInflight = next
	l.visitInflightIdx = 0
	l.logger.Warn("visit batch permanently rejected; split for isolation",
		"batch_seq", batch.BatchSeq, "error", err)
	return true
}

func buildVisitBatches(visits []kernelsingbox.Visit, base int64) []agentclient.VisitBatch {
	if len(visits) == 0 {
		return nil
	}
	records := make([]agentclient.VisitRecord, 0, len(visits))
	for _, v := range visits {
		records = append(records, agentclient.VisitRecord{
			UserID:     v.UserID,
			NodeID:     v.NodeID,
			DestHost:   v.DestHost,
			DestPort:   v.DestPort,
			Network:    v.Network,
			ClientIP:   v.ClientIP,
			Upload:     v.Upload,
			Download:   v.Download,
			RecordedAt: v.At.UTC().Format(time.RFC3339),
		})
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].UserID != records[j].UserID {
			return records[i].UserID < records[j].UserID
		}
		if records[i].NodeID != records[j].NodeID {
			return records[i].NodeID < records[j].NodeID
		}
		if records[i].DestHost != records[j].DestHost {
			return records[i].DestHost < records[j].DestHost
		}
		if records[i].DestPort != records[j].DestPort {
			return records[i].DestPort < records[j].DestPort
		}
		return records[i].RecordedAt < records[j].RecordedAt
	})

	batches := make([]agentclient.VisitBatch, 0, (len(records)+maxBatchRecords-1)/maxBatchRecords)
	for start := 0; start < len(records); start += maxBatchRecords {
		end := start + maxBatchRecords
		if end > len(records) {
			end = len(records)
		}
		batches = append(batches, agentclient.VisitBatch{
			BatchSeq: base + int64(len(batches)) + 1,
			Records:  records[start:end],
		})
	}
	return batches
}

func toUserRefs(users []agentclient.User) []kernelsingbox.UserRef {
	out := make([]kernelsingbox.UserRef, 0, len(users))
	for _, u := range users {
		ref := kernelsingbox.UserRef{ID: u.ID, SpeedLimit: u.SpeedLimit, DeviceLimit: u.DeviceLimit, Nodes: make([]kernelsingbox.NodeRef, 0, len(u.Nodes))}
		for _, n := range u.Nodes {
			ref.Nodes = append(ref.Nodes, kernelsingbox.NodeRef{
				ID:       n.ID,
				Protocol: n.Protocol,
				Port:     n.Port,
			})
		}
		out = append(out, ref)
	}
	return out
}

func truncate(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	if len(s) <= n {
		return s
	}
	cut := 0
	for i, r := range s {
		size := utf8.RuneLen(r)
		if i+size > n {
			break
		}
		cut = i + size
	}
	return s[:cut]
}
