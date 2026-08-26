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
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRewriteVideoAssetValueForTaskAllowsSameUserCrossTokenOnlyDuringTaskResolution(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-cross-token",
		UserID:           7,
		TokenID:          2401,
		Provider:         model.VideoAssetProviderK23Seedance,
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
		Provider: model.VideoAssetProviderK23Seedance, AssetType: "Image",
		Status: model.VideoAssetStatusCompleted, SourceURL: "https://cdn.example.com/reference.png",
	}))

	payload := any(map[string]any{"url": "asset://asset-different-user"})
	rewrites := make([]videoAssetRewrite, 0, 1)
	err := rewriteVideoAssetValueForTask(7, 2404, true, true, &payload, &rewrites)

	assert.Error(t, err)
	assert.Empty(t, rewrites)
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
		Provider:         model.VideoAssetProviderK23Seedance,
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
	assert.Nil(t, info.TaskRelayInfo.VideoAssetRepairOriginalBody)
	var source model.VideoAsset
	require.NoError(t, model.DB.Where("public_asset_id = ?", "asset-source-for-task").First(&source).Error)
	assert.Equal(t, 2409, source.TokenID)
	assert.Equal(t, 2411, source.ChannelID)
}
