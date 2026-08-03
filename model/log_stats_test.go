package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSumUsedQuotaCombinesIntradayAggregateAndRawTail(t *testing.T) {
	prepareUsageIntradayTestTables(t)
	now := time.Now()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	asOf := todayStart.Add(time.Second).Unix()
	modelName := "log-stat-hybrid-model"
	username := "log-stat-hybrid-user"
	tokenName := "log-stat-hybrid-token"
	group := "log-stat-hybrid-group"
	channel := 9181
	require.NoError(t, LOG_DB.Where("model_name = ?", modelName).Delete(&Log{}).Error)
	t.Cleanup(func() {
		_ = LOG_DB.Where("model_name = ?", modelName).Delete(&Log{}).Error
	})

	require.NoError(t, DB.Create(&UsageIntradayUserStats{
		BucketStart:       todayStart.Unix(),
		DimensionHash:     "log-stat-hybrid",
		StatDate:          todayStart.Format("2006-01-02"),
		UsernameSnapshot:  username,
		TokenNameSnapshot: tokenName,
		ChannelId:         channel,
		ModelName:         modelName,
		GroupName:         group,
		GrossQuota:        100,
	}).Error)
	require.NoError(t, SaveUsageIntradayUserState(context.Background(), todayStart.Format("2006-01-02"), asOf))
	require.NoError(t, LOG_DB.Create(&[]Log{
		{
			CreatedAt: todayStart.Unix(), Type: LogTypeConsume, Username: username,
			TokenName: tokenName, ModelName: modelName, ChannelId: channel, Group: group, Quota: 999,
		},
		{
			CreatedAt: now.Unix(), Type: LogTypeConsume, Username: username,
			TokenName: tokenName, ModelName: modelName, ChannelId: channel, Group: group,
			Quota: 20, PromptTokens: 3, CompletionTokens: 4,
		},
	}).Error)

	stat, err := SumUsedQuota(
		context.Background(), LogTypeUnknown, todayStart.Unix(), now.Add(time.Hour).Unix(),
		modelName, username, tokenName, channel, group,
	)
	require.NoError(t, err)
	assert.EqualValues(t, 120, stat.Quota)
	assert.Equal(t, 1, stat.Rpm)
	assert.Equal(t, 7, stat.Tpm)
}

func TestSumUsedQuotaFallsBackToRawLogsWithoutIntradayWatermark(t *testing.T) {
	prepareUsageIntradayTestTables(t)
	now := time.Now()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	modelName := "log-stat-fallback-model"
	username := "log-stat-fallback-user"
	tokenName := "log-stat-fallback-token"
	group := "log-stat-fallback-group"
	channel := 9182
	require.NoError(t, LOG_DB.Where("model_name = ?", modelName).Delete(&Log{}).Error)
	t.Cleanup(func() {
		_ = LOG_DB.Where("model_name = ?", modelName).Delete(&Log{}).Error
	})
	require.NoError(t, LOG_DB.Create(&[]Log{
		{
			CreatedAt: todayStart.Unix(), Type: LogTypeConsume, Username: username,
			TokenName: tokenName, ModelName: modelName, ChannelId: channel, Group: group, Quota: 10,
		},
		{
			CreatedAt: now.Unix(), Type: LogTypeConsume, Username: username,
			TokenName: tokenName, ModelName: modelName, ChannelId: channel, Group: group, Quota: 20,
		},
	}).Error)

	stat, err := SumUsedQuota(
		context.Background(), LogTypeUnknown, todayStart.Unix(), now.Add(time.Hour).Unix(),
		modelName, username, tokenName, channel, group,
	)
	require.NoError(t, err)
	assert.EqualValues(t, 30, stat.Quota)
}

func TestSumUsedQuotaKeepsPartialDayRangesOnRawLogs(t *testing.T) {
	prepareUsageIntradayTestTables(t)
	now := time.Now()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	asOf := todayStart.Add(time.Second).Unix()
	modelName := "log-stat-partial-model"
	username := "log-stat-partial-user"
	require.NoError(t, LOG_DB.Where("model_name = ?", modelName).Delete(&Log{}).Error)
	t.Cleanup(func() {
		_ = LOG_DB.Where("model_name = ?", modelName).Delete(&Log{}).Error
	})
	require.NoError(t, DB.Create(&UsageIntradayUserStats{
		BucketStart:      todayStart.Unix(),
		DimensionHash:    "log-stat-partial",
		StatDate:         todayStart.Format("2006-01-02"),
		UsernameSnapshot: username,
		ModelName:        modelName,
		GrossQuota:       100,
	}).Error)
	require.NoError(t, SaveUsageIntradayUserState(context.Background(), todayStart.Format("2006-01-02"), asOf))
	require.NoError(t, LOG_DB.Create(&Log{
		CreatedAt: now.Unix(), Type: LogTypeConsume, Username: username, ModelName: modelName, Quota: 20,
	}).Error)

	stat, err := SumUsedQuota(
		context.Background(), LogTypeUnknown, todayStart.Add(time.Second).Unix(), now.Add(time.Hour).Unix(),
		modelName, username, "", 0, "",
	)
	require.NoError(t, err)
	assert.EqualValues(t, 20, stat.Quota)
}
