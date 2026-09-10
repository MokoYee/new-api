package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func getRefundChannelUsedQuota(t *testing.T, channelID int) int64 {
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
	assert.Equal(t, int64(actualQuota), getRefundChannelUsedQuota(t, channelID))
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
	assert.Zero(t, getRefundChannelUsedQuota(t, channelID))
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
	assert.Equal(t, int64(usedQuota), getRefundChannelUsedQuota(t, channelID))
}

func TestRefundTaskUsedQuotaAllowsDeletedChannel(t *testing.T) {
	truncate(t)

	const userID, deletedChannelID, usedQuota, refundQuota = 84, 404, 3_000, 1_000
	seedUser(t, userID, 10_000)
	setUserUsedQuota(t, userID, usedQuota)

	require.NoError(t, model.RefundTaskUsedQuota(userID, deletedChannelID, refundQuota))
	assert.Equal(t, usedQuota-refundQuota, getUserUsedQuota(t, userID))
}
