package janitor

import (
	"context"
	"log/slog"
	"time"

	"vps-node/internal/repo"
)

// TrafficResetter clears depleted-to-fresh user traffic counters on schedule.
// It ticks at minute granularity so users cross into their new traffic window
// close to the boundary instead of up to a retention-sweep interval later.
type TrafficResetter struct {
	repo         *repo.Repo
	tickInterval time.Duration
	logger       *slog.Logger
}

func NewTrafficResetter(store *repo.Repo, tickInterval time.Duration, logger *slog.Logger) *TrafficResetter {
	if tickInterval <= 0 {
		tickInterval = time.Minute
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &TrafficResetter{repo: store, tickInterval: tickInterval, logger: logger}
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
				continue
			}
			if reset > 0 {
				r.logger.Info("traffic reset applied", "users", reset)
			}
		}
	}
}

func (r *TrafficResetter) ResetDue(ctx context.Context) (int64, error) {
	return r.repo.ResetDueUsers(ctx, time.Now(), defaultBatchSize)
}
