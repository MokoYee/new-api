package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	materialdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	seedancebearerpkg "github.com/QuantumNous/new-api/pkg/seedancebearer"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

// 两代马栏山服务使用同一适配器，私有路径不影响公开素材生命周期和隔离规则。
func TestMLSVNEXMaterialLifecycle(t *testing.T) {
	for _, version := range []struct {
		name, basePath, createGroup, updateGroup, deleteGroup, createAsset, getAsset, updateAsset, deleteAsset string
	}{
		{"2.0", "/ai/api/seedance2FromBot:1.1", "/lcreateAssetGroup", "", "/ldeleteAssetGroup", "/createAsset", "/getAsset", "/updateAsset", "/deleteAsset"},
		{"2.5", "/ai/api/seedance-2-5FromBot:1.1", "/assetGroupCreate", "/assetGroupUpdate", "/assetGroupDelete", "/assetCreate", "/assetGet", "/assetUpdate", "/assetDelete"},
	} {
		t.Run(version.name, func(t *testing.T) {
			var polls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "Bearer sk-seedance-test", r.Header.Get("Authorization"))
				assert.Empty(t, r.URL.RawQuery, "私有路径不携带统一 Action 参数")
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				assert.False(t, gjson.GetBytes(body, "ProjectName").Exists())
				switch r.URL.Path {
				case version.basePath + version.createGroup:
					assert.JSONEq(t, `{"Name":"product","GroupType":"AIGC"}`, string(body))
					writeSeedanceBearerMaterialResponse(t, w, 200, `{"ResponseMetadata":{},"Result":{"Id":"group-private"}}`)
				case version.basePath + version.createAsset:
					assert.JSONEq(t, `{"GroupId":"group-private","Name":"first","AssetType":"Image","URL":"https://source.example.com/first.png"}`, string(body))
					writeSeedanceBearerMaterialResponse(t, w, 200, `{"ResponseMetadata":{},"Result":{"Id":"asset-private"}}`)
				case version.basePath + version.getAsset:
					assert.JSONEq(t, `{"Id":"asset-private"}`, string(body))
					status := "Processing"
					if polls.Add(1) > 1 {
						status = "Active"
					}
					writeSeedanceBearerMaterialResponse(t, w, 200, fmt.Sprintf(`{"ResponseMetadata":{},"Result":{"Id":"asset-private","GroupId":"group-private","Status":%q,"URL":"https://assets.example.com/first.png?signature=keep"}}`, status))
				case version.basePath + version.updateAsset:
					assert.JSONEq(t, `{"Id":"asset-private","Name":"first-v2"}`, string(body))
					writeSeedanceBearerMaterialResponse(t, w, 200, `{"ResponseMetadata":{},"Result":{"Id":"asset-private"}}`)
				case version.basePath + version.updateGroup:
					assert.JSONEq(t, `{"Id":"group-private","Name":"product-v2"}`, string(body))
					writeSeedanceBearerMaterialResponse(t, w, 200, `{"ResponseMetadata":{},"Result":{}}`)
				case version.basePath + version.deleteAsset, version.basePath + version.deleteGroup:
					assert.NotEmpty(t, gjson.GetBytes(body, "Id").String())
					writeSeedanceBearerMaterialResponse(t, w, 200, `{"ResponseMetadata":{},"Result":{}}`)
				default:
					t.Errorf("unexpected path: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			useSeedanceBearerMaterialTestClient(t, server)
			channel := seedanceBearerMaterialTestChannel(server.URL + version.basePath)
			channel.Type = constant.ChannelTypeMLSVNEX
			adapter := videoMaterialAdapterForChannel(channel)
			require.NotNil(t, adapter)
			assert.Equal(t, model.VideoAssetProviderMLSVNEX, adapter.Provider())
			assert.True(t, IsUnifiedVideoMaterialProvider(adapter.Provider()))
			_, supportsValidation := adapter.(videoMaterialVisualValidator)
			assert.False(t, supportsValidation, "不能自动继承未提供的真人认证协议")
			identityBefore, err := adapter.MaterialLibraryIdentity(channel)
			require.NoError(t, err)
			// 视频与素材共用服务地址，不使用其它渠道留下的素材设置。
			setting := `{"asset_base_url":"http://unused.example.com","asset_region":"unused_region","asset_project_name":"unused\nproject"}`
			channel.Setting = &setting
			require.NoError(t, channel.ValidateSettings())
			require.NoError(t, adapter.ValidateChannel(channel))
			identityAfter, err := adapter.MaterialLibraryIdentity(channel)
			require.NoError(t, err)
			assert.Equal(t, identityBefore, identityAfter)
			assert.Equal(t, UnifiedVideoMaterialDefaultRegion, unifiedVideoMaterialChannelRegion(channel, adapter))
			groupID, adapterErr := adapter.CreateGroup(context.Background(), channel, videoMaterialGroupInput{Name: "product"})
			require.Nil(t, adapterErr)
			assert.Equal(t, "group-private", groupID)
			binding, adapterErr := adapter.CreateAsset(context.Background(), channel, videoMaterialAssetInput{UpstreamGroupID: groupID, Name: "first", URL: "https://source.example.com/first.png", AssetType: "Image"})
			require.Nil(t, adapterErr)
			assert.Equal(t, "pending", binding.Status)
			asset := &model.VideoAsset{PublicAssetID: "asset-public", Provider: adapter.Provider(), UpstreamAssetID: binding.UpstreamAssetID}
			for _, status := range []string{"pending", model.VideoAssetStatusCompleted} {
				binding, adapterErr = adapter.RefreshAsset(context.Background(), channel, asset)
				require.Nil(t, adapterErr)
				assert.Equal(t, status, binding.Status)
			}
			asset.RawResponse = binding.RawResponse
			assert.Equal(t, "https://assets.example.com/first.png?signature=keep", UnifiedVideoMaterialAssetPublicURL(asset))
			require.Nil(t, adapter.(videoMaterialGroupUpdater).UpdateGroup(context.Background(), channel, groupID, videoMaterialGroupInput{Name: "product-v2"}))
			require.Nil(t, adapter.(videoMaterialAssetUpdater).UpdateAsset(context.Background(), channel, "asset-private", "first-v2"))
			require.Nil(t, adapter.DeleteAsset(context.Background(), channel, asset))
			require.Nil(t, adapter.DeleteGroup(context.Background(), channel, groupID))
			identity, err := adapter.MaterialLibraryIdentity(channel)
			require.NoError(t, err)
			assert.NotContains(t, identity, channel.Key)
			channel.Key = "sk-different"
			changed, err := adapter.MaterialLibraryIdentity(channel)
			require.NoError(t, err)
			assert.NotEqual(t, identity, changed)
			channel.Key = "sk-seedance-test"
			channel.Id++
			changed, err = adapter.MaterialLibraryIdentity(channel)
			require.NoError(t, err)
			assert.NotEqual(t, identity, changed)
		})
	}
}

func TestMLSVNEXMaterialUnknownOutcomeDoesNotEnableReplay(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		unknown bool
	}{
		{"残缺成功", 200, `{}`, true},
		{"缺少ID", 200, `{"Result":{}}`, true},
		{"服务异常", 503, `{"error":{"code":"InternalServiceError","message":"temporarily unavailable"}}`, true},
		{"明确拒绝", 400, `{"error":{"code":"InvalidParameter","message":"invalid source URL"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				writeSeedanceBearerMaterialResponse(t, w, tc.status, tc.body)
			}))
			defer server.Close()
			useSeedanceBearerMaterialTestClient(t, server)
			channel := seedanceBearerMaterialTestChannel(server.URL + "/ai/api/seedance2FromBot:1.1")
			channel.Type = constant.ChannelTypeMLSVNEX
			_, adapterErr := (mlsvnexVideoMaterialAdapter{}).CreateGroup(context.Background(), channel, videoMaterialGroupInput{Name: "product"})
			require.NotNil(t, adapterErr)
			assert.Equal(t, tc.unknown, adapterErr.OutcomeUnknown)
			assert.False(t, adapterErr.RetryableCreate)
			assert.False(t, adapterErr.CapacityExhausted)
			assert.False(t, adapterErr.NotFound)
			assert.EqualValues(t, 1, requests.Load())
		})
	}
}

// 验证统一入口获取隐藏兜底组时会回调实际适配器，而不是使用 Bearer 的 Action 地址。
func TestMLSVNEXUnifiedUngroupedAssetsReusePrivateFallbackGroup(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var groups, assets atomic.Int32
	const basePath = "/ai/api/seedance-2-5FromBot:1.1"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.URL.Path {
		case basePath + "/assetGroupCreate":
			groups.Add(1)
			assert.JSONEq(t, `{"Name":"material","GroupType":"AIGC"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, 200, `{"ResponseMetadata":{},"Result":{"Id":"group-fallback"}}`)
		case basePath + "/assetCreate":
			assert.Equal(t, "group-fallback", gjson.GetBytes(body, "GroupId").String())
			writeSeedanceBearerMaterialResponse(t, w, 200, fmt.Sprintf(`{"ResponseMetadata":{},"Result":{"Id":"asset-private-%d"}}`, assets.Add(1)))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useSeedanceBearerMaterialTestClient(t, server)
	channel := seedanceBearerMaterialTestChannel(server.URL + basePath)
	channel.Id, channel.Type, channel.Status, channel.Group = 829, constant.ChannelTypeMLSVNEX, common.ChannelStatusEnabled, "default"
	require.NoError(t, model.DB.Create(channel).Error)
	for range 2 {
		ctx := newUnifiedVideoMaterialTestContext(t, 829, "default")
		record, materialErr := CreateUnifiedVideoAsset(ctx, materialdto.VolcArkCreateAssetRequest{Name: "reference", URL: "https://source.example.com/first.png", AssetType: "Image"})
		require.Nil(t, materialErr)
		require.NotNil(t, record)
		assert.Equal(t, model.VideoAssetProviderMLSVNEX, record.Asset.Provider)
		assert.Zero(t, record.Asset.GroupID)
		assert.NotEqual(t, record.Asset.UpstreamAssetID, record.Asset.PublicAssetID)
		assert.Equal(t, "asset://"+record.Asset.PublicAssetID, UnifiedVideoMaterialAssetPublicURL(record.Asset))
	}
	assert.EqualValues(t, 1, groups.Load())
	assert.EqualValues(t, 2, assets.Load())
}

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
