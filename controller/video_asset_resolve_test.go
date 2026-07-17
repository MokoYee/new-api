package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupVideoAssetResolveTestDB(t *testing.T) {
	t.Helper()

	gin.SetMode(gin.TestMode)
	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	originalMainDatabaseType := common.MainDatabaseType()
	originalLogDatabaseType := common.LogDatabaseType()
	common.MemoryCacheEnabled = false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	originalDB := model.DB
	originalLOGDB := model.LOG_DB

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.VideoAsset{}))

	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	t.Cleanup(func() {
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
		common.SetDatabaseTypes(originalMainDatabaseType, originalLogDatabaseType)
		model.DB = originalDB
		model.LOG_DB = originalLOGDB
	})
}

func insertVideoAssetResolveChannel(t *testing.T, id int, group, modelName string) {
	t.Helper()
	priority := int64(1)
	weight := uint(0)
	require.NoError(t, model.DB.Create(&model.Channel{
		Id:       id,
		Type:     constant.ChannelTypeGenericVideo,
		Key:      fmt.Sprintf("key-%d", id),
		Status:   common.ChannelStatusEnabled,
		Name:     fmt.Sprintf("channel-%d", id),
		Priority: &priority,
		Weight:   &weight,
	}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{
		Group:     group,
		Model:     modelName,
		ChannelId: id,
		Enabled:   true,
		Priority:  &priority,
		Weight:    weight,
	}).Error)
}

func insertVideoAssetResolveAsset(t *testing.T, publicID string, userID int, channelID int, status string, upstreamURL string) {
	t.Helper()
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    publicID,
		UserID:           userID,
		TokenID:          8,
		Model:            "dreamina-seedance-2-0-260128",
		ModelFamily:      "dreamina",
		ChannelID:        channelID,
		Provider:         service.VideoAssetAdapterXingyunTC,
		AssetType:        "Image",
		Status:           status,
		SourceURL:        "https://example.com/input.jpg",
		UpstreamAssetID:  strings.TrimPrefix(upstreamURL, model.VideoAssetURLPrefix),
		UpstreamAssetURL: upstreamURL,
	}))
}

func newVideoAssetResolveContext(t *testing.T, body string) *gin.Context {
	t.Helper()
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set("id", 7)
	ctx.Set("token_id", 8)
	common.SetContextKey(ctx, constant.ContextKeyUserId, 7)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimitEnabled, false)
	return ctx
}

func TestResolveVideoAssetsForTaskRejectsUnknownVVDanceAsset(t *testing.T) {
	setupVideoAssetResolveTestDB(t)

	const modelName = "dreamina-seedance-2-0-260128"
	insertVideoAssetResolveChannel(t, 10, "default", modelName)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 10).Update("type", constant.ChannelTypeVVDance).Error)

	ctx := newVideoAssetResolveContext(t, `{
		"model":"dreamina-seedance-2-0-260128",
		"content":[{"type":"image_url","image_url":{"url":"asset://unknown"}}]
	}`)
	info := &relaycommon.RelayInfo{OriginModelName: modelName}

	taskErr := resolveVideoAssetsForTask(ctx, info)
	require.NotNil(t, taskErr)
	require.Equal(t, "resolve_video_assets_failed", taskErr.Code)
}

func TestResolveVideoAssetsForTaskRejectsOtherTokenVVDanceAsset(t *testing.T) {
	setupVideoAssetResolveTestDB(t)

	const modelName = "dreamina-seedance-2-0-260128"
	insertVideoAssetResolveChannel(t, 10, "default", modelName)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 10).Update("type", constant.ChannelTypeVVDance).Error)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-other-token",
		UserID:           7,
		TokenID:          9,
		ChannelID:        10,
		Provider:         model.VideoAssetProviderVVDance,
		AssetType:        "image",
		Status:           "completed",
		UpstreamAssetID:  "upstream-other-token",
		UpstreamAssetURL: "asset://upstream-other-token",
	}))

	ctx := newVideoAssetResolveContext(t, `{
		"model":"dreamina-seedance-2-0-260128",
		"content":[{"type":"image_url","image_url":{"url":"asset://asset-other-token"}}]
	}`)
	taskErr := resolveVideoAssetsForTask(ctx, &relaycommon.RelayInfo{OriginModelName: modelName})

	require.NotNil(t, taskErr)
	require.Equal(t, "resolve_video_assets_failed", taskErr.Code)
}

func readVideoAssetResolveBody(t *testing.T, ctx *gin.Context) string {
	t.Helper()
	data, err := io.ReadAll(ctx.Request.Body)
	require.NoError(t, err)
	return string(data)
}

func TestResolveVideoAssetsForTaskRewritesBodyAndLocksChannel(t *testing.T) {
	setupVideoAssetResolveTestDB(t)

	const modelName = "dreamina-seedance-2-0-260128"
	insertVideoAssetResolveChannel(t, 10, "default", modelName)
	insertVideoAssetResolveAsset(t, "asset-public-1", 7, 10, "completed", "asset://asset-upstream-1")

	ctx := newVideoAssetResolveContext(t, `{
		"model":"dreamina-seedance-2-0-260128",
		"content":[
			{"type":"text","text":"sword mecha armor"},
			{"type":"image_url","image_url":{"url":"asset://asset-public-1"}}
		]
	}`)
	info := &relaycommon.RelayInfo{OriginModelName: modelName}

	taskErr := resolveVideoAssetsForTask(ctx, info)
	require.Nil(t, taskErr)
	require.JSONEq(t, `{
		"model":"dreamina-seedance-2-0-260128",
		"content":[
			{"type":"text","text":"sword mecha armor"},
			{"type":"image_url","image_url":{"url":"asset://asset-upstream-1"}}
		]
	}`, readVideoAssetResolveBody(t, ctx))

	locked, ok := info.LockedChannel.(*model.Channel)
	require.True(t, ok)
	require.Equal(t, 10, locked.Id)
	require.Nil(t, info.ChannelMeta)
	require.Equal(t, 10, common.GetContextKeyInt(ctx, constant.ContextKeyChannelId))
	require.Equal(t, "key-10", common.GetContextKeyString(ctx, constant.ContextKeyChannelKey))
}

func TestResolveVideoAssetsForTaskRejectsDifferentChannels(t *testing.T) {
	setupVideoAssetResolveTestDB(t)

	const modelName = "dreamina-seedance-2-0-260128"
	insertVideoAssetResolveChannel(t, 10, "default", modelName)
	insertVideoAssetResolveChannel(t, 11, "default", modelName)
	insertVideoAssetResolveAsset(t, "asset-public-a", 7, 10, "completed", "asset://asset-upstream-a")
	insertVideoAssetResolveAsset(t, "asset-public-b", 7, 11, "completed", "asset://asset-upstream-b")

	ctx := newVideoAssetResolveContext(t, `{
		"model":"dreamina-seedance-2-0-260128",
		"content":[
			{"type":"image_url","image_url":{"url":"asset://asset-public-a"}},
			{"type":"image_url","image_url":{"url":"asset://asset-public-b"}}
		]
	}`)
	info := &relaycommon.RelayInfo{OriginModelName: modelName}

	taskErr := resolveVideoAssetsForTask(ctx, info)
	require.NotNil(t, taskErr)
	require.Equal(t, "assets_channel_mismatch", taskErr.Code)
	require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
}

func TestResolveVideoAssetsForTaskRejectsGroupForbiddenChannel(t *testing.T) {
	setupVideoAssetResolveTestDB(t)

	const modelName = "dreamina-seedance-2-0-260128"
	insertVideoAssetResolveChannel(t, 10, "vip", modelName)
	insertVideoAssetResolveAsset(t, "asset-public-1", 7, 10, "completed", "asset://asset-upstream-1")

	ctx := newVideoAssetResolveContext(t, `{
		"model":"dreamina-seedance-2-0-260128",
		"content":[{"type":"image_url","image_url":{"url":"asset://asset-public-1"}}]
	}`)
	info := &relaycommon.RelayInfo{OriginModelName: modelName}

	taskErr := resolveVideoAssetsForTask(ctx, info)
	require.NotNil(t, taskErr)
	require.Equal(t, "asset_channel_forbidden", taskErr.Code)
	require.Equal(t, http.StatusForbidden, taskErr.StatusCode)
}

func TestResolveVideoAssetsForTaskSetsMatchedAutoGroup(t *testing.T) {
	setupVideoAssetResolveTestDB(t)

	const modelName = "dreamina-seedance-2-0-260128"
	insertVideoAssetResolveChannel(t, 10, "vip", modelName)
	insertVideoAssetResolveAsset(t, "asset-public-1", 7, 10, "completed", "asset://asset-upstream-1")

	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["default","vip"]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"default","vip":"vip"}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
	})

	ctx := newVideoAssetResolveContext(t, `{
		"model":"dreamina-seedance-2-0-260128",
		"content":[{"type":"image_url","image_url":{"url":"asset://asset-public-1"}}]
	}`)
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "auto")
	info := &relaycommon.RelayInfo{OriginModelName: modelName}

	taskErr := resolveVideoAssetsForTask(ctx, info)
	require.Nil(t, taskErr)
	require.Equal(t, "vip", common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup))
}
