package controller

import (
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPublicTaskPlatformHidesSeedanceAdapterType(t *testing.T) {
	tests := []struct {
		name        string
		channelType int
	}{
		{name: "official", channelType: constant.ChannelTypeDoubaoVideo},
		{name: "compatible", channelType: constant.ChannelTypeTurboVideo},
		{name: "domestic adapter", channelType: constant.ChannelTypeVVDance},
		{name: "byteplus adapter", channelType: constant.ChannelTypeBytePlusDance},
		{name: "seedanceBearer adapter", channelType: constant.ChannelTypeSeedanceBearer},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			platform := constant.TaskPlatform(strconv.Itoa(testCase.channelType))
			assert.Equal(t, string(constant.EndpointTypeSeedance), publicTaskPlatform(platform, ""))
		})
	}
}

func TestPublicTaskPlatformPreservesOtherPlatforms(t *testing.T) {
	assert.Equal(t, "suno", publicTaskPlatform(constant.TaskPlatformSuno, ""))
	assert.Equal(t, "50", publicTaskPlatform(constant.TaskPlatform("50"), ""))
}

func TestPublicTaskPlatformNamesAliVideoTasksAsWan(t *testing.T) {
	platform := constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeAli))
	assert.Equal(t, "wan", publicTaskPlatform(platform, "wan3.0-video"))
	assert.Equal(t, "wan", publicTaskPlatform(platform, "WAN2.7-T2V"))
	assert.Equal(t, "ali", publicTaskPlatform(platform, "happyhorse-1.1-t2v"))
}

func TestTaskLogDTOOnlyExposesAdminFieldsToAdmin(t *testing.T) {
	originalRedisEnabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = originalRedisEnabled })

	task := &model.Task{
		TaskID:    "task-public",
		RequestId: "req-submit",
		UserId:    987654,
		ChannelId: 321,
		Quota:     123456,
		Properties: model.Properties{
			OriginModelName:   "dreamina-seedance-2-0",
			UpstreamModelName: "provider-internal-model",
		},
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "cms-upstream",
		},
		Status: model.TaskStatusFailure,
		FailReason: "UPSTREAM_FAILURE: task cms-upstream using provider-internal-model failed at " +
			"https://provider.example.com/internal?api_key=secret, channel ID: 321",
		Data: []byte(`{"id":"cms-upstream","status":"failed"}`),
	}

	userItems := tasksToDto([]*model.Task{task}, taskLogScopeSelf)
	require.Len(t, userItems, 1)
	assert.Equal(t, "req-submit", userItems[0].RequestID)
	assert.Equal(t, "dreamina-seedance-2-0", userItems[0].Model)
	assert.Equal(t, 123456, userItems[0].Quota)
	assert.Zero(t, userItems[0].ChannelId)
	assert.Empty(t, userItems[0].UpstreamTaskID)
	assert.Empty(t, userItems[0].ChannelName)
	assert.Empty(t, userItems[0].Data)
	userProperties, ok := userItems[0].Properties.(model.Properties)
	require.True(t, ok)
	assert.Empty(t, userProperties.UpstreamModelName)
	assert.Equal(t, "dreamina-seedance-2-0", userProperties.OriginModelName)
	assert.NotEmpty(t, userItems[0].FailReason)
	assert.NotContains(t, userItems[0].FailReason, "cms-upstream")
	assert.NotContains(t, userItems[0].FailReason, "provider-internal-model")
	assert.NotContains(t, userItems[0].FailReason, "provider.example.com")
	assert.NotContains(t, userItems[0].FailReason, "secret")
	assert.NotContains(t, userItems[0].FailReason, "channel ID: 321")
	userJSON, err := common.Marshal(userItems[0])
	require.NoError(t, err)
	assert.NotContains(t, string(userJSON), "channel_id")
	assert.NotContains(t, string(userJSON), "upstream_task_id")
	assert.NotContains(t, string(userJSON), `"data"`)
	assert.NotContains(t, string(userJSON), "result_url")
	assert.NotContains(t, string(userJSON), "provider-internal-model")
	assert.NotContains(t, string(userJSON), "cms-upstream")

	originalDB := model.DB
	db, err := gorm.Open(sqlite.Open("file:task-admin-dto?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Channel{}))
	model.DB = db
	t.Cleanup(func() { model.DB = originalDB })
	require.NoError(t, db.Create(&model.Channel{Id: 321, Name: "video-primary", Key: "test-key"}).Error)
	require.NoError(t, db.Create(&model.User{
		Id: task.UserId, Username: "managed-task-user", Password: "password-placeholder",
		Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default",
		AffCode: "managed-task-user-aff",
	}).Error)

	managedItems := tasksToDto([]*model.Task{task}, taskLogScopeManaged)
	require.Len(t, managedItems, 1)
	assert.Equal(t, "managed-task-user", managedItems[0].Username)
	assert.Zero(t, managedItems[0].ChannelId)
	assert.Empty(t, managedItems[0].ChannelName)
	assert.Empty(t, managedItems[0].UpstreamTaskID)
	assert.Empty(t, managedItems[0].Data)
	assert.NotContains(t, managedItems[0].FailReason, "cms-upstream")
	assert.NotContains(t, managedItems[0].FailReason, "provider-internal-model")
	managedJSON, err := common.Marshal(managedItems[0])
	require.NoError(t, err)
	assert.NotContains(t, string(managedJSON), "channel_id")
	assert.NotContains(t, string(managedJSON), "upstream_task_id")
	assert.NotContains(t, string(managedJSON), `"data"`)
	assert.NotContains(t, string(managedJSON), "result_url")
	managedProperties, ok := managedItems[0].Properties.(model.Properties)
	require.True(t, ok)
	assert.Empty(t, managedProperties.UpstreamModelName)
	assert.Equal(t, "dreamina-seedance-2-0", managedProperties.OriginModelName)

	adminItems := tasksToDto([]*model.Task{task}, taskLogScopeAdmin)
	require.Len(t, adminItems, 1)
	assert.Equal(t, "req-submit", adminItems[0].RequestID)
	assert.Equal(t, "dreamina-seedance-2-0", adminItems[0].Model)
	assert.Equal(t, 123456, adminItems[0].Quota)
	assert.Equal(t, "cms-upstream", adminItems[0].UpstreamTaskID)
	assert.Equal(t, "video-primary", adminItems[0].ChannelName)
	assert.NotEmpty(t, adminItems[0].Data)
	assert.Contains(t, adminItems[0].FailReason, "cms-upstream")
	assert.Contains(t, adminItems[0].FailReason, "provider-internal-model")
	adminJSON, err := common.Marshal(adminItems[0])
	require.NoError(t, err)
	assert.Contains(t, string(adminJSON), `"channel_id":321`)
	assert.Contains(t, string(adminJSON), `"upstream_task_id":"cms-upstream"`)
	assert.Contains(t, string(adminJSON), `"data"`)
}

func TestSeedanceTaskLogDTOHidesProviderFieldsOutsideAdmin(t *testing.T) {
	originalDB := model.DB
	db, err := gorm.Open(sqlite.Open("file:seedance-task-log-dto?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	model.DB = db
	t.Cleanup(func() { model.DB = originalDB })
	require.NoError(t, db.Create(&model.Channel{Id: 9, Name: "seedance-primary", Key: "test-key"}).Error)

	log := &model.SeedanceTaskLog{
		ID: 1, TaskID: "cgt-public", UserID: 42, Username: "customer", ChannelID: 9, ModelName: "doubao-seedance-2-0",
		UpstreamTaskID: "provider-private", Status: model.TaskStatusSuccess, ActualQuota: 80, QuotaDelta: -20,
	}
	self := seedanceTaskLogsToDto([]*model.SeedanceTaskLog{log}, taskLogScopeSelf)
	require.Len(t, self, 1)
	assert.Empty(t, self[0].UpstreamTaskID)
	assert.Zero(t, self[0].ChannelID)
	assert.Equal(t, "cgt-public", self[0].TaskID)
	require.NotNil(t, self[0].ActualQuota)
	assert.Equal(t, 80, *self[0].ActualQuota)
	require.NotNil(t, self[0].QuotaDelta)
	assert.Equal(t, -20, *self[0].QuotaDelta)
	managed := seedanceTaskLogsToDto([]*model.SeedanceTaskLog{log}, taskLogScopeManaged)
	require.Len(t, managed, 1)
	assert.Equal(t, log.Username, managed[0].Username)
	assert.Empty(t, managed[0].UpstreamTaskID)
	assert.Zero(t, managed[0].ChannelID)

	admin := seedanceTaskLogsToDto([]*model.SeedanceTaskLog{log}, taskLogScopeAdmin)
	require.Len(t, admin, 1)
	assert.Equal(t, "provider-private", admin[0].UpstreamTaskID)
	assert.Equal(t, "seedance-primary", admin[0].ChannelName)
}

func TestApplySeedanceTaskLogScopeIgnoresUnauthorizedFilters(t *testing.T) {
	tests := []struct {
		name            string
		scope           taskLogScope
		userIDs         []int
		wantUsername    string
		wantChannelID   string
		wantUpstreamID  string
		wantScopedUsers []int
	}{
		{name: "self", scope: taskLogScopeSelf, userIDs: []int{42}, wantScopedUsers: []int{42}},
		{name: "managed", scope: taskLogScopeManaged, userIDs: []int{7, 8}, wantUsername: "customer", wantScopedUsers: []int{7, 8}},
		{name: "admin", scope: taskLogScopeAdmin, wantUsername: "customer", wantChannelID: "99", wantUpstreamID: "upstream-private"},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			params := model.SeedanceTaskQueryParams{Username: "customer", ChannelID: "99", UpstreamTaskID: "upstream-private"}
			applySeedanceTaskLogScope(&params, testCase.scope, testCase.userIDs)
			assert.Equal(t, testCase.wantUsername, params.Username)
			assert.Equal(t, testCase.wantChannelID, params.ChannelID)
			assert.Equal(t, testCase.wantUpstreamID, params.UpstreamTaskID)
			assert.Equal(t, testCase.wantScopedUsers, params.UserIDs)
		})
	}
}

func TestTaskLogDTOPreservesOnlyPublicSunoPreviewData(t *testing.T) {
	task := &model.Task{
		TaskID:   "suno-public",
		Platform: constant.TaskPlatformSuno,
		Status:   model.TaskStatusSuccess,
		Data: []byte(`[{
			"id":"upstream-clip-private",
			"audio_url":"https://cdn.example.com/audio.mp3",
			"image_url":"https://cdn.example.com/cover.jpg",
			"model_name":"provider-internal-model",
			"title":"Public song",
			"metadata":{"tags":"pop","duration":123.5,"prompt":"private prompt"}
		}]`),
	}

	items := tasksToDto([]*model.Task{task}, taskLogScopeSelf)
	require.Len(t, items, 1)
	require.NotEmpty(t, items[0].Data)
	data := string(items[0].Data)
	assert.Contains(t, data, "audio.mp3")
	assert.Contains(t, data, "cover.jpg")
	assert.Contains(t, data, "Public song")
	assert.Contains(t, data, `"duration":123.5`)
	assert.NotContains(t, data, "upstream-clip-private")
	assert.NotContains(t, data, "provider-internal-model")
	assert.NotContains(t, data, "private prompt")
}
