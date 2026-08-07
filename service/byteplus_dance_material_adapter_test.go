package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func bytePlusDanceTestChannel(baseURL string) *model.Channel {
	channel := &model.Channel{
		Id:   constant.ChannelTypeBytePlusDance,
		Type: constant.ChannelTypeBytePlusDance,
		Key:  "video-key|material-access|material-secret",
	}
	channel.SetSetting(dto.ChannelSettings{
		AssetBaseURL:     baseURL,
		AssetRegion:      "ap-southeast-1",
		AssetProjectName: "production",
	})
	return channel
}

func useBytePlusMaterialTestClient(t *testing.T, server *httptest.Server) {
	t.Helper()
	originalClient := httpClient
	httpClient = server.Client()
	t.Cleanup(func() { httpClient = originalClient })
}

func writeBytePlusMaterialResponse(t *testing.T, w http.ResponseWriter, status int, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, err := io.WriteString(w, body)
	require.NoError(t, err)
}

func TestBytePlusMaterialFallbackLifecycleUsesChannelProjectName(t *testing.T) {
	var createGroupHits atomic.Int32
	var createAssetHits atomic.Int32
	var deleteAssetHits atomic.Int32
	var deleteGroupHits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, bytePlusMaterialVersion, r.URL.Query().Get("Version"))
		assert.Contains(t, r.Header.Get("Authorization"), "Credential=material-access/")
		assert.NotEmpty(t, r.Header.Get("X-Content-Sha256"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			createGroupHits.Add(1)
			var request bytePlusCreateGroupRequest
			require.NoError(t, common.Unmarshal(body, &request))
			assert.True(t, strings.HasPrefix(request.Name, "material-"))
			assert.Equal(t, model.VideoAssetGroupTypeAIGC, request.GroupType)
			assert.Equal(t, "production", request.ProjectName)
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-group"},"Result":{"Id":"group-upstream"}}`)
		case "CreateAsset":
			createAssetHits.Add(1)
			assert.JSONEq(t, `{"GroupId":"group-upstream","Name":"first-frame","URL":"https://source.example.com/image.jpg","AssetType":"Image","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-asset"},"Result":{"Id":"asset-upstream"}}`)
		case "DeleteAsset":
			deleteAssetHits.Add(1)
			assert.JSONEq(t, `{"Id":"asset-upstream","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-delete-asset"},"Result":{}}`)
		case "DeleteAssetGroup":
			deleteGroupHits.Add(1)
			assert.JSONEq(t, `{"Id":"group-upstream","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-delete-group"},"Result":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useBytePlusMaterialTestClient(t, server)
	adapter := bytePlusDanceVideoMaterialAdapter{}

	binding, adapterErr := adapter.CreateAsset(context.Background(), bytePlusDanceTestChannel(server.URL), videoMaterialAssetInput{
		Name: "first-frame", URL: "https://source.example.com/image.jpg", AssetType: "Image",
	})
	require.Nil(t, adapterErr)
	assert.Equal(t, "asset-upstream", binding.UpstreamAssetID)
	assert.Equal(t, "group-upstream", binding.UpstreamRecordID)

	deleteErr := adapter.DeleteAsset(context.Background(), bytePlusDanceTestChannel(server.URL), &model.VideoAsset{
		UpstreamAssetID: "asset-upstream", UpstreamRecordID: "group-upstream", ProjectName: "client-project",
	})
	require.Nil(t, deleteErr)
	assert.EqualValues(t, 1, createGroupHits.Load())
	assert.EqualValues(t, 1, createAssetHits.Load())
	assert.EqualValues(t, 1, deleteAssetHits.Load())
	assert.EqualValues(t, 1, deleteGroupHits.Load())
}

func TestBytePlusMaterialUsesExplicitProjectAndMapsAssetFailure(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.JSONEq(t, `{"Id":"asset-upstream","ProjectName":"production"}`, string(body))
		writeBytePlusMaterialResponse(t, w, http.StatusOK, `{
			"ResponseMetadata":{"RequestId":"req-get"},
			"Result":{"Id":"asset-upstream","GroupId":"group-upstream","Status":"Failed","ProjectName":"production","Error":{"Code":"DOWNLOAD_FAILED","Message":"source timed out"}}
		}`)
	}))
	defer server.Close()
	useBytePlusMaterialTestClient(t, server)

	binding, adapterErr := (bytePlusDanceVideoMaterialAdapter{}).RefreshAsset(
		context.Background(),
		bytePlusDanceTestChannel(server.URL),
		&model.VideoAsset{UpstreamAssetID: "asset-upstream", ProjectName: "client-project"},
	)
	require.Nil(t, adapterErr)
	assert.Equal(t, "failed", binding.Status)
	assert.Equal(t, "DOWNLOAD_FAILED", binding.ErrorCode)
	assert.Equal(t, "source timed out", binding.Error)
}

func TestBytePlusMaterialCreateUsesExplicitProject(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			assert.JSONEq(t, `{"Name":"production-group","GroupType":"AIGC","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-group"},"Result":{"Id":"group-upstream"}}`)
		case "CreateAsset":
			assert.JSONEq(t, `{"GroupId":"group-upstream","Name":"first-frame","URL":"https://source.example.com/image.jpg","AssetType":"Image","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-asset"},"Result":{"Id":"asset-upstream"}}`)
		case "UpdateAssetGroup":
			assert.JSONEq(t, `{"Id":"group-upstream","Name":"renamed-group","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-update-group"},"Result":{}}`)
		case "UpdateAsset":
			assert.JSONEq(t, `{"Id":"asset-upstream","Name":"renamed-asset","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-update-asset"},"Result":{}}`)
		case "DeleteAsset":
			assert.JSONEq(t, `{"Id":"asset-upstream","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-delete-asset"},"Result":{}}`)
		case "DeleteAssetGroup":
			assert.JSONEq(t, `{"Id":"group-upstream","ProjectName":"production"}`, string(body))
			writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-delete-group"},"Result":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useBytePlusMaterialTestClient(t, server)
	adapter := bytePlusDanceVideoMaterialAdapter{}
	channel := bytePlusDanceTestChannel(server.URL)

	groupID, groupErr := adapter.CreateGroup(context.Background(), channel, videoMaterialGroupInput{
		Name: "production-group", GroupType: model.VideoAssetGroupTypeAIGC,
	})
	require.Nil(t, groupErr)
	assert.Equal(t, "group-upstream", groupID)

	binding, assetErr := adapter.CreateAsset(context.Background(), channel, videoMaterialAssetInput{
		UpstreamGroupID: groupID,
		Name:            "first-frame",
		URL:             "https://source.example.com/image.jpg",
		AssetType:       "Image",
	})
	require.Nil(t, assetErr)
	assert.Equal(t, "asset-upstream", binding.UpstreamAssetID)

	require.Nil(t, adapter.UpdateGroup(context.Background(), channel, groupID, videoMaterialGroupInput{
		Name: "renamed-group", GroupType: model.VideoAssetGroupTypeAIGC,
	}))
	require.Nil(t, adapter.UpdateAsset(context.Background(), channel, binding.UpstreamAssetID, "renamed-asset"))
	require.Nil(t, adapter.DeleteAsset(context.Background(), channel, &model.VideoAsset{
		UpstreamAssetID: binding.UpstreamAssetID, ProjectName: "client-project",
	}))
	require.Nil(t, adapter.DeleteGroup(context.Background(), channel, groupID))
}

func TestBytePlusMaterialServerErrorIsOutcomeUnknown(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeBytePlusMaterialResponse(t, w, http.StatusServiceUnavailable, `{
			"ResponseMetadata":{"Error":{"Code":"ServiceUnavailable","Message":"try later"}}
		}`)
	}))
	defer server.Close()
	useBytePlusMaterialTestClient(t, server)

	_, adapterErr := (bytePlusDanceVideoMaterialAdapter{}).CreateAsset(
		context.Background(),
		bytePlusDanceTestChannel(server.URL),
		videoMaterialAssetInput{UpstreamGroupID: "group-upstream", Name: "asset", URL: "https://source.example.com/a.jpg", AssetType: "Image"},
	)
	require.NotNil(t, adapterErr)
	assert.True(t, adapterErr.OutcomeUnknown)
	assert.Equal(t, http.StatusServiceUnavailable, adapterErr.StatusCode)
	assert.Equal(t, "ServiceUnavailable", adapterErr.UpstreamCode)
	assert.Equal(t, "try later", adapterErr.UpstreamMessage)
}

func TestBytePlusAdapterIsRegisteredForUnifiedMaterialFlow(t *testing.T) {
	channel := bytePlusDanceTestChannel("https://ark.ap-southeast-1.byteplusapi.com")
	adapter := videoMaterialAdapterForChannel(channel)
	require.NotNil(t, adapter)
	assert.Equal(t, model.VideoAssetProviderBytePlusDance, adapter.Provider())
	assert.True(t, IsUnifiedVideoMaterialProvider(model.VideoAssetProviderBytePlusDance))
	provider, ok := UnifiedVideoMaterialProviderForChannel(channel)
	assert.True(t, ok)
	assert.Equal(t, model.VideoAssetProviderBytePlusDance, provider)
	_, supportsGroupUpdate := adapter.(videoMaterialGroupUpdater)
	_, supportsAssetUpdate := adapter.(videoMaterialAssetUpdater)
	assert.True(t, supportsGroupUpdate)
	assert.True(t, supportsAssetUpdate)

	_, ecloudSupportsGroupUpdate := videoMaterialAdapterForProvider(model.VideoAssetProviderECloudDance).(videoMaterialGroupUpdater)
	_, ecloudSupportsAssetUpdate := videoMaterialAdapterForProvider(model.VideoAssetProviderECloudDance).(videoMaterialAssetUpdater)
	assert.False(t, ecloudSupportsGroupUpdate)
	assert.False(t, ecloudSupportsAssetUpdate)
}

func TestNormalizeUnifiedVideoMaterialProjectNameDefaultsOnlyWhenAbsent(t *testing.T) {
	projectName, err := normalizeUnifiedVideoMaterialProjectName("")
	require.NoError(t, err)
	assert.Equal(t, "default", projectName)

	projectName, err = normalizeUnifiedVideoMaterialProjectName(" production ")
	require.NoError(t, err)
	assert.Equal(t, "production", projectName)
}

func TestBytePlusMaterialRequestBodyDoesNotContainCredentials(t *testing.T) {
	body, err := common.Marshal(bytePlusCreateAssetRequest{
		GroupID: "group", URL: "https://source.example.com/a.jpg", AssetType: "Image", ProjectName: "default",
	})
	require.NoError(t, err)
	assert.NotContains(t, string(body), "material-access")
	assert.NotContains(t, string(body), "material-secret")
}
