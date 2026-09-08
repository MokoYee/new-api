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
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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

	payload := any(map[string]any{"url": "asset://asset-cross-token"})
	rewrites := make([]videoAssetRewrite, 0, 1)
	err := rewriteVideoAssetValueForTask(7, 2402, true, true, &payload, &rewrites)

	require.NoError(t, err)
	require.Len(t, rewrites, 1)
	assert.True(t, rewrites[0].TaskTransferNeeded)
	assert.Equal(t, "asset://asset-cross-token", payload.(map[string]any)["url"])

	ordinaryPayload := any(map[string]any{"url": "asset://asset-cross-token"})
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

	payload := any(map[string]any{"url": "asset://asset-different-user"})
	rewrites := make([]videoAssetRewrite, 0, 1)
	err := rewriteVideoAssetValueForTask(7, 2404, true, true, &payload, &rewrites)

	assert.Error(t, err)
	assert.Empty(t, rewrites)
}

func TestRewriteVideoAssetValueForTaskCollectsUnknownOfficialPublicAsset(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	payload := any(map[string]any{"url": "asset://asset-20260903000100-official"})
	rewrites := make([]videoAssetRewrite, 0, 1)
	publicAssetIDs := make(map[string]struct{})
	publicAssetParams := make(map[string]string)

	err := rewriteVideoAssetValueForTaskWithPublicAssetsAndParams(7, 2405, true, true, &payload, &rewrites, publicAssetIDs, publicAssetParams)

	require.NoError(t, err)
	assert.Empty(t, rewrites)
	assert.Equal(t, map[string]struct{}{"asset-20260903000100-official": {}}, publicAssetIDs)
	assert.Equal(t, map[string]string{"asset-20260903000100-official": "url"}, publicAssetParams)
	assert.Equal(t, "asset://asset-20260903000100-official", payload.(map[string]any)["url"])

	nestedPayload := any(map[string]any{
		"content": []any{
			map[string]any{
				"image_url": map[string]any{"url": "asset://asset-20260903000100-official"},
			},
		},
	})
	nestedParams := make(map[string]string)
	nestedRewrites := make([]videoAssetRewrite, 0, 1)
	require.NoError(t, rewriteVideoAssetValueForTaskWithPublicAssetsAndParams(7, 2405, true, true, &nestedPayload, &nestedRewrites, make(map[string]struct{}), nestedParams))
	assert.Equal(t, "content[0].image_url.url", nestedParams["asset-20260903000100-official"])

	ordinaryPayload := any(map[string]any{"url": "asset://asset-20260903000100-official"})
	ordinaryRewrites := make([]videoAssetRewrite, 0, 1)
	assert.Error(t, rewriteVideoAssetValueForTask(7, 2405, true, true, &ordinaryPayload, &ordinaryRewrites))
}

func TestResolveVideoAssetsForTaskTransfersCrossTokenAssetBeforeSubmission(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	const modelName = "doubao-seedance-2-0"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/api/v1/assets", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"target-upstream-asset","status":"Active"}`))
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

func TestResolveVideoAssetsForTaskCreatesOnlyReferencedTargetBindingsWithoutReplacingPrimary(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	const modelName = "doubao-seedance-2-0"
	var groupCalls atomic.Int32
	var assetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/assets/"):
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
		assert.Equal(t, 2421, stored.ChannelID)
		assert.Equal(t, fmt.Sprintf("upstream-old-%d", index), stored.UpstreamAssetID)
		var binding model.VideoAssetBinding
		require.NoError(t, model.DB.Where(
			"source_asset_id = ? and target_token_id = ? and target_channel_id = ? and status = ?",
			fmt.Sprintf("asset-old-%d", index), 8, 2420, model.VideoAssetBindingStatusActive,
		).First(&binding).Error)
		assert.Contains(t, binding.UpstreamAssetID, "target-asset-")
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
