package controller

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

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

// 贯穿真实提交失败、错误日志落库和响应中间件，保证两个请求 ID 可独立检索。
func TestMiniMaxTaskUpstreamErrorsPreserveContractAndLogs(t *testing.T) {
	database := setupRelayErrorLogDB(t)
	previousDetail, previousRetry := constant.ErrorLogDetailEnabled, common.RetryTimes
	constant.ErrorLogDetailEnabled, common.RetryTimes = true, 0
	t.Cleanup(func() { constant.ErrorLogDetailEnabled, common.RetryTimes = previousDetail, previousRetry })
	for _, tt := range []struct {
		status int
		typ    string
	}{
		{400, "bad_request_error"}, {401, "authorized_error"}, {402, "insufficient_balance_error"},
		{422, "unprocessable_entity_error"}, {429, "rate_limit_error"}, {500, "server_error"}, {529, "overloaded_error"},
	} {
		t.Run(tt.typ, func(t *testing.T) {
			upstreamID := fmt.Sprintf("upstream-%d", tt.status)
			body := fmt.Sprintf(`{"type":"error","error":{"type":%q,"message":"provider rejected the request (2013)","http_code":%q},"request_id":%q,"extra":"preserved"}`,
				tt.typ, fmt.Sprint(tt.status), upstreamID)
			engine := gin.New()
			engine.Use(middleware.RequestId(), middleware.MiniMaxTaskContract())
			engine.POST("/v2/video_generation", func(c *gin.Context) {
				c.Set("id", 7)
				c.Set("username", "log-owner")
				c.Set("original_model", "MiniMax-H3")
				c.Set(common.UpstreamRequestIdKey, "previous-attempt-id")
				info := &relaycommon.RelayInfo{
					OriginModelName: "MiniMax-H3", UsingGroup: "default",
					TaskRelayInfo: &relaycommon.TaskRelayInfo{LockedChannel: &model.Channel{Id: 101, Type: constant.ChannelTypeTaskPlugin}},
				}
				outcome, taskErr := executeTaskSubmissionWith(c, info, func(c *gin.Context, _ *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *taskdto.TaskError) {
					assert.Empty(t, c.GetString(common.UpstreamRequestIdKey))
					return nil, service.TaskErrorWrapper(errors.New(body), "fail_to_fetch_task", tt.status)
				})
				require.Nil(t, outcome)
				require.NotNil(t, taskErr)
				respondTaskSubmissionError(c, taskErr)
			})
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/v2/video_generation", strings.NewReader(`{"model":"MiniMax-H3"}`))
			request.Header.Set("Authorization", "Bearer test-secret")
			engine.ServeHTTP(recorder, request)
			assert.Equal(t, tt.status, recorder.Code)
			assert.Equal(t, body, recorder.Body.String())
			localID := recorder.Header().Get(common.RequestIdKey)
			require.NotEmpty(t, localID)
			assert.NotEqual(t, upstreamID, localID)
			var stored model.Log
			require.NoError(t, database.Where("request_id = ? AND upstream_request_id = ?", localID, upstreamID).First(&stored).Error)
			assert.Equal(t, tt.typ, gjson.Get(stored.Other, "error_type").String())
			assert.Equal(t, fmt.Sprint(tt.status), gjson.Get(stored.Other, "http_code").String())
			assert.Equal(t, tt.typ, gjson.Get(stored.Other, "error_code").String())
			assert.Contains(t, stored.Content, upstreamID)
			assert.Contains(t, stored.Content, `"type":"error"`)
			if tt.status < 500 {
				assert.Equal(t, body, gjson.Get(stored.Other, "admin_info.error_detail.response_body").String())
			}
			assert.NotContains(t, stored.Other, "test-secret")
		})
	}
}

// 业务失败使用官方信封，本站额度和定价错误、成功及异步失败快照保持原样。
func TestMiniMaxTaskContractForGatewayAndQueryResponses(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tt := range []struct {
		name, body, typ string
		status, want    int
	}{
		{"authentication", `{"error":{"message":"Invalid token","code":"invalid_token"}}`, "authorized_error", 401, 401},
		{"validation", `{"code":"invalid_request","message":"content is required"}`, "bad_request_error", 400, 400},
		{"balance", `{"code":"insufficient_user_quota","message":"Insufficient quota","request_id":"gateway-balance"}`, "", 403, 403},
		{"token quota", `{"code":"pre_consume_token_quota_failed","message":"Token quota is insufficient","request_id":"gateway-token-quota"}`, "", 403, 403},
		{"model price", `{"code":"model_price_error","message":"Model price is not configured","request_id":"gateway-price"}`, "", 400, 400},
		{"permission", `{"error":{"message":"Access denied"}}`, "permission_error", 403, 403},
		{"query missing", `{"error":{"code":"task_not_found","message":"Task not found"}}`, "not_found_error", 404, 404},
		{"rate limit", `{"message":"Too many requests"}`, "rate_limit_error", 429, 429},
		{"internal error", `{"error":{"message":"private database connection failed"}}`, "server_error", 500, 500},
		{"overload", `{"code":"system_memory_overloaded","message":"private memory 95%"}`, "overloaded_error", 503, 503},
		{"invalid upstream envelope", `{"type":"error","error":{"type":"server_error","message":"private failure","http_code":500}}`, "server_error", 500, 500},
		{"success", `{"task":{"id":"task-public","status":"succeeded","content":{"url":"https://cdn.example/video.mp4"}}}`, "", 200, 200},
		{"async failure", `{"task":{"id":"task-public","status":"failed","error":{"code":"2013","message":"rejected"}}}`, "", 200, 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			engine := gin.New()
			engine.Use(middleware.RequestId(), middleware.MiniMaxTaskContract())
			engine.GET("/v2/query/video_generation/:task_id", func(c *gin.Context) {
				c.Header("Content-Length", "99999")
				c.Data(tt.status, "text/plain", []byte(tt.body))
				c.Abort()
			})
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v2/query/video_generation/task-public", nil))
			assert.Equal(t, tt.want, recorder.Code)
			assert.Empty(t, recorder.Header().Get("Content-Length"))
			if tt.typ == "" {
				assert.Equal(t, tt.body, recorder.Body.String())
				return
			}
			response := gjson.ParseBytes(recorder.Body.Bytes())
			assert.Equal(t, "error", response.Get("type").String())
			assert.Equal(t, tt.typ, response.Get("error.type").String())
			assert.Equal(t, fmt.Sprint(tt.want), response.Get("error.http_code").String())
			assert.Equal(t, recorder.Header().Get(common.RequestIdKey), response.Get("request_id").String())
			assert.Contains(t, recorder.Header().Get("Content-Type"), "application/json")
			assert.NotContains(t, recorder.Body.String(), "private")
		})
	}

	var output bytes.Buffer
	common.LogWriterMu.Lock()
	previousWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &output
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = previousWriter
		common.LogWriterMu.Unlock()
	})
	engine := gin.New()
	engine.Use(middleware.RequestId(), middleware.VideoProxyLog("task"))
	engine.POST("/v2/video_generation", middleware.TokenAuth(), middleware.MiniMaxTaskContract(),
		func(c *gin.Context) { t.Fatal("unauthenticated request reached controller") })
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/v2/video_generation", nil))
	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
	assert.True(t, gjson.Get(recorder.Body.String(), "error.message").Exists())
	assert.False(t, gjson.Get(recorder.Body.String(), "type").Exists())
	assert.NotContains(t, output.String(), "minimax_task_error")
	assert.Contains(t, output.String(), "video_client_response")
	assert.Contains(t, output.String(), recorder.Header().Get(common.RequestIdKey))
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
