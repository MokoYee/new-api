package model

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupAdminLogStatsTestDB(t *testing.T) {
	t.Helper()
	originalDB, originalLogDB := DB, LOG_DB
	originalMainType, originalLogType := common.MainDatabaseType(), common.LogDatabaseType()
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	testName := strings.ReplaceAll(t.Name(), "/", "_")
	mainDB, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s-main?mode=memory&cache=shared", testName)), &gorm.Config{})
	require.NoError(t, err)
	logDB, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s-log?mode=memory&cache=shared", testName)), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, mainDB.AutoMigrate(&UsageDailyStats{}, &UsageSummaryRun{}, &UsageIntradayUserStats{}, &UsageIntradayUserState{}))
	require.NoError(t, logDB.AutoMigrate(&Log{}))
	DB, LOG_DB = mainDB, logDB
	t.Cleanup(func() {
		DB, LOG_DB = originalDB, originalLogDB
		common.SetDatabaseTypes(originalMainType, originalLogType)
		if sqlDB, dbErr := mainDB.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
		if sqlDB, dbErr := logDB.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
}

func TestSumAllUsedQuotaUsesDailySummaryAndRawBoundaryFallbacks(t *testing.T) {
	setupAdminLogStatsTestDB(t)
	today := beginningOfLocalDay(time.Now())
	firstPartialDay := today.AddDate(0, 0, -5)
	summarizedDay := today.AddDate(0, 0, -4)
	missingDay := today.AddDate(0, 0, -3)
	lastPartialDay := today.AddDate(0, 0, -2)
	filter := usageQuotaFilter{
		modelName: "summary-model",
		username:  "summary-user",
		tokenName: "summary-token",
		channel:   91,
		group:     "summary-group",
	}

	for _, day := range []time.Time{firstPartialDay, summarizedDay, lastPartialDay} {
		require.NoError(t, DB.Create(&UsageSummaryRun{StatDate: day.Format("2006-01-02"), Status: UsageSummaryStatusSuccess}).Error)
	}
	for _, row := range []UsageDailyStats{
		{StatDate: firstPartialDay.Format("2006-01-02"), UsernameSnapshot: filter.username, TokenNameSnapshot: filter.tokenName, ChannelId: filter.channel, ModelName: filter.modelName, GroupName: filter.group, GrossQuota: 1000},
		{StatDate: summarizedDay.Format("2006-01-02"), UsernameSnapshot: filter.username, TokenNameSnapshot: filter.tokenName, ChannelId: filter.channel, ModelName: filter.modelName, GroupName: filter.group, GrossQuota: 100},
		{StatDate: lastPartialDay.Format("2006-01-02"), UsernameSnapshot: filter.username, TokenNameSnapshot: filter.tokenName, ChannelId: filter.channel, ModelName: filter.modelName, GroupName: filter.group, GrossQuota: 1000},
	} {
		require.NoError(t, DB.Create(&row).Error)
	}
	require.NoError(t, LOG_DB.Create(&[]Log{
		{CreatedAt: firstPartialDay.Add(13 * time.Hour).Unix(), Type: LogTypeConsume, Username: filter.username, TokenName: filter.tokenName, ChannelId: filter.channel, ModelName: filter.modelName, Group: filter.group, Quota: 10},
		// 已成功汇总的完整日期不得再次累加原始日志。
		{CreatedAt: summarizedDay.Add(time.Hour).Unix(), Type: LogTypeConsume, Username: filter.username, TokenName: filter.tokenName, ChannelId: filter.channel, ModelName: filter.modelName, Group: filter.group, Quota: 999},
		// 缺少成功汇总记录的完整日期必须回退原始日志。
		{CreatedAt: missingDay.Add(time.Hour).Unix(), Type: LogTypeConsume, Username: filter.username, TokenName: filter.tokenName, ChannelId: filter.channel, ModelName: filter.modelName, Group: filter.group, Quota: 20},
		{CreatedAt: lastPartialDay.Add(time.Hour).Unix(), Type: LogTypeConsume, Username: filter.username, TokenName: filter.tokenName, ChannelId: filter.channel, ModelName: filter.modelName, Group: filter.group, Quota: 30},
	}).Error)

	quota, err := sumAllUsedQuota(
		context.Background(),
		firstPartialDay.Add(12*time.Hour).Unix(),
		lastPartialDay.Add(12*time.Hour).Unix(),
		filter,
	)
	require.NoError(t, err)
	assert.EqualValues(t, 160, quota)
}

func TestSumAllUsedQuotaCombinesHistoricalDailyIntradayAndRawTail(t *testing.T) {
	setupAdminLogStatsTestDB(t)
	today := beginningOfLocalDay(time.Now())
	yesterday := today.AddDate(0, 0, -1)
	asOf := today.Add(5 * time.Minute).Unix()
	filter := usageQuotaFilter{modelName: "hybrid-model", username: "hybrid-user"}

	require.NoError(t, DB.Create(&UsageSummaryRun{
		StatDate: yesterday.Format("2006-01-02"), Status: UsageSummaryStatusSuccess,
	}).Error)
	require.NoError(t, DB.Create(&UsageDailyStats{
		StatDate: yesterday.Format("2006-01-02"), UsernameSnapshot: filter.username,
		ModelName: filter.modelName, GrossQuota: 100,
	}).Error)
	require.NoError(t, DB.Create(&[]UsageIntradayUserStats{
		{
			BucketStart: today.Unix(), DimensionHash: "today", StatDate: today.Format("2006-01-02"),
			UsernameSnapshot: filter.username, ModelName: filter.modelName, GrossQuota: 40,
		},
		{
			BucketStart: yesterday.Unix(), DimensionHash: "stale", StatDate: yesterday.Format("2006-01-02"),
			UsernameSnapshot: filter.username, ModelName: filter.modelName, GrossQuota: 900,
		},
	}).Error)
	require.NoError(t, SaveUsageIntradayUserState(context.Background(), today.Format("2006-01-02"), asOf))
	require.NoError(t, LOG_DB.Create(&[]Log{
		// 水位之前的日志已经进入日内汇总，不得重复累计。
		{CreatedAt: today.Add(time.Minute).Unix(), Type: LogTypeConsume, Username: filter.username, ModelName: filter.modelName, Quota: 999},
		{CreatedAt: asOf + 1, Type: LogTypeConsume, Username: filter.username, ModelName: filter.modelName, Quota: 10},
	}).Error)

	quota, err := sumAllUsedQuota(
		context.Background(), yesterday.Unix(), today.AddDate(0, 0, 1).Add(-time.Second).Unix(), filter,
	)
	require.NoError(t, err)
	assert.EqualValues(t, 150, quota)
}

func TestUserAndManagedQuotaStatsKeepUserIdScopeAcrossDailyAndRawData(t *testing.T) {
	setupAdminLogStatsTestDB(t)
	today := beginningOfLocalDay(time.Now())
	summarizedDay := today.AddDate(0, 0, -3)
	missingDay := today.AddDate(0, 0, -2)
	modelName := "scoped-model"
	require.NoError(t, DB.Create(&UsageSummaryRun{
		StatDate: summarizedDay.Format("2006-01-02"), Status: UsageSummaryStatusSuccess,
	}).Error)
	require.NoError(t, DB.Create(&[]UsageDailyStats{
		{StatDate: summarizedDay.Format("2006-01-02"), UserId: 101, UsernameSnapshot: "user-a", ModelName: modelName, GrossQuota: 40},
		{StatDate: summarizedDay.Format("2006-01-02"), UserId: 202, UsernameSnapshot: "user-b", ModelName: modelName, GrossQuota: 400},
	}).Error)
	require.NoError(t, LOG_DB.Create(&[]Log{
		{CreatedAt: missingDay.Add(time.Hour).Unix(), UserId: 101, Username: "user-a", Type: LogTypeConsume, ModelName: modelName, Quota: 10},
		{CreatedAt: missingDay.Add(time.Hour).Unix(), UserId: 202, Username: "user-b", Type: LogTypeConsume, ModelName: modelName, Quota: 100},
		{CreatedAt: time.Now().Unix(), UserId: 101, Username: "renamed-user-a", Type: LogTypeConsume, ModelName: modelName, Quota: 7, PromptTokens: 3, CompletionTokens: 4},
		{CreatedAt: time.Now().Unix(), UserId: 202, Username: "user-b", Type: LogTypeConsume, ModelName: modelName, Quota: 70, PromptTokens: 30, CompletionTokens: 40},
	}).Error)
	startTimestamp := summarizedDay.Unix()
	endTimestamp := missingDay.AddDate(0, 0, 1).Add(-time.Second).Unix()

	userStat, err := SumUserUsedQuota(
		context.Background(), 101, LogTypeUnknown, startTimestamp, endTimestamp, modelName, "", 0, "",
	)
	require.NoError(t, err)
	assert.EqualValues(t, 50, userStat.Quota)

	managedStat, err := SumManagedUsedQuota(
		context.Background(), []int{101, 202}, startTimestamp, endTimestamp, modelName, "", "", "",
	)
	require.NoError(t, err)
	assert.EqualValues(t, 550, managedStat.Quota)
	assert.Equal(t, 2, managedStat.Rpm)
	assert.Equal(t, 77, managedStat.Tpm)

	// 用户改名后，ID 过滤仍应命中历史汇总和原始日志；用户名不能叠加成第二个限制条件。
	adminStat, err := SumAllUsedQuotaByUserID(
		context.Background(), 101, LogTypeUnknown, startTimestamp, endTimestamp, modelName, "", 0, "",
	)
	require.NoError(t, err)
	assert.EqualValues(t, 50, adminStat.Quota)
	assert.Equal(t, 1, adminStat.Rpm)
	assert.Equal(t, 7, adminStat.Tpm)

	managedRenamedStat, err := SumManagedUsedQuota(
		context.Background(), []int{101}, startTimestamp, endTimestamp, modelName, "user-b", "", "",
	)
	require.NoError(t, err)
	assert.EqualValues(t, 50, managedRenamedStat.Quota)
	assert.Equal(t, 1, managedRenamedStat.Rpm)
	assert.Equal(t, 7, managedRenamedStat.Tpm)

	invisibleStat, err := SumManagedUsedQuotaByUserID(
		context.Background(), []int{101}, 202, startTimestamp, endTimestamp, modelName, "", "",
	)
	require.NoError(t, err)
	assert.Zero(t, invisibleStat.Quota)
}
