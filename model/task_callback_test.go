package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
}
