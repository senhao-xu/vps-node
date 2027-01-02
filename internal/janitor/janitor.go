package janitor

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"vps-node/internal/repo"
)

const (
	defaultBatchSize   = int64(500)
	staleDeviceHorizon = 24 * time.Hour

	detectionRunTimeout       = 15 * time.Minute
	detectionRunRetentionDays = 30

	settingRetentionAggregate      = "retention.aggregate_days"
	settingRetentionVisit          = "retention.visit_days"
	settingRetentionVisitAggregate = "retention.visit_aggregate_days"
	settingServerOfflineAfter      = "server.offline_after_seconds"
)

type Janitor struct {
	repo              *repo.Repo
	interval          time.Duration
	batchSize         int64
	logger            *slog.Logger
	maxTrafficRecords int64
	maxVisitRecords   int64
}

func New(store *repo.Repo, interval time.Duration, logger *slog.Logger) *Janitor {
	if interval <= 0 {
		interval = time.Hour
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Janitor{repo: store, interval: interval, batchSize: defaultBatchSize, logger: logger}
}

func (j *Janitor) WithCaps(maxTrafficRecords int64) *Janitor {
	j.maxTrafficRecords = max64(maxTrafficRecords, 0)
	return j
}

func (j *Janitor) WithVisitCap(maxVisitRecords int64) *Janitor {
	j.maxVisitRecords = max64(maxVisitRecords, 0)
	return j
}

func (j *Janitor) Run(ctx context.Context) {
	ticker := time.NewTicker(j.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := j.Sweep(ctx); err != nil {
				j.logger.Warn("retention sweep failed", "error", err)
			}
		}
	}
}

var errMaintenanceBusy = errors.New("maintenance busy")

var errRestoreInterrupted = errors.New("restore interrupted the sweep")

func (j *Janitor) withMaintenanceRead(fn func() error) error {
	if !j.repo.Maintenance.TryRLock() {
		return errMaintenanceBusy
	}
	defer j.repo.Maintenance.RUnlock()
	return fn()
}

func (j *Janitor) Sweep(ctx context.Context) error {
	var aggDays, offlineAfterSeconds, visitDays, visitAggregateDays int
	if err := j.withMaintenanceRead(func() error {
		var err error
		if aggDays, err = j.retentionDays(ctx); err != nil {
			return err
		}
		if offlineAfterSeconds, err = j.daysSetting(ctx, settingServerOfflineAfter, 60); err != nil {
			return err
		}
		if visitDays, err = j.daysSetting(ctx, settingRetentionVisit, 30); err != nil {
			return err
		}
		visitAggregateDays, err = j.daysSetting(ctx, settingRetentionVisitAggregate, 90)
		return err
	}); err != nil {
		if err == errMaintenanceBusy {
			return nil
		}
		return err
	}

	now := j.repo.CurrentTime()
	aggCutoff := now.AddDate(0, 0, -aggDays)
	if _, err := j.drain(ctx, func(limit int64) (int64, error) {
		return j.repo.DeleteServerSamplesBatch(ctx, now.Add(-7*24*time.Hour), limit)
	}); err != nil {
		if err == errMaintenanceBusy {
			return nil
		}
		return err
	}

	trafficDeleted, err := j.drain(ctx, func(limit int64) (int64, error) {
		return j.repo.DeleteTrafficRecordsBatch(ctx, aggCutoff, limit)
	})
	if err != nil {
		if err == errMaintenanceBusy {
			return nil
		}
		return err
	}
	offlineAfter := time.Duration(offlineAfterSeconds) * time.Second
	var offlineDevicesDeleted int64
	if err := j.withMaintenanceRead(func() error {
		var err error
		offlineDevicesDeleted, err = j.repo.ClearOfflineServerDevices(ctx, now.Add(-offlineAfter), now.Add(-staleDeviceHorizon))
		return err
	}); err != nil {
		if err == errMaintenanceBusy {
			return nil
		}
		return err
	}
	devicesDeleted, err := j.drain(ctx, func(limit int64) (int64, error) {
		return j.repo.DeleteStaleDevicesBatch(ctx, now.Add(-staleDeviceHorizon), limit)
	})
	if err != nil {
		if err == errMaintenanceBusy {
			return nil
		}
		return err
	}
	devicesDeleted += offlineDevicesDeleted
	adminSessionsDeleted, err := j.drain(ctx, func(limit int64) (int64, error) {
		return j.repo.DeleteExpiredAdminSessionsBatch(ctx, now, limit)
	})
	if err != nil {
		if err == errMaintenanceBusy {
			return nil
		}
		return err
	}
	trafficBatchesDeleted, err := j.drain(ctx, func(limit int64) (int64, error) {
		return j.repo.DeleteTrafficBatchesBatch(ctx, aggCutoff, limit)
	})
	if err != nil {
		if err == errMaintenanceBusy {
			return nil
		}
		return err
	}
	deviceBatchesDeleted, err := j.drain(ctx, func(limit int64) (int64, error) {
		return j.repo.DeleteDeviceBatchesBatch(ctx, aggCutoff, limit)
	})
	if err != nil {
		if err == errMaintenanceBusy {
			return nil
		}
		return err
	}
	visitCutoff := now.AddDate(0, 0, -visitDays)
	if _, err := j.drain(ctx, func(limit int64) (int64, error) {
		return j.repo.DeleteSubscriptionAccessBatch(ctx, visitCutoff, limit)
	}); err != nil {
		if err == errMaintenanceBusy {
			return nil
		}
		return err
	}
	if _, err := j.drain(ctx, func(limit int64) (int64, error) {
		return j.repo.DeleteHealthSamplesBatch(ctx, now.Add(-30*24*time.Hour), limit)
	}); err != nil {
		if err == errMaintenanceBusy {
			return nil
		}
		return err
	}
	visitAggCutoff := now.AddDate(0, 0, -visitAggregateDays)
	visitRecordsDeleted, err := j.drain(ctx, func(limit int64) (int64, error) {
		return j.repo.DeleteVisitRecordsBatch(ctx, visitCutoff, limit)
	})
	if err != nil {
		if err == errMaintenanceBusy {
			return nil
		}
		return err
	}
	visitDailyDeleted, err := j.drain(ctx, func(limit int64) (int64, error) {
		return j.repo.DeleteVisitDailyDomainsBatch(ctx, visitAggCutoff, limit)
	})
	if err != nil {
		if err == errMaintenanceBusy {
			return nil
		}
		return err
	}
	visitBatchesDeleted, err := j.drain(ctx, func(limit int64) (int64, error) {
		return j.repo.DeleteVisitBatchesBatch(ctx, visitAggCutoff, limit)
	})
	if err != nil {
		if err == errMaintenanceBusy {
			return nil
		}
		return err
	}
	var failedRuns int64
	if err := j.withMaintenanceRead(func() error {
		var err error
		failedRuns, err = j.repo.FailStaleDetectionRuns(ctx, now.Add(-detectionRunTimeout))
		return err
	}); err != nil {
		if err == errMaintenanceBusy {
			return nil
		}
		return err
	}
	detectionRunsDeleted, err := j.drain(ctx, func(limit int64) (int64, error) {
		return j.repo.DeleteOldDetectionRuns(ctx, now.AddDate(0, 0, -detectionRunRetentionDays), limit)
	})
	if err != nil {
		if err == errMaintenanceBusy {
			return nil
		}
		return err
	}
	trafficCapped, err := j.enforceTrafficRecordsCap(ctx)
	if err != nil {
		if err == errMaintenanceBusy {
			return nil
		}
		return err
	}
	visitCapped, err := j.enforceVisitRecordsCap(ctx)
	if err != nil {
		if err == errMaintenanceBusy {
			return nil
		}
		return err
	}
	if err := j.withMaintenanceRead(func() error {
		return j.repo.Optimize(ctx)
	}); err != nil && err != errMaintenanceBusy {
		j.logger.Warn("sqlite optimize failed", "error", err)
	}

	j.logger.Debug("retention sweep completed",
		"aggregate_days", aggDays,
		"traffic_records_deleted", trafficDeleted,
		"devices_deleted", devicesDeleted,
		"admin_sessions_deleted", adminSessionsDeleted,
		"traffic_batches_deleted", trafficBatchesDeleted,
		"device_batches_deleted", deviceBatchesDeleted,
		"visit_records_deleted", visitRecordsDeleted,
		"visit_daily_domains_deleted", visitDailyDeleted,
		"visit_batches_deleted", visitBatchesDeleted,
		"detection_runs_failed", failedRuns,
		"detection_runs_deleted", detectionRunsDeleted,
		"traffic_records_cap_deleted", trafficCapped,
		"visit_records_cap_deleted", visitCapped)
	return nil
}

func (j *Janitor) enforceTrafficRecordsCap(ctx context.Context) (int64, error) {
	if j.maxTrafficRecords <= 0 {
		return 0, nil
	}
	var cutoffID int64
	var ok bool
	var epoch uint64
	if err := j.withMaintenanceRead(func() error {
		epoch = repo.RestoreEpoch()
		count, err := j.repo.CountTrafficRecords(ctx)
		if err != nil || count <= j.maxTrafficRecords {
			return err
		}
		cutoffID, ok, err = j.repo.TrafficRecordsCapCutoffID(ctx, j.maxTrafficRecords)
		return err
	}); err != nil || !ok {
		return 0, err
	}
	return j.drainAtRestoreEpoch(ctx, epoch, func(limit int64) (int64, error) {
		return j.repo.DeleteTrafficRecordsUpToIDBatch(ctx, cutoffID, limit)
	})
}

func (j *Janitor) enforceVisitRecordsCap(ctx context.Context) (int64, error) {
	if j.maxVisitRecords <= 0 {
		return 0, nil
	}
	var cutoffID int64
	var ok bool
	var epoch uint64
	if err := j.withMaintenanceRead(func() error {
		epoch = repo.RestoreEpoch()
		count, err := j.repo.CountVisitRecords(ctx)
		if err != nil || count <= j.maxVisitRecords {
			return err
		}
		cutoffID, ok, err = j.repo.VisitRecordsCapCutoffID(ctx, j.maxVisitRecords)
		return err
	}); err != nil || !ok {
		return 0, err
	}
	return j.drainAtRestoreEpoch(ctx, epoch, func(limit int64) (int64, error) {
		return j.repo.DeleteVisitRecordsUpToIDBatch(ctx, cutoffID, limit)
	})
}

// drainAtRestoreEpoch deletes in batches, re-checking under every maintenance
// read lock that no restore replaced the business tables since epoch was
// sampled. A cap boundary is an id taken from the rows the sweep saw, so
// applying it after a restore would delete unrelated restored rows that are
// themselves within the cap. A restore ends the sweep quietly; the next one
// resolves a fresh boundary against the restored data.
func (j *Janitor) drainAtRestoreEpoch(ctx context.Context, epoch uint64, deleteBatch func(limit int64) (int64, error)) (int64, error) {
	var total int64
	for {
		var n int64
		if err := j.withMaintenanceRead(func() error {
			if repo.RestoreEpoch() != epoch {
				return errRestoreInterrupted
			}
			var err error
			n, err = deleteBatch(j.batchSize)
			return err
		}); err != nil {
			if err == errRestoreInterrupted {
				return total, nil
			}
			return total, err
		}
		total += n
		if n < j.batchSize {
			return total, nil
		}
	}
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func (j *Janitor) drain(ctx context.Context, deleteBatch func(limit int64) (int64, error)) (int64, error) {
	var total int64
	for {
		var n int64
		if err := j.withMaintenanceRead(func() error {
			var err error
			n, err = deleteBatch(j.batchSize)
			return err
		}); err != nil {
			return total, err
		}
		total += n
		if n < j.batchSize {
			return total, nil
		}
	}
}

func (j *Janitor) retentionDays(ctx context.Context) (int, error) {
	aggDays, err := j.daysSetting(ctx, settingRetentionAggregate, 90)
	if err != nil {
		return 0, err
	}
	return aggDays, nil
}

func (j *Janitor) daysSetting(ctx context.Context, key string, fallback int) (int, error) {
	raw, err := j.repo.GetSettingOr(ctx, key, strconv.Itoa(fallback))
	if err != nil {
		return fallback, err
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return fallback, nil
	}
	return n, nil
}
