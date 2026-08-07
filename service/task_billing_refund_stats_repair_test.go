package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setUserUsedQuota(t *testing.T, userID int, usedQuota int) {
	t.Helper()
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", userID).Update("used_quota", usedQuota).Error)
}

func getUserUsedQuota(t *testing.T, userID int) int {
	t.Helper()
	var user model.User
	require.NoError(t, model.DB.Select("used_quota").Where("id = ?", userID).First(&user).Error)
	return user.UsedQuota
}

func setUserRequestCount(t *testing.T, userID int, requestCount int) {
	t.Helper()
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", userID).Update("request_count", requestCount).Error)
}

func getUserRequestCount(t *testing.T, userID int) int {
	t.Helper()
	var user model.User
	require.NoError(t, model.DB.Select("request_count").Where("id = ?", userID).First(&user).Error)
	return user.RequestCount
}

func setTokenUsedQuota(t *testing.T, tokenID int, usedQuota int) {
	t.Helper()
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", tokenID).Update("used_quota", usedQuota).Error)
}

func setChannelUsedQuota(t *testing.T, channelID int, usedQuota int64) {
	t.Helper()
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channelID).Update("used_quota", usedQuota).Error)
}

func getChannelUsedQuota(t *testing.T, channelID int) int64 {
	t.Helper()
	var channel model.Channel
	require.NoError(t, model.DB.Select("used_quota").Where("id = ?", channelID).First(&channel).Error)
	return channel.UsedQuota
}

func refundAdjustmentAdminInfo(t *testing.T, log *model.Log) map[string]interface{} {
	t.Helper()
	var other map[string]interface{}
	require.NoError(t, common.Unmarshal([]byte(log.Other), &other))
	adminInfo, ok := other["admin_info"].(map[string]interface{})
	require.True(t, ok)
	return adminInfo
}

func TestRecalculateTaskQuotaRefundPreservesUsageTotals(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 81, 81, 81
	const grantedQuota, preConsumedQuota, actualQuota = 10_000, 5_000, 3_000
	seedUser(t, userID, grantedQuota-preConsumedQuota)
	setUserUsedQuota(t, userID, preConsumedQuota)
	setUserRequestCount(t, userID, 1)
	seedToken(t, tokenID, userID, "sk-refund-conservation", grantedQuota-preConsumedQuota)
	setTokenUsedQuota(t, tokenID, preConsumedQuota)
	seedChannel(t, channelID)
	setChannelUsedQuota(t, channelID, preConsumedQuota)

	task := makeTask(userID, channelID, preConsumedQuota, tokenID, BillingSourceWallet, 0)
	RecalculateTaskQuota(ctx, task, actualQuota, "actual usage")

	assert.Equal(t, grantedQuota-actualQuota, getUserQuota(t, userID))
	assert.Equal(t, actualQuota, getUserUsedQuota(t, userID))
	assert.Equal(t, grantedQuota, getUserQuota(t, userID)+getUserUsedQuota(t, userID))
	assert.Equal(t, 1, getUserRequestCount(t, userID))
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))
	assert.Equal(t, grantedQuota-actualQuota, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, actualQuota, getTokenUsedQuota(t, tokenID))

	log := getLastLog(t)
	require.NotNil(t, log)
	adminInfo := refundAdjustmentAdminInfo(t, log)
	assert.Equal(t, true, adminInfo[model.TaskRefundUserStatsAdjustedKey])
	assert.Equal(t, true, adminInfo[model.TaskRefundChannelStatsAdjustedKey])
}

func TestRefundTaskQuotaPreservesGrantedQuotaAndRequestCount(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 82, 82, 82
	const grantedQuota, preConsumedQuota = 10_000, 3_000
	seedUser(t, userID, grantedQuota-preConsumedQuota)
	setUserUsedQuota(t, userID, preConsumedQuota)
	setUserRequestCount(t, userID, 1)
	seedToken(t, tokenID, userID, "sk-full-refund-conservation", 2_000)
	setTokenUsedQuota(t, tokenID, preConsumedQuota)
	seedChannel(t, channelID)
	setChannelUsedQuota(t, channelID, preConsumedQuota)

	task := makeTask(userID, channelID, preConsumedQuota, tokenID, BillingSourceWallet, 0)
	require.NoError(t, model.DB.Create(task).Error)
	require.True(t, RefundTaskQuota(ctx, task, "upstream failed"))

	assert.Equal(t, grantedQuota, getUserQuota(t, userID))
	assert.Zero(t, getUserUsedQuota(t, userID))
	assert.Equal(t, 1, getUserRequestCount(t, userID))
	assert.Zero(t, getChannelUsedQuota(t, channelID))
	assert.Equal(t, 5_000, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTokenUsedQuota(t, tokenID))
}

func TestRefundTaskUsedQuotaDoesNotPartiallyUpdateWithoutUser(t *testing.T) {
	truncate(t)

	const missingUserID, channelID, usedQuota, refundQuota = 404, 84, 3_000, 1_000
	seedChannel(t, channelID)
	setChannelUsedQuota(t, channelID, usedQuota)

	err := model.RefundTaskUsedQuota(missingUserID, channelID, refundQuota)
	require.Error(t, err)
	assert.Equal(t, int64(usedQuota), getChannelUsedQuota(t, channelID))
}

func TestRefundTaskUsedQuotaAllowsDeletedChannel(t *testing.T) {
	truncate(t)

	const userID, deletedChannelID, usedQuota, refundQuota = 84, 404, 3_000, 1_000
	seedUser(t, userID, 10_000)
	setUserUsedQuota(t, userID, usedQuota)

	require.NoError(t, model.RefundTaskUsedQuota(userID, deletedChannelID, refundQuota))
	assert.Equal(t, usedQuota-refundQuota, getUserUsedQuota(t, userID))
}

func TestTaskRefundStatsRepairReadsSeparateLogDatabase(t *testing.T) {
	truncate(t)

	logDB, err := gorm.Open(sqlite.Open("file:task_refund_repair_log?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, logDB.AutoMigrate(&model.Log{}))
	originalLogDB := model.LOG_DB
	model.LOG_DB = logDB
	t.Cleanup(func() {
		model.LOG_DB = originalLogDB
		sqlDB, dbErr := logDB.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	const userID, channelID = 85, 85
	seedUser(t, userID, 10_000)
	seedChannel(t, channelID)
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId: userID, LogType: model.LogTypeRefund, ChannelId: channelID,
		ModelName: "dreamina-seedance-2-0", Quota: 1_500,
		Other: map[string]interface{}{"task_id": "task_separate_log_database"},
	})

	var mainLogCount int64
	require.NoError(t, model.DB.Model(&model.Log{}).Count(&mainLogCount).Error)
	assert.Zero(t, mainLogCount)

	plan, err := model.BuildTaskRefundStatsRepairPlan(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(1), plan.CandidateLogCount)
	require.Len(t, plan.UserAdjustments, 1)
	assert.Equal(t, int64(1_500), plan.UserAdjustments[0].RefundQuota)
	require.Len(t, plan.ChannelAdjustments, 1)
	assert.Equal(t, int64(1_500), plan.ChannelAdjustments[0].RefundQuota)
}

func TestTaskRefundStatsRepairAppliesOnlyMissingDimensionsOnce(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, channelID = 83, 83
	seedUser(t, userID, 20_000)
	setUserUsedQuota(t, userID, 5_000)
	seedChannel(t, channelID)
	setChannelUsedQuota(t, channelID, 5_000)

	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId: userID, LogType: model.LogTypeRefund, ChannelId: channelID,
		ModelName: "dreamina-seedance-2-0", Quota: 1_200,
		Other: map[string]interface{}{"task_id": "task_historical"},
	})
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId: userID, LogType: model.LogTypeRefund, ChannelId: channelID,
		ModelName: "dreamina-seedance-2-0", Quota: 200,
		Other: map[string]interface{}{
			"task_id": "task_partial",
			"admin_info": map[string]interface{}{
				model.TaskRefundUserStatsAdjustedKey: true,
			},
		},
	})
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId: userID, LogType: model.LogTypeRefund, ChannelId: channelID,
		ModelName: "dreamina-seedance-2-0", Quota: 300,
		Other: map[string]interface{}{
			"task_id": "task_already_adjusted",
			"admin_info": map[string]interface{}{
				model.TaskRefundUserStatsAdjustedKey:    true,
				model.TaskRefundChannelStatsAdjustedKey: true,
			},
		},
	})
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId: userID, LogType: model.LogTypeRefund, ChannelId: channelID,
		ModelName: "non-task", Quota: 400,
		Other: map[string]interface{}{"reason": "manual refund"},
	})
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId: userID, LogType: model.LogTypeRefund, ChannelId: channelID,
		ModelName: "non-task", Quota: 500,
		Other: map[string]interface{}{"reason": "task_id"},
	})

	plan, err := model.BuildTaskRefundStatsRepairPlan(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(2), plan.CandidateLogCount)
	require.Len(t, plan.UserAdjustments, 1)
	assert.Equal(t, int64(1_200), plan.UserAdjustments[0].RefundQuota)
	require.Len(t, plan.ChannelAdjustments, 1)
	assert.Equal(t, int64(1_400), plan.ChannelAdjustments[0].RefundQuota)

	systemTask, err := model.CreateSystemTask(model.SystemTaskTypeTaskRefundStatsRepairV1, nil, nil)
	require.NoError(t, err)
	claimedTask, claimed, err := model.ClaimSystemTask(
		systemTask.ID,
		systemTask.Type,
		"repair-runner",
		common.GetTimestamp()+60,
	)
	require.NoError(t, err)
	require.True(t, claimed)

	result, err := model.CompleteTaskRefundStatsRepair(claimedTask.TaskID, "repair-runner", plan)
	require.NoError(t, err)
	assert.Equal(t, 1, result.AffectedUsers)
	assert.Equal(t, 1, result.AffectedChannels)
	assert.Equal(t, int64(1_200), result.UserRefundQuota)
	assert.Equal(t, int64(1_400), result.ChannelRefundQuota)
	assert.Equal(t, 3_800, getUserUsedQuota(t, userID))
	assert.Equal(t, int64(3_600), getChannelUsedQuota(t, channelID))

	reloaded, err := model.GetSystemTaskByTaskID(claimedTask.TaskID)
	require.NoError(t, err)
	require.NotNil(t, reloaded)
	assert.Equal(t, model.SystemTaskStatusSucceeded, reloaded.Status)

	_, err = model.CompleteTaskRefundStatsRepair(claimedTask.TaskID, "repair-runner", plan)
	require.ErrorIs(t, err, model.ErrSystemTaskLockLost)
	assert.Equal(t, 3_800, getUserUsedQuota(t, userID))
	assert.Equal(t, int64(3_600), getChannelUsedQuota(t, channelID))
}

func TestTaskRefundStatsRepairRollsBackAllAdjustmentsOnUnderflow(t *testing.T) {
	truncate(t)

	const userID, channelID = 86, 86
	seedUser(t, userID, 20_000)
	setUserUsedQuota(t, userID, 5_000)
	seedChannel(t, channelID)
	setChannelUsedQuota(t, channelID, 500)

	systemTask, err := model.CreateSystemTask(model.SystemTaskTypeTaskRefundStatsRepairV1, nil, nil)
	require.NoError(t, err)
	claimedTask, claimed, err := model.ClaimSystemTask(
		systemTask.ID,
		systemTask.Type,
		"underflow-runner",
		common.GetTimestamp()+60,
	)
	require.NoError(t, err)
	require.True(t, claimed)

	plan := &model.TaskRefundStatsRepairPlan{
		CutoffLogID:       100,
		CandidateLogCount: 1,
		UserAdjustments: []model.TaskRefundUserStatsAdjustment{
			{UserID: userID, RefundQuota: 1_000},
		},
		ChannelAdjustments: []model.TaskRefundChannelStatsAdjustment{
			{ChannelID: channelID, RefundQuota: 1_000},
		},
	}
	_, err = model.CompleteTaskRefundStatsRepair(claimedTask.TaskID, "underflow-runner", plan)
	require.Error(t, err)
	assert.Equal(t, 5_000, getUserUsedQuota(t, userID))
	assert.Equal(t, int64(500), getChannelUsedQuota(t, channelID))
}
