package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appI18n "github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// 使用实际注册路由验证平台前置错误优先，避免只在测试中调整中间件顺序。
func TestVideoTaskPreflightErrorsMatchTextRoutes(t *testing.T) {
	previousDB, previousLogDB := model.DB, model.LOG_DB
	t.Cleanup(func() { model.DB, model.LOG_DB = previousDB, previousLogDB })
	setupRelayRouterTestDB(t)
	require.NoError(t, appI18n.Init())
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Log{}))
	user := model.User{Username: "gateway-user", Group: "default", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}
	user.SetSetting(dto.UserSetting{VideoMaterialDisabled: true})
	require.NoError(t, model.DB.Create(&user).Error)
	engine := gin.New()
	engine.Use(middleware.RequestId())
	SetRelayRouter(engine)
	SetVideoRouter(engine)
	previousMemoryCache := common.MemoryCacheEnabled
	previousErrorLogEnabled := constant.ErrorLogEnabled
	common.MemoryCacheEnabled = false
	constant.ErrorLogEnabled = true
	t.Cleanup(func() {
		common.MemoryCacheEnabled = previousMemoryCache
		constant.ErrorLogEnabled = previousErrorLogEnabled
	})
	tokens := []model.Token{
		{UserId: user.Id, Key: "gatewaydefaultkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, Group: "default"},
		{UserId: user.Id, Key: "gatewayforbiddenkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, Group: "unavailable-group"},
	}
	require.NoError(t, model.DB.Create(&tokens).Error)
	for _, tt := range []struct {
		name, key, message, code string
		status                   int
	}{
		{"model unavailable", tokens[0].Key, "default", "model_not_found", http.StatusServiceUnavailable},
		{"group forbidden", tokens[1].Key, "unavailable-group", "", http.StatusForbidden},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var textMessage string
			for _, path := range []string{"/v1/chat/completions", "/api/v3/contents/generations/tasks", "/ark/api/v3/contents/generations/tasks"} {
				response := performSecurityJSONRequest(engine, tt.key, http.MethodPost, path,
					`{"model":"doubao-seedance-2-0-mini","content":[{"type":"text","text":"test"}]}`)
				require.Equal(t, tt.status, response.Code, response.Body.String())
				errorBody := gjson.ParseBytes(response.Body.Bytes()).Get("error")
				message := errorBody.Get("message").String()
				assert.Equal(t, tt.code, errorBody.Get("code").String())
				assert.Contains(t, message, tt.message)
				assert.NotContains(t, message, "SQL logic error", "夹具必须命中真实无渠道分支")
				assert.NotEmpty(t, response.Header().Get(common.RequestIdKey))
				assert.Contains(t, message, response.Header().Get(common.RequestIdKey))
				message, _, _ = strings.Cut(message, " (request id:")
				if textMessage == "" {
					textMessage = message
				} else {
					assert.Equal(t, textMessage, message, "配置原因须与文本接口一致")
				}
			}
		})
	}
	var count int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Count(&count).Error)
	assert.Zero(t, count, "系统前置拒绝沿用文本接口策略，不写使用错误日志")
	// 素材限制只作用于素材路由；上面的三种生成协议仍应进入正常的视频选路。
	for _, path := range []string{
		"/api/v3?Action=ListAssets", "/api/v3/?Action=ListAssetGroups",
		"/v1/video/assets/example", "/api/v1/auth/me", "/api/v1/avatars/sessions/example/result",
	} {
		method := http.MethodGet
		if strings.HasPrefix(path, "/api/v3") {
			method = http.MethodPost
		}
		response := performSecurityJSONRequest(engine, tokens[0].Key, method, path, `{}`)
		require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
		assert.Contains(t, response.Body.String(), "AccessDenied")
	}
}

func TestOfficialVideoTaskFetchRouteIsRegistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetVideoRouter(engine)

	for _, route := range engine.Routes() {
		if route.Method == http.MethodGet && route.Path == "/api/v3/contents/generations/tasks/:task_id" {
			assert.Contains(t, route.Handler, "controller.RelayTaskFetch")
			return
		}
	}
	t.Fatal("official video task fetch route is not registered")
}

func TestVideoTaskCallbackRouteAcceptsAnonymousProviderCallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetVideoRouter(engine)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(
		http.MethodPost,
		"/ark/api/v3/contents/generations/tasks/callback",
		strings.NewReader(`{"id":"cgt-callback-route","status":"running"}`),
	)
	request.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Empty(t, recorder.Body.String())
}

func TestVideoVisualValidationCallbackRouteAcceptsAnonymousBrowserRedirect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetVideoRouter(engine)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(
		http.MethodGet,
		"/api/v3/visual-validation/callback?bytedToken=vvs-route-secret&resultCode=10000",
		nil,
	)
	engine.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Empty(t, recorder.Body.String())
}

func TestVolcArkVideoTaskRoutesAreRegistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetVideoRouter(engine)

	wanted := map[string]string{
		http.MethodPost + " /ark/api/v3/contents/generations/tasks":            "controller.RelayTask",
		http.MethodGet + " /ark/api/v3/contents/generations/tasks/:task_id":    "controller.RelayTaskFetch",
		http.MethodDelete + " /ark/api/v3/contents/generations/tasks/:task_id": "controller.DeleteVolcArkVideoTask",
	}
	for _, route := range engine.Routes() {
		key := route.Method + " " + route.Path
		if handler, ok := wanted[key]; ok {
			assert.Contains(t, route.Handler, handler)
			delete(wanted, key)
		}
	}
	assert.Empty(t, wanted)
}

func TestVVDancePrivateAssetRouteIsNotRegistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("FRONTEND_BASE_URL", "https://frontend.example.com")
	previousIsMasterNode := common.IsMasterNode
	common.IsMasterNode = false
	t.Cleanup(func() { common.IsMasterNode = previousIsMasterNode })

	engine := gin.New()
	SetRouter(engine, WebAssets{})
	for _, route := range engine.Routes() {
		require.NotEqual(t, "/api/open/v1/local-assets", route.Path, "VVDance 私有素材公网路由必须保持下线")
	}
}

func TestTurboPrivateMaterialRoutesUseRetiredHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetVideoRouter(engine)

	wanted := map[string]struct{}{
		http.MethodPost + " /api/v1/groups":              {},
		http.MethodGet + " /api/v1/groups":               {},
		http.MethodGet + " /api/v1/groups/:id":           {},
		http.MethodPut + " /api/v1/groups/:id":           {},
		http.MethodDelete + " /api/v1/groups/:id":        {},
		http.MethodPost + " /api/v1/assets":              {},
		http.MethodGet + " /api/v1/assets":               {},
		http.MethodPost + " /api/v1/assets/:id/recreate": {},
		http.MethodGet + " /api/v1/assets/:id":           {},
		http.MethodPut + " /api/v1/assets/:id":           {},
		http.MethodDelete + " /api/v1/assets/:id":        {},
	}
	for _, route := range engine.Routes() {
		key := route.Method + " " + route.Path
		if _, exists := wanted[key]; !exists {
			continue
		}
		assert.Contains(t, route.Handler, "controller.RetiredTurboVideoMaterialEndpoint")
		delete(wanted, key)
	}
	assert.Empty(t, wanted)
}

func TestTurboAuxiliaryRoutesRemainProxied(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetVideoRouter(engine)

	wanted := map[string]string{
		http.MethodGet + " /api/v1/auth/me":                              "controller.ProxyVideoMaterialAuthMe",
		http.MethodPost + " /api/v1/credentials":                         "controller.ProxyVideoMaterialCredentials",
		http.MethodPost + " /api/v1/avatars/sessions":                    "controller.ProxyVideoMaterialAvatarSessions",
		http.MethodGet + " /api/v1/avatars/sessions/:byted_token/result": "controller.ProxyVideoMaterialAvatarSessionResult",
		http.MethodGet + " /api/v1/avatars/sessions/:byted_token/status": "controller.ProxyVideoMaterialAvatarSessionStatus",
	}
	for _, route := range engine.Routes() {
		key := route.Method + " " + route.Path
		handler, exists := wanted[key]
		if !exists {
			continue
		}
		assert.Contains(t, route.Handler, handler)
		assert.NotContains(t, route.Handler, "controller.RetiredTurboVideoMaterialEndpoint")
		delete(wanted, key)
	}
	assert.Empty(t, wanted)
}

func TestUnifiedMaterialAndSharedVideoRoutesRemainRegistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetVideoRouter(engine)

	wanted := map[string]string{
		http.MethodPost + " /api/v3":                                    "controller.ProxyVideoMaterialVolcArk",
		http.MethodPost + " /api/v3/":                                   "controller.ProxyVideoMaterialVolcArk",
		http.MethodPost + " /api/v3/contents/generations/tasks":         "controller.RelayTask",
		http.MethodGet + " /api/v3/contents/generations/tasks/:task_id": "controller.RelayTaskFetch",
		http.MethodGet + " /v1/video/generations/:task_id":              "controller.RelayTaskFetch",
	}
	for _, route := range engine.Routes() {
		key := route.Method + " " + route.Path
		handler, exists := wanted[key]
		if !exists {
			continue
		}
		assert.Contains(t, route.Handler, handler)
		delete(wanted, key)
	}
	assert.Empty(t, wanted)
	for _, route := range engine.Routes() {
		if route.Path == "/v1/video/generations" {
			assert.NotEqual(t, http.MethodPost, route.Method)
		}
	}
}

func TestGetOpenAIVideoRouteHandsNativeXAITaskToPluginQuery(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Task{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 92, Username: "xai-fetch-user", Status: common.UserStatusEnabled, Group: "default", Quota: 100}).Error)
	require.NoError(t, model.DB.Create(&model.Token{UserId: 92, Key: "xaifetch", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}).Error)
	for taskID, requestPath := range map[string]string{"task_xai_native": "/v1/videos/generations", "task_xai_pinned": "/xai/v1/videos/generations", "task_xai_openai": "/v1/videos"} {
		task := &model.Task{
			CreatedAt:  1710000000,
			UpdatedAt:  1710000060,
			TaskID:     taskID,
			Platform:   constant.TaskPlatform("xai"),
			UserId:     92,
			Group:      "default",
			Status:     model.TaskStatusSuccess,
			Progress:   "100%",
			Properties: model.Properties{OriginModelName: "grok-imagine-video"},
			PrivateData: model.TaskPrivateData{
				UpstreamTaskID: "xai-private-1",
				Execution: &model.TaskExecutionSnapshot{
					RequestPath: requestPath,
					TaskPlugin:  &model.TaskPluginSnapshot{Key: "xai"},
				},
			},
		}
		task.SetData(map[string]any{
			"request_id": "xai-private-1",
			"status":     "done",
			"model":      "grok-imagine-video",
			"video":      map[string]any{"url": "https://cdn.example/xai.mp4", "duration": 8},
		})
		require.NoError(t, model.DB.Create(task).Error)
	}

	engine := gin.New()
	SetVideoRouter(engine)
	SetTaskPluginProtocolRouter(engine)
	source, err := plugins.Source("xai")
	require.NoError(t, err)
	registry := jsplugin.NewRegistry()
	_, err = registry.RegisterFactory(source, jsplugin.Options{Key: "xai"})
	require.NoError(t, err)
	require.NoError(t, registry.SetGenerationPreparer(newPluginGenerationBuilder(engine.Routes(), nil, productionPluginRouteHandlers).prepare))
	require.Empty(t, registry.RoutingErrors())
	previousRegistry := defaultPluginDispatcher.registry
	defaultPluginDispatcher.registry = registry
	t.Cleanup(func() { defaultPluginDispatcher.registry = previousRegistry })

	for _, testCase := range []struct {
		taskID     string
		wantStatus string
		wantObject any
	}{
		// Submitted on the xAI route: xAI's own query response.
		{taskID: "task_xai_native", wantStatus: "done"},
		// The same under /xai.
		{taskID: "task_xai_pinned", wantStatus: "done"},
		// Submitted through POST /v1/videos: the OpenAI video object.
		{taskID: "task_xai_openai", wantStatus: "completed", wantObject: "video"},
	} {
		t.Run(testCase.taskID, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/v1/videos/"+testCase.taskID, nil)
			request.Header.Set("Authorization", "Bearer sk-xaifetch")
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)

			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
			var response map[string]any
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			assert.Equal(t, testCase.wantStatus, response["status"])
			assert.Equal(t, testCase.wantObject, response["object"])
			assert.NotContains(t, recorder.Body.String(), "xai-private-1")
		})
	}
}
