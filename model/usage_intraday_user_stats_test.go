package model

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func prepareUsageIntradayTestTables(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.AutoMigrate(&UsageIntradayUserStats{}, &UsageIntradayUserState{}, &SeedanceTaskLog{}))
	require.NoError(t, DB.Exec("DELETE FROM usage_intraday_user_stats").Error)
	require.NoError(t, DB.Exec("DELETE FROM usage_intraday_user_states").Error)
}

func TestRebuildUsageIntradayUserStatsBucketIsIdempotent(t *testing.T) {
	prepareUsageIntradayTestTables(t)
	bucketStart := time.Date(2031, 2, 3, 10, 0, 0, 0, time.Local)
	bucketEnd := bucketStart.Add(5 * time.Minute)
	require.NoError(t, LOG_DB.Where("created_at >= ? AND created_at < ?", bucketStart.Unix(), bucketEnd.Unix()).Delete(&Log{}).Error)

	other := common.MapToJsonStr(map[string]any{
		"upstream_model_name":      "gpt-upstream",
		"billing_source":           "wallet",
		"cache_tokens":             5,
		"cache_creation_tokens":    3,
		"cache_creation_tokens_5m": 2,
		"audio_input":              7,
		"image_output":             11,
		"frt":                      12.6,
	})
	logs := []Log{
		{
			UserId: 41, Username: "alice", CreatedAt: bucketStart.Add(time.Minute).Unix(), Type: LogTypeConsume,
			PromptTokens: 20, CompletionTokens: 10, Quota: 100, UseTime: 4, IsStream: true,
			ChannelId: 7, TokenId: 9, TokenName: "primary", ModelName: "gpt-test", Group: "default", Other: other,
		},
		{
			UserId: 41, Username: "alice", CreatedAt: bucketStart.Add(2 * time.Minute).Unix(), Type: LogTypeRefund,
			Quota: 20, IsStream: true, ChannelId: 7, TokenId: 9, TokenName: "primary",
			ModelName: "gpt-test", Group: "default", Other: other,
		},
		{
			UserId: 41, CreatedAt: bucketEnd.Unix(), Type: LogTypeConsume, Quota: 999,
		},
	}
	require.NoError(t, LOG_DB.Create(&logs).Error)

	for range 2 {
		rowCount, err := RebuildUsageIntradayUserStatsBucket(context.Background(), bucketStart, bucketEnd)
		require.NoError(t, err)
		assert.Equal(t, 1, rowCount)
	}

	var rows []UsageIntradayUserStats
	require.NoError(t, DB.Where("bucket_start = ?", bucketStart.Unix()).Find(&rows).Error)
	require.Len(t, rows, 1)
	row := rows[0]
	assert.EqualValues(t, 1, row.RequestCount)
	assert.EqualValues(t, 1, row.StreamCount)
	assert.EqualValues(t, 20, row.PromptTokens)
	assert.EqualValues(t, 10, row.CompletionTokens)
	assert.EqualValues(t, 30, row.TotalTokens)
	assert.EqualValues(t, 5, row.CacheReadTokens)
	assert.EqualValues(t, 3, row.CacheWriteTokens)
	assert.EqualValues(t, 2, row.CacheWrite5mTokens)
	assert.EqualValues(t, 7, row.AudioInputTokens)
	assert.EqualValues(t, 11, row.ImageOutputTokens)
	assert.EqualValues(t, 100, row.GrossQuota)
	assert.EqualValues(t, 20, row.RefundQuota)
	assert.EqualValues(t, 80, row.NetQuota)
	assert.EqualValues(t, 13, row.FirstResponseTimeSum)
}

func TestRebuildUsageIntradayUserStatsCountsTaskSettlementAsAmountOnly(t *testing.T) {
	prepareUsageIntradayTestTables(t)
	bucketStart := time.Date(2031, 2, 3, 11, 0, 0, 0, time.Local)
	bucketEnd := bucketStart.Add(5 * time.Minute)
	require.NoError(t, LOG_DB.Where("created_at >= ? AND created_at < ?", bucketStart.Unix(), bucketEnd.Unix()).Delete(&Log{}).Error)
	require.NoError(t, LOG_DB.Create(&[]Log{
		{
			UserId: 41, CreatedAt: bucketStart.Add(time.Minute).Unix(), Type: LogTypeConsume,
			PromptTokens: 20, CompletionTokens: 10, Quota: 100, UseTime: 4,
			ChannelId: 7, TokenId: 9, ModelName: "dreamina-seedance-2-0", Group: "default",
			Other: `{"is_task":true,"task_id":"task-1","cache_tokens":5}`,
		},
		{
			UserId: 41, CreatedAt: bucketStart.Add(2 * time.Minute).Unix(), Type: LogTypeConsume,
			PromptTokens: 200, CompletionTokens: 100, Quota: 20, UseTime: 40,
			ChannelId: 7, TokenId: 9, ModelName: "dreamina-seedance-2-0", Group: "default",
			Other: `{"task_id":"task-1","pre_consumed_quota":100,"actual_quota":120,"cache_tokens":50}`,
		},
	}).Error)

	rowCount, err := RebuildUsageIntradayUserStatsBucket(context.Background(), bucketStart, bucketEnd)
	require.NoError(t, err)
	assert.Equal(t, 1, rowCount)
	var row UsageIntradayUserStats
	require.NoError(t, DB.Where("bucket_start = ?", bucketStart.Unix()).First(&row).Error)
	assert.EqualValues(t, 1, row.RequestCount)
	assert.EqualValues(t, 20, row.PromptTokens)
	assert.EqualValues(t, 10, row.CompletionTokens)
	assert.EqualValues(t, 30, row.TotalTokens)
	assert.EqualValues(t, 5, row.CacheReadTokens)
	assert.EqualValues(t, 4, row.UseTimeSum)
	assert.EqualValues(t, 120, row.GrossQuota)
	assert.EqualValues(t, 120, row.NetQuota)
}

func TestRebuildUsageIntradayUserStatsUsesSeedanceTaskLogForActualTokens(t *testing.T) {
	prepareUsageIntradayTestTables(t)
	require.NoError(t, DB.AutoMigrate(&SeedanceTaskLog{}))
	bucketStart := time.Date(2040, 2, 3, 11, 30, 0, 0, time.Local)
	bucketEnd := bucketStart.Add(5 * time.Minute)
	const taskLogID = 940004

	require.NoError(t, DB.Where("id = ?", taskLogID).Delete(&SeedanceTaskLog{}).Error)
	require.NoError(t, LOG_DB.Where("created_at >= ? AND created_at < ?", bucketStart.Unix(), bucketEnd.Unix()).Delete(&Log{}).Error)
	t.Cleanup(func() {
		_ = DB.Where("id = ?", taskLogID).Delete(&SeedanceTaskLog{}).Error
		_ = LOG_DB.Where("created_at >= ? AND created_at < ?", bucketStart.Unix(), bucketEnd.Unix()).Delete(&Log{}).Error
	})

	require.NoError(t, LOG_DB.Create(&Log{
		UserId: 102, CreatedAt: bucketStart.Add(time.Minute).Unix(), Type: LogTypeConsume,
		TokenName: "seedance-token", ModelName: "doubao-seedance-2-0", Quota: 100,
		ChannelId: 8, TokenId: 202, Group: "default", RequestId: "request-intraday-usage",
		Other: `{"is_task":true,"task_id":"task-intraday-usage"}`,
	}).Error)
	require.NoError(t, DB.Create(&SeedanceTaskLog{
		ID: taskLogID, TaskID: "task-intraday-usage", Platform: seedanceTaskPlatforms[0], UserID: 102,
		Username: "seedance-user", Group: "default", TokenID: 202, TokenName: "seedance-token",
		ChannelID: 8, ModelName: "different-task-snapshot-model", Status: TaskStatusSuccess,
		RequestID:  "request-intraday-usage",
		SubmitTime: bucketStart.Add(time.Minute).Unix(), CompletionTokens: 108900, TotalTokens: 108900,
	}).Error)
	usageLogs, err := GetSeedanceTaskUsageLogs(bucketStart.Unix(), bucketEnd.Unix())
	require.NoError(t, err)
	require.Len(t, usageLogs, 1)
	assert.Equal(t, "request-intraday-usage", usageLogs[0].RequestID)

	rows, err := aggregateUsageIntradayUserBucket(context.Background(), bucketStart, bucketEnd)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.EqualValues(t, 1, rows[0].RequestCount)
	assert.Equal(t, "doubao-seedance-2-0", rows[0].ModelName)
	assert.Zero(t, rows[0].PromptTokens)
	assert.EqualValues(t, 108900, rows[0].CompletionTokens)
	assert.EqualValues(t, 108900, rows[0].TotalTokens)
	assert.EqualValues(t, 100, rows[0].NetQuota)
}

func TestUsageIntradayUserStatsQueryHonorsGroupingAndFilters(t *testing.T) {
	prepareUsageIntradayTestTables(t)
	statDate := "2032-04-05"
	require.NoError(t, DB.Where("id = ?", 601).Delete(&User{}).Error)
	require.NoError(t, DB.Create(&User{Id: 601, Username: "query-user", Remark: "finance-owner"}).Error)
	rows := []UsageIntradayUserStats{
		{BucketStart: 1, StatDate: statDate, UserId: 601, UsernameSnapshot: "query-user", TokenId: 1, TokenNameSnapshot: "a", ModelName: "gpt-a", NetQuota: 30, RequestCount: 1},
		{BucketStart: 2, StatDate: statDate, UserId: 601, UsernameSnapshot: "query-user", TokenId: 2, TokenNameSnapshot: "b", ModelName: "gpt-b", NetQuota: 70, RequestCount: 2},
		{BucketStart: 3, StatDate: statDate, UserId: 602, UsernameSnapshot: "other", TokenId: 3, ModelName: "gpt-c", NetQuota: 900, RequestCount: 9},
	}
	require.NoError(t, DB.Create(&rows).Error)

	query := UsageStatsQuery{
		StartDate:  statDate,
		EndDate:    statDate,
		GroupBy:    UsageStatsGroupByUser,
		UserRemark: "finance",
	}
	grouped, total, err := GetUsageIntradayUserStatsPage(context.Background(), query, 0, 100)
	require.NoError(t, err)
	require.Len(t, grouped, 1)
	assert.EqualValues(t, 1, total)
	assert.EqualValues(t, 601, grouped[0].UserId)
	assert.EqualValues(t, 3, grouped[0].RequestCount)
	assert.EqualValues(t, 100, grouped[0].NetQuota)
	assert.Equal(t, "finance-owner", grouped[0].UserRemark)
	totals, err := GetUsageIntradayUserStatsTotals(context.Background(), query)
	require.NoError(t, err)
	assert.EqualValues(t, 3, totals.RequestCount)
	assert.EqualValues(t, 100, totals.NetQuota)

	query.GroupBy = UsageStatsGroupByDetail
	details, total, err := GetUsageIntradayUserStatsPage(context.Background(), query, 0, 100)
	require.NoError(t, err)
	assert.Len(t, details, 2)
	assert.EqualValues(t, 2, total)
}

func TestRebuildUsageIntradayUserStatsKeepsCaseDistinctDimensions(t *testing.T) {
	prepareUsageIntradayTestTables(t)
	bucketStart := time.Date(2032, 5, 6, 9, 0, 0, 0, time.Local)
	bucketEnd := bucketStart.Add(5 * time.Minute)
	require.NoError(t, LOG_DB.Where("created_at >= ? AND created_at < ?", bucketStart.Unix(), bucketEnd.Unix()).Delete(&Log{}).Error)
	require.NoError(t, LOG_DB.Create(&[]Log{
		{UserId: 77, CreatedAt: bucketStart.Add(time.Minute).Unix(), Type: LogTypeConsume, ModelName: "GPT-4", Quota: 10},
		{UserId: 77, CreatedAt: bucketStart.Add(2 * time.Minute).Unix(), Type: LogTypeConsume, ModelName: "gpt-4", Quota: 20},
	}).Error)

	rowCount, err := RebuildUsageIntradayUserStatsBucket(context.Background(), bucketStart, bucketEnd)
	require.NoError(t, err)
	assert.Equal(t, 2, rowCount)
	var rows []UsageIntradayUserStats
	require.NoError(t, DB.Where("bucket_start = ?", bucketStart.Unix()).Order("model_name asc").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.NotEqual(t, rows[0].DimensionHash, rows[1].DimensionHash)
	assert.ElementsMatch(t, []string{"GPT-4", "gpt-4"}, []string{rows[0].ModelName, rows[1].ModelName})
}

func TestSaveUsageIntradayUserStateNeverMovesBackwardWithinDay(t *testing.T) {
	prepareUsageIntradayTestTables(t)
	ctx := context.Background()
	require.NoError(t, SaveUsageIntradayUserState(ctx, "2033-01-01", 200))
	require.NoError(t, SaveUsageIntradayUserState(ctx, "2033-01-01", 100))
	state, err := GetUsageIntradayUserState(ctx)
	require.NoError(t, err)
	require.NotNil(t, state)
	assert.EqualValues(t, 200, state.AsOf)

	require.NoError(t, SaveUsageIntradayUserState(ctx, "2033-01-02", 50))
	state, err = GetUsageIntradayUserState(ctx)
	require.NoError(t, err)
	assert.Equal(t, "2033-01-02", state.StatDate)
	assert.EqualValues(t, 50, state.AsOf)
}
