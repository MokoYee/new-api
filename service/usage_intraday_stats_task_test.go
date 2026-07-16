package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func prepareUsageIntradayServiceTest(t *testing.T) {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(&model.UsageIntradayUserStats{}, &model.UsageIntradayUserState{}))
	require.NoError(t, model.DB.Exec("DELETE FROM usage_intraday_user_stats").Error)
	require.NoError(t, model.DB.Exec("DELETE FROM usage_intraday_user_states").Error)
}

func TestUsageIntradayBucketStartsBackfillsStartupAndDowntime(t *testing.T) {
	now := time.Date(2034, 6, 7, 12, 17, 30, 0, time.Local)
	buckets, cutoff, _ := usageIntradayBucketStarts(now, nil)
	require.NotEmpty(t, buckets)
	assert.Equal(t, time.Date(2034, 6, 7, 0, 0, 0, 0, time.Local), buckets[0])
	assert.Equal(t, time.Date(2034, 6, 7, 12, 15, 0, 0, time.Local), cutoff)

	state := &model.UsageIntradayUserState{
		StatDate: "2034-06-07",
		AsOf:     time.Date(2034, 6, 7, 11, 0, 0, 0, time.Local).Unix(),
	}
	buckets, cutoff, _ = usageIntradayBucketStarts(now, state)
	require.NotEmpty(t, buckets)
	assert.Equal(t, time.Date(2034, 6, 7, 10, 50, 0, 0, time.Local), buckets[0])
	assert.Equal(t, time.Date(2034, 6, 7, 12, 15, 0, 0, time.Local), cutoff)
}

func TestUsageIntradayBucketStartsAtMidnightRepairsPreviousDay(t *testing.T) {
	now := time.Date(2034, 6, 8, 0, 5, 1, 0, time.Local)
	state := &model.UsageIntradayUserState{
		StatDate: "2034-06-08",
		AsOf:     time.Date(2034, 6, 8, 0, 0, 0, 0, time.Local).Unix(),
	}
	buckets, cutoff, _ := usageIntradayBucketStarts(now, state)
	require.Len(t, buckets, 3)
	assert.Equal(t, time.Date(2034, 6, 7, 23, 50, 0, 0, time.Local), buckets[0])
	assert.Equal(t, time.Date(2034, 6, 7, 23, 55, 0, 0, time.Local), buckets[1])
	assert.Equal(t, time.Date(2034, 6, 8, 0, 0, 0, 0, time.Local), buckets[2])
	assert.Equal(t, time.Date(2034, 6, 8, 0, 5, 0, 0, time.Local), cutoff)
}

func TestUsageIntradayYieldsBeforeAndAtDailySchedule(t *testing.T) {
	t.Setenv("USAGE_STATS_ENABLED", "true")
	t.Setenv("USAGE_STATS_DAILY_HOUR", "3")
	t.Setenv("USAGE_STATS_DAILY_MINUTE", "10")
	day := time.Date(2034, 6, 8, 0, 0, 0, 0, time.Local)

	assert.True(t, shouldYieldUsageIntradayToDaily(day.Add(3*time.Hour+5*time.Minute)))
	assert.True(t, shouldYieldUsageIntradayToDaily(day.Add(3*time.Hour+10*time.Minute)))
	assert.False(t, shouldYieldUsageIntradayToDaily(day.Add(3*time.Hour+15*time.Minute)))

	t.Setenv("USAGE_STATS_ENABLED", "false")
	assert.False(t, shouldYieldUsageIntradayToDaily(day.Add(3*time.Hour+10*time.Minute)))
}

func TestDisabledDailyUsageTaskReleasesIntradayBootstrapBarrier(t *testing.T) {
	originalMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Setenv("USAGE_STATS_ENABLED", "false")
	usageStatsTaskOnce = sync.Once{}
	usageStatsBootstrapDoneOnce = sync.Once{}
	usageStatsDailyBootstrapDone = make(chan struct{})
	t.Cleanup(func() {
		common.IsMasterNode = originalMaster
		usageStatsTaskOnce = sync.Once{}
		usageStatsBootstrapDoneOnce = sync.Once{}
		usageStatsDailyBootstrapDone = make(chan struct{})
		markUsageStatsDailyBootstrapDone()
	})

	StartUsageStatsDailyTask()
	select {
	case <-usageStatsDailyBootstrapDone:
	default:
		t.Fatal("disabled daily usage task did not release intraday bootstrap barrier")
	}
}

func TestRebuildUsageIntradayUserStatsContinuesFromPersistedAsOf(t *testing.T) {
	prepareUsageIntradayServiceTest(t)
	dayStart := time.Date(2035, 8, 9, 0, 0, 0, 0, time.Local)
	require.NoError(t, model.LOG_DB.Where("created_at >= ? AND created_at < ?", dayStart.Unix(), dayStart.Add(time.Hour).Unix()).Delete(&model.Log{}).Error)
	logs := []model.Log{
		{UserId: 801, CreatedAt: dayStart.Add(time.Minute).Unix(), Type: model.LogTypeConsume, ModelName: "gpt-a", Quota: 10},
		{UserId: 801, CreatedAt: dayStart.Add(16 * time.Minute).Unix(), Type: model.LogTypeConsume, ModelName: "gpt-a", Quota: 20},
	}
	require.NoError(t, model.LOG_DB.Create(&logs).Error)

	result, err := rebuildUsageIntradayUserStats(context.Background(), dayStart.Add(22*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 4, result.BucketCount)
	state, err := model.GetUsageIntradayUserState(context.Background())
	require.NoError(t, err)
	require.NotNil(t, state)
	assert.Equal(t, dayStart.Add(20*time.Minute).Unix(), state.AsOf)

	require.NoError(t, model.LOG_DB.Create(&model.Log{
		UserId: 801, CreatedAt: dayStart.Add(26 * time.Minute).Unix(), Type: model.LogTypeConsume, ModelName: "gpt-a", Quota: 30,
	}).Error)
	result, err = rebuildUsageIntradayUserStats(context.Background(), dayStart.Add(42*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 6, result.BucketCount)
	state, err = model.GetUsageIntradayUserState(context.Background())
	require.NoError(t, err)
	assert.Equal(t, dayStart.Add(40*time.Minute).Unix(), state.AsOf)

	var totalQuota int64
	require.NoError(t, model.DB.Model(&model.UsageIntradayUserStats{}).
		Where("stat_date = ?", dayStart.Format("2006-01-02")).
		Select("coalesce(sum(net_quota), 0)").Scan(&totalQuota).Error)
	assert.EqualValues(t, 60, totalQuota)
}

func TestUsageStatsLockFallsBackToDatabaseOnlyWhenRedisIsDisabled(t *testing.T) {
	ctx := context.Background()
	require.NoError(t, model.DB.Where("type = ?", usageStatsDBLeaseName).Delete(&model.SystemTaskLock{}).Error)
	originalEnabled := common.RedisEnabled
	originalRDB := common.RDB
	common.RedisEnabled = false
	common.RDB = nil
	t.Cleanup(func() {
		common.RedisEnabled = originalEnabled
		common.RDB = originalRDB
		_ = model.DB.Where("type = ?", usageStatsDBLeaseName).Delete(&model.SystemTaskLock{}).Error
	})

	locked, err := acquireUsageStatsLock(ctx, "owner-a")
	require.NoError(t, err)
	assert.True(t, locked)
	locked, err = acquireUsageStatsLock(ctx, "owner-b")
	require.NoError(t, err)
	assert.False(t, locked)
	releaseUsageStatsLock(ctx, "owner-a")
}

func TestUsageStatsLockFailsClosedWhenConfiguredRedisClientIsUnavailable(t *testing.T) {
	ctx := context.Background()
	require.NoError(t, model.DB.Where("type = ?", usageStatsDBLeaseName).Delete(&model.SystemTaskLock{}).Error)
	originalEnabled := common.RedisEnabled
	originalRDB := common.RDB
	common.RedisEnabled = true
	common.RDB = nil
	t.Cleanup(func() {
		common.RedisEnabled = originalEnabled
		common.RDB = originalRDB
	})

	locked, err := acquireUsageStatsLock(ctx, "owner-a")
	assert.Error(t, err)
	assert.False(t, locked)
	var count int64
	require.NoError(t, model.DB.Model(&model.SystemTaskLock{}).Where("type = ?", usageStatsDBLeaseName).Count(&count).Error)
	assert.Zero(t, count)
}
