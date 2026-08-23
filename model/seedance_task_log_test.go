package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSeedanceTaskQueryExcludesGenericVideoAndAggregatesNetQuota(t *testing.T) {
	originalDB := DB
	originalType := common.MainDatabaseType()
	db, err := gorm.Open(sqlite.Open("file:seedance-task-log?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Task{}, &Token{}, &User{}, &SeedanceTaskLog{}))
	DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		DB = originalDB
		common.SetMainDatabaseType(originalType)
	})

	seedancePlatform := constant.TaskPlatform("10025")
	tasks := []*Task{
		{TaskID: "seedance-ok", Platform: seedancePlatform, UserId: 10, Group: "vip", SubmitTime: 200, Status: TaskStatusSuccess, Quota: 120, Data: []byte(`{"usage":{"total_tokens":2000}}`), PrivateData: TaskPrivateData{TokenId: 1, BillingContext: &TaskBillingContext{OriginModelName: "doubao-seedance-2-0", PreConsumedQuota: intPointer(100)}}},
		{TaskID: "seedance-failed", Platform: seedancePlatform, UserId: 10, Group: "vip", SubmitTime: 190, Status: TaskStatusFailure, Quota: 0, PrivateData: TaskPrivateData{TokenId: 1, BillingContext: &TaskBillingContext{OriginModelName: "doubao-seedance-2-0", PreConsumedQuota: intPointer(80)}}},
		{TaskID: "generic-video", Platform: constant.TaskPlatform("10001"), UserId: 10, Group: "vip", SubmitTime: 180, Status: TaskStatusSuccess, Quota: 999},
	}
	for _, task := range tasks {
		require.NoError(t, db.Create(task).Error)
	}

	params := SeedanceTaskQueryParams{UserIDs: []int{10}, ModelName: "doubao-seedance-2-0"}
	for _, task := range tasks[:2] {
		require.NoError(t, UpsertSeedanceTaskLog(task))
	}
	items, err := GetSeedanceTaskLogs(0, 20, params)
	require.NoError(t, err)
	require.Len(t, items, 2)
	assert.Equal(t, "seedance-ok", items[0].TaskID)

	summary, err := GetSeedanceTaskLogSummary(params)
	require.NoError(t, err)
	assert.EqualValues(t, 2, summary.TotalCount)
	assert.EqualValues(t, 1, summary.SuccessCount)
	assert.EqualValues(t, 1, summary.FailureCount)
	assert.EqualValues(t, 120, summary.TotalQuota)
	assert.EqualValues(t, 180, summary.TotalPreConsume)
	assert.EqualValues(t, 2000, summary.TotalTokens)
}

func TestUpsertSeedanceTaskLogKeepsPreConsumedQuotaAfterSettlement(t *testing.T) {
	originalDB := DB
	db, err := gorm.Open(sqlite.Open("file:seedance-task-log-upsert?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Task{}, &Token{}, &User{}, &SeedanceTaskLog{}))
	DB = db
	t.Cleanup(func() { DB = originalDB })

	preConsumed := 100
	task := &Task{
		ID: 7, TaskID: "seedance-settlement", Platform: constant.TaskPlatform("10025"), UserId: 10,
		Status: TaskStatusInProgress, Quota: preConsumed, SubmitTime: 200,
		Properties:  Properties{OriginModelName: "doubao-seedance-2-0"},
		PrivateData: TaskPrivateData{UpstreamTaskID: "upstream-seedance-settlement", BillingContext: &TaskBillingContext{PreConsumedQuota: &preConsumed}},
	}
	require.NoError(t, UpsertSeedanceTaskLog(task))
	task.Status = TaskStatusSuccess
	task.Quota = 120
	require.NoError(t, UpsertSeedanceTaskLogSettlement(task, "actual-1080p"))

	var log SeedanceTaskLog
	require.NoError(t, db.First(&log, "id = ?", task.ID).Error)
	assert.Equal(t, 100, log.PreConsumedQuota)
	assert.Equal(t, 120, log.ActualQuota)
	assert.Equal(t, 20, log.QuotaDelta)
	assert.Equal(t, "actual-1080p", log.MatchedTier)
	assert.Equal(t, "upstream-seedance-settlement", log.UpstreamTaskID)
}

func intPointer(value int) *int {
	return &value
}
