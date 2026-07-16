package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/bytedance/gopkg/util/gopool"
)

const (
	usageIntradayBucketDuration = 5 * time.Minute
	usageIntradayRepairBuckets  = 3
)

var usageIntradayTaskOnce sync.Once

type usageIntradayRunResult struct {
	BucketCount int
	RowCount    int
	StartedAt   int64
	AsOf        int64
}

// StartUsageIntradayUserStatsTask 对齐五分钟边界执行，并根据持久化连续水位补齐停机缺口。
func StartUsageIntradayUserStatsTask() {
	usageIntradayTaskOnce.Do(func() {
		if !common.IsMasterNode || !common.GetEnvOrDefaultBool("USAGE_INTRADAY_STATS_ENABLED", true) {
			return
		}
		gopool.Go(func() {
			logger.LogInfo(context.Background(), "intraday user usage task started: interval=5m")
			<-usageStatsDailyBootstrapDone
			runUsageIntradayUserStatsOnce(time.Now())
			for {
				next := nextUsageIntradayBoundary(time.Now())
				timer := time.NewTimer(time.Until(next))
				<-timer.C
				runUsageIntradayUserStatsOnce(next)
			}
		})
	})
}

func nextUsageIntradayBoundary(now time.Time) time.Time {
	nextUnix := (now.Unix()/int64(usageIntradayBucketDuration.Seconds()) + 1) * int64(usageIntradayBucketDuration.Seconds())
	return time.Unix(nextUnix, 0).In(time.Local)
}

func usageIntradayBucketStarts(now time.Time, state *model.UsageIntradayUserState) ([]time.Time, time.Time, time.Time) {
	cutoffUnix := now.Unix() - now.Unix()%int64(usageIntradayBucketDuration.Seconds())
	cutoff := time.Unix(cutoffUnix, 0).In(time.Local)
	todayStart := time.Date(cutoff.Year(), cutoff.Month(), cutoff.Day(), 0, 0, 0, 0, time.Local)

	start := todayStart
	if state != nil && state.StatDate == todayStart.Format("2006-01-02") && state.AsOf > 0 {
		start = time.Unix(state.AsOf, 0).In(time.Local).Add(-2 * usageIntradayBucketDuration)
	}
	repairStart := cutoff.Add(-time.Duration(usageIntradayRepairBuckets) * usageIntradayBucketDuration)
	if repairStart.Before(start) {
		start = repairStart
	}
	earliestAllowed := todayStart
	if repairStart.Before(earliestAllowed) {
		earliestAllowed = repairStart
	}
	if start.Before(earliestAllowed) {
		start = earliestAllowed
	}
	if start.After(cutoff) {
		start = repairStart
	}
	startUnix := start.Unix() - start.Unix()%int64(usageIntradayBucketDuration.Seconds())
	start = time.Unix(startUnix, 0).In(time.Local)

	buckets := make([]time.Time, 0, int(cutoff.Sub(start)/usageIntradayBucketDuration))
	for bucketStart := start; bucketStart.Before(cutoff); bucketStart = bucketStart.Add(usageIntradayBucketDuration) {
		buckets = append(buckets, bucketStart)
	}
	return buckets, cutoff, todayStart
}

func runUsageIntradayUserStatsOnce(now time.Time) {
	if shouldYieldUsageIntradayToDaily(now) {
		logger.LogInfo(context.Background(), "intraday user usage task skipped: yielding to daily usage task")
		return
	}
	if !usageStatsTaskRunning.CompareAndSwap(false, true) {
		logger.LogInfo(context.Background(), "intraday user usage task skipped: usage stats resource is busy locally")
		return
	}
	defer usageStatsTaskRunning.Store(false)

	owner := "intraday:" + usageStatsOwnerId()
	lease, locked, err := tryAcquireUsageStatsResourceLease(context.Background(), owner)
	if err != nil {
		logger.LogError(context.Background(), fmt.Sprintf("intraday user usage task lock failed: %v", err))
		return
	}
	if !locked {
		logger.LogInfo(context.Background(), "intraday user usage task skipped: usage stats resource is busy")
		return
	}

	started := time.Now()
	result, runErr := rebuildUsageIntradayUserStats(lease.Context(), now)
	leaseErr := lease.Close()
	if runErr != nil {
		logger.LogError(context.Background(), fmt.Sprintf("intraday user usage task failed: %v", runErr))
		return
	}
	if leaseErr != nil {
		logger.LogError(context.Background(), fmt.Sprintf("intraday user usage task lease failed: %v", leaseErr))
		return
	}
	logger.LogInfo(context.Background(), fmt.Sprintf(
		"intraday user usage task completed: buckets=%d rows=%d as_of=%d elapsed=%s",
		result.BucketCount, result.RowCount, result.AsOf, time.Since(started),
	))
}

func shouldYieldUsageIntradayToDaily(now time.Time) bool {
	if !common.GetEnvOrDefaultBool("USAGE_STATS_ENABLED", true) {
		return false
	}
	hour, minute := usageStatsDailySchedule()
	boundaryUnix := now.Unix() - now.Unix()%int64(usageIntradayBucketDuration.Seconds())
	boundary := time.Unix(boundaryUnix, 0).In(time.Local)
	windowEnd := boundary.Add(usageIntradayBucketDuration)
	for dayOffset := 0; dayOffset <= 1; dayOffset++ {
		day := boundary.AddDate(0, 0, dayOffset)
		scheduled := time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, time.Local)
		if !scheduled.Before(boundary) && !scheduled.After(windowEnd) {
			return true
		}
	}
	return false
}

func rebuildUsageIntradayUserStats(ctx context.Context, now time.Time) (usageIntradayRunResult, error) {
	state, err := model.GetUsageIntradayUserState(ctx)
	if err != nil {
		return usageIntradayRunResult{}, err
	}
	buckets, _, todayStart := usageIntradayBucketStarts(now, state)
	result := usageIntradayRunResult{}
	if state != nil && state.StatDate == todayStart.Format("2006-01-02") {
		result.AsOf = state.AsOf
	}
	if len(buckets) > 0 {
		result.StartedAt = buckets[0].Unix()
	}
	for _, bucketStart := range buckets {
		// 长时间补齐也必须在日报窗口前主动退出，下一轮会从连续水位继续。
		if shouldYieldUsageIntradayToDaily(time.Now()) {
			break
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
		bucketEnd := bucketStart.Add(usageIntradayBucketDuration)
		rowCount, err := model.RebuildUsageIntradayUserStatsBucket(ctx, bucketStart, bucketEnd)
		if err != nil {
			return result, fmt.Errorf("rebuild intraday bucket %s: %w", bucketStart.Format(time.RFC3339), err)
		}
		if err := model.SaveUsageIntradayUserState(ctx, todayStart.Format("2006-01-02"), bucketEnd.Unix()); err != nil {
			return result, fmt.Errorf("advance intraday state for bucket %s: %w", bucketStart.Format(time.RFC3339), err)
		}
		result.BucketCount++
		result.RowCount += rowCount
		if bucketEnd.Unix() > result.AsOf {
			result.AsOf = bucketEnd.Unix()
		}
	}

	cutoffForCleanup := todayStart
	if len(buckets) > 0 && buckets[0].Before(cutoffForCleanup) {
		cutoffForCleanup = buckets[0]
	}
	if err := model.DeleteUsageIntradayUserStatsBefore(ctx, cutoffForCleanup.Unix()); err != nil {
		return result, fmt.Errorf("cleanup intraday user usage: %w", err)
	}
	return result, nil
}
