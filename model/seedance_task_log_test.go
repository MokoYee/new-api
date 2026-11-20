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

func TestVideoTaskTypeForTaskClassifiesSeedanceWanAndMiniMax(t *testing.T) {
	tests := []struct {
		name     string
		task     *Task
		wantType string
	}{
		{name: "seedance channel", task: &Task{Platform: constant.TaskPlatform("10025")}, wantType: VideoTaskTypeSeedance},
		{name: "wan model", task: &Task{Platform: constant.TaskPlatform("17"), Properties: Properties{OriginModelName: "wan3.0-video"}}, wantType: VideoTaskTypeWan},
		{name: "minimax plugin", task: &Task{Platform: constant.TaskPlatform("aihub"), Properties: Properties{OriginModelName: "MiniMax-H3"}}, wantType: VideoTaskTypeMiniMax},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.wantType, VideoTaskTypeForTask(test.task))
		})
	}
}

func TestSeedanceTaskQueryFiltersVideoType(t *testing.T) {
	originalDB := DB
	db, err := gorm.Open(sqlite.Open("file:video-task-type-filter?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Task{}, &Token{}, &User{}, &SeedanceTaskLog{}))
	DB = db
	t.Cleanup(func() { DB = originalDB })
	seedance := &Task{ID: 1, TaskID: "seedance-filter", Platform: constant.TaskPlatform("10025"), Properties: Properties{OriginModelName: "doubao-seedance-2-0"}, Status: TaskStatusSuccess, SubmitTime: 100}
	wan := &Task{ID: 2, TaskID: "wan-filter", Platform: constant.TaskPlatform("17"), Properties: Properties{OriginModelName: "wan3.0-video"}, Status: TaskStatusSuccess, SubmitTime: 90}
	minimax := &Task{ID: 3, TaskID: "minimax-filter", Platform: constant.TaskPlatform("aihub"), Properties: Properties{OriginModelName: "MiniMax-H3"}, Status: TaskStatusSuccess, SubmitTime: 80}
	for _, task := range []*Task{seedance, wan, minimax} {
		require.NoError(t, db.Create(task).Error)
		require.NoError(t, UpsertSeedanceTaskLog(task))
	}
	items, err := GetSeedanceTaskLogs(0, 20, SeedanceTaskQueryParams{Type: VideoTaskTypeWan})
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "wan-filter", items[0].TaskID)

	// 旧版本没有 type 列，升级后历史行的值可能为 NULL，不能只按空字符串兼容。
	require.NoError(t, db.Model(&SeedanceTaskLog{}).Where("1 = 1").Update("type", nil).Error)
	for _, test := range []struct {
		name      string
		videoType string
		wantID    string
	}{
		{name: "all legacy rows", wantID: "seedance-filter"},
		{name: "legacy Seedance", videoType: VideoTaskTypeSeedance, wantID: "seedance-filter"},
		{name: "legacy Wan", videoType: VideoTaskTypeWan, wantID: "wan-filter"},
		{name: "legacy MiniMax", videoType: VideoTaskTypeMiniMax, wantID: "minimax-filter"},
	} {
		t.Run(test.name, func(t *testing.T) {
			legacyItems, queryErr := GetSeedanceTaskLogs(0, 20, SeedanceTaskQueryParams{Type: test.videoType})
			require.NoError(t, queryErr)
			if test.videoType == "" {
				require.Len(t, legacyItems, 3)
			} else {
				require.Len(t, legacyItems, 1)
			}
			assert.Equal(t, test.wantID, legacyItems[0].TaskID)
		})
	}
}

func TestSeedanceTaskQueryFiltersRequestID(t *testing.T) {
	originalDB := DB
	db, err := gorm.Open(sqlite.Open("file:video-task-request-filter?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Task{}, &Token{}, &User{}, &SeedanceTaskLog{}))
	DB = db
	t.Cleanup(func() { DB = originalDB })

	for _, task := range []*Task{
		{ID: 11, TaskID: "request-filter-match", RequestId: "request-match", Platform: constant.TaskPlatform("10025"), Properties: Properties{OriginModelName: "doubao-seedance-2-0"}, Status: TaskStatusSuccess, SubmitTime: 100},
		{ID: 12, TaskID: "request-filter-other", RequestId: "request-other", Platform: constant.TaskPlatform("10025"), Properties: Properties{OriginModelName: "doubao-seedance-2-0"}, Status: TaskStatusSuccess, SubmitTime: 90},
	} {
		require.NoError(t, db.Create(task).Error)
		require.NoError(t, UpsertSeedanceTaskLog(task))
	}

	items, err := GetSeedanceTaskLogs(0, 20, SeedanceTaskQueryParams{RequestID: "request-match"})
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "request-filter-match", items[0].TaskID)
}

func intPointer(value int) *int {
	return &value
}
