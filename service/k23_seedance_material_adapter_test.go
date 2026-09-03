package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	k23pkg "github.com/QuantumNous/new-api/pkg/k23seedance"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func k23MaterialTestChannel(baseURL string) *model.Channel {
	channel := &model.Channel{
		Id: constant.ChannelTypeK23Seedance, Type: constant.ChannelTypeK23Seedance,
		Key: "sk-k23", BaseURL: &baseURL,
	}
	channel.SetSetting(dto.ChannelSettings{AssetProjectName: "default"})
	return channel
}

func useK23MaterialTestClient(t *testing.T, server *httptest.Server) {
	t.Helper()
	originalClient := httpClient
	httpClient = server.Client()
	t.Cleanup(func() { httpClient = originalClient })
}

func writeK23MaterialResponse(t *testing.T, w http.ResponseWriter, status int, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, err := io.WriteString(w, body)
	require.NoError(t, err)
}

func TestK23MaterialLifecycleUsesBearerActionProtocol(t *testing.T) {
	var deleteGroupHits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer sk-k23", r.Header.Get("Authorization"))
		assert.Equal(t, "/assets/", r.URL.Path)
		assert.Equal(t, k23MaterialVersion, r.URL.Query().Get("Version"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			assert.JSONEq(t, `{"Name":"material-test","Description":"test group","GroupType":"AIGC","ProjectName":"default"}`, string(body))
			writeK23MaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-group"},"Result":{"Id":"group-upstream"}}`)
		case "CreateAsset":
			assert.JSONEq(t, `{"GroupId":"group-upstream","Name":"reference","URL":"https://source.example.com/reference.png","AssetType":"Image","ProjectName":"default"}`, string(body))
			writeK23MaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-asset"},"Result":{"Id":"asset-upstream"}}`)
		case "GetAsset":
			assert.JSONEq(t, `{"Id":"asset-upstream","ProjectName":"default"}`, string(body))
			writeK23MaterialResponse(t, w, http.StatusOK, `{
				"ResponseMetadata":{"RequestId":"req-detail"},
				"Result":{"Id":"asset-upstream","GroupId":"group-upstream","Status":"Active","URL":"https://cdn.example.com/reference.png"}
			}`)
		case "UpdateAsset":
			assert.JSONEq(t, `{"Id":"asset-upstream","Name":"reference-v2","ProjectName":"default"}`, string(body))
			writeK23MaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-update"},"Result":{}}`)
		case "DeleteAsset":
			assert.JSONEq(t, `{"Id":"asset-upstream","ProjectName":"default"}`, string(body))
			writeK23MaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-delete"},"Result":{}}`)
		case "DeleteAssetGroup":
			deleteGroupHits.Add(1)
			assert.JSONEq(t, `{"Id":"group-upstream","ProjectName":"default"}`, string(body))
			writeK23MaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-delete-group"},"Result":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useK23MaterialTestClient(t, server)
	channel := k23MaterialTestChannel(server.URL)
	adapter := k23SeedanceVideoMaterialAdapter{}

	groupID, groupErr := adapter.CreateGroup(context.Background(), channel, videoMaterialGroupInput{
		Name: "material-test", Description: "test group", GroupType: model.VideoAssetGroupTypeAIGC,
	})
	require.Nil(t, groupErr)
	assert.Equal(t, "group-upstream", groupID)

	binding, assetErr := adapter.CreateAsset(context.Background(), channel, videoMaterialAssetInput{
		UpstreamGroupID: groupID, Name: "reference", URL: "https://source.example.com/reference.png", AssetType: "Image",
	})
	require.Nil(t, assetErr)
	assert.Equal(t, "pending", binding.Status)
	assert.Equal(t, "asset-upstream", binding.UpstreamAssetID)
	assert.Equal(t, "asset://asset-upstream", binding.UpstreamAssetURL)
	assert.Empty(t, binding.UpstreamRecordID)

	asset := &model.VideoAsset{UpstreamAssetID: binding.UpstreamAssetID}
	refreshed, refreshErr := adapter.RefreshAsset(context.Background(), channel, asset)
	require.Nil(t, refreshErr)
	assert.Equal(t, model.VideoAssetStatusCompleted, refreshed.Status)
	assert.Equal(t, "group-upstream", refreshed.UpstreamGroupID)
	asset.RawResponse = refreshed.RawResponse
	assert.Equal(t, "https://cdn.example.com/reference.png", adapter.publicAssetURL(asset))

	require.Nil(t, adapter.UpdateAsset(context.Background(), channel, binding.UpstreamAssetID, "reference-v2"))
	require.Nil(t, adapter.DeleteAsset(context.Background(), channel, asset))
	require.Nil(t, adapter.DeleteGroup(context.Background(), channel, groupID))
	assert.EqualValues(t, 1, deleteGroupHits.Load())
}

func TestK23VisualValidationUsesOfficialActionContract(t *testing.T) {
	logBuffer := captureVideoMaterialTestLogs(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer sk-k23", r.Header.Get("Authorization"))
		assert.Equal(t, "/assets/", r.URL.Path)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.URL.Query().Get("Action") {
		case "CreateVisualValidateSession":
			assert.JSONEq(t, `{"CallbackURL":"https://www.example.com/callback","ProjectName":"default"}`, string(body))
			writeK23MaterialResponse(t, w, http.StatusOK, `{
				"BytedToken":"vvs-k23-session",
				"H5Link":"https://ark.volcengine.com/verify/h5?byted_token=vvs-k23-session",
				"CallbackURL":"https://www.example.com/callback"
			}`)
		case "GetVisualValidateResult":
			assert.JSONEq(t, `{"BytedToken":"vvs-k23-session","ProjectName":"default"}`, string(body))
			writeK23MaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-result"},"Result":{"GroupId":"group-liveness-k23"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useK23MaterialTestClient(t, server)
	channel := k23MaterialTestChannel(server.URL)
	adapter := k23SeedanceVideoMaterialAdapter{}

	session, adapterErr := adapter.CreateVisualValidationSession(context.Background(), channel, videoMaterialVisualValidationInput{
		CallbackURL: "https://www.example.com/callback", ProjectName: "default",
	})
	require.Nil(t, adapterErr)
	require.NotNil(t, session)
	assert.Equal(t, "vvs-k23-session", session.BytedToken)
	assert.Contains(t, session.H5Link, "vvs-k23-session")

	groupID, adapterErr := adapter.GetVisualValidationResult(context.Background(), channel, session.BytedToken, "default")
	require.Nil(t, adapterErr)
	assert.Equal(t, "group-liveness-k23", groupID)
	assert.NotContains(t, logBuffer.String(), "vvs-k23-session")
}

func TestK23UngroupedAssetReusesInternalFallbackGroup(t *testing.T) {
	require.NoError(t, model.DB.AutoMigrate(
		&model.MaterialLibrary{}, &model.MaterialLibraryChannel{}, &model.VideoAssetFallbackGroup{}, &model.VideoAsset{},
		&model.VideoAssetBinding{}, &model.VideoAssetGroupMaterialBinding{},
	))
	t.Cleanup(func() {
		model.DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.VideoAssetFallbackGroup{})
		model.DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.VideoAsset{})
	})
	var deleteGroupHits atomic.Int32
	var createGroupHits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			createGroupHits.Add(1)
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.JSONEq(t, `{"Name":"material","GroupType":"AIGC","ProjectName":"default"}`, string(body))
			writeK23MaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"group-fallback"}}`)
		case "CreateAsset":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.JSONEq(t, `{"GroupId":"group-fallback","Name":"reference","URL":"https://source.example.com/reference.png","AssetType":"Image","ProjectName":"default"}`, string(body))
			writeK23MaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"asset-upstream"}}`)
		case "DeleteAsset":
			writeK23MaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{}}`)
		case "DeleteAssetGroup":
			deleteGroupHits.Add(1)
			writeK23MaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useK23MaterialTestClient(t, server)
	adapter := k23SeedanceVideoMaterialAdapter{}
	channel := k23MaterialTestChannel(server.URL)

	groupID, adapterErr := adapter.EnsureFallbackAssetGroup(context.Background(), channel, 805)
	require.Nil(t, adapterErr)
	assert.Equal(t, "group-fallback", groupID)
	reusedGroupID, adapterErr := adapter.EnsureFallbackAssetGroup(context.Background(), channel, 805)
	require.Nil(t, adapterErr)
	assert.Equal(t, groupID, reusedGroupID)
	assert.EqualValues(t, 1, createGroupHits.Load())

	binding, adapterErr := adapter.CreateAsset(context.Background(), channel, videoMaterialAssetInput{
		UpstreamGroupID: groupID, FallbackGroup: true,
		Name: "reference", URL: "https://source.example.com/reference.png", AssetType: "Image",
	})
	require.Nil(t, adapterErr)
	assert.Equal(t, "group-fallback", binding.UpstreamGroupID)
	assert.Equal(t, "group-fallback", binding.UpstreamRecordID)

	require.Nil(t, adapter.DeleteAsset(context.Background(), channel, &model.VideoAsset{
		ID: 1, TokenID: 805, Provider: model.VideoAssetProviderK23Seedance,
		UpstreamAssetID: binding.UpstreamAssetID, UpstreamRecordID: binding.UpstreamRecordID,
	}))
	assert.Zero(t, deleteGroupHits.Load(), "共享兜底组不能随单个素材删除")
}

func TestK23SupportsOfficialAssetTypes(t *testing.T) {
	tests := []struct {
		assetType string
		url       string
	}{
		{assetType: "Image", url: "https://source.example.com/reference.png"},
		{assetType: "Video", url: "https://source.example.com/reference.mp4"},
		{assetType: "Audio", url: "https://source.example.com/reference.mp3"},
	}

	for _, test := range tests {
		t.Run(test.assetType, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "CreateAsset", r.URL.Query().Get("Action"))
				var request k23CreateAssetRequest
				require.NoError(t, common.DecodeJson(r.Body, &request))
				assert.Equal(t, test.assetType, request.AssetType)
				assert.Equal(t, test.url, request.URL)
				writeK23MaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"asset-upstream"}}`)
			}))
			defer server.Close()
			useK23MaterialTestClient(t, server)

			binding, adapterErr := (k23SeedanceVideoMaterialAdapter{}).CreateAsset(
				context.Background(),
				k23MaterialTestChannel(server.URL),
				videoMaterialAssetInput{
					UpstreamGroupID: "group-upstream",
					Name:            "reference",
					URL:             test.url,
					AssetType:       test.assetType,
				},
			)

			require.Nil(t, adapterErr)
			assert.Equal(t, "asset-upstream", binding.UpstreamAssetID)
		})
	}
}

func TestK23RejectsAssetTypeOutsideOfficialContractBeforeCreatingFallbackGroup(t *testing.T) {
	var upstreamHits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		writeK23MaterialResponse(t, w, http.StatusInternalServerError, `{}`)
	}))
	defer server.Close()
	useK23MaterialTestClient(t, server)

	adapter := k23SeedanceVideoMaterialAdapter{}
	_, adapterErr := adapter.CreateAsset(context.Background(), k23MaterialTestChannel(server.URL), videoMaterialAssetInput{
		Name: "reference", URL: "https://source.example.com/reference.bin", AssetType: "Document",
	})

	require.NotNil(t, adapterErr)
	assert.ErrorContains(t, adapterErr, "AssetType must be Image, Video, or Audio")
	assert.Zero(t, upstreamHits.Load())
}

func TestK23MaterialDistinguishesConfirmedAndUnknownFailures(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		body        string
		wantUnknown bool
		wantCode    string
	}{
		{
			name: "confirmed business rejection", status: http.StatusBadRequest,
			body:     `{"ResponseMetadata":{"Error":{"Code":"InvalidParameter","Message":"invalid source URL"}}}`,
			wantCode: "InvalidParameter",
		},
		{
			name: "server failure", status: http.StatusServiceUnavailable,
			body:        `{"ResponseMetadata":{"Error":{"Code":"ServiceUnavailable","Message":"try later"}}}`,
			wantUnknown: true, wantCode: "ServiceUnavailable",
		},
		{
			name: "malformed success", status: http.StatusOK, body: `not-json`,
			wantUnknown: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeK23MaterialResponse(t, w, test.status, test.body)
			}))
			defer server.Close()
			useK23MaterialTestClient(t, server)

			_, adapterErr := (k23SeedanceVideoMaterialAdapter{}).CreateAsset(
				context.Background(),
				k23MaterialTestChannel(server.URL),
				videoMaterialAssetInput{UpstreamGroupID: "group-upstream", URL: "https://source.example.com/a.png", AssetType: "Image"},
			)
			require.NotNil(t, adapterErr)
			assert.Equal(t, test.wantUnknown, adapterErr.OutcomeUnknown)
			assert.Equal(t, test.wantCode, adapterErr.UpstreamCode)
			assert.False(t, adapterErr.RetryableCreate)
			assert.False(t, adapterErr.CapacityExhausted)
			assert.NotContains(t, adapterErr.Error(), "sk-k23")
		})
	}
}

func TestK23MaterialAdapterRegistryAndLibraryIdentity(t *testing.T) {
	channel := k23MaterialTestChannel("https://ai.k23.cn/seedance")
	adapter := videoMaterialAdapterForChannel(channel)
	require.NotNil(t, adapter)
	assert.Equal(t, model.VideoAssetProviderK23Seedance, adapter.Provider())
	assert.True(t, IsUnifiedVideoMaterialProvider(model.VideoAssetProviderK23Seedance))
	provider, ok := UnifiedVideoMaterialProviderForChannel(channel)
	assert.True(t, ok)
	assert.Equal(t, model.VideoAssetProviderK23Seedance, provider)

	identity, err := adapter.MaterialLibraryIdentity(channel)
	require.NoError(t, err)
	assert.NotEmpty(t, identity)
	assert.NotContains(t, identity, channel.Key)

	otherCredential := k23MaterialTestChannel("https://ai.k23.cn/seedance")
	otherCredential.Key = "sk-k23-other"
	otherIdentity, err := adapter.MaterialLibraryIdentity(otherCredential)
	require.NoError(t, err)
	assert.NotEqual(t, identity, otherIdentity)

	_, supportsGroupUpdate := adapter.(videoMaterialGroupUpdater)
	_, supportsAssetUpdate := adapter.(videoMaterialAssetUpdater)
	_, validatesAssetInput := adapter.(videoMaterialAssetInputValidator)
	_, refreshesBeforeSubmit := adapter.(videoMaterialTaskSubmitRefresher)
	assert.True(t, supportsGroupUpdate)
	assert.True(t, supportsAssetUpdate)
	assert.True(t, validatesAssetInput)
	assert.True(t, refreshesBeforeSubmit)
}

func TestK23MaterialRegionIsLocalOnlyAndDefaultsToBeijing(t *testing.T) {
	adapter := k23SeedanceVideoMaterialAdapter{}
	channel := k23MaterialTestChannel("https://ai.k23.cn/seedance")

	assert.Equal(t, k23pkg.DefaultMaterialRegion, adapter.MaterialRoutingRegion(channel))
	channel.SetSetting(dto.ChannelSettings{AssetRegion: "ap-southeast-1", AssetProjectName: "default"})
	assert.Equal(t, "ap-southeast-1", adapter.MaterialRoutingRegion(channel))

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer sk-k23", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("X-Region"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.NotContains(t, string(body), `"Region"`)
		writeK23MaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"group-region"}}`)
	}))
	defer server.Close()
	useK23MaterialTestClient(t, server)

	_, adapterErr := adapter.CreateGroup(context.Background(), k23MaterialTestChannel(server.URL), videoMaterialGroupInput{Name: "region-test"})
	require.Nil(t, adapterErr)
}
