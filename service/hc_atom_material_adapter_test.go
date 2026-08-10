package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func hcAtomTestChannel(baseURL string) *model.Channel {
	return &model.Channel{
		Id: constant.ChannelTypeHCAtom, Type: constant.ChannelTypeHCAtom,
		Key: "sk-hc-atom", BaseURL: &baseURL,
	}
}

func useHCAtomMaterialTestClient(t *testing.T, server *httptest.Server) {
	t.Helper()
	originalClient := httpClient
	httpClient = server.Client()
	t.Cleanup(func() { httpClient = originalClient })
}

func writeHCAtomMaterialResponse(t *testing.T, w http.ResponseWriter, status int, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, err := io.WriteString(w, body)
	require.NoError(t, err)
}

func TestHCAtomMaterialLifecycleUsesDocumentedProtocol(t *testing.T) {
	var createGroupHits atomic.Int32
	var deleteGroupHits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer sk-hc-atom", r.Header.Get("Authorization"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.Method + " " + r.URL.Path {
		case http.MethodPost + " /v3/asset-groups":
			createGroupHits.Add(1)
			assert.JSONEq(t, `{"name":"material-test","description":"test group"}`, string(body))
			writeHCAtomMaterialResponse(t, w, http.StatusOK, `{"code":200,"msg":"操作成功","data":{"groupId":"group-upstream"}}`)
		case http.MethodPost + " /v3/assets":
			assert.Equal(t, "group-upstream", r.Header.Get("group_id"))
			assert.JSONEq(t, `{"url":"https://source.example.com/reference.png","name":"reference","assetType":"Image"}`, string(body))
			writeHCAtomMaterialResponse(t, w, http.StatusOK, `{"code":200,"msg":"操作成功","data":{"id":"asset-upstream","groupId":"group-upstream","status":"Processing"}}`)
		case http.MethodPost + " /v3/assets/detail":
			assert.Equal(t, "group-upstream", r.Header.Get("group_id"))
			assert.JSONEq(t, `{"assetId":"asset-upstream"}`, string(body))
			writeHCAtomMaterialResponse(t, w, http.StatusOK, `{"code":200,"msg":"操作成功","data":{"id":"asset-upstream","groupId":"group-upstream","status":"Active","url":"https://cdn.example.com/reference.png"}}`)
		case http.MethodPost + " /virtual/assets/update":
			assert.Empty(t, r.Header.Get("group_id"))
			assert.JSONEq(t, `{"id":"asset-upstream","name":"reference-v2"}`, string(body))
			writeHCAtomMaterialResponse(t, w, http.StatusOK, `{"id":"asset-upstream","name":"reference-v2","status":"Active"}`)
		case http.MethodPost + " /virtual/assets/delete":
			assert.Equal(t, "group-upstream", r.Header.Get("group_id"))
			assert.JSONEq(t, `{"assetId":"asset-upstream"}`, string(body))
			writeHCAtomMaterialResponse(t, w, http.StatusOK, `{"code":200,"msg":"操作成功","data":true}`)
		case http.MethodDelete + " /v3/asset-groups/group-upstream":
			deleteGroupHits.Add(1)
			writeHCAtomMaterialResponse(t, w, http.StatusOK, `{"code":200,"msg":"操作成功"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useHCAtomMaterialTestClient(t, server)
	adapter := hcAtomVideoMaterialAdapter{}
	channel := hcAtomTestChannel(server.URL)

	groupID, groupErr := adapter.CreateGroup(context.Background(), channel, videoMaterialGroupInput{
		Name: "material-test", Description: "test group",
	})
	require.Nil(t, groupErr)
	assert.Equal(t, "group-upstream", groupID)

	binding, assetErr := adapter.CreateAsset(context.Background(), channel, videoMaterialAssetInput{
		UpstreamGroupID: groupID, Name: "reference", URL: "https://source.example.com/reference.png", AssetType: "Image",
	})
	require.Nil(t, assetErr)
	assert.Equal(t, "pending", binding.Status)
	assert.Equal(t, "group-upstream", binding.UpstreamRecordID)
	assert.Equal(t, "asset://asset-upstream", binding.UpstreamAssetURL)

	asset := &model.VideoAsset{
		UpstreamRecordID: binding.UpstreamRecordID, UpstreamAssetID: binding.UpstreamAssetID,
		RawResponse: binding.RawResponse,
	}
	refreshed, refreshErr := adapter.RefreshAsset(context.Background(), channel, asset)
	require.Nil(t, refreshErr)
	assert.Equal(t, model.VideoAssetStatusCompleted, refreshed.Status)
	assert.Equal(t, "asset://asset-upstream", refreshed.UpstreamAssetURL)
	asset.RawResponse = refreshed.RawResponse
	assert.Equal(t, "https://cdn.example.com/reference.png", adapter.publicAssetURL(asset))

	require.Nil(t, adapter.UpdateAsset(context.Background(), channel, binding.UpstreamAssetID, "reference-v2"))
	require.Nil(t, adapter.DeleteAsset(context.Background(), channel, &model.VideoAsset{
		UpstreamRecordID: binding.UpstreamRecordID, UpstreamAssetID: binding.UpstreamAssetID,
	}))
	assert.EqualValues(t, 1, createGroupHits.Load())
	assert.EqualValues(t, 1, deleteGroupHits.Load())
}

func TestHCAtomMaterialPreservesConfirmedBusinessError(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeHCAtomMaterialResponse(t, w, http.StatusOK, `{"code":42901,"msg":"asset capacity exceeded","data":null}`)
	}))
	defer server.Close()
	useHCAtomMaterialTestClient(t, server)

	_, adapterErr := (hcAtomVideoMaterialAdapter{}).CreateAsset(
		context.Background(),
		hcAtomTestChannel(server.URL),
		videoMaterialAssetInput{UpstreamGroupID: "group-upstream", URL: "https://source.example.com/a.png", AssetType: "Image"},
	)
	require.NotNil(t, adapterErr)
	assert.False(t, adapterErr.OutcomeUnknown)
	assert.Equal(t, "42901", adapterErr.UpstreamCode)
	assert.Equal(t, "asset capacity exceeded", adapterErr.UpstreamMessage)
	assert.Equal(t, http.StatusBadRequest, adapterErr.StatusCode)
}

func TestHCAtomMaterialMapsFailedDetailAndRegistryCapabilities(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "group-upstream", r.Header.Get("group_id"))
		writeHCAtomMaterialResponse(t, w, http.StatusOK, `{
			"code":200,"msg":"操作成功",
			"data":{"id":"asset-upstream","groupId":"group-upstream","status":"Failed","error":{"code":"DOWNLOAD_FAILED","message":"source timed out"}}
		}`)
	}))
	defer server.Close()
	useHCAtomMaterialTestClient(t, server)
	adapter := hcAtomVideoMaterialAdapter{}

	binding, adapterErr := adapter.RefreshAsset(context.Background(), hcAtomTestChannel(server.URL), &model.VideoAsset{
		UpstreamRecordID: "group-upstream", UpstreamAssetID: "asset-upstream",
	})
	require.Nil(t, adapterErr)
	assert.Equal(t, "failed", binding.Status)
	assert.Equal(t, "DOWNLOAD_FAILED", binding.ErrorCode)
	assert.Equal(t, "source timed out", binding.Error)

	registered := videoMaterialAdapterForChannel(hcAtomTestChannel("https://atom.example.com"))
	require.NotNil(t, registered)
	assert.Equal(t, model.VideoAssetProviderHCAtom, registered.Provider())
	assert.True(t, IsUnifiedVideoMaterialProvider(model.VideoAssetProviderHCAtom))
	_, supportsGroupUpdate := registered.(videoMaterialGroupUpdater)
	_, supportsAssetUpdate := registered.(videoMaterialAssetUpdater)
	_, refreshesBeforeSubmit := registered.(videoMaterialTaskSubmitRefresher)
	assert.False(t, supportsGroupUpdate)
	assert.True(t, supportsAssetUpdate)
	assert.True(t, refreshesBeforeSubmit)
}

func TestHCAtomMaterialServerFailureHasUnknownOutcome(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeHCAtomMaterialResponse(t, w, http.StatusServiceUnavailable, `{"code":50301,"msg":"service unavailable"}`)
	}))
	defer server.Close()
	useHCAtomMaterialTestClient(t, server)

	_, adapterErr := (hcAtomVideoMaterialAdapter{}).CreateAsset(
		context.Background(),
		hcAtomTestChannel(server.URL),
		videoMaterialAssetInput{UpstreamGroupID: "group-upstream", URL: "https://source.example.com/a.png", AssetType: "Image"},
	)
	require.NotNil(t, adapterErr)
	assert.True(t, adapterErr.OutcomeUnknown)
	assert.Equal(t, "50301", adapterErr.UpstreamCode)
	assert.Equal(t, "service unavailable", adapterErr.UpstreamMessage)
	assert.Equal(t, http.StatusServiceUnavailable, adapterErr.StatusCode)
	assert.NotContains(t, strings.ToLower(adapterErr.Error()), "sk-hc-atom")
}
