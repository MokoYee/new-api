package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func insertUnifiedTurboRepairFixture(t *testing.T, channelID, tokenID int, sourceURL string) (*model.VideoAssetGroup, *model.VideoAsset) {
	t.Helper()
	group := &model.VideoAssetGroup{
		PublicGroupID:   "group-repair",
		UserID:          7,
		TokenID:         tokenID,
		ChannelID:       channelID,
		Provider:        model.VideoAssetProviderTurboVideo,
		UpstreamGroupID: "upstream-group",
		Name:            "repair-group",
		Status:          model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))

	asset := &model.VideoAsset{
		PublicAssetID:    "asset-public",
		UserID:           7,
		TokenID:          tokenID,
		GroupID:          group.ID,
		ChannelID:        channelID,
		Provider:         model.VideoAssetProviderTurboVideo,
		AssetType:        "Image",
		Status:           model.VideoAssetStatusCompleted,
		DisplayName:      "reference",
		SourceURL:        sourceURL,
		UpstreamAssetID:  "asset-old",
		UpstreamAssetURL: "asset://asset-old",
	}
	require.NoError(t, model.InsertVideoAssetForActiveGroup(group, asset))
	return group, asset
}

func prepareExpiredUnifiedTurboRepairCandidate(t *testing.T, asset *model.VideoAsset, candidateID string) {
	t.Helper()
	leaseOwner := "previous-worker"
	leaseUntil := time.Now().Unix() + 60
	_, claimed, err := model.ClaimVideoAssetRepair(
		asset.TokenID,
		asset.PublicAssetID,
		asset.ChannelID,
		asset.Provider,
		asset.UpstreamAssetID,
		asset.BindingVersion,
		leaseOwner,
		leaseUntil,
	)
	require.NoError(t, err)
	require.True(t, claimed)
	marked, err := model.MarkVideoAssetRepairCreateStarted(asset.TokenID, asset.PublicAssetID, leaseOwner, asset.BindingVersion)
	require.NoError(t, err)
	require.True(t, marked)
	saved, err := model.SaveVideoAssetRepairCandidate(asset.TokenID, asset.PublicAssetID, leaseOwner, asset.BindingVersion, "record-new", candidateID, "asset://"+candidateID)
	require.NoError(t, err)
	require.True(t, saved)
	expired, err := model.ExpireVideoAssetRepairLease(asset.TokenID, asset.PublicAssetID, leaseOwner, asset.BindingVersion)
	require.NoError(t, err)
	require.True(t, expired)
}

func TestRepairUnifiedTurboVideoAssetRecreatesPollsAndSwitchesBinding(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 91
		tokenID   = 901
	)
	var createCalls atomic.Int32
	var oldLookupCalls atomic.Int32
	var newLookupCalls atomic.Int32
	var createBody atomic.Value
	createBody.Store("")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-old":
			oldLookupCalls.Add(1)
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			createCalls.Add(1)
			body, _ := io.ReadAll(r.Body)
			createBody.Store(string(body))
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Processing"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-new":
			newLookupCalls.Add(1)
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-success")

	require.Nil(t, repairErr)
	require.True(t, repaired)
	require.Equal(t, int32(1), createCalls.Load())
	require.Equal(t, int32(3), oldLookupCalls.Load(), "旧素材连续三次不存在后才进入重传")
	require.Equal(t, int32(1), newLookupCalls.Load())
	require.JSONEq(t, `{
		"group_id":"upstream-group",
		"asset_type":"Image",
		"url":"https://cdn.example.com/reference.png",
		"name":"reference"
	}`, createBody.Load().(string))

	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, asset.PublicAssetID, stored.PublicAssetID)
	require.Equal(t, "asset-new", stored.UpstreamAssetID)
	require.Equal(t, "asset://asset-new", stored.UpstreamAssetURL)
	require.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
	require.Equal(t, int64(1), stored.BindingVersion)
	require.Empty(t, stored.RepairLeaseOwner)
	require.Empty(t, stored.RepairUpstreamAssetID)
	var attempt model.VideoAssetCreationAttempt
	require.NoError(t, model.DB.First(&attempt, stored.CreationAttemptID).Error)
	assert.Equal(t, model.VideoAssetCreationOperationRepair, attempt.Operation)
	assert.Equal(t, model.VideoAssetCreationStatusActive, attempt.Status)
	assert.Equal(t, "asset-new", attempt.UpstreamAssetID)
	assert.Positive(t, attempt.CreateStartedAt)
	assert.GreaterOrEqual(t, attempt.FirstActiveAt, attempt.CreateStartedAt)
}

func TestLogUnifiedVideoAssetRepairUsesSAEEventField(t *testing.T) {
	logBuffer := captureVideoMaterialTestLogs(t)
	ctx := context.WithValue(context.Background(), common.RequestIdKey, "request-repair-log-format")

	logUnifiedVideoAssetRepair(ctx, unifiedVideoAssetRepairLog{
		Event:           "video_asset_repair",
		RequestID:       "request-repair-log-format",
		TokenID:         242037,
		SourceChannelID: 285,
		TargetChannelID: 273,
		PublicAssetID:   "asset-public",
		OldAssetID:      "asset-old",
		NewAssetID:      "asset-new",
		Result:          "completed",
	})

	line := lastVideoMaterialLogLine(t, logBuffer.String(), "video_asset_repair")
	assert.True(t, strings.HasPrefix(line, "video_asset_repair "))
	assert.Contains(t, line, `result="completed"`)
	assert.NotContains(t, line, `{"event":`)
}

// TestLogVideoAssetMaterialLogsShareRequestWithoutCollisions 保证多素材重传和超时日志独立保存，
// 同时允许用页面复制的原始请求 ID 检索整条请求链路。
func TestLogVideoAssetMaterialLogsShareRequestWithoutCollisions(t *testing.T) {
	for _, requestID := range []string{"request-material-logs", `request_%!\literal`} {
		t.Run(requestID, func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			require.NoError(t, model.DB.AutoMigrate(&model.VideoMaterialLog{}, &model.User{}))
			require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "material-owner"}).Error)
			ctx := context.WithValue(context.Background(), common.RequestIdKey, requestID)
			channel := &model.Channel{Id: 312, Type: constant.ChannelTypeTurboVideo}
			source := &model.VideoAsset{PublicAssetID: "asset-one", UserID: 7, TokenID: 42}
			require.NoError(t, model.InsertVideoMaterialLog(ctx, &model.VideoMaterialLog{
				RequestID: requestID, CreatedAt: time.Now().Unix(), Mode: model.VideoMaterialLogModeUnified,
				Action: "GetAsset", Method: "POST", Path: "/api/v3/", Outcome: model.VideoMaterialLogOutcomeFailure,
			}))
			// 相邻请求包含相同前缀，但不能被原始请求 ID 的检索误匹配。
			require.NoError(t, model.InsertVideoMaterialLog(ctx, &model.VideoMaterialLog{
				RequestID: requestID + "-other:reupload:asset-one", CreatedAt: time.Now().Unix(), Mode: model.VideoMaterialLogModeUnified,
				Action: "ReuploadAsset", Method: "POST", Path: "/api/v3/", Outcome: model.VideoMaterialLogOutcomeSuccess,
			}))
			logVideoAssetMaterialLog(ctx, source, 42, channel, "ReuploadAsset", nil)
			other := *source
			other.PublicAssetID = "asset-two"
			logVideoAssetMaterialLog(ctx, &other, 42, channel, "ReuploadAsset", nil)
			logVideoAssetMaterialLog(ctx, source, 42, channel, "AssetPollTimeout", newUnifiedVideoMaterialError(
				model.VideoAssetErrorPollTimeout, "Asset processing timed out.", http.StatusGatewayTimeout, nil,
			))
			require.Eventually(t, func() bool {
				var count int64
				return model.LOG_DB.Model(&model.VideoMaterialLog{}).Count(&count).Error == nil && count == 5
			}, 2*time.Second, 10*time.Millisecond)
			entries, total, err := model.ListVideoMaterialLogs(ctx, model.VideoMaterialLogQuery{RequestID: requestID})
			require.NoError(t, err)
			assert.EqualValues(t, 4, total)
			require.Len(t, entries, 4)
			for _, entry := range entries {
				detail, err := model.GetVideoMaterialLogByRequestID(ctx, entry.RequestID)
				require.NoError(t, err)
				assert.Equal(t, entry.Action, detail.Action)
				assert.Equal(t, entry.PublicAssetID, detail.PublicAssetID)
			}
		})
	}
}

func TestGetUnifiedVideoAssetRecreatesConfirmedMissingUpstreamAsset(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 97
		tokenID   = 907
	)

	var calls []string
	var callsMu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		callsMu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		callsMu.Unlock()

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-old":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.JSONEq(t, `{
				"group_id":"upstream-group",
				"asset_type":"Image",
				"url":"https://cdn.example.com/reference.png",
				"name":"reference"
			}`, string(body))
			_, _ = w.Write([]byte(`{"id":"asset-recreated","status":"Processing"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-recreated":
			_, _ = w.Write([]byte(`{"id":"asset-recreated","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")

	ctx := newUnifiedVideoMaterialTestContext(t, tokenID, "default")
	record, materialErr := GetUnifiedVideoAssetForUnifiedAPI(ctx, asset.PublicAssetID, "")

	require.Nil(t, materialErr)
	require.NotNil(t, record)
	require.Equal(t, model.VideoAssetStatusCompleted, record.Asset.Status)
	require.Equal(t, "asset-recreated", record.Asset.UpstreamAssetID)

	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "asset-recreated", stored.UpstreamAssetID)
	require.Equal(t, int64(1), stored.BindingVersion)

	callsMu.Lock()
	gotCalls := append([]string(nil), calls...)
	callsMu.Unlock()
	require.GreaterOrEqual(t, len(gotCalls), 5)
	assert.Equal(t, "GET /api/v1/assets/asset-old", gotCalls[0])
	assert.Equal(t, "POST /api/v1/assets", gotCalls[len(gotCalls)-2])
	assert.Equal(t, "GET /api/v1/assets/asset-recreated", gotCalls[len(gotCalls)-1])
	for _, call := range gotCalls {
		assert.NotEqual(t, "GET /api/v1/assets", call)
	}
}

// TestGetUnifiedVideoAssetRepairsAIPingMissingAssetByCurrentPriority 固定线上 500/NotFound 样本，
// 验证旧渠道仍启用时也按更高优先级迁移，不依赖旧渠道的查询结果。
func TestGetUnifiedVideoAssetRepairsAIPingMissingAssetByCurrentPriority(t *testing.T) {
	for _, test := range []struct {
		name     string
		grouped  bool
		response string
		status   int
	}{
		{name: "missing_with_group", grouped: true, status: http.StatusInternalServerError,
			response: `{"ResponseMetadata":{"Action":"GetAsset","Error":{"Code":"NotFound.asset_id","CodeN":0,"Message":"查询素材详情失败: API error: code=NotFound.asset_id, message=The specified asset asset-20261030174558-v89xr is not found."},"Region":"cn-beijing","RequestId":"upstream-request-private","Service":"ark","Version":"2024-01-01"}}`},
		{name: "missing_without_group", status: http.StatusNotFound,
			response: `{"ResponseMetadata":{"Error":{"Code":"NotFound.asset_id","Message":"The specified asset asset-20261030174558-v89xr is not found."}}}`},
		{name: "active_old_channel_is_not_queried", status: http.StatusOK,
			response: `{"ResponseMetadata":{},"Result":{"Id":"asset-20261030174558-v89xr","Status":"Active"}}`},
		{name: "unknown_server_failure", status: http.StatusInternalServerError,
			response: `{"ResponseMetadata":{"Error":{"Code":"InternalError","Message":"asset-20261030174558-v89xr is not found on https://private.example.com"}}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			const sourceChannelID, targetChannelID, tokenID = 273, 312, 242037
			var oldQueries, creates, oldCreates, targetQueries atomic.Int32
			var targetFailed atomic.Bool
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/api/v1/multimodal/sd/assets" {
					if r.URL.Query().Get("Action") != "GetAsset" {
						oldCreates.Add(1)
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					oldQueries.Add(1)
					w.WriteHeader(test.status)
					_, _ = io.WriteString(w, test.response)
					return
				}
				switch r.Method + " " + r.URL.Path {
				case "POST /api/v1/groups":
					_, _ = io.WriteString(w, `{"id":"target-group"}`)
				case "POST /api/v1/assets":
					creates.Add(1)
					_, _ = io.WriteString(w, `{"id":"asset-new-target","status":"Active"}`)
				case "GET /api/v1/assets/asset-new-target":
					targetQueries.Add(1)
					if targetFailed.Load() {
						_, _ = io.WriteString(w, `{"id":"asset-new-target","status":"Failed"}`)
					} else {
						_, _ = io.WriteString(w, `{"id":"asset-new-target","status":"Active"}`)
					}
				default:
					assert.Fail(t, "不得用旧素材 ID 查询新渠道", r.Method+" "+r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			useSeedanceBearerMaterialTestClient(t, server)
			insertUnifiedSeedanceBearerChannel(t, sourceChannelID, server.URL, "default")
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", sourceChannelID).Updates(map[string]any{
				"type": constant.ChannelTypeAIPing, "priority": 99,
			}).Error)
			insertUnifiedTurboChannel(t, targetChannelID, server.URL, "default", false)
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", targetChannelID).Update("priority", 100).Error)
			var group *model.VideoAssetGroup
			if test.grouped {
				group = &model.VideoAssetGroup{
					PublicGroupID: "group-old-aiping", UserID: 7, TokenID: tokenID, ChannelID: sourceChannelID,
					Provider: model.VideoAssetProviderAIPing, Name: "references", Status: model.VideoAssetGroupStatusActive,
				}
				require.NoError(t, model.InsertVideoAssetGroup(group))
			}
			asset := &model.VideoAsset{
				PublicAssetID: "asset-20261030094557-wf4ys", UserID: 7, TokenID: tokenID,
				ChannelID: sourceChannelID, Provider: model.VideoAssetProviderAIPing, AssetType: "Image",
				Status: model.VideoAssetStatusCompleted, SourceURL: "https://cdn.example.com/reference.png",
				UpstreamAssetID: "asset-20261030174558-v89xr", UpstreamAssetURL: "asset://asset-20261030174558-v89xr",
			}
			if group != nil {
				asset.GroupID = group.ID
			}
			require.NoError(t, model.InsertVideoAsset(asset))
			ctx := newUnifiedVideoMaterialTestContext(t, tokenID, "default")
			record, materialErr := GetUnifiedVideoAssetForUnifiedAPI(ctx, asset.PublicAssetID, "")
			assert.Zero(t, oldCreates.Load())
			assert.Zero(t, oldQueries.Load(), "查询按当前优先级选目标，不先访问旧库")
			require.Nil(t, materialErr)
			require.NotNil(t, record)
			assert.Equal(t, asset.PublicAssetID, record.Asset.PublicAssetID)
			assert.Equal(t, targetChannelID, record.Asset.ChannelID)
			assert.Equal(t, "asset-new-target", record.Asset.UpstreamAssetID)
			assert.EqualValues(t, 1, creates.Load())
			var attempt model.VideoAssetCreationAttempt
			require.NoError(t, model.DB.First(&attempt, record.Asset.CreationAttemptID).Error)
			assert.Equal(t, model.VideoAssetCreationStatusActive, attempt.Status)
			assert.Equal(t, targetChannelID, attempt.ChannelID)
			assert.Positive(t, attempt.CreateStartedAt)
			assert.GreaterOrEqual(t, attempt.FirstActiveAt, attempt.CreateStartedAt)
			assert.Zero(t, targetQueries.Load(), "本次创建明确 Active 时直接完成")
			targetFailed.Store(true)
			record, materialErr = GetUnifiedVideoAssetForUnifiedAPI(ctx, asset.PublicAssetID, "")
			require.Nil(t, materialErr)
			require.NotNil(t, record)
			assert.Equal(t, "failed", record.Asset.Status, "后续 GetAsset 必须反映上游最新状态，不能直接返回 Active 快照")
			assert.EqualValues(t, 1, targetQueries.Load())
			assert.EqualValues(t, 1, creates.Load(), "后续查询必须复用已激活的新绑定")
		})
	}
}

// TestAIPingMissingAssetClassificationDoesNotReplayWrites 验证查询业务码不能解除创建未知结果保护。
func TestAIPingMissingAssetClassificationDoesNotReplayWrites(t *testing.T) {
	var writes atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("Action") == "CreateAsset" {
			writes.Add(1)
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"NotFound.asset_id","Message":"The specified asset asset-private is not found."}}}`)
	}))
	t.Cleanup(server.Close)
	useSeedanceBearerMaterialTestClient(t, server)
	channel := seedanceBearerMaterialTestChannel(server.URL)
	channel.Type = constant.ChannelTypeAIPing
	_, adapterErr := createVideoMaterialAssetWithRetry(context.Background(), aipingVideoMaterialAdapter{}, channel,
		videoMaterialAssetInput{AssetType: "Image", URL: "https://cdn.example.com/reference.png"})
	require.NotNil(t, adapterErr)
	assert.True(t, adapterErr.OutcomeUnknown)
	assert.False(t, adapterErr.NotFound)
	assert.EqualValues(t, 1, writes.Load())
}

func TestGetUnifiedVideoAssetMigratesDisabledChannelBeforeQuery(t *testing.T) {
	for _, grouped := range []bool{true, false} {
		t.Run(fmt.Sprintf("grouped=%t", grouped), func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			const oldChannelID, targetChannelID, tokenID = 2591, 2592, 2593
			var oldCalls, createCalls atomic.Int32
			var removed atomic.Bool
			var calls []string
			var callsMu sync.Mutex
			oldServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				oldCalls.Add(1)
				http.Error(w, "disabled channel must not be queried", http.StatusInternalServerError)
			}))
			t.Cleanup(oldServer.Close)
			targetServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				callsMu.Lock()
				calls = append(calls, r.Method+" "+r.URL.Path)
				callsMu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/api/v1/groups":
					_, _ = io.WriteString(w, `{"id":"target-group"}`)
				case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
					body, err := io.ReadAll(r.Body)
					require.NoError(t, err)
					var request struct {
						GroupID string `json:"group_id"`
						URL     string `json:"url"`
					}
					require.NoError(t, common.Unmarshal(body, &request))
					assert.Equal(t, "https://cdn.example.com/reference.png", request.URL)
					if grouped {
						assert.Equal(t, "target-group", request.GroupID, "新渠道必须使用新建的上游组")
					} else {
						assert.Empty(t, request.GroupID)
					}
					_, _ = fmt.Fprintf(w, `{"id":"asset-new-%d","status":"Active"}`, createCalls.Add(1))
				case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-new-1":
					if removed.Load() {
						http.NotFound(w, r)
						return
					}
					_, _ = io.WriteString(w, `{"id":"asset-new-1","status":"Active"}`)
				case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-new-2":
					_, _ = io.WriteString(w, `{"id":"asset-new-2","status":"Active"}`)
				default:
					assert.Fail(t, "目标渠道不能使用旧渠道的素材 ID", r.Method+" "+r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(targetServer.Close)
			insertUnifiedTurboChannel(t, oldChannelID, oldServer.URL, "default", false)
			insertUnifiedTurboChannel(t, targetChannelID, targetServer.URL, "default", false)
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", oldChannelID).Update("status", common.ChannelStatusManuallyDisabled).Error)
			_, asset := insertUnifiedTurboRepairFixture(t, oldChannelID, tokenID, "https://cdn.example.com/reference.png")
			if !grouped {
				require.NoError(t, model.DB.Model(asset).Update("group_id", 0).Error)
			}
			ctx := newUnifiedVideoMaterialTestContext(t, tokenID, "default")
			common.SetContextKey(ctx, constant.ContextKeyVideoMaterialRequestRegion, "cn-beijing")
			record, materialErr := GetUnifiedVideoAssetForUnifiedAPI(ctx, asset.PublicAssetID, "")
			require.Nil(t, materialErr)
			require.NotNil(t, record)
			assert.Equal(t, targetChannelID, record.Asset.ChannelID)
			assert.Equal(t, "asset-new-1", record.Asset.UpstreamAssetID)
			callsMu.Lock()
			initialCalls := append([]string(nil), calls...)
			callsMu.Unlock()
			require.NotEmpty(t, initialCalls)
			assert.Equal(t, "POST /api/v1/assets", initialCalls[len(initialCalls)-1], "本次创建明确 Active 时无需额外确认")
			_, materialErr = GetUnifiedVideoAssetForUnifiedAPI(ctx, asset.PublicAssetID, "")
			require.Nil(t, materialErr)
			callsMu.Lock()
			assert.Equal(t, "GET /api/v1/assets/asset-new-1", calls[len(calls)-1], "后续请求仍查询目标上游")
			callsMu.Unlock()
			assert.EqualValues(t, 1, createCalls.Load(), "可用绑定不能重复创建")

			// 目标渠道后来清空素材时，只对已登记素材执行一次重传并重新查询。
			removed.Store(true)
			record, materialErr = GetUnifiedVideoAssetForUnifiedAPI(ctx, asset.PublicAssetID, "")
			require.Nil(t, materialErr)
			assert.Equal(t, "asset-new-2", record.Asset.UpstreamAssetID)
			assert.EqualValues(t, 2, createCalls.Load())
			assert.Zero(t, oldCalls.Load(), "迁移及目标渠道自愈均不能访问已禁用的旧渠道")
			stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
			require.NoError(t, err)
			require.True(t, found)
			assert.Equal(t, targetChannelID, stored.ChannelID)
			assert.Equal(t, "asset-new-2", stored.UpstreamAssetID)
			assert.Equal(t, int64(2), stored.BindingVersion)
		})
	}
}

// TestGetUnifiedVideoAssetContinuesPausedRepair 复现创建成功、首次确认中断后，客户继续查询同一公开素材的恢复流程。
func TestGetUnifiedVideoAssetContinuesPausedRepair(t *testing.T) {
	for _, targetDisabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("target_disabled=%t", targetDisabled), func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			require.NoError(t, model.DB.AutoMigrate(&model.VideoMaterialLog{}, &model.User{}))
			sqlDB, err := model.DB.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "repair-user"}).Error)
			const sourceChannelID, firstTargetID, currentDefaultID, tokenID = 5101, 5102, 5103, 5104
			var creates, disabledCalls atomic.Int32
			var pauseFirst atomic.Bool
			pauseFirst.Store(true)
			firstRequestCtx, cancelFirst := context.WithCancel(context.Background())
			t.Cleanup(cancelFirst)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path != "/" {
					disabledCalls.Add(1)
					http.Error(w, "disabled source must not be queried", http.StatusInternalServerError)
					return
				}
				switch r.URL.Query().Get("Action") {
				case "CreateAssetGroup":
					_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{"Id":"target-group"}}`)
				case "CreateAsset":
					_, _ = fmt.Fprintf(w, `{"ResponseMetadata":{},"Result":{"Id":"asset-new-%d"}}`, creates.Add(1))
				case "GetAsset":
					var request struct {
						ID string `json:"Id"`
					}
					require.NoError(t, common.DecodeJson(r.Body, &request))
					if pauseFirst.Swap(false) {
						// 用请求取消确定性结束首轮确认，避免测试等待生产环境的 15 秒窗口。
						_, _ = fmt.Fprintf(w, `{"ResponseMetadata":{},"Result":{"Id":%q,"Status":"Processing"}}`, request.ID)
						cancelFirst()
						return
					}
					_, _ = fmt.Fprintf(w, `{"ResponseMetadata":{},"Result":{"Id":%q,"GroupId":"target-group","Status":"Active","URL":"https://assets.example.com/reference.png"}}`, request.ID)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			useSeedanceBearerMaterialTestClient(t, server)
			insertUnifiedSeedanceBearerChannel(t, sourceChannelID, server.URL, "default")
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", sourceChannelID).Updates(map[string]any{
				"type": constant.ChannelTypeDXSeedance, "status": common.ChannelStatusManuallyDisabled,
			}).Error)
			insertUnifiedSeedanceBearerChannel(t, firstTargetID, server.URL, "default")
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", firstTargetID).Update("priority", 100).Error)
			group := &model.VideoAssetGroup{
				PublicGroupID: "group-paused-repair", UserID: 7, TokenID: tokenID, ChannelID: sourceChannelID,
				Provider: model.VideoAssetProviderDXSeedance, UpstreamGroupID: "source-group",
				Name: "reference", Status: model.VideoAssetGroupStatusActive,
			}
			require.NoError(t, model.InsertVideoAssetGroup(group))
			asset := &model.VideoAsset{
				PublicAssetID: "asset-paused-repair", UserID: 7, TokenID: tokenID, GroupID: group.ID,
				ChannelID: sourceChannelID, Provider: group.Provider, AssetType: "Image",
				Status: model.VideoAssetStatusCompleted, SourceURL: "https://cdn.example.com/reference.png",
				UpstreamAssetID: "source-asset", UpstreamAssetURL: "asset://source-asset",
				CreatedAt: time.Date(2026, time.October, 26, 2, 13, 8, 0, time.UTC).Unix(),
			}
			require.NoError(t, model.InsertVideoAssetForActiveGroup(group, asset))
			sourceChannel, err := model.GetChannelById(sourceChannelID, true)
			require.NoError(t, err)
			_, err = registerPrimaryVideoAssetBinding(context.Background(), sourceChannel, newDXSeedanceVideoMaterialAdapter(), asset)
			require.NoError(t, err)

			first := newUnifiedVideoMaterialTestContext(t, tokenID, "default")
			first.Set(common.RequestIdKey, "request-paused-repair")
			first.Request = first.Request.WithContext(firstRequestCtx)
			processing, materialErr := GetUnifiedVideoAssetForUnifiedAPI(first, asset.PublicAssetID, "")
			require.Nil(t, materialErr)
			require.NotNil(t, processing)
			assert.Equal(t, "pending", processing.Asset.Status)
			paused, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
			require.NoError(t, err)
			require.True(t, found)
			assert.Equal(t, model.VideoAssetStatusCompleted, paused.Status, "候选未激活前保留原主绑定")
			assert.Equal(t, sourceChannelID, paused.ChannelID)
			var candidate model.VideoAssetBinding
			require.NoError(t, model.DB.Where("source_asset_id = ? and target_channel_id = ?", asset.PublicAssetID, firstTargetID).First(&candidate).Error)
			assert.Zero(t, candidate.BindingLeaseUntil)
			assert.Equal(t, "asset-new-1", candidate.UpstreamAssetID)
			assert.Equal(t, model.VideoAssetBindingStatusPending, candidate.Status)
			assert.Positive(t, candidate.CreateStartedAt)

			// 原目标仍是最高优先级时续查原候选；禁用后按当前分组选择替代渠道。
			insertUnifiedSeedanceBearerChannel(t, currentDefaultID, server.URL, "default")
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", currentDefaultID).Update("key", "current-upstream-key").Error)
			wantChannelID, wantCreates := firstTargetID, int32(1)
			if targetDisabled {
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", firstTargetID).Update("status", common.ChannelStatusManuallyDisabled).Error)
				wantChannelID, wantCreates = currentDefaultID, 2
			}
			resumed := newUnifiedVideoMaterialTestContext(t, tokenID, "default")
			resumed.Set(common.RequestIdKey, "request-resumed-repair")
			record, materialErr := GetUnifiedVideoAssetForUnifiedAPI(resumed, asset.PublicAssetID, "")
			require.Nil(t, materialErr)
			require.NotNil(t, record)
			assert.Equal(t, asset.PublicAssetID, record.Asset.PublicAssetID)
			assert.Equal(t, asset.CreatedAt, record.Asset.CreatedAt, "重传保持公开素材的原始创建时间")
			assert.Equal(t, wantChannelID, record.Asset.ChannelID)
			assert.Equal(t, model.VideoAssetProviderSeedanceBearer, record.Asset.Provider)
			assert.Equal(t, model.VideoAssetStatusCompleted, record.Asset.Status)
			assert.Equal(t, fmt.Sprintf("asset-new-%d", wantCreates), record.Asset.UpstreamAssetID)
			assert.Equal(t, wantChannelID, resumed.GetInt("channel_id"))
			assert.Empty(t, record.Asset.RepairUpstreamAssetID)
			assert.Equal(t, int64(1), record.Asset.BindingVersion)
			assert.Zero(t, disabledCalls.Load())
			assert.Equal(t, wantCreates, creates.Load())
			binding, found, err := model.GetVideoAssetBinding(asset.PublicAssetID, tokenID, record.Asset.MaterialLibraryKey)
			require.NoError(t, err)
			require.True(t, found)
			assert.Equal(t, wantChannelID, binding.TargetChannelID)
			assert.Equal(t, record.Asset.UpstreamAssetID, binding.UpstreamAssetID)
			assert.Equal(t, model.VideoAssetBindingStatusActive, binding.Status)
			_, materialErr = GetUnifiedVideoAssetForUnifiedAPI(resumed, asset.PublicAssetID, "")
			require.Nil(t, materialErr)
			assert.Equal(t, wantCreates, creates.Load())

			// 日志异步落库，等待真实结果后再释放内存数据库，验证页面可显示用户名。
			require.Eventually(t, func() bool {
				var entries []model.VideoMaterialLog
				// 成功 GetAsset 不新增操作日志；只有改投其它渠道才再记一条重传日志。
				if err := model.LOG_DB.Where("public_asset_id = ?", asset.PublicAssetID).Find(&entries).Error; err != nil || len(entries) != int(wantCreates) {
					return false
				}
				for _, entry := range entries {
					if entry.Username != "repair-user" {
						return false
					}
				}
				return true
			}, time.Second, 10*time.Millisecond)
		})
	}
}

func TestGetUnifiedVideoAssetProtectsRepairLeaseAndUnknownCreate(t *testing.T) {
	for _, expired := range []bool{false, true} {
		t.Run(fmt.Sprintf("expired=%t", expired), func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			var upstreamCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamCalls.Add(1)
				http.Error(w, "repair must not be replayed", http.StatusInternalServerError)
			}))
			t.Cleanup(server.Close)
			insertUnifiedTurboChannel(t, 5111, server.URL, "default", false)
			_, asset := insertUnifiedTurboRepairFixture(t, 5111, 5112, "https://cdn.example.com/reference.png")
			_, claimed, err := model.ClaimVideoAssetRepair(asset.TokenID, asset.PublicAssetID, asset.ChannelID,
				asset.Provider, asset.UpstreamAssetID, asset.BindingVersion, "previous-worker", common.GetTimestamp()+60)
			require.NoError(t, err)
			require.True(t, claimed)
			marked, err := model.MarkVideoAssetRepairCreateStarted(asset.TokenID, asset.PublicAssetID, "previous-worker", asset.BindingVersion)
			require.NoError(t, err)
			require.True(t, marked)
			wantStatus := model.VideoAssetStatusRepairing
			if expired {
				expiredLease, err := model.ExpireVideoAssetRepairLease(asset.TokenID, asset.PublicAssetID, "previous-worker", asset.BindingVersion)
				require.NoError(t, err)
				require.True(t, expiredLease)
				wantStatus = model.VideoAssetStatusRepairUnknown
			}
			record, materialErr := GetUnifiedVideoAssetForUnifiedAPI(newUnifiedVideoMaterialTestContext(t, asset.TokenID, "default"), asset.PublicAssetID, "")
			if expired {
				require.Nil(t, record)
				require.NotNil(t, materialErr)
				assert.Equal(t, "asset_reupload_required", materialErr.Code)
			} else {
				require.Nil(t, materialErr)
				require.NotNil(t, record)
				assert.Equal(t, "pending", record.Asset.Status)
				assert.Empty(t, record.Asset.UpstreamAssetURL)
			}
			stored, found, err := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
			require.NoError(t, err)
			require.True(t, found)
			assert.Equal(t, wantStatus, stored.Status)
			assert.Zero(t, upstreamCalls.Load(), "有效租约和没有候选 ID 的未知创建均不能发起上游请求")
		})
	}
}

// 查询写租约内的候选必须访问真实上游，不能返回旧渠道快照，也不能抢占租约或重复创建。
func TestGetUnifiedVideoAssetReadsLeasedCandidates(t *testing.T) {
	for _, legacy := range []bool{true, false} {
		t.Run(fmt.Sprintf("legacy=%t", legacy), func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			var queries, writes atomic.Int32
			var active atomic.Bool
			var queryFails atomic.Bool
			active.Store(true)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/assets/asset-candidate" {
					writes.Add(1)
					http.Error(w, "unexpected upstream write or old asset query", http.StatusBadRequest)
					return
				}
				queries.Add(1)
				if queryFails.Load() {
					http.Error(w, "upstream timeout", http.StatusGatewayTimeout)
					return
				}
				status := "Processing"
				if active.Load() {
					status = "Active"
				}
				_, _ = fmt.Fprintf(w, `{"id":"asset-candidate","status":%q,"url":"https://cdn.example.com/candidate.png"}`, status)
			}))
			t.Cleanup(server.Close)
			insertUnifiedTurboChannel(t, 5141, server.URL, "default", false)
			_, source := insertUnifiedTurboRepairFixture(t, 5141, 5142, "https://cdn.example.com/original.png")
			channel, err := model.GetChannelById(5141, true)
			require.NoError(t, err)
			library, err := resolveVideoMaterialLibrary(channel, turboVideoMaterialAdapter{})
			require.NoError(t, err)
			attempt := &model.VideoAssetCreationAttempt{PublicAssetID: source.PublicAssetID, SourceVideoAssetID: source.ID,
				TargetTokenID: source.TokenID, ChannelID: channel.Id, Provider: source.Provider, MaterialLibraryID: library.record.ID}
			if legacy {
				_, claimed, err := model.ClaimVideoAssetRepair(source.TokenID, source.PublicAssetID, source.ChannelID,
					source.Provider, source.UpstreamAssetID, source.BindingVersion, "existing-worker", common.GetTimestamp()+60)
				require.NoError(t, err)
				require.True(t, claimed)
				attempt.Operation = model.VideoAssetCreationOperationRepair
				marked, err := model.StartVideoAssetCreationAttempt(attempt, "existing-worker", source.BindingVersion)
				require.NoError(t, err)
				require.True(t, marked)
				saved, err := model.SaveVideoAssetRepairCandidate(source.TokenID, source.PublicAssetID, "existing-worker", source.BindingVersion, "", "asset-candidate", "")
				require.NoError(t, err)
				require.True(t, saved)
			} else {
				candidate := &model.VideoAssetBinding{
					SourceAssetID: source.PublicAssetID, TargetTokenID: source.TokenID, TargetChannelID: channel.Id,
					Provider: source.Provider, MaterialLibraryID: library.record.ID, LibraryKey: library.key,
					Status:            model.VideoAssetBindingStatusCreating,
					BindingLeaseOwner: "existing-worker", BindingLeaseUntil: common.GetTimestamp() + 60,
				}
				require.NoError(t, model.InsertVideoAssetBinding(candidate))
				attempt.Operation, attempt.BindingID = model.VideoAssetCreationOperationTransfer, candidate.ID
				started, err := model.StartVideoAssetCreationAttempt(attempt, "existing-worker", 0)
				require.NoError(t, err)
				require.True(t, started)
				saved, err := model.SaveVideoAssetBindingCandidate(candidate.ID, "existing-worker", "", "asset-candidate", "", "", "", "", 0)
				require.NoError(t, err)
				require.True(t, saved)
			}
			for _, wantActive := range []bool{true, false} {
				active.Store(wantActive)
				record, materialErr := GetUnifiedVideoAssetForUnifiedAPI(newUnifiedVideoMaterialTestContext(t, source.TokenID, "default"), source.PublicAssetID, "")
				require.Nil(t, materialErr)
				require.NotNil(t, record)
				assert.Equal(t, source.PublicAssetID, record.Asset.PublicAssetID)
				assert.Equal(t, "asset-candidate", record.Asset.UpstreamAssetID)
				if wantActive {
					assert.Equal(t, model.VideoAssetStatusCompleted, record.Asset.Status)
					require.NoError(t, model.DB.First(attempt, attempt.ID).Error)
					assert.Equal(t, model.VideoAssetCreationStatusActive, attempt.Status)
					assert.Positive(t, attempt.FirstActiveAt, "首次查询确认激活就应落库，不能等租约过期")
				} else {
					assert.Equal(t, "pending", record.Asset.Status, "第二次查询必须读取上游新状态，不能复用上次 Active")
				}
			}
			assert.EqualValues(t, 2, queries.Load())
			// 实际查询失败必须返回错误，不能把上游故障掩盖为 Processing。
			queryFails.Store(true)
			_, materialErr := GetUnifiedVideoAssetForUnifiedAPI(newUnifiedVideoMaterialTestContext(t, source.TokenID, "default"), source.PublicAssetID, "")
			require.NotNil(t, materialErr)
			// 素材查询保留上游真实状态码，模拟的 504 不能再按旧封装断言为 502。
			assert.Equal(t, http.StatusGatewayTimeout, materialErr.StatusCode)
			queriesBeforeDisable := queries.Load()
			assert.Zero(t, writes.Load())
			// 禁用渠道后仍有旧租约，也不能绕过实时渠道权限继续访问旧上游。
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).Update("status", common.ChannelStatusManuallyDisabled).Error)
			_, materialErr = GetUnifiedVideoAssetForUnifiedAPI(newUnifiedVideoMaterialTestContext(t, source.TokenID, "default"), source.PublicAssetID, "")
			require.NotNil(t, materialErr)
			assert.Equal(t, http.StatusServiceUnavailable, materialErr.StatusCode)
			assert.Equal(t, queriesBeforeDisable, queries.Load())
			stored, found, err := model.GetVideoAssetByTokenAndPublicID(source.TokenID, source.PublicAssetID)
			require.NoError(t, err)
			require.True(t, found)
			assert.Equal(t, "asset-candidate", stored.UpstreamAssetID, "查询确认激活后应条件完成主绑定")
			if legacy {
				assert.Empty(t, stored.RepairLeaseOwner)
			} else {
				binding, found, err := model.GetVideoAssetBinding(source.PublicAssetID, source.TokenID, library.key)
				require.NoError(t, err)
				require.True(t, found)
				assert.Empty(t, binding.BindingLeaseOwner)
			}
		})
	}
}

// 同步窗口到期只释放租约，必须保留候选；后续任务继续确认同一上游素材。
func TestRepairWaitDeadlineRetainsCandidate(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var queries, creates atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-candidate" {
			queries.Add(1)
			_, _ = io.WriteString(w, `{"id":"asset-candidate","status":"Active"}`)
			return
		}
		creates.Add(1)
		http.Error(w, "must not recreate", http.StatusBadRequest)
	}))
	t.Cleanup(server.Close)
	insertUnifiedTurboChannel(t, 5151, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, 5151, 5152, "https://cdn.example.com/original.png")
	prepareExpiredUnifiedTurboRepairCandidate(t, asset, "asset-candidate")
	expected := map[string]string{asset.PublicAssetID: asset.UpstreamAssetID}
	// 使用已经到期的上下文触发同一个退出分支，不通过 sleep 等待生产环境的 30 秒。
	ctx, cancel := context.WithDeadline(context.Background(), time.Unix(1, 0))
	defer cancel()
	_, materialErr := RepairUnifiedVideoAssets(ctx, asset.TokenID, asset.ChannelID, asset.Provider, expected, expected, "deadline-request")
	require.NotNil(t, materialErr)
	assert.Equal(t, "asset_repair_in_progress", materialErr.Code)
	assert.Equal(t, http.StatusTooManyRequests, materialErr.StatusCode)
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "asset-candidate", stored.RepairUpstreamAssetID)
	assert.Zero(t, stored.RepairLeaseUntil)
	assert.Equal(t, model.VideoAssetStatusRepairing, stored.Status)
	repaired, materialErr := RepairUnifiedVideoAssets(context.Background(), asset.TokenID, asset.ChannelID, asset.Provider, expected, expected, "resume-request")
	require.Nil(t, materialErr)
	assert.True(t, repaired)
	assert.EqualValues(t, 1, queries.Load())
	assert.Zero(t, creates.Load())
}

func TestGetUnifiedVideoAssetProcessingTimeout(t *testing.T) {
	for _, test := range []struct {
		name        string
		repairing   bool
		age         time.Duration
		noAssetID   bool
		disabled    bool
		upstream    string
		wantStatus  string
		wantTimeout bool
	}{
		{name: "initial_at_deadline", age: 30 * time.Minute, upstream: "Processing", wantStatus: "failed", wantTimeout: true},
		{name: "initial_recent", age: 5 * time.Minute, upstream: "Processing", wantStatus: "pending"},
		{name: "initial_already_active", age: 31 * time.Minute, upstream: "Active", wantStatus: model.VideoAssetStatusCompleted},
		{name: "initial_without_id", age: 31 * time.Minute, noAssetID: true, wantStatus: "failed", wantTimeout: true},
		{name: "initial_lookup_unavailable", age: 31 * time.Minute, upstream: "Unavailable", wantStatus: "failed", wantTimeout: true},
		{name: "initial_channel_disabled", age: 31 * time.Minute, disabled: true, wantStatus: "failed", wantTimeout: true},
		{name: "repair_at_deadline", repairing: true, age: 30 * time.Minute, upstream: "Processing", wantStatus: model.VideoAssetStatusRepairFailed, wantTimeout: true},
		{name: "repair_already_active", repairing: true, age: 31 * time.Minute, upstream: "Active", wantStatus: model.VideoAssetStatusCompleted},
		{name: "repair_lookup_unavailable", repairing: true, age: 31 * time.Minute, upstream: "Unavailable", wantStatus: model.VideoAssetStatusRepairFailed, wantTimeout: true},
		{name: "repair_target_disabled", repairing: true, age: 31 * time.Minute, disabled: true, wantStatus: model.VideoAssetStatusRepairFailed, wantTimeout: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			require.NoError(t, model.DB.AutoMigrate(&model.VideoMaterialLog{}, &model.User{}))
			sqlDB, err := model.DB.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "timeout-user"}).Error)
			var upstreamCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamCalls.Add(1)
				assert.Equal(t, http.MethodGet, r.Method, "超时检查不能重新创建素材")
				if test.upstream == "Unavailable" {
					http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				id := strings.TrimPrefix(r.URL.Path, "/api/v1/assets/")
				_, _ = fmt.Fprintf(w, `{"id":%q,"status":%q}`, id, test.upstream)
			}))
			t.Cleanup(server.Close)
			insertUnifiedTurboChannel(t, 5121, server.URL, "default", false)
			_, asset := insertUnifiedTurboRepairFixture(t, 5121, 5122, "https://cdn.example.com/reference.png")
			startedAt := common.GetTimestamp() - int64(test.age/time.Second)
			if test.repairing {
				prepareExpiredUnifiedTurboRepairCandidate(t, asset, "asset-new")
				require.NoError(t, model.DB.Model(asset).Updates(map[string]any{
					"created_at": startedAt - 5*24*60*60, "repair_create_started_at": startedAt,
				}).Error)
			} else {
				upstreamAssetID := asset.UpstreamAssetID
				if test.noAssetID {
					upstreamAssetID = ""
				}
				require.NoError(t, model.DB.Model(asset).Updates(map[string]any{
					"status": "pending", "created_at": startedAt, "upstream_asset_id": upstreamAssetID,
				}).Error)
			}
			if test.disabled {
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", asset.ChannelID).Update("status", common.ChannelStatusManuallyDisabled).Error)
			}
			require.NoError(t, model.InsertVideoMaterialLog(context.Background(), &model.VideoMaterialLog{
				RequestID: "original-create", CreatedAt: startedAt, UserID: 7, Username: "timeout-user",
				TokenID: asset.TokenID, PublicAssetID: asset.PublicAssetID, Mode: model.VideoMaterialLogModeUnified,
				Action: "CreateAsset", Method: "POST", Path: "/api/v3/", StatusCode: http.StatusOK,
				Outcome: model.VideoMaterialLogOutcomeSuccess,
			}))

			ctx := newUnifiedVideoMaterialTestContext(t, asset.TokenID, "default")
			ctx.Set(common.RequestIdKey, "request-processing-timeout")
			ctx.Request = ctx.Request.WithContext(context.WithValue(ctx.Request.Context(), common.RequestIdKey, "request-processing-timeout"))
			record, materialErr := GetUnifiedVideoAssetForUnifiedAPI(ctx, asset.PublicAssetID, "")
			require.Nil(t, materialErr)
			require.NotNil(t, record)
			assert.Equal(t, test.wantStatus, record.Asset.Status)
			if test.wantTimeout {
				assert.Equal(t, model.VideoAssetErrorPollTimeout, record.Asset.ErrorCode)
				assert.Contains(t, record.Asset.Error, "30 minutes")
				callsBefore := upstreamCalls.Load()
				_, materialErr = GetUnifiedVideoAssetForUnifiedAPI(ctx, asset.PublicAssetID, "")
				if !test.repairing && !test.noAssetID && !test.disabled {
					if test.upstream == "Unavailable" {
						require.NotNil(t, materialErr)
						assert.Equal(t, http.StatusServiceUnavailable, materialErr.StatusCode, "后续真实查询失败仍按原协议返回")
					} else {
						require.Nil(t, materialErr)
					}
					assert.Greater(t, upstreamCalls.Load(), callsBefore, "已有 ID 的本地超时绑定必须继续查询真实状态")
				} else {
					require.Nil(t, materialErr)
					assert.Equal(t, callsBefore, upstreamCalls.Load(), "无候选或渠道不可用时不能重复创建")
				}
			}
			wantLogCount := 1
			if test.wantTimeout || test.repairing {
				wantLogCount++
			}
			var entries []model.VideoMaterialLog
			require.Eventually(t, func() bool {
				return model.LOG_DB.Where("public_asset_id = ?", asset.PublicAssetID).Order("created_at, request_id").Find(&entries).Error == nil && len(entries) == wantLogCount
			}, time.Second, 10*time.Millisecond)
			original, err := model.GetVideoMaterialLogByRequestID(context.Background(), "original-create")
			require.NoError(t, err)
			assert.Equal(t, model.VideoMaterialLogOutcomeSuccess, original.Outcome, "查询超时不能改写原创建日志")
			if test.wantTimeout {
				var timeoutLogs []model.VideoMaterialLog
				require.NoError(t, model.LOG_DB.Where("action = ?", "AssetPollTimeout").Find(&timeoutLogs).Error)
				require.Len(t, timeoutLogs, 1)
				assert.Equal(t, model.VideoMaterialLogOutcomeFailure, timeoutLogs[0].Outcome)
				assert.Equal(t, model.VideoAssetErrorPollTimeout, timeoutLogs[0].ErrorCode)
				assert.Equal(t, "timeout-user", timeoutLogs[0].Username)
				assert.Equal(t, asset.ChannelID, timeoutLogs[0].ChannelID)
				assert.Equal(t, "request-processing-timeout:poll-timeout:"+asset.PublicAssetID, timeoutLogs[0].RequestID)
			}
		})
	}
}

func TestVideoAssetProcessingTimeoutPreservesConcurrentState(t *testing.T) {
	for _, change := range []string{"completed", "new_binding", "repair_taken_over", "repair_lease_renewed", "duplicate"} {
		t.Run(change, func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			_, asset := insertUnifiedTurboRepairFixture(t, 5131, 5132, "https://cdn.example.com/reference.png")
			if change == "repair_taken_over" || change == "repair_lease_renewed" {
				prepareExpiredUnifiedTurboRepairCandidate(t, asset, "asset-new")
			} else {
				require.NoError(t, model.DB.Model(asset).Update("status", "pending").Error)
			}
			stale, found, err := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
			require.NoError(t, err)
			require.True(t, found)
			switch change {
			case "completed":
				require.NoError(t, model.DB.Model(asset).Update("status", model.VideoAssetStatusCompleted).Error)
			case "new_binding":
				require.NoError(t, model.DB.Model(asset).Update("binding_version", asset.BindingVersion+1).Error)
			case "repair_taken_over":
				require.NoError(t, model.DB.Model(asset).Update("repair_lease_owner", "next-worker").Error)
			case "repair_lease_renewed":
				require.NoError(t, model.DB.Model(asset).Update("repair_lease_until", common.GetTimestamp()+60).Error)
			case "duplicate":
				updated, err := model.FailVideoAssetProcessingTimeout(stale, "processing timed out")
				require.NoError(t, err)
				require.True(t, updated)
			}
			updated, err := model.FailVideoAssetProcessingTimeout(stale, "processing timed out")
			require.NoError(t, err)
			assert.False(t, updated, "旧快照不能覆盖新状态，也不能重复取得超时日志的写入资格")
		})
	}
}

func TestGetUnifiedVideoAssetDoesNotRepairUnconfirmedOrUnownedAssets(t *testing.T) {
	for _, test := range []struct {
		name          string
		statusCode    int
		requestToken  int
		publicAssetID string
		wantQueries   int32
	}{
		{name: "server_error", statusCode: http.StatusInternalServerError, requestToken: 2693, publicAssetID: "asset-public", wantQueries: 1},
		{name: "forbidden", statusCode: http.StatusForbidden, requestToken: 2693, publicAssetID: "asset-public", wantQueries: 1},
		{name: "other_token", statusCode: http.StatusNotFound, requestToken: 2694, publicAssetID: "asset-public"},
		{name: "no_local_asset", statusCode: http.StatusNotFound, requestToken: 2693, publicAssetID: "asset-official"},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			var queries, writes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					queries.Add(1)
				} else {
					writes.Add(1)
				}
				http.Error(w, "asset query failed", test.statusCode)
			}))
			t.Cleanup(server.Close)
			insertUnifiedTurboChannel(t, 2691, server.URL, "default", false)
			_, asset := insertUnifiedTurboRepairFixture(t, 2691, 2693, "https://cdn.example.com/reference.png")
			ctx := newUnifiedVideoMaterialTestContext(t, test.requestToken, "default")
			record, materialErr := GetUnifiedVideoAssetForUnifiedAPI(ctx, test.publicAssetID, "")
			require.Nil(t, record)
			require.NotNil(t, materialErr)
			// 已收到上游响应时保留原状态码，权限校验与禁止盲目重传的约束仍保持不变。
			assert.Equal(t, test.statusCode, materialErr.StatusCode)
			assert.Equal(t, test.wantQueries, queries.Load())
			assert.Zero(t, writes.Load(), "未确认失效或没有本地归属的素材不能自动创建")
			stored, found, err := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
			require.NoError(t, err)
			require.True(t, found)
			assert.Equal(t, asset.UpstreamAssetID, stored.UpstreamAssetID)
			assert.Zero(t, stored.BindingVersion)
		})
	}
}

func TestRepairUnifiedVideoAssetsMovesAllMismatchedBindingsToTargetChannel(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		targetChannelID = 191
		sourceChannelID = 192
		tokenID         = 1901
	)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			if strings.HasPrefix(r.URL.Path, "/api/v1/assets/asset-new-") {
				assetID := strings.TrimPrefix(r.URL.Path, "/api/v1/assets/")
				_, _ = w.Write([]byte(fmt.Sprintf(`{"id":%q,"status":"Active"}`, assetID)))
				return
			}
			http.NotFound(w, r)
		case http.MethodPost:
			call := createCalls.Add(1)
			_, _ = w.Write([]byte(fmt.Sprintf(`{"id":"asset-new-%d","status":"Active"}`, call)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, targetChannelID, server.URL, "default", false)

	assets := []*model.VideoAsset{
		{
			PublicAssetID: "asset-public-a", UserID: 7, TokenID: tokenID, ChannelID: sourceChannelID,
			Provider: model.VideoAssetProviderVVDance, AssetType: "Image", Status: model.VideoAssetStatusCompleted,
			DisplayName: "reference-a", SourceURL: "https://cdn.example.com/a.png",
			UpstreamAssetID: "asset-old-a", UpstreamAssetURL: "asset://asset-old-a",
		},
		{
			PublicAssetID: "asset-public-b", UserID: 7, TokenID: tokenID, ChannelID: sourceChannelID,
			Provider: model.VideoAssetProviderVVDance, AssetType: "Image", Status: model.VideoAssetStatusCompleted,
			DisplayName: "reference-b", SourceURL: "https://cdn.example.com/b.png",
			UpstreamAssetID: "asset-old-b", UpstreamAssetURL: "asset://asset-old-b",
		},
	}
	for _, asset := range assets {
		require.NoError(t, model.InsertVideoAsset(asset))
	}
	expected := map[string]string{
		"asset-public-a": "asset-old-a",
		"asset-public-b": "asset-old-b",
	}

	repaired, repairErr := RepairUnifiedVideoAssets(
		context.Background(), tokenID, targetChannelID, model.VideoAssetProviderTurboVideo, expected,
		map[string]string{"asset-public-a": "asset-old-a"}, "request-cross-provider-repair",
	)

	require.Nil(t, repairErr)
	require.True(t, repaired)
	require.Equal(t, int32(2), createCalls.Load(), "一个已确认失效素材应带动当前请求内其它跨渠道绑定一次修复")
	for _, publicAssetID := range []string{"asset-public-a", "asset-public-b"} {
		stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, publicAssetID)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, targetChannelID, stored.ChannelID)
		require.Equal(t, model.VideoAssetProviderTurboVideo, stored.Provider)
		require.Equal(t, int64(1), stored.BindingVersion)
	}
}

func TestRepairUnifiedVideoAssetsWaitsForVVDanceRecordToBecomeActive(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		targetChannelID = 193
		sourceChannelID = 194
		tokenID         = 1902
	)
	var createCalls atomic.Int32
	var getCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"group-new"}}`))
		case "CreateAsset":
			createCalls.Add(1)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"asset-new"}}`))
		case "GetAsset":
			getCalls.Add(1)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"asset-new","GroupId":"group-new","Status":"Active","URL":"https://ark-media.example.com/reference.png"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, targetChannelID, server.URL, "default", 1)
	asset := &model.VideoAsset{
		PublicAssetID: "asset-public", UserID: 7, TokenID: tokenID, ChannelID: sourceChannelID,
		Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image", Status: model.VideoAssetStatusCompleted,
		DisplayName: "reference", SourceURL: "https://cdn.example.com/reference.png",
		UpstreamAssetID: "asset-old", UpstreamAssetURL: "asset://asset-old",
	}
	require.NoError(t, model.InsertVideoAsset(asset))

	repaired, repairErr := RepairUnifiedVideoAssets(
		context.Background(), tokenID, targetChannelID, model.VideoAssetProviderVVDance,
		map[string]string{asset.PublicAssetID: asset.UpstreamAssetID},
		map[string]string{asset.PublicAssetID: asset.UpstreamAssetID},
		"request-vvdance-pending-repair",
	)

	require.Nil(t, repairErr)
	require.True(t, repaired)
	require.Equal(t, int32(1), createCalls.Load())
	require.Equal(t, int32(1), getCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, targetChannelID, stored.ChannelID)
	require.Equal(t, model.VideoAssetProviderVVDance, stored.Provider)
	require.Equal(t, "group-new", stored.UpstreamRecordID)
	require.Equal(t, "asset-new", stored.UpstreamAssetID)
	require.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
}

func TestRepairUnifiedVideoAssetsSwitchesExpiredKnownCandidateToCurrentTarget(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		targetChannelID   = 195
		previousChannelID = 196
		sourceChannelID   = 197
		tokenID           = 1903
	)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-current-target" {
			_, _ = w.Write([]byte(`{"id":"asset-current-target","status":"Active"}`))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/assets" {
			http.NotFound(w, r)
			return
		}
		createCalls.Add(1)
		_, _ = w.Write([]byte(`{"id":"asset-current-target","status":"Active"}`))
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, targetChannelID, server.URL, "default", false)
	asset := &model.VideoAsset{
		PublicAssetID: "asset-public", UserID: 7, TokenID: tokenID, ChannelID: sourceChannelID,
		Provider: model.VideoAssetProviderVVDance, AssetType: "Image", Status: model.VideoAssetStatusCompleted,
		DisplayName: "reference", SourceURL: "https://cdn.example.com/reference.png",
		UpstreamAssetID: "asset-old", UpstreamAssetURL: "asset://asset-old",
	}
	require.NoError(t, model.InsertVideoAsset(asset))
	claimedAsset, claimed, err := model.ClaimVideoAssetRepairToChannel(
		tokenID, asset.PublicAssetID, sourceChannelID, asset.Provider, asset.UpstreamAssetID,
		asset.BindingVersion, previousChannelID, model.VideoAssetProviderTurboVideo,
		"previous-worker", time.Now().Unix()+60,
	)
	require.NoError(t, err)
	require.True(t, claimed)
	marked, err := model.MarkVideoAssetRepairCreateStarted(tokenID, asset.PublicAssetID, "previous-worker", claimedAsset.BindingVersion)
	require.NoError(t, err)
	require.True(t, marked)
	saved, err := model.SaveVideoAssetRepairCandidate(
		tokenID, asset.PublicAssetID, "previous-worker", claimedAsset.BindingVersion,
		"record-previous", "asset-previous-target", "asset://asset-previous-target",
	)
	require.NoError(t, err)
	require.True(t, saved)
	expired, err := model.ExpireVideoAssetRepairLease(tokenID, asset.PublicAssetID, "previous-worker", claimedAsset.BindingVersion)
	require.NoError(t, err)
	require.True(t, expired)

	repaired, repairErr := RepairUnifiedVideoAssets(
		context.Background(), tokenID, targetChannelID, model.VideoAssetProviderTurboVideo,
		map[string]string{asset.PublicAssetID: asset.UpstreamAssetID},
		map[string]string{asset.PublicAssetID: asset.UpstreamAssetID},
		"request-route-changed-repair",
	)

	require.Nil(t, repairErr)
	require.True(t, repaired)
	require.Equal(t, int32(1), createCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, targetChannelID, stored.ChannelID)
	require.Equal(t, "asset-current-target", stored.UpstreamAssetID)
	require.Equal(t, int64(1), stored.BindingVersion)
}

func TestRepairUnifiedTurboVideoAssetFallsBackWhenUpstreamGroupWasRemoved(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 96
		tokenID   = 906
	)
	var createCalls atomic.Int32
	var groupCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-old":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			call := createCalls.Add(1)
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			if call == 1 {
				require.Contains(t, string(body), `"group_id":"upstream-group"`)
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"group not owned: ownership: not found"}`))
				return
			}
			require.Contains(t, string(body), `"group_id":"upstream-group-rebuilt"`)
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Active"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-new":
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Active"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/groups":
			groupCalls.Add(1)
			_, _ = w.Write([]byte(`{"id":"upstream-group-rebuilt"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-missing-group")

	require.Nil(t, repairErr)
	require.True(t, repaired)
	require.Equal(t, int32(2), createCalls.Load())
	require.Equal(t, int32(1), groupCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "asset-new", stored.UpstreamAssetID)
	require.Equal(t, int64(1), stored.BindingVersion)
	storedGroup, found, err := model.GetVideoAssetGroupByTokenAndPublicID(tokenID, "group-repair")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "upstream-group-rebuilt", storedGroup.UpstreamGroupID)
}

func TestRepairUnifiedTurboVideoAssetRetriesLegacyGroupFailureOnce(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 99
		tokenID   = 909
	)
	var createCalls atomic.Int32
	var groupCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-old":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			call := createCalls.Add(1)
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			if call == 1 {
				require.Contains(t, string(body), `"group_id":"upstream-group"`)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"group_id and url are required"}`))
				return
			}
			require.Contains(t, string(body), `"group_id":"upstream-group-rebuilt"`)
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Active"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-new":
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Active"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/groups":
			groupCalls.Add(1)
			_, _ = w.Write([]byte(`{"id":"upstream-group-rebuilt"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")
	require.NoError(t, model.DB.Model(&model.VideoAsset{}).Where("id = ?", asset.ID).Updates(map[string]any{
		"status": model.VideoAssetStatusRepairFailed,
		"error":  legacyTurboGroupRepairFailure,
	}).Error)

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-legacy-group-failure")

	require.Nil(t, repairErr)
	require.True(t, repaired)
	require.Equal(t, int32(2), createCalls.Load())
	require.Equal(t, int32(1), groupCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
	require.Equal(t, "asset-new", stored.UpstreamAssetID)
	require.Equal(t, int64(1), stored.BindingVersion)
}

func TestRepairUnifiedTurboVideoAssetDoesNotRepeatFailedLegacyRetry(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 100
		tokenID   = 910
	)
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-old":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"InvalidParameter.DownloadFailed"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")
	require.NoError(t, model.DB.Model(&model.VideoAsset{}).Where("id = ?", asset.ID).Updates(map[string]any{
		"status": model.VideoAssetStatusRepairFailed,
		"error":  legacyTurboGroupRepairFailure,
	}).Error)
	expected := map[string]string{asset.PublicAssetID: asset.UpstreamAssetID}

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, expected, "request-legacy-retry-failed-1")
	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_reupload_required", repairErr.Code)
	firstCallCount := upstreamCalls.Load()
	require.Equal(t, int32(4), firstCallCount, "三次只读确认后只重传一次")

	repaired, repairErr = RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, expected, "request-legacy-retry-failed-2")
	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_reupload_required", repairErr.Code)
	require.Equal(t, firstCallCount, upstreamCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusRepairFailed, stored.Status)
	require.Equal(t, legacyTurboGroupRepairRetryFailure, stored.Error)
}

func TestRepairUnifiedTurboVideoAssetSupportsTokenMappedLegacyAsset(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 98
		tokenID   = 908
	)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-legacy-old":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			createCalls.Add(1)
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.NotContains(t, string(body), "group_id")
			_, _ = w.Write([]byte(`{"id":"asset-legacy-new","status":"Active"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-legacy-new":
			_, _ = w.Write([]byte(`{"id":"asset-legacy-new","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	asset := &model.VideoAsset{
		PublicAssetID:    "asset-legacy-public",
		UserID:           7,
		TokenID:          tokenID,
		ChannelID:        channelID,
		Provider:         model.VideoAssetProviderTurboVideo,
		AssetType:        "Image",
		Status:           model.VideoAssetStatusCompleted,
		DisplayName:      "legacy-reference",
		SourceURL:        "https://cdn.example.com/legacy-reference.png",
		UpstreamAssetID:  "asset-legacy-old",
		UpstreamAssetURL: "asset://asset-legacy-old",
	}
	require.NoError(t, model.InsertVideoAsset(asset))

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-legacy-asset")

	require.Nil(t, repairErr)
	require.True(t, repaired)
	require.Equal(t, int32(1), createCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "asset-legacy-new", stored.UpstreamAssetID)
	require.Equal(t, int64(1), stored.BindingVersion)
}

func TestRepairUnifiedTurboVideoAssetUsesTaskFailureWhenLookupStillActive(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 95
		tokenID   = 905
	)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-old":
			_, _ = w.Write([]byte(`{"id":"asset-old","status":"Active"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			createCalls.Add(1)
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Active"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-new":
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-stale-active")

	require.Nil(t, repairErr)
	require.True(t, repaired)
	require.Equal(t, int32(1), createCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "asset-new", stored.UpstreamAssetID)
	require.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
}

func TestRepairUnifiedTurboVideoAssetLookupServerErrorDoesNotCreate(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 96
		tokenID   = 906
	)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			createCalls.Add(1)
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-check-unknown")

	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_repair_check_failed", repairErr.Code)
	require.Zero(t, createCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
}

func TestRepairUnifiedTurboVideoAssetFailedCandidateReleasesLease(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 97
		tokenID   = 907
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-old":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Failed"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-new":
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Failed"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-candidate-failed")

	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_reupload_required", repairErr.Code)
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusRepairFailed, stored.Status)
	require.Empty(t, stored.RepairLeaseOwner)
	require.Zero(t, stored.RepairLeaseUntil)
	require.Empty(t, stored.RepairUpstreamAssetID)
}

func TestRepairUnifiedTurboVideoAssetCandidateLookupFailureReleasesLease(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 99
		tokenID   = 909
	)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			createCalls.Add(1)
		}
		http.Error(w, "temporary upstream error", http.StatusInternalServerError)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")
	prepareExpiredUnifiedTurboRepairCandidate(t, asset, "asset-new")

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-candidate-lookup-failed")

	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_repair_in_progress", repairErr.Code)
	require.Zero(t, createCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusRepairing, stored.Status)
	require.Zero(t, stored.RepairLeaseUntil)
	require.Equal(t, "asset-new", stored.RepairUpstreamAssetID)
}

func TestRepairUnifiedTurboVideoAssetMissingCandidateDoesNotCreateAgain(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 100
		tokenID   = 910
	)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			createCalls.Add(1)
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")
	prepareExpiredUnifiedTurboRepairCandidate(t, asset, "asset-new")

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-candidate-missing")

	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_reupload_required", repairErr.Code)
	require.Zero(t, createCalls.Load(), "已经明确失效的候选素材不能再次触发 CreateAsset")
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusRepairFailed, stored.Status)
	require.Empty(t, stored.RepairLeaseOwner)
	require.Zero(t, stored.RepairLeaseUntil)
	require.Empty(t, stored.RepairUpstreamAssetID)

	repaired, repairErr = RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-candidate-missing-again")
	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_reupload_required", repairErr.Code)
	require.Zero(t, createCalls.Load(), "恢复候选明确失效后，后续请求也不能再次触发 CreateAsset")
}

func TestRepairUnifiedTurboVideoAssetWithoutSourceURLDoesNotCreate(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 92
		tokenID   = 902
	)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets" {
			createCalls.Add(1)
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "")

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-no-source")

	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_reupload_required", repairErr.Code)
	require.Zero(t, createCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusRepairFailed, stored.Status)
	require.Empty(t, stored.RepairLeaseOwner)

	repaired, repairErr = RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-no-source-again")
	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_reupload_required", repairErr.Code)
	require.Zero(t, createCalls.Load(), "源地址不可用后，后续请求不能再次触发 CreateAsset")
}

func TestRepairUnifiedTurboVideoAssetUnknownCreateResultIsNotRetried(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 93
		tokenID   = 903
	)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets" {
			createCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"code":"InternalError"}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")
	expected := map[string]string{asset.PublicAssetID: asset.UpstreamAssetID}

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, expected, "request-repair-unknown-1")
	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_repair_result_unknown", repairErr.Code)
	require.Equal(t, int32(1), createCalls.Load())

	repaired, repairErr = RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, expected, "request-repair-unknown-2")
	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_reupload_required", repairErr.Code)
	require.Equal(t, int32(1), createCalls.Load(), "结果未知后不能再次提交 CreateAsset")

	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusRepairUnknown, stored.Status)
}

func TestConcurrentRepairUnifiedTurboVideoAssetCreatesOnce(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 94
		tokenID   = 904
	)
	var createCalls atomic.Int32
	createStarted := make(chan struct{})
	releaseCreate := make(chan struct{})
	var releaseCreateOnce sync.Once
	t.Cleanup(func() { releaseCreateOnce.Do(func() { close(releaseCreate) }) })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-old":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			if createCalls.Add(1) == 1 {
				close(createStarted)
				<-releaseCreate
			}
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Active"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-new":
			// 创建响应不能替代详情确认，模拟上游必须能够查询刚创建的素材。
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")
	expected := map[string]string{asset.PublicAssetID: asset.UpstreamAssetID}

	type repairResult struct {
		repaired bool
		err      *UnifiedVideoMaterialError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	results := make(chan repairResult, 2)
	go func() {
		repaired, repairErr := RepairUnifiedTurboVideoAssets(ctx, tokenID, channelID, expected, "request-concurrent-1")
		results <- repairResult{repaired: repaired, err: repairErr}
	}()
	select {
	case <-createStarted:
	case <-ctx.Done():
		t.Fatal("first repair did not reach CreateAsset")
	}
	secondStarted := make(chan struct{})
	go func() {
		close(secondStarted)
		repaired, repairErr := RepairUnifiedTurboVideoAssets(ctx, tokenID, channelID, expected, "request-concurrent-2")
		results <- repairResult{repaired: repaired, err: repairErr}
	}()
	<-secondStarted
	releaseCreateOnce.Do(func() { close(releaseCreate) })

	for range 2 {
		result := <-results
		require.Nil(t, result.err)
		require.True(t, result.repaired)
	}
	require.Equal(t, int32(1), createCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "asset-new", stored.UpstreamAssetID)
	require.Equal(t, int64(1), stored.BindingVersion)
}

func TestReuploadUnifiedVideoAssetToSeedanceBearerChannelPromotesAfterActive(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		targetChannelID = 2451
		sourceChannelID = 2452
		tokenID         = 2453
	)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{"Id":"seedance-target-group"}}`)
		case "CreateAsset":
			_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{"Id":"seedance-target-asset"}}`)
		case "GetAsset":
			_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{"Id":"seedance-target-asset","GroupId":"seedance-target-group","Status":"Active","URL":"https://assets.example.com/seedance-target.png"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useSeedanceBearerMaterialTestClient(t, server)
	insertUnifiedSeedanceBearerChannel(t, targetChannelID, server.URL, "default")
	insertUnifiedSeedanceBearerChannel(t, sourceChannelID, "https://old-seedance.example.com", "default")
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", sourceChannelID).Update("status", common.ChannelStatusManuallyDisabled).Error)
	group := &model.VideoAssetGroup{
		PublicGroupID: "group-seedance-migration", UserID: 7, TokenID: tokenID, ChannelID: sourceChannelID,
		Provider: model.VideoAssetProviderSeedanceBearer, UpstreamGroupID: "seedance-old-group",
		Name: "seedance-migration", Status: model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	asset := &model.VideoAsset{
		PublicAssetID: "asset-seedance-public", UserID: 7, TokenID: tokenID, GroupID: group.ID,
		Model: "doubao-seedance-2-0", ChannelID: sourceChannelID, Provider: model.VideoAssetProviderSeedanceBearer,
		AssetType: "Image", Status: model.VideoAssetStatusCompleted, DisplayName: "reference",
		SourceURL: "https://cdn.example.com/seedance-reference.png", UpstreamAssetID: "seedance-old-asset",
		UpstreamAssetURL: "asset://seedance-old-asset",
	}
	require.NoError(t, model.InsertVideoAssetForActiveGroup(group, asset))
	ctx := newUnifiedVideoMaterialTestContext(t, tokenID, "default")

	bindings, materialErr := ReuploadUnifiedVideoAssetsForTask(
		context.Background(), ctx.GetInt("id"), tokenID, targetChannelID, []*model.VideoAsset{asset}, "request-seedance-migration",
	)

	require.Nil(t, materialErr)
	require.Equal(t, "asset://seedance-target-asset", bindings[asset.PublicAssetID])
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, asset.PublicAssetID, stored.PublicAssetID)
	require.Equal(t, targetChannelID, stored.ChannelID)
	require.Equal(t, model.VideoAssetProviderSeedanceBearer, stored.Provider)
	require.Equal(t, "seedance-target-asset", stored.UpstreamAssetID)
	require.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
	storedGroup, found, err := model.GetVideoAssetGroupByTokenAndPublicID(tokenID, group.PublicGroupID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, sourceChannelID, storedGroup.ChannelID)
	require.Equal(t, "seedance-old-group", storedGroup.UpstreamGroupID)
	var targetAssetBinding model.VideoAssetBinding
	require.NoError(t, model.DB.Where("source_asset_id = ? and target_channel_id = ?", asset.PublicAssetID, targetChannelID).First(&targetAssetBinding).Error)
	require.Equal(t, "seedance-target-asset", targetAssetBinding.UpstreamAssetID)
	var targetGroupBinding model.VideoAssetGroupMaterialBinding
	require.NoError(t, model.DB.Where("group_id = ? and channel_id = ?", group.ID, targetChannelID).First(&targetGroupBinding).Error)
	require.Equal(t, "seedance-target-group", targetGroupBinding.UpstreamGroupID)
}

func TestReuploadUnifiedVideoAssetAcrossSeedanceProvidersToDX(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		sourceChannelID = 2461
		targetChannelID = 2462
		tokenID         = 2463
	)
	var createAssetCalls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/seedance", r.URL.Path)
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{"Id":"dx-group"}}`)
		case "CreateAsset":
			createAssetCalls.Add(1)
			_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{"Id":"dx-asset"}}`)
		case "GetAsset":
			_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{"Id":"dx-asset","GroupId":"dx-group","Status":"Active","URL":"https://assets.example.com/dx.png"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useSeedanceBearerMaterialTestClient(t, server)
	insertUnifiedSeedanceBearerChannel(t, sourceChannelID, "https://old-seedance.example.com", "default")
	insertUnifiedSeedanceBearerChannel(t, targetChannelID, server.URL, "default")
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", targetChannelID).Update("type", constant.ChannelTypeDXSeedance).Error)

	group := &model.VideoAssetGroup{
		PublicGroupID: "group-dx-transfer", UserID: 7, TokenID: tokenID, ChannelID: sourceChannelID,
		Provider: model.VideoAssetProviderSeedanceBearer, UpstreamGroupID: "source-group",
		Name: "source-group", Status: model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	asset := &model.VideoAsset{
		PublicAssetID: "asset-dx-transfer", UserID: 7, TokenID: tokenID, GroupID: group.ID,
		ChannelID: sourceChannelID, Provider: model.VideoAssetProviderSeedanceBearer,
		AssetType: "Image", Status: model.VideoAssetStatusCompleted, DisplayName: "reference",
		SourceURL: "https://source.example.com/reference.png", UpstreamAssetID: "source-asset",
		UpstreamAssetURL: "asset://source-asset",
	}
	require.NoError(t, model.InsertVideoAssetForActiveGroup(group, asset))

	for range 2 {
		bindings, materialErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, tokenID, targetChannelID, []*model.VideoAsset{asset}, "request-dx-transfer")
		require.Nil(t, materialErr)
		require.Equal(t, "asset://dx-asset", bindings[asset.PublicAssetID])
	}
	require.EqualValues(t, 1, createAssetCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, targetChannelID, stored.ChannelID)
	require.Equal(t, model.VideoAssetProviderDXSeedance, stored.Provider)
	require.Equal(t, "dx-asset", stored.UpstreamAssetID)
	var targetBinding model.VideoAssetBinding
	require.NoError(t, model.DB.Where("source_asset_id = ? and target_channel_id = ?", asset.PublicAssetID, targetChannelID).First(&targetBinding).Error)
	require.Equal(t, model.VideoAssetProviderDXSeedance, targetBinding.Provider)
	require.Equal(t, "dx-asset", targetBinding.UpstreamAssetID)
}

// TestGetUnifiedVideoAssetReusesChannelHistory 覆盖 A→B→C→A→B，任务和详情共用目标记录。
func TestGetUnifiedVideoAssetReusesChannelHistory(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var creates, queries [3]atomic.Int32
	for i := range 3 {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets" {
				creates[i].Add(1)
				_, _ = fmt.Fprintf(w, `{"id":"asset-channel-%d","status":"Active"}`, i)
				return
			}
			if r.Method == http.MethodGet && r.URL.Path == fmt.Sprintf("/api/v1/assets/asset-channel-%d", i) {
				queries[i].Add(1)
				_, _ = fmt.Fprintf(w, `{"id":"asset-channel-%d","status":"Active"}`, i)
				return
			}
			assert.Fail(t, "渠道只能接收自己的上游素材 ID", r.URL.Path)
			http.NotFound(w, r)
		}))
		t.Cleanup(server.Close)
		insertUnifiedTurboChannel(t, 6101+i, server.URL, "default", false)
	}
	source := &model.VideoAsset{
		PublicAssetID: "asset-routing-history", UserID: 7, TokenID: 6104, ChannelID: 6101,
		Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image", Status: model.VideoAssetStatusCompleted,
		UpstreamAssetID: "asset-channel-0", UpstreamAssetURL: "asset://asset-channel-0", SourceURL: "https://cdn.example.com/reference.png",
	}
	require.NoError(t, model.InsertVideoAsset(source))
	// 先由任务上传 B，随后 GetAsset 应直接查 B，不再请求 A 或创建第二份 B。
	replacements, transferErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), source.UserID, source.TokenID, 6102, []*model.VideoAsset{source}, "request-route-task")
	require.Nil(t, transferErr)
	assert.Equal(t, "asset://asset-channel-1", replacements[source.PublicAssetID])
	for _, target := range []int{1, 2, 0, 1} {
		require.NoError(t, model.DB.Model(&model.Channel{}).Where("id IN ?", []int{6101, 6102, 6103}).Update("priority", 99).Error)
		require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 6101+target).Update("priority", 100).Error)
		before := [3]int32{queries[0].Load(), queries[1].Load(), queries[2].Load()}
		record, materialErr := GetUnifiedVideoAssetForUnifiedAPI(newUnifiedVideoMaterialTestContext(t, source.TokenID, "default"), source.PublicAssetID, "")
		require.Nil(t, materialErr)
		require.NotNil(t, record)
		assert.Equal(t, 6101+target, record.Asset.ChannelID)
		assert.Equal(t, fmt.Sprintf("asset-channel-%d", target), record.Asset.UpstreamAssetID)
		assert.Equal(t, source.CreatedAt, record.Asset.CreatedAt)
		for i := range 3 {
			if i != target {
				assert.Equal(t, before[i], queries[i].Load(), "不得查询非目标渠道")
			}
		}
		var primary model.VideoAsset
		require.NoError(t, model.DB.First(&primary, source.ID).Error)
		assert.Equal(t, record.Asset.ChannelID, primary.ChannelID)
		assert.Equal(t, record.Asset.UpstreamAssetID, primary.UpstreamAssetID)
	}
	var bindings []model.VideoAssetBinding
	require.NoError(t, model.DB.Where("source_asset_id = ?", source.PublicAssetID).Order("target_channel_id").Find(&bindings).Error)
	require.Len(t, bindings, 3)
	for i := range 3 {
		assert.Equal(t, fmt.Sprintf("asset-channel-%d", i), bindings[i].UpstreamAssetID)
		assert.Equal(t, i == 1, bindings[i].IsPrimary)
	}
	assert.Zero(t, creates[0].Load(), "切回 A 复用初始上传")
	assert.EqualValues(t, 1, creates[1].Load())
	assert.EqualValues(t, 1, creates[2].Load())
	var attempts []model.VideoAssetCreationAttempt
	require.NoError(t, model.DB.Where("public_asset_id = ?", source.PublicAssetID).Order("channel_id").Find(&attempts).Error)
	require.Len(t, attempts, 2)
	for _, attempt := range attempts {
		assert.Positive(t, attempt.BindingID)
		assert.Equal(t, model.VideoAssetCreationStatusActive, attempt.Status)
		assert.GreaterOrEqual(t, attempt.FirstActiveAt, attempt.CreateStartedAt)
	}
}

// TestGetUnifiedVideoAssetBindingTimeoutCanRecover 本地超时保留审计和候选，后续真实查询仍可恢复。
func TestGetUnifiedVideoAssetBindingTimeoutCanRecover(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoMaterialLog{}, &model.User{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "binding-timeout-user"}).Error)
	var queries atomic.Int32
	var active atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method, "超时不能再次创建")
		assert.Equal(t, "/api/v1/assets/pending-b", r.URL.Path)
		queries.Add(1)
		status := "Processing"
		if active.Load() {
			status = "Active"
		}
		_, _ = fmt.Fprintf(w, `{"id":"pending-b","status":%q}`, status)
	}))
	t.Cleanup(server.Close)
	insertUnifiedTurboChannel(t, 6201, server.URL, "default", false)
	insertUnifiedTurboChannel(t, 6202, server.URL, "default", false)
	_, source := insertUnifiedTurboRepairFixture(t, 6201, 6203, "https://cdn.example.com/reference.png")
	require.NoError(t, preservePrimaryVideoAssetBinding(context.Background(), source))
	channel, err := model.GetChannelById(6202, true)
	require.NoError(t, err)
	library, err := resolveVideoMaterialLibrary(channel, turboVideoMaterialAdapter{})
	require.NoError(t, err)
	binding := &model.VideoAssetBinding{SourceAssetID: source.PublicAssetID, TargetTokenID: source.TokenID, TargetChannelID: channel.Id,
		Provider: source.Provider, LibraryKey: library.key, MaterialLibraryID: library.record.ID}
	require.NoError(t, model.InsertVideoAssetBinding(binding))
	claimed, ok, err := model.ClaimVideoAssetBinding(binding.ID, channel.Id, source.Provider, "first-request", common.GetTimestamp()+60, binding.BindingVersion)
	require.NoError(t, err)
	require.True(t, ok)
	attempt := &model.VideoAssetCreationAttempt{PublicAssetID: source.PublicAssetID, SourceVideoAssetID: source.ID, BindingID: binding.ID,
		TargetTokenID: source.TokenID, MaterialLibraryID: library.record.ID, ChannelID: channel.Id, Provider: source.Provider, Operation: model.VideoAssetCreationOperationTransfer}
	ok, err = model.StartVideoAssetCreationAttempt(attempt, "first-request", 0)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = model.SaveVideoAssetBindingCandidate(binding.ID, "first-request", "", "pending-b", "asset://pending-b", "", "", "", 0)
	require.NoError(t, err)
	require.True(t, ok)
	_, err = model.ReleaseVideoAssetBindingLease(binding.ID, "first-request")
	require.NoError(t, err)
	startedAt := common.GetTimestamp() - 31*60
	require.NoError(t, model.DB.Model(binding).Update("create_started_at", startedAt).Error)
	claimed, ok, err = model.ClaimVideoAssetBinding(binding.ID, channel.Id, source.Provider, "resumed-request", common.GetTimestamp()+60, claimed.BindingVersion)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, startedAt, claimed.CreateStartedAt, "租约续查必须保留本轮累计时间")
	_, err = model.ReleaseVideoAssetBindingLease(binding.ID, "resumed-request")
	require.NoError(t, err)
	for i := range 2 {
		ctx := newUnifiedVideoMaterialTestContext(t, source.TokenID, "default")
		ctx.Set(common.RequestIdKey, "request-binding-timeout")
		record, materialErr := GetUnifiedVideoAssetForUnifiedAPI(ctx, source.PublicAssetID, "")
		require.Nil(t, materialErr)
		require.NotNil(t, record)
		if i == 0 {
			assert.Equal(t, model.VideoAssetBindingStatusFailed, record.Asset.Status)
			assert.Equal(t, model.VideoAssetErrorPollTimeout, record.Asset.ErrorCode)
		} else {
			assert.Equal(t, model.VideoAssetBindingStatusPending, record.Asset.Status)
			assert.Empty(t, record.Asset.ErrorCode)
		}
	}
	assert.EqualValues(t, 2, queries.Load(), "累计超时不能永久拦截已有 ID 的查询")
	var primary model.VideoAsset
	require.NoError(t, model.DB.First(&primary, source.ID).Error)
	assert.Equal(t, 6201, primary.ChannelID, "B 失败不能替换 A 主绑定")
	assert.Equal(t, model.VideoAssetStatusCompleted, primary.Status)
	active.Store(true)
	record, materialErr := GetUnifiedVideoAssetForUnifiedAPI(newUnifiedVideoMaterialTestContext(t, source.TokenID, "default"), source.PublicAssetID, "")
	require.Nil(t, materialErr)
	require.NotNil(t, record)
	assert.Equal(t, model.VideoAssetStatusCompleted, record.Asset.Status)
	assert.Equal(t, "pending-b", record.Asset.UpstreamAssetID)
	assert.Empty(t, record.Asset.ErrorCode)
	require.NoError(t, model.DB.First(&primary, source.ID).Error)
	assert.Equal(t, channel.Id, primary.ChannelID, "真实 Active 后才能切换主绑定")
	stored, found, err := model.GetVideoAssetBinding(source.PublicAssetID, source.TokenID, library.key)
	require.NoError(t, err)
	require.True(t, found)
	assert.Zero(t, stored.CreateStartedAt, "已激活素材不能沿用旧创建时间触发后续超时")
	require.NoError(t, model.DB.First(attempt, attempt.ID).Error)
	assert.Equal(t, model.VideoAssetCreationStatusTimeout, attempt.Status)
	assert.Zero(t, attempt.FirstActiveAt)
	var logs []model.VideoMaterialLog
	require.Eventually(t, func() bool {
		return model.LOG_DB.Where("public_asset_id = ? and action = ?", source.PublicAssetID, "AssetPollTimeout").Find(&logs).Error == nil && len(logs) == 1
	}, time.Second, 10*time.Millisecond)
	assert.Equal(t, channel.Id, logs[0].ChannelID)
	assert.Equal(t, "binding-timeout-user", logs[0].Username)
}

// TestTaskAssetTransferPollTimeoutRecovery 验证累计超时不会阻断任务，也不绕过候选和版本保护。
func TestTaskAssetTransferPollTimeoutRecovery(t *testing.T) {
	for _, scenario := range []string{"overdue_pending", "historical_timeout", "same_token_timeout", "processing_then_active", "canceled_then_retry", "missing", "replaced", "replaced_before_failure", "moderation_rejected"} {
		t.Run(scenario, func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			var queries, creates atomic.Int32
			var binding *model.VideoAssetBinding
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets" {
					creates.Add(1)
					_, _ = io.WriteString(w, `{"id":"recreated-b","status":"Active"}`)
					return
				}
				if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/api/v1/assets/") {
					http.NotFound(w, r)
					return
				}
				count := queries.Add(1)
				id := strings.TrimPrefix(r.URL.Path, "/api/v1/assets/")
				if scenario == "missing" && id == "pending-b" {
					http.NotFound(w, r)
					return
				}
				if scenario == "moderation_rejected" {
					_, _ = io.WriteString(w, `{"id":"pending-b","status":"Failed","error":{"code":"InputImageSensitiveContentDetected","message":"sensitive image"}}`)
					return
				}
				status := "Active"
				if count == 1 {
					switch scenario {
					case "overdue_pending", "processing_then_active":
						status = "Processing"
					case "canceled_then_retry":
						status = "Processing"
						cancel()
					case "replaced", "replaced_before_failure":
						// 模拟查询期间另一请求替换候选，旧响应不能覆盖新 ID 或误报失败。
						assert.NoError(t, model.DB.Model(binding).Updates(map[string]any{
							"upstream_asset_id": "new-candidate", "binding_version": binding.BindingVersion + 1,
						}).Error)
						if scenario == "replaced_before_failure" {
							_, _ = io.WriteString(w, `{"id":"pending-b","status":"Failed","error":{"code":"InputImageSensitiveContentDetected","message":"sensitive image"}}`)
							return
						}
					}
				}
				_, _ = fmt.Fprintf(w, `{"id":%q,"status":%q}`, id, status)
			}))
			t.Cleanup(server.Close)
			insertUnifiedTurboChannel(t, 6301, server.URL, "default", false)
			channel, err := model.GetChannelById(6301, true)
			require.NoError(t, err)
			library, err := resolveVideoMaterialLibrary(channel, turboVideoMaterialAdapter{})
			require.NoError(t, err)
			source := &model.VideoAsset{PublicAssetID: "asset-timeout-recovery", UserID: 7, TokenID: 6302,
				ChannelID: 6303, Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image",
				Status: model.VideoAssetStatusCompleted, SourceURL: "https://cdn.example.com/reference.png"}
			if scenario == "same_token_timeout" {
				source.TokenID, source.ChannelID = 6304, channel.Id
				source.MaterialLibraryID, source.MaterialLibraryKey = library.record.ID, library.key
				source.Status, source.ErrorCode = "failed", model.VideoAssetErrorPollTimeout
				source.UpstreamAssetID, source.UpstreamAssetURL = "pending-b", "asset://pending-b"
				require.NoError(t, model.InsertVideoAsset(source))
			}
			binding = &model.VideoAssetBinding{SourceAssetID: source.PublicAssetID, TargetTokenID: 6304,
				LibraryKey: library.key, MaterialLibraryID: library.record.ID, TargetChannelID: channel.Id,
				Provider: source.Provider, Status: model.VideoAssetBindingStatusFailed, ErrorCode: model.VideoAssetErrorPollTimeout,
				UpstreamAssetID: "pending-b", UpstreamAssetURL: "asset://pending-b", CreateStartedAt: common.GetTimestamp() - 31*60}
			if scenario == "overdue_pending" {
				binding.Status, binding.ErrorCode = model.VideoAssetBindingStatusPending, ""
			}
			require.NoError(t, model.InsertVideoAssetBinding(binding))

			replacements, materialErr := ReuploadUnifiedVideoAssetsForTask(ctx, 7, 6304, channel.Id, []*model.VideoAsset{source}, "request-timeout-recovery")
			if scenario == "canceled_then_retry" {
				require.NotNil(t, materialErr)
				assert.Equal(t, http.StatusTooManyRequests, materialErr.StatusCode)
				stored, found, err := model.GetVideoAssetBinding(source.PublicAssetID, 6304, library.key)
				require.NoError(t, err)
				require.True(t, found)
				assert.Equal(t, "pending-b", stored.UpstreamAssetID, "请求预算结束必须保留候选供客户端续查")
				replacements, materialErr = ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 6304, channel.Id, []*model.VideoAsset{source}, "request-timeout-retry")
			}
			stored, found, err := model.GetVideoAssetBinding(source.PublicAssetID, 6304, library.key)
			require.NoError(t, err)
			require.True(t, found)
			if scenario == "moderation_rejected" {
				require.NotNil(t, materialErr)
				assert.Equal(t, http.StatusBadRequest, materialErr.StatusCode)
				assert.True(t, materialErr.AssetRejected)
				assert.Equal(t, model.VideoAssetBindingStatusFailed, stored.Status)
				assert.Equal(t, "InputImageSensitiveContentDetected", stored.ErrorCode)
				callsBefore := queries.Load()
				_, materialErr = ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 6304, channel.Id, []*model.VideoAsset{source}, "request-rejected-retry")
				require.NotNil(t, materialErr)
				assert.Equal(t, http.StatusBadRequest, materialErr.StatusCode)
				assert.Equal(t, callsBefore, queries.Load(), "明确审核失败保持终态")
				assert.Zero(t, creates.Load(), "真实审核失败不能自动重建")
				return
			}
			require.Nil(t, materialErr)
			wantID := "pending-b"
			if scenario == "missing" {
				wantID = "recreated-b"
				assert.EqualValues(t, 1, creates.Load(), "只有明确不存在才重传一次")
			} else {
				assert.Zero(t, creates.Load(), "已有候选不能因本地超时重复上传")
				if scenario == "replaced" || scenario == "replaced_before_failure" {
					wantID = "new-candidate"
				}
			}
			assert.Equal(t, "asset://"+wantID, replacements[source.PublicAssetID])
			assert.Equal(t, wantID, stored.UpstreamAssetID)
			assert.Equal(t, model.VideoAssetBindingStatusActive, stored.Status)
			assert.Empty(t, stored.ErrorCode)
			assert.Zero(t, stored.CreateStartedAt)
			if scenario == "same_token_timeout" {
				require.NoError(t, model.DB.First(source, source.ID).Error)
				assert.Equal(t, model.VideoAssetStatusCompleted, source.Status)
				assert.Empty(t, source.ErrorCode, "同 Token 主素材状态也应恢复")
			}
		})
	}
}

// TestGetUnifiedVideoAssetRespectsCurrentChannelScope 缓存不能绕过禁用、分组、固定渠道及凭证库隔离。
func TestGetUnifiedVideoAssetRespectsCurrentChannelScope(t *testing.T) {
	for _, boundary := range []string{"disabled", "removed_from_group", "specific_channel", "credential_changed", "unknown_lower_priority", "pending_lower_priority"} {
		t.Run(boundary, func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			var creates, queriesA, queriesB atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/v1/assets/asset-old":
					queriesA.Add(1)
					_, _ = io.WriteString(w, `{"id":"asset-old","status":"Active"}`)
				case "GET /api/v1/assets/asset-b-new-key":
					queriesB.Add(1)
					_, _ = io.WriteString(w, `{"id":"asset-b-new-key","status":"Active"}`)
				case "POST /api/v1/assets":
					creates.Add(1)
					_, _ = io.WriteString(w, `{"id":"asset-b-new-key","status":"Active"}`)
				default:
					assert.Fail(t, "不允许查询旧凭证候选或额外上游请求", r.Method+" "+r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			insertUnifiedTurboChannel(t, 6301, server.URL, "default", false)
			insertUnifiedTurboChannel(t, 6302, server.URL, "default", false)
			_, source := insertUnifiedTurboRepairFixture(t, 6301, 6303, "https://cdn.example.com/reference.png")
			require.NoError(t, model.DB.Model(source).Update("group_id", 0).Error)
			require.NoError(t, preservePrimaryVideoAssetBinding(context.Background(), source))
			channel, err := model.GetChannelById(6302, true)
			require.NoError(t, err)
			library, err := resolveVideoMaterialLibrary(channel, turboVideoMaterialAdapter{})
			require.NoError(t, err)
			old := &model.VideoAssetBinding{SourceAssetID: source.PublicAssetID, TargetTokenID: source.TokenID, TargetChannelID: channel.Id,
				Provider: source.Provider, LibraryKey: library.key, MaterialLibraryID: library.record.ID,
				Status: model.VideoAssetBindingStatusPending, UpstreamAssetID: "asset-b-old-key", CreateStartedAt: common.GetTimestamp()}
			require.NoError(t, model.InsertVideoAssetBinding(old))
			ctx := newUnifiedVideoMaterialTestContext(t, source.TokenID, "default")
			switch boundary {
			case "disabled":
				require.NoError(t, model.DB.Model(channel).Update("status", common.ChannelStatusManuallyDisabled).Error)
			case "removed_from_group":
				require.NoError(t, model.DB.Model(channel).Update("group", "other").Error)
			case "specific_channel":
				common.SetContextKey(ctx, constant.ContextKeyTokenSpecificChannelId, 6301)
			case "credential_changed":
				require.NoError(t, model.DB.Model(channel).Update("key", "new-credential").Error)
			case "pending_lower_priority":
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 6301).Update("priority", 100).Error)
			case "unknown_lower_priority":
				old.Status, old.UpstreamAssetID = model.VideoAssetBindingStatusUnknown, ""
				require.NoError(t, model.DB.Model(old).Updates(map[string]any{"status": old.Status, "upstream_asset_id": ""}).Error)
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 6301).Update("priority", 100).Error)
			}
			record, materialErr := GetUnifiedVideoAssetForUnifiedAPI(ctx, source.PublicAssetID, "")
			require.Nil(t, materialErr)
			require.NotNil(t, record)
			if boundary == "credential_changed" {
				assert.Equal(t, 6302, record.Asset.ChannelID)
				assert.EqualValues(t, 1, creates.Load())
				assert.Zero(t, queriesB.Load(), "本次创建已明确 Active，无需重复查询")
				assert.Zero(t, queriesA.Load())
				assert.NotEqual(t, old.LibraryKey, record.Asset.MaterialLibraryKey)
				_, materialErr = GetUnifiedVideoAssetForUnifiedAPI(ctx, source.PublicAssetID, "")
				require.Nil(t, materialErr)
				assert.EqualValues(t, 1, queriesB.Load(), "后续详情必须查询上游，不能只读创建快照")
			} else {
				assert.Equal(t, 6301, record.Asset.ChannelID)
				assert.EqualValues(t, 1, queriesA.Load())
				assert.Zero(t, creates.Load())
				assert.Zero(t, queriesB.Load())
			}
			var preserved model.VideoAssetBinding
			require.NoError(t, model.DB.First(&preserved, old.ID).Error)
			assert.Equal(t, old.UpstreamAssetID, preserved.UpstreamAssetID)
			assert.False(t, preserved.IsPrimary)
		})
	}
}

// TestVideoAssetPrimarySwitchRejectsLateVerification 迟到的 A 查询不能把已切换到 B 的主绑定切回去。
func TestVideoAssetPrimarySwitchRejectsLateVerification(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	insertUnifiedTurboChannel(t, 6401, "https://a.example.com", "default", false)
	insertUnifiedTurboChannel(t, 6402, "https://b.example.com", "default", false)
	_, source := insertUnifiedTurboRepairFixture(t, 6401, 6403, "https://cdn.example.com/reference.png")
	require.NoError(t, preservePrimaryVideoAssetBinding(context.Background(), source))
	old, found, err := model.GetVideoAssetBinding(source.PublicAssetID, source.TokenID, source.MaterialLibraryKey)
	require.NoError(t, err)
	require.True(t, found)
	channel, err := model.GetChannelById(6402, true)
	require.NoError(t, err)
	library, err := resolveVideoMaterialLibrary(channel, turboVideoMaterialAdapter{})
	require.NoError(t, err)
	target := &model.VideoAssetBinding{SourceAssetID: source.PublicAssetID, TargetTokenID: source.TokenID, TargetChannelID: channel.Id,
		Provider: source.Provider, LibraryKey: library.key, MaterialLibraryID: library.record.ID,
		Status: model.VideoAssetBindingStatusActive, UpstreamAssetID: "asset-b"}
	require.NoError(t, model.InsertVideoAssetBinding(target))
	ok, err := model.SyncVideoAssetPrimaryBinding(source, target)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = model.SyncVideoAssetPrimaryBinding(source, old)
	require.NoError(t, err)
	assert.False(t, ok)
	// 同一上游 ID 的较旧查询也必须受绑定版本保护，不能用 Active 覆盖新的 Failed。
	ok, err = model.UpdateVideoAssetBindingVerification(old.ID, old.TargetChannelID, old.Provider, old.UpstreamAssetID, "", old.UpstreamAssetID, old.UpstreamAssetURL,
		model.VideoAssetBindingStatusFailed, "", "Rejected", "failed", 0, old.BindingVersion)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = model.UpdateVideoAssetBindingVerification(old.ID, old.TargetChannelID, old.Provider, old.UpstreamAssetID, "", old.UpstreamAssetID, old.UpstreamAssetURL,
		model.VideoAssetBindingStatusActive, "", "", "", 0, old.BindingVersion)
	require.NoError(t, err)
	assert.False(t, ok)
	var primary model.VideoAsset
	require.NoError(t, model.DB.First(&primary, source.ID).Error)
	assert.Equal(t, target.TargetChannelID, primary.ChannelID)
	assert.Equal(t, target.UpstreamAssetID, primary.UpstreamAssetID)
}
