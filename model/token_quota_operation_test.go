package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestApplyTokenQuotaOperationIsIdempotentAndAtomic(t *testing.T) {
	originalDB := DB
	originalLogDB := LOG_DB
	originalRedisEnabled := common.RedisEnabled
	originalBatchUpdateEnabled := common.BatchUpdateEnabled
	originalMainType, originalLogType := common.MainDatabaseType(), common.LogDatabaseType()
	db, err := gorm.Open(sqlite.Open("file:token-quota-operation-test?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	DB = db
	LOG_DB = db
	common.RedisEnabled = false
	common.BatchUpdateEnabled = false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		DB = originalDB
		LOG_DB = originalLogDB
		common.RedisEnabled = originalRedisEnabled
		common.BatchUpdateEnabled = originalBatchUpdateEnabled
		common.SetDatabaseTypes(originalMainType, originalLogType)
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, db.AutoMigrate(&Token{}, &TokenQuotaOperation{}))
	token := &Token{UserId: 7, Key: "quota-operation-key", Status: common.TokenStatusEnabled, RemainQuota: 100, ExpiredTime: -1}
	require.NoError(t, db.Create(token).Error)

	first, err := ApplyTokenQuotaOperation(7, token.Id, TokenQuotaActionIncrease, 50, "operation-1")
	require.NoError(t, err)
	assert.False(t, first.Replayed)
	assert.Equal(t, 100, first.Operation.BeforeQuota)
	assert.Equal(t, 150, first.Operation.AfterQuota)

	replay, err := ApplyTokenQuotaOperation(7, token.Id, TokenQuotaActionIncrease, 50, "operation-1")
	require.NoError(t, err)
	assert.True(t, replay.Replayed)
	assert.Equal(t, 150, replay.Operation.AfterQuota)

	_, err = ApplyTokenQuotaOperation(7, token.Id, TokenQuotaActionDecrease, 50, "operation-1")
	assert.ErrorIs(t, err, ErrTokenQuotaOperationConflict)

	var stored Token
	require.NoError(t, db.First(&stored, token.Id).Error)
	assert.Equal(t, 150, stored.RemainQuota)
	var operations int64
	require.NoError(t, db.Model(&TokenQuotaOperation{}).Where("token_id = ?", token.Id).Count(&operations).Error)
	assert.Equal(t, int64(1), operations)

	common.BatchUpdateEnabled = true
	_, err = ApplyTokenQuotaOperation(7, token.Id, TokenQuotaActionIncrease, 10, "operation-2")
	assert.ErrorIs(t, err, ErrTokenQuotaOperationUnavailable)
	replayWhileBatching, err := ApplyTokenQuotaOperation(7, token.Id, TokenQuotaActionIncrease, 50, "operation-1")
	require.NoError(t, err)
	assert.True(t, replayWhileBatching.Replayed)
}
