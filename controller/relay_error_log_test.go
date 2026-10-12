package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func setupRelayErrorLogDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousRedisEnabled := common.RedisEnabled
	previousMainDatabaseType := common.MainDatabaseType()
	previousLogDatabaseType := common.LogDatabaseType()
	previousErrorLogEnabled := constant.ErrorLogEnabled

	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.Log{}))
	model.DB, model.LOG_DB = database, database
	common.RedisEnabled = false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	constant.ErrorLogEnabled = true
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.RedisEnabled = previousRedisEnabled
		common.SetDatabaseTypes(previousMainDatabaseType, previousLogDatabaseType)
		constant.ErrorLogEnabled = previousErrorLogEnabled
		require.NoError(t, sqlDB.Close())
	})

	require.NoError(t, database.Create(&model.User{Id: 7, Username: "log-owner", Group: "default"}).Error)
	return database
}

func TestProcessChannelErrorUsesSnapshotWithoutLeakingChannelMetadata(t *testing.T) {
	database := setupRelayErrorLogDB(t)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Set("id", 7)
	ctx.Set("username", "log-owner")
	ctx.Set("token_name", "test-token")
	ctx.Set("token_id", 11)
	ctx.Set("original_model", "gpt-test")
	ctx.Set("group", "default")
	ctx.Set("channel_id", 202)
	ctx.Set("channel_name", "mutable-context-channel")
	ctx.Set("channel_type", 9)
	ctx.Set("use_channel", []string{"101"})
	common.SetContextKey(ctx, constant.ContextKeyRequestStartTime, time.Now().Add(-time.Second))

	channelSnapshot := types.ChannelError{
		ChannelId:   101,
		ChannelType: 1,
		ChannelName: "snapshot-channel",
		AutoBan:     false,
	}
	apiErr := types.NewOpenAIError(errors.New("upstream failed"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway)

	decision := RetryDecision{Eligible: true, WillRetry: true, UpstreamStatusCode: http.StatusBadGateway}
	attempt := &AttemptSnapshot{UsedChannels: []string{"101"}, Duration: 2 * time.Second}
	pending := &pendingChannelFailure{channelError: channelSnapshot, err: apiErr, attempt: attempt, decision: decision}
	pending.stop(RetryStopSafetyBudgetExceeded)
	pending.record(ctx, nil)

	var stored model.Log
	require.NoError(t, database.First(&stored).Error)
	assert.Equal(t, channelSnapshot.ChannelId, stored.ChannelId)
	assert.Equal(t, 2, stored.UseTime)
	storedOther, err := common.StrToMap(stored.Other)
	require.NoError(t, err)
	assert.Equal(t, float64(http.StatusBadGateway), storedOther["status_code"])
	for _, key := range []string{"channel_id", "channel_name", "channel_type"} {
		assert.NotContains(t, storedOther, key)
	}
	adminInfo, ok := storedOther["admin_info"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, []any{"101"}, adminInfo["use_channel"])
	retryInfo, ok := adminInfo["retry"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, false, retryInfo["will_retry"])
	assert.Equal(t, string(RetryStopSafetyBudgetExceeded), retryInfo["retry_stop_reason"])

	logs, total, err := model.GetUserLogs(7, model.LogTypeError, 0, 0, "", "", 0, 10, "", "", "")
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, logs, 1)
	assert.Equal(t, channelSnapshot.ChannelId, logs[0].ChannelId)
	assert.Empty(t, logs[0].ChannelName)
	userOther, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	assert.NotContains(t, userOther, "admin_info")
	for _, key := range []string{"channel_id", "channel_name", "channel_type"} {
		assert.NotContains(t, userOther, key)
	}
}

// 使用真实上游错误结构同时验证客户端响应、日志落库与普通用户读取结果。
func TestVideoTaskErrorLogsUsePublicProtocol(t *testing.T) {
	database := setupRelayErrorLogDB(t)
	for _, path := range []string{"/api/v3/contents/generations/tasks", "/ark/api/v3/contents/generations/tasks"} {
		for _, tt := range []struct {
			name, body, code, arkCode, message, param string
		}{
			{
				name:    "aiping sensitive text",
				body:    `{"aiping_id":"private-aiping-trace","error":{"code":"InputTextSensitiveContentDetected","message":"The request failed because the input text 'content[0]' may contain sensitive information. Request id: upstream-private-id","param":"content[0]","type":"BadRequest"}}`,
				code:    "InputTextSensitiveContentDetected",
				message: "The request failed because the input text 'content[0]' may contain sensitive information. Request id: upstream-private-id",
				param:   "content[0]",
			},
			{
				// 保留用户提供的音频拒绝 RID，客户端和用量日志必须返回同一上游原因。
				name:    "input audio sensitive content keeps upstream request id",
				body:    `{"error":{"code":"InputAudioSensitiveContentDetected","message":"The request failed because the input audio 'content[5]' may contain sensitive information. Request id: 02179165202658796188f7c040816dd3fe5310871d7143ae24851","param":"content[5]","type":"BadRequest"}}`,
				code:    "InputAudioSensitiveContentDetected",
				message: "The request failed because the input audio 'content[5]' may contain sensitive information. Request id: 02179165202658796188f7c040816dd3fe5310871d7143ae24851",
				param:   "content[5]",
			},
			{
				name:    "vv invalid duration",
				body:    `{"success":false,"error":{"code":"INVALID_REQUEST","message":"duration must be between 4 and 15 for current model"}}`,
				code:    "INVALID_REQUEST",
				message: "duration must be between 4 and 15 for current model",
			},
			{
				name:    "dotted business code",
				body:    `{"error":{"code":"InputImageSensitiveContentDetected.PrivacyInformation","message":"The input image may contain real person. (request id: upstream-private-id)"}}`,
				code:    "InputImageSensitiveContentDetected.PrivacyInformation",
				message: "The input image may contain real person. (request id: upstream-private-id)",
			},
			{
				name:    "unstructured message keeps upstream request id",
				body:    "The request was rejected. Request id: upstream-original-id",
				code:    "fail_to_fetch_task",
				arkCode: "InvalidParameter",
				message: "The request was rejected. Request id: upstream-original-id",
			},
			{
				name:    "unrecognized envelope does not leak private fields",
				body:    `{"aiping_id":"private-aiping-trace","diagnostic":{"trace":"upstream-private-id"}}`,
				code:    "fail_to_fetch_task",
				arkCode: "InvalidParameter",
				message: "One or more parameters specified in the request are not valid.",
			},
		} {
			t.Run(path+"/"+tt.name, func(t *testing.T) {
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodPost, path, nil)
				ctx.Set("id", 7)
				ctx.Set("username", "log-owner")
				ctx.Set(common.RequestIdKey, "platform-request-id")
				taskErr := &taskdto.TaskError{Code: "fail_to_fetch_task", Message: tt.body, StatusCode: http.StatusBadRequest, Error: errors.New(tt.body)}
				apiErr := types.NewOpenAIError(taskErr.Error, types.ErrorCodeBadResponseStatusCode, taskErr.StatusCode)
				processChannelError(ctx, types.ChannelError{ChannelId: 101}, apiErr, nil, nil, RetryDecision{UpstreamStatusCode: http.StatusBadRequest}, false)
				respondTaskError(ctx, taskErr)
				assert.Equal(t, http.StatusBadRequest, recorder.Code)
				response := gjson.ParseBytes(recorder.Body.Bytes())
				fields := response
				wantCode := tt.code
				if strings.HasPrefix(path, "/ark/") {
					if tt.arkCode != "" {
						wantCode = tt.arkCode
					}
					assert.Len(t, response.Map(), 1)
					fields = response.Get("error")
					assert.Equal(t, "BadRequest", fields.Get("type").String())
					assert.Equal(t, tt.param, fields.Get("param").String())
				} else {
					assert.Equal(t, "platform-request-id", response.Get("request_id").String())
					assert.Equal(t, "null", response.Get("data").Raw)
				}
				assert.Equal(t, wantCode, fields.Get("code").String())
				assert.Equal(t, tt.message, fields.Get("message").String())
				var stored model.Log
				require.NoError(t, database.Last(&stored).Error)
				assert.Equal(t, wantCode, gjson.Get(stored.Other, "error_code").String())
				prefix, payload, ok := strings.Cut(stored.Content, ", ")
				require.True(t, ok)
				assert.Equal(t, "status_code=400", prefix)
				assert.JSONEq(t, recorder.Body.String(), payload)
				for _, private := range []string{"aiping_id", "private-aiping-trace", `"success"`} {
					assert.NotContains(t, recorder.Body.String(), private)
					assert.NotContains(t, stored.Content, private)
				}
				if tt.name == "unrecognized envelope does not leak private fields" {
					assert.NotContains(t, recorder.Body.String(), "upstream-private-id")
					assert.NotContains(t, stored.Content, "upstream-private-id")
				}
				logs, _, err := model.GetUserLogs(7, model.LogTypeError, 0, 0, "", "", 0, 1, "", "", "")
				require.NoError(t, err)
				require.Len(t, logs, 1)
				assert.Equal(t, stored.Content, logs[0].Content)
			})
		}
	}
}
