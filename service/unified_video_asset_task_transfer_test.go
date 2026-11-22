/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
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
	"gorm.io/gorm"
)

func TestReuploadUnifiedVideoAssetsForTaskUsesTargetChannelWithoutMutatingSource(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	logBuffer := captureVideoMaterialTestLogs(t)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets" {
			createCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"target-asset","status":"Active"}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/target-asset" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"target-asset","status":"Active"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 2301, server.URL, "default", false)
	source := &model.VideoAsset{
		PublicAssetID:    "asset-source-cross-token",
		UserID:           7,
		TokenID:          2302,
		ChannelID:        2303,
		Provider:         model.VideoAssetProviderSeedanceBearer,
		AssetType:        "Image",
		Status:           model.VideoAssetStatusCompleted,
		DisplayName:      "reference",
		SourceURL:        "https://cdn.example.com/reference.png",
		UpstreamAssetID:  "source-upstream",
		UpstreamAssetURL: "asset://source-upstream",
	}

	replacements, materialErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 2304, 2301, []*model.VideoAsset{source}, "request-cross-token")

	require.Nil(t, materialErr)
	assert.Equal(t, map[string]string{"asset-source-cross-token": "asset://target-asset"}, replacements)
	assert.EqualValues(t, 1, createCalls.Load())
	assert.Equal(t, model.VideoAssetProviderSeedanceBearer, source.Provider)
	assert.Equal(t, "source-upstream", source.UpstreamAssetID)
	assert.Equal(t, 2303, source.ChannelID)
	transferLine := lastVideoMaterialLogLine(t, logBuffer.String(), "video_asset_transfer")
	assert.Contains(t, logBuffer.String(), `| request-cross-token | video_asset_transfer`)
	assert.NotContains(t, transferLine, `request_id=`)

	reused, materialErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 2304, 2301, []*model.VideoAsset{source}, "request-cross-token-reuse")
	require.Nil(t, materialErr)
	assert.Equal(t, map[string]string{"asset-source-cross-token": "asset://target-asset"}, reused)
	assert.EqualValues(t, 1, createCalls.Load(), "目标绑定已缓存，后续任务不应重复上传")
	var attempts []model.VideoAssetCreationAttempt
	require.NoError(t, model.DB.Where("public_asset_id = ?", source.PublicAssetID).Find(&attempts).Error)
	require.Len(t, attempts, 1)
	assert.Equal(t, model.VideoAssetCreationOperationTransfer, attempts[0].Operation)
	assert.Equal(t, model.VideoAssetCreationStatusActive, attempts[0].Status)
	assert.Equal(t, 2301, attempts[0].ChannelID)
	assert.Equal(t, 2304, attempts[0].TargetTokenID)
	assert.GreaterOrEqual(t, attempts[0].FirstActiveAt, attempts[0].CreateStartedAt)
	assert.Equal(t, "target-asset", attempts[0].UpstreamAssetID)

}

// TestTaskAssetTransferReadsLeasedCandidate 验证写租约不阻断候选续查，也不允许迟到响应复活旧候选。
func TestTaskAssetTransferReadsLeasedCandidate(t *testing.T) {
	for _, scenario := range []string{"active", "processing", "replaced", "query_failed", "canceled", "holder_completed"} {
		t.Run(scenario, func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var cached *model.VideoAssetBinding
			var queries, creates atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					creates.Add(1)
					http.Error(w, "unexpected create", http.StatusBadRequest)
					return
				}
				count := queries.Add(1)
				id := strings.TrimPrefix(r.URL.Path, "/api/v1/assets/")
				status := "Active"
				if count == 1 {
					switch scenario {
					case "processing":
						status = "Processing"
					case "replaced":
						require.NoError(t, model.DB.Model(cached).Updates(map[string]any{"upstream_asset_id": "new-candidate", "binding_version": cached.BindingVersion + 1}).Error)
					case "canceled":
						status = "Processing"
						cancel()
					case "holder_completed":
						current, found, err := model.GetVideoAssetBinding(cached.SourceAssetID, cached.TargetTokenID, cached.LibraryKey)
						require.NoError(t, err)
						require.True(t, found)
						ok, err := model.CompleteVideoAssetBinding(current.ID, current.BindingLeaseOwner, "", id, "asset://"+id, "", "", "", current.BindingVersion)
						require.NoError(t, err)
						require.True(t, ok)
						status = "Processing" // 原轮询迟到，必须采用并发确认的 Active。
					}
				}
				if scenario == "query_failed" {
					w.WriteHeader(http.StatusForbidden)
					_, _ = io.WriteString(w, `{"error":"access denied"}`)
					return
				}
				_, _ = fmt.Fprintf(w, `{"id":%q,"status":%q}`, id, status)
			}))
			t.Cleanup(server.Close)
			insertUnifiedTurboChannel(t, 2351, server.URL, "default", false)
			channel, err := model.GetChannelById(2351, true)
			require.NoError(t, err)
			library, err := resolveVideoMaterialLibrary(channel, turboVideoMaterialAdapter{})
			require.NoError(t, err)
			source := &model.VideoAsset{PublicAssetID: "asset-leased-transfer", UserID: 7, TokenID: 2352,
				ChannelID: 2353, Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image",
				Status: model.VideoAssetStatusCompleted, SourceURL: "https://cdn.example.com/reference.png", UpstreamAssetID: "old-primary"}
			cached = &model.VideoAssetBinding{SourceAssetID: source.PublicAssetID, TargetTokenID: 2354, LibraryKey: library.key,
				MaterialLibraryID: library.record.ID, TargetChannelID: channel.Id, Provider: source.Provider}
			require.NoError(t, model.InsertVideoAssetBinding(cached))
			cached, ok, err := model.ClaimVideoAssetBinding(cached.ID, channel.Id, source.Provider, "other-request", common.GetTimestamp()+60, cached.BindingVersion)
			require.NoError(t, err)
			require.True(t, ok)
			attempt := &model.VideoAssetCreationAttempt{PublicAssetID: source.PublicAssetID, BindingID: cached.ID,
				TargetTokenID: cached.TargetTokenID, MaterialLibraryID: library.record.ID, ChannelID: channel.Id,
				Provider: source.Provider, Operation: model.VideoAssetCreationOperationTransfer}
			ok, err = model.StartVideoAssetCreationAttempt(attempt, "other-request", 0)
			require.NoError(t, err)
			require.True(t, ok)
			ok, err = model.SaveVideoAssetBindingCandidate(cached.ID, "other-request", "", "candidate", "asset://candidate", "", "", "", 0)
			require.NoError(t, err)
			require.True(t, ok)
			if scenario == "holder_completed" {
				_, err = model.ReleaseVideoAssetBindingLease(cached.ID, "other-request")
				require.NoError(t, err)
			}
			replacements, materialErr := ReuploadUnifiedVideoAssetsForTask(ctx, 7, 2354, channel.Id, []*model.VideoAsset{source}, "request-leased-transfer")
			if scenario == "query_failed" {
				require.NotNil(t, materialErr)
				assert.NotEqual(t, http.StatusTooManyRequests, materialErr.StatusCode, "真实查询错误不能伪装为等待")
			} else {
				if scenario == "canceled" {
					require.NotNil(t, materialErr)
					assert.Equal(t, http.StatusTooManyRequests, materialErr.StatusCode)
					replacements, materialErr = ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 2354, channel.Id, []*model.VideoAsset{source}, "request-retry-transfer")
				}
				require.Nil(t, materialErr)
				expectedID := "candidate"
				if scenario == "replaced" {
					expectedID = "new-candidate"
				}
				assert.Equal(t, "asset://"+expectedID, replacements[source.PublicAssetID])
				require.NoError(t, model.DB.First(attempt, attempt.ID).Error)
				assert.Equal(t, model.VideoAssetCreationStatusActive, attempt.Status)
				assert.Positive(t, attempt.FirstActiveAt)
			}
			assert.Positive(t, queries.Load())
			assert.Zero(t, creates.Load(), "候选存在时只查询，不重复创建")
		})
	}
}

// TestTaskAssetTransferReconcilesConcurrentBindings 验证上游确认期间的并发换绑不会误拒绝已就绪素材。
func TestTaskAssetTransferReconcilesConcurrentBindings(t *testing.T) {
	for _, scenario := range []string{"primary_converged", "primary_changed", "candidate_changed", "request_deadline", "deleted"} {
		t.Run(scenario, func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			var source *model.VideoAsset
			var target, alternate *model.VideoAssetBinding
			var queries, writes atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/api/v1/assets/") {
					writes.Add(1)
					http.Error(w, "unexpected material write", http.StatusBadRequest)
					return
				}
				if queries.Add(1) == 1 {
					// 在上游查询尚未返回时推进状态，模拟其它 GetAsset 或视频请求先完成绑定。
					switch scenario {
					case "primary_converged", "primary_changed", "request_deadline":
						binding := target
						if scenario != "primary_converged" {
							binding = alternate
						}
						ok, err := model.SyncVideoAssetPrimaryBinding(source, binding)
						require.NoError(t, err)
						require.True(t, ok)
					case "candidate_changed":
						require.NoError(t, model.DB.Model(target).Updates(map[string]any{
							"upstream_asset_id": "asset-replacement", "upstream_asset_url": "asset://asset-replacement",
							"binding_version": target.BindingVersion + 1,
						}).Error)
					case "deleted":
						require.NoError(t, model.DB.Model(source).Updates(map[string]any{
							"status": model.VideoAssetStatusDeleting, "binding_version": source.BindingVersion + 1,
						}).Error)
					}
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"id":%q,"status":"Active"}`, strings.TrimPrefix(r.URL.Path, "/api/v1/assets/"))
			}))
			t.Cleanup(server.Close)
			insertUnifiedTurboChannel(t, 2361, "https://source.example.com", "default", false)
			insertUnifiedTurboChannel(t, 2362, server.URL, "default", false)
			insertUnifiedTurboChannel(t, 2363, "https://alternate.example.com", "default", false)
			_, source = insertUnifiedTurboRepairFixture(t, 2361, 2364, "https://cdn.example.com/reference.png")
			require.NoError(t, preservePrimaryVideoAssetBinding(context.Background(), source))
			for _, channelID := range []int{2362, 2363} {
				channel, err := model.GetChannelById(channelID, true)
				require.NoError(t, err)
				library, err := resolveVideoMaterialLibrary(channel, turboVideoMaterialAdapter{})
				require.NoError(t, err)
				binding := &model.VideoAssetBinding{
					SourceAssetID: source.PublicAssetID, TargetTokenID: source.TokenID,
					TargetChannelID: channelID, Provider: source.Provider,
					MaterialLibraryID: library.record.ID, LibraryKey: library.key,
					Status: model.VideoAssetBindingStatusActive, UpstreamAssetID: "asset-target",
					UpstreamAssetURL: "asset://asset-target",
				}
				if channelID == 2363 {
					binding.UpstreamAssetID, binding.UpstreamAssetURL = "asset-alternate", "asset://asset-alternate"
					alternate = binding
				} else {
					target = binding
				}
				require.NoError(t, model.InsertVideoAssetBinding(binding))
			}

			ctx := context.Background()
			if scenario == "request_deadline" {
				// 调用方预算短于重新确认间隔，必须沿用此截止时间，保留绑定供下一请求续查。
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 200*time.Millisecond)
				defer cancel()
			}
			replacements, materialErr := ReuploadUnifiedVideoAssetsForTask(ctx, source.UserID, source.TokenID,
				target.TargetChannelID, []*model.VideoAsset{source}, "request-concurrent-binding")
			stored, found, err := model.GetVideoAssetByTokenAndPublicID(source.TokenID, source.PublicAssetID)
			require.NoError(t, err)
			require.True(t, found)
			assert.Zero(t, writes.Load(), "已有上游 ID 时只能继续查询，不得重复创建素材")
			if scenario == "deleted" {
				require.NotNil(t, materialErr)
				assert.Equal(t, http.StatusNotFound, materialErr.StatusCode)
				assert.Equal(t, model.VideoAssetStatusDeleting, stored.Status, "迟到的 Active 不能恢复已删除素材")
				return
			}
			if scenario == "request_deadline" {
				require.NotNil(t, materialErr)
				assert.Equal(t, http.StatusTooManyRequests, materialErr.StatusCode)
				assert.ErrorIs(t, materialErr.Cause, context.DeadlineExceeded)
				assert.EqualValues(t, 1, queries.Load(), "截止后不能重新开始一轮等待")
				replacements, materialErr = ReuploadUnifiedVideoAssetsForTask(context.Background(), source.UserID, source.TokenID,
					target.TargetChannelID, []*model.VideoAsset{source}, "request-after-deadline")
				stored, found, err = model.GetVideoAssetByTokenAndPublicID(source.TokenID, source.PublicAssetID)
				require.NoError(t, err)
				require.True(t, found)
				assert.Zero(t, writes.Load(), "超时重试必须续查已保存的素材 ID")
			}
			require.Nil(t, materialErr)
			expectedID := "asset-target"
			expectedQueries := int32(1)
			if scenario == "candidate_changed" {
				expectedID, expectedQueries = "asset-replacement", 2
			} else if scenario == "primary_changed" || scenario == "request_deadline" {
				expectedQueries = 2
			}
			assert.Equal(t, map[string]string{source.PublicAssetID: "asset://" + expectedID}, replacements)
			assert.Equal(t, expectedQueries, queries.Load(), "相同绑定直接收敛，真实换绑必须重新确认上游")
			assert.Equal(t, target.TargetChannelID, stored.ChannelID)
			assert.Equal(t, expectedID, stored.UpstreamAssetID)
			assert.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
			var bindings []model.VideoAssetBinding
			require.NoError(t, model.DB.Where("source_asset_id = ?", source.PublicAssetID).Find(&bindings).Error)
			assert.Len(t, bindings, 3, "并发收敛不能删除其它渠道的历史绑定")
		})
	}
}

func TestReuploadUnifiedVideoAssetsForTaskUsesSourceDetailURLAfterDownloadFailure(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var createCalls atomic.Int32
	var sourceDetailCalls atomic.Int32
	var seenURLs []string
	var seenURLsMu sync.Mutex
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{"Id":"target-group"}}`)
		case "CreateAsset":
			body, _ := io.ReadAll(r.Body)
			var request struct {
				URL string `json:"URL"`
			}
			require.NoError(t, common.Unmarshal(body, &request))
			seenURLsMu.Lock()
			seenURLs = append(seenURLs, request.URL)
			seenURLsMu.Unlock()
			if createCalls.Add(1) == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"InvalidParameter.DownloadFailed","Message":"source URL expired"}}}`)
				return
			}
			_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{"Id":"target-asset"}}`)
		case "GetAsset":
			body, _ := io.ReadAll(r.Body)
			var request struct {
				ID string `json:"Id"`
			}
			require.NoError(t, common.Unmarshal(body, &request))
			if request.ID == "source-upstream" {
				sourceDetailCalls.Add(1)
				_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{"Id":"source-upstream","GroupId":"source-group","Status":"Active","URL":"https://cdn.example.com/refreshed.png"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{"Id":"target-asset","GroupId":"target-group","Status":"Active"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useSeedanceBearerMaterialTestClient(t, server)
	insertUnifiedSeedanceBearerChannel(t, 2341, server.URL, "default")
	insertUnifiedSeedanceBearerChannel(t, 2342, server.URL, "default")
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 2342).Update("key", "sk-source").Error)
	sourceChannel, err := model.GetChannelById(2342, true)
	require.NoError(t, err)
	sourceLibrary, err := resolveVideoMaterialLibrary(sourceChannel, seedanceBearerVideoMaterialAdapter{})
	require.NoError(t, err)
	// 升级前的物理库标识必须仍能进入完整的下载地址兜底流程。
	legacyKey, err := materialLibraryIdentity(model.VideoAssetProviderSeedanceBearer, "physical", sourceLibrary.record.CompatibilityHash)
	require.NoError(t, err)
	sourceURL := "https://cdn.example.com/expired.png"
	source := &model.VideoAsset{
		PublicAssetID:      "asset-source-detail-fallback",
		UserID:             7,
		TokenID:            2343,
		ChannelID:          2342,
		Provider:           model.VideoAssetProviderSeedanceBearer,
		AssetType:          "Image",
		Status:             model.VideoAssetStatusCompleted,
		DisplayName:        "reference",
		SourceURL:          sourceURL,
		MaterialLibraryKey: legacyKey,
		UpstreamAssetID:    "source-upstream",
		UpstreamAssetURL:   "asset://source-upstream",
	}

	replacements, materialErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 2344, 2341, []*model.VideoAsset{source}, "request-source-detail-fallback")

	require.Nil(t, materialErr)
	assert.Equal(t, map[string]string{"asset-source-detail-fallback": "asset://target-asset"}, replacements)
	assert.EqualValues(t, 2, createCalls.Load(), "源 URL 失败后只允许一次新 URL 重传")
	assert.EqualValues(t, 1, sourceDetailCalls.Load(), "只查询一次源素材详情")
	assert.Equal(t, []string{sourceURL, "https://cdn.example.com/refreshed.png"}, seenURLs)
	assert.Equal(t, sourceURL, source.SourceURL, "源素材原始 URL 只读，不应被详情 URL 覆盖")
}

// 马栏山的实际下载拒绝与旧失败快照共用源素材地址刷新，并保留原有素材记录。
func TestTaskAssetTransferRefreshesBytePlusSourceAfterMLSVNEXDownloadFailure(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		historical             bool
		sourceUnavailable      bool
		sourceDisabled         bool
		historyStatus          string
		wantSourceQueries      []string
		wantErrorStatus        int
		refreshedURLRejected   bool
		expectedTargetRequests []string
	}{
		{name: "new_rejection", historyStatus: "Active", wantSourceQueries: []string{"source-upstream"}, expectedTargetRequests: []string{"expired", "fresh"}},
		{name: "historical_rejection", historical: true, wantSourceQueries: []string{"source-upstream"}, expectedTargetRequests: []string{"fresh"}},
		{name: "new_rejection_original_channel_503", sourceUnavailable: true, wantSourceQueries: []string{"source-upstream"}, wantErrorStatus: http.StatusTooManyRequests, expectedTargetRequests: []string{"expired"}},
		{name: "historical_original_channel_503", historical: true, sourceUnavailable: true, wantSourceQueries: []string{"source-upstream"}, wantErrorStatus: http.StatusTooManyRequests},
		{name: "fresh_url_rejected", historical: true, refreshedURLRejected: true, wantSourceQueries: []string{"source-upstream"}, wantErrorStatus: http.StatusBadRequest, expectedTargetRequests: []string{"fresh"}},
		{name: "history_recovers_new_rejection", sourceDisabled: true, historyStatus: "Active", wantSourceQueries: []string{"history-upstream"}, expectedTargetRequests: []string{"expired", "fresh"}},
		{name: "history_recovers_cached_rejection", historical: true, sourceDisabled: true, historyStatus: "Active", wantSourceQueries: []string{"history-upstream"}, expectedTargetRequests: []string{"fresh"}},
		{name: "only_one_history_lookup", historical: true, sourceDisabled: true, historyStatus: "Failed", wantSourceQueries: []string{"history-upstream"}, wantErrorStatus: http.StatusBadRequest},
		{name: "unconfirmed_history_is_retryable", historical: true, sourceDisabled: true, historyStatus: "Processing", wantSourceQueries: []string{"history-upstream"}, wantErrorStatus: http.StatusTooManyRequests},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			const targetPath = "/ai/api/seedance-2-5FromBot:1.1"
			const expiredURL = "https://source.example.com/expired.wav?signature=expired"
			const freshURL = "https://source.example.com/fresh.wav?signature=fresh"
			const downloadError = "InvalidParameter.DownloadFailed"
			var callsMu sync.Mutex
			var sourceQueries []string
			var creates []string
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				switch r.URL.Path {
				case "/":
					assert.Equal(t, "GetAsset", r.URL.Query().Get("Action"))
					var request struct {
						ID          string `json:"Id"`
						ProjectName string
					}
					require.NoError(t, common.Unmarshal(body, &request))
					assert.Equal(t, "production", request.ProjectName)
					callsMu.Lock()
					sourceQueries = append(sourceQueries, request.ID)
					callsMu.Unlock()
					if request.ID == "source-upstream" && tc.sourceUnavailable {
						writeSeedanceBearerMaterialResponse(t, w, http.StatusServiceUnavailable, `{"ResponseMetadata":{"Error":{"Code":"ServiceUnavailable","Message":"source service is unavailable"}}}`)
						return
					}
					status := "Active"
					if request.ID == "history-upstream" {
						status = tc.historyStatus
					}
					writeSeedanceBearerMaterialResponse(t, w, http.StatusOK,
						fmt.Sprintf(`{"Result":{"Id":%q,"Status":%q,"URL":%q}}`, request.ID, status, freshURL))
				case targetPath + "/assetGroupCreate":
					writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"Result":{"Id":"target-group"}}`)
				case targetPath + "/assetCreate":
					var request struct {
						URL string `json:"URL"`
					}
					require.NoError(t, common.Unmarshal(body, &request))
					callsMu.Lock()
					switch request.URL {
					case expiredURL:
						creates = append(creates, "expired")
					case freshURL:
						creates = append(creates, "fresh")
					default:
						t.Error("目标渠道收到非预期的素材地址")
					}
					callsMu.Unlock()
					if request.URL == expiredURL || tc.refreshedURLRejected {
						writeSeedanceBearerMaterialResponse(t, w, http.StatusBadRequest,
							`{"ResponseMetadata":{"Error":{"Code":"InvalidParameter.DownloadFailed","Message":"download source failed: HTTP 403"}}}`)
						return
					}
					writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"Result":{"Id":"target-upstream"}}`)
				case targetPath + "/assetGet":
					writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"Result":{"Id":"target-upstream","GroupId":"target-group","Status":"Active"}}`)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			useSeedanceBearerMaterialTestClient(t, server)
			original := bytePlusDanceTestChannel(server.URL)
			original.Id, original.Status = 2351, common.ChannelStatusEnabled
			if tc.sourceDisabled {
				original.Status = common.ChannelStatusManuallyDisabled
			}
			target := seedanceBearerMaterialTestChannel(server.URL + targetPath)
			target.Id, target.Type, target.Status = 2352, constant.ChannelTypeMLSVNEX, common.ChannelStatusEnabled
			require.NoError(t, model.DB.Create(original).Error)
			require.NoError(t, model.DB.Create(target).Error)
			library, err := resolveVideoMaterialLibrary(target, mlsvnexVideoMaterialAdapter{})
			require.NoError(t, err)
			source := &model.VideoAsset{
				PublicAssetID: "asset-expired-audio", UserID: 7, TokenID: 2353, ChannelID: original.Id,
				Provider: model.VideoAssetProviderBytePlusDance, AssetType: "Audio", Status: model.VideoAssetStatusCompleted,
				DisplayName: "reference", SourceURL: expiredURL, UpstreamAssetID: "source-upstream",
			}
			require.NoError(t, model.InsertVideoAsset(source))
			if tc.historyStatus != "" {
				// 较新的别 Token、停用渠道和换凭证记录都不能挤掉有效的历史候选。
				for i, id := range []string{"older-upstream", "history-upstream", "other-token-upstream", "disabled-upstream", "changed-key-upstream"} {
					history := bytePlusDanceTestChannel(server.URL)
					history.Id, history.Status = 2354+i, common.ChannelStatusEnabled
					if id == "disabled-upstream" {
						history.Status = common.ChannelStatusManuallyDisabled
					}
					require.NoError(t, model.DB.Create(history).Error)
					historyLibrary, err := resolveVideoMaterialLibrary(history, bytePlusDanceVideoMaterialAdapter{})
					require.NoError(t, err)
					tokenID, libraryKey := source.TokenID, historyLibrary.key
					if id == "other-token-upstream" {
						tokenID++
					}
					if id == "changed-key-upstream" {
						libraryKey += "-retired"
					}
					require.NoError(t, model.InsertVideoAssetBinding(&model.VideoAssetBinding{
						SourceAssetID: source.PublicAssetID, TargetTokenID: tokenID, LibraryKey: libraryKey,
						TargetChannelID: history.Id, Provider: model.VideoAssetProviderBytePlusDance,
						Status: model.VideoAssetBindingStatusActive, UpstreamAssetID: id, LastVerifiedAt: int64(i + 1),
					}))
				}
			}
			if tc.historical {
				require.NoError(t, model.InsertVideoAssetBinding(&model.VideoAssetBinding{
					SourceAssetID: source.PublicAssetID, TargetTokenID: source.TokenID, LibraryKey: library.key,
					MaterialLibraryID: library.record.ID, TargetChannelID: target.Id, Provider: model.VideoAssetProviderMLSVNEX,
					Status: model.VideoAssetBindingStatusFailed, ErrorCode: downloadError, Error: "upstream material request failed",
				}))
			}

			replacements, materialErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), source.UserID, source.TokenID, target.Id, []*model.VideoAsset{source}, "request-audio-recovery")
			callsMu.Lock()
			assert.Equal(t, tc.wantSourceQueries, sourceQueries)
			assert.Equal(t, tc.expectedTargetRequests, creates)
			callsMu.Unlock()
			saved, found, err := model.GetVideoAssetBinding(source.PublicAssetID, source.TokenID, library.key)
			require.NoError(t, err)
			require.True(t, found)
			if tc.wantErrorStatus != 0 {
				require.NotNil(t, materialErr)
				assert.Equal(t, tc.wantErrorStatus, materialErr.StatusCode)
				if tc.wantErrorStatus == http.StatusBadRequest {
					assert.Equal(t, "asset_reupload_required", materialErr.Code)
					assert.Contains(t, materialErr.Message, source.PublicAssetID)
					assert.NotContains(t, materialErr.Message, "https://")
				} else {
					assert.Equal(t, "asset_repair_in_progress", materialErr.Code)
				}
				assert.True(t, materialErr.AutomaticReupload)
				assert.Equal(t, model.VideoAssetBindingStatusFailed, saved.Status)
				assert.Equal(t, downloadError, saved.ErrorCode)
				assert.Empty(t, saved.BindingLeaseOwner)
				return
			}
			require.Nil(t, materialErr)
			assert.Equal(t, "asset://target-upstream", replacements[source.PublicAssetID])
			assert.Equal(t, model.VideoAssetBindingStatusActive, saved.Status)
			assert.Equal(t, "target-upstream", saved.UpstreamAssetID)
		})
	}
}

func TestVideoMaterialSourceURLDownloadFailureRequiresExactUpstreamCode(t *testing.T) {
	tests := []struct {
		name string
		code string
		want bool
	}{
		{name: "ark download failure", code: "InvalidParameter.DownloadFailed", want: true},
		{name: "permission denied", code: "Forbidden", want: false},
		{name: "generic invalid parameter", code: "InvalidParameter", want: false},
		{name: "empty code", code: "", want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, isVideoMaterialSourceURLDownloadFailed(test.code))
		})
	}
}

func TestReuploadUnifiedVideoAssetsForTaskRecreatesMissingCachedBinding(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var createCalls atomic.Int32
	var firstAssetLookupCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets" {
			assetID := fmt.Sprintf("target-asset-%d", createCalls.Add(1))
			_, _ = w.Write([]byte(fmt.Sprintf(`{"id":%q,"status":"Processing"}`, assetID)))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/target-asset-1" {
			if firstAssetLookupCalls.Add(1) == 1 {
				_, _ = w.Write([]byte(`{"id":"target-asset-1","status":"Active"}`))
				return
			}
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/target-asset-2" {
			_, _ = w.Write([]byte(`{"id":"target-asset-2","status":"Active"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 2305, server.URL, "default", false)
	source := &model.VideoAsset{
		PublicAssetID: "asset-source-repair-cache", UserID: 7, TokenID: 2306,
		ChannelID: 2307, Provider: model.VideoAssetProviderSeedanceBearer, AssetType: "Image",
		Status: model.VideoAssetStatusCompleted, DisplayName: "reference",
		SourceURL: "https://cdn.example.com/reference.png", UpstreamAssetID: "source-upstream",
	}

	first, materialErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 2308, 2305, []*model.VideoAsset{source}, "request-cache-create")
	require.Nil(t, materialErr)
	assert.Equal(t, map[string]string{"asset-source-repair-cache": "asset://target-asset-1"}, first)
	// 使缓存进入过期窗口，验证过期绑定仍会查询上游并在明确 404 后重传。
	require.NoError(t, model.DB.Model(&model.VideoAssetBinding{}).
		Where("source_asset_id = ? and target_token_id = ?", source.PublicAssetID, 2308).
		Update("last_verified_at", common.GetTimestamp()-int64(videoMaterialAssetBindingFreshness/time.Second)-1).Error)

	second, materialErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 2308, 2305, []*model.VideoAsset{source}, "request-cache-repair")
	require.Nil(t, materialErr)
	assert.Equal(t, map[string]string{"asset-source-repair-cache": "asset://target-asset-2"}, second)
	assert.EqualValues(t, 2, createCalls.Load(), "缓存绑定确认 404 后应只重新上传一次")
}

func TestReuploadUnifiedVideoAssetsForTaskRetriesRateLimitOnceAndPollsSeedanceBearer(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var createCalls atomic.Int32
	var getCalls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{"Id":"target-group"}}`)
		case "CreateAsset":
			if createCalls.Add(1) == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"QuotaWriteQPMExceeded","Message":"rate limited"}}}`)
				return
			}
			_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{"Id":"target-asset"}}`)
		case "GetAsset":
			switch getCalls.Add(1) {
			case 1:
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"InternalServiceError","Message":"temporary upstream error"}}}`)
				return
			case 2:
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"QuotaReadQPMExceeded","Message":"rate limited"}}}`)
				return
			case 3:
				_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{"Id":"target-asset","GroupId":"target-group","Status":"Processing"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{"Id":"target-asset","GroupId":"target-group","Status":"Active"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useSeedanceBearerMaterialTestClient(t, server)
	insertUnifiedSeedanceBearerChannel(t, 2311, server.URL, "default")
	source := &model.VideoAsset{
		PublicAssetID:    "asset-source-seedanceBearer-transfer",
		UserID:           7,
		TokenID:          2312,
		ChannelID:        2313,
		Provider:         model.VideoAssetProviderTurboVideo,
		AssetType:        "Image",
		Status:           model.VideoAssetStatusCompleted,
		DisplayName:      "reference",
		SourceURL:        "https://cdn.example.com/reference.png",
		UpstreamAssetID:  "source-upstream",
		UpstreamAssetURL: "asset://source-upstream",
	}

	replacements, materialErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 2314, 2311, []*model.VideoAsset{source}, "request-seedanceBearer-transfer")

	require.Nil(t, materialErr)
	assert.Equal(t, map[string]string{"asset-source-seedanceBearer-transfer": "asset://target-asset"}, replacements)
	assert.EqualValues(t, 2, createCalls.Load(), "429 只允许对本次目标素材重试一次")
	assert.EqualValues(t, 4, getCalls.Load(), "首次确认容忍 5xx 和限流后，异步素材仍须轮询到 Active")
}

func TestReuploadUnifiedVideoAssetsForTaskRejectsDifferentUser(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	source := &model.VideoAsset{
		PublicAssetID: "asset-other-user", UserID: 8, TokenID: 2322,
		Provider: model.VideoAssetProviderSeedanceBearer, Status: model.VideoAssetStatusCompleted,
		AssetType: "Image", SourceURL: "https://cdn.example.com/reference.png",
	}

	replacements, materialErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 2323, 2324, []*model.VideoAsset{source}, "request-cross-user")

	assert.Nil(t, replacements)
	require.NotNil(t, materialErr)
	assert.Equal(t, "asset_not_found", materialErr.Code)
}

func TestReuploadUnifiedVideoAssetsForTaskDoesNotReturnAfterOneAssetFails(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var deleteCalls, getCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/target-ok" {
			getCalls.Add(1)
			_, _ = io.WriteString(w, `{"id":"target-ok","status":"Active"}`)
			return
		}
		if r.Method == http.MethodDelete && r.URL.Path == "/api/v1/assets/target-ok" {
			deleteCalls.Add(1)
			_, _ = io.WriteString(w, `{}`)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/assets" {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		if strings.Contains(string(body), `"name":"fail"`) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"rejected"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"target-ok","status":"Processing"}`)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 2331, server.URL, "default", false)
	sources := []*model.VideoAsset{
		{PublicAssetID: "asset-transfer-ok", UserID: 7, TokenID: 2332, Provider: model.VideoAssetProviderSeedanceBearer, AssetType: "Image", Status: model.VideoAssetStatusCompleted, DisplayName: "ok", SourceURL: "https://cdn.example.com/ok.png"},
		{PublicAssetID: "asset-transfer-fail", UserID: 7, TokenID: 2333, Provider: model.VideoAssetProviderSeedanceBearer, AssetType: "Image", Status: model.VideoAssetStatusCompleted, DisplayName: "fail", SourceURL: "https://cdn.example.com/fail.png"},
	}

	replacements, materialErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 2334, 2331, sources, "request-transfer-failure")

	assert.Nil(t, replacements)
	require.NotNil(t, materialErr)
	assert.Equal(t, "InvalidParameter", materialErr.Code)
	assert.EqualValues(t, 1, getCalls.Load(), "单个素材失败不能中断其它素材的详情确认")
	assert.Zero(t, deleteCalls.Load(), "目标绑定已持久化，任务失败后保留以供后续任务复用")
	targetChannel, err := model.GetChannelById(2331, true)
	require.NoError(t, err)
	targetAdapter := videoMaterialAdapterForChannel(targetChannel)
	require.NotNil(t, targetAdapter)
	library, err := resolveVideoMaterialLibrary(targetChannel, targetAdapter)
	require.NoError(t, err)
	binding, found, err := model.GetVideoAssetBinding("asset-transfer-ok", 2334, library.key)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, model.VideoAssetBindingStatusActive, binding.Status)
}

// 回归保护：首次创建结果未知时，同渠道任务不能再次发送创建请求。
func TestTaskAssetTransferUnknownInitialCreateMustNotReplay(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var creates atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets" {
			creates.Add(1)
			_, _ = w.Write([]byte(`{"id":"duplicate-asset","status":"Active"}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	insertUnifiedTurboChannel(t, 9601, server.URL, "default", false)
	channel, err := model.GetChannelById(9601, true)
	require.NoError(t, err)
	library, err := resolveVideoMaterialLibrary(channel, turboVideoMaterialAdapter{})
	require.NoError(t, err)
	source := &model.VideoAsset{PublicAssetID: "asset-review-unknown", UserID: 7, TokenID: 9602,
		ChannelID: channel.Id, Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image", Status: "pending",
		MaterialLibraryID: library.record.ID, MaterialLibraryKey: library.key, SourceURL: "https://cdn.example.com/source.png"}
	require.NoError(t, model.InsertVideoAsset(source))
	attempt := &model.VideoAssetCreationAttempt{PublicAssetID: source.PublicAssetID, SourceVideoAssetID: source.ID,
		TargetTokenID: source.TokenID, ChannelID: channel.Id, Provider: source.Provider, MaterialLibraryID: library.record.ID,
		Operation: model.VideoAssetCreationOperationCreate}
	started, err := model.StartVideoAssetCreationAttempt(attempt, "", 0)
	require.NoError(t, err)
	require.True(t, started)
	saved, err := model.UpdateVideoAssetByTokenAndPublicID(source.TokenID, source.PublicAssetID, model.VideoAssetUpdate{
		Error: common.GetPointer("initial upstream request timed out"), CreationAttemptStatus: model.VideoAssetCreationStatusUnknown})
	require.NoError(t, err)
	require.True(t, saved)
	_, materialErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, source.TokenID, channel.Id, []*model.VideoAsset{source}, "review-unknown")
	assert.Zero(t, creates.Load(), "结果未知的首次创建不能被同渠道任务重放")
	require.NotNil(t, materialErr, "应阻止提交并保留首次创建未知状态")
	assert.Equal(t, "asset_repair_in_progress", materialErr.Code)
	_, materialErr = ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, source.TokenID+1, channel.Id, []*model.VideoAsset{source}, "review-unknown-other-token")
	require.NotNil(t, materialErr)
	assert.Zero(t, creates.Load(), "另一 Token 也不能在相同库绕过未知创建保护")
	var storedAttempt model.VideoAssetCreationAttempt
	require.NoError(t, model.DB.Where("id = ?", attempt.ID).First(&storedAttempt).Error)
	assert.Equal(t, model.VideoAssetCreationStatusUnknown, storedAttempt.Status)
	var attempts int64
	require.NoError(t, model.DB.Model(&model.VideoAssetCreationAttempt{}).Count(&attempts).Error)
	assert.EqualValues(t, 1, attempts, "被拦截的任务不能生成第二次创建尝试")
}

// 回归保护：首次创建响应晚于查询占位时，仍可续查原素材到激活。
func TestTaskAssetTransferInitialCreateLateResponse(t *testing.T) {
	for _, startAfterSnapshot := range []bool{false, true} {
		t.Run(fmt.Sprint(startAfterSnapshot), func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			var creates, queries atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/late-upstream" {
					queries.Add(1)
					_, _ = w.Write([]byte(`{"id":"late-upstream","status":"Active"}`))
					return
				}
				creates.Add(1)
				http.NotFound(w, r)
			}))
			t.Cleanup(server.Close)
			insertUnifiedTurboChannel(t, 9631, server.URL, "default", false)
			channel, err := model.GetChannelById(9631, true)
			require.NoError(t, err)
			library, err := resolveVideoMaterialLibrary(channel, turboVideoMaterialAdapter{})
			require.NoError(t, err)
			source := &model.VideoAsset{PublicAssetID: "asset-late-create", UserID: 7, TokenID: 9632,
				ChannelID: channel.Id, Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image", Status: "pending",
				MaterialLibraryID: library.record.ID, MaterialLibraryKey: library.key, SourceURL: "https://cdn.example.com/source.png"}
			require.NoError(t, model.InsertVideoAsset(source))
			if startAfterSnapshot {
				_, err := model.EnsureVideoAssetPrimarySnapshot(source)
				require.NoError(t, err)
			}
			attempt := &model.VideoAssetCreationAttempt{PublicAssetID: source.PublicAssetID, SourceVideoAssetID: source.ID,
				TargetTokenID: source.TokenID, ChannelID: channel.Id, Provider: source.Provider, MaterialLibraryID: library.record.ID,
				Operation: model.VideoAssetCreationOperationCreate}
			started, err := model.StartVideoAssetCreationAttempt(attempt, "", 0)
			require.NoError(t, err)
			require.True(t, started)
			_, materialErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, source.TokenID, channel.Id, []*model.VideoAsset{source}, "late-before-response")
			require.NotNil(t, materialErr)
			assert.Equal(t, "asset_repair_in_progress", materialErr.Code)
			placeholder, found, err := model.GetVideoAssetBinding(source.PublicAssetID, source.TokenID, library.key)
			require.NoError(t, err)
			require.True(t, found)
			_, claimed, err := model.ClaimVideoAssetBinding(placeholder.ID, channel.Id, source.Provider, "other-worker", common.GetTimestamp()+60, placeholder.BindingVersion)
			require.NoError(t, err)
			assert.False(t, claimed, "模型层也必须拒绝把首次创建占位当成新创建")

			// 模拟原请求稍晚返回 Processing；补齐占位后仍应查询上游确认 Active。
			source, found, err = model.GetVideoAssetByTokenAndPublicID(source.TokenID, source.PublicAssetID)
			require.NoError(t, err)
			require.True(t, found)
			binding := &videoMaterialAssetBinding{UpstreamAssetID: "late-upstream", UpstreamAssetURL: "asset://late-upstream", Status: "pending"}
			require.NoError(t, applyUnifiedVideoMaterialBinding(context.Background(), source, binding, ""))
			_, err = registerPrimaryVideoAssetBinding(context.Background(), channel, turboVideoMaterialAdapter{}, source)
			require.NoError(t, err)
			replacements, materialErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, source.TokenID, channel.Id, []*model.VideoAsset{source}, "late-after-response")
			require.Nil(t, materialErr)
			assert.Equal(t, "asset://late-upstream", replacements[source.PublicAssetID])
			assert.Zero(t, creates.Load(), "全过程只续查原来的创建，不能补发 POST")
			assert.Positive(t, queries.Load())
			var storedAttempt model.VideoAssetCreationAttempt
			require.NoError(t, model.DB.Where("id = ?", attempt.ID).First(&storedAttempt).Error)
			assert.Equal(t, model.VideoAssetCreationStatusActive, storedAttempt.Status)
		})
	}
}

// 回归保护：一次请求内的两次明确限流，不应永久封死后续请求。
func TestTaskAssetTransferRecoversAfterConfirmedRateLimit(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var creates atomic.Int32
	var throttled atomic.Bool
	throttled.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets" {
			creates.Add(1)
			if throttled.Load() {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":{"code":"QuotaWriteQPMExceeded","message":"rate limited"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"recovered-asset","status":"Active"}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	insertUnifiedTurboChannel(t, 9611, server.URL, "default", false)
	source := &model.VideoAsset{PublicAssetID: "asset-review-rate-limit", UserID: 7, TokenID: 9612,
		ChannelID: 9613, Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image", Status: model.VideoAssetStatusCompleted,
		SourceURL: "https://cdn.example.com/source.png", UpstreamAssetID: "original-asset"}
	_, firstErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 9614, 9611, []*model.VideoAsset{source}, "review-rate-limit-first")
	require.NotNil(t, firstErr)
	require.EqualValues(t, 2, creates.Load())
	var rejected model.VideoAssetBinding
	require.NoError(t, model.DB.Where("source_asset_id = ? and target_token_id = ?", source.PublicAssetID, 9614).First(&rejected).Error)
	assert.Equal(t, model.VideoAssetBindingStatusStale, rejected.Status)
	var rejectedAttempt model.VideoAssetCreationAttempt
	require.NoError(t, model.DB.Where("id = ?", rejected.CreationAttemptID).First(&rejectedAttempt).Error)
	assert.Equal(t, model.VideoAssetCreationStatusFailed, rejectedAttempt.Status, "可重试资格不能抹掉本次创建失败记录")
	throttled.Store(false)
	_, nextErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 9614, 9611, []*model.VideoAsset{source}, "review-rate-limit-next")
	assert.Nil(t, nextErr, "上游解除限流后的新请求应能恢复")
	assert.EqualValues(t, 3, creates.Load(), "后续独立请求应允许重新创建明确被拒绝的素材")
}

// 回归保护：明确限流与无 ID 的未知结果允许恢复，处理超时和业务失败终态不能盲目重新创建。
func TestTaskAssetTransferRetryableFailureAndTerminalStates(t *testing.T) {
	for _, test := range []struct {
		name      string
		status    string
		code      string
		candidate string
		wantRetry bool
	}{
		{name: "retryable_rejection", status: model.VideoAssetBindingStatusStale, wantRetry: true},
		{name: "legacy_rate_limit", status: model.VideoAssetBindingStatusFailed, code: "QuotaWriteQPMExceeded", wantRetry: true},
		{name: "processing_timeout", status: model.VideoAssetBindingStatusFailed, code: model.VideoAssetErrorPollTimeout},
		{name: "unknown_result", status: model.VideoAssetBindingStatusUnknown, code: "QuotaWriteQPMExceeded", wantRetry: true},
		{name: "failed_candidate", status: model.VideoAssetBindingStatusFailed, code: "QuotaWriteQPMExceeded", candidate: "failed-upstream"},
		{name: "unexplained_processing_failure", status: model.VideoAssetBindingStatusFailed, code: "asset_processing_failed", wantRetry: true},
		{name: "other_failure", status: model.VideoAssetBindingStatusFailed, code: "InvalidParameter"},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			var creates atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets" {
					creates.Add(1)
				}
				_, _ = w.Write([]byte(`{"id":"recovered-asset","status":"Active"}`))
			}))
			t.Cleanup(server.Close)
			insertUnifiedTurboChannel(t, 9641, server.URL, "default", false)
			insertUnifiedTurboChannel(t, 9642, server.URL, "default", false)
			sourceChannel, err := model.GetChannelById(9641, true)
			require.NoError(t, err)
			sourceLibrary, err := resolveVideoMaterialLibrary(sourceChannel, turboVideoMaterialAdapter{})
			require.NoError(t, err)
			targetChannel, err := model.GetChannelById(9642, true)
			require.NoError(t, err)
			targetLibrary, err := resolveVideoMaterialLibrary(targetChannel, turboVideoMaterialAdapter{})
			require.NoError(t, err)
			source := &model.VideoAsset{PublicAssetID: "asset-terminal-guard", UserID: 7, TokenID: 9643,
				ChannelID: sourceChannel.Id, Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image", Status: model.VideoAssetStatusCompleted,
				MaterialLibraryID: sourceLibrary.record.ID, MaterialLibraryKey: sourceLibrary.key, UpstreamAssetID: "source-upstream",
				SourceURL: "https://cdn.example.com/source.png"}
			require.NoError(t, model.InsertVideoAsset(source))
			target := &model.VideoAssetBinding{SourceAssetID: source.PublicAssetID, TargetTokenID: source.TokenID,
				TargetChannelID: targetChannel.Id, Provider: source.Provider, MaterialLibraryID: targetLibrary.record.ID,
				LibraryKey: targetLibrary.key, Status: test.status, ErrorCode: test.code, UpstreamAssetID: test.candidate}
			require.NoError(t, model.InsertVideoAssetBinding(target))
			record, getErr := GetUnifiedVideoAssetForUnifiedAPI(newUnifiedVideoMaterialTestContext(t, source.TokenID, "default"), source.PublicAssetID, "")
			if test.wantRetry {
				require.Nil(t, getErr)
				require.NotNil(t, record)
				assert.Equal(t, model.VideoAssetStatusCompleted, record.Asset.Status)
				assert.EqualValues(t, 1, creates.Load(), "GetAsset 同样可以恢复明确拒绝的创建")
			} else {
				require.Nil(t, getErr)
				require.NotNil(t, record)
				assert.Equal(t, model.VideoAssetBindingStatusFailed, record.Asset.Status)
			}
			_, taskErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, source.TokenID, targetChannel.Id, []*model.VideoAsset{source}, "terminal-task")
			if test.wantRetry {
				require.Nil(t, taskErr)
				assert.EqualValues(t, 1, creates.Load(), "后续任务应复用查询已经激活的绑定")
			} else {
				require.NotNil(t, taskErr)
				assert.Zero(t, creates.Load(), "终态或结果未知不能因新增重试逻辑再次创建")
			}
		})
	}
}

// TestTaskAssetTransferRetriesUnknownCreate 验证真实 502 的恢复、30 秒总预算及素材失败日志独立留存。
func TestTaskAssetTransferRetriesUnknownCreate(t *testing.T) {
	for _, scenario := range []string{"same_request", "next_request"} {
		t.Run(scenario, func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "asset-owner"}).Error)
			var creates, queries atomic.Int32
			var unavailable atomic.Bool
			unavailable.Store(scenario == "next_request")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Query().Get("Action") {
				case "CreateAssetGroup":
					_, _ = io.WriteString(w, `{"Result":{"Id":"target-group"}}`)
				case "CreateAsset":
					if creates.Add(1) == 1 || unavailable.Load() {
						w.WriteHeader(http.StatusBadGateway)
						_, _ = io.WriteString(w, `{"ResponseMetadata":{"RequestId":"upstream-create-failed","Error":{"Code":"InternalError","Message":"Asset processing failed"}}}`)
						return
					}
					_, _ = io.WriteString(w, `{"Result":{"Id":"recovered-upstream"}}`)
				case "GetAsset":
					queries.Add(1)
					_, _ = io.WriteString(w, `{"Result":{"Id":"recovered-upstream","Status":"Active"}}`)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			insertVVDanceAssetTestChannel(t, 9661, server.URL, "default", common.ChannelStatusEnabled)
			source := &model.VideoAsset{PublicAssetID: "asset-unknown-recovery", UserID: 7, TokenID: 9662, ChannelID: 9663,
				Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image", Status: model.VideoAssetStatusCompleted,
				SourceURL: "https://cdn.example.com/reference.png", UpstreamAssetID: "original-upstream"}
			requestID := "request-unknown-" + scenario
			ctx := context.WithValue(context.Background(), common.RequestIdKey, requestID)
			firstCtx := ctx
			if scenario == "next_request" {
				// 缩短请求预算模拟依赖持续故障；生产仍共用现有 30 秒期限。
				var cancel context.CancelFunc
				firstCtx, cancel = context.WithTimeout(ctx, 2200*time.Millisecond)
				t.Cleanup(cancel)
			}
			replacements, materialErr := ReuploadUnifiedVideoAssetsForTask(firstCtx, 7, 9664, 9661, []*model.VideoAsset{source}, requestID)
			failedCreates := creates.Load() - 1
			if scenario == "next_request" {
				require.NotNil(t, materialErr)
				assert.Equal(t, http.StatusTooManyRequests, materialErr.StatusCode)
				assert.Equal(t, "asset_repair_in_progress", materialErr.Code)
				assert.True(t, materialErr.AutomaticReupload)
				assert.Nil(t, replacements)
				failedCreates = creates.Load()
				assert.Greater(t, failedCreates, int32(1), "预算内应重试真实失败")
				unavailable.Store(false)
				ctx = context.WithValue(context.Background(), common.RequestIdKey, requestID+"-next")
				replacements, materialErr = ReuploadUnifiedVideoAssetsForTask(ctx, 7, 9664, 9661, []*model.VideoAsset{source}, requestID+"-next")
			}
			require.Nil(t, materialErr)
			assert.Equal(t, "asset://recovered-upstream", replacements[source.PublicAssetID])
			assert.Equal(t, failedCreates+1, creates.Load(), "恢复后只多创建一个成功候选")
			beforeReuse := creates.Load()
			_, materialErr = ReuploadUnifiedVideoAssetsForTask(ctx, 7, 9664, 9661, []*model.VideoAsset{source}, requestID+"-reuse")
			require.Nil(t, materialErr)
			assert.Equal(t, beforeReuse, creates.Load(), "有上游 ID 后后续提交必须查询复用")
			assert.Positive(t, queries.Load())
			var attempts []model.VideoAssetCreationAttempt
			require.NoError(t, model.DB.Where("public_asset_id = ?", source.PublicAssetID).Order("id").Find(&attempts).Error)
			require.Len(t, attempts, int(failedCreates)+1)
			for _, attempt := range attempts[:len(attempts)-1] {
				assert.Equal(t, model.VideoAssetCreationStatusUnknown, attempt.Status)
				assert.Equal(t, "InternalError", attempt.ErrorCode)
			}
			assert.Equal(t, model.VideoAssetCreationStatusActive, attempts[len(attempts)-1].Status)
			require.Eventually(t, func() bool {
				var logs []model.VideoMaterialLog
				if err := model.LOG_DB.Where("public_asset_id = ? and status_code = ?", source.PublicAssetID, http.StatusBadGateway).Find(&logs).Error; err != nil || len(logs) != int(failedCreates) {
					return false
				}
				for _, entry := range logs {
					if entry.ErrorCode != "InternalError" || entry.ErrorMessage != "Asset processing failed" || entry.Username != "asset-owner" {
						return false
					}
				}
				return true
			}, 2*time.Second, 10*time.Millisecond, "每次真实 502 都应保留独立素材日志，不能被重试或成功覆盖")
		})
	}
}

// TestTaskAssetTransferUnknownCandidateOnlyQueries 验证已保存 ID 的未知结果只续查，并阻止旧持有者回写。
func TestTaskAssetTransferUnknownCandidateOnlyQueries(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var queries, creates atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			creates.Add(1)
			http.NotFound(w, r)
			return
		}
		queries.Add(1)
		_, _ = io.WriteString(w, `{"id":"saved-candidate","status":"Active"}`)
	}))
	t.Cleanup(server.Close)
	insertUnifiedTurboChannel(t, 9671, server.URL, "default", false)
	channel, err := model.GetChannelById(9671, true)
	require.NoError(t, err)
	library, err := resolveVideoMaterialLibrary(channel, turboVideoMaterialAdapter{})
	require.NoError(t, err)
	source := &model.VideoAsset{PublicAssetID: "asset-known-unknown", UserID: 7, TokenID: 9672, ChannelID: 9673,
		Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image", Status: model.VideoAssetStatusCompleted}
	cached := &model.VideoAssetBinding{SourceAssetID: source.PublicAssetID, TargetTokenID: 9674, LibraryKey: library.key,
		MaterialLibraryID: library.record.ID, TargetChannelID: channel.Id, Provider: source.Provider}
	require.NoError(t, model.InsertVideoAssetBinding(cached))
	cached, claimed, err := model.ClaimVideoAssetBinding(cached.ID, channel.Id, source.Provider, "old-owner", common.GetTimestamp()+60, cached.BindingVersion)
	require.NoError(t, err)
	require.True(t, claimed)
	attempt := &model.VideoAssetCreationAttempt{PublicAssetID: source.PublicAssetID, BindingID: cached.ID, TargetTokenID: cached.TargetTokenID,
		MaterialLibraryID: library.record.ID, ChannelID: channel.Id, Provider: source.Provider, Operation: model.VideoAssetCreationOperationTransfer}
	started, err := model.StartVideoAssetCreationAttempt(attempt, "old-owner", 0)
	require.NoError(t, err)
	require.True(t, started)
	saved, err := model.SaveVideoAssetBindingCandidate(cached.ID, "old-owner", "", "saved-candidate", "asset://saved-candidate", "", "", "", 0)
	require.NoError(t, err)
	require.True(t, saved)
	failed, err := model.FailVideoAssetBinding(cached.ID, "old-owner", model.VideoAssetBindingStatusUnknown, "InternalError", "unknown result", false)
	require.NoError(t, err)
	require.True(t, failed)
	stale, found, err := model.GetVideoAssetBinding(source.PublicAssetID, cached.TargetTokenID, library.key)
	require.NoError(t, err)
	require.True(t, found)
	_, materialErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, cached.TargetTokenID, channel.Id, []*model.VideoAsset{source}, "resume-known-candidate")
	require.Nil(t, materialErr)
	assert.Zero(t, creates.Load())
	assert.Positive(t, queries.Load())
	recovered, err := model.RecoverUnknownVideoAssetBinding(stale)
	require.NoError(t, err)
	assert.False(t, recovered, "陈旧恢复请求不能改变已经激活的绑定")
	failed, err = model.FailVideoAssetBinding(cached.ID, "old-owner", model.VideoAssetBindingStatusUnknown, "late_error", "late failure", false)
	require.NoError(t, err)
	assert.False(t, failed, "旧持有者迟到响应不能覆盖激活结果")
	var attempts []model.VideoAssetCreationAttempt
	require.NoError(t, model.DB.Where("public_asset_id = ?", source.PublicAssetID).Find(&attempts).Error)
	require.Len(t, attempts, 1, "续查不能生成新的创建历史")
	assert.Equal(t, model.VideoAssetCreationStatusActive, attempts[0].Status)
	assert.Positive(t, attempts[0].FirstActiveAt)
	assert.Empty(t, attempts[0].ErrorCode)
}

// TestTaskAssetTransferRecoversUnknownGroups 验证普通组与内部兜底组都不会被一次未知结果永久锁死。
func TestTaskAssetTransferRecoversUnknownGroups(t *testing.T) {
	for _, scenario := range []string{"group_binding", "fallback_group", "expired_fallback_lease"} {
		t.Run(scenario, func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			var creates atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "CreateAssetGroup", r.URL.Query().Get("Action"))
				w.Header().Set("Content-Type", "application/json")
				if creates.Add(1) == 1 {
					w.WriteHeader(http.StatusBadGateway)
					_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"InternalError","Message":"group creation failed"}}}`)
					return
				}
				_, _ = io.WriteString(w, `{"Result":{"Id":"recovered-group"}}`)
			}))
			t.Cleanup(server.Close)
			useSeedanceBearerMaterialTestClient(t, server)
			insertUnifiedSeedanceBearerChannel(t, 9681, server.URL, "default")
			channel, err := model.GetChannelById(9681, true)
			require.NoError(t, err)
			adapter := seedanceBearerVideoMaterialAdapter{}
			library, err := resolveVideoMaterialLibrary(channel, adapter)
			require.NoError(t, err)
			if scenario == "group_binding" {
				group := &model.VideoAssetGroup{PublicGroupID: "group-unknown-recovery", UserID: 7, TokenID: 9682,
					ChannelID: 9683, Provider: adapter.Provider(), Name: "reference", GroupType: model.VideoAssetGroupTypeAIGC, Status: model.VideoAssetGroupStatusActive}
				require.NoError(t, model.InsertVideoAssetGroup(group))
				_, firstErr := ensureTaskVideoAssetGroupBinding(context.Background(), channel, adapter, group, library, "group-first")
				require.NotNil(t, firstErr)
				assert.Equal(t, http.StatusBadGateway, firstErr.StatusCode)
				unknown, found, err := model.GetVideoAssetGroupMaterialBinding(group.ID, library.key)
				require.NoError(t, err)
				require.True(t, found)
				require.Equal(t, model.VideoAssetGroupBindingStatusUnknown, unknown.Status)
				groupID, nextErr := ensureTaskVideoAssetGroupBinding(context.Background(), channel, adapter, group, library, "group-next")
				require.Nil(t, nextErr)
				assert.Equal(t, "recovered-group", groupID)
				recovered, err := model.RecoverUnknownVideoAssetGroupMaterialBinding(unknown)
				require.NoError(t, err)
				assert.False(t, recovered, "迟到恢复不能覆盖已经完成的新绑定")
			} else {
				if scenario == "expired_fallback_lease" {
					fallback := &model.VideoAssetFallbackGroup{TokenID: 9682, Provider: adapter.Provider(), LibraryKey: library.key, ChannelID: channel.Id}
					require.NoError(t, model.InsertVideoAssetFallbackGroup(fallback))
					_, claimed, err := model.ClaimVideoAssetFallbackGroupCreation(fallback.ID, "expired-owner", common.GetTimestamp()+30)
					require.NoError(t, err)
					require.True(t, claimed)
					require.NoError(t, model.DB.Model(fallback).Update("create_lease_until", common.GetTimestamp()-1).Error)
				}
				_, firstErr := adapter.EnsureFallbackAssetGroup(context.Background(), channel, 9682)
				require.NotNil(t, firstErr)
				assert.True(t, firstErr.OutcomeUnknown)
				unknown, found, err := model.GetVideoAssetFallbackGroup(9682, adapter.Provider(), library.key)
				require.NoError(t, err)
				require.True(t, found)
				require.Equal(t, model.VideoAssetFallbackGroupStatusUnknown, unknown.Status)
				groupID, nextErr := adapter.EnsureFallbackAssetGroup(context.Background(), channel, 9682)
				require.Nil(t, nextErr)
				assert.Equal(t, "recovered-group", groupID)
				recovered, err := model.RecoverUnknownVideoAssetFallbackGroup(unknown)
				require.NoError(t, err)
				assert.False(t, recovered)
				failed, err := model.FailVideoAssetFallbackGroupCreation(unknown.ID, "expired-owner", model.VideoAssetFallbackGroupStatusUnknown, "late failure")
				require.NoError(t, err)
				assert.False(t, failed, "过期持有者不能覆盖新组")
			}
			assert.EqualValues(t, 2, creates.Load())
		})
	}
}

// 回归保护：库标识升级不能被误认为凭证变更，阻断原渠道详情地址兜底。
func TestTaskAssetTransferLegacyLibrarySourceURLFallback(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var queries atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries.Add(1)
		_, _ = w.Write([]byte(`{"id":"original-asset","status":"Active","url":"https://cdn.example.com/fresh.png"}`))
	}))
	t.Cleanup(server.Close)
	insertUnifiedTurboChannel(t, 9621, server.URL, "default", false)
	channel, err := model.GetChannelById(9621, true)
	require.NoError(t, err)
	adapter := turboVideoMaterialAdapter{}
	library, err := resolveVideoMaterialLibrary(channel, adapter)
	require.NoError(t, err)
	legacyKey, err := materialLibraryIdentity(adapter.Provider(), "physical", library.record.CompatibilityHash)
	require.NoError(t, err)
	source := &model.VideoAsset{PublicAssetID: "asset-review-source-url", ChannelID: channel.Id, Provider: adapter.Provider(),
		Status: model.VideoAssetStatusCompleted, MaterialLibraryKey: legacyKey, UpstreamAssetID: "original-asset",
		SourceURL: "https://cdn.example.com/expired.png"}
	for _, test := range []struct {
		name       string
		libraryKey string
		key        string
		disabled   bool
		allowed    bool
	}{
		{name: "legacy_identity", libraryKey: legacyKey, key: channel.Key, allowed: true},
		{name: "current_identity", libraryKey: library.key, key: channel.Key, allowed: true},
		{name: "credentials_changed", libraryKey: legacyKey, key: "different-key"},
		{name: "different_library", libraryKey: "different-library", key: channel.Key},
		{name: "source_disabled", libraryKey: legacyKey, key: channel.Key, disabled: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			status := common.ChannelStatusEnabled
			if test.disabled {
				status = common.ChannelStatusManuallyDisabled
			}
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).Updates(map[string]any{"key": test.key, "status": status}).Error)
			source.MaterialLibraryKey = test.libraryKey
			before := queries.Load()
			result, materialErr := refreshTaskVideoAssetSourceURL(context.Background(), source, channel.Id+1)
			if test.allowed {
				require.Nil(t, materialErr)
				assert.Equal(t, "https://cdn.example.com/fresh.png", result)
				assert.Equal(t, before+1, queries.Load())
			} else {
				require.NotNil(t, materialErr)
				assert.Equal(t, before, queries.Load(), "凭证变更或渠道禁用后不能查询旧素材 ID")
			}
			assert.Equal(t, "https://cdn.example.com/expired.png", source.SourceURL, "兜底不能改写用户原始 URL")
		})
	}
}

// 回归保护：近期已确认 Active 的绑定直接复用，过期或时钟异常的验证记录仍查询上游。
func TestTaskAssetTransferReusesFreshActiveBinding(t *testing.T) {
	for _, test := range []struct {
		name        string
		sameToken   bool
		age         time.Duration
		wantQueries int32
		touchRace   bool
	}{
		{name: "cross_token_fresh", age: time.Hour},
		{name: "same_token_fresh", sameToken: true, age: time.Hour},
		{name: "same_token_concurrent_binding_update", sameToken: true, age: time.Hour, touchRace: true},
		{name: "expired", age: 13 * time.Hour, wantQueries: 1},
		{name: "future_verification", age: -time.Hour, wantQueries: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			var queries, creates atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/assets/fresh-upstream" {
					creates.Add(1)
					http.Error(w, "unexpected upstream write", http.StatusBadRequest)
					return
				}
				queries.Add(1)
				_, _ = io.WriteString(w, `{"id":"fresh-upstream","status":"Active"}`)
			}))
			t.Cleanup(server.Close)
			insertUnifiedTurboChannel(t, 9901, server.URL, "default", false)
			channel, err := model.GetChannelById(9901, true)
			require.NoError(t, err)
			library, err := resolveVideoMaterialLibrary(channel, turboVideoMaterialAdapter{})
			require.NoError(t, err)
			now := common.GetTimestamp()
			source := &model.VideoAsset{PublicAssetID: "asset-fresh-binding", UserID: 7, TokenID: 9902,
				ChannelID: 9903, Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image",
				Status: model.VideoAssetStatusCompleted, SourceURL: "https://cdn.example.com/reference.png"}
			if test.sameToken {
				source.TokenID, source.ChannelID = 9904, channel.Id
				source.MaterialLibraryID, source.MaterialLibraryKey = library.record.ID, library.key
				source.UpstreamAssetID, source.UpstreamAssetURL = "fresh-upstream", "asset://fresh-upstream"
				require.NoError(t, model.InsertVideoAsset(source))
			}
			binding := &model.VideoAssetBinding{SourceAssetID: source.PublicAssetID, TargetTokenID: 9904,
				LibraryKey: library.key, MaterialLibraryID: library.record.ID, TargetChannelID: channel.Id,
				Provider: source.Provider, Status: model.VideoAssetBindingStatusActive, UpstreamAssetID: "fresh-upstream",
				UpstreamAssetURL: "asset://fresh-upstream", LastVerifiedAt: now - int64(test.age/time.Second), LastUsedAt: now - 3600}
			require.NoError(t, model.InsertVideoAssetBinding(binding))

			if test.touchRace {
				const callback = "test:concurrent_asset_binding_update"
				changed := false
				require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
					updates, _ := tx.Statement.Dest.(map[string]any)
					if _, touching := updates["last_used_at"]; changed || tx.Statement.Table != "video_asset_bindings" || !touching {
						return
					}
					changed = true
					// 在触碰旧版本前模拟另一个请求更新绑定，无需依赖执行时序。
					err := tx.Session(&gorm.Session{NewDB: true}).Exec(
						"UPDATE video_asset_bindings SET binding_version = binding_version + 1 WHERE id = ?", binding.ID,
					).Error
					if err != nil {
						tx.AddError(err)
					}
				}))
				t.Cleanup(func() { require.NoError(t, model.DB.Callback().Update().Remove(callback)) })
			}

			replacements, materialErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 9904, channel.Id,
				[]*model.VideoAsset{source}, "request-fresh-binding")

			require.Nil(t, materialErr)
			assert.Equal(t, map[string]string{source.PublicAssetID: "asset://fresh-upstream"}, replacements)
			assert.Equal(t, test.wantQueries, queries.Load())
			assert.Zero(t, creates.Load())
			stored, found, err := model.GetVideoAssetBinding(source.PublicAssetID, 9904, library.key)
			require.NoError(t, err)
			require.True(t, found)
			assert.GreaterOrEqual(t, stored.LastUsedAt, now)
			if test.touchRace {
				assert.Equal(t, binding.BindingVersion+1, stored.BindingVersion)
			}
			if test.wantQueries == 0 {
				assert.Equal(t, binding.LastVerifiedAt, stored.LastVerifiedAt, "缓存命中不能延长上游确认的有效期")
			}
		})
	}
}

// 回归保护：历史 Failed 但无明确原因的绑定可基于原始 URL 重建一次，不再永久阻断任务。
func TestTaskAssetTransferRecoversUnexplainedProcessingFailure(t *testing.T) {
	for _, test := range []struct {
		name         string
		initialState string
		createFails  bool
	}{
		{name: "historical_failed", initialState: model.VideoAssetBindingStatusFailed},
		{name: "pending_candidate", initialState: model.VideoAssetBindingStatusPending},
		{name: "active_candidate", initialState: model.VideoAssetBindingStatusActive},
		{name: "failed_retry_stops", initialState: model.VideoAssetBindingStatusFailed, createFails: true},
		{name: "pending_retry_stops", initialState: model.VideoAssetBindingStatusPending, createFails: true},
		{name: "active_retry_stops", initialState: model.VideoAssetBindingStatusActive, createFails: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			var creates atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/failed-candidate" {
					_, _ = io.WriteString(w, `{"id":"failed-candidate","status":"Failed"}`)
					return
				}
				if r.Method != http.MethodPost || r.URL.Path != "/api/v1/assets" {
					http.NotFound(w, r)
					return
				}
				creates.Add(1)
				status := "Active"
				if test.createFails {
					status = "Failed"
				}
				_, _ = fmt.Fprintf(w, `{"id":"recovered-processing-failure","status":%q}`, status)
			}))
			t.Cleanup(server.Close)
			insertUnifiedTurboChannel(t, 9911, server.URL, "default", false)
			channel, err := model.GetChannelById(9911, true)
			require.NoError(t, err)
			library, err := resolveVideoMaterialLibrary(channel, turboVideoMaterialAdapter{})
			require.NoError(t, err)
			source := &model.VideoAsset{PublicAssetID: "asset-processing-failure", UserID: 7, TokenID: 9912,
				ChannelID: 9913, Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image",
				Status: model.VideoAssetStatusCompleted, SourceURL: "https://cdn.example.com/reference.png"}
			binding := &model.VideoAssetBinding{SourceAssetID: source.PublicAssetID, TargetTokenID: 9914,
				LibraryKey: library.key, MaterialLibraryID: library.record.ID, TargetChannelID: channel.Id,
				Provider: source.Provider, Status: test.initialState,
				ErrorCode: "asset_processing_failed", Error: "asset processing failed"}
			if test.initialState != model.VideoAssetBindingStatusFailed {
				binding.UpstreamAssetID, binding.UpstreamAssetURL = "failed-candidate", "asset://failed-candidate"
				binding.ErrorCode, binding.Error = "", ""
			}
			require.NoError(t, model.InsertVideoAssetBinding(binding))

			replacements, materialErr := ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 9914, channel.Id,
				[]*model.VideoAsset{source}, "request-processing-failure")

			assert.EqualValues(t, 1, creates.Load(), "旧候选明确失败后最多重新创建一次")
			stored, found, err := model.GetVideoAssetBinding(source.PublicAssetID, 9914, library.key)
			require.NoError(t, err)
			require.True(t, found)
			if test.createFails {
				require.NotNil(t, materialErr)
				assert.Empty(t, replacements)
				assert.Equal(t, model.VideoAssetBindingStatusStale, stored.Status)
				return
			}
			require.Nil(t, materialErr)
			assert.Equal(t, map[string]string{source.PublicAssetID: "asset://recovered-processing-failure"}, replacements)
			assert.Equal(t, model.VideoAssetBindingStatusActive, stored.Status)
		})
	}
}
