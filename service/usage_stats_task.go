package service

import (
	"context"
	"fmt"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/google/uuid"
)

const (
	usageStatsLockKey              = "usage_summary:daily:lock"
	usageStatsDBLeaseName          = "resource:usage_stats"
	usageStatsLockTTL              = 30 * time.Minute
	usageStatsDefaultDateInterval  = 2 * time.Second
	usageStatsMaxDateInterval      = 10 * time.Second
	usageStatsLockRefreshThreshold = 1
	usageStatsDailyDefaultHour     = 0
	usageStatsDailyDefaultMinute   = 0
)

var (
	usageStatsTaskOnce           sync.Once
	usageStatsTaskRunning        atomic.Bool
	usageStatsDailyBootstrapDone = make(chan struct{})
	usageStatsBootstrapDoneOnce  sync.Once
)

func StartUsageStatsDailyTask() {
	usageStatsTaskOnce.Do(func() {
		if !common.IsMasterNode {
			markUsageStatsDailyBootstrapDone()
			return
		}
		if !common.GetEnvOrDefaultBool("USAGE_STATS_ENABLED", true) {
			common.SysLog("usage stats task disabled by USAGE_STATS_ENABLED")
			markUsageStatsDailyBootstrapDone()
			return
		}
		hour, minute := usageStatsDailySchedule()
		gopool.Go(func() {
			logger.LogInfo(context.Background(), fmt.Sprintf("usage stats task started: daily=%02d:%02d", hour, minute))
			func() {
				defer markUsageStatsDailyBootstrapDone()
				runUsageStatsBootstrapOnStart()
			}()
			for {
				next := nextUsageStatsRunAt(hour, minute)
				timer := time.NewTimer(time.Until(next))
				<-timer.C
				runUsageStatsDailyTaskOnce()
			}
		})
	})
}

func usageStatsDailySchedule() (int, int) {
	hour := common.GetEnvOrDefault("USAGE_STATS_DAILY_HOUR", usageStatsDailyDefaultHour)
	minute := common.GetEnvOrDefault("USAGE_STATS_DAILY_MINUTE", usageStatsDailyDefaultMinute)
	if hour < 0 || hour > 23 {
		hour = usageStatsDailyDefaultHour
	}
	if minute < 0 || minute > 59 {
		minute = usageStatsDailyDefaultMinute
	}
	return hour, minute
}

func markUsageStatsDailyBootstrapDone() {
	usageStatsBootstrapDoneOnce.Do(func() {
		close(usageStatsDailyBootstrapDone)
	})
}

func runUsageStatsBootstrapOnStart() {
	if !common.GetEnvOrDefaultBool("USAGE_STATS_BOOTSTRAP_ON_START", true) {
		return
	}
	shouldRun, err := shouldRunUsageStatsBootstrapOnStart()
	if err != nil {
		logger.LogWarn(context.Background(), fmt.Sprintf("usage stats bootstrap check failed: %v", err))
		return
	}
	if !shouldRun {
		return
	}
	logger.LogInfo(context.Background(), "usage stats bootstrap started because successful summary run is missing or stale")
	runUsageStatsDailyTaskOnce()
}

func shouldRunUsageStatsBootstrapOnStart() (bool, error) {
	latestDate, err := model.GetLatestSuccessfulUsageSummaryRunDate()
	if err != nil || latestDate == "" {
		return latestDate == "", err
	}
	latest, err := time.ParseInLocation("2006-01-02", latestDate, time.Local)
	if err != nil {
		return true, nil
	}
	now := time.Now()
	yesterday := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local).AddDate(0, 0, -1)
	return latest.Before(yesterday), nil
}

func runUsageStatsDailyTaskOnce() {
	dates := usageStatsRebuildDates()
	if len(dates) == 0 {
		return
	}
	started := time.Now()
	if err := RebuildUsageStatsForDates(dates, usageStatsOwnerId()); err != nil {
		logger.LogError(context.Background(), fmt.Sprintf("usage stats task failed: %v", err))
		return
	}
	logger.LogInfo(context.Background(), fmt.Sprintf("usage stats task completed: dates=%d elapsed=%s", len(dates), time.Since(started)))
}

func RebuildUsageStatsForDates(dates []time.Time, owner string) error {
	if !usageStatsTaskRunning.CompareAndSwap(false, true) {
		return fmt.Errorf("usage stats task is already running")
	}
	defer usageStatsTaskRunning.Store(false)

	ctx := context.Background()
	lease, locked, err := tryAcquireUsageStatsResourceLease(ctx, owner)
	if err != nil {
		return fmt.Errorf("usage stats task lock failed: %w", err)
	}
	if !locked {
		return fmt.Errorf("usage stats task is locked by another instance")
	}
	runErr := rebuildUsageStatsDatesWithLock(lease.Context(), dates, owner)
	leaseErr := lease.Close()
	if runErr != nil {
		return runErr
	}
	return leaseErr
}

func StartUsageStatsRebuildForDates(dates []time.Time, owner string) error {
	return startUsageStatsMaintenanceForDates(dates, owner, "rebuild", rebuildUsageStatsDatesWithLock)
}

func StartUsageStatsRepriceForDates(dates []time.Time, owner string) error {
	return startUsageStatsMaintenanceForDates(dates, owner, "cost refresh", repriceUsageStatsDatesWithLock)
}

func startUsageStatsMaintenanceForDates(
	dates []time.Time,
	owner string,
	operation string,
	run func(context.Context, []time.Time, string) error,
) error {
	if len(dates) == 0 {
		return nil
	}
	if !usageStatsTaskRunning.CompareAndSwap(false, true) {
		return fmt.Errorf("usage stats task is already running")
	}
	ctx := context.Background()
	lease, locked, err := tryAcquireUsageStatsResourceLease(ctx, owner)
	if err != nil {
		usageStatsTaskRunning.Store(false)
		return fmt.Errorf("usage stats task lock failed: %w", err)
	}
	if !locked {
		usageStatsTaskRunning.Store(false)
		return fmt.Errorf("usage stats task is locked by another instance")
	}
	gopool.Go(func() {
		defer usageStatsTaskRunning.Store(false)
		started := time.Now()
		if err := run(lease.Context(), dates, owner); err != nil {
			_ = lease.Close()
			logger.LogError(ctx, fmt.Sprintf("manual usage stats %s failed: %v", operation, err))
			return
		}
		if err := lease.Close(); err != nil {
			logger.LogError(ctx, fmt.Sprintf("manual usage stats %s lock failed: %v", operation, err))
			return
		}
		logger.LogInfo(ctx, fmt.Sprintf("manual usage stats %s completed: dates=%d elapsed=%s", operation, len(dates), time.Since(started)))
	})
	return nil
}

func rebuildUsageStatsDatesWithLock(ctx context.Context, dates []time.Time, owner string) error {
	return processUsageStatsDatesWithLock(ctx, dates, owner, usageStatsDateInterval(), func(ctx context.Context, date time.Time) error {
		return model.RebuildUsageDailyStatsForDateWithContext(ctx, date, owner)
	})
}

func repriceUsageStatsDatesWithLock(ctx context.Context, dates []time.Time, owner string) error {
	return processUsageStatsDatesWithLock(ctx, dates, owner, 0, model.RepriceUsageDailyStatsForDateWithContext)
}

func processUsageStatsDatesWithLock(
	ctx context.Context,
	dates []time.Time,
	owner string,
	interval time.Duration,
	processDate func(context.Context, time.Time) error,
) error {
	for i, date := range dates {
		locked, err := refreshUsageStatsLock(ctx, owner)
		if err != nil {
			return fmt.Errorf("usage stats task lock refresh failed: %w", err)
		} else if !locked {
			return fmt.Errorf("usage stats task lock lost")
		}
		if err := processDate(ctx, date); err != nil {
			return err
		}
		if i < len(dates)-1 && interval > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(interval):
			}
		}
	}
	return nil
}

func usageStatsRebuildDates() []time.Time {
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	rebuildDays := common.GetEnvOrDefault("USAGE_STATS_REBUILD_DAYS", 3)
	if rebuildDays < 1 {
		rebuildDays = 1
	}
	if rebuildDays > 31 {
		rebuildDays = 31
	}
	dates := make([]time.Time, 0, rebuildDays+31)
	for i := rebuildDays; i >= 1; i-- {
		dates = append(dates, today.AddDate(0, 0, -i))
	}
	bootstrapDays := usageStatsBootstrapDays(rebuildDays)
	bootstrapStart := today.AddDate(0, 0, -bootstrapDays)
	latestDate, latestErr := model.GetLatestSuccessfulUsageSummaryRunDate()
	if latestErr == nil && latestDate == "" {
		for d := bootstrapStart; d.Before(today); d = d.AddDate(0, 0, 1) {
			dates = append(dates, d)
		}
	} else if latestErr == nil {
		latest, err := time.ParseInLocation("2006-01-02", latestDate, time.Local)
		if err == nil {
			start := latest.AddDate(0, 0, 1)
			if start.Before(bootstrapStart) {
				start = bootstrapStart
			}
			for d := start; d.Before(today); d = d.AddDate(0, 0, 1) {
				dates = append(dates, d)
			}
		}
	}
	if today.Day() == 1 && common.GetEnvOrDefaultBool("USAGE_STATS_MONTHLY_REBUILD_ENABLED", true) {
		lastMonthStart := today.AddDate(0, -1, 0)
		for d := lastMonthStart; d.Before(today); d = d.AddDate(0, 0, 1) {
			dates = append(dates, d)
		}
	}
	return normalizeUsageStatsTaskDates(dates)
}

func usageStatsBootstrapDays(rebuildDays int) int {
	bootstrapDays := common.GetEnvOrDefault("USAGE_STATS_BOOTSTRAP_DAYS", 90)
	if bootstrapDays < rebuildDays {
		return rebuildDays
	}
	if bootstrapDays > 366 {
		return 366
	}
	return bootstrapDays
}

func nextUsageStatsRunAt(hour, minute int) time.Time {
	now := time.Now()
	next := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, time.Local)
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

func usageStatsDateInterval() time.Duration {
	intervalMs := common.GetEnvOrDefault("USAGE_STATS_DATE_INTERVAL_MS", int(usageStatsDefaultDateInterval/time.Millisecond))
	if intervalMs < 0 {
		intervalMs = 0
	}
	interval := time.Duration(intervalMs) * time.Millisecond
	if interval > usageStatsMaxDateInterval {
		return usageStatsMaxDateInterval
	}
	return interval
}

func normalizeUsageStatsTaskDates(dates []time.Time) []time.Time {
	seen := make(map[string]time.Time)
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	for _, date := range dates {
		normalized := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.Local)
		if !normalized.Before(today) {
			continue
		}
		seen[normalized.Format("2006-01-02")] = normalized
	}
	keys := make([]string, 0, len(seen))
	for key := range seen {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]time.Time, 0, len(keys))
	for _, key := range keys {
		result = append(result, seen[key])
	}
	return result
}

func usageStatsOwnerId() string {
	node := stringsOrDefault(common.NodeName, os.Getenv("HOSTNAME"), "unknown")
	return node + ":" + uuid.NewString()
}

func stringsOrDefault(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func acquireUsageStatsLock(ctx context.Context, owner string) (bool, error) {
	redisLocked := false
	if common.RedisEnabled {
		if common.RDB == nil {
			return false, fmt.Errorf("usage stats Redis lock is enabled but client is unavailable")
		}
		locked, err := common.RDB.SetNX(ctx, usageStatsLockKey, owner, usageStatsLockTTL).Result()
		if err != nil {
			return false, err
		} else if !locked {
			return false, nil
		} else {
			redisLocked = true
		}
	}
	locked, err := model.AcquireNamedLease(ctx, usageStatsDBLeaseName, owner, usageStatsLockTTL)
	if err != nil || !locked {
		if redisLocked {
			releaseUsageStatsRedisLock(ctx, owner)
		}
		return locked, err
	}
	return true, nil
}

func refreshUsageStatsLock(ctx context.Context, owner string) (bool, error) {
	locked, err := model.RenewNamedLease(ctx, usageStatsDBLeaseName, owner, usageStatsLockTTL)
	if err != nil || !locked {
		return locked, err
	}
	if !common.RedisEnabled {
		return true, nil
	}
	if common.RDB == nil {
		return false, fmt.Errorf("usage stats Redis lock is enabled but client is unavailable")
	}
	const script = `
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("EXPIRE", KEYS[1], ARGV[2])
end
return 0
`
	result, err := common.RDB.Eval(ctx, script, []string{usageStatsLockKey}, owner, int(usageStatsLockTTL.Seconds())).Int()
	if err != nil {
		return false, err
	}
	return result == usageStatsLockRefreshThreshold, nil
}

func releaseUsageStatsLock(ctx context.Context, owner string) {
	if err := model.ReleaseNamedLease(ctx, usageStatsDBLeaseName, owner); err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("usage stats database lease release failed: %v", err))
	}
	releaseUsageStatsRedisLock(ctx, owner)
}

func releaseUsageStatsRedisLock(ctx context.Context, owner string) {
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	const script = `
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0
`
	if err := common.RDB.Eval(ctx, script, []string{usageStatsLockKey}, owner).Err(); err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("usage stats task unlock failed: %v", err))
	}
}
