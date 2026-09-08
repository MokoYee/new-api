package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestGetTokenLogsByUserAndIDUsesStableCursorAndOwnershipScope(t *testing.T) {
	originalLogDB := LOG_DB
	originalLogType := common.LogDatabaseType()
	db, err := gorm.Open(sqlite.Open("file:token-log-cursor-test?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	LOG_DB = db
	common.SetLogDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		LOG_DB = originalLogDB
		common.SetLogDatabaseType(originalLogType)
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, db.AutoMigrate(&Log{}))
	require.NoError(t, db.Create([]Log{
		{Id: 30, UserId: 7, TokenId: 9, CreatedAt: 300, RequestId: "request-3"},
		{Id: 20, UserId: 7, TokenId: 9, CreatedAt: 200, RequestId: "request-2"},
		{Id: 10, UserId: 7, TokenId: 9, CreatedAt: 100, RequestId: "request-1"},
		{Id: 40, UserId: 8, TokenId: 9, CreatedAt: 400, RequestId: "other-user"},
		{Id: 50, UserId: 7, TokenId: 10, CreatedAt: 400, RequestId: "other-token"},
	}).Error)

	first, err := GetTokenLogsByUserAndID(7, 9, 0, 0, TokenLogCursor{}, 2)
	require.NoError(t, err)
	require.Len(t, first.Logs, 2)
	assert.True(t, first.HasMore)
	assert.Equal(t, "request-3", first.Logs[0].RequestId)
	assert.Equal(t, "request-2", first.Logs[1].RequestId)

	second, err := GetTokenLogsByUserAndID(7, 9, 0, 0, first.NextCursor, 2)
	require.NoError(t, err)
	require.Len(t, second.Logs, 1)
	assert.False(t, second.HasMore)
	assert.Equal(t, "request-1", second.Logs[0].RequestId)
}
