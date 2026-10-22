package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTaskCallbackDueIndexMigrationAndPendingQueryPlan(t *testing.T) {
	truncateTables(t)

	// 模拟升级前的索引布局，迁移应先创建新索引，再清理旧索引。
	require.NoError(t, DB.Migrator().DropIndex(&Task{}, taskCallbackDueIndexName))
	require.NoError(t, DB.Exec("CREATE INDEX idx_task_callback_retry ON tasks (callback_pending_status, callback_attempts, callback_next_attempt_at)").Error)
	require.NoError(t, migrateTaskCallbackDueIndex(DB))
	require.NoError(t, migrateTaskCallbackDueIndex(DB))
	require.NoError(t, DB.AutoMigrate(&Task{}))
	require.NoError(t, DB.AutoMigrate(&Task{}))
	assert.True(t, DB.Migrator().HasIndex(&Task{}, taskCallbackDueIndexName))
	assert.False(t, DB.Migrator().HasIndex(&Task{}, taskCallbackLegacyIndexName))

	var plans []struct {
		Detail string `gorm:"column:detail"`
	}
	require.NoError(t, DB.Raw(`EXPLAIN QUERY PLAN SELECT * FROM tasks
		WHERE callback_url <> '' AND callback_pending_status IN ('queued', 'running', 'succeeded', 'failed', 'expired', 'cancelled') AND callback_attempts < 3
		AND callback_next_attempt_at <= 100
		ORDER BY callback_pending_status ASC, callback_next_attempt_at ASC, id ASC LIMIT 100`).Scan(&plans).Error)
	require.NotEmpty(t, plans)
	assert.Contains(t, plans[0].Detail, taskCallbackDueIndexName)
}

func TestGetPendingTaskCallbacksFiltersAndOrdersDueTasks(t *testing.T) {
	truncateTables(t)
	for _, task := range []*Task{
		{TaskID: "running-due", CallbackURL: "https://callback.example.com/tasks", CallbackPendingStatus: "running", CallbackNextAttemptAt: 80},
		{TaskID: "queued-later", CallbackURL: "https://callback.example.com/tasks", CallbackPendingStatus: "queued", CallbackNextAttemptAt: 60},
		{TaskID: "queued-earlier", CallbackURL: "https://callback.example.com/tasks", CallbackPendingStatus: "queued", CallbackNextAttemptAt: 50},
		{TaskID: "missing-url", CallbackPendingStatus: "queued", CallbackNextAttemptAt: 40},
		{TaskID: "exhausted", CallbackURL: "https://callback.example.com/tasks", CallbackPendingStatus: "queued", CallbackAttempts: TaskCallbackMaxAttempts, CallbackNextAttemptAt: taskCallbackNoRetryAt},
		{TaskID: "not-due", CallbackURL: "https://callback.example.com/tasks", CallbackPendingStatus: "queued", CallbackNextAttemptAt: 101},
	} {
		insertTask(t, task)
	}

	tasks := GetPendingTaskCallbacks(100, 2)
	require.Len(t, tasks, 2)
	assert.Equal(t, "queued-earlier", tasks[0].TaskID)
	assert.Equal(t, "queued-later", tasks[1].TaskID)
}

func TestTaskCallbackAttemptLifecycleAndStatusCAS(t *testing.T) {
	truncateTables(t)
	task := &Task{
		TaskID:                "cgt-callback-lifecycle",
		Status:                TaskStatusInProgress,
		CallbackURL:           "https://callback.example.com/tasks",
		CallbackPendingStatus: "queued",
		CallbackAttempts:      0,
		Data:                  []byte(`{"status":"queued"}`),
	}
	insertTask(t, task)

	attempt, claimed, err := StartTaskCallbackAttempt(task.ID, "queued", 100)
	require.NoError(t, err)
	require.True(t, claimed)
	assert.Equal(t, 1, attempt.Attempt)
	assert.False(t, HasPendingTaskCallbacks(100))

	secondAttempt, claimed, err := StartTaskCallbackAttempt(task.ID, "queued", 101)
	require.NoError(t, err)
	assert.False(t, claimed)
	assert.Nil(t, secondAttempt)

	task.Status = TaskStatusSuccess
	task.Progress = "100%"
	won, err := task.UpdateWithStatus(TaskStatusInProgress)
	require.NoError(t, err)
	require.True(t, won)

	var reloaded Task
	require.NoError(t, DB.First(&reloaded, task.ID).Error)
	assert.Equal(t, 1, reloaded.CallbackAttempts)
	assert.Equal(t, "queued", reloaded.CallbackPendingStatus)
	assert.Equal(t, TaskStatus(TaskStatusSuccess), reloaded.Status)

	require.NoError(t, CompleteTaskCallbackAttempt(task.ID, "queued", attempt.Attempt, false))
	assert.True(t, HasPendingTaskCallbacks(101))
	nextAttempt, claimed, err := RetryTaskCallbackAttempt(task.ID, "queued", 101)
	require.NoError(t, err)
	require.True(t, claimed)
	assert.Equal(t, 2, nextAttempt.Attempt)

	require.NoError(t, CompleteTaskCallbackAttempt(task.ID, "queued", nextAttempt.Attempt, true))
	require.NoError(t, DB.First(&reloaded, task.ID).Error)
	assert.Equal(t, "queued", reloaded.CallbackLastStatus)
	assert.Empty(t, reloaded.CallbackPendingStatus)
	assert.Zero(t, reloaded.CallbackAttempts)
	assert.False(t, HasPendingTaskCallbacks(101))

	failedTask := &Task{
		TaskID:                "cgt-callback-exhausted",
		Status:                TaskStatusFailure,
		CallbackURL:           "https://callback.example.com/tasks",
		CallbackPendingStatus: "failed",
		CallbackAttempts:      TaskCallbackMaxAttempts,
		CallbackNextAttemptAt: 0,
	}
	insertTask(t, failedTask)
	require.NoError(t, CompleteTaskCallbackAttempt(failedTask.ID, "failed", TaskCallbackMaxAttempts, false))
	reloaded = Task{}
	require.NoError(t, DB.First(&reloaded, failedTask.ID).Error)
	assert.Equal(t, "failed", reloaded.CallbackPendingStatus)
	assert.Equal(t, TaskCallbackMaxAttempts, reloaded.CallbackAttempts)
	assert.Equal(t, taskCallbackNoRetryAt, reloaded.CallbackNextAttemptAt)
	assert.False(t, HasPendingTaskCallbacks(101))
}
