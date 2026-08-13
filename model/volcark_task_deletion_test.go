package model

import (
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestVolcArkTaskDeletionUsesUniqueTaskIndexAndIdempotentInsert(t *testing.T) {
	originalDB := DB
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	DB = db
	require.NoError(t, db.AutoMigrate(&VolcArkTaskDeletion{}))
	t.Cleanup(func() {
		DB = originalDB
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	assert.True(t, db.Migrator().HasIndex(&VolcArkTaskDeletion{}, "idx_volc_ark_task_deletion_task"))
	assert.True(t, db.Migrator().HasIndex(&VolcArkTaskDeletion{}, "idx_volc_ark_task_deletion_token_task"))
	require.NoError(t, MarkVolcArkTaskDeleted(11, 101, 1000))
	require.NoError(t, MarkVolcArkTaskDeleted(11, 101, 1001))

	var count int64
	require.NoError(t, db.Model(&VolcArkTaskDeletion{}).Where("task_record_id = ?", 101).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	deleted, err := IsVolcArkTaskDeleted(11, 101)
	require.NoError(t, err)
	assert.True(t, deleted)
	deleted, err = IsVolcArkTaskDeleted(12, 101)
	require.NoError(t, err)
	assert.False(t, deleted)
}

func TestMarkVolcArkTaskDeletedRejectsInvalidIdentity(t *testing.T) {
	for _, testCase := range []struct {
		tokenID      int
		taskRecordID int64
		deletedAt    int64
	}{
		{tokenID: 0, taskRecordID: 1, deletedAt: 1},
		{tokenID: 1, taskRecordID: 0, deletedAt: 1},
		{tokenID: 1, taskRecordID: 1, deletedAt: 0},
	} {
		assert.Error(t, MarkVolcArkTaskDeleted(testCase.tokenID, testCase.taskRecordID, testCase.deletedAt))
	}
}
