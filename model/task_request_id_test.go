package model

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTaskQueriesFilterByRequestID(t *testing.T) {
	originalDB := DB
	db, err := gorm.Open(sqlite.Open("file:task-request-id?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Task{}))
	DB = db
	t.Cleanup(func() { DB = originalDB })

	require.NoError(t, db.Create(&Task{TaskID: "task-a", RequestId: "req-a", UserId: 7}).Error)
	require.NoError(t, db.Create(&Task{TaskID: "task-b", RequestId: "req-b", UserId: 7}).Error)

	query := SyncTaskQueryParams{RequestID: "req-b"}
	adminTasks := TaskGetAllTasks(0, 10, query)
	require.Len(t, adminTasks, 1)
	assert.Equal(t, "task-b", adminTasks[0].TaskID)
	assert.Equal(t, int64(1), TaskCountAllTasks(query))

	userTasks := TaskGetAllUserTask(7, 0, 10, query)
	require.Len(t, userTasks, 1)
	assert.Equal(t, "task-b", userTasks[0].TaskID)
	assert.Equal(t, int64(1), TaskCountAllUserTask(7, query))
}

func TestTaskGetRequestIDFallsBackToPrivateData(t *testing.T) {
	task := &Task{PrivateData: TaskPrivateData{RequestId: "req-legacy"}}
	assert.Equal(t, "req-legacy", task.GetRequestID())

	task.RequestId = "req-indexed"
	assert.Equal(t, "req-indexed", task.GetRequestID())
}

func TestAdminTaskQueriesFilterByUsername(t *testing.T) {
	originalDB := DB
	db, err := gorm.Open(sqlite.Open("file:task-username?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&User{}, &Task{}))
	DB = db
	t.Cleanup(func() { DB = originalDB })

	require.NoError(t, db.Create(&User{Id: 81, Username: "alice", Password: "12345678", AffCode: "alice-code"}).Error)
	require.NoError(t, db.Create(&User{Id: 82, Username: "bob", Password: "12345678", AffCode: "bob-code"}).Error)
	require.NoError(t, db.Create(&Task{TaskID: "task-alice", UserId: 81}).Error)
	require.NoError(t, db.Create(&Task{TaskID: "task-bob", UserId: 82}).Error)

	query := SyncTaskQueryParams{Username: "alice"}
	tasks := TaskGetAllTasks(0, 10, query)
	require.Len(t, tasks, 1)
	assert.Equal(t, "task-alice", tasks[0].TaskID)
	assert.Equal(t, int64(1), TaskCountAllTasks(query))
}
