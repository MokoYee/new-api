package controller

import (
	"bytes"
	"context"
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
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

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
				// 上游业务报文中的同名 code 不代表本站定价检查失败。
				name:    "upstream gateway code remains a business error",
				body:    `{"error":{"code":"model_price_error","message":"provider pricing rejected"}}`,
				code:    "model_price_error",
				message: "provider pricing rejected",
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
				ctx.Set(taskSubmissionContextKey, true)
				taskErr.UsageErrorLogged = processChannelError(ctx, types.ChannelError{ChannelId: 101}, apiErr, nil, nil, RetryDecision{UpstreamStatusCode: http.StatusBadRequest}, false)
				var before int64
				require.NoError(t, database.Model(&model.Log{}).Count(&before).Error)
				respondTaskError(ctx, taskErr)
				var after int64
				require.NoError(t, database.Model(&model.Log{}).Count(&after).Error)
				assert.Equal(t, before, after, "上游失败已记录，最终响应不能重复写使用日志")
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

// 平台定价、预扣错误须保留具体原因，不触发渠道重试或写入使用错误日志。
func TestVideoTaskGatewayErrorsPreservePlatformContract(t *testing.T) {
	database := setupRelayErrorLogDB(t)
	for _, tt := range []struct {
		code, message string
		status        int
	}{
		{"model_price_error", "Model seedance-test price is not configured", http.StatusBadRequest},
		{"insufficient_user_quota", "Insufficient user quota", http.StatusForbidden},
		{"pre_consume_token_quota_failed", "Token quota is insufficient", http.StatusForbidden},
	} {
		for _, path := range []string{relayconstant.OfficialVideoTaskPath, relayconstant.VolcArkVideoTaskPath} {
			t.Run(tt.code+path, func(t *testing.T) {
				engine := gin.New()
				engine.Use(middleware.RequestId())
				if path == relayconstant.VolcArkVideoTaskPath {
					engine.Use(middleware.VolcArkTaskContract())
				}
				engine.POST(path, func(c *gin.Context) {
					c.Set(taskSubmissionContextKey, true)
					c.Set("id", 7)
					c.Set("username", "log-owner")
					info := &relaycommon.RelayInfo{
						OriginModelName: "seedance-test", UsingGroup: "default",
						TaskRelayInfo: &relaycommon.TaskRelayInfo{LockedChannel: &model.Channel{Id: 101, Type: constant.ChannelTypeSeedanceBearer}},
					}
					attempts := 0
					_, taskErr := executeTaskSubmissionWith(c, info, func(*gin.Context, *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *taskdto.TaskError) {
						attempts++
						if tt.code == "model_price_error" {
							return nil, service.TaskErrorWrapperGateway(errors.New(tt.message), tt.code, tt.status)
						}
						return nil, service.TaskErrorFromAPIError(types.NewErrorWithStatusCode(errors.New(tt.message), types.ErrorCode(tt.code), tt.status))
					})
					require.NotNil(t, taskErr)
					assert.Equal(t, 1, attempts)
					assert.True(t, taskErr.LocalError)
					assert.False(t, decideTaskRetry(c, nil, taskErr, 3).WillRetry)
					respondTaskError(c, taskErr)
					recordTaskSubmissionErrorLog(c, taskErr)
				})
				recorder := httptest.NewRecorder()
				engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, path, nil))
				require.Equal(t, tt.status, recorder.Code)
				response := gjson.ParseBytes(recorder.Body.Bytes())
				assert.Equal(t, tt.code, response.Get("error.code").String())
				assert.Equal(t, common.MessageWithRequestId(tt.message, recorder.Header().Get(common.RequestIdKey)), response.Get("error.message").String())
				assert.False(t, response.Get("code").Exists())
				assert.False(t, response.Get("error.type").Exists(), "不应转换成 Ark 业务错误类型")
				var count int64
				require.NoError(t, database.Model(&model.Log{}).Count(&count).Error)
				assert.Zero(t, count, "与文本接口一致，系统定价及额度前置失败不记录使用日志")
			})
		}
	}
}

// 提交前校验、素材重传及任务持久化失败都必须可通过请求 ID 在使用日志检索。
func TestTaskSubmissionErrorsRecordUsageLogs(t *testing.T) {
	database := setupRelayErrorLogDB(t)
	_, transferErr := service.ReuploadUnifiedVideoAssetsForTask(t.Context(), 7, 11, 101, nil, "request-invalid-transfer")
	require.NotNil(t, transferErr)
	require.Contains(t, transferErr.Message, "invalid task asset transfer request")
	for caseIndex, tt := range []struct {
		name, code, message string
		status              int
		local, disabled     bool
	}{
		{"invalid asset transfer", transferErr.Code, transferErr.Message, http.StatusBadRequest, true, false},
		{"validation", "invalid_request", "content is required", http.StatusBadRequest, true, false},
		{"local business uses gateway-like code", "model_price_error", "provider pricing rejected", http.StatusBadRequest, true, false},
		{"reupload pending", "asset_repair_in_progress", "asset is still processing", http.StatusTooManyRequests, true, false},
		{"public asset pending", "public_asset_verification_in_progress", "official asset is being verified", http.StatusTooManyRequests, true, false},
		{"persist failure", "task_persist_failed", "private database connection failed", http.StatusInternalServerError, true, false},
		{"unmarked internal failure", "get_draft_task_failed", "private database query failed", http.StatusInternalServerError, false, false},
		{"capacity", "get_channel_failed", "private channel capacity exhausted", http.StatusTooManyRequests, true, false},
		{"disabled", "invalid_request", "content is required", http.StatusBadRequest, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			constant.ErrorLogEnabled = !tt.disabled
			t.Cleanup(func() { constant.ErrorLogEnabled = true })
			for pathIndex, path := range []string{relayconstant.OfficialVideoTaskPath, relayconstant.VolcArkVideoTaskPath} {
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodPost, path, nil)
				requestID := fmt.Sprintf("request-submit-error-%d-%d", caseIndex, pathIndex)
				ctx.Set(taskSubmissionContextKey, true)
				ctx.Set(common.RequestIdKey, requestID)
				ctx.Set("id", 7)
				ctx.Set("username", "log-owner")
				ctx.Set("token_id", 11)
				ctx.Set("token_name", "test-token")
				ctx.Set("original_model", "seedance-test")
				ctx.Set("group", "default")
				ctx.Set("channel_id", 101)
				ctx.Set("channel_name", "private-channel")
				taskErr := &taskdto.TaskError{
					Code: tt.code, Message: tt.message, StatusCode: tt.status, LocalError: tt.local,
					Data: map[string]any{"internal_diagnostic": "private-data"},
				}
				respondTaskError(ctx, taskErr)
				// 最终出口可被再次调用，内部标记应保证同一失败只写一次。
				recordTaskSubmissionErrorLog(ctx, taskErr)
				assert.Equal(t, tt.status, recorder.Code)
				var entries []model.Log
				require.NoError(t, database.Where("request_id = ?", requestID).Find(&entries).Error)
				if tt.disabled {
					assert.Empty(t, entries)
					continue
				}
				require.Len(t, entries, 1)
				entry := entries[0]
				assert.Equal(t, model.LogTypeError, entry.Type)
				assert.Equal(t, "log-owner", entry.Username)
				assert.Equal(t, 7, entry.UserId)
				assert.Equal(t, 11, entry.TokenId)
				assert.Equal(t, 101, entry.ChannelId)
				assert.Equal(t, "seedance-test", entry.ModelName)
				assert.Equal(t, "test-token", entry.TokenName)
				assert.Equal(t, "default", entry.Group)
				assert.Zero(t, entry.Quota)
				assert.Equal(t, int64(tt.status), gjson.Get(entry.Other, "status_code").Int())
				assert.Equal(t, tt.local, gjson.Get(entry.Other, "admin_info.local_error").Bool())
				assert.Equal(t, tt.code, gjson.Get(entry.Other, "admin_info.internal_code").String())
				if tt.status >= http.StatusInternalServerError {
					assert.NotContains(t, entry.Content, "private database")
				} else if tt.name == "capacity" {
					assert.Contains(t, entry.Content, "No upstream capacity is currently available")
					assert.NotContains(t, entry.Content, "private channel")
				} else {
					assert.Contains(t, entry.Content, tt.message)
				}
				response := gjson.ParseBytes(recorder.Body.Bytes())
				if path == relayconstant.VolcArkVideoTaskPath {
					response = response.Get("error")
				}
				assert.Equal(t, response.Get("code").String(), gjson.Get(entry.Other, "error_code").String())
				assert.Contains(t, entry.Content, response.Get("message").String())
				assert.NotContains(t, entry.Content, "private-data")
				assert.NotContains(t, entry.Content, "private-channel")
				assert.NotContains(t, recorder.Body.String(), "UsageErrorLogged")
			}
		})
	}
}

// 素材重传的专用记录分支也必须使用标准状态码和公开响应，保证任务错误可统一统计。
func TestVideoAssetReuploadUsageLogsMatchTaskResponse(t *testing.T) {
	database := setupRelayErrorLogDB(t)
	for _, tt := range []struct {
		name, code, message string
		status              int
	}{
		{"create rate limited", "QuotaWriteQPMExceeded", "Create asset rate limit exceeded, please retry later.", http.StatusTooManyRequests},
		{"asset waiting", "asset_repair_in_progress", "The asset is still being restored. Please retry the video task later.", http.StatusTooManyRequests},
		{"asset rejected", "InvalidParameter", "source media unavailable", http.StatusBadRequest},
		{"storage failed", "asset_binding_state_save_failed", "private database write failed", http.StatusInternalServerError},
	} {
		for _, path := range []string{relayconstant.OfficialVideoTaskPath, relayconstant.VolcArkVideoTaskPath} {
			t.Run(tt.name+path, func(t *testing.T) {
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodPost, path, nil)
				requestID := t.Name()
				ctx.Set(common.RequestIdKey, requestID)
				ctx.Set(taskSubmissionContextKey, true)
				ctx.Set("id", 7)
				ctx.Set("username", "log-owner")
				ctx.Set("token_id", 11)
				ctx.Set("token_name", "test-token")
				ctx.Set("group", "default")
				info := &relaycommon.RelayInfo{OriginModelName: "seedance-test"}
				materialErr := &service.UnifiedVideoMaterialError{
					Code: tt.code, Message: tt.message, StatusCode: tt.status, AutomaticReupload: true,
				}
				taskErr := service.TaskErrorWrapperLocal(materialErr, materialErr.Code, materialErr.StatusCode)
				taskErr.UsageErrorLogged = recordUnifiedVideoAssetReuploadFailureLog(ctx, info,
					&model.Channel{Id: 101, Name: "target-channel"}, materialErr, true)
				require.True(t, taskErr.UsageErrorLogged)

				// 专用分支已记录时，最终响应出口仍只能保留一条同格式的使用错误日志。
				respondTaskError(ctx, taskErr)
				recordTaskSubmissionErrorLog(ctx, taskErr)
				var entries []model.Log
				require.NoError(t, database.Where("request_id = ?", requestID).Find(&entries).Error)
				require.Len(t, entries, 1)
				entry := entries[0]
				prefix, body, found := strings.Cut(entry.Content, ", ")
				require.True(t, found, "重传失败必须使用 status_code=xxx, JSON 的标准格式")
				assert.Equal(t, fmt.Sprintf("status_code=%d", tt.status), prefix)
				assert.Equal(t, tt.status, recorder.Code)
				assert.JSONEq(t, recorder.Body.String(), body)
				assert.Equal(t, 101, entry.ChannelId)
				assert.Equal(t, "seedance-test", entry.ModelName)
				assert.Equal(t, model.LogTypeError, entry.Type)
				assert.Zero(t, entry.Quota)
				assert.Equal(t, "video_asset_reupload", gjson.Get(entry.Other, "error_type").String())
				assert.EqualValues(t, tt.status, gjson.Get(entry.Other, "status_code").Int())
				assert.Equal(t, tt.code, gjson.Get(entry.Other, "admin_info.internal_code").String())
				assert.Equal(t, tt.message, gjson.Get(entry.Other, "admin_info.reupload_error_message").String())
				if tt.status == http.StatusTooManyRequests && tt.code == "QuotaWriteQPMExceeded" {
					assert.Contains(t, body, "No upstream capacity is currently available")
				}
				if tt.status >= http.StatusInternalServerError {
					assert.NotContains(t, body, "private database")
				}
			})
		}
	}
}

// 真实控制器的素材前置校验提前退出也必须记录，不能依赖已进入上游提交循环。
func TestRelayTaskPreflightFailureRecordsUsageLog(t *testing.T) {
	database := setupRelayErrorLogDB(t)
	policy := operation_setting.GetRetryPolicySetting()
	previousSafety := policy.SafetyEnabled
	policy.SafetyEnabled = true
	t.Cleanup(func() { policy.SafetyEnabled = previousSafety })
	for _, cancelled := range []bool{false, true} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		body := `{"model":"seedance-test","content":[{"type":"draft_task","draft_task":{}}]}`
		if cancelled {
			body = `{"model":"seedance-test","content":[]}`
		}
		ctx.Request = httptest.NewRequest(http.MethodPost, relayconstant.OfficialVideoTaskPath, strings.NewReader(body))
		ctx.Request.Header.Set("Content-Type", "application/json")
		ctx.Set("id", 7)
		ctx.Set("username", "log-owner")
		ctx.Set("original_model", "seedance-test")
		requestID := fmt.Sprint("request-preflight-", cancelled)
		ctx.Set(common.RequestIdKey, requestID)
		t.Cleanup(func() { common.CleanupBodyStorage(ctx) })
		if cancelled {
			requestContext, cancel := context.WithCancel(t.Context())
			cancel()
			ctx.Request = ctx.Request.WithContext(requestContext)
		}
		RelayTask(ctx)

		var entries []model.Log
		require.NoError(t, database.Where("request_id = ?", requestID).Find(&entries).Error)
		require.Len(t, entries, 1)
		assert.Equal(t, model.LogTypeError, entries[0].Type)
		if cancelled {
			assert.Empty(t, recorder.Body.String(), "客户端断开后不发送错误响应，仍须记录提交失败")
			assert.EqualValues(t, 499, gjson.Get(entries[0].Other, "status_code").Int())
		} else {
			assert.Equal(t, http.StatusBadRequest, recorder.Code)
			assert.Contains(t, entries[0].Content, "draft_task.id is required")
			assert.Equal(t, "invalid_request", gjson.Get(entries[0].Other, "error_code").String())
		}
	}
}

// 延迟记录的渠道失败在最终提交出口不能再补记一条。
func TestTaskSubmissionErrorsDoNotDuplicatePendingChannelLogs(t *testing.T) {
	database := setupRelayErrorLogDB(t)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, relayconstant.OfficialVideoTaskPath, nil)
	ctx.Set(taskSubmissionContextKey, true)
	ctx.Set("id", 7)
	ctx.Set(common.RequestIdKey, "request-pending-failure")
	taskErr := service.TaskErrorWrapper(errors.New(`{"error":{"code":"InvalidParameter","message":"invalid duration"}}`), "fail_to_fetch_task", http.StatusBadRequest)
	pending := &pendingChannelFailure{
		channelError: types.ChannelError{ChannelId: 101}, taskError: taskErr,
		err:      types.NewOpenAIError(taskErr.Error, types.ErrorCodeBadResponseStatusCode, taskErr.StatusCode),
		decision: RetryDecision{UpstreamStatusCode: http.StatusBadRequest},
	}
	pending.record(ctx, nil)
	respondTaskError(ctx, taskErr)
	var count int64
	require.NoError(t, database.Model(&model.Log{}).Where("request_id = ?", "request-pending-failure").Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

// 原生任务出口在写响应前同样补记本地错误；普通任务查询不受提交日志改动影响。
func TestTaskSubmissionLoggingDoesNotIncludeQueries(t *testing.T) {
	database := setupRelayErrorLogDB(t)
	for _, submit := range []bool{false, true} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, relayconstant.OfficialVideoTaskPath+"/task-public", nil)
		ctx.Set("id", 7)
		ctx.Set(common.RequestIdKey, fmt.Sprint("request-native-", submit))
		taskErr := service.TaskErrorWrapperLocal(errors.New("content is required"), "invalid_request", http.StatusBadRequest)
		if submit {
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v2/video_generation", nil)
			respondTaskSubmissionError(ctx, taskErr)
		} else {
			respondTaskError(ctx, taskErr)
		}
		var count int64
		require.NoError(t, database.Model(&model.Log{}).Where("request_id = ?", ctx.GetString(common.RequestIdKey)).Count(&count).Error)
		if submit {
			assert.EqualValues(t, 1, count)
		} else {
			assert.Zero(t, count)
		}
	}
}
