package middleware

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appI18n "github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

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

func TestDistributeReturnsVolcArkModelNotFoundWithoutMaskingChannelOutage(t *testing.T) {
	require.NoError(t, appI18n.Init())
	originalDB := model.DB
	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	originalMainDatabaseType := common.MainDatabaseType()
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	model.DB = db
	common.MemoryCacheEnabled = false
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB = originalDB
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
		common.SetMainDatabaseType(originalMainDatabaseType)
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(VolcArkTaskContract())
	router.POST(relayconstant.VolcArkVideoTaskPath, func(c *gin.Context) {
		c.Set(common.RequestIdKey, "request-ark-invalid-model")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		c.Next()
	}, Distribute(), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	invalidRequest := httptest.NewRequest(http.MethodPost, relayconstant.VolcArkVideoTaskPath, strings.NewReader(`{"model":"doubao-seedance-model-does-not-exist"}`))
	invalidRequest.Header.Set("Content-Type", "application/json")
	invalidRecorder := httptest.NewRecorder()
	router.ServeHTTP(invalidRecorder, invalidRequest)
	require.Equal(t, http.StatusBadRequest, invalidRecorder.Code)
	require.JSONEq(t, `{
		"error":{
			"code":"InvalidEndpointOrModel.NotFound",
			"message":"The model or endpoint doubao-seedance-model-does-not-exist does not exist or you do not have access to it. (request id: request-ark-invalid-model)",
			"param":"",
			"type":"BadRequest"
		}
	}`, invalidRecorder.Body.String())

	priority := int64(0)
	require.NoError(t, db.Create(&model.Ability{
		Group: "default", Model: "doubao-seedance-model-does-not-exist", ChannelId: 7001,
		Enabled: false, Priority: &priority,
	}).Error)
	unavailableRequest := httptest.NewRequest(http.MethodPost, relayconstant.VolcArkVideoTaskPath, strings.NewReader(`{"model":"doubao-seedance-model-does-not-exist"}`))
	unavailableRequest.Header.Set("Content-Type", "application/json")
	unavailableRecorder := httptest.NewRecorder()
	router.ServeHTTP(unavailableRecorder, unavailableRequest)
	require.Equal(t, http.StatusServiceUnavailable, unavailableRecorder.Code)
	require.JSONEq(t, `{
		"error":{
			"code":"InternalServiceError",
			"message":"The service encountered an internal error.",
			"type":"InternalServerError"
		}
	}`, unavailableRecorder.Body.String())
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
