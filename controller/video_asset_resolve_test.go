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
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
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
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.VideoAssetGroup{}, &model.VideoAsset{}))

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
		Group:    group,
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

func TestOfficialVideoTaskRejectsUnknownTurboAsset(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	ctx := newVideoAssetResolveContext(t, `{
		"model":"seedance-video",
		"content":[{"type":"image_url","image_url":{"url":"asset://unknown-upstream-id"}}]
	}`)
	ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath

	taskErr := resolveVideoAssetsForTask(ctx, &relaycommon.RelayInfo{OriginModelName: "seedance-video"})

	require.NotNil(t, taskErr)
	require.Equal(t, "resolve_video_assets_failed", taskErr.Code)
}

func TestOfficialVideoTaskAcceptsOwnedTurboUpstreamAssetID(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	const modelName = "seedance-video"
	insertVideoAssetResolveChannel(t, 10, "default", modelName)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 10).Update("type", constant.ChannelTypeTurboVideo).Error)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-public",
		UserID:           7,
		TokenID:          8,
		ChannelID:        10,
		Provider:         model.VideoAssetProviderTurboVideo,
		Status:           "completed",
		UpstreamAssetID:  "owned-upstream-id",
		UpstreamAssetURL: "asset://owned-upstream-id",
	}))
	ctx := newVideoAssetResolveContext(t, `{
		"model":"seedance-video",
		"content":[{"type":"image_url","image_url":{"url":"asset://owned-upstream-id"}}]
	}`)
	ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
	info := &relaycommon.RelayInfo{OriginModelName: modelName}

	taskErr := resolveVideoAssetsForTask(ctx, info)

	require.Nil(t, taskErr)
	locked, ok := info.LockedChannel.(*model.Channel)
	require.True(t, ok)
	require.Equal(t, 10, locked.Id)
	require.Contains(t, readVideoAssetResolveBody(t, ctx), "asset://owned-upstream-id")
}

func TestOfficialVideoTaskUsesUniqueCurrentChannelForStaleBinding(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	const modelName = "seedance-video"
	insertVideoAssetResolveChannel(t, 10, "legacy", modelName)
	insertVideoAssetResolveChannel(t, 11, "default", modelName)
	settings, err := common.Marshal(dto.ChannelSettings{AssetBaseURL: "https://assets.example.com"})
	require.NoError(t, err)
	for _, channelID := range []int{10, 11} {
		require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channelID).Updates(map[string]any{
			"type":    constant.ChannelTypeTurboVideo,
			"setting": string(settings),
		}).Error)
	}
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-public",
		UserID:           7,
		TokenID:          8,
		ChannelID:        10,
		Provider:         model.VideoAssetProviderTurboVideo,
		Status:           model.VideoAssetStatusCompleted,
		UpstreamAssetID:  "asset-upstream-old",
		UpstreamAssetURL: "asset://asset-upstream-old",
		SourceURL:        "https://example.com/input.jpg",
	}))
	ctx := newVideoAssetResolveContext(t, `{
		"model":"seedance-video",
		"content":[{"type":"image_url","image_url":{"url":"asset://asset-public"}}]
	}`)
	ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
	info := &relaycommon.RelayInfo{OriginModelName: modelName}

	taskErr := resolveVideoAssetsForTask(ctx, info)

	require.Nil(t, taskErr)
	locked, ok := info.LockedChannel.(*model.Channel)
	require.True(t, ok)
	require.Equal(t, 11, locked.Id)
	require.Equal(t, 11, info.TaskRelayInfo.VideoAssetRepairTargetChannel)
	require.Equal(t, model.VideoAssetProviderTurboVideo, info.TaskRelayInfo.VideoAssetRepairTargetProvider)
	require.Equal(t, map[string]string{"asset-public": "asset-upstream-old"}, info.TaskRelayInfo.VideoAssetRepairBindings)
	require.Contains(t, readVideoAssetResolveBody(t, ctx), "asset://asset-upstream-old")
}

func TestOfficialVideoTaskResumesExpiredTurboAssetRepairBeforeRelay(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	const modelName = "seedance-video"
	var oldLookupCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/assets/asset-new":
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Active"}`))
		case "/api/v1/assets/asset-old":
			oldLookupCalls++
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertVideoAssetResolveChannel(t, 11, "default", modelName)
	settings, err := common.Marshal(dto.ChannelSettings{AssetBaseURL: server.URL})
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 11).Updates(map[string]any{
		"type":    constant.ChannelTypeTurboVideo,
		"setting": string(settings),
	}).Error)
	group := &model.VideoAssetGroup{
		PublicGroupID:   "group-repair-resume",
		UserID:          7,
		TokenID:         8,
		ChannelID:       11,
		Provider:        model.VideoAssetProviderTurboVideo,
		UpstreamGroupID: "upstream-group",
		Name:            "repair-resume",
		Status:          model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	asset := &model.VideoAsset{
		PublicAssetID:          "asset-public",
		UserID:                 7,
		TokenID:                8,
		GroupID:                group.ID,
		ChannelID:              11,
		Provider:               model.VideoAssetProviderTurboVideo,
		AssetType:              "Image",
		Status:                 model.VideoAssetStatusRepairing,
		DisplayName:            "reference",
		SourceURL:              "https://cdn.example.com/reference.png",
		UpstreamAssetID:        "asset-old",
		UpstreamAssetURL:       "asset://asset-old",
		RepairLeaseOwner:       "expired-worker",
		RepairLeaseUntil:       0,
		RepairCreateStartedAt:  common.GetTimestamp(),
		RepairUpstreamAssetID:  "asset-new",
		RepairUpstreamAssetURL: "asset://asset-new",
	}
	require.NoError(t, model.InsertVideoAssetForActiveGroup(group, asset))
	ctx := newVideoAssetResolveContext(t, `{
		"model":"seedance-video",
		"content":[{"type":"image_url","image_url":{"url":"asset://asset-public"}}]
	}`)
	ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
	info := &relaycommon.RelayInfo{OriginModelName: modelName}

	taskErr := resolveVideoAssetsForTask(ctx, info)

	require.Nil(t, taskErr)
	require.Zero(t, oldLookupCalls, "续查候选素材时不能重新依赖已失效的旧素材")
	require.Contains(t, readVideoAssetResolveBody(t, ctx), "asset://asset-new")
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
	require.Equal(t, "asset-new", stored.UpstreamAssetID)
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

func TestResolveVideoAssetsForTaskBuildsTurboSourceFallback(t *testing.T) {
	setupVideoAssetResolveTestDB(t)

	const modelName = "seedance-video"
	insertVideoAssetResolveChannel(t, 10, "default", modelName)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 10).Update("type", constant.ChannelTypeTurboVideo).Error)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-public",
		UserID:           7,
		TokenID:          8,
		Model:            modelName,
		ChannelID:        10,
		Provider:         model.VideoAssetProviderTurboVideo,
		AssetType:        "Image",
		Status:           "completed",
		SourceURL:        "https://example.com/reference.png",
		UpstreamAssetID:  "upstream-secret",
		UpstreamAssetURL: "asset://upstream-secret",
	}))
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-without-source",
		UserID:           7,
		TokenID:          8,
		Model:            modelName,
		ChannelID:        10,
		Provider:         model.VideoAssetProviderTurboVideo,
		AssetType:        "Image",
		Status:           "completed",
		UpstreamAssetID:  "upstream-kept",
		UpstreamAssetURL: "asset://upstream-kept",
	}))
	ctx := newVideoAssetResolveContext(t, `{
		"model":"seedance-video",
		"content":[
			{"type":"image_url","image_url":{"url":"asset://asset-public"}},
			{"type":"image_url","image_url":{"url":"asset://asset-without-source"}}
		]
	}`)
	info := &relaycommon.RelayInfo{OriginModelName: modelName}

	taskErr := resolveVideoAssetsForTask(ctx, info)

	require.Nil(t, taskErr)
	require.JSONEq(t, `{
		"model":"seedance-video",
		"content":[
			{"type":"image_url","image_url":{"url":"asset://upstream-secret"}},
			{"type":"image_url","image_url":{"url":"asset://upstream-kept"}}
		]
	}`, readVideoAssetResolveBody(t, ctx))
	require.NotNil(t, info.TaskRelayInfo)
	require.JSONEq(t, `{
		"model":"seedance-video",
		"content":[
			{"type":"image_url","image_url":{"url":"asset://asset-public"}},
			{"type":"image_url","image_url":{"url":"asset://asset-without-source"}}
		]
	}`, string(info.TaskRelayInfo.VideoAssetRepairOriginalBody))
	require.Equal(t, map[string]string{
		"asset-public":         "upstream-secret",
		"asset-without-source": "upstream-kept",
	}, info.TaskRelayInfo.VideoAssetRepairBindings)
	require.JSONEq(t, `{
		"model":"seedance-video",
		"content":[
			{"type":"image_url","image_url":{"url":"https://example.com/reference.png"}},
			{"type":"image_url","image_url":{"url":"asset://upstream-kept"}}
		]
	}`, string(info.TaskRelayInfo.TurboAssetFallbackBody))
	require.Equal(t, []string{"asset-public"}, info.TaskRelayInfo.TurboAssetPublicIDs)
}

func TestGetVideoAssetForTokenDoesNotFallbackTurboAssetAcrossTokens(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-other-token",
		UserID:           7,
		TokenID:          9,
		ChannelID:        10,
		Provider:         model.VideoAssetProviderTurboVideo,
		Status:           "completed",
		UpstreamAssetID:  "upstream-secret",
		UpstreamAssetURL: "asset://upstream-secret",
	}))

	asset, found, err := getVideoAssetForToken(7, 8, "asset://asset-other-token", false)

	require.NoError(t, err)
	require.False(t, found)
	require.Nil(t, asset)
}

func TestGetVideoAssetForTokenDoesNotFallbackUngroupedVVDanceAssetAcrossTokens(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-unified-other-token",
		UserID:           7,
		TokenID:          9,
		GroupID:          0,
		ChannelID:        10,
		Provider:         model.VideoAssetProviderVVDance,
		Status:           "completed",
		UpstreamAssetID:  "upstream-secret",
		UpstreamAssetURL: "asset://upstream-secret",
	}))

	asset, found, err := getVideoAssetForToken(7, 8, "asset://asset-unified-other-token", false)

	require.NoError(t, err)
	require.False(t, found, "未归组 VVDance 素材也不能回退到同用户其它 Token")
	require.Nil(t, asset)
}

func TestGetVideoAssetForTokenKeepsLegacyNonTurboUserFallback(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-legacy-user",
		UserID:           7,
		TokenID:          9,
		GroupID:          0,
		ChannelID:        10,
		Provider:         service.VideoAssetAdapterXingyunTC,
		Status:           "completed",
		UpstreamAssetID:  "upstream-legacy",
		UpstreamAssetURL: "asset://upstream-legacy",
	}))

	asset, found, err := getVideoAssetForToken(7, 8, "asset://asset-legacy-user", false)

	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "asset-legacy-user", asset.PublicAssetID)
}

func TestRetryTurboVideoAssetWithSourceURLOnlyRetriesMatchingErrorOnce(t *testing.T) {
	ctx := newVideoAssetResolveContext(t, `{"model":"seedance-video"}`)
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 10},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			TurboAssetFallbackBody: []byte(`{"model":"seedance-video","content":[{"type":"image_url","image_url":{"url":"https://example.com/reference.png"}}]}`),
			TurboAssetPublicIDs:    []string{"asset-public"},
		},
	}
	taskErr := &dto.TaskError{
		Code:       "fail_to_fetch_task",
		Message:    `The specified asset upstream-secret is not found`,
		StatusCode: http.StatusBadRequest,
	}

	require.False(t, retryTurboVideoAssetWithSourceURL(ctx, info, &dto.TaskError{
		Code:       "fail_to_fetch_task",
		Message:    taskErr.Message,
		StatusCode: http.StatusInternalServerError,
	}))
	require.False(t, retryTurboVideoAssetWithSourceURL(ctx, info, &dto.TaskError{
		Code:       "invalid_request",
		Message:    "duration is invalid",
		StatusCode: http.StatusBadRequest,
	}))
	require.False(t, info.TaskRelayInfo.TurboAssetFallbackTried)
	require.True(t, retryTurboVideoAssetWithSourceURL(ctx, info, taskErr))
	require.JSONEq(t, string(info.TaskRelayInfo.TurboAssetFallbackBody), readVideoAssetResolveBody(t, ctx))
	require.True(t, info.TaskRelayInfo.TurboAssetFallbackTried)
	require.False(t, retryTurboVideoAssetWithSourceURL(ctx, info, taskErr))
}

func TestIsConfirmedTurboVideoAssetNotFoundRequiresExactUpstreamFailure(t *testing.T) {
	bindings := map[string]string{"asset-public": "asset-upstream"}
	matchingError := `{"error":{"code":"InvalidParameter","message":"The specified asset asset-upstream is not found"}}`

	tests := []struct {
		name    string
		taskErr *dto.TaskError
		want    bool
	}{
		{
			name: "confirmed upstream asset missing",
			taskErr: &dto.TaskError{
				Code:       "fail_to_fetch_task",
				Message:    matchingError,
				StatusCode: http.StatusBadRequest,
			},
			want: true,
		},
		{
			name: "current turbo invalid SID response",
			taskErr: &dto.TaskError{
				Code:       "fail_to_fetch_task",
				Message:    `{"error":{"code":"InvalidParameter","message":"The parameter content[1].image_url.url specified in the request is not valid: SID[asset-upstream] is invalid"}}`,
				StatusCode: http.StatusBadRequest,
			},
			want: true,
		},
		{
			name: "ordinary bad request",
			taskErr: &dto.TaskError{
				Code:       "invalid_request",
				Message:    matchingError,
				StatusCode: http.StatusBadRequest,
			},
		},
		{
			name: "different upstream asset",
			taskErr: &dto.TaskError{
				Code:       "fail_to_fetch_task",
				Message:    `{"error":{"code":"InvalidParameter","message":"The specified asset asset-other is not found"}}`,
				StatusCode: http.StatusBadRequest,
			},
		},
		{
			name: "asset id only shares a prefix",
			taskErr: &dto.TaskError{
				Code:       "fail_to_fetch_task",
				Message:    `{"error":{"code":"InvalidParameter","message":"The specified asset asset-upstream-copy is not found"}}`,
				StatusCode: http.StatusBadRequest,
			},
		},
		{
			name: "unrelated invalid parameter",
			taskErr: &dto.TaskError{
				Code:       "fail_to_fetch_task",
				Message:    `{"error":{"code":"InvalidParameter","message":"The specified duration is not found"}}`,
				StatusCode: http.StatusBadRequest,
			},
		},
		{
			name: "client supplied source URL cannot be downloaded",
			taskErr: &dto.TaskError{
				Code:       "fail_to_fetch_task",
				Message:    `{"error":{"code":"InvalidParameter.DownloadFailed","message":"Failed to download media from the provided URL"}}`,
				StatusCode: http.StatusBadRequest,
			},
		},
		{
			name: "local unknown asset error",
			taskErr: &dto.TaskError{
				Code:       "resolve_video_assets_failed",
				Message:    "asset does not exist or is not accessible",
				StatusCode: http.StatusBadRequest,
			},
		},
		{
			name: "unstructured upstream response",
			taskErr: &dto.TaskError{
				Code:       "fail_to_fetch_task",
				Message:    "The specified asset asset-upstream is not found",
				StatusCode: http.StatusBadRequest,
			},
		},
		{
			name: "server error",
			taskErr: &dto.TaskError{
				Code:       "fail_to_fetch_task",
				Message:    matchingError,
				StatusCode: http.StatusInternalServerError,
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.want, len(taskcommon.ConfirmedArkMissingVideoAssetBindings(test.taskErr, bindings)) > 0)
		})
	}
}

func TestConfirmedTurboVideoAssetNotFoundBindingsOnlyReturnsNamedAsset(t *testing.T) {
	bindings := map[string]string{
		"asset-public-a": "asset-upstream-a",
		"asset-public-b": "asset-upstream-b",
	}
	taskErr := &dto.TaskError{
		Code:       "fail_to_fetch_task",
		Message:    `{"error":{"code":"InvalidParameter","message":"The specified asset asset-upstream-b is not found"}}`,
		StatusCode: http.StatusBadRequest,
	}

	matched := taskcommon.ConfirmedArkMissingVideoAssetBindings(taskErr, bindings)

	require.Equal(t, map[string]string{"asset-public-b": "asset-upstream-b"}, matched)
}

func TestBuildVideoAssetRepairContextCanonicalizesOwnedUpstreamID(t *testing.T) {
	originalBody := []byte(`{
		"model":"seedance-video",
		"content":[{"type":"image_url","image_url":{"url":"asset://asset-upstream"}}]
	}`)
	asset := &model.VideoAsset{
		PublicAssetID:   "asset-public",
		GroupID:         9,
		Provider:        model.VideoAssetProviderTurboVideo,
		UpstreamAssetID: "asset-upstream",
	}

	canonicalBody, bindings := buildVideoAssetRepairContext(originalBody, []videoAssetRewrite{{Asset: asset}})

	require.Equal(t, map[string]string{"asset-public": "asset-upstream"}, bindings)
	require.JSONEq(t, `{
		"model":"seedance-video",
		"content":[{"type":"image_url","image_url":{"url":"asset://asset-public"}}]
	}`, string(canonicalBody))
}

func TestReplaceVideoAssetRequestBodyClosesPreviousStorage(t *testing.T) {
	ctx := newVideoAssetResolveContext(t, `{"model":"seedance-video"}`)
	previous, err := common.GetBodyStorage(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { common.CleanupBodyStorage(ctx) })

	require.NoError(t, replaceVideoAssetRequestBody(ctx, []byte(`{"model":"seedance-video","prompt":"updated"}`)))

	_, err = previous.Bytes()
	require.ErrorIs(t, err, common.ErrStorageClosed)
	current, err := common.GetBodyStorage(ctx)
	require.NoError(t, err)
	body, err := current.Bytes()
	require.NoError(t, err)
	require.JSONEq(t, `{"model":"seedance-video","prompt":"updated"}`, string(body))
}

func TestRetryVideoAssetMappingRequiresTargetChannel(t *testing.T) {
	ctx := newVideoAssetResolveContext(t, `{"model":"seedance-video"}`)
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeVVDance, ChannelId: 10},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			VideoAssetRepairOriginalBody: []byte(`{"model":"seedance-video","content":[{"image_url":{"url":"asset://asset-public"}}]}`),
			VideoAssetRepairBindings:     map[string]string{"asset-public": "asset-upstream"},
		},
	}
	taskErr := &dto.TaskError{
		Code:       "fail_to_fetch_task",
		Message:    `{"error":{"code":"InvalidParameter","message":"The specified asset asset-upstream is not found"}}`,
		StatusCode: http.StatusBadRequest,
	}

	retry, repairErr := retryVideoAssetMapping(ctx, info, taskErr)

	require.False(t, retry)
	require.Nil(t, repairErr)
	require.False(t, info.TaskRelayInfo.VideoAssetRepairTried)
}

func TestBuildTurboVideoAssetFallbackBodyKeepsUpstreamFlowWithoutSourceURL(t *testing.T) {
	body, publicIDs, err := buildTurboVideoAssetFallbackBody(
		[]byte(`{"content":[{"image_url":{"url":"asset://asset-public"}}]}`),
		[]videoAssetRewrite{{Asset: &model.VideoAsset{
			PublicAssetID: "asset-public",
			Provider:      model.VideoAssetProviderTurboVideo,
			SourceURL:     "",
		}}},
	)

	require.NoError(t, err)
	require.Nil(t, body)
	require.Nil(t, publicIDs)
}

func TestResolveVideoAssetsForTaskUsesRepairedTurboUpstreamIDWithoutSourceURL(t *testing.T) {
	setupVideoAssetResolveTestDB(t)

	const modelName = "seedance-video"
	insertVideoAssetResolveChannel(t, 10, "default", modelName)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 10).Update("type", constant.ChannelTypeTurboVideo).Error)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-stale",
		UserID:           7,
		TokenID:          8,
		Model:            modelName,
		ChannelID:        10,
		Provider:         model.VideoAssetProviderTurboVideo,
		Status:           "stale",
		UpstreamAssetID:  "upstream-repaired",
		UpstreamAssetURL: "asset://upstream-stale",
	}))
	ctx := newVideoAssetResolveContext(t, `{
		"model":"seedance-video",
		"content":[{"type":"image_url","image_url":{"url":"asset://asset-stale"}}]
	}`)
	info := &relaycommon.RelayInfo{OriginModelName: modelName}

	taskErr := resolveVideoAssetsForTask(ctx, info)

	require.Nil(t, taskErr)
	require.JSONEq(t, `{
		"model":"seedance-video",
		"content":[{"type":"image_url","image_url":{"url":"asset://upstream-repaired"}}]
	}`, readVideoAssetResolveBody(t, ctx))
	require.NotNil(t, info.TaskRelayInfo)
	require.Nil(t, info.TaskRelayInfo.TurboAssetFallbackBody)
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

func TestResolveVideoAssetsForTaskRejectsDifferentProviders(t *testing.T) {
	setupVideoAssetResolveTestDB(t)

	const modelName = "seedance-video"
	insertVideoAssetResolveChannel(t, 10, "default", modelName)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 10).Update("type", constant.ChannelTypeTurboVideo).Error)
	assets := []*model.VideoAsset{
		{
			PublicAssetID:    "asset-turbo",
			UserID:           7,
			TokenID:          8,
			ChannelID:        10,
			Provider:         model.VideoAssetProviderTurboVideo,
			Status:           "completed",
			UpstreamAssetID:  "upstream-turbo",
			UpstreamAssetURL: "asset://upstream-turbo",
		},
		{
			PublicAssetID:    "asset-vvdance",
			UserID:           7,
			TokenID:          8,
			ChannelID:        10,
			Provider:         model.VideoAssetProviderVVDance,
			Status:           "completed",
			UpstreamAssetID:  "upstream-vvdance",
			UpstreamAssetURL: "asset://upstream-vvdance",
		},
	}
	for _, asset := range assets {
		require.NoError(t, model.InsertVideoAsset(asset))
	}
	ctx := newVideoAssetResolveContext(t, `{
		"model":"seedance-video",
		"content":[
			{"type":"image_url","image_url":{"url":"asset://asset-turbo"}},
			{"type":"image_url","image_url":{"url":"asset://asset-vvdance"}}
		]
	}`)
	ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath

	taskErr := resolveVideoAssetsForTask(ctx, &relaycommon.RelayInfo{OriginModelName: modelName})

	require.NotNil(t, taskErr)
	require.Equal(t, "assets_channel_mismatch", taskErr.Code)
	require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
}

func TestResolveVideoAssetsForTaskRejectsChangedProvider(t *testing.T) {
	setupVideoAssetResolveTestDB(t)

	const modelName = "seedance-video"
	insertVideoAssetResolveChannel(t, 10, "default", modelName)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 10).Update("type", constant.ChannelTypeVVDance).Error)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-old-provider",
		UserID:           7,
		TokenID:          8,
		ChannelID:        10,
		Provider:         model.VideoAssetProviderTurboVideo,
		Status:           "completed",
		UpstreamAssetID:  "upstream-old-provider",
		UpstreamAssetURL: "asset://upstream-old-provider",
	}))
	ctx := newVideoAssetResolveContext(t, `{
		"model":"seedance-video",
		"content":[{"type":"image_url","image_url":{"url":"asset://asset-old-provider"}}]
	}`)
	ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath

	taskErr := resolveVideoAssetsForTask(ctx, &relaycommon.RelayInfo{OriginModelName: modelName})

	require.NotNil(t, taskErr)
	require.Equal(t, "asset_channel_unavailable", taskErr.Code)
	require.Equal(t, http.StatusConflict, taskErr.StatusCode)
	require.Contains(t, taskErr.Message, "upload the asset again")
	require.NotContains(t, taskErr.Message, "10")
}

func TestOfficialVideoTaskRequiresReuploadForUnknownRepairResult(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-repair-unknown",
		UserID:           7,
		TokenID:          8,
		GroupID:          1,
		ChannelID:        10,
		Provider:         model.VideoAssetProviderTurboVideo,
		Status:           model.VideoAssetStatusRepairUnknown,
		UpstreamAssetID:  "upstream-repair-unknown",
		UpstreamAssetURL: "asset://upstream-repair-unknown",
	}))
	ctx := newVideoAssetResolveContext(t, `{
		"model":"seedance-video",
		"content":[{"type":"image_url","image_url":{"url":"asset://asset-repair-unknown"}}]
	}`)
	ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath

	taskErr := resolveVideoAssetsForTask(ctx, &relaycommon.RelayInfo{OriginModelName: "seedance-video"})

	require.NotNil(t, taskErr)
	require.Equal(t, "asset_reupload_required", taskErr.Code)
	require.Equal(t, http.StatusConflict, taskErr.StatusCode)
	require.Contains(t, taskErr.Message, "uploaded again")
	require.NotContains(t, taskErr.Message, "10")
}

func TestResolveVideoAssetsForTaskRejectsMultiKeyChannel(t *testing.T) {
	setupVideoAssetResolveTestDB(t)

	const modelName = "seedance-video"
	insertVideoAssetResolveChannel(t, 10, "default", modelName)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 10).Updates(map[string]any{
		"type":         constant.ChannelTypeTurboVideo,
		"channel_info": model.ChannelInfo{IsMultiKey: true},
	}).Error)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-multi-key",
		UserID:           7,
		TokenID:          8,
		ChannelID:        10,
		Provider:         model.VideoAssetProviderTurboVideo,
		Status:           "completed",
		UpstreamAssetID:  "upstream-multi-key",
		UpstreamAssetURL: "asset://upstream-multi-key",
	}))
	ctx := newVideoAssetResolveContext(t, `{
		"model":"seedance-video",
		"content":[{"type":"image_url","image_url":{"url":"asset://asset-multi-key"}}]
	}`)
	ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath

	taskErr := resolveVideoAssetsForTask(ctx, &relaycommon.RelayInfo{OriginModelName: modelName})

	require.NotNil(t, taskErr)
	require.Equal(t, "asset_channel_unavailable", taskErr.Code)
	require.Equal(t, http.StatusConflict, taskErr.StatusCode)
	require.Contains(t, taskErr.Message, "upload the asset again")
	require.NotContains(t, taskErr.Message, "10")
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
	require.Contains(t, taskErr.Message, "upload it again")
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
