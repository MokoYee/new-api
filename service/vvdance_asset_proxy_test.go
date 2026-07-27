package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	vvdancepkg "github.com/QuantumNous/new-api/pkg/vvdance"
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

func TestVVDanceAssetClientLogsUnifiedUpstreamCallWithoutCredentials(t *testing.T) {
	logBuffer := captureVideoMaterialTestLogs(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "api-key", r.Header.Get("X-API-Key"))
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"success":false,"message":"invalid asset URL"}`))
	}))
	defer server.Close()

	client := &vvdanceAssetClient{
		baseURL:     server.URL,
		credentials: vvdancepkg.Credentials{APIKey: "api-key", APISecret: "api-secret"},
		httpClient:  server.Client(),
		now:         func() time.Time { return time.UnixMilli(1784170000000) },
		channel:     &model.Channel{Id: 91, Name: "seedance-overseas"},
	}
	ctx := context.WithValue(context.Background(), common.RequestIdKey, "req-material-upstream")
	ctx = WithUnifiedVideoMaterialUpstreamLogging(ctx, "CreateAsset")
	requestBody := []byte(`{"kind":"image","url":"https://example.com/source.jpg"}`)

	statusCode, responseBody, err := client.do(ctx, http.MethodPost, vvdanceAssetPath, url.Values{"access_token": {"query-secret"}}, requestBody)

	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, statusCode)
	assert.JSONEq(t, `{"success":false,"message":"invalid asset URL"}`, string(responseBody))
	logOutput := logBuffer.String()
	requestLine := lastVideoMaterialLogLine(t, logOutput, "video_material_upstream_request")
	responseLine := lastVideoMaterialLogLine(t, logOutput, "video_material_upstream_response")
	assert.Contains(t, requestLine, `request_id="req-material-upstream"`)
	assert.Contains(t, requestLine, `stage="CreateAsset" attempt=1`)
	assert.Contains(t, requestLine, `channel_id=91`)
	assert.Contains(t, requestLine, `channel_name="seedance-overseas"`)
	assert.Contains(t, requestLine, `provider="vvdance"`)
	assert.Contains(t, requestLine, "body="+string(requestBody))
	assert.Contains(t, requestLine, "access_token=%2A%2A%2Amasked%2A%2A%2A")
	assert.Contains(t, responseLine, `status_code=400`)
	assert.Contains(t, responseLine, `body={"success":false,"message":"invalid asset URL"}`)
	assert.Equal(t, 1, strings.Count(logOutput, "video_material_upstream_request "))
	assert.Equal(t, 1, strings.Count(logOutput, "video_material_upstream_response "))
	assert.NotContains(t, logOutput, "api-secret")
	assert.NotContains(t, logOutput, "query-secret")
}

func TestVVDanceAssetClientLogsOnlyPolledTargetSummary(t *testing.T) {
	logBuffer := captureVideoMaterialTestLogs(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"data":{"items":[{"id":"other-record","assetId":"other-asset","name":"unrelated","status":"ready"},{"id":"target-record","assetId":"target-asset","name":"wanted","status":"processing"}]}}`))
	}))
	defer server.Close()

	client := &vvdanceAssetClient{
		baseURL:     server.URL,
		credentials: vvdancepkg.Credentials{APIKey: "api-key", APISecret: "api-secret"},
		httpClient:  server.Client(),
		now:         func() time.Time { return time.UnixMilli(1784170000000) },
		channel:     &model.Channel{Id: 91, Name: "seedance-overseas"},
	}
	ctx := context.WithValue(context.Background(), common.RequestIdKey, "req-asset-poll")
	ctx = WithUnifiedVideoMaterialUpstreamLogging(ctx, "RepairAsset")

	asset, raw, err := client.findByRecordID(ctx, "target-record", "")

	require.NoError(t, err)
	require.NotNil(t, asset)
	assert.Equal(t, "target-asset", asset.AssetID)
	assert.JSONEq(t, `{"id":"target-record","assetId":"target-asset","assetUrl":"","name":"wanted","kind":"","imageCategory":"","mimeType":"","status":"processing","error":null}`, string(raw))
	responseLine := lastVideoMaterialLogLine(t, logBuffer.String(), "video_material_upstream_response")
	assert.Contains(t, responseLine, `body={"target_record_id":"target-record","found":true,"status":"processing","asset_id":"target-asset"}`)
	assert.NotContains(t, responseLine, "other-record")
	assert.NotContains(t, responseLine, "unrelated")
}

func TestVVDanceAssetClientKeepsRawPollResponseWhenParsingFails(t *testing.T) {
	logBuffer := captureVideoMaterialTestLogs(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"data":`))
	}))
	defer server.Close()

	client := &vvdanceAssetClient{
		baseURL:     server.URL,
		credentials: vvdancepkg.Credentials{APIKey: "api-key", APISecret: "api-secret"},
		httpClient:  server.Client(),
		now:         func() time.Time { return time.UnixMilli(1784170000000) },
		channel:     &model.Channel{Id: 91, Name: "seedance-overseas"},
	}
	ctx := WithUnifiedVideoMaterialUpstreamLogging(context.Background(), "RepairAsset")

	_, _, err := client.findByRecordID(ctx, "target-record", "")

	require.Error(t, err)
	responseLine := lastVideoMaterialLogLine(t, logBuffer.String(), "video_material_upstream_response")
	assert.Contains(t, responseLine, `body={"success":true,"data":`)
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

func TestRunVVDanceAssetPollingOncePersistsFailureReason(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"data":{"items":[{"id":"dla-record-failed","status":"failed","error":{"code":"InvalidSource","message":"source URL is not reachable"}}]}}`))
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 1, server.URL, "default", common.ChannelStatusEnabled)
	asset := &model.VideoAsset{
		PublicAssetID:    "asset-public-failed",
		UserID:           7,
		TokenID:          8,
		ChannelID:        1,
		Provider:         model.VideoAssetProviderVVDance,
		AssetType:        "image",
		Status:           "pending",
		UpstreamRecordID: "dla-record-failed",
		NextPollAt:       0,
	}
	require.NoError(t, model.InsertVideoAsset(asset))

	summary, err := RunVVDanceAssetPollingOnce(context.Background(), "test-owner")
	require.NoError(t, err)
	assert.Equal(t, 1, summary.Updated)
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "failed", stored.Status)
	assert.Equal(t, "InvalidSource: source URL is not reachable", stored.Error)
	assert.Contains(t, stored.RawResponse, `"status":"failed"`)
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
