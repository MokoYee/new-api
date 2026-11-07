package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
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
	require.NoError(t, db.AutoMigrate(
		&model.Channel{}, &model.MaterialLibrary{}, &model.MaterialLibraryChannel{}, &model.VideoAsset{}, &model.VideoAssetBinding{},
		&model.VideoAssetGroup{}, &model.VideoAssetGroupMaterialBinding{}, &model.VideoAssetFallbackGroup{},
		&model.SystemTask{}, &model.SystemTaskLock{},
	))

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

func writeVVDanceMaterialResponse(t *testing.T, w http.ResponseWriter, status int, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, err := io.WriteString(w, body)
	require.NoError(t, err)
}

func vvdanceMaterialTestChannel(baseURL string) *model.Channel {
	return &model.Channel{
		Id:      91,
		Type:    constant.ChannelTypeVVDance,
		Key:     "api-key|api-secret",
		Status:  common.ChannelStatusEnabled,
		Name:    "vvdance-material",
		BaseURL: common.GetPointer(baseURL),
	}
}

func TestVVDanceArkMaterialRegion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		region     string
		wantRegion string
	}{
		{name: "configured overseas region", region: "ap-southeast-1", wantRegion: "ap-southeast-1"},
		{name: "empty region defaults to Beijing", wantRegion: "cn-beijing"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			authorization := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				authorization <- r.Header.Get("Authorization")
				writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Items":[],"TotalCount":0}}`)
			}))
			t.Cleanup(server.Close)

			channel := vvdanceMaterialTestChannel(server.URL)
			channel.SetSetting(relaydto.ChannelSettings{AssetRegion: tt.region})
			client, err := newVVDanceMaterialClient(channel)
			require.NoError(t, err)
			client.now = func() time.Time {
				return time.Date(2026, time.August, 5, 10, 0, 0, 0, time.UTC)
			}

			_, adapterErr := client.do(context.Background(), "ListAssetGroups", []byte(`{"ProjectName":"default"}`))
			require.Nil(t, adapterErr)
			assert.Contains(t, <-authorization, "/20260805/"+tt.wantRegion+"/ark/request")
		})
	}
}

func TestVVDanceArkMaterialLifecycle(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	var getAssetCalls atomic.Int32
	seenActions := make(map[string]int)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/", r.URL.Path)
		require.Equal(t, vvdanceMaterialVersion, r.URL.Query().Get("Version"))
		assert.Contains(t, r.Header.Get("Authorization"), "Credential=api-key/")
		assert.NotEmpty(t, r.Header.Get("X-Date"))
		assert.NotEmpty(t, r.Header.Get("X-Content-Sha256"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		action := r.URL.Query().Get("Action")
		seenActions[action]++
		switch action {
		case "CreateAssetGroup":
			assert.JSONEq(t, `{"ProjectName":"default","Name":"campaign","Description":"demo","GroupType":"AIGC"}`, string(body))
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-create-group"},"Result":{"Id":"group-upstream"}}`)
		case "UpdateAssetGroup":
			assert.JSONEq(t, `{"ProjectName":"default","Id":"group-upstream","Name":"campaign-v2","Description":"updated"}`, string(body))
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-update-group"},"Result":{"Id":"group-upstream"}}`)
		case "CreateAsset":
			assert.JSONEq(t, `{"ProjectName":"default","GroupId":"group-upstream","URL":"https://source.example.com/reference.png","Name":"reference","AssetType":"Image"}`, string(body))
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-create-asset"},"Result":{"Id":"asset-upstream"}}`)
		case "GetAsset":
			assert.JSONEq(t, `{"ProjectName":"default","Id":"asset-upstream"}`, string(body))
			if getAssetCalls.Add(1) == 1 {
				writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-get-processing"},"Result":{"Id":"asset-upstream","GroupId":"group-upstream","Status":"Processing","URL":"https://source.example.com/reference.png"}}`)
				return
			}
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-get-active"},"Result":{"Id":"asset-upstream","GroupId":"group-upstream","Status":"Active","URL":"https://ark-media.example.com/reference.png?X-Signature=real"}}`)
		case "UpdateAsset":
			assert.JSONEq(t, `{"ProjectName":"default","Id":"asset-upstream","Name":"reference-v2"}`, string(body))
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-update-asset"},"Result":{"Id":"asset-upstream"}}`)
		case "DeleteAsset":
			assert.JSONEq(t, `{"ProjectName":"default","Id":"asset-upstream"}`, string(body))
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-delete-asset"},"Result":{}}`)
		case "DeleteAssetGroup":
			assert.JSONEq(t, `{"ProjectName":"default","Id":"group-upstream"}`, string(body))
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-delete-group"},"Result":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	channel := vvdanceMaterialTestChannel(server.URL)
	adapter := vvdanceVideoMaterialAdapter{}

	groupID, adapterErr := adapter.CreateGroup(context.Background(), channel, videoMaterialGroupInput{
		Name: "campaign", Description: "demo", GroupType: model.VideoAssetGroupTypeAIGC,
	})
	require.Nil(t, adapterErr)
	assert.Equal(t, "group-upstream", groupID)
	require.Nil(t, adapter.UpdateGroup(context.Background(), channel, groupID, videoMaterialGroupInput{
		Name: "campaign-v2", Description: "updated", GroupType: model.VideoAssetGroupTypeAIGC,
	}))

	binding, adapterErr := adapter.CreateAsset(context.Background(), channel, videoMaterialAssetInput{
		UpstreamGroupID: groupID,
		Name:            "reference",
		URL:             "https://source.example.com/reference.png",
		AssetType:       "Image",
	})
	require.Nil(t, adapterErr)
	require.NotNil(t, binding)
	assert.Equal(t, "asset-upstream", binding.UpstreamAssetID)
	assert.Equal(t, "asset://asset-upstream", binding.UpstreamAssetURL)
	assert.Equal(t, "pending", binding.Status)
	pollDelaySeconds := binding.NextPollAt - common.GetTimestamp()
	assert.GreaterOrEqual(t, pollDelaySeconds, int64(vvdanceAssetInitialPollDelay/time.Second)-1)
	assert.LessOrEqual(t, pollDelaySeconds, int64(vvdanceAssetInitialPollDelay/time.Second))

	asset := &model.VideoAsset{
		UpstreamRecordID: binding.UpstreamRecordID,
		UpstreamAssetID:  binding.UpstreamAssetID,
		Status:           binding.Status,
	}
	processing, adapterErr := adapter.RefreshAsset(context.Background(), channel, asset)
	require.Nil(t, adapterErr)
	require.NotNil(t, processing)
	assert.Equal(t, "pending", processing.Status)
	assert.Equal(t, "asset://asset-upstream", processing.UpstreamAssetURL)

	active, adapterErr := adapter.RefreshAsset(context.Background(), channel, asset)
	require.Nil(t, adapterErr)
	require.NotNil(t, active)
	assert.Equal(t, model.VideoAssetStatusCompleted, active.Status)
	assert.Equal(t, "asset://asset-upstream", active.UpstreamAssetURL)
	assert.Equal(t, "https://ark-media.example.com/reference.png?X-Signature=real", adapter.publicAssetURL(&model.VideoAsset{RawResponse: active.RawResponse}))

	require.Nil(t, adapter.UpdateAsset(context.Background(), channel, binding.UpstreamAssetID, "reference-v2"))
	require.Nil(t, adapter.DeleteAsset(context.Background(), channel, &model.VideoAsset{UpstreamAssetID: binding.UpstreamAssetID, UpstreamRecordID: binding.UpstreamRecordID}))
	require.Nil(t, adapter.DeleteGroup(context.Background(), channel, groupID))

	for _, action := range []string{"CreateAssetGroup", "UpdateAssetGroup", "CreateAsset", "GetAsset", "UpdateAsset", "DeleteAsset", "DeleteAssetGroup"} {
		assert.Greater(t, seenActions[action], 0, action)
	}
}

func TestVVDanceVisualValidationUsesArkActionContract(t *testing.T) {
	logBuffer := captureVideoMaterialTestLogs(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.URL.Query().Get("Action") {
		case "CreateVisualValidateSession":
			assert.JSONEq(t, `{"CallbackURL":"https://www.example.com/callback","ProjectName":"default"}`, string(body))
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"BytedToken":"vvs-vv-session","H5Link":"https://ark.volcengine.com/verify/h5?byted_token=vvs-vv-session","CallbackURL":"https://www.example.com/callback","ExpireTime":"2026-08-26T11:10:00+08:00"}}`)
		case "GetVisualValidateResult":
			assert.JSONEq(t, `{"BytedToken":"vvs-vv-session","ProjectName":"default"}`, string(body))
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Status":"accepted","ResultCode":"10000","GroupId":"group-vv-liveness","BytedToken":"vvs-vv-session"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	channel := vvdanceMaterialTestChannel(server.URL)
	adapter := vvdanceVideoMaterialAdapter{}
	ctx := WithUnifiedVideoMaterialUpstreamLogging(context.Background(), "VisualValidation")

	session, adapterErr := adapter.CreateVisualValidationSession(ctx, channel, videoMaterialVisualValidationInput{
		CallbackURL: "https://www.example.com/callback", ProjectName: "default",
	})
	require.Nil(t, adapterErr)
	require.NotNil(t, session)
	assert.Equal(t, "vvs-vv-session", session.BytedToken)

	groupID, adapterErr := adapter.GetVisualValidationResult(ctx, channel, session.BytedToken, "default")
	require.Nil(t, adapterErr)
	assert.Equal(t, "group-vv-liveness", groupID)
	assert.NotContains(t, logBuffer.String(), "vvs-vv-session")
	assert.Contains(t, logBuffer.String(), "vvs-***sion")
}

func TestVVDanceArkFallbackGroupIsDeletedWithUngroupedAsset(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	var actions []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := r.URL.Query().Get("Action")
		actions = append(actions, action)
		switch action {
		case "CreateAssetGroup":
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"group-fallback"}}`)
		case "CreateAsset":
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"asset-fallback"}}`)
		case "DeleteAsset", "DeleteAssetGroup":
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	adapter := vvdanceVideoMaterialAdapter{}
	channel := vvdanceMaterialTestChannel(server.URL)

	binding, adapterErr := adapter.CreateAsset(context.Background(), channel, videoMaterialAssetInput{
		Name: "reference", URL: "https://source.example.com/reference.png", AssetType: "Image",
	})
	require.Nil(t, adapterErr)
	assert.Equal(t, "group-fallback", binding.UpstreamRecordID)
	assert.Equal(t, "group-fallback", binding.UpstreamGroupID)
	require.Nil(t, adapter.DeleteAsset(context.Background(), channel, &model.VideoAsset{
		UpstreamAssetID: binding.UpstreamAssetID, UpstreamRecordID: binding.UpstreamRecordID,
	}))
	assert.Equal(t, []string{"CreateAssetGroup", "CreateAsset", "DeleteAsset", "DeleteAssetGroup"}, actions)
}

func TestVVDanceArkMaterialNotFoundIsStructured(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeVVDanceMaterialResponse(t, w, http.StatusNotFound, `{"ResponseMetadata":{"Error":{"Code":"LOCAL_ASSET_NOT_FOUND","Message":"Asset not found"}}}`)
	}))
	defer server.Close()
	asset := &model.VideoAsset{UpstreamAssetID: "asset-missing"}

	binding, adapterErr := (vvdanceVideoMaterialAdapter{}).RefreshAsset(context.Background(), vvdanceMaterialTestChannel(server.URL), asset)

	require.Nil(t, binding)
	require.NotNil(t, adapterErr)
	assert.True(t, adapterErr.NotFound)
	assert.False(t, adapterErr.OutcomeUnknown)
	assert.Equal(t, "LOCAL_ASSET_NOT_FOUND", adapterErr.UpstreamCode)
	assert.Equal(t, "Asset not found", adapterErr.UpstreamMessage)
}

func TestVVDanceArkGetAsset502NotFoundAssetIDIsConfirmedMissing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeVVDanceMaterialResponse(t, w, http.StatusBadGateway, `{"ResponseMetadata":{"RequestId":"req-asset-missing","Error":{"Code":"NotFound.asset_id","Message":"The specified asset asset-missing is not found."}}}`)
	}))
	defer server.Close()

	binding, adapterErr := (vvdanceVideoMaterialAdapter{}).RefreshAsset(context.Background(), vvdanceMaterialTestChannel(server.URL), &model.VideoAsset{
		UpstreamAssetID: "asset-missing",
	})

	require.Nil(t, binding)
	require.NotNil(t, adapterErr)
	assert.True(t, adapterErr.NotFound)
	assert.False(t, adapterErr.OutcomeUnknown)
	assert.Equal(t, http.StatusNotFound, adapterErr.StatusCode)
	assert.Equal(t, "NotFound.asset_id", adapterErr.UpstreamCode)
}

func TestVVDanceArkCapacityCleanupDeletesOldestActiveAssetAndReplaysOnce(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	var createCalls atomic.Int32
	var listCalls atomic.Int32
	var deleteCalls atomic.Int32
	var deleteGroupCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("Action") {
		case "CreateAsset":
			if createCalls.Add(1) == 1 {
				writeVVDanceMaterialResponse(t, w, http.StatusConflict, `{"ResponseMetadata":{"Error":{"Code":"asset_create_failed","Message":"LOCAL_ASSET_LIMIT_REACHED: asset limit reached"}}}`)
				return
			}
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"asset-created"}}`)
		case "ListAssets":
			listCalls.Add(1)
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.JSONEq(t, `{"ProjectName":"default","Filter":{"Statuses":["Active"],"GroupType":"AIGC"},"PageNumber":1,"PageSize":1,"SortBy":"CreateTime","SortOrder":"Asc"}`, string(body))
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Items":[{"Id":"asset-oldest","Status":"Active"}],"TotalCount":1000}}`)
		case "DeleteAsset":
			deleteCalls.Add(1)
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{}}`)
		case "DeleteAssetGroup":
			deleteGroupCalls.Add(1)
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	const channelID = 92
	insertVVDanceAssetTestChannel(t, channelID, server.URL, "default", common.ChannelStatusEnabled)
	require.NoError(t, model.DB.Create(&model.VideoAsset{
		PublicAssetID: "asset-public-oldest", UserID: 120, TokenID: 73, ChannelID: channelID,
		Provider: model.VideoAssetProviderVVDance, AssetType: "Image", Status: model.VideoAssetStatusCompleted,
		DisplayName: "oldest", SourceURL: "https://source.example.com/oldest.png",
		UpstreamRecordID: "asset-oldest", UpstreamAssetID: "asset-oldest", UpstreamAssetURL: "asset://asset-oldest",
		LastUsedAt: 1,
	}).Error)
	channel, err := model.GetChannelById(channelID, true)
	require.NoError(t, err)
	ctx := context.WithValue(context.Background(), common.RequestIdKey, "req-vvdance-capacity")
	ctx = WithUnifiedVideoMaterialUpstreamLogging(ctx, "CreateAsset")

	binding, adapterErr := createVideoMaterialAssetWithRetry(ctx, vvdanceVideoMaterialAdapter{}, channel, videoMaterialAssetInput{
		UpstreamGroupID: "group-upstream", Name: "replacement", URL: "https://source.example.com/replacement.png", AssetType: "Image",
	})

	require.Nil(t, adapterErr)
	require.NotNil(t, binding)
	assert.Equal(t, "asset-created", binding.UpstreamAssetID)
	assert.EqualValues(t, 2, createCalls.Load())
	assert.EqualValues(t, 0, listCalls.Load(), "容量回收应从本地物理库绑定中选择安全候选")
	assert.EqualValues(t, 1, deleteCalls.Load())
	assert.Zero(t, deleteGroupCalls.Load(), "容量回收不能删除素材所属组")
	var evicted model.VideoAsset
	require.NoError(t, model.DB.Where("public_asset_id = ?", "asset-public-oldest").First(&evicted).Error)
	assert.Equal(t, model.VideoAssetStatusStale, evicted.Status)
}

func TestVVDanceArkCapacityCleanupRejectsFuzzyConflict(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		writeVVDanceMaterialResponse(t, w, http.StatusConflict, `{"ResponseMetadata":{"Error":{"Code":"asset_create_failed","Message":"asset limit reached"}}}`)
	}))
	defer server.Close()

	binding, adapterErr := createVideoMaterialAssetWithRetry(context.Background(), vvdanceVideoMaterialAdapter{}, vvdanceMaterialTestChannel(server.URL), videoMaterialAssetInput{
		UpstreamGroupID: "group-upstream", Name: "reference", URL: "https://source.example.com/reference.png", AssetType: "Image",
	})

	require.Nil(t, binding)
	require.NotNil(t, adapterErr)
	assert.False(t, adapterErr.CapacityExhausted)
	assert.EqualValues(t, 1, calls.Load())
}

func TestVVDanceArkCapacityCleanupRequiresConflictStatus(t *testing.T) {
	assert.False(t, vvdanceMaterialCapacityExhausted(
		http.StatusBadRequest,
		"LOCAL_ASSET_LIMIT_REACHED",
		"LOCAL_ASSET_LIMIT_REACHED: asset limit reached",
	))
}

func TestVVDanceArkMaterialLogsDoNotExposeCredentials(t *testing.T) {
	logBuffer := captureVideoMaterialTestLogs(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeVVDanceMaterialResponse(t, w, http.StatusBadRequest, `{"ResponseMetadata":{"Error":{"Code":"InvalidParameter","Message":"invalid asset URL"}}}`)
	}))
	defer server.Close()
	ctx := context.WithValue(context.Background(), common.RequestIdKey, "req-vvdance-ark")
	ctx = WithUnifiedVideoMaterialUpstreamLogging(ctx, "CreateAsset")

	_, adapterErr := (vvdanceVideoMaterialAdapter{}).CreateAsset(ctx, vvdanceMaterialTestChannel(server.URL), videoMaterialAssetInput{
		UpstreamGroupID: "group-upstream", Name: "reference", URL: "https://source.example.com/reference.png", AssetType: "Image",
	})

	require.NotNil(t, adapterErr)
	logOutput := logBuffer.String()
	requestLine := lastVideoMaterialLogLine(t, logOutput, "material_upstream_request")
	responseLine := lastVideoMaterialLogLine(t, logOutput, "material_upstream_response")
	assert.Contains(t, requestLine, `provider="vvdance"`)
	assert.Contains(t, requestLine, `Action=CreateAsset`)
	assert.Contains(t, responseLine, `status_code=400`)
	assert.Contains(t, responseLine, `InvalidParameter`)
	assert.NotContains(t, logOutput, "api-key")
	assert.NotContains(t, logOutput, "api-secret")
}

func TestCheckVVDanceAssetChannelUsesArkListAssetGroups(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "ListAssetGroups", r.URL.Query().Get("Action"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.JSONEq(t, `{"ProjectName":"default","PageNumber":1,"PageSize":1}`, string(body))
		writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-check"},"Result":{"Items":[],"TotalCount":0}}`)
	}))
	defer server.Close()

	require.NoError(t, CheckVVDanceAssetChannel(context.Background(), vvdanceMaterialTestChannel(server.URL)))
}

func TestRunVVDanceAssetPollingOnceUsesArkGetAsset(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "GetAsset", r.URL.Query().Get("Action"))
		writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-poll"},"Result":{"Id":"upstream-1","GroupId":"group-1","Status":"Active","URL":"https://ark-media.example.com/reference.png?signature=one"}}`)
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 1, server.URL, "default", common.ChannelStatusEnabled)
	asset := &model.VideoAsset{
		PublicAssetID: "asset-public", UserID: 7, TokenID: 8, ChannelID: 1,
		Provider: model.VideoAssetProviderVVDance, AssetType: "Image", Status: "pending",
		UpstreamRecordID: "upstream-1", UpstreamAssetID: "upstream-1", UpstreamAssetURL: "asset://upstream-1", NextPollAt: 0,
	}
	require.NoError(t, model.InsertVideoAsset(asset))

	summary, err := RunVVDanceAssetPollingOnce(context.Background(), "test-owner")

	require.NoError(t, err)
	assert.Equal(t, 1, summary.Updated)
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(8, "asset-public")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
	assert.Equal(t, "asset://upstream-1", stored.UpstreamAssetURL)
	assert.Contains(t, stored.RawResponse, `"URL":"https://ark-media.example.com/reference.png?signature=one"`)
}

func TestRunVVDanceAssetPollingOncePersistsArkFailure(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.VideoMaterialLog{}))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-poll"},"Result":{"Id":"upstream-failed","Status":"Failed","Error":{"Code":"InvalidSource","Message":"source URL is not reachable"}}}`)
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 1, server.URL, "default", common.ChannelStatusEnabled)
	asset := &model.VideoAsset{
		PublicAssetID: "asset-public-failed", UserID: 7, TokenID: 8, ChannelID: 1,
		Provider: model.VideoAssetProviderVVDance, AssetType: "Image", Status: "pending",
		UpstreamRecordID: "upstream-failed", UpstreamAssetID: "upstream-failed", UpstreamAssetURL: "asset://upstream-failed", NextPollAt: 0,
	}
	require.NoError(t, model.InsertVideoAsset(asset))
	require.NoError(t, model.InsertVideoMaterialLog(context.Background(), &model.VideoMaterialLog{
		RequestID: "req-vvdance-create", CreatedAt: 100, TokenID: asset.TokenID,
		Mode: model.VideoMaterialLogModeUnified, Action: "CreateAsset", Method: "POST", Path: "/api/v3/",
		PublicAssetID: asset.PublicAssetID, StatusCode: http.StatusOK, Outcome: model.VideoMaterialLogOutcomeSuccess,
	}))

	summary, err := RunVVDanceAssetPollingOnce(context.Background(), "test-owner")

	require.NoError(t, err)
	assert.Equal(t, 1, summary.Updated)
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(8, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "failed", stored.Status)
	assert.Equal(t, "InvalidSource", stored.ErrorCode)
	assert.Equal(t, "source URL is not reachable", stored.Error)
	require.Eventually(t, func() bool {
		entry, logErr := model.GetVideoMaterialLogByRequestID(context.Background(), "req-vvdance-create")
		return logErr == nil && entry.Outcome == model.VideoMaterialLogOutcomeFailure &&
			entry.ErrorCode == "InvalidSource" && entry.ErrorMessage == "source URL is not reachable" && entry.StatusCode == http.StatusOK
	}, time.Second, 10*time.Millisecond)
}

func TestRunVVDanceAssetPollingOnceContinuesOnDisabledBoundChannel(t *testing.T) {
	setupVVDanceAssetTestDB(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"upstream-1","Status":"Active","URL":"https://ark-media.example.com/reference.png"}}`)
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 1, server.URL, "default", common.ChannelStatusManuallyDisabled)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID: "asset-public", UserID: 7, TokenID: 8, ChannelID: 1,
		Provider: model.VideoAssetProviderVVDance, AssetType: "Image", Status: "pending",
		UpstreamRecordID: "upstream-1", UpstreamAssetID: "upstream-1", UpstreamAssetURL: "asset://upstream-1", NextPollAt: 0,
	}))

	summary, err := RunVVDanceAssetPollingOnce(context.Background(), "test-owner")

	require.NoError(t, err)
	assert.Equal(t, 1, summary.Updated)
	assert.Zero(t, summary.Errors)
	assert.EqualValues(t, 1, calls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(8, "asset-public")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
}
