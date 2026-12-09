package janitor

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"vps-node/internal/repo"
	"vps-node/internal/secrets"
	"vps-node/internal/subscription"
)

type customNodeFetcher func(ctx context.Context, rawURL, userAgent string, insecureSkipVerify bool) (subscription.FetchResult, error)

type refreshAttempt struct {
	at        time.Time
	updatedAt time.Time
}

// CustomNodeRefresher periodically fetches active subscription-type custom
// nodes whose auto-refresh interval has elapsed, updating their cached content
// and Subscription-Userinfo metadata without hammering failing upstreams.
type CustomNodeRefresher struct {
	repo         *repo.Repo
	appKey       []byte
	tickInterval time.Duration
	logger       *slog.Logger
	now          func() time.Time
	fetch        customNodeFetcher

	mu          sync.Mutex
	lastAttempt map[int64]refreshAttempt
}

func NewCustomNodeRefresher(store *repo.Repo, appKey []byte, tickInterval time.Duration, logger *slog.Logger) *CustomNodeRefresher {
	if tickInterval <= 0 {
		tickInterval = time.Minute
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &CustomNodeRefresher{
		repo:         store,
		appKey:       appKey,
		tickInterval: tickInterval,
		logger:       logger,
		now:          time.Now,
		fetch:        subscription.FetchSubscriptionWithMeta,
		lastAttempt:  map[int64]refreshAttempt{},
	}
}

func (r *CustomNodeRefresher) Run(ctx context.Context) {
	ticker := time.NewTicker(r.tickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := r.RefreshDue(ctx); err != nil {
				r.logger.Warn("custom node auto-refresh tick failed", "error", err)
			}
		}
	}
}

func (r *CustomNodeRefresher) RefreshDue(ctx context.Context) error {
	nodes, err := r.repo.ListAutoRefreshCustomNodes(ctx)
	if err != nil {
		return err
	}
	r.pruneAttempts(nodes)
	for _, cn := range nodes {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.refreshOneIfDue(ctx, cn)
	}
	return nil
}

func (r *CustomNodeRefresher) pruneAttempts(active []repo.CustomNode) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lastAttempt) == 0 {
		return
	}
	keep := make(map[int64]bool, len(active))
	for _, cn := range active {
		keep[cn.ID] = true
	}
	for id := range r.lastAttempt {
		if !keep[id] {
			delete(r.lastAttempt, id)
		}
	}
}

func (r *CustomNodeRefresher) shouldBackoff(cn repo.CustomNode, now time.Time, interval time.Duration) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	prev, ok := r.lastAttempt[cn.ID]
	if !ok {
		return false
	}
	if !prev.updatedAt.Equal(cn.UpdatedAt) {
		delete(r.lastAttempt, cn.ID)
		return false
	}
	return now.Sub(prev.at) < interval
}

func (r *CustomNodeRefresher) recordFailure(cn repo.CustomNode, now time.Time) {
	r.mu.Lock()
	r.lastAttempt[cn.ID] = refreshAttempt{at: now, updatedAt: cn.UpdatedAt}
	r.mu.Unlock()
}

func (r *CustomNodeRefresher) clearFailure(id int64) {
	r.mu.Lock()
	delete(r.lastAttempt, id)
	r.mu.Unlock()
}

func (r *CustomNodeRefresher) refreshOneIfDue(ctx context.Context, cn repo.CustomNode) {
	minutes := cn.AutoRefreshIntervalMinutes
	if minutes < repo.MinCustomNodeAutoRefreshMinutes {
		minutes = repo.MinCustomNodeAutoRefreshMinutes
	}
	interval := time.Duration(minutes) * time.Minute
	now := r.now()

	if !cn.FetchedAt.IsZero() && now.Sub(cn.FetchedAt) < interval {
		return
	}
	if r.shouldBackoff(cn, now, interval) {
		return
	}

	upstream, err := secrets.Decrypt(r.appKey, cn.ContentEnc)
	if err != nil {
		r.recordFailure(cn, now)
		r.logger.Warn("custom node auto-refresh decrypt failed", "custom_node_id", cn.ID)
		return
	}

	fetched, err := r.fetch(ctx, strings.TrimSpace(string(upstream)), cn.UserAgent, cn.InsecureSkipVerify)
	if err != nil {
		r.recordFailure(cn, now)
		r.logger.Warn("custom node auto-refresh fetch failed", "custom_node_id", cn.ID, "error", err)
		return
	}

	userinfo := ""
	if fetched.Userinfo != nil {
		userinfo = fetched.Userinfo.Format()
	}
	if err := r.repo.UpdateCustomNodeCache(ctx, cn.ID, fetched.Content, userinfo, now.Unix()); err != nil {
		r.recordFailure(cn, now)
		r.logger.Warn("custom node auto-refresh cache write failed", "custom_node_id", cn.ID, "error", err)
		return
	}
	r.clearFailure(cn.ID)

	changed := fetched.Content != cn.CachedContent
	if changed {
		serverIDs, err := r.repo.ListServersChainingCustomNode(ctx, cn.ID)
		if err != nil {
			r.logger.Warn("custom node auto-refresh list chaining servers failed", "custom_node_id", cn.ID, "error", err)
		} else {
			for _, serverID := range serverIDs {
				if _, err := r.repo.BumpServerRevision(ctx, serverID); err != nil {
					r.logger.Warn("custom node auto-refresh bump server revision failed", "custom_node_id", cn.ID, "server_id", serverID, "error", err)
				}
			}
		}
	}
	r.logger.Info("custom node auto-refreshed", "custom_node_id", cn.ID, "changed", changed)
}
