package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ecloudDanceTestChannel(baseURL string) *model.Channel {
	channel := &model.Channel{
		Id:   10022,
		Type: constant.ChannelTypeECloudDance,
		Key:  "video-key|material-access|material-secret",
	}
	channel.SetSetting(dto.ChannelSettings{AssetBaseURL: baseURL, AssetPoolID: "CIDC-CORE-00"})
	return channel
}

func useECloudDanceMaterialTestClient(t *testing.T, server *httptest.Server) {
	t.Helper()
	originalClient := httpClient
	httpClient = server.Client()
	t.Cleanup(func() { httpClient = originalClient })
}

func writeECloudDanceMaterialResponse(t *testing.T, w http.ResponseWriter, status int, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, err := io.WriteString(w, body)
	require.NoError(t, err)
}

func TestECloudDanceMaterialFallbackGroupLifecycle(t *testing.T) {
	var createGroupHits atomic.Int32
	var createAssetHits atomic.Int32
	var deleteAssetHits atomic.Int32
	var deleteGroupHits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "CIDC-CORE-00", r.Header.Get("pool-id"))
		assert.Equal(t, "material-access", r.URL.Query().Get("AccessKey"))
		assert.NotEmpty(t, r.URL.Query().Get("Signature"))
		switch {
		case r.Method == http.MethodPost && r.URL.Path == ecloudDanceAssetGroupPath:
			createGroupHits.Add(1)
			writeECloudDanceMaterialResponse(t, w, http.StatusOK, `{"state":"OK","body":{"groupId":"group-upstream"}}`)
		case r.Method == http.MethodPost && r.URL.Path == ecloudDanceAssetPath:
			createAssetHits.Add(1)
			requestBody, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.JSONEq(t, `{"groupId":"group-upstream","assetName":"first-frame","assetUrl":"https://source.example.com/image.jpg","assetType":"Image"}`, string(requestBody))
			writeECloudDanceMaterialResponse(t, w, http.StatusOK, `{"state":"OK","body":"asset-upstream"}`)
		case r.Method == http.MethodDelete && r.URL.Path == ecloudDanceAssetPath+"/asset-upstream":
			deleteAssetHits.Add(1)
			writeECloudDanceMaterialResponse(t, w, http.StatusOK, `{"state":"OK","body":null}`)
		case r.Method == http.MethodDelete && r.URL.Path == ecloudDanceAssetGroupPath+"/group-upstream":
			deleteGroupHits.Add(1)
			writeECloudDanceMaterialResponse(t, w, http.StatusOK, `{"state":"OK","body":null}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useECloudDanceMaterialTestClient(t, server)
	channel := ecloudDanceTestChannel(server.URL)
	adapter := ecloudDanceVideoMaterialAdapter{}

	binding, adapterErr := adapter.CreateAsset(context.Background(), channel, videoMaterialAssetInput{
		Name: "first-frame", URL: "https://source.example.com/image.jpg", AssetType: "Image",
	})
	require.Nil(t, adapterErr)
	assert.Equal(t, "group-upstream", binding.UpstreamGroupID)
	assert.Equal(t, "group-upstream", binding.UpstreamRecordID)
	assert.Equal(t, "asset-upstream", binding.UpstreamAssetID)
	assert.Equal(t, "asset://asset-upstream", binding.UpstreamAssetURL)

	deleteErr := adapter.DeleteAsset(context.Background(), channel, &model.VideoAsset{
		UpstreamAssetID: "asset-upstream", UpstreamRecordID: "group-upstream",
	})
	require.Nil(t, deleteErr)
	assert.EqualValues(t, 1, createGroupHits.Load())
	assert.EqualValues(t, 1, createAssetHits.Load())
	assert.EqualValues(t, 1, deleteAssetHits.Load())
	assert.EqualValues(t, 1, deleteGroupHits.Load())
}

func TestECloudDanceMaterialCreateCleansFallbackGroupOnlyAfterConfirmedRejection(t *testing.T) {
	testCases := []struct {
		name            string
		assetStatus     int
		wantUnknown     bool
		wantGroupDelete int32
	}{
		{name: "confirmed bad request", assetStatus: http.StatusBadRequest, wantGroupDelete: 1},
		{name: "unknown server failure", assetStatus: http.StatusServiceUnavailable, wantUnknown: true},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			var deleteGroupHits atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == ecloudDanceAssetGroupPath:
					writeECloudDanceMaterialResponse(t, w, http.StatusOK, `{"state":"OK","body":{"groupId":"group-upstream"}}`)
				case r.Method == http.MethodPost && r.URL.Path == ecloudDanceAssetPath:
					writeECloudDanceMaterialResponse(t, w, testCase.assetStatus, `{"state":"ERROR","errorCode":"InvalidParameter","errorMessage":"invalid source URL"}`)
				case r.Method == http.MethodDelete && r.URL.Path == ecloudDanceAssetGroupPath+"/group-upstream":
					deleteGroupHits.Add(1)
					writeECloudDanceMaterialResponse(t, w, http.StatusOK, `{"state":"OK","body":null}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			useECloudDanceMaterialTestClient(t, server)

			_, adapterErr := (ecloudDanceVideoMaterialAdapter{}).CreateAsset(
				context.Background(),
				ecloudDanceTestChannel(server.URL),
				videoMaterialAssetInput{Name: "first-frame", URL: "https://source.example.com/image.jpg", AssetType: "Image"},
			)
			require.NotNil(t, adapterErr)
			assert.Equal(t, testCase.wantUnknown, adapterErr.OutcomeUnknown)
			assert.Equal(t, "InvalidParameter", adapterErr.UpstreamCode)
			assert.Equal(t, "invalid source URL", adapterErr.UpstreamMessage)
			assert.Equal(t, testCase.wantGroupDelete, deleteGroupHits.Load())
		})
	}
}

func TestECloudDanceMaterialRefreshMapsTerminalStateAndError(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, ecloudDanceAssetPath+"/asset-upstream", r.URL.Path)
		writeECloudDanceMaterialResponse(t, w, http.StatusOK, `{
			"state":"OK",
				"body":{"assetId":"asset-upstream","groupId":"group-upstream","status":"FAILED","errorCode":"SOURCE_DOWNLOAD_FAILED","errorMessage":"source download failed"}
		}`)
	}))
	defer server.Close()
	useECloudDanceMaterialTestClient(t, server)

	binding, adapterErr := (ecloudDanceVideoMaterialAdapter{}).RefreshAsset(
		context.Background(),
		ecloudDanceTestChannel(server.URL),
		&model.VideoAsset{UpstreamAssetID: "asset-upstream", UpstreamRecordID: "fallback-group"},
	)
	require.Nil(t, adapterErr)
	assert.Equal(t, "failed", binding.Status)
	assert.Equal(t, "SOURCE_DOWNLOAD_FAILED", binding.ErrorCode)
	assert.Equal(t, "source download failed", binding.Error)
	assert.Equal(t, "fallback-group", binding.UpstreamRecordID)
}

func TestECloudDanceAdapterIsRegisteredForUnifiedMaterialFlow(t *testing.T) {
	channel := ecloudDanceTestChannel("https://material.example.com")
	adapter := videoMaterialAdapterForChannel(channel)
	require.NotNil(t, adapter)
	assert.Equal(t, model.VideoAssetProviderECloudDance, adapter.Provider())
	assert.True(t, IsUnifiedVideoMaterialProvider(model.VideoAssetProviderECloudDance))
	provider, ok := UnifiedVideoMaterialProviderForChannel(channel)
	assert.True(t, ok)
	assert.Equal(t, model.VideoAssetProviderECloudDance, provider)
}
