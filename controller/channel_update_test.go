package controller

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupChannelUpdateTestDB(t *testing.T) {
	t.Helper()

	gin.SetMode(gin.TestMode)
	originalDB := model.DB
	originalLogDB := model.LOG_DB
	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	originalRedisEnabled := common.RedisEnabled
	originalMainDatabaseType := common.MainDatabaseType()
	originalLogDatabaseType := common.LogDatabaseType()

	common.MemoryCacheEnabled = false
	common.RedisEnabled = false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Channel{}, &model.Ability{}, &model.Log{}))

	t.Cleanup(func() {
		model.DB = originalDB
		model.LOG_DB = originalLogDB
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
		common.RedisEnabled = originalRedisEnabled
		common.SetDatabaseTypes(originalMainDatabaseType, originalLogDatabaseType)
		sqlDB, sqlErr := db.DB()
		if sqlErr == nil {
			_ = sqlDB.Close()
		}
	})
}

func insertVVDanceChannelForUpdate(t *testing.T) model.Channel {
	t.Helper()

	baseURL := "https://vvdance.example.com"
	priority := int64(100)
	weight := uint(20)
	channel := model.Channel{
		Id:            68,
		Type:          constant.ChannelTypeVVDance,
		Key:           "api-key|api-secret",
		Status:        common.ChannelStatusEnabled,
		Name:          "vvdance",
		BaseURL:       &baseURL,
		Models:        "doubao-seedance-2-0-mini-260615",
		Group:         "default",
		Priority:      &priority,
		Weight:        &weight,
		OtherSettings: "{}",
	}
	require.NoError(t, model.DB.Create(&channel).Error)
	require.NoError(t, channel.AddAbilities(nil))
	return channel
}

func insertTurboChannelForUpdate(t *testing.T) model.Channel {
	t.Helper()

	baseURL := "https://video.example.com"
	setting := `{"force_format":true,"proxy":"https://proxy.example.com","asset_base_url":"https://assets-old.example.com","video_cdn_base_url":"https://cdn-old.example.com"}`
	channel := model.Channel{
		Id:            69,
		Type:          constant.ChannelTypeTurboVideo,
		Key:           "test-key",
		Status:        common.ChannelStatusEnabled,
		Name:          "turbo",
		BaseURL:       &baseURL,
		Models:        "doubao-seedance-2-0-mini",
		Group:         "default",
		Setting:       common.GetPointer(setting),
		OtherSettings: "{}",
	}
	require.NoError(t, model.DB.Create(&channel).Error)
	require.NoError(t, channel.AddAbilities(nil))
	return channel
}

func insertECloudDanceChannelForUpdate(t *testing.T) model.Channel {
	t.Helper()

	baseURL := "https://video.example.com/api/v3"
	setting := `{"proxy":"","asset_base_url":"https://material-old.example.com","asset_pool_id":"CIDC-CORE-00"}`
	channel := model.Channel{
		Id:            70,
		Type:          constant.ChannelTypeECloudDance,
		Key:           "video-key|material-access|material-secret",
		Status:        common.ChannelStatusEnabled,
		Name:          "ecloud-dance",
		BaseURL:       &baseURL,
		Models:        "doubao-seedance-2.0",
		Group:         "default",
		Setting:       common.GetPointer(setting),
		OtherSettings: "{}",
	}
	require.NoError(t, model.DB.Create(&channel).Error)
	require.NoError(t, channel.AddAbilities(nil))
	return channel
}

func insertSeedanceBearerChannelForUpdate(t *testing.T) model.Channel {
	t.Helper()

	baseURL := "https://video.example.com/api/v3"
	setting := `{"asset_project_name":"default"}`
	channel := model.Channel{
		Id:            71,
		Type:          constant.ChannelTypeSeedanceBearer,
		Key:           "sk-seedance-test",
		Status:        common.ChannelStatusEnabled,
		Name:          "seedance-channel",
		BaseURL:       &baseURL,
		Models:        "doubao-seedance-2-5-260628",
		Group:         "default",
		Setting:       common.GetPointer(setting),
		OtherSettings: "{}",
	}
	require.NoError(t, model.DB.Create(&channel).Error)
	require.NoError(t, channel.AddAbilities(nil))
	return channel
}

func performChannelUpdate(t *testing.T, body string) (bool, string) {
	t.Helper()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPut, "/api/channel/", bytes.NewBufferString(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set("id", 9876)
	ctx.Set("role", common.RoleAdminUser)

	UpdateChannel(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	return response.Success, response.Message
}

func TestUpdateChannelTurboOperationalURLs(t *testing.T) {
	setupChannelUpdateTestDB(t)
	origin := insertTurboChannelForUpdate(t)

	setting := `{"force_format":true,"proxy":"https://proxy.example.com","asset_base_url":"https://assets-new.example.com","video_cdn_base_url":"https://cdn-new.example.com"}`
	success, message := performChannelUpdate(t, fmt.Sprintf(`{"id":%d,"setting":%q}`, origin.Id, setting))
	require.True(t, success, message)

	updated, err := model.GetChannelById(origin.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "https://assets-new.example.com", updated.GetSetting().AssetBaseURL)
	assert.Equal(t, "https://cdn-new.example.com", updated.GetSetting().VideoCDNBaseURL)
	assert.Equal(t, "https://proxy.example.com", updated.GetSetting().Proxy)

	t.Run("invalid cdn url is rejected", func(t *testing.T) {
		invalidSetting := `{"force_format":true,"proxy":"https://proxy.example.com","asset_base_url":"https://assets-new.example.com","video_cdn_base_url":"http://cdn.example.com"}`
		success, message := performChannelUpdate(t, fmt.Sprintf(`{"id":%d,"setting":%q}`, origin.Id, invalidSetting))

		assert.False(t, success)
		assert.Contains(t, message, "HTTPS")
	})

	t.Run("other setting fields remain sensitive", func(t *testing.T) {
		sensitiveSetting := `{"force_format":true,"proxy":"https://changed.example.com","asset_base_url":"https://assets-new.example.com","video_cdn_base_url":"https://cdn-new.example.com"}`
		success, _ := performChannelUpdate(t, fmt.Sprintf(`{"id":%d,"setting":%q}`, origin.Id, sensitiveSetting))

		assert.False(t, success)
		unchanged, err := model.GetChannelById(origin.Id, true)
		require.NoError(t, err)
		assert.Equal(t, "https://proxy.example.com", unchanged.GetSetting().Proxy)
	})
}

func TestUpdateChannelVVDancePartialRoutingFields(t *testing.T) {
	tests := []struct {
		name         string
		body         string
		wantPriority int64
		wantWeight   int
	}{
		{
			name:         "priority only",
			body:         `{"id":68,"priority":1}`,
			wantPriority: 1,
			wantWeight:   20,
		},
		{
			name:         "explicit zero weight",
			body:         `{"id":68,"weight":0}`,
			wantPriority: 100,
			wantWeight:   0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupChannelUpdateTestDB(t)
			origin := insertVVDanceChannelForUpdate(t)

			success, message := performChannelUpdate(t, tt.body)

			assert.True(t, success, message)
			updated, err := model.GetChannelById(origin.Id, true)
			require.NoError(t, err)
			assert.Equal(t, constant.ChannelTypeVVDance, updated.Type)
			assert.Equal(t, origin.Key, updated.Key)
			assert.Equal(t, origin.Name, updated.Name)
			assert.Equal(t, origin.Models, updated.Models)
			assert.Equal(t, origin.Group, updated.Group)
			assert.Equal(t, tt.wantPriority, updated.GetPriority())
			assert.Equal(t, tt.wantWeight, updated.GetWeight())

			var ability model.Ability
			require.NoError(t, model.DB.Where("channel_id = ?", origin.Id).First(&ability).Error)
			require.NotNil(t, ability.Priority)
			assert.Equal(t, tt.wantPriority, *ability.Priority)
			assert.Equal(t, uint(tt.wantWeight), ability.Weight)
		})
	}
}

func TestUpdateChannelVVDanceExplicitTypeChangeStillRequiresNewKey(t *testing.T) {
	setupChannelUpdateTestDB(t)
	origin := insertVVDanceChannelForUpdate(t)

	success, message := performChannelUpdate(t, `{"id":68,"type":1}`)

	assert.False(t, success)
	assert.Contains(t, message, "必须填写新的 API Key")
	updated, err := model.GetChannelById(origin.Id, true)
	require.NoError(t, err)
	assert.Equal(t, constant.ChannelTypeVVDance, updated.Type)
	assert.Equal(t, origin.Key, updated.Key)
}

func TestUpdateChannelECloudDanceMaterialSettingsPreservesCredentials(t *testing.T) {
	setupChannelUpdateTestDB(t)
	origin := insertECloudDanceChannelForUpdate(t)
	setting := `{"proxy":"","asset_base_url":"https://material-new.example.com","asset_pool_id":"CIDC-CORE-01"}`

	success, message := performChannelUpdate(t, fmt.Sprintf(`{"id":%d,"setting":%q}`, origin.Id, setting))
	require.True(t, success, message)

	updated, err := model.GetChannelById(origin.Id, true)
	require.NoError(t, err)
	assert.Equal(t, origin.Key, updated.Key)
	assert.Equal(t, "https://material-new.example.com", updated.GetSetting().AssetBaseURL)
	assert.Equal(t, "CIDC-CORE-01", updated.GetSetting().AssetPoolID)
}

func TestUpdateChannelECloudDanceRejectsCredentialFormatChanges(t *testing.T) {
	t.Run("switching away requires a new credential", func(t *testing.T) {
		setupChannelUpdateTestDB(t)
		origin := insertECloudDanceChannelForUpdate(t)

		success, message := performChannelUpdate(t, fmt.Sprintf(`{"id":%d,"type":1}`, origin.Id))
		assert.False(t, success)
		assert.Contains(t, message, "必须填写新的 API Key")
	})

	t.Run("partial replacement is rejected", func(t *testing.T) {
		setupChannelUpdateTestDB(t)
		origin := insertECloudDanceChannelForUpdate(t)
		setting := `{"asset_base_url":"https://material-old.example.com","asset_pool_id":"CIDC-CORE-00"}`

		success, message := performChannelUpdate(t, fmt.Sprintf(
			`{"id":%d,"type":%d,"key":"new-video-key","base_url":"https://video.example.com/api/v3","setting":%q}`,
			origin.Id,
			constant.ChannelTypeECloudDance,
			setting,
		))
		assert.False(t, success)
		assert.Contains(t, message, "凭证格式错误")
	})
}

func TestUpdateChannelECloudDanceRejectsMaterialBaseURLPath(t *testing.T) {
	setupChannelUpdateTestDB(t)
	origin := insertECloudDanceChannelForUpdate(t)
	setting := `{"asset_base_url":"https://material.example.com/api","asset_pool_id":"CIDC-CORE-00"}`

	success, message := performChannelUpdate(t, fmt.Sprintf(`{"id":%d,"setting":%q}`, origin.Id, setting))
	assert.False(t, success)
	assert.Contains(t, message, "without a path")
}

func TestUpdateChannelSeedanceBearerRejectsInsecurePartialBaseURL(t *testing.T) {
	setupChannelUpdateTestDB(t)
	origin := insertSeedanceBearerChannelForUpdate(t)

	success, message := performChannelUpdate(t, fmt.Sprintf(`{"id":%d,"base_url":"http://video.example.com/api/v3"}`, origin.Id))

	assert.False(t, success)
	assert.Contains(t, message, "HTTPS")
	updated, err := model.GetChannelById(origin.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "https://video.example.com/api/v3", updated.GetBaseURL())
}
