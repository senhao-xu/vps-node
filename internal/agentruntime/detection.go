package agentruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"vps-node/internal/agentclient"
)

const (
	detectionTypeIP        = "ip"
	detectionTypeUnlock    = "unlock"
	detectionRunTimeout    = 90 * time.Second
	detectionConcurrency   = 2
	detectionErrorMaxBytes = 512
)

type Detector interface {
	Type() string
	Run(ctx context.Context, params json.RawMessage) ([]agentclient.DetectionItem, error)
}

type DetectorRegistry struct {
	mu        sync.Mutex
	detectors map[string]Detector
}

func NewDetectorRegistry() *DetectorRegistry {
	return &DetectorRegistry{detectors: map[string]Detector{}}
}

func (r *DetectorRegistry) Register(d Detector) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.detectors[d.Type()] = d
}

func (r *DetectorRegistry) Get(typ string) (Detector, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.detectors[typ]
	return d, ok
}

func (r *DetectorRegistry) Types() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	types := make([]string, 0, len(r.detectors))
	for typ := range r.detectors {
		types = append(types, typ)
	}
	sort.Strings(types)
	return types
}

func (l *Loop) startDetectionWorker(ctx context.Context, wg *sync.WaitGroup) {
	if l.detections == nil {
		return
	}
	detectNow := make(chan struct{}, 1)
	l.mu.Lock()
	l.nudgeDetect = func() {
		select {
		case detectNow <- struct{}{}:
		default:
		}
	}
	l.mu.Unlock()
	if wg != nil {
		wg.Go(func() { l.detectWorker(ctx, detectNow) })
	} else {
		go l.detectWorker(ctx, detectNow)
	}
}

func (l *Loop) detectWorker(ctx context.Context, nudge <-chan struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-nudge:
			l.detectPass(ctx)
		}
	}
}

// observeDetectionEpoch records the panel's detection epoch for the current
// heartbeat generation. It is a typed convenience wrapper for callers that
// do not have a generation at hand.
func (l *Loop) observeDetectionEpoch(epoch int64) {
	l.mu.Lock()
	generation := ""
	if l.state != nil {
		generation = l.state.AppliedDetectionGeneration
	}
	l.mu.Unlock()
	l.observeDetectionEpochForGeneration(generation, epoch)
}

// observeDetectionEpochForGeneration records the panel's detection epoch for
// an explicit heartbeat generation. A restored backup changes the generation
// and can move detection_epoch backwards, so progress restarts for the new
// generation. Legacy panels use the empty string as their generation.
func (l *Loop) observeDetectionEpochForGeneration(generation string, epoch int64) {
	if l.detections == nil {
		return
	}
	l.mu.Lock()
	if l.state != nil && l.state.AppliedDetectionGeneration != generation {
		l.seenDetectionEpoch = 0
		l.state.AppliedDetectionGeneration = generation
		l.state.AppliedDetectionEpoch = 0
	}
	if epoch > l.seenDetectionEpoch {
		l.seenDetectionEpoch = epoch
	}
	observed := l.seenDetectionEpoch
	applied := int64(0)
	if l.state != nil {
		applied = l.state.AppliedDetectionEpoch
	}
	l.mu.Unlock()
	if observed > applied && l.nudgeDetect != nil {
		l.nudgeDetect()
	}
}

func (l *Loop) detectPass(ctx context.Context) {
	if l.detections == nil || l.client == nil {
		return
	}
	l.mu.Lock()
	generation := ""
	if l.state != nil {
		generation = l.state.AppliedDetectionGeneration
	}
	epoch := l.seenDetectionEpoch
	applied := int64(0)
	if l.state != nil {
		applied = l.state.AppliedDetectionEpoch
	}
	l.mu.Unlock()
	if epoch <= applied {
		return
	}

	pending, err := l.client.DetectionPending(ctx)
	if err != nil {
		l.logger.Warn("detection pending fetch failed", "error", err)
		return
	}
	if !l.executeDetectionRuns(ctx, pending.Runs) {
		l.logger.Warn("detection results not fully reported; runs will be retried on the next heartbeat")
		return
	}

	l.mu.Lock()
	if l.state != nil && l.state.AppliedDetectionGeneration == generation && pending.Epoch > l.state.AppliedDetectionEpoch {
		l.state.AppliedDetectionEpoch = pending.Epoch
	}
	l.mu.Unlock()
	if len(pending.Runs) > 0 {
		l.logger.Info("detection runs processed", "count", len(pending.Runs), "epoch", pending.Epoch, "generation", generation)
	}
}

func (l *Loop) executeDetectionRuns(ctx context.Context, runs []agentclient.DetectionRunOffer) bool {
	if len(runs) == 0 {
		return true
	}
	ordered := append([]agentclient.DetectionRunOffer(nil), runs...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ID < ordered[j].ID })

	sem := make(chan struct{}, detectionConcurrency)
	consumed := make([]bool, len(ordered))
	var wg sync.WaitGroup
	for i, run := range ordered {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, run agentclient.DetectionRunOffer) {
			defer wg.Done()
			defer func() { <-sem }()
			consumed[i] = l.executeDetectionRun(ctx, run)
		}(i, run)
	}
	wg.Wait()

	for _, ok := range consumed {
		if !ok {
			return false
		}
	}
	return true
}

func (l *Loop) executeDetectionRun(ctx context.Context, run agentclient.DetectionRunOffer) bool {
	started := time.Now().UTC()
	req := agentclient.DetectionResultRequest{RunID: run.ID, Type: run.Type, StartedAt: started}

	det, ok := l.detections.Get(run.Type)
	if !ok {
		req.OK = false
		req.Error = fmt.Sprintf("unknown detection type: %s", run.Type)
		req.FinishedAt = time.Now().UTC()
		l.logger.Warn("detection run has no registered detector", "run_id", run.ID, "type", run.Type)
		return l.reportDetectionResult(ctx, req)
	}

	runCtx, cancel := context.WithTimeout(ctx, detectionRunTimeout)
	defer cancel()
	items, err := l.runDetector(runCtx, det, run.Params)
	req.FinishedAt = time.Now().UTC()
	if err != nil {
		req.OK = false
		req.Error = truncate(err.Error(), detectionErrorMaxBytes)
	} else {
		req.OK = true
		req.Results = items
	}
	return l.reportDetectionResult(ctx, req)
}

func (l *Loop) runDetector(ctx context.Context, det Detector, params json.RawMessage) (items []agentclient.DetectionItem, err error) {
	defer func() {
		if p := recover(); p != nil {
			items, err = nil, fmt.Errorf("detector panicked: %v", p)
		}
	}()
	return det.Run(ctx, params)
}

func (l *Loop) reportDetectionResult(ctx context.Context, req agentclient.DetectionResultRequest) bool {
	ack, err := l.client.DetectionResults(ctx, req)
	if err != nil {
		if agentclient.Retryable(err) {
			l.logger.Warn("detection result report failed; will retry after the next heartbeat", "run_id", req.RunID, "error", err)
			return false
		}
		l.logger.Warn("detection result permanently rejected; skipping run", "run_id", req.RunID, "error", err)
		return true
	}
	l.logger.Info("detection result reported",
		"run_id", req.RunID, "type", req.Type, "ok", req.OK, "accepted", ack.Accepted, "run_state", ack.RunState)
	return true
}
