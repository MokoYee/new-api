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
package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// TestVideoTaskTargetBindingIgnoresOldPrimaryState 覆盖选路后才检查就绪状态，以及相同渠道凭证变更。
func TestVideoTaskTargetBindingIgnoresOldPrimaryState(t *testing.T) {
	for _, tc := range []struct {
		name, status string
	}{
		{"lower_priority", model.VideoAssetStatusCompleted},
		{"disabled_pending", model.VideoAssetBindingStatusPending},
		{"removed_failed", model.VideoAssetBindingStatusFailed},
		{"token_group_changed", model.VideoAssetBindingStatusPending},
		{"credentials_changed", model.VideoAssetStatusCompleted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupVideoAssetResolveTestDB(t)
			const modelName = "seedance-video"
			var creates, oldQueries atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.URL.Path {
				case "POST /api/v1/assets":
					creates.Add(1)
					_, _ = io.WriteString(w, `{"id":"new-library-asset","status":"Active"}`)
				case "GET /api/v1/assets/new-library-asset":
					_, _ = io.WriteString(w, `{"id":"new-library-asset","status":"Active"}`)
				default:
					oldQueries.Add(1)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			insertVideoAssetResolveChannel(t, 7101, "default", modelName)
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 7101).Updates(map[string]any{
				"type": constant.ChannelTypeTurboVideo, "setting": `{"asset_base_url":"` + server.URL + `"}`,
			}).Error)
			source := &model.VideoAsset{
				PublicAssetID: "asset-route-review", UserID: 7, TokenID: 8, ChannelID: 7101,
				Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image", Status: tc.status,
				UpstreamAssetID: "old-library-asset", UpstreamAssetURL: "asset://old-library-asset",
				SourceURL: "https://cdn.example.com/reference.png",
			}
			require.NoError(t, model.InsertVideoAsset(source))
			require.Nil(t, service.TouchUnifiedVideoAssetsForTask(context.Background(), 7101, []*model.VideoAsset{source}))
			targetID, usingGroup := 7102, "default"
			if tc.name == "credentials_changed" {
				targetID = 7101
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", targetID).Update("key", "new-library-key").Error)
			} else {
				if tc.name == "token_group_changed" {
					usingGroup = "new-group"
				}
				insertVideoAssetResolveChannel(t, targetID, usingGroup, modelName)
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", targetID).Updates(map[string]any{
					"type": constant.ChannelTypeTurboVideo, "setting": `{"asset_base_url":"` + server.URL + `"}`, "priority": 100,
				}).Error)
				require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", targetID).Update("priority", 100).Error)
			}
			switch tc.name {
			case "disabled_pending":
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 7101).Update("status", common.ChannelStatusManuallyDisabled).Error)
				require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", 7101).Update("enabled", false).Error)
			case "removed_failed":
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 7101).Update("group", "retired").Error)
				require.NoError(t, model.DB.Where("channel_id = ?", 7101).Delete(&model.Ability{}).Error)
			}
			// 连续两次提交都确认目标绑定，只创建一次；旧渠道的状态不再产生本地拦截。
			for range 2 {
				ctx := newVideoAssetResolveContext(t, `{"model":"seedance-video","content":[{"type":"image_url","image_url":{"url":"asset://asset-route-review"}}]}`)
				ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
				common.SetContextKey(ctx, constant.ContextKeyUsingGroup, usingGroup)
				info := &relaycommon.RelayInfo{OriginModelName: modelName}
				require.Nil(t, resolveVideoAssetsForTask(ctx, info))
				assert.Equal(t, targetID, info.LockedChannel.(*model.Channel).Id)
				assert.Contains(t, readVideoAssetResolveBody(t, ctx), "asset://new-library-asset")
			}
			assert.Zero(t, oldQueries.Load())
			assert.EqualValues(t, 1, creates.Load())
			var bindings []model.VideoAssetBinding
			require.NoError(t, model.DB.Where("source_asset_id = ?", source.PublicAssetID).Order("id").Find(&bindings).Error)
			require.Len(t, bindings, 2)
			assert.False(t, bindings[0].IsPrimary)
			assert.True(t, bindings[1].IsPrimary)
			assert.Equal(t, "old-library-asset", bindings[0].UpstreamAssetID)
			stored, found, err := model.GetVideoAssetByTokenAndPublicID(8, source.PublicAssetID)
			require.NoError(t, err)
			require.True(t, found)
			assert.Equal(t, targetID, stored.ChannelID)
			assert.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
		})
	}
}

// TestVideoTaskTransferQueryFailureResumesSavedCandidate 覆盖创建成功、查询超时、本地 409 后的两种恢复入口。
func TestVideoTaskTransferQueryFailureResumesSavedCandidate(t *testing.T) {
	for _, resumeWith := range []string{"get_asset", "video_task"} {
		t.Run(resumeWith, func(t *testing.T) {
			setupVideoAssetResolveTestDB(t)
			const modelName = "seedance-video"
			var creates, oldQueries, candidateQueries atomic.Int32
			var queryFails atomic.Bool
			queryFails.Store(true)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.URL.Path {
				case "POST /api/v1/assets":
					creates.Add(1)
					_, _ = io.WriteString(w, `{"id":"saved-candidate","status":"Processing"}`)
				case "GET /api/v1/assets/saved-candidate":
					candidateQueries.Add(1)
					if queryFails.Load() {
						w.WriteHeader(http.StatusGatewayTimeout)
						_, _ = io.WriteString(w, `{"error":{"message":"upstream timeout"}}`)
						return
					}
					_, _ = io.WriteString(w, `{"id":"saved-candidate","status":"Active"}`)
				default:
					oldQueries.Add(1)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			for _, id := range []int{7201, 7202} {
				insertVideoAssetResolveChannel(t, id, "default", modelName)
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", id).Updates(map[string]any{
					"type": constant.ChannelTypeTurboVideo, "setting": `{"asset_base_url":"` + server.URL + `"}`, "priority": id,
				}).Error)
				require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", id).Update("priority", id).Error)
			}
			source := &model.VideoAsset{PublicAssetID: "asset-resume-review", UserID: 7, TokenID: 8, ChannelID: 7201,
				Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image", Status: model.VideoAssetStatusCompleted,
				UpstreamAssetID: "old-asset", UpstreamAssetURL: "asset://old-asset", SourceURL: "https://cdn.example.com/reference.png"}
			require.NoError(t, model.InsertVideoAsset(source))
			body := `{"model":"seedance-video","content":[{"type":"image_url","image_url":{"url":"asset://asset-resume-review"}}]}`
			ctx := newVideoAssetResolveContext(t, body)
			ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
			// 只缩短本次请求预算；后续重试使用全新的请求上下文，验证保存 ID 后续查恢复。
			requestCtx, cancel := context.WithTimeout(ctx.Request.Context(), 1500*time.Millisecond)
			t.Cleanup(cancel)
			ctx.Request = ctx.Request.WithContext(requestCtx)
			taskErr := resolveVideoAssetsForTask(ctx, &relaycommon.RelayInfo{OriginModelName: modelName})
			require.NotNil(t, taskErr)
			assert.Equal(t, http.StatusTooManyRequests, taskErr.StatusCode)
			assert.Equal(t, "asset_repair_in_progress", taskErr.Code)
			var candidate model.VideoAssetBinding
			require.NoError(t, model.DB.Where("source_asset_id = ? and target_channel_id = ?", source.PublicAssetID, 7202).First(&candidate).Error)
			assert.Equal(t, "saved-candidate", candidate.UpstreamAssetID)
			assert.Equal(t, model.VideoAssetBindingStatusPending, candidate.Status)
			assert.Zero(t, candidate.BindingLeaseUntil)
			assert.Positive(t, candidate.CreateStartedAt)
			var primary model.VideoAsset
			require.NoError(t, model.DB.First(&primary, source.ID).Error)
			assert.Equal(t, 7201, primary.ChannelID, "候选未激活前不能提前切主绑定")
			queryFails.Store(false)
			ctx = newVideoAssetResolveContext(t, body)
			if resumeWith == "get_asset" {
				record, materialErr := service.GetUnifiedVideoAssetForUnifiedAPI(ctx, source.PublicAssetID, "")
				require.Nil(t, materialErr)
				assert.Equal(t, "saved-candidate", record.Asset.UpstreamAssetID)
			} else {
				ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
				require.Nil(t, resolveVideoAssetsForTask(ctx, &relaycommon.RelayInfo{OriginModelName: modelName}))
				assert.Contains(t, readVideoAssetResolveBody(t, ctx), "asset://saved-candidate")
			}
			require.NoError(t, model.DB.First(&primary, source.ID).Error)
			assert.Equal(t, 7202, primary.ChannelID)
			assert.Equal(t, model.VideoAssetStatusCompleted, primary.Status)
			assert.Zero(t, oldQueries.Load())
			assert.EqualValues(t, 1, creates.Load(), "后续请求只能续查已保存候选")
			assert.Greater(t, candidateQueries.Load(), int32(1))
		})
	}
}

// TestVideoTaskKeepsPublicAndPrivateAssetMappingsDistinct 验证公共素材放行，以及跨库同名上游 ID 不串素材。
func TestVideoTaskKeepsPublicAndPrivateAssetMappingsDistinct(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	const modelName, publicID = "seedance-video", "asset-20260903000100-official"
	var creates, publicQueries atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var request struct {
			ID   string `json:"Id"`
			Name string `json:"Name"`
		}
		require.NoError(t, common.DecodeJson(r.Body, &request))
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			_, _ = io.WriteString(w, `{"Result":{"Id":"target-group"}}`)
		case "CreateAsset":
			creates.Add(1)
			_, _ = fmt.Fprintf(w, `{"Result":{"Id":%q,"Status":"Active"}}`, "target-"+request.Name)
		case "GetAsset":
			if request.ID == publicID {
				publicQueries.Add(1)
			}
			assert.NotEqual(t, "identical-old-id", request.ID, "原渠道 ID 不得用在目标库")
			_, _ = fmt.Fprintf(w, `{"Result":{"Id":%q,"Status":"Active"}}`, request.ID)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	insertVideoAssetResolveChannel(t, 7303, "default", modelName)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 7303).Updates(map[string]any{
		"type": constant.ChannelTypeVVDance, "key": "api-key|api-secret", "base_url": server.URL,
	}).Error)
	group := &model.VideoAssetGroup{PublicGroupID: "group-public-private-review", UserID: 7, TokenID: 8,
		ChannelID: 7303, Provider: model.VideoAssetProviderVVDance, UpstreamGroupID: "target-group", Name: "review", Status: model.VideoAssetGroupStatusActive}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	for i, name := range []string{"first", "second"} {
		require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{PublicAssetID: "asset-" + name, UserID: 7, TokenID: 8,
			GroupID: group.ID, ChannelID: 7301 + i, Provider: model.VideoAssetProviderVVDance, AssetType: "Image",
			DisplayName: name, Status: model.VideoAssetStatusCompleted, SourceURL: "https://cdn.example.com/" + name + ".png",
			UpstreamAssetID: "identical-old-id", UpstreamAssetURL: "asset://identical-old-id"}))
	}
	ctx := newVideoAssetResolveContext(t, `{"model":"seedance-video","content":[{"type":"image_url","image_url":{"url":"asset://asset-first"}},{"type":"image_url","image_url":{"url":"asset://asset-second"}},{"type":"image_url","image_url":{"url":"asset://`+publicID+`"}}]}`)
	ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
	info := &relaycommon.RelayInfo{OriginModelName: modelName}
	require.Nil(t, resolveVideoAssetsForTask(ctx, info))
	body := readVideoAssetResolveBody(t, ctx)
	assert.Equal(t, "asset://target-first", gjson.Get(body, "content.0.image_url.url").String())
	assert.Equal(t, "asset://target-second", gjson.Get(body, "content.1.image_url.url").String())
	assert.Equal(t, "asset://"+publicID, gjson.Get(body, "content.2.image_url.url").String())
	assert.EqualValues(t, 2, creates.Load())
	assert.EqualValues(t, 1, publicQueries.Load())
	assert.Equal(t, "target-first", info.TaskRelayInfo.VideoAssetRepairBindings["asset-first"])
	assert.Equal(t, "target-second", info.TaskRelayInfo.VideoAssetRepairBindings["asset-second"])
	var count int64
	require.NoError(t, model.DB.Model(&model.VideoAssetBinding{}).Where("source_asset_id = ?", publicID).Count(&count).Error)
	assert.Zero(t, count, "公共素材只验证，不创建私有素材绑定")
}

// 旧素材修复与跨渠道重传都必须将失败关联到当前任务请求，普通参数错误不标记为重传。
func TestUnifiedVideoAssetRepairFailureLogs(t *testing.T) {
	for _, tc := range []struct {
		name         string
		afterSubmit  bool
		crossChannel bool
		groupFailure bool
		candidate    bool
		invalidURL   bool
		unregistered bool
		logsDisabled bool
	}{
		{name: "before_submission"},
		{name: "after_upstream_rejection", afterSubmit: true},
		{name: "cross_channel", crossChannel: true},
		{name: "group_creation_failed", groupFailure: true},
		{name: "candidate_lookup_failed", candidate: true},
		{name: "invalid_source_url", invalidURL: true},
		{name: "unregistered_asset", unregistered: true},
		{name: "usage_error_logs_disabled", logsDisabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupVideoAssetResolveTestDB(t)
			require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Log{}, &model.VideoMaterialLog{}))
			require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "repair-owner", Group: "default"}).Error)
			previousErrorLogs, previousRedis := constant.ErrorLogEnabled, common.RedisEnabled
			constant.ErrorLogEnabled, common.RedisEnabled = !tc.logsDisabled, false
			t.Cleanup(func() { constant.ErrorLogEnabled, common.RedisEnabled = previousErrorLogs, previousRedis })
			var assetCreates, detailQueries atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Query().Get("Action") {
				case "CreateAssetGroup":
					if tc.groupFailure {
						w.WriteHeader(http.StatusServiceUnavailable)
						_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"ServiceUnavailable","Message":"group temporarily unavailable"}}}`)
						return
					}
					_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{"Id":"target-group"}}`)
				case "CreateAsset":
					assetCreates.Add(1)
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"InvalidParameter","Message":"source media unavailable"}}}`)
				case "GetAsset":
					detailQueries.Add(1)
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"ServiceUnavailable","Message":"asset temporarily unavailable"}}}`)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			const modelName = "doubao-seedance-2-0"
			insertVideoAssetResolveChannel(t, 9902, "default", modelName)
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 9902).Updates(map[string]any{
				"type": constant.ChannelTypeVVDance, "key": "test-key|test-secret", "base_url": server.URL,
			}).Error)
			sourceChannelID := 9902
			if tc.crossChannel {
				sourceChannelID = 9903
				insertVideoAssetResolveChannel(t, sourceChannelID, "legacy", modelName)
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", sourceChannelID).Update("type", constant.ChannelTypeVVDance).Error)
			}
			group := &model.VideoAssetGroup{
				PublicGroupID: "group-repair-log", UserID: 7, TokenID: 8,
				ChannelID: sourceChannelID, Provider: model.VideoAssetProviderVVDance,
				UpstreamGroupID: "source-group", Name: "repair-log", Status: model.VideoAssetGroupStatusActive,
			}
			if tc.groupFailure {
				group.UpstreamGroupID = ""
			}
			require.NoError(t, model.InsertVideoAssetGroup(group))
			asset := &model.VideoAsset{
				PublicAssetID: "asset-repair-log", UserID: 7, TokenID: 8, GroupID: group.ID,
				ChannelID: sourceChannelID, Provider: model.VideoAssetProviderVVDance,
				AssetType: "Image", Status: model.VideoAssetStatusStale, DisplayName: "reference",
				SourceURL: "https://cdn.example.com/reference.png", UpstreamAssetID: "asset-old", UpstreamAssetURL: "asset://asset-old",
			}
			if tc.afterSubmit || tc.crossChannel {
				asset.Status = model.VideoAssetStatusCompleted
			}
			if tc.invalidURL {
				asset.SourceURL = ""
			}
			if tc.candidate {
				asset.Status = model.VideoAssetStatusRepairing
				asset.RepairLeaseOwner = "expired-worker"
				asset.RepairCreateStartedAt = common.GetTimestamp()
				asset.RepairUpstreamAssetID = "asset-candidate"
				asset.RepairUpstreamAssetURL = "asset://asset-candidate"
			}
			require.NoError(t, model.InsertVideoAssetForActiveGroup(group, asset))
			ctx := newVideoAssetResolveContext(t, `{"model":"doubao-seedance-2-0","content":[{"type":"image_url","image_url":{"url":"asset://asset-repair-log"}}]}`)
			if tc.unregistered {
				ctx.Request.Body = io.NopCloser(strings.NewReader(`{"model":"doubao-seedance-2-0","content":[{"type":"image_url","image_url":{"url":"asset://unknown-upstream-id"}}]}`))
			}
			t.Cleanup(func() { common.CleanupBodyStorage(ctx) })
			ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
			if tc.groupFailure {
				// 用较短请求期限验证持续建组故障最终走任务 429，避免测试等待完整生产预算。
				requestCtx, cancel := context.WithTimeout(ctx.Request.Context(), 1200*time.Millisecond)
				t.Cleanup(cancel)
				ctx.Request = ctx.Request.WithContext(requestCtx)
			}
			requestID := "request-repair-log-" + tc.name
			ctx.Set(common.RequestIdKey, requestID)
			info := &relaycommon.RelayInfo{OriginModelName: modelName}
			var taskErr *dto.TaskError
			if tc.afterSubmit {
				ctx.Set("channel_type", constant.ChannelTypeVVDance)
				common.SetContextKey(ctx, constant.ContextKeyChannelName, "channel-9902")
				info.ChannelMeta = &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeVVDance, ChannelId: 9902}
				info.TaskRelayInfo = &relaycommon.TaskRelayInfo{
					VideoAssetRepairOriginalBody:  []byte(`{"model":"doubao-seedance-2-0"}`),
					VideoAssetRepairBindings:      map[string]string{asset.PublicAssetID: asset.UpstreamAssetID},
					VideoAssetRepairTargetChannel: 9902, VideoAssetRepairTargetProvider: model.VideoAssetProviderVVDance,
				}
				retry, repairErr := retryVideoAssetMapping(ctx, info, &dto.TaskError{
					Code: "fail_to_fetch_task", StatusCode: http.StatusBadRequest,
					Message: `{"error":{"code":"InvalidParameter","message":"The specified asset asset-old is not found"}}`,
				})
				assert.False(t, retry)
				taskErr = repairErr
			} else {
				taskErr = resolveVideoAssetsForTask(ctx, info)
			}
			require.NotNil(t, taskErr)
			if tc.groupFailure {
				assert.Equal(t, http.StatusTooManyRequests, taskErr.StatusCode)
				assert.Equal(t, "asset_repair_in_progress", taskErr.Code)
			}
			var usageLogs []*model.Log
			require.NoError(t, model.LOG_DB.Where("request_id = ?", requestID).Find(&usageLogs).Error)
			if tc.logsDisabled || tc.unregistered {
				assert.Empty(t, usageLogs)
			} else {
				require.Len(t, usageLogs, 1)
				entry := usageLogs[0]
				assert.Equal(t, model.LogTypeError, entry.Type)
				assert.Equal(t, 9902, entry.ChannelId)
				assert.Equal(t, modelName, entry.ModelName)
				assert.Zero(t, entry.Quota)
				prefix, body, found := strings.Cut(entry.Content, ", ")
				require.True(t, found)
				assert.Equal(t, fmt.Sprintf("status_code=%d", taskErr.StatusCode), prefix)
				assert.True(t, gjson.Valid(body))
				assert.Equal(t, taskErr.Code, gjson.Get(entry.Other, "error_code").String())
				assert.True(t, gjson.Get(entry.Other, "admin_info.automatic_reupload").Bool())
				assert.Equal(t, !tc.afterSubmit && !tc.candidate, gjson.Get(entry.Other, "admin_info.source_asset_transfer").Bool())
			}
			// 覆盖真实重传错误到最终提交出口的链路：已有日志不重复，前置校验失败需补记。
			ctx.Set(taskSubmissionContextKey, true)
			respondTaskError(ctx, taskErr)
			var finalLogCount int64
			require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("request_id = ?", requestID).Count(&finalLogCount).Error)
			if tc.logsDisabled {
				assert.Zero(t, finalLogCount)
			} else {
				assert.EqualValues(t, 1, finalLogCount)
			}
			if tc.invalidURL {
				assert.Zero(t, assetCreates.Load())
				assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
				assert.Equal(t, "asset_reupload_required", taskErr.Code)
				assert.Contains(t, taskErr.Message, asset.PublicAssetID)
				assert.Equal(t, "content[0].image_url.url", taskErr.ArkParam)
			}
			if tc.unregistered {
				assert.Zero(t, assetCreates.Load())
				return
			}
			var materialLog *model.VideoMaterialLog
			require.Eventually(t, func() bool {
				entries, _, err := model.ListVideoMaterialLogs(context.Background(), model.VideoMaterialLogQuery{RequestID: requestID, PublicAssetID: asset.PublicAssetID, Limit: 100})
				if err != nil || len(entries) == 0 {
					return false
				}
				materialLog = entries[0]
				return true
			}, 2*time.Second, 10*time.Millisecond)
			assert.Equal(t, "ReuploadAsset", materialLog.Action)
			assert.Equal(t, model.VideoMaterialLogOutcomeFailure, materialLog.Outcome)
			if tc.groupFailure || tc.candidate {
				assert.Equal(t, http.StatusServiceUnavailable, materialLog.StatusCode)
				assert.Equal(t, "ServiceUnavailable", materialLog.ErrorCode, "素材日志记录真实上游错误，使用日志记录任务 429")
			} else {
				assert.Equal(t, taskErr.Code, materialLog.ErrorCode)
			}
			assert.Equal(t, 9902, materialLog.ChannelID)
			if tc.candidate {
				assert.Zero(t, assetCreates.Load(), "续查候选失败不能重复创建素材")
				assert.EqualValues(t, 3, detailQueries.Load())
			}
		})
	}
}

// TestUnifiedVideoMultiChannelRouting 验证两个统一入口都先按模型路由，再复用目标素材快照。
func TestUnifiedVideoMultiChannelRouting(t *testing.T) {
	for _, path := range []string{relayconstant.OfficialVideoTaskPath, relayconstant.VolcArkVideoTaskPath} {
		t.Run(path, func(t *testing.T) {
			setupVideoAssetResolveTestDB(t)
			const baseModel, miniModel, fastModel = "doubao-seedance-2-0", "doubao-seedance-2-0-mini", "doubao-seedance-2-0-fast"
			const channelA, channelB = 269, 279
			var groupCreatesA, groupCreatesB, assetCreatesA, assetCreatesB atomic.Int32
			client, err := service.GetHttpClientWithProxy("")
			require.NoError(t, err)
			previousTransport := client.Transport
			client.Transport = videoMaterialTestTransport(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				suffix := "a"
				if r.URL.Host == "b.material.example.com" {
					suffix = "b"
				}
				switch r.URL.Query().Get("Action") {
				case "CreateAssetGroup":
					if suffix == "a" {
						groupCreatesA.Add(1)
					} else {
						groupCreatesB.Add(1)
					}
					_, _ = fmt.Fprintf(w, `{"Result":{"Id":"group-%s"}}`, suffix)
				case "CreateAsset":
					var request dto.VolcArkCreateAssetRequest
					require.NoError(t, common.DecodeJson(r.Body, &request))
					assert.Equal(t, "group-"+suffix, request.GroupID)
					if suffix == "a" {
						assetCreatesA.Add(1)
					} else {
						assetCreatesB.Add(1)
					}
					_, _ = fmt.Fprintf(w, `{"Result":{"Id":"upstream-%s"}}`, suffix)
				case "GetAsset":
					_, _ = fmt.Fprintf(w, `{"Result":{"Id":"upstream-%s","Status":"Active"}}`, suffix)
				default:
					http.NotFound(w, r)
				}
			})
			t.Cleanup(func() { client.Transport = previousTransport })
			for _, ch := range []struct {
				id, kind int
				priority int64
				host     string
			}{{channelA, constant.ChannelTypeDXSeedance, 100, "a.material.example.com"}, {channelB, constant.ChannelTypeSeedanceBearer, 99, "b.material.example.com"}} {
				insertVideoAssetResolveChannel(t, ch.id, "default", baseModel)
				baseURL := "https://" + ch.host
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", ch.id).Updates(map[string]any{
					"type": ch.kind, "base_url": baseURL, "priority": ch.priority,
					"setting": `{"asset_base_url":"` + baseURL + `"}`, "models": baseModel,
				}).Error)
				require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", ch.id).Update("priority", ch.priority).Error)
			}
			for _, modelName := range []string{miniModel, fastModel} {
				require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: modelName, ChannelId: channelB, Enabled: true, Priority: common.GetPointer(int64(99))}).Error)
			}
			createCtx := newVideoAssetResolveContext(t, `{}`)
			createCtx.Request.Header.Set("Idempotency-Key", "default-library")
			group, materialErr := service.CreateUnifiedVideoAssetGroup(createCtx, dto.VolcArkCreateAssetGroupRequest{Name: "reference"})
			require.Nil(t, materialErr)
			assert.Equal(t, channelA, group.ChannelID)
			common.SetContextKey(createCtx, constant.ContextKeyUserQuota, 1)
			record, materialErr := service.CreateUnifiedVideoAsset(createCtx, dto.VolcArkCreateAssetRequest{GroupID: group.PublicGroupID, URL: "https://cdn.example.com/reference.png", AssetType: "Image"})
			require.Nil(t, materialErr)
			assert.Equal(t, channelA, record.Asset.ChannelID)

			for _, tc := range []struct {
				model   string
				channel int
				suffix  string
			}{{baseModel, channelA, "a"}, {miniModel, channelB, "b"}, {fastModel, channelB, "b"}, {miniModel, channelB, "b"}, {baseModel, channelA, "a"}} {
				ctx := newVideoAssetResolveContext(t, fmt.Sprintf(`{"model":%q,"content":[{"type":"image_url","image_url":{"url":%q}}]}`, tc.model, record.Asset.PublicAssetURL()))
				ctx.Request.URL.Path = path
				middleware.Distribute()(ctx)
				require.False(t, ctx.IsAborted())
				assert.Equal(t, tc.channel, common.GetContextKeyInt(ctx, constant.ContextKeyChannelId))
				info := &relaycommon.RelayInfo{OriginModelName: tc.model}
				require.Nil(t, resolveVideoAssetsForTask(ctx, info))
				locked, ok := info.LockedChannel.(*model.Channel)
				require.True(t, ok)
				assert.Equal(t, tc.channel, locked.Id)
				assert.Contains(t, readVideoAssetResolveBody(t, ctx), "asset://upstream-"+tc.suffix)
			}
			assert.EqualValues(t, 1, groupCreatesA.Load())
			assert.EqualValues(t, 1, groupCreatesB.Load())
			assert.EqualValues(t, 1, assetCreatesA.Load())
			assert.EqualValues(t, 1, assetCreatesB.Load(), "mini 和 fast 共用 B 快照，不能重复上传")
			stored, found, err := model.GetVideoAssetByTokenAndPublicID(8, record.Asset.PublicAssetID)
			require.NoError(t, err)
			require.True(t, found)
			assert.Equal(t, channelA, stored.ChannelID)
			assert.Equal(t, "upstream-a", stored.UpstreamAssetID)

			// 混合引用时，目标库已有的素材直接使用，A 素材继续复用刚创建的 B 快照。
			require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
				PublicAssetID: "asset-primary-b", UserID: 7, TokenID: 8, ChannelID: channelB,
				Provider: model.VideoAssetProviderSeedanceBearer, Status: model.VideoAssetStatusCompleted,
				UpstreamAssetID: "upstream-b", UpstreamAssetURL: "asset://upstream-b", AssetType: "Image",
			}))
			mixedCtx := newVideoAssetResolveContext(t, fmt.Sprintf(`{"model":%q,"content":[{"type":"image_url","image_url":{"url":%q}},{"type":"image_url","image_url":{"url":"asset://asset-primary-b"}}]}`, miniModel, record.Asset.PublicAssetURL()))
			mixedCtx.Request.URL.Path = path
			middleware.Distribute()(mixedCtx)
			require.False(t, mixedCtx.IsAborted())
			require.Nil(t, resolveVideoAssetsForTask(mixedCtx, &relaycommon.RelayInfo{OriginModelName: miniModel}))
			assert.Equal(t, 2, strings.Count(readVideoAssetResolveBody(t, mixedCtx), "asset://upstream-b"))
			assert.EqualValues(t, 1, assetCreatesB.Load())

			// 新资源提高优先级后，存量 A 素材不能将正常模型路由强行拉回 A。
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channelB).Update("priority", 101).Error)
			require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", channelB).Update("priority", 101).Error)
			ctx := newVideoAssetResolveContext(t, fmt.Sprintf(`{"model":%q,"content":[{"type":"image_url","image_url":{"url":%q}}]}`, baseModel, record.Asset.PublicAssetURL()))
			ctx.Request.URL.Path = path
			middleware.Distribute()(ctx)
			require.False(t, ctx.IsAborted())
			info := &relaycommon.RelayInfo{OriginModelName: baseModel}
			require.Nil(t, resolveVideoAssetsForTask(ctx, info))
			assert.Equal(t, channelB, info.LockedChannel.(*model.Channel).Id)
			assert.EqualValues(t, 1, assetCreatesB.Load())

			// 同一幂等创建重放仍返回原渠道素材组，不能因为默认库已变而重新建组。
			replayCtx := newVideoAssetResolveContext(t, `{}`)
			replayCtx.Request.Header.Set("Idempotency-Key", "default-library")
			replayed, materialErr := service.CreateUnifiedVideoAssetGroup(replayCtx, dto.VolcArkCreateAssetGroupRequest{Name: "reference"})
			require.Nil(t, materialErr)
			assert.Equal(t, group.PublicGroupID, replayed.PublicGroupID)
			assert.Equal(t, channelA, replayed.ChannelID)
			assert.EqualValues(t, 1, groupCreatesA.Load())
			assert.EqualValues(t, 1, groupCreatesB.Load())

			// 同优先级只影响默认素材库的 ID 规则，不能推翻视频分发层的权重或亲和选择。
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channelA).Update("priority", 101).Error)
			require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", channelA).Update("priority", 101).Error)
			selected, err := model.GetChannelById(channelA, true)
			require.NoError(t, err)
			selectedCtx := newVideoAssetResolveContext(t, fmt.Sprintf(`{"model":%q,"content":[{"type":"image_url","image_url":{"url":%q}}]}`, baseModel, record.Asset.PublicAssetURL()))
			selectedCtx.Request.URL.Path = path
			require.Nil(t, middleware.SetupContextForSelectedChannel(selectedCtx, selected, baseModel))
			selectedInfo := &relaycommon.RelayInfo{OriginModelName: baseModel}
			require.Nil(t, resolveVideoAssetsForTask(selectedCtx, selectedInfo))
			assert.Equal(t, channelA, selectedInfo.LockedChannel.(*model.Channel).Id)
		})
	}
}

// TestUnifiedVideoTaskRouteConstraints 防止素材重传绕过选中渠道的权限和可用性限制。
func TestUnifiedVideoTaskRouteConstraints(t *testing.T) {
	for _, tc := range []struct {
		name, field string
		value       any
		fixed       string
	}{
		{name: "disabled", field: "status", value: common.ChannelStatusManuallyDisabled},
		{name: "multi_key", field: "channel_info", value: model.ChannelInfo{IsMultiKey: true}},
		{name: "other_group", field: "group", value: "vip"},
		{name: "unsupported_adapter", field: "type", value: constant.ChannelTypeGenericVideo},
		{name: "fixed_channel_conflict", fixed: "999"},
		{name: "fixed_channel_invalid", fixed: "invalid"},
		{name: "model_disabled", field: "ability", value: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupVideoAssetResolveTestDB(t)
			const modelName = "doubao-seedance-2-0"
			insertVideoAssetResolveChannel(t, 279, "default", modelName)
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 279).Updates(map[string]any{
				"type": constant.ChannelTypeSeedanceBearer, "base_url": "https://target.example.com",
			}).Error)
			if tc.field == "ability" {
				require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", 279).Update("enabled", tc.value).Error)
			} else if tc.field != "" {
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 279).Update(tc.field, tc.value).Error)
			}
			require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
				PublicAssetID: "asset-route-guard", UserID: 7, TokenID: 8, ChannelID: 279,
				Provider: model.VideoAssetProviderSeedanceBearer, Status: model.VideoAssetStatusCompleted,
				UpstreamAssetID: "source-upstream", SourceURL: "https://cdn.example.com/reference.png",
			}))
			ctx := newVideoAssetResolveContext(t, `{"model":"`+modelName+`","content":[{"type":"image_url","image_url":{"url":"asset://asset-route-guard"}}]}`)
			ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
			common.SetContextKey(ctx, constant.ContextKeyChannelId, 279)
			if tc.fixed != "" {
				ctx.Set(string(constant.ContextKeyTokenSpecificChannelId), tc.fixed)
			}
			info := &relaycommon.RelayInfo{OriginModelName: modelName}
			taskErr := resolveVideoAssetsForTask(ctx, info)
			require.NotNil(t, taskErr)
			assert.Equal(t, "asset_channel_unavailable", taskErr.Code)
			assert.Nil(t, info.TaskRelayInfo)
		})
	}
}

// TestUnifiedVideoTaskRequiresVerifiedTargetGroup 禁止跨渠道时将真人认证组当作普通素材组重建。
func TestUnifiedVideoTaskRequiresVerifiedTargetGroup(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	const modelName = "doubao-seedance-2-0-mini"
	insertVideoAssetResolveChannel(t, 279, "default", modelName)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 279).Updates(map[string]any{
		"type": constant.ChannelTypeSeedanceBearer, "base_url": "https://target.example.com",
	}).Error)
	group := &model.VideoAssetGroup{
		PublicGroupID: "group-verified-source", UserID: 7, TokenID: 8, ChannelID: 269,
		Provider: model.VideoAssetProviderDXSeedance, UpstreamGroupID: "verified-source",
		GroupType: model.VideoAssetGroupTypeLivenessFace, Status: model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	require.NoError(t, model.InsertVideoAssetForActiveGroup(group, &model.VideoAsset{
		PublicAssetID: "asset-verified-source", UserID: 7, TokenID: 8, GroupID: group.ID, ChannelID: 269,
		Provider: model.VideoAssetProviderDXSeedance, Status: model.VideoAssetStatusCompleted,
		UpstreamAssetID: "verified-asset", AssetType: "Image", SourceURL: "https://cdn.example.com/reference.png",
	}))
	client, err := service.GetHttpClientWithProxy("")
	require.NoError(t, err)
	previousTransport := client.Transport
	var upstreamCalls atomic.Int32
	client.Transport = videoMaterialTestTransport(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		http.NotFound(w, r)
	})
	t.Cleanup(func() { client.Transport = previousTransport })
	ctx := newVideoAssetResolveContext(t, `{"model":"`+modelName+`","content":[{"type":"image_url","image_url":{"url":"asset://asset-verified-source"}}]}`)
	ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
	common.SetContextKey(ctx, constant.ContextKeyChannelId, 279)
	taskErr := resolveVideoAssetsForTask(ctx, &relaycommon.RelayInfo{OriginModelName: modelName})
	require.NotNil(t, taskErr)
	assert.Equal(t, "asset_group_transfer_unsupported", taskErr.Code)
	assert.Zero(t, upstreamCalls.Load())
}

// videoMaterialTestTransport 在内存中模拟完整上游 HTTP协议，测试不依赖本机监听端口。
type videoMaterialTestTransport http.HandlerFunc

func (transport videoMaterialTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	transport(recorder, request)
	return recorder.Result(), nil
}

// TestTaskUsesMaterialCreatedInReboundGroup 验证换绑、重建、修复及本地组均不会因内部补登记阻断任务。
func TestTaskUsesMaterialCreatedInReboundGroup(t *testing.T) {
	for _, dialect := range []struct{ name, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.name, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip(dialect.env + " is not configured")
			}
			for index, tc := range []struct {
				name                                                               string
				sourceType, targetType                                             int
				sourceProvider, targetProvider                                     string
				primary, rebuild, invalidGroup, leasedSnapshot, preparationFailure bool
				lateRefresh, lateNotFound, verifiedGroup, unknownSnapshot          bool
				taskTransfer, lateDelete                                           bool
			}{
				{name: "cross_provider", sourceType: constant.ChannelTypeVVDance, sourceProvider: model.VideoAssetProviderVVDance, targetType: constant.ChannelTypeSeedanceBearer, targetProvider: model.VideoAssetProviderSeedanceBearer},
				{name: "dx_target", sourceType: constant.ChannelTypeVVDance, sourceProvider: model.VideoAssetProviderVVDance, targetType: constant.ChannelTypeDXSeedance, targetProvider: model.VideoAssetProviderDXSeedance},
				{name: "task_transfer_reuses_group", sourceType: constant.ChannelTypeVVDance, sourceProvider: model.VideoAssetProviderVVDance, targetType: constant.ChannelTypeSeedanceBearer, targetProvider: model.VideoAssetProviderSeedanceBearer, taskTransfer: true},
				{name: "same_provider_other_library", sourceType: constant.ChannelTypeSeedanceBearer, sourceProvider: model.VideoAssetProviderSeedanceBearer, targetType: constant.ChannelTypeSeedanceBearer, targetProvider: model.VideoAssetProviderSeedanceBearer},
				{name: "local_group_repairs_legacy_id", sourceType: constant.ChannelTypeSeedanceBearer, sourceProvider: model.VideoAssetProviderSeedanceBearer, targetType: constant.ChannelTypeAIPing, targetProvider: model.VideoAssetProviderAIPing, invalidGroup: true},
				{name: "primary_group_rebuilt", sourceType: constant.ChannelTypeTurboVideo, sourceProvider: model.VideoAssetProviderTurboVideo, targetType: constant.ChannelTypeTurboVideo, targetProvider: model.VideoAssetProviderTurboVideo, primary: true, rebuild: true},
				{name: "transferred_group_rebuilt", sourceType: constant.ChannelTypeVVDance, sourceProvider: model.VideoAssetProviderVVDance, targetType: constant.ChannelTypeTurboVideo, targetProvider: model.VideoAssetProviderTurboVideo, rebuild: true},
				{name: "in_flight_snapshot", sourceType: constant.ChannelTypeVVDance, sourceProvider: model.VideoAssetProviderVVDance, targetType: constant.ChannelTypeSeedanceBearer, targetProvider: model.VideoAssetProviderSeedanceBearer, leasedSnapshot: true},
				{name: "unknown_snapshot_preserved", sourceType: constant.ChannelTypeSeedanceBearer, sourceProvider: model.VideoAssetProviderSeedanceBearer, targetType: constant.ChannelTypeSeedanceBearer, targetProvider: model.VideoAssetProviderSeedanceBearer, primary: true, unknownSnapshot: true},
				{name: "empty_remote_group_id", sourceType: constant.ChannelTypeVVDance, sourceProvider: model.VideoAssetProviderVVDance, targetType: constant.ChannelTypeSeedanceBearer, targetProvider: model.VideoAssetProviderSeedanceBearer, invalidGroup: true},
				{name: "group_failure_before_asset_write", sourceType: constant.ChannelTypeVVDance, sourceProvider: model.VideoAssetProviderVVDance, targetType: constant.ChannelTypeSeedanceBearer, targetProvider: model.VideoAssetProviderSeedanceBearer, preparationFailure: true},
				{name: "late_refresh_after_repair", sourceType: constant.ChannelTypeVVDance, sourceProvider: model.VideoAssetProviderVVDance, targetType: constant.ChannelTypeSeedanceBearer, targetProvider: model.VideoAssetProviderSeedanceBearer, lateRefresh: true},
				{name: "late_not_found_after_repair", sourceType: constant.ChannelTypeVVDance, sourceProvider: model.VideoAssetProviderVVDance, targetType: constant.ChannelTypeSeedanceBearer, targetProvider: model.VideoAssetProviderSeedanceBearer, lateRefresh: true, lateNotFound: true},
				{name: "late_refresh_after_delete", sourceType: constant.ChannelTypeVVDance, sourceProvider: model.VideoAssetProviderVVDance, targetType: constant.ChannelTypeSeedanceBearer, targetProvider: model.VideoAssetProviderSeedanceBearer, lateDelete: true},
				{name: "verified_group_requires_target_validation", sourceType: constant.ChannelTypeSeedanceBearer, sourceProvider: model.VideoAssetProviderSeedanceBearer, targetType: constant.ChannelTypeSeedanceBearer, targetProvider: model.VideoAssetProviderSeedanceBearer, verifiedGroup: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					if dialect.name == "sqlite" {
						setupVideoAssetResolveTestDB(t)
						if index == 0 {
							var version string
							require.NoError(t, model.DB.Raw("SELECT sqlite_version()").Scan(&version).Error)
							t.Logf("database version: %s", version)
						}
					} else {
						modelManagementDB(t, dialect.name, os.Getenv(dialect.env))
					}
					require.NoError(t, model.DB.AutoMigrate(&model.MaterialLibrary{}, &model.MaterialLibraryChannel{}, &model.VideoAssetGroup{}, &model.VideoAssetGroupMaterialBinding{}, &model.VideoAssetFallbackGroup{}, &model.VideoAssetBinding{}, &model.VideoAssetCreationAttempt{}, &model.VideoAsset{}))
					const modelName = "doubao-seedance-2-0"
					sourceID, targetID, thirdID := 2430+index*10, 2431+index*10, 2432+index*10
					targetHost := fmt.Sprintf("%s-%d.target-material.example.com", dialect.name, index)
					thirdHost := fmt.Sprintf("%s-%d.third-material.example.com", dialect.name, index)
					var groupCreates, assetCreates, thirdCreates atomic.Int32
					var failGroup atomic.Bool
					var lateRefresh atomic.Bool
					var lateDeletion atomic.Bool
					publicAssetID := ""
					targetGroupID := "source-group"
					transport := videoMaterialTestTransport(func(w http.ResponseWriter, r *http.Request) {
						w.Header().Set("Content-Type", "application/json")
						var request struct {
							ID           string `json:"Id"`
							GroupID      string `json:"GroupId"`
							TurboGroupID string `json:"group_id"`
						}
						if r.Method == http.MethodPost && r.Body != nil {
							require.NoError(t, common.DecodeJson(r.Body, &request))
						}
						action := r.URL.Query().Get("Action")
						turbo := tc.targetType == constant.ChannelTypeTurboVideo && r.URL.Host == targetHost
						if turbo {
							switch {
							case r.Method == http.MethodPost && r.URL.Path == "/api/v1/groups":
								action = "CreateAssetGroup"
							case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
								action = "CreateAsset"
							case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/assets/"):
								action = "GetAsset"
								request.ID = strings.TrimPrefix(r.URL.Path, "/api/v1/assets/")
							}
						}
						switch action {
						case "CreateAssetGroup":
							count := groupCreates.Add(1)
							if failGroup.Load() {
								w.WriteHeader(http.StatusServiceUnavailable)
								_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"ServiceUnavailable","Message":"temporarily unavailable"}}}`)
								return
							}
							targetGroupID = fmt.Sprintf("target-group-%d", count)
							if turbo {
								_, _ = fmt.Fprintf(w, `{"id":%q}`, targetGroupID)
							} else {
								_, _ = fmt.Fprintf(w, `{"ResponseMetadata":{},"Result":{"Id":%q}}`, targetGroupID)
							}
						case "CreateAsset":
							id := ""
							if r.URL.Host == thirdHost {
								id = fmt.Sprintf("third-asset-%d", thirdCreates.Add(1))
								assert.Empty(t, request.GroupID)
							} else {
								count := assetCreates.Add(1)
								id = fmt.Sprintf("target-asset-%d", count)
								if tc.rebuild && count == 1 {
									w.WriteHeader(http.StatusForbidden)
									_, _ = io.WriteString(w, `{"error":"group not owned: ownership: not found"}`)
									return
								}
								if turbo {
									assert.Equal(t, targetGroupID, request.TurboGroupID)
								} else if tc.targetType == constant.ChannelTypeAIPing {
									assert.Empty(t, request.GroupID)
								} else {
									assert.Equal(t, targetGroupID, request.GroupID)
								}
							}
							if turbo {
								_, _ = fmt.Fprintf(w, `{"id":%q,"status":"Active"}`, id)
							} else {
								_, _ = fmt.Fprintf(w, `{"ResponseMetadata":{},"Result":{"Id":%q}}`, id)
							}
						case "GetAsset":
							if lateDeletion.Swap(false) {
								_, claimed, claimErr := model.ClaimVideoAssetDeletion(8, publicAssetID)
								require.NoError(t, claimErr)
								require.True(t, claimed)
								deleted, deleteErr := model.CompleteVideoAssetDeletion(8, publicAssetID)
								require.NoError(t, deleteErr)
								require.True(t, deleted)
							}
							if lateRefresh.Swap(false) {
								current, found, lookupErr := model.GetVideoAssetByTokenAndPublicID(8, publicAssetID)
								require.NoError(t, lookupErr)
								require.True(t, found)
								_, claimed, claimErr := model.ClaimVideoAssetRepair(8, publicAssetID, targetID, tc.targetProvider, current.UpstreamAssetID, current.BindingVersion, "concurrent-repair", common.GetTimestamp()+60)
								require.NoError(t, claimErr)
								require.True(t, claimed)
								started, startErr := model.MarkVideoAssetRepairCreateStarted(8, publicAssetID, "concurrent-repair", current.BindingVersion)
								require.NoError(t, startErr)
								require.True(t, started)
								saved, saveErr := model.SaveVideoAssetRepairCandidate(8, publicAssetID, "concurrent-repair", current.BindingVersion, "", "concurrent-asset", "asset://concurrent-asset")
								require.NoError(t, saveErr)
								require.True(t, saved)
								completed, completeErr := model.CompleteVideoAssetRepair(8, publicAssetID, "concurrent-repair", current.BindingVersion, model.VideoAssetRepairBinding{ChannelID: targetID, Provider: tc.targetProvider, UpstreamAssetID: "concurrent-asset", UpstreamAssetURL: "asset://concurrent-asset", Status: model.VideoAssetStatusCompleted})
								require.NoError(t, completeErr)
								require.True(t, completed)
								if tc.lateNotFound {
									w.WriteHeader(http.StatusNotFound)
									_, _ = io.WriteString(w, `{"ResponseMetadata":{"Error":{"Code":"NotFound","Message":"asset not found"}}}`)
									return
								}
							}
							if turbo {
								_, _ = fmt.Fprintf(w, `{"id":%q,"status":"Active"}`, request.ID)
							} else {
								_, _ = fmt.Fprintf(w, `{"ResponseMetadata":{},"Result":{"Id":%q,"Status":"Active"}}`, request.ID)
							}
						default:
							http.NotFound(w, r)
						}
					})
					client, err := service.GetHttpClientWithProxy("")
					require.NoError(t, err)
					previousTransport := client.Transport
					client.Transport = transport
					t.Cleanup(func() { client.Transport = previousTransport })
					for _, channel := range []struct {
						id, kind    int
						group, host string
					}{{sourceID, tc.sourceType, "legacy", "source-material.example.com"}, {targetID, tc.targetType, "default", targetHost}, {thirdID, constant.ChannelTypeAIPing, "third", thirdHost}} {
						insertVideoAssetResolveChannel(t, channel.id, channel.group, modelName)
						baseURL := "https://" + channel.host
						if channel.kind == constant.ChannelTypeAIPing {
							baseURL += "/api/v1"
						}
						settings, marshalErr := common.Marshal(relaydto.ChannelSettings{AssetBaseURL: baseURL})
						require.NoError(t, marshalErr)
						require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.id).Updates(map[string]any{"type": channel.kind, "key": fmt.Sprintf("test-key-%s-%d", dialect.name, channel.id), "base_url": baseURL, "setting": string(settings)}).Error)
					}
					group := &model.VideoAssetGroup{PublicGroupID: fmt.Sprintf("group-origin-%d", index), UserID: 7, TokenID: 8, ChannelID: sourceID, Provider: tc.sourceProvider, UpstreamGroupID: "source-group", Name: "reference", Status: model.VideoAssetGroupStatusActive}
					if tc.verifiedGroup {
						group.GroupType = model.VideoAssetGroupTypeLivenessFace
					}
					if tc.primary {
						group.ChannelID = targetID
						group.Provider = tc.targetProvider
					}
					require.NoError(t, model.InsertVideoAssetGroup(group))
					createCtx := newVideoAssetResolveContext(t, `{}`)
					common.SetContextKey(createCtx, constant.ContextKeyUserQuota, 1)
					record, materialErr := service.CreateUnifiedVideoAsset(createCtx, dto.VolcArkCreateAssetRequest{GroupID: group.PublicGroupID, URL: "https://cdn.example.com/reference.png", AssetType: "Image"})
					if tc.verifiedGroup {
						require.NotNil(t, materialErr)
						assert.Equal(t, "asset_group_transfer_unsupported", materialErr.Code)
						assert.Zero(t, groupCreates.Load(), "真人组不得降级为普通组")
						assert.Zero(t, assetCreates.Load())
						return
					}
					require.Nil(t, materialErr)
					require.NotNil(t, record)
					publicAssetID = record.Asset.PublicAssetID
					assert.Equal(t, targetID, record.Asset.ChannelID)
					for attempt := range 2 {
						taskCtx := newVideoAssetResolveContext(t, fmt.Sprintf(`{"model":%q,"content":[{"type":"image_url","image_url":{"url":%q}}]}`, modelName, record.Asset.PublicAssetURL()))
						taskCtx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
						taskErr := resolveVideoAssetsForTask(taskCtx, &relaycommon.RelayInfo{OriginModelName: modelName})
						if attempt == 1 && tc.unknownSnapshot {
							// 未知写入仍不能被主记录的旧 Active 绕过。
							require.NotNil(t, taskErr)
							assert.Equal(t, "asset_repair_result_unknown", taskErr.Code)
							continue
						}
						require.Nil(t, taskErr)
						if attempt == 1 && tc.leasedSnapshot {
							assert.Contains(t, readVideoAssetResolveBody(t, taskCtx), "asset://in-flight-candidate", "有效租约内也应查询候选后放行，不能使用旧主 ID")
						} else {
							assert.Contains(t, readVideoAssetResolveBody(t, taskCtx), fmt.Sprintf("asset://target-asset-%d", assetCreates.Load()))
						}
						if attempt == 0 && tc.leasedSnapshot {
							require.NoError(t, model.DB.Model(&model.VideoAssetBinding{}).Where("source_asset_id = ? and target_token_id = ? and library_key = ?", record.Asset.PublicAssetID, 8, record.Asset.MaterialLibraryKey).Updates(map[string]any{"status": model.VideoAssetBindingStatusCreating, "is_primary": false, "upstream_asset_id": "in-flight-candidate", "binding_lease_owner": "other-request", "binding_lease_until": common.GetTimestamp() + 60}).Error)
						}
						if attempt == 0 && tc.unknownSnapshot {
							require.NoError(t, model.DB.Model(&model.VideoAssetBinding{}).Where("source_asset_id = ? and target_token_id = ? and library_key = ?", record.Asset.PublicAssetID, 8, record.Asset.MaterialLibraryKey).Updates(map[string]any{"status": model.VideoAssetBindingStatusUnknown, "upstream_asset_id": "", "create_started_at": common.GetTimestamp()}).Error)
							require.NoError(t, model.DB.Model(&model.VideoAssetGroupMaterialBinding{}).Where("group_id = ? and library_key = ?", group.ID, record.Asset.MaterialLibraryKey).Updates(map[string]any{"status": model.VideoAssetGroupBindingStatusUnknown, "upstream_group_id": "", "create_started_at": common.GetTimestamp()}).Error)
						}
					}
					if tc.unknownSnapshot {
						snapshot, found, lookupErr := model.GetVideoAssetBinding(record.Asset.PublicAssetID, 8, record.Asset.MaterialLibraryKey)
						require.NoError(t, lookupErr)
						require.True(t, found)
						assert.Equal(t, model.VideoAssetBindingStatusUnknown, snapshot.Status)
						_, materialErr = service.CreateUnifiedVideoAsset(createCtx, dto.VolcArkCreateAssetRequest{GroupID: group.PublicGroupID, URL: "https://cdn.example.com/back.png", AssetType: "Image"})
						require.NotNil(t, materialErr)
						assert.Equal(t, "asset_group_create_result_unknown", materialErr.Code)
						assert.Zero(t, groupCreates.Load(), "未知组写入不能自动重放")
						assert.EqualValues(t, 1, assetCreates.Load())
						return
					}
					if tc.lateDelete {
						lateDeletion.Store(true)
						refreshed, refreshErr := service.GetUnifiedVideoAssetForUnifiedAPI(createCtx, record.Asset.PublicAssetID, "")
						require.NotNil(t, refreshErr)
						assert.Equal(t, http.StatusNotFound, refreshErr.StatusCode, "并发删除应返回不存在，不能制造内部 500")
						assert.Nil(t, refreshed)
						return
					}
					if tc.lateRefresh {
						lateRefresh.Store(true)
						refreshed, refreshErr := service.GetUnifiedVideoAssetForUnifiedAPI(createCtx, record.Asset.PublicAssetID, "")
						require.Nil(t, refreshErr)
						require.NotNil(t, refreshed)
						assert.Equal(t, "concurrent-asset", refreshed.Asset.UpstreamAssetID, "旧详情响应不得覆盖已完成的并发修复")
						// 先补齐新主快照，再让旧任务尝试补登记，验证旧任务不会将新 ID覆盖回去。
						require.Nil(t, service.TouchUnifiedVideoAssetsForTask(context.Background(), targetID, []*model.VideoAsset{refreshed.Asset}))
						require.Nil(t, service.TouchUnifiedVideoAssetsForTask(context.Background(), targetID, []*model.VideoAsset{record.Asset}))
						snapshot, found, lookupErr := model.GetVideoAssetBinding(record.Asset.PublicAssetID, 8, record.Asset.MaterialLibraryKey)
						require.NoError(t, lookupErr)
						require.True(t, found)
						assert.Equal(t, "concurrent-asset", snapshot.UpstreamAssetID)
					}
					// WARNING: 普通本地组空 ID合法；远端普通组缺少 ID时必须在原目标库协调恢复。
					if tc.invalidGroup {
						invalidID := ""
						if tc.targetType == constant.ChannelTypeAIPing {
							invalidID = "legacy-wrong-group"
						}
						require.NoError(t, model.DB.Model(&model.VideoAssetGroupMaterialBinding{}).Where("group_id = ? and library_key = ?", group.ID, record.Asset.MaterialLibraryKey).Update("upstream_group_id", invalidID).Error)
					}
					thirdCtx := newVideoAssetResolveContext(t, `{}`)
					common.SetContextKey(thirdCtx, constant.ContextKeyUserQuota, 1)
					common.SetContextKey(thirdCtx, constant.ContextKeyUserGroup, "third")
					common.SetContextKey(thirdCtx, constant.ContextKeyUsingGroup, "third")
					thirdRecord, materialErr := service.CreateUnifiedVideoAsset(thirdCtx, dto.VolcArkCreateAssetRequest{GroupID: group.PublicGroupID, URL: "https://cdn.example.com/third.png", AssetType: "Image"})
					require.Nil(t, materialErr)
					require.NotNil(t, thirdRecord)
					thirdBinding, found, err := model.GetVideoAssetGroupMaterialBinding(group.ID, thirdRecord.Asset.MaterialLibraryKey)
					require.NoError(t, err)
					require.True(t, found)
					assert.Empty(t, thirdBinding.UpstreamGroupID)
					assert.Equal(t, model.VideoAssetGroupBindingStatusActive, thirdBinding.Status)
					_, materialErr = service.CreateUnifiedVideoAsset(createCtx, dto.VolcArkCreateAssetRequest{GroupID: group.PublicGroupID, URL: "https://cdn.example.com/back.png", AssetType: "Image"})
					require.Nil(t, materialErr)
					if tc.taskTransfer {
						// 同用户跨 Token 的任务重传只更新目标缓存；恢复缺失目标素材仍复用本地组。
						for range 2 {
							replacements, transferErr := service.ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 9, thirdID, []*model.VideoAsset{record.Asset}, "request-third-transfer")
							require.Nil(t, transferErr)
							assert.Equal(t, "asset://third-asset-2", replacements[record.Asset.PublicAssetID])
						}
						completed, bindingRepairErr := service.RepairUnifiedVideoAssetBindingsForTask(context.Background(), 7, 9, thirdID, map[string]string{record.Asset.PublicAssetID: "third-asset-2"}, "request-third-repair")
						require.Nil(t, bindingRepairErr)
						assert.True(t, completed)
						original, found, lookupErr := model.GetVideoAssetByTokenAndPublicID(8, record.Asset.PublicAssetID)
						require.NoError(t, lookupErr)
						require.True(t, found)
						assert.Equal(t, record.Asset.UpstreamAssetID, original.UpstreamAssetID)
						assert.Equal(t, targetID, original.ChannelID)
					}
					if tc.preparationFailure {
						require.NoError(t, model.DB.Model(&model.VideoAssetGroupMaterialBinding{}).Where("group_id = ? and library_key = ?", group.ID, record.Asset.MaterialLibraryKey).Updates(map[string]any{"status": model.VideoAssetGroupBindingStatusStale, "upstream_group_id": ""}).Error)
						failGroup.Store(true)
					}
					stored, found, err := model.GetVideoAssetByTokenAndPublicID(8, record.Asset.PublicAssetID)
					require.NoError(t, err)
					require.True(t, found)
					beforeRepairCreates := assetCreates.Load()
					repaired, repairErr := service.RepairUnifiedVideoAssets(context.Background(), 8, targetID, tc.targetProvider, map[string]string{stored.PublicAssetID: stored.UpstreamAssetID}, map[string]string{stored.PublicAssetID: stored.UpstreamAssetID}, "request-repair-effective-group")
					stored, found, err = model.GetVideoAssetByTokenAndPublicID(8, record.Asset.PublicAssetID)
					require.NoError(t, err)
					require.True(t, found)
					if tc.preparationFailure {
						require.NotNil(t, repairErr)
						assert.False(t, repaired)
						assert.Equal(t, model.VideoAssetStatusStale, stored.Status)
						assert.Zero(t, stored.RepairCreateStartedAt)
						assert.Equal(t, beforeRepairCreates, assetCreates.Load(), "组准备失败时不得调用或标记素材创建")
						return
					}
					require.Nil(t, repairErr)
					require.True(t, repaired)
					assert.Equal(t, beforeRepairCreates+1, assetCreates.Load())
					assert.Equal(t, targetID, stored.ChannelID)
					taskCtx := newVideoAssetResolveContext(t, fmt.Sprintf(`{"model":%q,"content":[{"type":"image_url","image_url":{"url":%q}}]}`, modelName, stored.PublicAssetURL()))
					taskCtx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
					taskErr := resolveVideoAssetsForTask(taskCtx, &relaycommon.RelayInfo{OriginModelName: modelName})
					require.Nil(t, taskErr)
					assert.Contains(t, readVideoAssetResolveBody(t, taskCtx), "asset://"+stored.UpstreamAssetID)
					storedGroup, found, err := model.GetVideoAssetGroupByTokenAndID(8, group.ID)
					require.NoError(t, err)
					require.True(t, found)
					expectedPrimaryID := "source-group"
					if tc.primary && tc.rebuild {
						expectedPrimaryID = targetGroupID
					}
					assert.Equal(t, expectedPrimaryID, storedGroup.UpstreamGroupID)
					assert.Equal(t, group.ChannelID, storedGroup.ChannelID)
					binding, found, err := model.GetVideoAssetGroupMaterialBinding(group.ID, record.Asset.MaterialLibraryKey)
					require.NoError(t, err)
					require.True(t, found)
					expectedTargetID := targetGroupID
					if tc.targetType == constant.ChannelTypeAIPing {
						expectedTargetID = ""
					}
					assert.Equal(t, expectedTargetID, binding.UpstreamGroupID)
					expectedGroupCreates := int32(1)
					if tc.targetType == constant.ChannelTypeAIPing {
						expectedGroupCreates = 0
					} else if tc.rebuild && !tc.primary || tc.invalidGroup {
						expectedGroupCreates = 2
					}
					assert.Equal(t, expectedGroupCreates, groupCreates.Load(), "有效目标组应跨请求复用")
					expectedThirdCreates := int32(1)
					if tc.taskTransfer {
						expectedThirdCreates = 3
					}
					assert.Equal(t, expectedThirdCreates, thirdCreates.Load())
					if tc.leasedSnapshot {
						var snapshot model.VideoAssetBinding
						require.NoError(t, model.DB.Where("source_asset_id = ? and target_token_id = ? and library_key = ?", record.Asset.PublicAssetID, 8, record.Asset.MaterialLibraryKey).First(&snapshot).Error)
						assert.Empty(t, snapshot.BindingLeaseOwner)
						assert.Equal(t, stored.UpstreamAssetID, snapshot.UpstreamAssetID, "候选确认后，后续明确修复可以正常推进到新绑定")
					}
				})
			}
		})
	}
}

func TestRewriteVideoAssetValueForTaskAllowsSameUserCrossTokenOnlyDuringTaskResolution(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-cross-token",
		UserID:           7,
		TokenID:          2401,
		Provider:         model.VideoAssetProviderSeedanceBearer,
		AssetType:        "Image",
		Status:           model.VideoAssetStatusCompleted,
		SourceURL:        "https://cdn.example.com/reference.png",
		UpstreamAssetID:  "source-upstream",
		UpstreamAssetURL: "asset://source-upstream",
	}))

	payload := newVideoAssetReferencePayload("asset://asset-cross-token")
	rewrites := make([]videoAssetRewrite, 0, 1)
	err := rewriteVideoAssetValueForTask(7, 2402, true, true, &payload, &rewrites)

	require.NoError(t, err)
	require.Len(t, rewrites, 1)
	assert.True(t, rewrites[0].TaskTransferNeeded)
	assert.Equal(t, newVideoAssetReferencePayload("asset://asset-cross-token"), payload)

	ordinaryPayload := newVideoAssetReferencePayload("asset://asset-cross-token")
	ordinaryRewrites := make([]videoAssetRewrite, 0, 1)
	err = rewriteVideoAssetValue(7, 2402, true, &ordinaryPayload, &ordinaryRewrites)
	assert.Error(t, err)
	assert.Empty(t, ordinaryRewrites)
}

func TestRewriteVideoAssetValueForTaskRejectsDifferentUser(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID: "asset-different-user", UserID: 8, TokenID: 2403,
		Provider: model.VideoAssetProviderSeedanceBearer, AssetType: "Image",
		Status: model.VideoAssetStatusCompleted, SourceURL: "https://cdn.example.com/reference.png",
	}))

	payload := newVideoAssetReferencePayload("asset://asset-different-user")
	rewrites := make([]videoAssetRewrite, 0, 1)
	err := rewriteVideoAssetValueForTask(7, 2404, true, true, &payload, &rewrites)

	assert.Error(t, err)
	assert.Empty(t, rewrites)
}

func TestRewriteVideoAssetValueForTaskCollectsUnknownOfficialPublicAsset(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	payload := newVideoAssetReferencePayload("asset://asset-20260903000100-official")
	rewrites := make([]videoAssetRewrite, 0, 1)
	publicAssetIDs := make(map[string]struct{})
	publicAssetParams := make(map[string]string)

	err := rewriteVideoAssetValueForTaskWithPublicAssetsAndParams(7, 2405, true, true, &payload, &rewrites, publicAssetIDs, publicAssetParams)

	require.NoError(t, err)
	assert.Empty(t, rewrites)
	assert.Equal(t, map[string]struct{}{"asset-20260903000100-official": {}}, publicAssetIDs)
	assert.Equal(t, map[string]string{"asset-20260903000100-official": "content[0].image_url.url"}, publicAssetParams)
	assert.Equal(t, newVideoAssetReferencePayload("asset://asset-20260903000100-official"), payload)

	nestedPayload := any(map[string]any{
		"content": []any{
			map[string]any{"type": "text", "text": "asset://asset-20260903000100-official中的人物"},
			map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": "asset://asset-20260903000100-official"},
			},
		},
	})
	nestedParams := make(map[string]string)
	nestedRewrites := make([]videoAssetRewrite, 0, 1)
	require.NoError(t, rewriteVideoAssetValueForTaskWithPublicAssetsAndParams(7, 2405, true, true, &nestedPayload, &nestedRewrites, make(map[string]struct{}), nestedParams))
	assert.Equal(t, "content[1].image_url.url", nestedParams["asset-20260903000100-official"])

	ordinaryPayload := newVideoAssetReferencePayload("asset://asset-20260903000100-official")
	ordinaryRewrites := make([]videoAssetRewrite, 0, 1)
	assert.Error(t, rewriteVideoAssetValueForTask(7, 2405, true, true, &ordinaryPayload, &ordinaryRewrites))
}

func TestResolveVideoAssetsForTaskTransfersCrossTokenAssetBeforeSubmission(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	const modelName = "doubao-seedance-2-0"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			_, _ = w.Write([]byte(`{"id":"target-upstream-asset","status":"Active"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/target-upstream-asset":
			_, _ = w.Write([]byte(`{"id":"target-upstream-asset","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertVideoAssetResolveChannel(t, 2410, "default", modelName)
	setting := common.GetPointer(`{"asset_base_url":"` + server.URL + `"}`)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 2410).Updates(map[string]any{
		"type":    constant.ChannelTypeTurboVideo,
		"key":     "target-key",
		"setting": setting,
	}).Error)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-source-for-task",
		UserID:           7,
		TokenID:          2409,
		Model:            modelName,
		ChannelID:        2411,
		Provider:         model.VideoAssetProviderSeedanceBearer,
		AssetType:        "Image",
		Status:           model.VideoAssetStatusCompleted,
		DisplayName:      "reference",
		SourceURL:        "https://cdn.example.com/reference.png",
		UpstreamAssetID:  "source-upstream",
		UpstreamAssetURL: "asset://source-upstream",
	}))

	ctx := newVideoAssetResolveContext(t, `{"model":"`+modelName+`","content":[{"type":"image_url","image_url":{"url":"asset://asset-source-for-task"}}]}`)
	ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
	ctx.Set("token_id", 2412)
	info := &relaycommon.RelayInfo{OriginModelName: modelName, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}

	taskErr := resolveVideoAssetsForTask(ctx, info)

	require.Nil(t, taskErr)
	assert.JSONEq(t, `{"model":"`+modelName+`","content":[{"type":"image_url","image_url":{"url":"asset://target-upstream-asset"}}]}`, readVideoAssetResolveBody(t, ctx))
	assert.JSONEq(t, `{"model":"`+modelName+`","content":[{"type":"image_url","image_url":{"url":"asset://asset-source-for-task"}}]}`, string(info.TaskRelayInfo.VideoAssetRepairOriginalBody))
	assert.Equal(t, map[string]string{"asset-source-for-task": "target-upstream-asset"}, info.TaskRelayInfo.VideoAssetRepairBindings)
	assert.True(t, info.TaskRelayInfo.VideoAssetRepairCachedBindings["asset-source-for-task"])
	var source model.VideoAsset
	require.NoError(t, model.DB.Where("public_asset_id = ?", "asset-source-for-task").First(&source).Error)
	assert.Equal(t, 2409, source.TokenID)
	assert.Equal(t, 2411, source.ChannelID)
}

func TestResolveVideoAssetsForTaskCreatesOnlyReferencedTargetBindingsAndPromotesPrimary(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	const modelName = "doubao-seedance-2-0"
	var groupCalls atomic.Int32
	var assetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/assets/"):
			assetID := strings.TrimPrefix(r.URL.Path, "/api/v1/assets/")
			if strings.HasPrefix(assetID, "target-asset-") || strings.HasPrefix(assetID, "upstream-target-") {
				_, _ = w.Write([]byte(fmt.Sprintf(`{"id":%q,"status":"Active"}`, assetID)))
				return
			}
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/groups":
			groupCalls.Add(1)
			_, _ = w.Write([]byte(`{"id":"target-rebound-group"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.Contains(t, string(body), `"group_id":"target-rebound-group"`)
			assetID := fmt.Sprintf("target-asset-%d", assetCalls.Add(1))
			_, _ = w.Write([]byte(fmt.Sprintf(`{"id":%q,"status":"Active"}`, assetID)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()
	channelSetting, err := common.Marshal(relaydto.ChannelSettings{AssetBaseURL: target.URL})
	require.NoError(t, err)
	insertVideoAssetResolveChannel(t, 2420, "default", modelName)
	insertVideoAssetResolveChannel(t, 2421, "legacy", modelName)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 2420).Updates(map[string]any{
		"type": constant.ChannelTypeTurboVideo, "setting": string(channelSetting), "key": "target-key",
	}).Error)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 2421).Updates(map[string]any{
		"type": constant.ChannelTypeTurboVideo, "setting": string(channelSetting), "key": "source-key",
	}).Error)
	oldGroup := &model.VideoAssetGroup{
		PublicGroupID: "group-old-channel", UserID: 7, TokenID: 8, ChannelID: 2421,
		Provider: model.VideoAssetProviderTurboVideo, UpstreamGroupID: "old-upstream-group",
		Name: "old-channel", Status: model.VideoAssetGroupStatusActive,
	}
	targetGroup := &model.VideoAssetGroup{
		PublicGroupID: "group-target-channel", UserID: 7, TokenID: 8, ChannelID: 2420,
		Provider: model.VideoAssetProviderTurboVideo, UpstreamGroupID: "target-existing-group",
		Name: "target-channel", Status: model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(oldGroup))
	require.NoError(t, model.InsertVideoAssetGroup(targetGroup))
	content := make([]string, 0, 8)
	for index := 0; index < 4; index++ {
		publicID := fmt.Sprintf("asset-old-%d", index)
		require.NoError(t, model.InsertVideoAssetForActiveGroup(oldGroup, &model.VideoAsset{
			PublicAssetID: publicID, UserID: 7, TokenID: 8, GroupID: oldGroup.ID,
			Model: modelName, ChannelID: 2421, Provider: model.VideoAssetProviderTurboVideo,
			AssetType: "Image", Status: model.VideoAssetStatusCompleted,
			DisplayName: publicID, SourceURL: fmt.Sprintf("https://cdn.example.com/%s.png", publicID),
			UpstreamAssetID: fmt.Sprintf("upstream-old-%d", index), UpstreamAssetURL: fmt.Sprintf("asset://upstream-old-%d", index),
		}))
		content = append(content, fmt.Sprintf(`{"type":"image_url","image_url":{"url":"asset://%s"}}`, publicID))
	}
	for index := 0; index < 4; index++ {
		publicID := fmt.Sprintf("asset-target-%d", index)
		require.NoError(t, model.InsertVideoAssetForActiveGroup(targetGroup, &model.VideoAsset{
			PublicAssetID: publicID, UserID: 7, TokenID: 8, GroupID: targetGroup.ID,
			Model: modelName, ChannelID: 2420, Provider: model.VideoAssetProviderTurboVideo,
			AssetType: "Image", Status: model.VideoAssetStatusCompleted,
			DisplayName: publicID, SourceURL: fmt.Sprintf("https://cdn.example.com/%s.png", publicID),
			UpstreamAssetID: fmt.Sprintf("upstream-target-%d", index), UpstreamAssetURL: fmt.Sprintf("asset://upstream-target-%d", index),
		}))
		content = append(content, fmt.Sprintf(`{"type":"image_url","image_url":{"url":"asset://%s"}}`, publicID))
	}
	ctx := newVideoAssetResolveContext(t, `{"model":"`+modelName+`","content":[`+strings.Join(content, ",")+`]}`)
	ctx.Request.URL.Path = relayconstant.OfficialVideoTaskPath
	info := &relaycommon.RelayInfo{OriginModelName: modelName}

	taskErr := resolveVideoAssetsForTask(ctx, info)

	require.Nil(t, taskErr)
	assert.Equal(t, int32(1), groupCalls.Load(), "只应为旧素材组创建一次目标组")
	assert.Equal(t, int32(4), assetCalls.Load(), "只应重传本次引用中仍绑定旧渠道的四个素材")
	body := readVideoAssetResolveBody(t, ctx)
	for index := 0; index < 4; index++ {
		assert.Contains(t, body, fmt.Sprintf(`asset://target-asset-%d`, index+1))
		assert.NotContains(t, body, fmt.Sprintf(`asset://upstream-old-%d`, index))
		stored, found, lookupErr := model.GetVideoAssetByTokenAndPublicID(8, fmt.Sprintf("asset-old-%d", index))
		require.NoError(t, lookupErr)
		require.True(t, found)
		assert.Equal(t, 2420, stored.ChannelID)
		assert.Contains(t, stored.UpstreamAssetID, "target-asset-")
		var binding model.VideoAssetBinding
		require.NoError(t, model.DB.Where(
			"source_asset_id = ? and target_token_id = ? and target_channel_id = ? and status = ?",
			fmt.Sprintf("asset-old-%d", index), 8, 2420, model.VideoAssetBindingStatusActive,
		).First(&binding).Error)
		assert.Contains(t, binding.UpstreamAssetID, "target-asset-")
		assert.True(t, binding.IsPrimary)
		var original model.VideoAssetBinding
		require.NoError(t, model.DB.Where("source_asset_id = ? and target_token_id = ? and target_channel_id = ?", stored.PublicAssetID, 8, 2421).First(&original).Error)
		assert.Equal(t, fmt.Sprintf("upstream-old-%d", index), original.UpstreamAssetID)
		assert.False(t, original.IsPrimary)
	}
	for index := 0; index < 4; index++ {
		assert.Contains(t, body, fmt.Sprintf(`asset://upstream-target-%d`, index))
	}
	storedGroup, found, err := model.GetVideoAssetGroupByTokenAndPublicID(8, oldGroup.PublicGroupID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, 2421, storedGroup.ChannelID)
	assert.Equal(t, "old-upstream-group", storedGroup.UpstreamGroupID)
	var targetGroupBinding model.VideoAssetGroupMaterialBinding
	require.NoError(t, model.DB.Where(
		"group_id = ? and channel_id = ? and status = ?", oldGroup.ID, 2420, model.VideoAssetGroupBindingStatusActive,
	).First(&targetGroupBinding).Error)
	assert.Equal(t, "target-rebound-group", targetGroupBinding.UpstreamGroupID)
}
