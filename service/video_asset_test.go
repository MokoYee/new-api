package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupVideoAssetServiceTestDB(t *testing.T) {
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
	require.NoError(t, db.AutoMigrate(
		&model.Channel{}, &model.Ability{}, &model.MaterialLibrary{}, &model.MaterialLibraryChannel{}, &model.VideoAsset{},
		&model.VideoAssetBinding{}, &model.VideoAssetCreationAttempt{}, &model.VideoAssetGroup{}, &model.VideoAssetGroupMaterialBinding{},
	))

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

func insertVideoAssetServiceChannel(t *testing.T, channel model.Channel, group, modelName string, priority int64, weight uint) {
	t.Helper()
	require.NoError(t, model.DB.Create(&channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{
		Group:     group,
		Model:     modelName,
		ChannelId: channel.Id,
		Enabled:   channel.Status == common.ChannelStatusEnabled,
		Priority:  &priority,
		Weight:    weight,
	}).Error)
}

func TestSelectVideoAssetChannelSkipsNonAssetChannels(t *testing.T) {
	setupVideoAssetServiceTestDB(t)

	const modelName = "dreamina-seedance-2-0-260128"
	highPriority := int64(20)
	lowPriority := int64(10)
	assetSetting, err := common.Marshal(relaydto.ChannelSettings{AssetAdapter: VideoAssetAdapterXingyunTC})
	require.NoError(t, err)

	insertVideoAssetServiceChannel(t, model.Channel{
		Id:       1,
		Type:     constant.ChannelTypeGenericVideo,
		Key:      "key-1",
		Status:   common.ChannelStatusEnabled,
		Name:     "video-only",
		Priority: &highPriority,
	}, "default", modelName, highPriority, 0)
	insertVideoAssetServiceChannel(t, model.Channel{
		Id:       2,
		Type:     constant.ChannelTypeGenericVideo,
		Key:      "key-2",
		Status:   common.ChannelStatusEnabled,
		Name:     "asset-capable",
		Setting:  common.GetPointer(string(assetSetting)),
		Priority: &lowPriority,
	}, "default", modelName, lowPriority, 0)

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")

	channel, group, err := SelectVideoAssetChannel(ctx, modelName)
	require.NoError(t, err)
	require.Equal(t, "default", group)
	require.NotNil(t, channel)
	require.Equal(t, 2, channel.Id)
}

func TestSelectVideoAssetChannelRespectsAutoGroupPermissions(t *testing.T) {
	setupVideoAssetServiceTestDB(t)

	const modelName = "dreamina-seedance-2-0-260128"
	priority := int64(1)
	assetSetting, err := common.Marshal(relaydto.ChannelSettings{AssetAdapter: VideoAssetAdapterXingyunTC})
	require.NoError(t, err)
	insertVideoAssetServiceChannel(t, model.Channel{
		Id:       10,
		Type:     constant.ChannelTypeGenericVideo,
		Key:      "key-10",
		Status:   common.ChannelStatusEnabled,
		Name:     "vip-only-asset",
		Setting:  common.GetPointer(string(assetSetting)),
		Priority: &priority,
	}, "vip", modelName, priority, 0)

	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["vip"]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"default"}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
	})

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "auto")
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")

	channel, group, err := SelectVideoAssetChannel(ctx, modelName)
	require.NoError(t, err)
	require.Equal(t, "auto", group)
	require.Nil(t, channel)
}

func TestXingyunTCAssetAdapterCreate(t *testing.T) {
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		require.Equal(t, "Bearer asset-key", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")

		switch r.Method + " " + r.URL.Path {
		case http.MethodPost + " /api/v1/tc/groups":
			_, _ = w.Write([]byte(`{"id":"group-1"}`))
		case http.MethodPost + " /api/v1/tc/assets":
			_, _ = w.Write([]byte(`{"id":"asset-upstream-1","status":"processing"}`))
		case http.MethodGet + " /api/v1/tc/assets/asset-upstream-1":
			_, _ = w.Write([]byte(`{"id":"asset-upstream-1","status":"completed"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	adapter := &XingyunTCAssetAdapter{
		BaseURL:           server.URL,
		APIKey:            "asset-key",
		PollInterval:      time.Millisecond,
		PollTimeout:       time.Second,
		HTTPClient:        server.Client(),
		CreateGroupPrefix: "test-assets",
	}

	result, err := adapter.Create(context.Background(), dto.VideoAssetCreateRequest{
		Model:     "dreamina-seedance-2-0-260128",
		AssetType: "Image",
		URL:       "https://example.com/input.jpg",
	})

	require.NoError(t, err)
	require.Equal(t, "asset-upstream-1", result.UpstreamAssetID)
	require.Equal(t, "asset://asset-upstream-1", result.UpstreamAssetURL)
	require.Equal(t, "completed", result.Status)
	require.Equal(t, []string{
		http.MethodPost + " /api/v1/tc/groups",
		http.MethodPost + " /api/v1/tc/assets",
		http.MethodGet + " /api/v1/tc/assets/asset-upstream-1",
	}, calls)
}
