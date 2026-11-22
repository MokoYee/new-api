package middleware

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	appI18n "github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestFallbackNativePluginRouteRequiresSharedHostFallback(t *testing.T) {
	tests := []struct {
		name       string
		allowed    bool
		filterKind taskdto.ChannelFilterKind
		noChannel  bool
		want       bool
	}{
		{name: "identity mismatch", allowed: true, filterKind: taskdto.FilterTaskPluginIdentity, want: true},
		{name: "no channel", allowed: true, noChannel: true, want: true},
		{name: "plugin prefix keeps plugin error", allowed: false, filterKind: taskdto.FilterTaskPluginIdentity},
		{name: "unrelated selection error", allowed: true, filterKind: taskdto.FilterRequestPath},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			fallback := false
			requestContext := context.WithValue(context.Background(), constant.ContextKeyPluginRouteFallbackAllowed, testCase.allowed)
			requestContext = context.WithValue(requestContext, constant.ContextKeyPluginRouteFallback, &fallback)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", nil).WithContext(requestContext)
			selectErr := &service.ChannelSelectError{FilterKind: testCase.filterKind, NoAvailableChannel: testCase.noChannel}

			assert.Equal(t, testCase.want, fallbackNativePluginRoute(c, selectErr))
			assert.Equal(t, testCase.want, fallback)
			assert.Equal(t, testCase.want, c.IsAborted())
		})
	}
}

func TestGetModelRequestRecognizesTurboVideoCreatePath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(`{"model":"seedance-video","prompt":"cat"}`))
	c.Request.Header.Set("Content-Type", "application/json")

	modelRequest, shouldSelectChannel, err := getModelRequest(c)
	require.NoError(t, err)
	require.True(t, shouldSelectChannel)
	require.Equal(t, "seedance-video", modelRequest.Model)
	require.Equal(t, relayconstant.RelayModeVideoSubmit, c.GetInt("relay_mode"))
}

func TestGetModelRequestRecognizesOfficialVideoFetchPath(t *testing.T) {
	originalDB := model.DB
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	t.Cleanup(func() {
		model.DB = originalDB
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	task := model.Task{
		TaskID:   "task_official_fetch",
		UserId:   42,
		Platform: constant.TaskPlatform("vvdance"),
		Properties: model.Properties{
			OriginModelName: "doubao-seedance-2-0-mini-260615",
		},
		PrivateData: model.TaskPrivateData{TokenId: 88},
	}
	require.NoError(t, db.Create(&task).Error)

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v3/contents/generations/tasks/task_official_fetch", nil)
	c.Params = gin.Params{{Key: "task_id", Value: "task_official_fetch"}}
	c.Set("id", 42)
	c.Set("token_id", 88)
	common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, true)

	modelRequest, shouldSelectChannel, err := getModelRequest(c)
	require.NoError(t, err)
	require.False(t, shouldSelectChannel)
	require.Equal(t, "doubao-seedance-2-0-mini-260615", modelRequest.Model)
	require.Equal(t, relayconstant.RelayModeVideoFetchByID, c.GetInt("relay_mode"))

	c.Set("token_id", 89)
	require.Empty(t, getTaskOriginModelName(c))

	require.NoError(t, db.Model(&model.Task{}).Where("task_id = ?", task.TaskID).Update("private_data", model.TaskPrivateData{}).Error)
	c.Set("token_id", 88)
	require.Empty(t, getTaskOriginModelName(c))

	c.Request = httptest.NewRequest(http.MethodGet, "/v1/video/generations/task_official_fetch", nil)
	require.Equal(t, "doubao-seedance-2-0-mini-260615", getTaskOriginModelName(c), "旧详情接口继续保持用户级查询语义")
}

func TestOfficialVideoFetchModelLimitDoesNotRevealTaskOwnership(t *testing.T) {
	require.NoError(t, appI18n.Init())
	originalDB := model.DB
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	t.Cleanup(func() {
		model.DB = originalDB
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	for _, task := range []model.Task{
		{
			TaskID:      "task-current-token",
			UserId:      42,
			PrivateData: model.TaskPrivateData{TokenId: 88},
			Properties:  model.Properties{OriginModelName: "seedance-video"},
		},
		{
			TaskID:      "task-other-token",
			UserId:      42,
			PrivateData: model.TaskPrivateData{TokenId: 89},
			Properties:  model.Properties{OriginModelName: "seedance-video"},
		},
		{
			TaskID:     "task-without-token",
			UserId:     42,
			Properties: model.Properties{OriginModelName: "seedance-video"},
		},
	} {
		require.NoError(t, db.Create(&task).Error)
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/api/v3/contents/generations/tasks/:task_id", func(c *gin.Context) {
		c.Set("id", 42)
		c.Set("token_id", 88)
		common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, true)
		c.Next()
	}, Distribute(), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	for _, taskID := range []string{"task-unknown", "task-other-token", "task-without-token"} {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v3/contents/generations/tasks/"+taskID, nil))
		require.Equal(t, http.StatusNoContent, recorder.Code, taskID)
	}

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v3/contents/generations/tasks/task-current-token", nil))
	require.Equal(t, http.StatusForbidden, recorder.Code, "当前 Token 的任务仍必须执行模型权限校验")
}

func TestDistributePreservesGatewayModelErrorsBeforeVolcArkContract(t *testing.T) {
	require.NoError(t, appI18n.Init())
	originalDB := model.DB
	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	originalMainDatabaseType := common.MainDatabaseType()
	originalLogDatabaseType := common.LogDatabaseType()
	originalMaster, originalSQLitePath := common.IsMasterNode, common.SQLitePath
	// 经启动入口初始化保留列名，仅使用内存 SQLite，不执行完整迁移。
	common.IsMasterNode, common.SQLitePath = false, ":memory:"
	t.Setenv("SQL_DSN", "local")
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitDB())
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	model.DB = db
	common.MemoryCacheEnabled = false
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB = originalDB
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
		common.SetDatabaseTypes(originalMainDatabaseType, originalLogDatabaseType)
		common.IsMasterNode, common.SQLitePath = originalMaster, originalSQLitePath
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(common.RequestIdKey, "request-ark-invalid-model")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		c.Next()
	})
	router.POST(relayconstant.VolcArkVideoTaskPath, Distribute(), VolcArkTaskContract(), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	router.POST("/v1/chat/completions", Distribute(), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	priority := int64(0)
	for _, disabledChannel := range []bool{false, true} {
		if disabledChannel {
			require.NoError(t, db.Create(&model.Ability{
				Group: "default", Model: "doubao-seedance-model-does-not-exist", ChannelId: 7001,
				Enabled: false, Priority: &priority,
			}).Error)
		}
		var textResponse string
		for _, path := range []string{"/v1/chat/completions", relayconstant.VolcArkVideoTaskPath} {
			request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"doubao-seedance-model-does-not-exist"}`))
			request.Header.Set("Content-Type", "application/json")
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)
			require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"code":"model_not_found"`)
			assert.Contains(t, recorder.Body.String(), "doubao-seedance-model-does-not-exist")
			assert.Contains(t, recorder.Body.String(), "default")
			assert.Contains(t, recorder.Body.String(), "request-ark-invalid-model")
			if textResponse == "" {
				textResponse = recorder.Body.String()
			} else {
				assert.JSONEq(t, textResponse, recorder.Body.String(), "视频系统前置错误须与文本接口一致")
			}
		}
	}
}

func TestSharedEndpointRebindsToSelectedType61Plugin(t *testing.T) {
	registry := jsplugin.NewRegistry()
	for _, key := range []string{"alpha", "beta"} {
		source := taskResponsesPluginSource(key, 0, `["task-model"]`, `["stream", "sync", "background"]`,
			`renderEvents: function() { return {events: [], done: false}; }, renderFinal: function() { return {}; }`,
			`return {model: ctx.model};`)
		_, err := registry.Register(source, jsplugin.Options{})
		require.NoError(t, err)
	}
	generation := registry.Generation()
	candidates := generation.LookupEndpointCandidates("POST", "/v1/responses", "task-model")
	require.Len(t, candidates, 2)
	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: candidates[0].Plugin})
	c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{Generation: generation, Plugin: candidates[0].Plugin, Protocol: candidates[0].Protocol, Operation: candidates[0].Operation, Model: "task-model", Candidates: candidates})
	c.Set("expected_task_plugin_key", "alpha")
	channel := &model.Channel{Id: 2, Type: constant.ChannelTypeTaskPlugin}
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "unrelated"})
	assert.False(t, channelMatchesExpectedTaskPlugin(c, channel, "alpha"))
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "beta"})
	require.Nil(t, SetupContextForSelectedChannel(c, channel, "task-model"))
	assert.Equal(t, "beta", c.GetString("task_plugin_key"))
	assert.Equal(t, "beta", c.GetString("expected_task_plugin_key"))
	assert.Equal(t, "beta", c.MustGet(jsplugin.ContextKeyPinnedEndpoint).(jsplugin.PinnedEndpoint).Plugin.Meta.Key)
	require.NoError(t, appI18n.Init())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	assert.Contains(t, noAvailableChannelMessage(c, "default", "task-model"), "alpha, beta")
}

// 原生解码之后仍检查渠道分组、令牌模型权限和插件身份，不能跨分组兜底。
func TestOfficialNativeTaskRoutesEnforceGroupsAndModels(t *testing.T) {
	require.NoError(t, appI18n.Init())
	previousDB, previousMemory := model.DB, common.MemoryCacheEnabled
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousMaster, previousSQLitePath := common.IsMasterNode, common.SQLitePath
	// 使用启动入口初始化保留列名；关闭主节点迁移，只创建本测试所需表。
	common.IsMasterNode, common.SQLitePath = false, ":memory:"
	t.Setenv("SQL_DSN", "local")
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitDB())
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	model.DB, common.MemoryCacheEnabled = db, false
	t.Cleanup(func() {
		model.DB, common.MemoryCacheEnabled = previousDB, previousMemory
		common.SetDatabaseTypes(previousMain, previousLog)
		common.IsMasterNode, common.SQLitePath = previousMaster, previousSQLitePath
		sqlDB, err := db.DB()
		require.NoError(t, err)
		require.NoError(t, sqlDB.Close())
	})
	generation := jsplugin.DefaultRegistry.Generation()
	for _, provider := range []struct {
		key, model, path, body string
		channelType            int
	}{
		{"seed-audio", "seed-audio-1.0", "/seed-audio/api/v3/tts/create", `{"model":"seed-audio-1.0","text_prompt":"hello"}`, constant.ChannelTypeVolcSeedAudio},
		{"hailuo", "MiniMax-H3", "/minimax/v2/video_generation", `{"model":"MiniMax-H3","duration":5,"resolution":"768P","ratio":"16:9","content":[{"type":"text","text":"hello"}]}`, constant.ChannelTypeMiniMax},
	} {
		plugin, found := generation.Get(provider.key)
		require.True(t, found)
		var route jsplugin.Route
		for _, candidate := range plugin.Meta.Routes {
			if candidate.Method == http.MethodPost && candidate.Path == provider.path {
				route = candidate
				break
			}
		}
		require.NotEmpty(t, route.Path)
		selected := &model.Channel{Name: provider.key, Key: "private", Status: common.ChannelStatusEnabled, Type: provider.channelType, Models: provider.model, Group: "offered"}
		require.NoError(t, db.Create(selected).Error)
		unrelated := &model.Channel{Name: "unrelated", Key: "private", Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeOpenAI, Models: provider.model, Group: "wrong-plugin"}
		require.NoError(t, db.Create(unrelated).Error)
		priority := int64(0)
		require.NoError(t, db.Create([]model.Ability{
			{Group: "offered", Model: provider.model, ChannelId: selected.Id, Enabled: true, Priority: &priority},
			{Group: "wrong-plugin", Model: provider.model, ChannelId: unrelated.Id, Enabled: true, Priority: &priority},
		}).Error)
		for _, tc := range []struct {
			name, group string
			modelDenied bool
			status      int
		}{
			{"allowed", "offered", false, http.StatusNoContent},
			{"other group denied", "unoffered", false, http.StatusServiceUnavailable},
			{"wrong plugin denied", "wrong-plugin", false, http.StatusServiceUnavailable},
			{"model denied", "offered", true, http.StatusForbidden},
		} {
			t.Run(provider.key+"/"+tc.name, func(t *testing.T) {
				engine := gin.New()
				engine.POST(provider.path, func(c *gin.Context) {
					common.SetContextKey(c, constant.ContextKeyUsingGroup, tc.group)
					common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
					common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, tc.modelDenied)
					common.SetContextKey(c, constant.ContextKeyTokenModelLimit, map[string]bool{"other-model": true})
					c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: plugin})
					c.Set(jsplugin.ContextKeyPinnedRoute, jsplugin.PinnedRoute{Generation: generation, Plugin: plugin, Route: route})
					c.Next()
				}, PrepareTaskPluginRoute(), Distribute(), func(c *gin.Context) {
					assert.Equal(t, selected.Id, c.GetInt("channel_id"))
					assert.Equal(t, provider.channelType, c.GetInt("channel_type"))
					c.Status(http.StatusNoContent)
				})
				request := httptest.NewRequest(http.MethodPost, provider.path, strings.NewReader(provider.body))
				request.Header.Set("Content-Type", "application/json")
				recorder := httptest.NewRecorder()
				engine.ServeHTTP(recorder, request)
				assert.Equal(t, tc.status, recorder.Code, recorder.Body.String())
			})
		}
	}
}
