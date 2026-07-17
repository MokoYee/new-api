package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	vvdancepkg "github.com/QuantumNous/new-api/pkg/vvdance"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupVVDanceAssetTestDB(t *testing.T) {
	t.Helper()
	originalDB := model.DB
	originalLogDB := model.LOG_DB
	originalMemoryCache := common.MemoryCacheEnabled
	originalMainDBType := common.MainDatabaseType()
	originalLogDBType := common.LogDatabaseType()
	common.MemoryCacheEnabled = false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.VideoAsset{}, &model.SystemTask{}, &model.SystemTaskLock{}))

	t.Cleanup(func() {
		model.DB = originalDB
		model.LOG_DB = originalLogDB
		common.MemoryCacheEnabled = originalMemoryCache
		common.SetDatabaseTypes(originalMainDBType, originalLogDBType)
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
}

func newVVDanceAssetTestContext(t *testing.T, tokenID int, group string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/open/v1/local-assets", nil)
	ctx.Set("id", 7)
	ctx.Set("token_id", tokenID)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, group)
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, group)
	return ctx
}

func insertVVDanceAssetTestChannel(t *testing.T, id int, baseURL, group string, status int) {
	t.Helper()
	require.NoError(t, model.DB.Create(&model.Channel{
		Id:      id,
		Type:    constant.ChannelTypeVVDance,
		Key:     "api-key|api-secret",
		Status:  status,
		Name:    fmt.Sprintf("channel-%d", id),
		BaseURL: common.GetPointer(baseURL),
		Group:   group,
	}).Error)
}

func TestSelectVVDanceAssetChannelRequiresExactlyOneAvailableChannel(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	ctx := newVVDanceAssetTestContext(t, 8, "default")

	channel, assetErr := SelectVVDanceAssetChannel(ctx)
	require.Nil(t, channel)
	require.Equal(t, "asset_channel_not_configured", assetErr.Code)
	assert.NotContains(t, assetErr.Message, "VVDance")

	insertVVDanceAssetTestChannel(t, 1, "https://one.example.com", "default", common.ChannelStatusManuallyDisabled)
	channel, assetErr = SelectVVDanceAssetChannel(ctx)
	require.Nil(t, channel)
	require.Equal(t, "asset_channel_unavailable", assetErr.Code)

	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 1).Update("status", common.ChannelStatusEnabled).Error)
	insertVVDanceAssetTestChannel(t, 2, "https://two.example.com", "default", common.ChannelStatusEnabled)
	channel, assetErr = SelectVVDanceAssetChannel(ctx)
	require.Nil(t, channel)
	require.Equal(t, "asset_channel_ambiguous", assetErr.Code)
	assert.NotContains(t, assetErr.Message, "10021")
	assert.NotContains(t, assetErr.Message, "default")
}

func TestCreateVVDanceAssetPersistsPendingMappingAndSignsFinalBody(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	t.Setenv("VVDANCE_ASSET_SYNC_WAIT_MILLISECONDS", "0")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, vvdanceAssetPath, r.URL.Path)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.NotContains(t, string(body), `"model"`)
		require.Equal(t, "api-key", r.Header.Get("X-API-Key"))
		require.Equal(t, vvdancepkg.Sign("api-secret", r.Method, r.URL.Path, r.Header.Get("X-Timestamp"), body), r.Header.Get("X-Signature"))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"success":true,"data":{"asset":{"id":"dla-record-1","status":"pending"}}}`))
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 1, server.URL, "default", common.ChannelStatusEnabled)
	ctx := newVVDanceAssetTestContext(t, 8, "default")

	asset, statusCode, assetErr := CreateVVDanceAsset(ctx, dto.VVDanceAssetCreateRequest{
		Kind:          "image",
		ImageCategory: "image_environment",
		Name:          "reference.png",
		URL:           "data:image/png;base64,AAAA",
		MimeType:      "image/png",
	})

	require.Nil(t, assetErr)
	require.Equal(t, http.StatusAccepted, statusCode)
	require.Equal(t, "pending", asset.Status)
	require.Equal(t, "dla-record-1", asset.UpstreamRecordID)
	require.Equal(t, 8, asset.TokenID)
	require.Empty(t, asset.SourceURL)

	stored, found, err := model.GetVideoAssetByTokenAndPublicID(8, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "dla-record-1", stored.UpstreamRecordID)
	assert.Empty(t, stored.UpstreamAssetID)
}

func TestListVVDanceAssetsUsesLocalTokenAndChannelScope(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	insertVVDanceAssetTestChannel(t, 1, "https://unused.example.com", "default", common.ChannelStatusEnabled)
	for _, asset := range []*model.VideoAsset{
		{PublicAssetID: "asset-own", UserID: 7, TokenID: 8, ChannelID: 1, Provider: model.VideoAssetProviderVVDance, AssetType: "image", Status: "completed", DisplayName: "own"},
		{PublicAssetID: "asset-other-token", UserID: 7, TokenID: 9, ChannelID: 1, Provider: model.VideoAssetProviderVVDance, AssetType: "image", Status: "completed", DisplayName: "other"},
		{PublicAssetID: "asset-other-channel", UserID: 7, TokenID: 8, ChannelID: 2, Provider: model.VideoAssetProviderVVDance, AssetType: "image", Status: "completed", DisplayName: "other channel"},
	} {
		require.NoError(t, model.InsertVideoAsset(asset))
	}
	ctx := newVVDanceAssetTestContext(t, 8, "default")

	assets, total, channel, assetErr := ListVVDanceAssets(ctx, 1, 20, "", "", "")
	require.Nil(t, assetErr)
	require.Equal(t, int64(1), total)
	require.Len(t, assets, 1)
	assert.Equal(t, "asset-own", assets[0].PublicAssetID)
	assert.Equal(t, 1, channel.Id)
}

func TestDeleteVVDanceAssetsRejectsMixedOwnershipBeforeUpstream(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 1, server.URL, "default", common.ChannelStatusEnabled)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{PublicAssetID: "asset-own", UserID: 7, TokenID: 8, ChannelID: 1, Provider: model.VideoAssetProviderVVDance, AssetType: "image", Status: "completed", UpstreamAssetID: "upstream-1", UpstreamAssetURL: "asset://upstream-1"}))
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{PublicAssetID: "asset-other", UserID: 7, TokenID: 9, ChannelID: 1, Provider: model.VideoAssetProviderVVDance, AssetType: "image", Status: "completed", UpstreamAssetID: "upstream-2", UpstreamAssetURL: "asset://upstream-2"}))
	ctx := newVVDanceAssetTestContext(t, 8, "default")

	deleted, assetErr := DeleteVVDanceAssets(ctx, []string{"asset-own", "asset-other"})
	require.Equal(t, 0, deleted)
	require.Equal(t, "asset_not_found", assetErr.Code)
	assert.Equal(t, int32(0), calls.Load())
}

func TestDeleteVVDanceAssetKeepsSharedUpstreamAssetForOtherToken(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 1, server.URL, "default", common.ChannelStatusEnabled)
	for _, asset := range []*model.VideoAsset{
		{PublicAssetID: "asset-own", UserID: 7, TokenID: 8, ChannelID: 1, Provider: model.VideoAssetProviderVVDance, AssetType: "image", Status: "completed", UpstreamAssetID: "shared-upstream", UpstreamAssetURL: "asset://shared-upstream"},
		{PublicAssetID: "asset-other", UserID: 9, TokenID: 9, ChannelID: 1, Provider: model.VideoAssetProviderVVDance, AssetType: "image", Status: "completed", UpstreamAssetID: "shared-upstream", UpstreamAssetURL: "asset://shared-upstream"},
	} {
		require.NoError(t, model.InsertVideoAsset(asset))
	}
	ctx := newVVDanceAssetTestContext(t, 8, "default")

	deleted, assetErr := DeleteVVDanceAssets(ctx, []string{"asset-own"})
	require.Nil(t, assetErr)
	assert.Equal(t, 1, deleted)
	assert.Equal(t, int32(0), calls.Load())
	_, ownFound, err := model.GetVideoAssetByTokenAndPublicID(8, "asset-own")
	require.NoError(t, err)
	assert.False(t, ownFound)
	_, otherFound, err := model.GetVideoAssetByTokenAndPublicID(9, "asset-other")
	require.NoError(t, err)
	assert.True(t, otherFound)
}

func TestDeleteVVDanceAssetIsIdempotent(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"success":true,"data":{"deletedCount":1}}`))
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 1, server.URL, "default", common.ChannelStatusEnabled)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{PublicAssetID: "asset-own", UserID: 7, TokenID: 8, ChannelID: 1, Provider: model.VideoAssetProviderVVDance, AssetType: "image", Status: "completed", UpstreamAssetID: "upstream-1", UpstreamAssetURL: "asset://upstream-1"}))
	ctx := newVVDanceAssetTestContext(t, 8, "default")

	deleted, assetErr := DeleteVVDanceAssets(ctx, []string{"asset-own"})
	require.Nil(t, assetErr)
	assert.Equal(t, 1, deleted)
	deleted, assetErr = DeleteVVDanceAssets(ctx, []string{"asset-own"})
	require.Nil(t, assetErr)
	assert.Equal(t, 1, deleted)
	assert.Equal(t, int32(1), calls.Load())
}

func TestDeleteVVDanceAssetDoesNotPersistInvalidSuccessResponse(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html>proxy error</html>`))
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 1, server.URL, "default", common.ChannelStatusEnabled)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{PublicAssetID: "asset-own", UserID: 7, TokenID: 8, ChannelID: 1, Provider: model.VideoAssetProviderVVDance, AssetType: "image", Status: "completed", UpstreamAssetID: "upstream-1", UpstreamAssetURL: "asset://upstream-1"}))
	ctx := newVVDanceAssetTestContext(t, 8, "default")

	deleted, assetErr := DeleteVVDanceAssets(ctx, []string{"asset-own"})
	require.NotNil(t, assetErr)
	assert.Equal(t, "asset_delete_failed", assetErr.Code)
	assert.Equal(t, 0, deleted)
	_, found, err := model.GetVideoAssetByTokenAndPublicID(8, "asset-own")
	require.NoError(t, err)
	assert.True(t, found)
}

func TestVVDanceAssetClientExcludesQueryFromSignature(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		timestamp := r.Header.Get("X-Timestamp")
		expected := vvdancepkg.Sign("api-secret", http.MethodGet, vvdanceAssetPath, timestamp, nil)
		assert.Equal(t, expected, r.Header.Get("X-Signature"))
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		assert.Equal(t, "2", r.URL.Query().Get("page"))
		_, _ = w.Write([]byte(`{"success":true,"data":{"items":[]}}`))
	}))
	defer server.Close()
	client := &vvdanceAssetClient{
		baseURL:     server.URL,
		credentials: vvdancepkg.Credentials{APIKey: "api-key", APISecret: "api-secret"},
		httpClient:  server.Client(),
		now:         func() time.Time { return time.UnixMilli(1784170000000) },
	}

	statusCode, _, err := client.do(context.Background(), http.MethodGet, vvdanceAssetPath, url.Values{"page": {"2"}}, nil)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, statusCode)
}

func TestCheckVVDanceAssetChannelUsesSignedCapacityRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, vvdanceAssetCapacityPath, r.URL.Path)
		require.Equal(t, "api-key", r.Header.Get("X-API-Key"))
		require.Equal(t, vvdancepkg.Sign("api-secret", r.Method, r.URL.Path, r.Header.Get("X-Timestamp"), nil), r.Header.Get("X-Signature"))
		_, _ = w.Write([]byte(`{"success":true,"data":{"used":0,"limit":100}}`))
	}))
	defer server.Close()

	channel := &model.Channel{
		Type:    constant.ChannelTypeVVDance,
		Key:     "api-key|api-secret",
		Status:  common.ChannelStatusEnabled,
		BaseURL: common.GetPointer(server.URL),
	}

	require.NoError(t, CheckVVDanceAssetChannel(context.Background(), channel))
}

func TestCheckVVDanceAssetChannelAllowsDisabledChannel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"data":{"used":0,"limit":100}}`))
	}))
	defer server.Close()

	channel := &model.Channel{
		Type:    constant.ChannelTypeVVDance,
		Key:     "api-key|api-secret",
		Status:  common.ChannelStatusManuallyDisabled,
		BaseURL: common.GetPointer(server.URL),
	}

	require.NoError(t, CheckVVDanceAssetChannel(context.Background(), channel))
}

func TestCheckVVDanceAssetChannelRejectsInvalidSuccessBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html>proxy error</html>`))
	}))
	defer server.Close()

	channel := &model.Channel{
		Type:    constant.ChannelTypeVVDance,
		Key:     "api-key|api-secret",
		Status:  common.ChannelStatusEnabled,
		BaseURL: common.GetPointer(server.URL),
	}

	require.ErrorContains(t, CheckVVDanceAssetChannel(context.Background(), channel), "invalid asset capacity response")
}

func TestRunVVDanceAssetPollingOnceCompletesPendingAsset(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"data":{"items":[{"id":"dla-record-1","assetId":"upstream-1","assetUrl":"asset://upstream-1","status":"ready"}]}}`))
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 1, server.URL, "default", common.ChannelStatusEnabled)
	asset := &model.VideoAsset{PublicAssetID: "asset-public", UserID: 7, TokenID: 8, ChannelID: 1, Provider: model.VideoAssetProviderVVDance, AssetType: "image", Status: "pending", UpstreamRecordID: "dla-record-1", NextPollAt: 0}
	require.NoError(t, model.InsertVideoAsset(asset))

	summary, err := RunVVDanceAssetPollingOnce(context.Background(), "test-owner")
	require.NoError(t, err)
	assert.Equal(t, 1, summary.Updated)
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(8, "asset-public")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "completed", stored.Status)
	assert.Equal(t, "upstream-1", stored.UpstreamAssetID)
}

func TestRunVVDanceAssetPollingOnceFetchesChannelListOnce(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"success":true,"data":{"items":[{"id":"record-1","assetId":"upstream-1","status":"ready"},{"id":"record-2","assetId":"upstream-2","status":"ready"}]}}`))
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 1, server.URL, "default", common.ChannelStatusEnabled)
	for _, asset := range []*model.VideoAsset{
		{PublicAssetID: "asset-public-1", UserID: 7, TokenID: 8, ChannelID: 1, Provider: model.VideoAssetProviderVVDance, AssetType: "image", Status: "pending", UpstreamRecordID: "record-1", NextPollAt: 0},
		{PublicAssetID: "asset-public-2", UserID: 7, TokenID: 8, ChannelID: 1, Provider: model.VideoAssetProviderVVDance, AssetType: "image", Status: "pending", UpstreamRecordID: "record-2", NextPollAt: 0},
	} {
		require.NoError(t, model.InsertVideoAsset(asset))
	}

	summary, err := RunVVDanceAssetPollingOnce(context.Background(), "test-owner")
	require.NoError(t, err)
	assert.Equal(t, 2, summary.Updated)
	assert.Equal(t, int32(1), calls.Load())
}

func TestRunVVDanceAssetPollingOnceDefersDisabledChannel(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"success":true,"data":{"items":[]}}`))
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 1, server.URL, "default", common.ChannelStatusManuallyDisabled)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-public",
		UserID:           7,
		TokenID:          8,
		ChannelID:        1,
		Provider:         model.VideoAssetProviderVVDance,
		AssetType:        "image",
		Status:           "pending",
		UpstreamRecordID: "record-1",
		NextPollAt:       0,
	}))

	summary, err := RunVVDanceAssetPollingOnce(context.Background(), "test-owner")
	require.NoError(t, err)
	assert.Equal(t, 1, summary.Errors)
	assert.Equal(t, 1, summary.Deferred)
	assert.Zero(t, calls.Load())
}
