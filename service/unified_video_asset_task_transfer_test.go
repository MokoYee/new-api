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
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
}

func TestReuploadUnifiedVideoAssetsForTaskRecreatesMissingCachedBinding(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets" {
			assetID := fmt.Sprintf("target-asset-%d", createCalls.Add(1))
			_, _ = w.Write([]byte(fmt.Sprintf(`{"id":%q,"status":"Active"}`, assetID)))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/target-asset-1" {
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
			if getCalls.Add(1) == 1 {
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
	assert.GreaterOrEqual(t, getCalls.Load(), int32(2), "异步素材必须轮询到 Active")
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
	var deleteCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodDelete && r.URL.Path == "/api/v1/assets/target-ok" {
			deleteCalls.Add(1)
			_, _ = io.WriteString(w, `{}`)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/assets" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"name":"fail"`) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"rejected"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"target-ok","status":"Active"}`)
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
