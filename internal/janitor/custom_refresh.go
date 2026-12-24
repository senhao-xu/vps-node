package janitor

import (
	"context"
	"errors"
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
	r.repo.Maintenance.RLock()
	nodes, err := r.repo.ListAutoRefreshCustomNodes(ctx)
	r.repo.Maintenance.RUnlock()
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

func (r *CustomNodeRefresher) refreshOneIfDue(ctx context.Context, listed repo.CustomNode) {
	minutes := listed.AutoRefreshIntervalMinutes
	if minutes < repo.MinCustomNodeAutoRefreshMinutes {
		minutes = repo.MinCustomNodeAutoRefreshMinutes
	}
	interval := time.Duration(minutes) * time.Minute
	now := r.now()

	if !listed.FetchedAt.IsZero() && now.Sub(listed.FetchedAt) < interval {
		return
	}
	if r.shouldBackoff(listed, now, interval) {
		return
	}

	// Re-read the row right before dialing upstream: the listing snapshot may
	// be stale — the node may have been edited, disabled, or already refreshed
	// by a concurrent manual or lazy fetch in the meantime. Release Maintenance
	// before making the blocking network call so backup restore never stalls.
	r.repo.Maintenance.RLock()
	cn, err := r.repo.GetCustomNode(ctx, listed.ID)
	r.repo.Maintenance.RUnlock()
	if err != nil {
		r.clearFailure(listed.ID)
		r.logger.Warn("custom node auto-refresh reload failed", "custom_node_id", listed.ID, "error", err)
		return
	}
	if cn.SourceType != repo.CustomNodeSourceSubscription || cn.Status != repo.CustomNodeStatusActive || !cn.AutoRefreshEnabled || cn.AutoRefreshIntervalMinutes <= 0 {
		r.clearFailure(cn.ID)
		return
	}
	reloadedMinutes := cn.AutoRefreshIntervalMinutes
	if reloadedMinutes < repo.MinCustomNodeAutoRefreshMinutes {
		reloadedMinutes = repo.MinCustomNodeAutoRefreshMinutes
	}
	interval = time.Duration(reloadedMinutes) * time.Minute
	if !cn.FetchedAt.IsZero() && now.Sub(cn.FetchedAt) < interval {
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

	// Take the timestamp only after a successful fetch, so a slow in-flight
	// request never records a fetched_at older than the work it describes.
	fetchedAt := r.now()
	userinfo := ""
	if fetched.Userinfo != nil {
		userinfo = fetched.Userinfo.Format()
	}
	// The optimistic transactional write keeps manual refresh, lazy render
	// fetches, and this worker consistent: the winner lands cache + chained
	// revision bump in one commit; losers leave the row untouched.
	r.repo.Maintenance.RLock()
	err = r.repo.UpdateCustomNodeCacheAndBump(ctx, cn.ID, cn, fetched.Content, userinfo, fetchedAt.Unix())
	r.repo.Maintenance.RUnlock()
	if errors.Is(err, repo.ErrStaleCustomNodeCache) {
		r.clearFailure(cn.ID)
		r.logger.Info("custom node auto-refresh skipped stale cache write", "custom_node_id", cn.ID)
		return
	}
	if err != nil {
		r.recordFailure(cn, now)
		r.logger.Warn("custom node auto-refresh cache write failed", "custom_node_id", cn.ID, "error", err)
		return
	}
	r.clearFailure(cn.ID)

	changed := fetched.Content != cn.CachedContent
	r.logger.Info("custom node auto-refreshed", "custom_node_id", cn.ID, "changed", changed)
}
