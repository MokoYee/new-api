package service

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestFindVisibleVolcArkTaskEnforcesRetentionAndOwnership(t *testing.T) {
	db := setupVolcArkTaskVisibilityTestDB(t)
	now := time.Unix(1786611600, 0)
	tasks := []model.Task{
		newVolcArkVisibilityTask("cgt-at-boundary", 81, 801, now.Add(-VolcArkTaskRetention).Unix()),
		newVolcArkVisibilityTask("cgt-too-old", 81, 801, now.Add(-VolcArkTaskRetention-time.Second).Unix()),
		newVolcArkVisibilityTask("task-legacy", 81, 801, now.Unix()),
		newVolcArkVisibilityTask("cgt-other-token", 81, 802, now.Unix()),
	}
	tasks = append(tasks, newVolcArkVisibilityTask("cgt-no-context", 81, 801, now.Unix()))
	tasks[len(tasks)-1].PrivateData.VolcArkContext = nil
	for index := range tasks {
		require.NoError(t, db.Create(&tasks[index]).Error)
	}

	task, visible, err := FindVisibleVolcArkTask(81, 801, "cgt-at-boundary", now)
	require.NoError(t, err)
	require.True(t, visible)
	assert.Equal(t, "cgt-at-boundary", task.TaskID)

	for _, taskID := range []string{"cgt-too-old", "task-legacy", "cgt-other-token", "cgt-no-context"} {
		task, visible, err = FindVisibleVolcArkTask(81, 801, taskID, now)
		require.NoError(t, err)
		assert.False(t, visible, taskID)
		assert.Nil(t, task, taskID)
	}

	task, visible, err = FindVisibleVolcArkTask(82, 801, "cgt-at-boundary", now)
	require.NoError(t, err)
	assert.False(t, visible)
	assert.Nil(t, task)
}

func TestFindVisibleVolcArkTaskSupportsSeedanceBearerUpstreamIDWithTokenIsolation(t *testing.T) {
	db := setupVolcArkTaskVisibilityTestDB(t)
	now := time.Unix(1786611600, 0)
	seedanceBearerPlatform := constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSeedanceBearer))
	first := newVolcArkVisibilityTask("seedance-upstream-task", 81, 801, now.Unix())
	first.Platform = seedanceBearerPlatform
	first.PrivateData.UpstreamTaskID = first.TaskID
	second := newVolcArkVisibilityTask("seedance-upstream-task", 81, 802, now.Unix())
	second.Platform = seedanceBearerPlatform
	second.PrivateData.UpstreamTaskID = second.TaskID
	require.NoError(t, db.Create(&first).Error)
	require.NoError(t, db.Create(&second).Error)

	task, visible, err := FindVisibleVolcArkTask(81, 801, "seedance-upstream-task", now)
	require.NoError(t, err)
	require.True(t, visible)
	assert.Equal(t, first.ID, task.ID)
	assert.Equal(t, 801, task.PrivateData.TokenId)

	task, visible, err = FindVisibleVolcArkTask(81, 803, "seedance-upstream-task", now)
	require.NoError(t, err)
	assert.False(t, visible)
	assert.Nil(t, task)
}

func setupVolcArkTaskVisibilityTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	originalDB := model.DB
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.VolcArkTaskDeletion{}))
	t.Cleanup(func() {
		model.DB = originalDB
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func newVolcArkVisibilityTask(taskID string, userID int, tokenID int, createdAt int64) model.Task {
	return model.Task{
		TaskID:    taskID,
		UserId:    userID,
		Status:    model.TaskStatusSuccess,
		CreatedAt: createdAt,
		PrivateData: model.TaskPrivateData{
			TokenId:        tokenID,
			VolcArkContext: &model.VolcArkTaskContext{},
		},
	}
}
