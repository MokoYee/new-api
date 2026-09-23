package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestLogCursorUsesSelectedUserIDAndPreservesManagedScope(t *testing.T) {
	originalLogDB := LOG_DB
	originalLogType := common.LogDatabaseType()
	db, err := gorm.Open(sqlite.Open("file:log-user-cursor-test?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	LOG_DB = db
	common.SetLogDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		LOG_DB = originalLogDB
		common.SetLogDatabaseType(originalLogType)
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, db.AutoMigrate(&Log{}))
	assert.True(t, db.Migrator().HasIndex(&Log{}, "idx_user_type_created_id"))
	require.NoError(t, db.Create([]Log{
		{Id: 10, UserId: 7, Username: "renamed-user", CreatedAt: 100, Type: LogTypeError, RequestId: "selected-user"},
		{Id: 20, UserId: 8, Username: "requested-username", CreatedAt: 200, Type: LogTypeError, RequestId: "different-user"},
	}).Error)

	page, err := GetAllLogsCursor(7, LogTypeError, 0, 0, "", "requested-username", "", 0, "", "", "", "", 20)
	require.NoError(t, err)
	require.Len(t, page.Logs, 1)
	assert.Equal(t, "selected-user", page.Logs[0].RequestId)

	managedPage, err := GetManagedLogsCursor([]int{7}, 8, LogTypeError, 0, 0, "", "", "", "", "", "", 20)
	require.NoError(t, err)
	assert.Empty(t, managedPage.Logs)
}
