package web

import (
	"context"
	"strings"
	"sync"

	"vps-node/internal/backup"
	"vps-node/internal/repo"
)

type configReports struct {
	mu         sync.RWMutex
	generation string
	byServer   map[int64]configReport
}

type configReport struct {
	stopped            bool
	appliedRevision    *int64
	generationMismatch bool
	lastSyncAt         int64
	lastSyncError      string
}

// Restore replaces the configuration history and may reuse server IDs.
// Maintenance.RLock keeps the generation stable for the whole request.
func (h *Handler) configGeneration(ctx context.Context) (string, error) {
	generation, err := h.repo.GetSettingOr(ctx, backup.ConfigGenerationSetting, "")
	if err != nil {
		return "", err
	}
	reports := &h.configReports
	reports.mu.Lock()
	if reports.generation != generation {
		reports.byServer = nil
		h.live.reset()
		reports.generation = generation
	}
	reports.mu.Unlock()
	return generation, nil
}

func (reports *configReports) record(id int64, generation string, req heartbeatRequest) {
	report := configReport{
		stopped:            req.Stopped,
		appliedRevision:    req.AppliedRevision,
		generationMismatch: req.AppliedRevision != nil && req.AppliedGeneration != generation,
		lastSyncAt:         req.LastSyncAt,
		lastSyncError:      truncateUTF8Bytes(strings.TrimSpace(req.LastSyncError), maxLastApplyErrorBytes),
	}
	reports.mu.Lock()
	defer reports.mu.Unlock()
	if reports.byServer == nil {
		reports.byServer = make(map[int64]configReport)
	}
	// Replace the whole report, including when an older Agent takes over.
	reports.byServer[id] = report
}

func (reports *configReports) forget(id int64) {
	reports.mu.Lock()
	delete(reports.byServer, id)
	reports.mu.Unlock()
}

func (reports *configReports) describe(dto *serverDTO) {
	reports.mu.RLock()
	report, reported := reports.byServer[dto.ID]
	reports.mu.RUnlock()
	dto.AgentStopped = report.stopped
	dto.AppliedRevision = report.appliedRevision
	dto.ConfigGenerationMismatch = dto.Revision != 0 && report.generationMismatch
	dto.LastSyncAt = report.lastSyncAt
	dto.LastSyncError = report.lastSyncError
	switch {
	case dto.Status == repo.ServerStatusDisabled:
		dto.ConfigStatus = "disabled"
	case dto.LastSeenAt == nil:
		dto.ConfigStatus = "unknown"
	case dto.Status == repo.ServerStatusOffline:
		dto.ConfigStatus = "offline"
	case !reported:
		dto.ConfigStatus = "unknown"
	case dto.LastApplyError != "":
		dto.ConfigStatus = "apply_error"
	case dto.LastSyncError != "":
		dto.ConfigStatus = "sync_error"
	case report.stopped:
		dto.ConfigStatus = "pending"
	case dto.AppliedRevision == nil:
		dto.ConfigStatus = "unknown"
	case dto.ConfigGenerationMismatch || *dto.AppliedRevision != dto.Revision:
		dto.ConfigStatus = "pending"
	default:
		dto.ConfigStatus = "applied"
	}
}

func (h *Handler) loadServerConfigStatus(ctx context.Context, dto *serverDTO) error {
	revision, err := h.repo.GetServerRevision(ctx, dto.ID)
	if err != nil {
		return err
	}
	if _, err := h.configGeneration(ctx); err != nil {
		return err
	}
	dto.Revision = revision
	h.configReports.describe(dto)
	return nil
}

// Missing rows read as revision zero, as in repo.GetServerRevision.
func (h *Handler) serverRevisions(ctx context.Context, ids []int64) (map[int64]int64, error) {
	revisions := make(map[int64]int64, len(ids))
	if len(ids) == 0 {
		return revisions, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	placeholders := strings.Repeat("?,", len(ids)-1) + "?"
	rows, err := h.db.QueryContext(ctx, "SELECT server_id, revision FROM server_revisions WHERE server_id IN ("+placeholders+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, revision int64
		if err := rows.Scan(&id, &revision); err != nil {
			return nil, err
		}
		revisions[id] = revision
	}
	return revisions, rows.Err()
}
