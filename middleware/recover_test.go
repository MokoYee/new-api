package middleware_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 已发送的业务错误或流不能被异常兜底追加另一段 JSON；内部诊断只能留在服务端。
func TestPanicRecoveryPreservesClientResponseBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const privatePanic = "private diagnostic https://github.com/Calcium-Ion/new-api"
	for _, tc := range []struct {
		name      string
		initial   string
		status    int
		want      int
		cancelled bool
		ark       bool
		path      string
	}{
		{name: "before response", want: 500},
		{name: "OpenAI before response", path: "/v1/chat/completions", want: 500},
		{name: "after quota rejection", initial: `{"error":{"message":"insufficient quota","type":"new_api_error"},"type":"error"}`, status: 403, want: 403},
		{name: "after stream output", initial: "data: test\n\n", status: 200, want: 200},
		{name: "after headers flushed", status: 202, want: 202},
		{name: "cancelled connection", cancelled: true, want: 200},
		{name: "Ark before response", ark: true, want: 500},
		{name: "Ark unflushed response", ark: true, initial: `{"id":"unfinished"}`, status: 200, want: 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := gin.New()
			engine.Use(middleware.RelayPanicRecover(), middleware.RequestId())
			path := "/v1/messages"
			if tc.path != "" {
				path = tc.path
			}
			if tc.ark {
				engine.Use(middleware.VolcArkTaskContract())
				path = "/ark/api/v3/contents/generations/tasks"
			}
			engine.POST(path, func(c *gin.Context) {
				if tc.status != 0 {
					c.Data(tc.status, "application/json", []byte(tc.initial))
				}
				panic(privatePanic)
			}, func(*gin.Context) { t.Error("panic 后不应继续执行业务处理器") })
			request := httptest.NewRequest(http.MethodPost, path, nil)
			if tc.cancelled {
				ctx, cancel := context.WithCancel(request.Context())
				cancel()
				request = request.WithContext(ctx)
			}
			recorder := httptest.NewRecorder()
			require.NotPanics(t, func() { engine.ServeHTTP(recorder, request) })
			assert.Equal(t, tc.want, recorder.Code)
			body := recorder.Body.String()
			assert.NotContains(t, body, "github.com")
			assert.NotContains(t, body, "private diagnostic")
			if tc.want != 500 {
				assert.Equal(t, tc.initial, body)
				return
			}
			var response struct {
				Type  string `json:"type"`
				Error struct {
					Message string `json:"message"`
					Type    string `json:"type"`
					Code    string `json:"code"`
				} `json:"error"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			assert.Contains(t, response.Error.Message, recorder.Header().Get(common.RequestIdKey))
			assert.NotEmpty(t, response.Error.Message)
			if tc.ark {
				assert.Equal(t, "InternalServiceError", response.Error.Code)
				assert.Equal(t, "InternalServerError", response.Error.Type)
			} else if path == "/v1/messages" {
				assert.Equal(t, "error", response.Type)
				assert.Equal(t, "api_error", response.Error.Type)
			} else {
				assert.Equal(t, "new_api_panic", response.Error.Type)
			}
		})
	}
}

// 从真实 Relay 入口触发余额不足，确认遥测不会产生第二个错误且不会进入上游。
func TestRelayQuotaRejectionRemainsSingle403WithTelemetry(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousDB, previousRedis, previousCount := model.DB, common.RedisEnabled, constant.CountToken
	previousRatios := ratio_setting.ModelRatio2JSONString()
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"claude-3-5-sonnet-20240620":1.5}`))
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousRatios)) })
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate(&model.User{}))
	require.NoError(t, database.Create(&model.User{Id: 7, Username: "quota-rejection", Quota: 1, AffCode: "quota-rejection"}).Error)
	// Keep local token estimation enabled so this test exercises the real
	// insufficient-quota path instead of entering an upstream request with a
	// zero estimate by design.
	model.DB, common.RedisEnabled, constant.CountToken = database, false, true
	t.Cleanup(func() {
		model.DB, common.RedisEnabled, constant.CountToken = previousDB, previousRedis, previousCount
		require.NoError(t, sqlDB.Close())
	})
	t.Setenv("GATEWAY_TELEMETRY_OUTCOMES_ENABLED", "false")
	t.Setenv("GATEWAY_TELEMETRY_TRACES_ENABLED", "false")
	for _, enabled := range []string{"false", "true"} {
		t.Run(enabled, func(t *testing.T) {
			t.Setenv("GATEWAY_TELEMETRY_ENABLED", enabled)
			panicked := false
			engine := gin.New()
			engine.Use(gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, _ any) {
				panicked = true
				c.Abort()
			}), middleware.RequestId(), middleware.BodyStorageCleanup())
			engine.POST("/v1/messages", func(c *gin.Context) {
				common.SetContextKey(c, constant.ContextKeyUserId, 7)
				common.SetContextKey(c, constant.ContextKeyOriginalModel, "claude-3-5-sonnet-20240620")
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
				common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
				common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
				controller.Relay(c, types.RelayFormatClaude)
			})
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude-3-5-sonnet-20240620","max_tokens":1000,"messages":[{"role":"user","content":"test"}]}`))
			request.Header.Set("Content-Type", "application/json")
			engine.ServeHTTP(recorder, request)
			assert.False(t, panicked)
			require.Equal(t, http.StatusForbidden, recorder.Code, recorder.Body.String())
			var response struct {
				Type  string `json:"type"`
				Error struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			assert.Equal(t, "error", response.Type)
			assert.Contains(t, strings.ToLower(response.Error.Message), "quota")
			assert.Contains(t, response.Error.Message, recorder.Header().Get(common.RequestIdKey))
			var user model.User
			require.NoError(t, database.Select("quota", "used_quota").First(&user, 7).Error)
			assert.Equal(t, 1, user.Quota)
			assert.Zero(t, user.UsedQuota)
		})
	}
}

// 预扣等提前失败尚未初始化 ChannelMeta，收尾统计必须仍能结束且不污染原响应。
func TestTelemetryFinalizationBeforeChannelSelectionDoesNotPanic(t *testing.T) {
	t.Setenv("GATEWAY_TELEMETRY_ENABLED", "true")
	t.Setenv("GATEWAY_TELEMETRY_OUTCOMES_ENABLED", "false")
	t.Setenv("GATEWAY_TELEMETRY_TRACES_ENABLED", "false")
	for _, mode := range []string{"failure", "success", "panic", "previous attempt failure"} {
		t.Run(mode, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			service.InitializeGatewayTelemetry(c, types.RelayFormatClaude)
			info := relaycommon.GenRelayInfoClaude(c, nil)
			require.Nil(t, info.ChannelMeta)
			if mode == "previous attempt failure" {
				service.CaptureGatewayTelemetryAttempt(c, service.GatewayTelemetryAttempt{
					ChannelID: 7, UpstreamStatusCode: 503, StartedAt: time.Now().UnixMilli(),
				})
			}
			const original = `{"error":{"message":"insufficient quota","type":"new_api_error"},"type":"error"}`
			c.Data(http.StatusForbidden, "application/json", []byte(original))
			require.NotPanics(t, func() {
				switch mode {
				case "failure":
					err := types.NewErrorWithStatusCode(errors.New("insufficient quota"), types.ErrorCodeInsufficientUserQuota, http.StatusForbidden)
					service.FinalizeGatewayTelemetryFailure(c, info, err)
				case "panic":
					service.FinalizeGatewayTelemetryPanic(c, info)
				default:
					service.FinalizeGatewayTelemetrySuccess(c, info, service.GatewayTelemetryUsage{})
				}
			})
			assert.Equal(t, http.StatusForbidden, recorder.Code)
			assert.Equal(t, original, recorder.Body.String())
		})
	}
}
