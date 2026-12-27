package janitor

import (
	"context"
	"log/slog"
	"time"

	"vps-node/internal/repo"
)

// TrafficResetter applies scheduled user traffic resets shortly after they
// fall due. It ticks at minute granularity so users cross into their new
// traffic window close to the boundary instead of up to a retention-sweep
// interval later, and drains every due user within one tick.
type TrafficResetter struct {
	repo         *repo.Repo
	tickInterval time.Duration
	batchSize    int64
	logger       *slog.Logger
	now          func() time.Time
}

func NewTrafficResetter(store *repo.Repo, tickInterval time.Duration, logger *slog.Logger) *TrafficResetter {
	if tickInterval <= 0 {
		tickInterval = time.Minute
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &TrafficResetter{
		repo:         store,
		tickInterval: tickInterval,
		batchSize:    defaultBatchSize,
		logger:       logger,
		now:          time.Now,
	}
}

func (r *TrafficResetter) WithBatchSize(size int64) *TrafficResetter {
	if size > 0 {
		r.batchSize = size
	}
	return r
}

func (r *TrafficResetter) Run(ctx context.Context) {
	ticker := time.NewTicker(r.tickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			reset, err := r.ResetDue(ctx)
			if err != nil {
				r.logger.Warn("traffic reset tick failed", "error", err)
			}
			if reset > 0 {
				r.logger.Info("traffic reset applied", "users", reset)
			}
		}
	}
}

func (r *TrafficResetter) ResetDue(ctx context.Context) (int64, error) {
	var total int64
	for {
		if !r.repo.Maintenance.TryRLock() {
			return total, nil
		}
		reset, err := r.repo.ResetDueUsers(ctx, r.now(), r.batchSize)
		r.repo.Maintenance.RUnlock()
		total += reset
		if err != nil || reset < r.batchSize {
			return total, err
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}
