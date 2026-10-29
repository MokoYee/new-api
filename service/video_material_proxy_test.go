package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestProxyVideoMaterialCreatesPlatformGroupAndAssetMappings(t *testing.T) {
	var groupBody string
	var assetBody string
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/groups":
			groupBody = string(body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"upstream-group","name":"campaign","description":"demo"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			assetBody = string(body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"upstream-asset","asset_url":"asset://upstream-asset","group_id":"upstream-group","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))

	groupCtx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/groups", `{"name":"campaign","description":"demo"}`, 42)
	groupResp, proxyErr := ProxyVideoMaterial(groupCtx, "/api/v1/groups")
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusOK, groupResp.StatusCode)
	publicGroupID := gjson.GetBytes(groupResp.Body, "id").String()
	require.Regexp(t, `^group-[0-9]{14}-[a-z0-9]{5}$`, publicGroupID)
	assert.Equal(t, publicGroupID, gjson.GetBytes(groupResp.Body, "group_id").String())
	assert.Equal(t, "campaign", gjson.GetBytes(groupResp.Body, "name").String())
	require.JSONEq(t, `{"name":"campaign","description":"demo"}`, groupBody)
	assert.NotContains(t, groupBody, "bot-")

	storedGroup, found, err := model.GetVideoAssetGroupByTokenAndPublicID(42, publicGroupID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, 1901, storedGroup.ChannelID)
	assert.Equal(t, model.VideoAssetProviderTurboVideo, storedGroup.Provider)
	assert.Equal(t, "upstream-group", storedGroup.UpstreamGroupID)

	assetCtx := newVideoMaterialProxyTestContext(
		http.MethodPost,
		"/api/v1/assets",
		fmt.Sprintf(`{"group_id":%q,"url":"https://example.com/reference.png","asset_type":"Image","name":"first-frame"}`, publicGroupID),
		42,
	)
	assetResp, proxyErr := ProxyVideoMaterial(assetCtx, "/api/v1/assets")
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusOK, assetResp.StatusCode)
	publicAssetID := gjson.GetBytes(assetResp.Body, "id").String()
	require.Regexp(t, `^asset-[0-9]{14}-[a-z0-9]{5}$`, publicAssetID)
	assert.Equal(t, publicAssetID, gjson.GetBytes(assetResp.Body, "asset_id").String())
	assert.Equal(t, "asset://"+publicAssetID, gjson.GetBytes(assetResp.Body, "asset_url").String())
	assert.Equal(t, publicGroupID, gjson.GetBytes(assetResp.Body, "group_id").String())
	require.JSONEq(t, `{"group_id":"upstream-group","asset_type":"Image","url":"https://example.com/reference.png","name":"first-frame"}`, assetBody)
	assert.NotContains(t, assetBody, "bot-")

	storedAsset, found, err := model.GetVideoAssetByTokenAndPublicID(42, publicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, storedGroup.ID, storedAsset.GroupID)
	assert.Equal(t, "upstream-asset", storedAsset.UpstreamAssetID)
	assert.Equal(t, "https://example.com/reference.png", storedAsset.SourceURL)
	assert.Equal(t, model.VideoAssetStatusCompleted, storedAsset.Status)
}

func TestProxyVideoMaterialRebindsLegacyGroupAndCreatesAssetThroughVVDance(t *testing.T) {
	setupVideoAssetServiceTestDB(t)
	var upstreamBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"group-vv-1"}}`))
		case "CreateAsset":
			upstreamBody = string(body)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"upstream-vv-1"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	insertVVDanceAssetTestChannel(t, 1902, server.URL, "default", common.ChannelStatusEnabled)

	legacyGroup := &model.VideoAssetGroup{
		PublicGroupID: "group-legacy-turbo", UserID: 7, TokenID: 42, ChannelID: 1901,
		Provider: model.VideoAssetProviderTurboVideo, UpstreamGroupID: "upstream-old-group",
		Name: "campaign", Status: model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(legacyGroup))

	ctx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/assets",
		`{"group_id":"group-legacy-turbo","url":"https://example.com/reference.png","asset_type":"Image","name":"first-frame"}`, 42)
	response, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets")
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusOK, response.StatusCode)
	publicAssetID := gjson.GetBytes(response.Body, "asset_id").String()
	require.NotEmpty(t, publicAssetID)
	assert.Equal(t, publicAssetID, gjson.GetBytes(response.Body, "id").String())
	assert.Equal(t, "asset://"+publicAssetID, gjson.GetBytes(response.Body, "asset_url").String())
	assert.Equal(t, legacyGroup.PublicGroupID, gjson.GetBytes(response.Body, "group_id").String())
	assert.Equal(t, "Processing", gjson.GetBytes(response.Body, "status").String())
	require.JSONEq(t, `{"ProjectName":"default","GroupId":"group-vv-1","URL":"https://example.com/reference.png","Name":"first-frame","AssetType":"Image"}`, upstreamBody)

	storedGroup, found, err := model.GetVideoAssetGroupByTokenAndPublicID(42, legacyGroup.PublicGroupID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, 1901, storedGroup.ChannelID)
	assert.Equal(t, model.VideoAssetProviderTurboVideo, storedGroup.Provider)
	assert.Equal(t, "upstream-old-group", storedGroup.UpstreamGroupID)
	var vvGroupBinding model.VideoAssetGroupMaterialBinding
	require.NoError(t, model.DB.Where("group_id = ? and channel_id = ?", storedGroup.ID, 1902).First(&vvGroupBinding).Error)
	assert.Equal(t, "group-vv-1", vvGroupBinding.UpstreamGroupID)
	storedAsset, found, err := model.GetVideoAssetByTokenAndPublicID(42, publicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, 1902, storedAsset.ChannelID)
	assert.Equal(t, model.VideoAssetProviderVVDance, storedAsset.Provider)
	assert.Equal(t, "upstream-vv-1", storedAsset.UpstreamAssetID)
}

func TestProxyVideoMaterialRebindsVVDanceGroupAndCreatesAssetThroughTurbo(t *testing.T) {
	setupVideoAssetServiceTestDB(t)
	var groupBody string
	var assetBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/groups":
			groupBody = string(body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"upstream-turbo-group","status":"Active"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			assetBody = string(body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"upstream-turbo-asset","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	insertUnifiedTurboChannel(t, 1902, server.URL, "default", false)

	legacyGroup := &model.VideoAssetGroup{
		PublicGroupID: "group-legacy-vvdance", UserID: 7, TokenID: 42, ChannelID: 1901,
		Provider: model.VideoAssetProviderVVDance, Name: "campaign",
		Status: model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(legacyGroup))

	ctx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/assets",
		`{"group_id":"group-legacy-vvdance","url":"https://example.com/reference.png","asset_type":"Image","name":"first-frame"}`, 42)
	response, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets")
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusOK, response.StatusCode)
	publicAssetID := gjson.GetBytes(response.Body, "asset_id").String()
	require.NotEmpty(t, publicAssetID)
	assert.Equal(t, "asset://"+publicAssetID, gjson.GetBytes(response.Body, "asset_url").String())
	require.JSONEq(t, `{"name":"campaign","description":""}`, groupBody)
	require.JSONEq(t, `{
		"group_id":"upstream-turbo-group",
		"asset_type":"Image",
		"url":"https://example.com/reference.png",
		"name":"first-frame"
	}`, assetBody)

	storedGroup, found, err := model.GetVideoAssetGroupByTokenAndPublicID(42, legacyGroup.PublicGroupID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, 1901, storedGroup.ChannelID)
	assert.Equal(t, model.VideoAssetProviderVVDance, storedGroup.Provider)
	assert.Empty(t, storedGroup.UpstreamGroupID)
	var turboGroupBinding model.VideoAssetGroupMaterialBinding
	require.NoError(t, model.DB.Where("group_id = ? and channel_id = ?", storedGroup.ID, 1902).First(&turboGroupBinding).Error)
	assert.Equal(t, "upstream-turbo-group", turboGroupBinding.UpstreamGroupID)
	storedAsset, found, err := model.GetVideoAssetByTokenAndPublicID(42, publicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, 1902, storedAsset.ChannelID)
	assert.Equal(t, model.VideoAssetProviderTurboVideo, storedAsset.Provider)
	assert.Equal(t, "upstream-turbo-asset", storedAsset.UpstreamAssetID)
}

func TestProxyVideoMaterialRejectsInvalidGroupUpdateBeforeRebinding(t *testing.T) {
	setupVideoAssetServiceTestDB(t)
	upstreamCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls++
		http.Error(w, "unexpected upstream call", http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	insertVVDanceAssetTestChannel(t, 1902, server.URL, "default", common.ChannelStatusEnabled)
	legacyGroup := &model.VideoAssetGroup{
		PublicGroupID: "group-invalid-update", UserID: 7, TokenID: 42, ChannelID: 1901,
		Provider: model.VideoAssetProviderTurboVideo, UpstreamGroupID: "upstream-old-group",
		Name: "campaign", Status: model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(legacyGroup))

	ctx := newVideoMaterialProxyTestContext(http.MethodPut, "/api/v1/groups/"+legacyGroup.PublicGroupID,
		fmt.Sprintf(`{"name":%q}`, strings.Repeat("x", 65)), 42)
	response, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/groups/"+legacyGroup.PublicGroupID)
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusBadRequest, response.StatusCode)
	assert.Equal(t, "invalid_request", gjson.GetBytes(response.Body, "error.code").String())
	assert.Zero(t, upstreamCalls)

	stored, found, err := model.GetVideoAssetGroupByTokenAndPublicID(42, legacyGroup.PublicGroupID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, legacyGroup.ChannelID, stored.ChannelID)
	assert.Equal(t, legacyGroup.Provider, stored.Provider)
	assert.Equal(t, legacyGroup.UpstreamGroupID, stored.UpstreamGroupID)
}

func TestProxyVideoMaterialUpdatesAndDeletesBindingsAfterLegacyChannelExit(t *testing.T) {
	setupVideoAssetServiceTestDB(t)
	upstreamCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		require.Equal(t, http.MethodPost, r.Method)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"upstream-rebound-group"}}`))
		case "UpdateAssetGroup":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{}}`))
		default:
			http.Error(w, "unexpected Ark material action", http.StatusInternalServerError)
		}
	}))
	t.Cleanup(server.Close)
	insertVVDanceAssetTestChannel(t, 1902, server.URL, "default", common.ChannelStatusEnabled)

	legacyGroup := &model.VideoAssetGroup{
		PublicGroupID: "group-legacy-update", UserID: 7, TokenID: 42, ChannelID: 1901,
		Provider: model.VideoAssetProviderTurboVideo, UpstreamGroupID: "upstream-old-group",
		Name: "campaign", Status: model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(legacyGroup))
	legacyAsset := &model.VideoAsset{
		PublicAssetID: "asset-legacy-update", UserID: 7, TokenID: 42, GroupID: legacyGroup.ID,
		ChannelID: 1901, Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image",
		Status: model.VideoAssetStatusCompleted, DisplayName: "old-name",
		SourceURL: "https://example.com/reference.png", UpstreamAssetID: "upstream-old-asset",
		UpstreamAssetURL: "asset://upstream-old-asset",
	}
	require.NoError(t, model.InsertVideoAssetForActiveGroup(legacyGroup, legacyAsset))
	deletableLegacyGroup := &model.VideoAssetGroup{
		PublicGroupID: "group-legacy-delete", UserID: 7, TokenID: 42, ChannelID: 1901,
		Provider: model.VideoAssetProviderTurboVideo, UpstreamGroupID: "upstream-delete-group",
		Name: "delete-me", Status: model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(deletableLegacyGroup))

	groupCtx := newVideoMaterialProxyTestContext(http.MethodPut, "/api/v1/groups/"+legacyGroup.PublicGroupID, `{"name":"renamed-group"}`, 42)
	groupResponse, proxyErr := ProxyVideoMaterial(groupCtx, "/api/v1/groups/"+legacyGroup.PublicGroupID)
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusOK, groupResponse.StatusCode)
	assert.Equal(t, "renamed-group", gjson.GetBytes(groupResponse.Body, "name").String())

	assetCtx := newVideoMaterialProxyTestContext(http.MethodPut, "/api/v1/assets/"+legacyAsset.PublicAssetID, `{"name":"renamed-asset"}`, 42)
	assetResponse, proxyErr := ProxyVideoMaterial(assetCtx, "/api/v1/assets/"+legacyAsset.PublicAssetID)
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusOK, assetResponse.StatusCode)
	assert.Equal(t, "renamed-asset", gjson.GetBytes(assetResponse.Body, "name").String())

	deleteAssetCtx := newVideoMaterialProxyTestContext(http.MethodDelete, "/api/v1/assets/"+legacyAsset.PublicAssetID, "", 42)
	deleteAssetResponse, proxyErr := ProxyVideoMaterial(deleteAssetCtx, "/api/v1/assets/"+legacyAsset.PublicAssetID)
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusOK, deleteAssetResponse.StatusCode)

	deleteGroupCtx := newVideoMaterialProxyTestContext(http.MethodDelete, "/api/v1/groups/"+deletableLegacyGroup.PublicGroupID, "", 42)
	deleteGroupResponse, proxyErr := ProxyVideoMaterial(deleteGroupCtx, "/api/v1/groups/"+deletableLegacyGroup.PublicGroupID)
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusOK, deleteGroupResponse.StatusCode)
	assert.Equal(t, 2, upstreamCalls)

	_, found, err := model.GetVideoAssetByTokenAndPublicID(42, legacyAsset.PublicAssetID)
	require.NoError(t, err)
	assert.False(t, found)
	_, found, err = model.GetVideoAssetGroupByTokenAndPublicID(42, deletableLegacyGroup.PublicGroupID)
	require.NoError(t, err)
	assert.False(t, found)
}

func TestProxyVideoMaterialLocallyUpdatesAndDeletesWithoutReplacementChannel(t *testing.T) {
	setupVideoAssetServiceTestDB(t)
	asset := &model.VideoAsset{
		PublicAssetID: "asset-no-replacement", UserID: 7, TokenID: 42, ChannelID: 1901,
		Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image",
		Status: model.VideoAssetStatusCompleted, DisplayName: "old-name",
		SourceURL: "https://example.com/reference.png", UpstreamAssetID: "upstream-old-asset",
		UpstreamAssetURL: "asset://upstream-old-asset",
	}
	require.NoError(t, model.InsertVideoAsset(asset))
	group := &model.VideoAssetGroup{
		PublicGroupID: "group-no-replacement", UserID: 7, TokenID: 42, ChannelID: 1901,
		Provider: model.VideoAssetProviderTurboVideo, UpstreamGroupID: "upstream-old-group",
		Name: "old-group", Status: model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))

	updateCtx := newVideoMaterialProxyTestContext(http.MethodPut, "/api/v1/assets/"+asset.PublicAssetID, `{"name":"renamed"}`, 42)
	updateResponse, proxyErr := ProxyVideoMaterial(updateCtx, "/api/v1/assets/"+asset.PublicAssetID)
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusOK, updateResponse.StatusCode)
	assert.Equal(t, "renamed", gjson.GetBytes(updateResponse.Body, "name").String())

	deleteAssetCtx := newVideoMaterialProxyTestContext(http.MethodDelete, "/api/v1/assets/"+asset.PublicAssetID, "", 42)
	deleteAssetResponse, proxyErr := ProxyVideoMaterial(deleteAssetCtx, "/api/v1/assets/"+asset.PublicAssetID)
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusOK, deleteAssetResponse.StatusCode)

	deleteGroupCtx := newVideoMaterialProxyTestContext(http.MethodDelete, "/api/v1/groups/"+group.PublicGroupID, "", 42)
	deleteGroupResponse, proxyErr := ProxyVideoMaterial(deleteGroupCtx, "/api/v1/groups/"+group.PublicGroupID)
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusOK, deleteGroupResponse.StatusCode)

	_, found, err := model.GetVideoAssetByTokenAndPublicID(42, asset.PublicAssetID)
	require.NoError(t, err)
	assert.False(t, found)
	_, found, err = model.GetVideoAssetGroupByTokenAndPublicID(42, group.PublicGroupID)
	require.NoError(t, err)
	assert.False(t, found)
}

func TestProxyVideoMaterialReadsBoundAssetAfterLegacyChannelLeavesRoute(t *testing.T) {
	setupVideoAssetServiceTestDB(t)
	legacyCalls := 0
	legacyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legacyCalls++
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/api/v1/assets/upstream-old", r.URL.Path)
		_, _ = w.Write([]byte(`{"id":"upstream-old","status":"Active"}`))
	}))
	t.Cleanup(legacyServer.Close)
	insertUnifiedTurboChannel(t, 1901, legacyServer.URL, "legacy", false)

	currentCalls := 0
	currentServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		currentCalls++
		http.Error(w, "asset detail must not migrate eagerly", http.StatusInternalServerError)
	}))
	t.Cleanup(currentServer.Close)
	insertVVDanceAssetTestChannel(t, 1902, currentServer.URL, "default", common.ChannelStatusEnabled)

	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID: "asset-local-after-switch", UserID: 7, TokenID: 42, ChannelID: 1901,
		Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image",
		Status: model.VideoAssetStatusCompleted, DisplayName: "reference",
		SourceURL: "https://example.com/reference.png", UpstreamAssetID: "upstream-old",
		UpstreamAssetURL: "asset://upstream-old",
	}))

	ctx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/assets/asset-local-after-switch", "", 42)
	response, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets/asset-local-after-switch")
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "asset-local-after-switch", gjson.GetBytes(response.Body, "asset_id").String())
	assert.Equal(t, "asset://asset-local-after-switch", gjson.GetBytes(response.Body, "asset_url").String())
	assert.Equal(t, 1, legacyCalls)
	assert.Zero(t, currentCalls)
}

func TestProxyVideoMaterialRecreateUsesCurrentVVDanceChannel(t *testing.T) {
	setupVideoAssetServiceTestDB(t)
	assetCreateCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"group-vv-fallback"}}`))
		case "CreateAsset":
			assetCreateCalls++
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"upstream-vv-new"}}`))
		case "GetAsset":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"upstream-vv-new","GroupId":"group-vv-fallback","Status":"Active","URL":"https://ark-media.example.com/reference.png"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	insertVVDanceAssetTestChannel(t, 1902, server.URL, "default", common.ChannelStatusEnabled)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID: "asset-public-recreate", UserID: 7, TokenID: 42, ChannelID: 1901,
		Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image",
		Status: model.VideoAssetStatusCompleted, DisplayName: "reference",
		SourceURL: "https://example.com/reference.png", UpstreamAssetID: "upstream-old",
		UpstreamAssetURL: "asset://upstream-old",
	}))

	ctx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/assets/asset-public-recreate/recreate", `{}`, 42)
	response, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets/asset-public-recreate/recreate")
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusOK, response.StatusCode)
	assert.Equal(t, "asset-public-recreate", gjson.GetBytes(response.Body, "asset_id").String())
	assert.Equal(t, "asset://asset-public-recreate", gjson.GetBytes(response.Body, "asset_url").String())
	assert.Equal(t, 1, assetCreateCalls)

	stored, found, err := model.GetVideoAssetByTokenAndPublicID(42, "asset-public-recreate")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, 1902, stored.ChannelID)
	assert.Equal(t, model.VideoAssetProviderVVDance, stored.Provider)
	assert.Equal(t, "upstream-vv-new", stored.UpstreamAssetID)
}

func TestProxyVideoMaterialListsOnlyTokenOwnedCompatibleRecords(t *testing.T) {
	upstreamCalls := 0
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls++
		http.Error(w, "local lists must not query upstream", http.StatusInternalServerError)
	}))

	ownGroup := &model.VideoAssetGroup{
		PublicGroupID: "group-own", UserID: 7, TokenID: 42, ChannelID: 1901,
		Provider: model.VideoAssetProviderTurboVideo, UpstreamGroupID: "upstream-own",
		Name: "campaign", Status: model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(ownGroup))
	require.NoError(t, model.InsertVideoAssetGroup(&model.VideoAssetGroup{
		PublicGroupID: "group-other-token", UserID: 8, TokenID: 7, ChannelID: 1901,
		Provider: model.VideoAssetProviderTurboVideo, UpstreamGroupID: "upstream-other",
		Name: "private", Status: model.VideoAssetGroupStatusActive,
	}))
	require.NoError(t, model.InsertVideoAssetGroup(&model.VideoAssetGroup{
		PublicGroupID: "group-other-provider", UserID: 7, TokenID: 42, ChannelID: 1901,
		Provider: model.VideoAssetProviderVVDance, Name: "other-provider", Status: model.VideoAssetGroupStatusActive,
	}))
	require.NoError(t, model.InsertVideoAssetGroup(&model.VideoAssetGroup{
		PublicGroupID: "group-unsupported", UserID: 7, TokenID: 42, ChannelID: 1901,
		Provider: "xingyun_tc", Name: "hidden-provider", Status: model.VideoAssetGroupStatusActive,
	}))
	require.NoError(t, model.InsertVideoAssetForActiveGroup(ownGroup, &model.VideoAsset{
		PublicAssetID: "asset-own", UserID: 7, TokenID: 42, GroupID: ownGroup.ID,
		ChannelID: 1901, Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image",
		Status: model.VideoAssetStatusCompleted, DisplayName: "first-frame",
		SourceURL: "https://example.com/reference.png", UpstreamAssetID: "upstream-asset",
		UpstreamAssetURL: "asset://upstream-asset",
	}))
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID: "asset-other-provider", UserID: 7, TokenID: 42, ChannelID: 1901,
		Provider: model.VideoAssetProviderVVDance, AssetType: "Image",
		Status: model.VideoAssetStatusCompleted, DisplayName: "hidden",
	}))
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID: "asset-unsupported", UserID: 7, TokenID: 42, ChannelID: 1901,
		Provider: "xingyun_tc", AssetType: "Image",
		Status: model.VideoAssetStatusCompleted, DisplayName: "hidden-provider",
	}))

	groupCtx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/groups", "", 42)
	groupResp, proxyErr := ProxyVideoMaterial(groupCtx, "/api/v1/groups")
	require.Nil(t, proxyErr)
	require.JSONEq(t, `{
		"items":[
			{"id":"group-other-provider","group_id":"group-other-provider","name":"other-provider","status":"Active"},
			{"id":"group-own","group_id":"group-own","name":"campaign","status":"Active"}
		],
		"total":2,"page":1,"size":20
	}`, string(groupResp.Body))

	assetCtx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/assets?page=1&size=20", "", 42)
	assetResp, proxyErr := ProxyVideoMaterial(assetCtx, "/api/v1/assets")
	require.Nil(t, proxyErr)
	require.JSONEq(t, `{
			"items":[
			{"asset_id":"asset-other-provider","data":{
				"id":"asset-other-provider","asset_id":"asset-other-provider","asset_url":"asset://asset-other-provider",
				"name":"hidden","group_id":"","asset_type":"Image","status":"Active","error":null
			}},
			{"asset_id":"asset-own","data":{
				"id":"asset-own","asset_id":"asset-own","asset_url":"asset://asset-own",
				"name":"first-frame","group_id":"group-own","asset_type":"Image","status":"Active","error":null
			}}],
			"total":2,"page":1,"size":20
		}`, string(assetResp.Body))
	assert.Zero(t, upstreamCalls)
}

func TestProxyVideoMaterialRejectsUnknownAndCrossTokenAssetIDsLocally(t *testing.T) {
	upstreamCalls := 0
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls++
		http.Error(w, "unexpected upstream call", http.StatusInternalServerError)
	}))
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID: "asset-public", UserID: 7, TokenID: 42, ChannelID: 1901,
		Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image",
		Status: model.VideoAssetStatusCompleted, DisplayName: "reference",
		UpstreamAssetID: "upstream-secret", UpstreamAssetURL: "asset://upstream-secret",
	}))

	for _, test := range []struct {
		tokenID int
		assetID string
	}{
		{tokenID: 42, assetID: "upstream-secret"},
		{tokenID: 7, assetID: "asset-public"},
		{tokenID: 42, assetID: "bot-42-reference"},
	} {
		ctx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/assets/"+test.assetID, "", test.tokenID)
		resp, requestErr := ProxyVideoMaterial(ctx, "/api/v1/assets/"+test.assetID)
		require.Nil(t, requestErr)
		require.Equal(t, http.StatusNotFound, resp.StatusCode)
		assert.Equal(t, "asset_not_found", gjson.GetBytes(resp.Body, "error.code").String())
	}
	assert.Zero(t, upstreamCalls)
}

func TestProxyVideoMaterialDeleteIsIdempotentWithMissingUpstreamAsset(t *testing.T) {
	getCalls := 0
	deleteCalls := 0
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/upstream-missing":
			getCalls++
			_, _ = w.Write([]byte(`{"id":"upstream-missing","status":"Active"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/assets/upstream-missing":
			deleteCalls++
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID: "asset-public", UserID: 7, TokenID: 42, ChannelID: 1901,
		Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image",
		Status: model.VideoAssetStatusCompleted, DisplayName: "reference",
		UpstreamAssetID: "upstream-missing", UpstreamAssetURL: "asset://upstream-missing",
	}))

	for range 2 {
		ctx := newVideoMaterialProxyTestContext(http.MethodDelete, "/api/v1/assets/asset-public", "", 42)
		resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets/asset-public")
		require.Nil(t, proxyErr)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.JSONEq(t, `{}`, string(resp.Body))
	}
	assert.Zero(t, getCalls, "删除不应刷新或重传素材")
	assert.Equal(t, 1, deleteCalls)
	_, found, err := model.GetVideoAssetByTokenAndPublicID(42, "asset-public")
	require.NoError(t, err)
	assert.False(t, found)
}

func TestProxyVideoMaterialRecreateKeepsPublicIDAndReuploadsSourceURL(t *testing.T) {
	oldGetCalls, newGetCalls, createCalls := 0, 0, 0
	var createBody string
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/upstream-old":
			oldGetCalls++
			http.NotFound(w, r)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/upstream-new":
			newGetCalls++
			_, _ = w.Write([]byte(`{"id":"upstream-new","status":"Active"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			createCalls++
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			createBody = string(body)
			_, _ = w.Write([]byte(`{"id":"upstream-new","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID: "asset-public", UserID: 7, TokenID: 42, ChannelID: 1901,
		Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image",
		Status: model.VideoAssetStatusCompleted, DisplayName: "reference",
		SourceURL:       "https://example.com/reference.png",
		UpstreamAssetID: "upstream-old", UpstreamAssetURL: "asset://upstream-old",
	}))

	ctx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/assets/asset-public/recreate", "{}", 42)
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets/asset-public/recreate")
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "asset-public", gjson.GetBytes(resp.Body, "id").String())
	assert.Equal(t, "asset://asset-public", gjson.GetBytes(resp.Body, "asset_url").String())
	require.JSONEq(t, `{"asset_type":"Image","url":"https://example.com/reference.png","name":"reference"}`, createBody)
	assert.NotContains(t, createBody, "bot-")
	// 显式重传不额外进入详情自愈，旧素材仅按既有策略确认，新素材必须查询确认。
	assert.Equal(t, 3, oldGetCalls)
	assert.Positive(t, newGetCalls)
	assert.Equal(t, 1, createCalls, "一次显式重传只能创建一个上游素材")

	stored, found, err := model.GetVideoAssetByTokenAndPublicID(42, "asset-public")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "upstream-new", stored.UpstreamAssetID)
	assert.Equal(t, "https://example.com/reference.png", stored.SourceURL)
	assert.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
}

func TestProxyVideoMaterialFailedCreateRemovesPlaceholder(t *testing.T) {
	upstreamCalls := 0
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"InvalidParameter.DownloadFailed","message":"download failed"}}`))
	}))

	ctx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/assets", `{"url":"https://example.com/reference.png"}`, 42)
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets")
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Equal(t, "InvalidParameter.DownloadFailed", gjson.GetBytes(resp.Body, "error.code").String())
	assert.Equal(t, "download failed", gjson.GetBytes(resp.Body, "error.message").String())
	assert.Equal(t, 1, upstreamCalls, "非瞬时下载错误不能重试")

	var activeMappings int64
	require.NoError(t, model.DB.Model(&model.VideoAsset{}).
		Where("token_id = ? and provider = ? and deleted_at = ?", 42, model.VideoAssetProviderTurboVideo, 0).
		Count(&activeMappings).Error)
	assert.Zero(t, activeMappings)
}

func TestProxyVideoMaterialRetriesTransientDownloadTimeoutOnce(t *testing.T) {
	upstreamCalls := 0
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls++
		w.Header().Set("Content-Type", "application/json")
		if upstreamCalls == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"InvalidParameter.DownloadFailed: net/http: TLS handshake timeout"}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"upstream-private-retried","status":"Active"}`))
	}))
	logBuffer := captureVideoMaterialTestLogs(t)

	ctx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/assets", `{"url":"https://example.com/transient.png"}`, 42)
	ctx.Set(common.RequestIdKey, "req-private-create-retry")
	ctx.Request = ctx.Request.WithContext(context.WithValue(ctx.Request.Context(), common.RequestIdKey, "req-private-create-retry"))
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets")

	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, 2, upstreamCalls)
	assert.NotEmpty(t, gjson.GetBytes(resp.Body, "asset_id").String())
	logOutput := logBuffer.String()
	assert.Contains(t, logOutput, `stage="CreateAsset" attempt=1`)
	assert.Contains(t, logOutput, `stage="CreateAsset" attempt=2`)
	assert.Equal(t, 2, strings.Count(logOutput, "material_upstream_request "))
}

func TestProxyVideoMaterialLogsClientAndConvertedUpstreamRequests(t *testing.T) {
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"InvalidParameter.DownloadFailed","message":"download failed"}}`))
	}))
	logBuffer := captureVideoMaterialTestLogs(t)

	requestBody := `{"model":"seedance-video","asset_type":"Image","url":"https://example.com/reference.png?signature=customer-value"}`
	ctx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/assets?model=seedance-video", requestBody, 42)
	ctx.Set(common.RequestIdKey, "req-material-log")
	ctx.Request = ctx.Request.WithContext(context.WithValue(ctx.Request.Context(), common.RequestIdKey, "req-material-log"))
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets")
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)

	logOutput := logBuffer.String()
	requestLine := lastVideoMaterialLogLine(t, logOutput, "material_client_request")
	upstreamRequestLine := lastVideoMaterialLogLine(t, logOutput, "material_upstream_request")
	upstreamResponseLine := lastVideoMaterialLogLine(t, logOutput, "material_upstream_response")
	responseLine := lastVideoMaterialLogLine(t, logOutput, "material_client_response")
	assert.Contains(t, logOutput, `| req-material-log | material_client_request`)
	assert.Contains(t, requestLine, "body="+requestBody)
	assert.NotContains(t, requestLine, `request_id=`)
	assert.NotContains(t, upstreamRequestLine, `request_id=`)
	assert.Contains(t, upstreamRequestLine, `"name":"reference"`)
	assert.NotContains(t, upstreamRequestLine, `"model"`)
	assert.Contains(t, upstreamResponseLine, "InvalidParameter.DownloadFailed")
	assert.Contains(t, responseLine, `"code":"InvalidParameter.DownloadFailed"`)
	assert.Contains(t, responseLine, `"message":"download failed"`)
	assert.Contains(t, responseLine, `status_code=400 body=`)
	assert.NotContains(t, responseLine, `upstream_body=`)
	assert.Less(t, strings.Index(upstreamResponseLine, `provider="turbo_video"`), strings.Index(upstreamResponseLine, `method="POST"`))
	assert.Less(t, strings.Index(upstreamResponseLine, `method="POST"`), strings.Index(upstreamResponseLine, `target="`))
	assert.Less(t, strings.Index(upstreamResponseLine, `target="`), strings.Index(upstreamResponseLine, `status_code=400`))
	assert.Less(t, strings.Index(upstreamResponseLine, `status_code=400`), strings.Index(upstreamResponseLine, `body=`))
	assert.NotContains(t, logOutput, "upstream-key")
}

func TestProxyVideoMaterialRequiresTokenIdentityBeforeUpstreamCall(t *testing.T) {
	upstreamCalls := 0
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))

	ctx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/groups", "", 0)
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/groups")
	require.Nil(t, resp)
	require.NotNil(t, proxyErr)
	require.Equal(t, http.StatusUnauthorized, proxyErr.StatusCode)
	require.Zero(t, upstreamCalls)
}

func TestProxyVideoMaterialRejectsAmbiguousOwnershipInputs(t *testing.T) {
	upstreamCalls := 0
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))

	tests := []struct {
		name         string
		method       string
		requestPath  string
		upstreamPath string
		body         string
	}{
		{name: "duplicate name", method: http.MethodPost, requestPath: "/api/v1/groups", upstreamPath: "/api/v1/groups", body: `{"name":"first","name":"second"}`},
		{name: "duplicate group id", method: http.MethodPost, requestPath: "/api/v1/assets", upstreamPath: "/api/v1/assets", body: `{"group_id":"","group_id":"foreign","url":"https://example.com/input.png"}`},
		{name: "non canonical name", method: http.MethodPut, requestPath: "/api/v1/assets/own", upstreamPath: "/api/v1/assets/own", body: `{"Name":"renamed"}`},
		{name: "non canonical group id", method: http.MethodPost, requestPath: "/api/v1/assets", upstreamPath: "/api/v1/assets", body: `{"Group_ID":"foreign","url":"https://example.com/input.png"}`},
		{name: "asset group reassignment", method: http.MethodPut, requestPath: "/api/v1/assets/own", upstreamPath: "/api/v1/assets/own", body: `{"group_id":"foreign","name":"renamed"}`},
		{name: "recreate fields", method: http.MethodPost, requestPath: "/api/v1/assets/own/recreate", upstreamPath: "/api/v1/assets/own/recreate", body: `{"force":true}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx := newVideoMaterialProxyTestContext(test.method, test.requestPath, test.body, 42)
			resp, proxyErr := ProxyVideoMaterial(ctx, test.upstreamPath)
			require.Nil(t, resp)
			require.NotNil(t, proxyErr)
			require.Equal(t, http.StatusBadRequest, proxyErr.StatusCode)
		})
	}
	require.Zero(t, upstreamCalls)
}

func TestProxyVideoMaterialRejectsUnsupportedQueryBeforeUpstreamCall(t *testing.T) {
	upstreamCalls := 0
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[],"total":0,"page":1,"size":20}`))
	}))

	for _, requestPath := range []string{
		"/api/v1/assets?page=1&include=owner",
		"/api/v1/assets?page=0",
		"/api/v1/assets?size=101",
		"/api/v1/assets?page=1&page=2",
	} {
		ctx := newVideoMaterialProxyTestContext(http.MethodGet, requestPath, "", 42)
		resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets")
		require.Nil(t, resp)
		require.NotNil(t, proxyErr)
		require.Equal(t, http.StatusBadRequest, proxyErr.StatusCode)
	}
	require.Zero(t, upstreamCalls)
}

func TestProxyVideoMaterialProxiesAvatarSessionPath(t *testing.T) {
	setupVideoAssetServiceTestDB(t)

	var upstreamPath string
	var upstreamMethod string
	var upstreamAuthorization string
	var upstreamBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamPath = r.URL.Path
		upstreamMethod = r.Method
		upstreamAuthorization = r.Header.Get("Authorization")
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		upstreamBody = string(body)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"byted_token":"token-1","h5_link":"https://verify.example.com/link","is_qrcode":false}`))
	}))
	defer server.Close()

	priority := int64(1)
	setting, err := common.Marshal(dto.ChannelSettings{AssetBaseURL: server.URL})
	require.NoError(t, err)
	insertVideoAssetServiceChannel(t, model.Channel{
		Id:       1002,
		Type:     constant.ChannelTypeTurboVideo,
		Key:      "upstream-key",
		Status:   common.ChannelStatusEnabled,
		Name:     "turbo-material",
		Group:    "default",
		Models:   "seedance-video",
		Setting:  common.GetPointer(string(setting)),
		Priority: &priority,
	}, "default", "seedance-video", priority, 0)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v1/avatars/sessions?model=seedance-video", strings.NewReader(`{"is_qrcode":false}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	ctx.Set("token_model_limit_enabled", false)

	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/avatars/sessions")
	require.Nil(t, proxyErr)
	require.NotNil(t, resp)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.JSONEq(t, `{"byted_token":"token-1","h5_link":"https://verify.example.com/link","is_qrcode":false}`, string(resp.Body))
	require.Equal(t, http.MethodPost, upstreamMethod)
	require.Equal(t, "/api/v1/avatars/sessions", upstreamPath)
	require.Equal(t, "Bearer upstream-key", upstreamAuthorization)
	require.JSONEq(t, `{"is_qrcode":false}`, upstreamBody)
}

func TestProxyVideoMaterialProxiesAvatarSessionStatusAndResultPaths(t *testing.T) {
	setupVideoAssetServiceTestDB(t)

	seenPaths := make([]string, 0, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"byted_token":"token-1","status":"pending"}`))
	}))
	defer server.Close()

	priority := int64(1)
	setting, err := common.Marshal(dto.ChannelSettings{AssetBaseURL: server.URL})
	require.NoError(t, err)
	insertVideoAssetServiceChannel(t, model.Channel{
		Id:       1004,
		Type:     constant.ChannelTypeTurboVideo,
		Key:      "upstream-key",
		Status:   common.ChannelStatusEnabled,
		Name:     "turbo-material",
		Group:    "default",
		Models:   "seedance-video",
		Setting:  common.GetPointer(string(setting)),
		Priority: &priority,
	}, "default", "seedance-video", priority, 0)

	for _, item := range []struct {
		requestPath  string
		upstreamPath string
	}{
		{
			requestPath:  "/api/v1/avatars/sessions/token-1/status?model=seedance-video",
			upstreamPath: "/api/v1/avatars/sessions/token-1/status",
		},
		{
			requestPath:  "/api/v1/avatars/sessions/token-1/result?model=seedance-video",
			upstreamPath: "/api/v1/avatars/sessions/token-1/result",
		},
	} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, item.requestPath, nil)
		common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
		ctx.Set("token_model_limit_enabled", false)

		resp, proxyErr := ProxyVideoMaterial(ctx, item.upstreamPath)
		require.Nil(t, proxyErr)
		require.NotNil(t, resp)
		require.Equal(t, http.StatusOK, resp.StatusCode)
	}
	require.Equal(t, []string{
		"/api/v1/avatars/sessions/token-1/status",
		"/api/v1/avatars/sessions/token-1/result",
	}, seenPaths)
}

func TestProxyVideoMaterialAuxiliaryRouteCannotRedirectIntoIsolatedRoute(t *testing.T) {
	isolatedRouteCalls := 0
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/me":
			http.Redirect(w, r, "/api/v1/assets", http.StatusFound)
		case "/api/v1/assets":
			isolatedRouteCalls++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"asset_id":"foreign","data":{"name":"secret"}}],"total":1}`))
		default:
			http.NotFound(w, r)
		}
	}))

	ctx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/auth/me", "", 42)
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/auth/me")
	require.Nil(t, resp)
	require.NotNil(t, proxyErr)
	require.Equal(t, http.StatusBadGateway, proxyErr.StatusCode)
	require.Zero(t, isolatedRouteCalls)
}

func TestProxyVideoMaterialAuxiliaryRoutesRemainUnmodified(t *testing.T) {
	var credentialBody string
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/me":
			_, _ = w.Write([]byte(`{"username":"shared-upstream-user"}`))
		case "/api/v1/credentials":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			credentialBody = string(body)
			_, _ = w.Write([]byte(`{"access_key":"ak-test"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	logBuffer := captureVideoMaterialTestLogs(t)

	authCtx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/auth/me", "", 42)
	authResp, proxyErr := ProxyVideoMaterial(authCtx, "/api/v1/auth/me")
	require.Nil(t, proxyErr)
	require.JSONEq(t, `{"username":"shared-upstream-user"}`, string(authResp.Body))

	credentialCtx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/credentials", `{"name":"client-credential"}`, 42)
	credentialResp, proxyErr := ProxyVideoMaterial(credentialCtx, "/api/v1/credentials")
	require.Nil(t, proxyErr)
	require.JSONEq(t, `{"access_key":"ak-test"}`, string(credentialResp.Body))
	require.JSONEq(t, `{"name":"client-credential"}`, credentialBody)
	logOutput := logBuffer.String()
	requestLine := lastVideoMaterialLogLine(t, logOutput, "material_client_request")
	responseLine := lastVideoMaterialLogLine(t, logOutput, "material_client_response")
	upstreamRequestLine := lastVideoMaterialLogLine(t, logOutput, "material_upstream_request")
	upstreamResponseLine := lastVideoMaterialLogLine(t, logOutput, "material_upstream_response")
	assert.Contains(t, requestLine, `body={"name":"client-credential"}`)
	assert.Contains(t, responseLine, `body={"access_key":"ak-test"}`)
	assert.Contains(t, upstreamRequestLine, `stage="/api/v1/credentials"`)
	assert.Contains(t, upstreamRequestLine, `body={"name":"client-credential"}`)
	assert.Contains(t, upstreamResponseLine, `status_code=200 body={"access_key":"ak-test"}`)
	assert.Equal(t, 2, strings.Count(logOutput, "material_upstream_request "))
	assert.Equal(t, 2, strings.Count(logOutput, "material_upstream_response "))
	assert.NotContains(t, responseLine, `upstream_body=`)
}

func TestProxySignedVideoMaterialPreservesSignatureHeaders(t *testing.T) {
	setupVideoAssetServiceTestDB(t)
	logBuffer := captureVideoMaterialTestLogs(t)

	var upstreamPath string
	var upstreamQuery string
	var upstreamHost string
	var upstreamAuthorization string
	var upstreamDate string
	var upstreamBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamPath = r.URL.Path
		upstreamQuery = r.URL.RawQuery
		upstreamHost = r.Host
		upstreamAuthorization = r.Header.Get("Authorization")
		upstreamDate = r.Header.Get("X-Date")
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		upstreamBody = string(body)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"ResponseMetadata":{"RequestId":"req-1"},"Result":{"Items":[]}}`))
	}))
	defer server.Close()

	priority := int64(10)
	setting, err := common.Marshal(dto.ChannelSettings{AssetBaseURL: server.URL})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.Channel{
		Id:       1003,
		Type:     constant.ChannelTypeTurboVideo,
		Key:      "unused-for-signed-proxy",
		Status:   common.ChannelStatusEnabled,
		Name:     "turbo-material",
		Group:    "default",
		Setting:  common.GetPointer(string(setting)),
		Priority: &priority,
	}).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=ListAssets&Version=2024-01-01", strings.NewReader(`{"PageNumber":1}`))
	ctx.Request.Host = "gateway.example.com"
	ctx.Request.Header.Set("Authorization", "HMAC-SHA256 Credential=ak/test, SignedHeaders=host;x-date, Signature=abc")
	ctx.Request.Header.Set("X-Date", "20260706T010203Z")
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set(common.RequestIdKey, "req-signed-material")
	ctx.Request = ctx.Request.WithContext(context.WithValue(ctx.Request.Context(), common.RequestIdKey, "req-signed-material"))

	resp, proxyErr := ProxySignedVideoMaterial(ctx, "/api/v3/")
	require.Nil(t, proxyErr)
	require.NotNil(t, resp)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "/api/v3/", upstreamPath)
	require.Equal(t, "Action=ListAssets&Version=2024-01-01", upstreamQuery)
	require.Equal(t, "gateway.example.com", upstreamHost)
	require.Equal(t, "HMAC-SHA256 Credential=ak/test, SignedHeaders=host;x-date, Signature=abc", upstreamAuthorization)
	require.Equal(t, "20260706T010203Z", upstreamDate)
	require.JSONEq(t, `{"PageNumber":1}`, upstreamBody)
	logOutput := logBuffer.String()
	upstreamRequestLine := lastVideoMaterialLogLine(t, logOutput, "material_upstream_request")
	upstreamResponseLine := lastVideoMaterialLogLine(t, logOutput, "material_upstream_response")
	clientResponseLine := lastVideoMaterialLogLine(t, logOutput, "material_client_response")
	assert.Contains(t, upstreamRequestLine, `stage="ListAssets"`)
	assert.Contains(t, upstreamRequestLine, `body={"PageNumber":1}`)
	assert.Contains(t, upstreamResponseLine, `status_code=200 body={"ResponseMetadata"`)
	assert.NotContains(t, logOutput, "unused-for-signed-proxy")
	assert.NotContains(t, upstreamRequestLine, "HMAC-SHA256")
	assert.NotContains(t, clientResponseLine, `upstream_body=`)
}

func TestProxySignedVideoMaterialPreservesCanonicalPathAndRejectsBearer(t *testing.T) {
	upstreamCalls := 0
	upstreamPath := ""
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		upstreamPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ResponseMetadata":{"RequestId":"req-1"},"Result":{}}`))
	}))

	signedCtx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v3?Action=GetAsset&Version=2024-01-01", `{}`, 42)
	signedCtx.Request.Header.Set("Authorization", "HMAC-SHA256 Credential=ak/test, SignedHeaders=host, Signature=abc")
	resp, proxyErr := ProxySignedVideoMaterial(signedCtx, signedCtx.Request.URL.Path)
	require.Nil(t, proxyErr)
	require.NotNil(t, resp)
	assert.Equal(t, "/api/v3", upstreamPath)
	assert.Equal(t, 1, upstreamCalls)

	bearerCtx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v3/?Action=GetAsset&Version=2024-01-01", `{}`, 42)
	bearerCtx.Request.Header.Set("Authorization", "Bearer sk-client-secret")
	resp, proxyErr = ProxySignedVideoMaterial(bearerCtx, bearerCtx.Request.URL.Path)
	require.Nil(t, resp)
	require.NotNil(t, proxyErr)
	assert.Equal(t, http.StatusUnauthorized, proxyErr.StatusCode)
	assert.Equal(t, 1, upstreamCalls, "Bearer Token 不能被签名代理转发")
}

func TestSelectVideoMaterialChannelAllowsMissingModelWhenTokenLimitEnabled(t *testing.T) {
	setupVideoAssetServiceTestDB(t)

	priority := int64(1)
	insertVideoAssetServiceChannel(t, model.Channel{
		Id:       1005,
		Type:     constant.ChannelTypeTurboVideo,
		Key:      "upstream-key",
		Status:   common.ChannelStatusEnabled,
		Name:     "turbo-material",
		Group:    "default",
		Priority: &priority,
	}, "default", "seedance-video", priority, 0)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	ctx.Set("token_model_limit_enabled", true)

	channel, group, err := selectVideoMaterialChannel(ctx, "")
	require.NoError(t, err)
	require.NotNil(t, channel)
	require.Equal(t, 1005, channel.Id)
	require.Equal(t, "default", group)
}

func TestSelectVideoMaterialChannelRejectsForbiddenExplicitModel(t *testing.T) {
	setupVideoAssetServiceTestDB(t)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimit, map[string]bool{
		"other-model": true,
	})

	channel, group, err := selectVideoMaterialChannel(ctx, "seedance-video")
	require.Error(t, err)
	require.Nil(t, channel)
	require.Empty(t, group)
	require.Contains(t, err.Error(), "token is not allowed to use model seedance-video")
}

func TestChooseVideoMaterialChannelIsStableByPriorityAndID(t *testing.T) {
	lowPriority := int64(1)
	highPriority := int64(10)

	got := chooseVideoMaterialChannel([]*model.Channel{
		{Id: 30, Priority: &highPriority},
		{Id: 20, Priority: &highPriority},
		{Id: 10, Priority: &lowPriority},
	})

	require.NotNil(t, got)
	require.Equal(t, 20, got.Id)
}

func TestVideoMaterialChannelKeyUsesFirstEnabledKey(t *testing.T) {
	channel := &model.Channel{
		Key: "disabled-key\nenabled-key",
		ChannelInfo: model.ChannelInfo{
			IsMultiKey: true,
			MultiKeyStatusList: map[int]int{
				0: common.ChannelStatusManuallyDisabled,
			},
		},
	}

	key, err := videoMaterialChannelKey(channel)
	require.NoError(t, err)
	require.Equal(t, "enabled-key", key)
}

func TestVideoMaterialLogPathValueMasksAvatarSessionToken(t *testing.T) {
	got := videoMaterialLogPathValue("/api/v1/avatars/sessions/byted-secret-token/status")
	require.Equal(t, "/api/v1/avatars/sessions/<byted_token>/status", got)
}

func TestTruncateVideoMaterialLogValueKeepsBothEnds(t *testing.T) {
	got := truncateVideoMaterialLogValue("abcdefghijklmnopqrstuvwxyz", 20)
	require.Equal(t, "a...<truncated>...z", got)
}

func captureVideoMaterialTestLogs(t *testing.T) *bytes.Buffer {
	t.Helper()

	logBuffer := &bytes.Buffer{}
	common.LogWriterMu.Lock()
	originalWriter := gin.DefaultWriter
	originalErrorWriter := gin.DefaultErrorWriter
	gin.DefaultWriter = logBuffer
	gin.DefaultErrorWriter = logBuffer
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter = originalWriter
		gin.DefaultErrorWriter = originalErrorWriter
		common.LogWriterMu.Unlock()
	})
	return logBuffer
}

func lastVideoMaterialLogLine(t *testing.T, output, event string) string {
	t.Helper()
	marker := event + " "
	markerIndex := strings.LastIndex(output, marker)
	require.NotEqual(t, -1, markerIndex)
	line := output[markerIndex:]
	if end := strings.IndexByte(line, '\n'); end >= 0 {
		line = line[:end]
	}
	return line
}

func setupVideoMaterialProxyTest(t *testing.T, handler http.Handler) {
	t.Helper()
	setupVideoAssetServiceTestDB(t)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	priority := int64(1)
	setting, err := common.Marshal(dto.ChannelSettings{AssetBaseURL: server.URL})
	require.NoError(t, err)
	insertVideoAssetServiceChannel(t, model.Channel{
		Id:       1901,
		Type:     constant.ChannelTypeTurboVideo,
		Key:      "upstream-key",
		Status:   common.ChannelStatusEnabled,
		Name:     "turbo-material",
		Group:    "default",
		Models:   "seedance-video",
		Setting:  common.GetPointer(string(setting)),
		Priority: &priority,
	}, "default", "seedance-video", priority, 0)
}

func newVideoMaterialProxyTestContext(method string, requestPath string, body string, tokenID int) *gin.Context {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	ctx.Request = httptest.NewRequest(method, requestPath, reader)
	if body != "" {
		ctx.Request.Header.Set("Content-Type", "application/json")
	}
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenModelLimitEnabled, false)
	ctx.Set("id", 7)
	ctx.Set("token_id", tokenID)
	return ctx
}
