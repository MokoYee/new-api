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
	seedancebearerpkg "github.com/QuantumNous/new-api/pkg/seedancebearer"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedanceBearerMaterialTestChannel(baseURL string) *model.Channel {
	channel := &model.Channel{
		Id: constant.ChannelTypeSeedanceBearer, Type: constant.ChannelTypeSeedanceBearer,
		Key: "sk-seedance-test", BaseURL: &baseURL,
	}
	channel.SetSetting(dto.ChannelSettings{AssetProjectName: "default"})
	return channel
}

func useSeedanceBearerMaterialTestClient(t *testing.T, server *httptest.Server) {
	t.Helper()
	originalClient := httpClient
	httpClient = server.Client()
	t.Cleanup(func() { httpClient = originalClient })
}

func writeSeedanceBearerMaterialResponse(t *testing.T, w http.ResponseWriter, status int, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, err := io.WriteString(w, body)
	require.NoError(t, err)
}

func TestSeedanceBearerMaterialLifecycleUsesBearerActionProtocol(t *testing.T) {
	var deleteGroupHits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer sk-seedance-test", r.Header.Get("Authorization"))
		assert.Equal(t, "/", r.URL.Path)
		assert.Equal(t, seedanceBearerMaterialVersion, r.URL.Query().Get("Version"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			assert.JSONEq(t, `{"Name":"material-test","Description":"test group","GroupType":"AIGC","ProjectName":"default"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-group"},"Result":{"Id":"group-upstream"}}`)
		case "CreateAsset":
			assert.JSONEq(t, `{"GroupId":"group-upstream","Name":"reference","URL":"https://source.example.com/reference.png","AssetType":"Image","ProjectName":"default"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-asset"},"Result":{"Id":"asset-upstream"}}`)
		case "GetAsset":
			assert.JSONEq(t, `{"Id":"asset-upstream","ProjectName":"default"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{
				"ResponseMetadata":{"RequestId":"req-detail"},
				"Result":{"Id":"asset-upstream","GroupId":"group-upstream","Status":"Active","URL":"https://cdn.example.com/reference.png"}
			}`)
		case "UpdateAsset":
			assert.JSONEq(t, `{"Id":"asset-upstream","Name":"reference-v2","ProjectName":"default"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-update"},"Result":{}}`)
		case "DeleteAsset":
			assert.JSONEq(t, `{"Id":"asset-upstream","ProjectName":"default"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-delete"},"Result":{}}`)
		case "DeleteAssetGroup":
			deleteGroupHits.Add(1)
			assert.JSONEq(t, `{"Id":"group-upstream","ProjectName":"default"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-delete-group"},"Result":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useSeedanceBearerMaterialTestClient(t, server)
	channel := seedanceBearerMaterialTestChannel(server.URL)
	adapter := seedanceBearerVideoMaterialAdapter{}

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

func TestDXSeedanceMaterialUsesPrivatePathAndIsolatedProvider(t *testing.T) {
	var visualResultCalls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/seedance", r.URL.Path)
		assert.Equal(t, "Bearer sk-seedance-test", r.Header.Get("Authorization"))
		assert.Equal(t, seedanceBearerMaterialVersion, r.URL.Query().Get("Version"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			assert.JSONEq(t, `{"Name":"dx-group","Description":"test group","GroupType":"AIGC","ProjectName":"default"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"group-dx"}}`)
		case "CreateAsset":
			assert.JSONEq(t, `{"GroupId":"group-dx","Name":"first","URL":"https://source.example.com/first.png","AssetType":"Image","ProjectName":"default"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"asset-dx"}}`)
		case "GetAsset":
			assert.JSONEq(t, `{"Id":"asset-dx","ProjectName":"default"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"asset-dx","GroupId":"group-dx","Status":"Active","URL":"https://cdn.example.com/first.png"}}`)
		case "UpdateAssetGroup":
			assert.JSONEq(t, `{"Id":"group-dx","Name":"dx-group-v2"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{}}`)
		case "UpdateAsset":
			assert.JSONEq(t, `{"Id":"asset-dx","Name":"first-v2"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"asset-dx"}}`)
		case "DeleteAsset":
			assert.JSONEq(t, `{"Id":"asset-dx"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{}}`)
		case "DeleteAssetGroup":
			assert.JSONEq(t, `{"Id":"group-dx"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{}}`)
		case "CreateVisualValidateSession":
			assert.JSONEq(t, `{"ProjectName":"default"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"liveness-dx","BytedToken":"vvs-dx","H5Link":"https://verify.example.com/dx"}}`)
		case "GetVisualValidateResult":
			assert.JSONEq(t, `{"BytedToken":"vvs-dx","ProjectName":"default"}`, string(body))
			if visualResultCalls.Add(1) == 1 {
				writeSeedanceBearerMaterialResponse(t, w, http.StatusNotFound, `{"ResponseMetadata":{"Error":{"Code":"NotFound.vvs-dx","Message":"The specified token Visual Face token is not found."}}}`)
				return
			}
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"GroupId":"liveness-dx"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useSeedanceBearerMaterialTestClient(t, server)

	channel := seedanceBearerMaterialTestChannel(server.URL)
	channel.Type = constant.ChannelTypeDXSeedance
	adapter := videoMaterialAdapterForChannel(channel)
	require.NotNil(t, adapter)
	assert.Equal(t, model.VideoAssetProviderDXSeedance, adapter.Provider())
	assert.True(t, IsUnifiedVideoMaterialProvider(model.VideoAssetProviderDXSeedance))
	visualValidator, supportsVisualValidation := adapter.(videoMaterialVisualValidator)
	groupUpdater, supportsGroupUpdate := adapter.(videoMaterialGroupUpdater)
	assetUpdater, supportsAssetUpdate := adapter.(videoMaterialAssetUpdater)
	require.True(t, supportsVisualValidation)
	require.True(t, supportsGroupUpdate)
	require.True(t, supportsAssetUpdate)

	dxIdentity, err := adapter.MaterialLibraryIdentity(channel)
	require.NoError(t, err)
	bearerChannel := seedanceBearerMaterialTestChannel(server.URL)
	bearerIdentity, err := (seedanceBearerVideoMaterialAdapter{}).MaterialLibraryIdentity(bearerChannel)
	require.NoError(t, err)
	assert.NotEqual(t, bearerIdentity, dxIdentity)
	assert.NotContains(t, dxIdentity, channel.Key)

	groupID, adapterErr := adapter.CreateGroup(context.Background(), channel, videoMaterialGroupInput{Name: "dx-group", Description: "test group"})
	require.Nil(t, adapterErr)
	assert.Equal(t, "group-dx", groupID)
	_, adapterErr = adapter.CreateGroup(context.Background(), channel, videoMaterialGroupInput{Name: "invalid-liveness", GroupType: model.VideoAssetGroupTypeLivenessFace})
	require.NotNil(t, adapterErr)
	assert.Equal(t, http.StatusBadRequest, adapterErr.StatusCode)
	require.Nil(t, groupUpdater.UpdateGroup(context.Background(), channel, groupID, videoMaterialGroupInput{Name: "dx-group-v2"}))
	binding, adapterErr := adapter.CreateAsset(context.Background(), channel, videoMaterialAssetInput{
		UpstreamGroupID: groupID, Name: "first", URL: "https://source.example.com/first.png", AssetType: "Image",
	})
	require.Nil(t, adapterErr)
	assert.Equal(t, "asset-dx", binding.UpstreamAssetID)
	refreshed, adapterErr := adapter.RefreshAsset(context.Background(), channel, &model.VideoAsset{UpstreamAssetID: binding.UpstreamAssetID})
	require.Nil(t, adapterErr)
	assert.Equal(t, model.VideoAssetStatusCompleted, refreshed.Status)
	require.Nil(t, assetUpdater.UpdateAsset(context.Background(), channel, binding.UpstreamAssetID, "first-v2"))
	session, adapterErr := visualValidator.CreateVisualValidationSession(context.Background(), channel, videoMaterialVisualValidationInput{
		CallbackURL: "https://client.example.com/callback", ProjectName: "default",
	})
	require.Nil(t, adapterErr)
	require.Equal(t, "vvs-dx", session.BytedToken)
	visualGroupID, adapterErr := visualValidator.GetVisualValidationResult(context.Background(), channel, session.BytedToken, "default")
	require.Nil(t, adapterErr)
	assert.Empty(t, visualGroupID)
	visualGroupID, adapterErr = visualValidator.GetVisualValidationResult(context.Background(), channel, session.BytedToken, "default")
	require.Nil(t, adapterErr)
	assert.Equal(t, "liveness-dx", visualGroupID)
	_, adapterErr = visualValidator.GetVisualValidationResult(context.Background(), channel, "token with space", "default")
	require.NotNil(t, adapterErr)
	assert.Equal(t, http.StatusBadRequest, adapterErr.StatusCode)
	require.Nil(t, adapter.DeleteAsset(context.Background(), channel, &model.VideoAsset{UpstreamAssetID: binding.UpstreamAssetID}))
	require.Nil(t, adapter.DeleteGroup(context.Background(), channel, groupID))
}

func TestSeedanceBearerVisualValidationUsesOfficialActionContract(t *testing.T) {
	logBuffer := captureVideoMaterialTestLogs(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer sk-seedance-test", r.Header.Get("Authorization"))
		assert.Equal(t, "/", r.URL.Path)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.URL.Query().Get("Action") {
		case "CreateVisualValidateSession":
			assert.JSONEq(t, `{"CallbackURL":"https://www.example.com/callback","ProjectName":"default"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{
				"BytedToken":"vvs-seedance-session",
				"H5Link":"https://ark.volcengine.com/verify/h5?byted_token=vvs-seedance-session",
				"CallbackURL":"https://www.example.com/callback"
			}`)
		case "GetVisualValidateResult":
			assert.JSONEq(t, `{"BytedToken":"vvs-seedance-session","ProjectName":"default"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{"RequestId":"req-result"},"Result":{"GroupId":"group-liveness-seedance"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useSeedanceBearerMaterialTestClient(t, server)
	channel := seedanceBearerMaterialTestChannel(server.URL)
	adapter := seedanceBearerVideoMaterialAdapter{}

	session, adapterErr := adapter.CreateVisualValidationSession(context.Background(), channel, videoMaterialVisualValidationInput{
		CallbackURL: "https://www.example.com/callback", ProjectName: "default",
	})
	require.Nil(t, adapterErr)
	require.NotNil(t, session)
	assert.Equal(t, "vvs-seedance-session", session.BytedToken)
	assert.Contains(t, session.H5Link, "vvs-seedance-session")

	groupID, adapterErr := adapter.GetVisualValidationResult(context.Background(), channel, session.BytedToken, "default")
	require.Nil(t, adapterErr)
	assert.Equal(t, "group-liveness-seedance", groupID)
	assert.NotContains(t, logBuffer.String(), "vvs-seedance-session")
}

func TestSeedanceBearerMaterialBaseURLOverridesVideoBaseURL(t *testing.T) {
	videoServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("material request must not use the video base URL")
	}))
	defer videoServer.Close()
	materialServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/assets/", r.URL.Path)
		assert.Equal(t, "CreateAssetGroup", r.URL.Query().Get("Action"))
		writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"group-material"}}`)
	}))
	defer materialServer.Close()
	useSeedanceBearerMaterialTestClient(t, materialServer)

	channel := seedanceBearerMaterialTestChannel(videoServer.URL)
	channel.SetSetting(dto.ChannelSettings{
		AssetBaseURL: materialServer.URL + "/assets", AssetProjectName: "default",
	})
	groupID, adapterErr := (seedanceBearerVideoMaterialAdapter{}).CreateGroup(
		context.Background(), channel, videoMaterialGroupInput{Name: "material-test"},
	)
	require.Nil(t, adapterErr)
	assert.Equal(t, "group-material", groupID)
}

func TestSeedanceBearerUngroupedAssetReusesInternalFallbackGroup(t *testing.T) {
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
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"group-fallback"}}`)
		case "CreateAsset":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.JSONEq(t, `{"GroupId":"group-fallback","Name":"reference","URL":"https://source.example.com/reference.png","AssetType":"Image","ProjectName":"default"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"asset-upstream"}}`)
		case "DeleteAsset":
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{}}`)
		case "DeleteAssetGroup":
			deleteGroupHits.Add(1)
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useSeedanceBearerMaterialTestClient(t, server)
	adapter := seedanceBearerVideoMaterialAdapter{}
	channel := seedanceBearerMaterialTestChannel(server.URL)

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
		ID: 1, TokenID: 805, Provider: model.VideoAssetProviderSeedanceBearer,
		UpstreamAssetID: binding.UpstreamAssetID, UpstreamRecordID: binding.UpstreamRecordID,
	}))
	assert.Zero(t, deleteGroupHits.Load(), "共享兜底组不能随单个素材删除")
}

func TestSeedanceBearerSupportsOfficialAssetTypes(t *testing.T) {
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
				var request seedanceBearerCreateAssetRequest
				require.NoError(t, common.DecodeJson(r.Body, &request))
				assert.Equal(t, test.assetType, request.AssetType)
				assert.Equal(t, test.url, request.URL)
				writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"asset-upstream"}}`)
			}))
			defer server.Close()
			useSeedanceBearerMaterialTestClient(t, server)

			binding, adapterErr := (seedanceBearerVideoMaterialAdapter{}).CreateAsset(
				context.Background(),
				seedanceBearerMaterialTestChannel(server.URL),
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

func TestSeedanceBearerRejectsAssetTypeOutsideOfficialContractBeforeCreatingFallbackGroup(t *testing.T) {
	var upstreamHits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
		writeSeedanceBearerMaterialResponse(t, w, http.StatusInternalServerError, `{}`)
	}))
	defer server.Close()
	useSeedanceBearerMaterialTestClient(t, server)

	adapter := seedanceBearerVideoMaterialAdapter{}
	_, adapterErr := adapter.CreateAsset(context.Background(), seedanceBearerMaterialTestChannel(server.URL), videoMaterialAssetInput{
		Name: "reference", URL: "https://source.example.com/reference.bin", AssetType: "Document",
	})

	require.NotNil(t, adapterErr)
	assert.ErrorContains(t, adapterErr, "AssetType must be Image, Video, or Audio")
	assert.Zero(t, upstreamHits.Load())
}

func TestSeedanceBearerMaterialDistinguishesConfirmedAndUnknownFailures(t *testing.T) {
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
				writeSeedanceBearerMaterialResponse(t, w, test.status, test.body)
			}))
			defer server.Close()
			useSeedanceBearerMaterialTestClient(t, server)

			_, adapterErr := (seedanceBearerVideoMaterialAdapter{}).CreateAsset(
				context.Background(),
				seedanceBearerMaterialTestChannel(server.URL),
				videoMaterialAssetInput{UpstreamGroupID: "group-upstream", URL: "https://source.example.com/a.png", AssetType: "Image"},
			)
			require.NotNil(t, adapterErr)
			assert.Equal(t, test.wantUnknown, adapterErr.OutcomeUnknown)
			assert.Equal(t, test.wantCode, adapterErr.UpstreamCode)
			assert.False(t, adapterErr.RetryableCreate)
			assert.False(t, adapterErr.CapacityExhausted)
			assert.NotContains(t, adapterErr.Error(), "sk-seedance-test")
		})
	}
}

func TestSeedanceBearerMaterialAdapterRegistryAndLibraryIdentity(t *testing.T) {
	channel := seedanceBearerMaterialTestChannel("https://video.example.com/api/v3")
	adapter := videoMaterialAdapterForChannel(channel)
	require.NotNil(t, adapter)
	assert.Equal(t, model.VideoAssetProviderSeedanceBearer, adapter.Provider())
	assert.True(t, IsUnifiedVideoMaterialProvider(model.VideoAssetProviderSeedanceBearer))
	provider, ok := UnifiedVideoMaterialProviderForChannel(channel)
	assert.True(t, ok)
	assert.Equal(t, model.VideoAssetProviderSeedanceBearer, provider)

	identity, err := adapter.MaterialLibraryIdentity(channel)
	require.NoError(t, err)
	assert.NotEmpty(t, identity)
	assert.NotContains(t, identity, channel.Key)

	otherCredential := seedanceBearerMaterialTestChannel("https://video.example.com/api/v3")
	otherCredential.Key = "sk-seedance-test-other"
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

func TestSeedanceBearerMaterialRegionIsLocalOnlyAndDefaultsToBeijing(t *testing.T) {
	adapter := seedanceBearerVideoMaterialAdapter{}
	channel := seedanceBearerMaterialTestChannel("https://video.example.com/api/v3")

	assert.Equal(t, seedancebearerpkg.DefaultMaterialRegion, adapter.MaterialRoutingRegion(channel))
	channel.SetSetting(dto.ChannelSettings{AssetRegion: "ap-southeast-1", AssetProjectName: "default"})
	assert.Equal(t, "ap-southeast-1", adapter.MaterialRoutingRegion(channel))

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer sk-seedance-test", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("X-Region"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.NotContains(t, string(body), `"Region"`)
		writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"group-region"}}`)
	}))
	defer server.Close()
	useSeedanceBearerMaterialTestClient(t, server)

	_, adapterErr := adapter.CreateGroup(context.Background(), seedanceBearerMaterialTestChannel(server.URL), videoMaterialGroupInput{Name: "region-test"})
	require.Nil(t, adapterErr)
}
