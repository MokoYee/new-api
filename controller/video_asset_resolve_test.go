package controller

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
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func setupVideoAssetResolveTestDB(t *testing.T) {
	t.Helper()

	gin.SetMode(gin.TestMode)
	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	originalRedisEnabled := common.RedisEnabled
	originalMainDatabaseType := common.MainDatabaseType()
	originalLogDatabaseType := common.LogDatabaseType()
	common.MemoryCacheEnabled = false
	common.RedisEnabled = false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	originalDB := model.DB
	originalLOGDB := model.LOG_DB
	originalMaster, originalSQLitePath := common.IsMasterNode, common.SQLitePath

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	// 使用启动入口初始化保留列名，普通路由查询不能依赖其他测试提前初始化全局状态。
	common.IsMasterNode, common.SQLitePath = false, dsn
	t.Setenv("SQL_DSN", "local")
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitDB())
	db := model.DB
	sqlDB, err := db.DB()
	require.NoError(t, err)
	// 内存 SQLite 的事务并发由单连接串行化，上游请求仍按任务并发执行。
	sqlDB.SetMaxOpenConns(1)
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(
		&model.Channel{}, &model.Ability{}, &model.MaterialLibrary{}, &model.MaterialLibraryChannel{}, &model.VideoAssetGroup{},
		&model.VideoAssetGroupMaterialBinding{}, &model.VideoAssetBinding{}, &model.VideoAssetCreationAttempt{}, &model.VideoAsset{}, &model.SeedancePublicAsset{},
	))
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.VideoMaterialLog{}))
	model.LOG_DB = db

	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	t.Cleanup(func() {
		// 自动素材日志异步写入，恢复全局 DB 前必须等待这批写入结束。
		require.Eventually(t, func() bool { return gopool.WorkerCount() == 0 }, 3*time.Second, 10*time.Millisecond)
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
		common.RedisEnabled = originalRedisEnabled
		common.SetDatabaseTypes(originalMainDatabaseType, originalLogDatabaseType)
		model.DB = originalDB
		model.LOG_DB = originalLOGDB
		common.IsMasterNode, common.SQLitePath = originalMaster, originalSQLitePath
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

func newVideoAssetReferencePayload(assetURL string) any {
	return map[string]any{"content": []any{
		map[string]any{"type": "image_url", "image_url": map[string]any{"url": assetURL}},
	}}
}

// 提示词和样片不是素材依赖；即使内容以素材地址开头，也不能进入查库或替换流程。
func TestVideoTaskAssetReferencesIgnoreNonMediaFields(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"chinese_prompt", `{"content":[{"type":"text","text":"asset://asset-20261117015741-m1gkd中的人物在asset://asset-20261117015740-ilpsn中的琴棚里弹琴。"}]}`},
		{"exact_asset_prompt", `{"content":[{"type":"text","text":"asset://asset-public"}]}`},
		{"draft_and_metadata", `{"content":[{"type":"draft_task","draft_task":{"id":"task-draft","hint":"asset://asset-public"}}],"metadata":{"type":"image_url","image_url":{"url":"asset://asset-public"}}}`},
		{"mismatched_media", `{"content":[{"type":"text","text":"剧情分镜","image_url":{"url":"asset://asset-public"}},{"type":"image_url","audio_url":{"url":"asset://asset-public"}},{"type":"future_type","image_url":{"url":"asset://asset-public"}}]}`},
		{"malformed_media", `{"content":[null,"asset://asset-public",{"type":"image_url","image_url":"asset://asset-public"},{"type":"video_url","video_url":{"url":123}},{"image_url":{"url":"asset://asset-public"}}]}`},
	} {
		for _, path := range []string{relayconstant.OfficialVideoTaskPath, relayconstant.VolcArkVideoTaskPath} {
			t.Run(tc.name+path, func(t *testing.T) {
				ctx := newVideoAssetResolveContext(t, tc.body)
				ctx.Request.URL.Path = path
				// 不初始化数据库；非媒体字段必须在任何素材查询之前被排除。
				require.Nil(t, resolveVideoAssetsForTask(ctx, &relaycommon.RelayInfo{OriginModelName: "doubao-seedance-2-5"}))
				assert.Equal(t, tc.body, readVideoAssetResolveBody(t, ctx))
				_, loggedAssets := ctx.Get(seedanceTaskRequestAssetsKey)
				assert.False(t, loggedAssets)

				var payload any
				require.NoError(t, common.Unmarshal([]byte(tc.body), &payload))
				rewriteVideoAssetBindingValues(&payload, map[string]string{
					"asset://asset-public": "asset://upstream-private",
					"task-draft":           "task-must-not-be-rewritten",
				})
				updated, err := common.Marshal(payload)
				require.NoError(t, err)
				assert.JSONEq(t, tc.body, string(updated))
			})
		}
	}
}

// 三类媒体均保留素材校验，不能因跳过提示词而把真正的素材地址一起放行。
func TestRewriteVideoAssetValueRejectsUnknownTypedMedia(t *testing.T) {
	for _, contentType := range []string{"image_url", "video_url", "audio_url"} {
		t.Run(contentType, func(t *testing.T) {
			payload := any(map[string]any{"content": []any{
				map[string]any{"type": contentType, contentType: map[string]any{"url": "asset://unknown"}},
			}})
			var rewrites []videoAssetRewrite
			// Token 为零时模型直接返回未找到，无需连接数据库即可验证解析边界。
			err := rewriteVideoAssetValue(7, 0, true, &payload, &rewrites)
			require.EqualError(t, err, "asset does not exist or is not accessible")
			assert.Empty(t, rewrites)
		})
	}
}

// URL 转换仅作用于声明能力的渠道，覆盖原库查询、源地址回退及所有权和状态边界。
func TestResolveVideoAssetURLsForLumlum(t *testing.T) {
	for _, path := range []string{relayconstant.OfficialVideoTaskPath, relayconstant.VolcArkVideoTaskPath} {
		for _, tc := range []struct {
			name, detailURL, sourceURL, status, libraryKey, targetGroup               string
			queryStatus, owner, token, deletedAt, targetType, wantStatus, wantQueries int
			unknown, modelDenied, sourceDisabled, canceled                            bool
			wantURL                                                                   string
		}{
			{name: "detail_url", detailURL: "https://assets.example.com/fresh.png?signature=keep", wantURL: "https://assets.example.com/fresh.png?signature=keep", wantQueries: 1},
			{name: "query_failed", queryStatus: 502, wantURL: "https://source.example.com/original.png", wantQueries: 1},
			{name: "no_detail_url", wantURL: "https://source.example.com/original.png", wantQueries: 1},
			{name: "http_detail_url", detailURL: "http://assets.example.com/fresh.png", wantURL: "https://source.example.com/original.png", wantQueries: 1},
			{name: "detail_available_without_https_source", sourceURL: "http://source.example.com/original.png", detailURL: "https://assets.example.com/fresh.png", wantURL: "https://assets.example.com/fresh.png", wantQueries: 1},
			{name: "same_user_other_token", token: 9, detailURL: "https://assets.example.com/fresh.png", wantURL: "https://assets.example.com/fresh.png", wantQueries: 1},
			{name: "library_changed", libraryKey: "different-library", wantURL: "https://source.example.com/original.png"},
			{name: "source_disabled", sourceDisabled: true, wantURL: "https://source.example.com/original.png"},
			{name: "stale_source", status: model.VideoAssetStatusStale, queryStatus: 404, wantURL: "https://source.example.com/original.png", wantQueries: 1},
			{name: "no_https_url", sourceURL: "http://source.example.com/original.png", wantStatus: 400, wantQueries: 1},
			{name: "other_user", owner: 99, token: 99, wantStatus: 400},
			{name: "deleted", deletedAt: 1, wantStatus: 400},
			{name: "pending", status: model.VideoAssetBindingStatusPending, wantStatus: 429},
			{name: "failed", status: model.VideoAssetBindingStatusFailed, wantStatus: 429},
			{name: "unmapped_public_asset", unknown: true, wantStatus: 400},
			{name: "model_forbidden", modelDenied: true, wantStatus: 403},
			{name: "target_group_forbidden", targetGroup: "another-group", wantStatus: 503},
			{name: "request_canceled", canceled: true, wantStatus: 400},
			{name: "other_adapter_unchanged", targetType: constant.ChannelTypeGenericVideo, wantStatus: 503},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				setupVideoAssetResolveTestDB(t)
				var queries, writes atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodGet || r.URL.Path != "/api/v1/assets/original-private-id" {
						writes.Add(1)
						http.Error(w, "unexpected asset operation", http.StatusBadRequest)
						return
					}
					queries.Add(1)
					assert.Equal(t, "Bearer key-6101", r.Header.Get("Authorization"))
					if tc.queryStatus != 0 {
						w.WriteHeader(tc.queryStatus)
						_, _ = io.WriteString(w, `{"error":{"code":"asset_not_found","message":"private upstream diagnostics"}}`)
						return
					}
					_, _ = fmt.Fprintf(w, `{"id":"original-private-id","status":"Active","url":%q}`, tc.detailURL)
				}))
				t.Cleanup(server.Close)
				const modelName = "dreamina-seedance-2-0"
				insertVideoAssetResolveChannel(t, 6101, "default", modelName)
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 6101).Updates(map[string]any{
					"type": constant.ChannelTypeTurboVideo, "setting": `{"asset_base_url":"` + server.URL + `"}`,
				}).Error)
				if tc.sourceDisabled {
					require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 6101).Update("status", common.ChannelStatusManuallyDisabled).Error)
				}
				targetGroup := tc.targetGroup
				if targetGroup == "" {
					targetGroup = "default"
				}
				insertVideoAssetResolveChannel(t, 6102, targetGroup, modelName)
				targetType := tc.targetType
				if targetType == 0 {
					targetType = constant.ChannelTypeLumlum
				}
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 6102).Update("type", targetType).Error)
				owner, token, status, sourceURL := tc.owner, tc.token, tc.status, tc.sourceURL
				if owner == 0 {
					owner = 7
				}
				if token == 0 {
					token = 8
				}
				if status == "" {
					status = model.VideoAssetStatusCompleted
				}
				if sourceURL == "" {
					sourceURL = "https://source.example.com/original.png"
				}
				asset := &model.VideoAsset{
					PublicAssetID: "asset-url-reference", UserID: owner, TokenID: token, ChannelID: 6101,
					Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image", Status: status, SourceURL: sourceURL,
					UpstreamAssetID: "original-private-id", UpstreamAssetURL: "asset://original-private-id",
					RawResponse: `{"url":"https://assets.example.com/expired.png"}`, MaterialLibraryKey: tc.libraryKey, DeletedAt: int64(tc.deletedAt),
				}
				require.NoError(t, model.InsertVideoAsset(asset))
				assetID := asset.PublicAssetID
				if tc.unknown {
					assetID = "asset-20260903000100-official"
				}
				body := `{"model":"` + modelName + `","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"asset://` + assetID + `"}},{"type":"image_url","role":"last_frame","image_url":{"url":"asset://` + assetID + `"}}],"duration":5,"generate_audio":false,"watermark":false,"return_last_frame":true}`
				ctx := newVideoAssetResolveContext(t, body)
				ctx.Request.URL.Path = path
				if tc.canceled {
					requestCtx, cancel := context.WithCancel(ctx.Request.Context())
					cancel()
					ctx.Request = ctx.Request.WithContext(requestCtx)
				}
				common.SetContextKey(ctx, constant.ContextKeyChannelId, 6102)
				common.SetContextKey(ctx, constant.ContextKeyChannelType, targetType)
				if tc.modelDenied {
					common.SetContextKey(ctx, constant.ContextKeyTokenModelLimitEnabled, true)
					common.SetContextKey(ctx, constant.ContextKeyTokenModelLimit, map[string]bool{"another-model": true})
				}
				info := &relaycommon.RelayInfo{OriginModelName: modelName}
				taskErr := resolveVideoAssetsForTask(ctx, info)
				if tc.wantStatus != 0 {
					require.NotNil(t, taskErr)
					assert.Equal(t, tc.wantStatus, taskErr.StatusCode)
					assert.NotContains(t, fmt.Sprint(taskErr.Error), "private upstream diagnostics")
					if info.TaskRelayInfo != nil {
						assert.Nil(t, info.LockedChannel)
					}
				} else {
					require.Nil(t, taskErr)
					assert.Equal(t, 6102, info.LockedChannel.(*model.Channel).Id)
					actual := readVideoAssetResolveBody(t, ctx)
					assert.Equal(t, tc.wantURL, gjson.Get(actual, "content.0.image_url.url").String())
					assert.Equal(t, tc.wantURL, gjson.Get(actual, "content.1.image_url.url").String())
					assert.Equal(t, "first_frame", gjson.Get(actual, "content.0.role").String())
					assert.Equal(t, "last_frame", gjson.Get(actual, "content.1.role").String())
					assert.False(t, gjson.Get(actual, "generate_audio").Bool())
					assert.False(t, gjson.Get(actual, "watermark").Bool())
					assert.True(t, gjson.Get(actual, "generate_audio").Exists())
					assert.True(t, gjson.Get(actual, "watermark").Exists())
					assert.True(t, gjson.Get(actual, "return_last_frame").Bool())
					assert.Nil(t, info.TaskRelayInfo.VideoAssetRepairBindings)
					adapter := relay.GetTaskAdaptor(relay.GetTaskPlatform(ctx))
					info.ChannelMeta = &relaycommon.ChannelMeta{ChannelBaseUrl: "https://video.example/api", ApiKey: "sk-test"}
					adapter.Init(info)
					require.Nil(t, adapter.ValidateRequestAndSetAction(ctx, info), "转换后应通过 Lumlum 校验")
					request, err := adapter.BuildRequestBody(ctx, info)
					require.NoError(t, err)
					upstreamBody, err := io.ReadAll(request)
					require.NoError(t, err)
					assert.Equal(t, tc.wantURL, gjson.GetBytes(upstreamBody, "content.0.image_url.url").String())
					assert.NotContains(t, string(upstreamBody), "asset://")
				}
				assert.EqualValues(t, tc.wantQueries, queries.Load(), "同一素材重复引用只查一次")
				assert.Zero(t, writes.Load(), "不能向任何素材库提交创建或重传")
				var stored model.VideoAsset
				require.NoError(t, model.DB.First(&stored, asset.ID).Error)
				assert.Equal(t, *asset, stored, "URL 转换不能改写原素材映射")
				var bindings int64
				require.NoError(t, model.DB.Model(&model.VideoAssetBinding{}).Count(&bindings).Error)
				assert.Zero(t, bindings, "无素材库渠道不能伪造目标绑定")
			})
		}
	}
}

// 混合媒体可来自不同素材渠道，转换后继续保留引用角色及客户端原有 HTTPS 地址。
func TestResolveVideoAssetURLsForLumlumMixedMedia(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	var queries atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		queries.Add(1)
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/assets/")
		_, _ = fmt.Fprintf(w, `{"id":%q,"status":"Active","url":%q}`, id, "https://assets.example.com/"+id)
	}))
	t.Cleanup(server.Close)
	const modelName = "dreamina-seedance-2-0"
	for _, channelID := range []int{6201, 6202, 6203} {
		insertVideoAssetResolveChannel(t, channelID, "default", modelName)
		channelType := constant.ChannelTypeTurboVideo
		if channelID == 6203 {
			channelType = constant.ChannelTypeLumlum
		}
		require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channelID).Updates(map[string]any{
			"type": channelType, "setting": `{"asset_base_url":"` + server.URL + `"}`,
		}).Error)
	}
	for _, input := range []struct {
		id, kind  string
		channelID int
	}{
		{"image", "Image", 6201}, {"video", "Video", 6202}, {"audio", "Audio", 6202},
	} {
		require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
			PublicAssetID: "asset-" + input.id, UserID: 7, TokenID: 8, ChannelID: input.channelID,
			Provider: model.VideoAssetProviderTurboVideo, AssetType: input.kind, Status: model.VideoAssetStatusCompleted,
			SourceURL: "https://source.example.com/" + input.id, UpstreamAssetID: input.id, UpstreamAssetURL: "asset://" + input.id,
		}))
	}
	ctx := newVideoAssetResolveContext(t, `{"model":"dreamina-seedance-2-0","content":[
		{"type":"text","text":"保持参考主体与运镜，制作产品广告。"},
		{"type":"image_url","role":"reference_image","image_url":{"url":"asset://asset-image"}},
		{"type":"video_url","role":"reference_video","video_url":{"url":"asset://asset-video"}},
		{"type":"audio_url","role":"reference_audio","audio_url":{"url":"asset://asset-audio"}},
		{"type":"image_url","role":"reference_image","image_url":{"url":"https://client.example.com/unchanged.png"}}
	],"duration":5}`)
	ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
	common.SetContextKey(ctx, constant.ContextKeyChannelId, 6203)
	common.SetContextKey(ctx, constant.ContextKeyChannelType, constant.ChannelTypeLumlum)
	info := &relaycommon.RelayInfo{OriginModelName: modelName}
	require.Nil(t, resolveVideoAssetsForTask(ctx, info))
	actual := readVideoAssetResolveBody(t, ctx)
	assert.Equal(t, "https://assets.example.com/image", gjson.Get(actual, "content.1.image_url.url").String())
	assert.Equal(t, "https://assets.example.com/video", gjson.Get(actual, "content.2.video_url.url").String())
	assert.Equal(t, "https://assets.example.com/audio", gjson.Get(actual, "content.3.audio_url.url").String())
	assert.Equal(t, "reference_video", gjson.Get(actual, "content.2.role").String())
	assert.Equal(t, "reference_audio", gjson.Get(actual, "content.3.role").String())
	assert.Equal(t, "https://client.example.com/unchanged.png", gjson.Get(actual, "content.4.image_url.url").String())
	assert.Equal(t, "保持参考主体与运镜，制作产品广告。", gjson.Get(actual, "content.0.text").String())
	assert.EqualValues(t, 3, queries.Load())
	assert.Equal(t, 6203, info.LockedChannel.(*model.Channel).Id)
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

func TestOfficialVideoTaskAllowsVerifiedVVDancePublicAsset(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	const (
		modelName = "dreamina-seedance-2-0-260128"
		assetID   = "asset-20260903000100-official"
		channelID = 2499
	)
	var verifyCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		verifyCalls.Add(1)
		require.Equal(t, "GetAsset", r.URL.Query().Get("Action"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.JSONEq(t, `{"ProjectName":"default","Id":"`+assetID+`"}`, string(body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"` + assetID + `","Status":"Active"}}`))
	}))
	t.Cleanup(server.Close)
	insertVideoAssetResolveChannel(t, channelID, "default", modelName)
	setting, err := common.Marshal(relaydto.ChannelSettings{AssetRegion: "cn-beijing"})
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channelID).Updates(map[string]any{
		"type": constant.ChannelTypeVVDance, "key": "api-key|api-secret", "base_url": server.URL, "setting": string(setting),
	}).Error)

	for range 2 {
		ctx := newVideoAssetResolveContext(t, `{"model":"`+modelName+`","content":[{"type":"image_url","image_url":{"url":"asset://`+assetID+`"}}]}`)
		ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
		info := &relaycommon.RelayInfo{OriginModelName: modelName}

		taskErr := resolveVideoAssetsForTask(ctx, info)

		require.Nil(t, taskErr)
		locked, ok := info.LockedChannel.(*model.Channel)
		require.True(t, ok)
		require.Equal(t, channelID, locked.Id)
		require.Contains(t, readVideoAssetResolveBody(t, ctx), "asset://"+assetID)
	}
	require.Equal(t, int32(1), verifyCalls.Load())
}

func TestOfficialVideoTaskRefreshesTurboPendingAssetsBeforeRelay(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	const modelName = "seedance-video"
	var refreshCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/api/v1/assets/upstream-") {
			http.NotFound(w, r)
			return
		}
		refreshCalls.Add(1)
		upstreamID := strings.TrimPrefix(r.URL.Path, "/api/v1/assets/")
		_, _ = w.Write([]byte(fmt.Sprintf(
			`{"id":%q,"status":"Active","url":%q}`,
			upstreamID,
			"https://assets.example.com/"+upstreamID+".png",
		)))
	}))
	t.Cleanup(server.Close)

	insertVideoAssetResolveChannel(t, 10, "default", modelName)
	channelSetting, err := common.Marshal(relaydto.ChannelSettings{AssetBaseURL: server.URL})
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 10).Updates(map[string]any{
		"type": constant.ChannelTypeTurboVideo, "setting": string(channelSetting),
	}).Error)
	for _, suffix := range []string{"a", "b"} {
		require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
			PublicAssetID: "asset-public-" + suffix, UserID: 7, TokenID: 8,
			ChannelID: 10, Provider: model.VideoAssetProviderTurboVideo, Status: "pending",
			UpstreamAssetID: "upstream-" + suffix, UpstreamAssetURL: "asset://upstream-" + suffix,
		}))
	}
	ctx := newVideoAssetResolveContext(t, `{
		"model":"seedance-video",
		"content":[
			{"type":"image_url","image_url":{"url":"asset://asset-public-a"}},
			{"type":"image_url","image_url":{"url":"asset://asset-public-b"}}
		]
	}`)
	ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath

	taskErr := resolveVideoAssetsForTask(ctx, &relaycommon.RelayInfo{OriginModelName: modelName})

	require.Nil(t, taskErr)
	require.Equal(t, int32(2), refreshCalls.Load())
	requestBody := readVideoAssetResolveBody(t, ctx)
	require.Contains(t, requestBody, "asset://upstream-a")
	require.Contains(t, requestBody, "asset://upstream-b")
	for _, suffix := range []string{"a", "b"} {
		asset, found, err := model.GetVideoAssetByTokenAndPublicID(8, "asset-public-"+suffix)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, model.VideoAssetStatusCompleted, asset.Status)
	}
}

func TestOfficialVideoTaskStillRejectsTurboAssetProcessingUpstream(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	const modelName = "seedance-video"
	// 第一次真实查询后结束请求预算，覆盖等待退出分支而不让测试实际等待 30 秒。
	waitCtx, cancelWait := context.WithCancel(t.Context())
	defer cancelWait()
	var refreshCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshCalls.Add(1)
		_, _ = w.Write([]byte(`{"id":"upstream-pending","status":"Processing"}`))
		cancelWait()
	}))
	t.Cleanup(server.Close)

	insertVideoAssetResolveChannel(t, 10, "default", modelName)
	channelSetting, err := common.Marshal(relaydto.ChannelSettings{AssetBaseURL: server.URL})
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 10).Updates(map[string]any{
		"type": constant.ChannelTypeTurboVideo, "setting": string(channelSetting),
	}).Error)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID: "asset-public-pending", UserID: 7, TokenID: 8,
		ChannelID: 10, Provider: model.VideoAssetProviderTurboVideo, Status: "pending",
		UpstreamAssetID: "upstream-pending", UpstreamAssetURL: "asset://upstream-pending",
	}))
	ctx := newVideoAssetResolveContext(t, `{
		"model":"seedance-video",
		"content":[{"type":"image_url","image_url":{"url":"asset://asset-public-pending"}}]
	}`)
	ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
	ctx.Request = ctx.Request.WithContext(waitCtx)

	taskErr := resolveVideoAssetsForTask(ctx, &relaycommon.RelayInfo{OriginModelName: modelName})

	require.NotNil(t, taskErr)
	require.Equal(t, "asset_repair_in_progress", taskErr.Code)
	require.Equal(t, http.StatusTooManyRequests, taskErr.StatusCode)
	require.Positive(t, refreshCalls.Load())
}

func TestOfficialVideoTaskRejectsOwnedTurboUpstreamAssetID(t *testing.T) {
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
	taskErr := resolveVideoAssetsForTask(ctx, &relaycommon.RelayInfo{OriginModelName: modelName})

	require.NotNil(t, taskErr)
	require.Equal(t, "resolve_video_assets_failed", taskErr.Code)
}

func TestOfficialVideoTaskMigratesBindingFromChannelRemovedFromCurrentRoute(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	const modelName = "seedance-video"
	var createCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-upstream-new" {
			_, _ = w.Write([]byte(`{"id":"asset-upstream-new","status":"Active"}`))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/assets" {
			http.NotFound(w, r)
			return
		}
		createCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"asset-upstream-new","status":"Active"}`))
	}))
	defer target.Close()
	insertVideoAssetResolveChannel(t, 10, "legacy", modelName)
	insertVideoAssetResolveChannel(t, 11, "default", modelName)
	legacySettings, err := common.Marshal(relaydto.ChannelSettings{AssetBaseURL: "https://legacy-assets.example.com"})
	require.NoError(t, err)
	targetSettings, err := common.Marshal(relaydto.ChannelSettings{AssetBaseURL: target.URL})
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 10).Updates(map[string]any{
		"type":    constant.ChannelTypeTurboVideo,
		"setting": string(legacySettings),
	}).Error)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 11).Updates(map[string]any{
		"type":    constant.ChannelTypeTurboVideo,
		"setting": string(targetSettings),
	}).Error)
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
	require.Equal(t, int32(1), createCalls.Load())
	locked, ok := info.LockedChannel.(*model.Channel)
	require.True(t, ok)
	require.Equal(t, 11, locked.Id)
	require.Equal(t, 11, info.TaskRelayInfo.VideoAssetRepairTargetChannel)
	require.Equal(t, model.VideoAssetProviderTurboVideo, info.TaskRelayInfo.VideoAssetRepairTargetProvider)
	require.Equal(t, map[string]string{"asset-public": "asset-upstream-new"}, info.TaskRelayInfo.VideoAssetRepairBindings)
	require.True(t, info.TaskRelayInfo.VideoAssetRepairCachedBindings["asset-public"])
	require.Contains(t, readVideoAssetResolveBody(t, ctx), "asset://asset-upstream-new")
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(8, "asset-public")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, 11, stored.ChannelID)
	require.Equal(t, "asset-upstream-new", stored.UpstreamAssetID)
	var targetBinding model.VideoAssetBinding
	require.NoError(t, model.DB.Where("source_asset_id = ? and target_token_id = ? and target_channel_id = ?", "asset-public", 8, 11).First(&targetBinding).Error)
	require.Equal(t, "asset-upstream-new", targetBinding.UpstreamAssetID)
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
	settings, err := common.Marshal(relaydto.ChannelSettings{AssetBaseURL: server.URL})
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

// 有效租约内已有候选时，视频提交必须查询候选，且超时重试不能重复创建。
func TestOfficialVideoTaskReadsLeasedLegacyRepairCandidate(t *testing.T) {
	for _, scenario := range []string{"active", "processing_then_active", "lease_released", "wait_canceled", "candidate_changed", "query_failed"} {
		t.Run(scenario, func(t *testing.T) {
			setupVideoAssetResolveTestDB(t)
			const modelName = "seedance-video"
			waitCtx, cancelWait := context.WithCancel(t.Context())
			defer cancelWait()
			var queries, unexpectedCalls atomic.Int32
			var retry atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/assets/asset-candidate" {
					unexpectedCalls.Add(1)
					http.Error(w, "unexpected create or old asset lookup", http.StatusBadRequest)
					return
				}
				count := queries.Add(1)
				if scenario == "query_failed" {
					http.Error(w, "upstream unavailable", http.StatusServiceUnavailable)
					return
				}
				if scenario == "candidate_changed" {
					// 上游查询返回前模拟另一请求替换候选，旧 Active 不得覆盖新状态。
					err := model.DB.Model(&model.VideoAsset{}).Where("public_asset_id = ?", "asset-public-leased").Updates(map[string]any{
						"repair_upstream_asset_id": "asset-newer", "binding_version": 1,
					}).Error
					assert.NoError(t, err)
				}
				if scenario == "lease_released" && count == 1 {
					// 原请求结束等待并释放租约，当前请求应接管同一候选继续查询。
					err := model.DB.Model(&model.VideoAsset{}).Where("public_asset_id = ?", "asset-public-leased").Update("repair_lease_until", 0).Error
					assert.NoError(t, err)
				}
				status := "Active"
				if (scenario == "processing_then_active" || scenario == "lease_released") && count == 1 || scenario == "wait_canceled" && !retry.Load() {
					status = "Processing"
				}
				_, _ = fmt.Fprintf(w, `{"id":"asset-candidate","status":%q}`, status)
				if scenario == "wait_canceled" && !retry.Load() {
					// 确定性结束同步预算，避免测试实际等待 30 秒。
					cancelWait()
				}
			}))
			t.Cleanup(server.Close)
			insertVideoAssetResolveChannel(t, 11, "default", modelName)
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 11).Updates(map[string]any{
				"type": constant.ChannelTypeTurboVideo, "setting": `{"asset_base_url":"` + server.URL + `"}`,
			}).Error)
			asset := &model.VideoAsset{
				PublicAssetID: "asset-public-leased", UserID: 7, TokenID: 8,
				ChannelID: 11, Provider: model.VideoAssetProviderTurboVideo, Status: model.VideoAssetStatusRepairing,
				AssetType: "Image", UpstreamAssetID: "asset-old", UpstreamAssetURL: "asset://asset-old",
				SourceURL: "https://cdn.example.com/reference.png", RepairLeaseOwner: "original-worker",
				RepairLeaseUntil: common.GetTimestamp() + 60, RepairCreateStartedAt: common.GetTimestamp(),
				RepairTargetChannelID: 11, RepairTargetProvider: model.VideoAssetProviderTurboVideo,
				RepairUpstreamAssetID: "asset-candidate", RepairUpstreamAssetURL: "asset://asset-candidate",
			}
			require.NoError(t, model.InsertVideoAsset(asset))
			body := `{"model":"seedance-video","content":[{"type":"image_url","image_url":{"url":"asset://asset-public-leased"}}]}`
			ctx := newVideoAssetResolveContext(t, body)
			ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
			ctx.Request = ctx.Request.WithContext(waitCtx)
			taskErr := resolveVideoAssetsForTask(ctx, &relaycommon.RelayInfo{OriginModelName: modelName})
			if scenario == "wait_canceled" || scenario == "candidate_changed" || scenario == "query_failed" {
				require.NotNil(t, taskErr)
				wantStatus := http.StatusTooManyRequests
				if scenario == "query_failed" {
					// 已收到上游明确的 503 时保留真实状态码，便于客户端按服务暂不可用重试。
					wantStatus = http.StatusServiceUnavailable
				}
				assert.Equal(t, wantStatus, taskErr.StatusCode)
				stored, found, err := model.GetVideoAssetByTokenAndPublicID(8, asset.PublicAssetID)
				require.NoError(t, err)
				require.True(t, found)
				assert.Equal(t, "asset-old", stored.UpstreamAssetID)
				assert.Equal(t, "original-worker", stored.RepairLeaseOwner)
				assert.Equal(t, model.VideoAssetStatusRepairing, stored.Status)
				wantCandidate := "asset-candidate"
				if scenario == "candidate_changed" {
					wantCandidate = "asset-newer"
				}
				assert.Equal(t, wantCandidate, stored.RepairUpstreamAssetID)
				if scenario != "wait_canceled" {
					assert.Positive(t, queries.Load())
					assert.Zero(t, unexpectedCalls.Load())
					return
				}
				// 下一次请求复用同一个候选，原写租约仍有效也可以确认激活并继续任务。
				retry.Store(true)
				ctx = newVideoAssetResolveContext(t, body)
				ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
				taskErr = resolveVideoAssetsForTask(ctx, &relaycommon.RelayInfo{OriginModelName: modelName})
			}
			require.Nil(t, taskErr)
			assert.Contains(t, readVideoAssetResolveBody(t, ctx), "asset://asset-candidate")
			assert.Positive(t, queries.Load())
			assert.Zero(t, unexpectedCalls.Load())
			stored, found, err := model.GetVideoAssetByTokenAndPublicID(8, asset.PublicAssetID)
			require.NoError(t, err)
			require.True(t, found)
			assert.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
			assert.Equal(t, "asset-candidate", stored.UpstreamAssetID)
			assert.Empty(t, stored.RepairLeaseOwner)
		})
	}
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

func TestResolveVideoAssetsForTaskBuildsRepairContext(t *testing.T) {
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

func TestBuildSeedanceTaskRequestSnapshotUsesCustomerSourceURL(t *testing.T) {
	asset := &model.VideoAsset{
		PublicAssetID:    "asset-public-snapshot",
		UserID:           7,
		TokenID:          8,
		Model:            "doubao-seedance-2-0",
		ChannelID:        10,
		Provider:         model.VideoAssetProviderVVDance,
		AssetType:        "Image",
		Status:           model.VideoAssetStatusCompleted,
		SourceURL:        "https://source.example.com/reference.png",
		UpstreamAssetID:  "asset-upstream-snapshot",
		UpstreamAssetURL: "asset://asset-upstream-snapshot",
	}
	body := []byte(`{
		"model":"doubao-seedance-2-0",
		"content":[
			{"type":"image_url","image_url":{"url":"asset://asset-public-snapshot"}},
			{"type":"image_url","image_url":{"url":"asset://asset-public-snapshot"}}
		]
	}`)

	resolvedBody, assets := buildSeedanceTaskRequestSnapshot(body, []videoAssetRewrite{{Asset: asset}, {Asset: asset}})

	require.JSONEq(t, `{
		"model":"doubao-seedance-2-0",
		"content":[
			{"type":"image_url","image_url":{"url":"https://source.example.com/reference.png"}},
			{"type":"image_url","image_url":{"url":"https://source.example.com/reference.png"}}
		]
	}`, string(resolvedBody))
	require.Equal(t, []seedanceTaskAssetSnapshot{{
		AssetID:         "asset-public-snapshot",
		AssetType:       "Image",
		SourceURL:       "https://source.example.com/reference.png",
		UpstreamAssetID: "asset-upstream-snapshot",
	}}, assets)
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
}

func TestShouldRepairStaleVideoAssetUsesUnifiedProviderRegistry(t *testing.T) {
	tests := []struct {
		name              string
		officialVideoTask bool
		provider          string
		want              bool
	}{
		{name: "BytePlus unified task", officialVideoTask: true, provider: model.VideoAssetProviderBytePlusDance, want: true},
		{name: "SeedanceBearer unified task", officialVideoTask: true, provider: model.VideoAssetProviderSeedanceBearer, want: true},
		{name: "Turbo unified task", officialVideoTask: true, provider: model.VideoAssetProviderTurboVideo, want: true},
		{name: "unregistered provider", officialVideoTask: true, provider: "unregistered", want: false},
		{name: "dedicated compatibility task", officialVideoTask: false, provider: model.VideoAssetProviderBytePlusDance, want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.want, shouldRepairStaleVideoAsset(test.officialVideoTask, test.provider))
		})
	}
}

func TestOfficialVideoTaskRepairsVVDanceAssetEvictedForCapacity(t *testing.T) {
	setupVideoAssetResolveTestDB(t)

	const modelName = "doubao-seedance-2-0-260128"
	var createAssetCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"group-repaired"}}`))
		case "CreateAsset":
			createAssetCalls.Add(1)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"upstream-repaired"}}`))
		case "GetAsset":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"upstream-repaired","GroupId":"group-repaired","Status":"Active"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	insertVideoAssetResolveChannel(t, 10, "default", modelName)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 10).Updates(map[string]any{
		"type":     constant.ChannelTypeVVDance,
		"key":      "api-key|api-secret",
		"base_url": server.URL,
	}).Error)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-evicted",
		UserID:           7,
		TokenID:          8,
		Model:            modelName,
		ChannelID:        10,
		Provider:         model.VideoAssetProviderVVDance,
		AssetType:        "Image",
		Status:           model.VideoAssetStatusStale,
		DisplayName:      "evicted-reference",
		SourceURL:        "https://example.com/reference.png",
		UpstreamAssetID:  "upstream-evicted",
		UpstreamAssetURL: "asset://upstream-evicted",
	}))
	ctx := newVideoAssetResolveContext(t, `{
		"model":"doubao-seedance-2-0-260128",
		"content":[{"type":"image_url","image_url":{"url":"asset://asset-evicted"}}]
	}`)
	ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
	info := &relaycommon.RelayInfo{OriginModelName: modelName}

	taskErr := resolveVideoAssetsForTask(ctx, info)

	require.Nil(t, taskErr)
	require.Contains(t, readVideoAssetResolveBody(t, ctx), "asset://upstream-repaired")
	require.Equal(t, int32(1), createAssetCalls.Load(), "同一请求内不能重复创建已完成修复的素材")
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(8, "asset-evicted")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
	require.Equal(t, "upstream-repaired", stored.UpstreamAssetID)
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

func TestLegacyVideoTaskRejectsDifferentProviders(t *testing.T) {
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
	require.Equal(t, http.StatusServiceUnavailable, taskErr.StatusCode)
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
	require.Equal(t, http.StatusServiceUnavailable, taskErr.StatusCode)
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
	originalGroupRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`[]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"default","vip":"vip"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalGroupRatios))
	})

	ctx := newVideoAssetResolveContext(t, `{
		"model":"dreamina-seedance-2-0-260128",
		"content":[{"type":"image_url","image_url":{"url":"asset://asset-public-1"}}]
	}`)
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "auto")
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip"})
	info := &relaycommon.RelayInfo{OriginModelName: modelName}

	taskErr := resolveVideoAssetsForTask(ctx, info)
	require.Nil(t, taskErr)
	require.Equal(t, "vip", common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup))
}
