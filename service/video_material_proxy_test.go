package service

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestProxyVideoMaterialUsesTurboVideoChannelKeyAndStripsModel(t *testing.T) {
	setupVideoAssetServiceTestDB(t)

	var upstreamPath string
	var upstreamQuery string
	var upstreamAuthorization string
	var upstreamBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamPath = r.URL.Path
		upstreamQuery = r.URL.RawQuery
		upstreamAuthorization = r.Header.Get("Authorization")
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		upstreamBody = string(body)

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"asset-1","status":"processing"}`))
	}))
	defer server.Close()

	priority := int64(1)
	setting, err := common.Marshal(dto.ChannelSettings{AssetBaseURL: server.URL})
	require.NoError(t, err)
	insertVideoAssetServiceChannel(t, model.Channel{
		Id:       1001,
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
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v1/assets?model=seedance-video", strings.NewReader(`{"model":"seedance-video","url":"https://example.com/input.png"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	ctx.Set("token_id", 7)
	ctx.Set("token_model_limit_enabled", false)

	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets")
	require.Nil(t, proxyErr)
	require.NotNil(t, resp)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	require.Equal(t, "application/json; charset=utf-8", resp.ContentType)
	require.JSONEq(t, `{"id":"asset-1","status":"processing"}`, string(resp.Body))
	require.Equal(t, "/api/v1/assets", upstreamPath)
	require.Empty(t, upstreamQuery)
	require.Equal(t, "Bearer upstream-key", upstreamAuthorization)
	require.JSONEq(t, `{"url":"https://example.com/input.png","name":"bot-7-reference"}`, upstreamBody)
}

func TestProxyVideoMaterialNamespacesCreateNames(t *testing.T) {
	var groupBody string
	var assetBody string
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/groups":
			groupBody = string(body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"grp-1","name":"bot-42-group","description":"demo"}`))
		case "/api/v1/assets":
			assetBody = string(body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"asset-1","status":"Processing","group_id":""}`))
		default:
			http.NotFound(w, r)
		}
	}))

	groupCtx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/groups", `{ "description": "demo" }`, 42)
	groupResp, proxyErr := ProxyVideoMaterial(groupCtx, "/api/v1/groups")
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusCreated, groupResp.StatusCode)
	require.JSONEq(t, `{"id":"grp-1","name":"group","description":"demo"}`, string(groupResp.Body))
	require.JSONEq(t, `{"name":"bot-42-group","description":"demo"}`, groupBody)

	assetCtx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/assets", `{"url":"https://example.com/reference.mp4","asset_type":"Video","name":"trailer"}`, 42)
	assetResp, proxyErr := ProxyVideoMaterial(assetCtx, "/api/v1/assets")
	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusCreated, assetResp.StatusCode)
	require.JSONEq(t, `{"id":"asset-1","status":"Processing","group_id":""}`, string(assetResp.Body))
	require.JSONEq(t, `{"url":"https://example.com/reference.mp4","asset_type":"Video","name":"bot-42-trailer"}`, assetBody)
}

func TestProxyVideoMaterialFiltersListsByTokenPrefix(t *testing.T) {
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/groups":
			_, _ = w.Write([]byte(`{
				"items":[
					{"group_id":"grp-own","name":"bot-42-campaign","description":"own"},
					{"group_id":"grp-other","name":"bot-7-secret","description":"other"},
					{"group_id":"grp-legacy","name":"legacy","description":"legacy"},
					{"group_id":"grp-nested","name":"bot-42-bot-7-visible","description":"nested"}
				]
			}`))
		case "/api/v1/assets":
			_, _ = w.Write([]byte(`{
				"items":[
					{"asset_id":"asset-own","data":{"id":"asset-own","name":"bot-42-reference","asset_type":"Video","status":"Active","error":null}},
					{"asset_id":"asset-other","data":{"id":"asset-other","name":"bot-7-private","asset_type":"Image","status":"Active","error":null}},
					{"asset_id":"asset-similar","data":{"id":"asset-similar","name":"bot-420-private","asset_type":"Image","status":"Active","error":null}},
					{"asset_id":"asset-legacy","data":{"id":"asset-legacy","name":"reference","asset_type":"Audio","status":"Active","error":null}}
				],
				"total":4,"page":1,"size":20
			}`))
		default:
			http.NotFound(w, r)
		}
	}))

	groupCtx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/groups", "", 42)
	groupResp, proxyErr := ProxyVideoMaterial(groupCtx, "/api/v1/groups")
	require.Nil(t, proxyErr)
	require.JSONEq(t, `{
		"items":[
			{"group_id":"grp-own","name":"campaign","description":"own"},
			{"group_id":"grp-nested","name":"bot-7-visible","description":"nested"}
		]
	}`, string(groupResp.Body))

	assetCtx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/assets?page=1&size=20", "", 42)
	assetResp, proxyErr := ProxyVideoMaterial(assetCtx, "/api/v1/assets")
	require.Nil(t, proxyErr)
	require.JSONEq(t, `{
		"items":[
			{"asset_id":"asset-own","data":{"id":"asset-own","name":"reference","asset_type":"Video","status":"Active","error":null}}
		],
		"total":1,"page":1,"size":20
	}`, string(assetResp.Body))
}

func TestProxyVideoMaterialDetailHidesForeignAndLegacyResources(t *testing.T) {
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/assets/own":
			_, _ = w.Write([]byte(`{"id":"own","name":"bot-42-reference","asset_type":"Video","status":"Active"}`))
		case "/api/v1/assets/foreign":
			_, _ = w.Write([]byte(`{"id":"foreign","name":"bot-7-secret","asset_type":"Image","status":"Active"}`))
		case "/api/v1/assets/legacy":
			_, _ = w.Write([]byte(`{"id":"legacy","name":"reference","asset_type":"Audio","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))

	ownCtx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/assets/own", "", 42)
	ownResp, proxyErr := ProxyVideoMaterial(ownCtx, "/api/v1/assets/own")
	require.Nil(t, proxyErr)
	require.JSONEq(t, `{"id":"own","name":"reference","asset_type":"Video","status":"Active"}`, string(ownResp.Body))

	for _, id := range []string{"foreign", "legacy", "missing"} {
		ctx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/assets/"+id, "", 42)
		resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets/"+id)
		require.Nil(t, resp)
		require.NotNil(t, proxyErr)
		require.Equal(t, http.StatusNotFound, proxyErr.StatusCode)
	}
}

func TestProxyVideoMaterialChecksOwnershipBeforeMutations(t *testing.T) {
	var groupUpdateBody string
	deleteRequests := 0
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/groups/own":
			_, _ = w.Write([]byte(`{"id":"own","name":"bot-42-old","description":"demo"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/groups/own":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			groupUpdateBody = string(body)
			_, _ = w.Write([]byte(`{"id":"own","name":"bot-42-renamed","description":"updated"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/foreign":
			_, _ = w.Write([]byte(`{"id":"foreign","name":"bot-7-secret","status":"Active"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/assets/foreign":
			deleteRequests++
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))

	updateCtx := newVideoMaterialProxyTestContext(http.MethodPut, "/api/v1/groups/own", `{"name":"renamed","description":"updated"}`, 42)
	updateResp, proxyErr := ProxyVideoMaterial(updateCtx, "/api/v1/groups/own")
	require.Nil(t, proxyErr)
	require.JSONEq(t, `{"id":"own","name":"renamed","description":"updated"}`, string(updateResp.Body))
	require.JSONEq(t, `{"name":"bot-42-renamed","description":"updated"}`, groupUpdateBody)

	deleteCtx := newVideoMaterialProxyTestContext(http.MethodDelete, "/api/v1/assets/foreign", "", 42)
	deleteResp, proxyErr := ProxyVideoMaterial(deleteCtx, "/api/v1/assets/foreign")
	require.Nil(t, deleteResp)
	require.NotNil(t, proxyErr)
	require.Equal(t, http.StatusNotFound, proxyErr.StatusCode)
	require.Zero(t, deleteRequests)
}

func TestProxyVideoMaterialRejectsAssetCreateWithForeignGroup(t *testing.T) {
	assetCreateRequests := 0
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/groups/foreign":
			_, _ = w.Write([]byte(`{"id":"foreign","name":"bot-7-secret"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			assetCreateRequests++
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"asset-1","status":"Processing"}`))
		default:
			http.NotFound(w, r)
		}
	}))

	ctx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/assets", `{"group_id":"foreign","url":"https://example.com/reference.png"}`, 42)
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets")
	require.Nil(t, resp)
	require.NotNil(t, proxyErr)
	require.Equal(t, http.StatusNotFound, proxyErr.StatusCode)
	require.Zero(t, assetCreateRequests)
}

func TestProxyVideoMaterialRecreatePreservesOwnershipPrefix(t *testing.T) {
	var recreatedNameBody string
	requests := make([]string, 0, 3)
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/old":
			_, _ = w.Write([]byte(`{"id":"old","name":"bot-42-reference","status":"expired"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets/old/recreate":
			_, _ = w.Write([]byte(`{"old_asset_id":"old","id":"new","status":"Processing","group_id":""}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/assets/new":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			recreatedNameBody = string(body)
			_, _ = w.Write([]byte(`{"id":"new","name":"bot-42-reference","status":"Processing"}`))
		default:
			http.NotFound(w, r)
		}
	}))

	ctx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/assets/old/recreate", "{}", 42)
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets/old/recreate")
	require.Nil(t, proxyErr)
	require.JSONEq(t, `{"old_asset_id":"old","id":"new","status":"Processing","group_id":""}`, string(resp.Body))
	require.JSONEq(t, `{"name":"bot-42-reference"}`, recreatedNameBody)
	require.Equal(t, []string{
		"GET /api/v1/assets/old",
		"POST /api/v1/assets/old/recreate",
		"PUT /api/v1/assets/new",
	}, requests)
}

func TestProxyVideoMaterialRecreateReturnsNewIDWhenNameRepairFails(t *testing.T) {
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/old":
			_, _ = w.Write([]byte(`{"id":"old","name":"bot-42-reference","status":"expired"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets/old/recreate":
			_, _ = w.Write([]byte(`{"old_asset_id":"old","id":"new","status":"Processing"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/assets/new":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"temporary failure"}`))
		default:
			http.NotFound(w, r)
		}
	}))

	ctx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/assets/old/recreate", "{}", 42)
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets/old/recreate")
	require.Nil(t, proxyErr)
	require.JSONEq(t, `{"old_asset_id":"old","id":"new","status":"Processing"}`, string(resp.Body))
}

func TestProxyVideoMaterialRecreateRejectsMissingNewID(t *testing.T) {
	nameRepairRequests := 0
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/old":
			_, _ = w.Write([]byte(`{"id":"old","name":"bot-42-reference","status":"expired"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets/old/recreate":
			_, _ = w.Write([]byte(`{"old_asset_id":"old","status":"Processing"}`))
		case r.Method == http.MethodPut:
			nameRepairRequests++
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))

	ctx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/assets/old/recreate", "{}", 42)
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets/old/recreate")
	require.Nil(t, resp)
	require.NotNil(t, proxyErr)
	require.Equal(t, http.StatusBadGateway, proxyErr.StatusCode)
	require.Zero(t, nameRepairRequests)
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

	authCtx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/auth/me", "", 42)
	authResp, proxyErr := ProxyVideoMaterial(authCtx, "/api/v1/auth/me")
	require.Nil(t, proxyErr)
	require.JSONEq(t, `{"username":"shared-upstream-user"}`, string(authResp.Body))

	credentialCtx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/credentials", `{"name":"client-credential"}`, 42)
	credentialResp, proxyErr := ProxyVideoMaterial(credentialCtx, "/api/v1/credentials")
	require.Nil(t, proxyErr)
	require.JSONEq(t, `{"access_key":"ak-test"}`, string(credentialResp.Body))
	require.JSONEq(t, `{"name":"client-credential"}`, credentialBody)
}

func TestProxySignedVideoMaterialPreservesSignatureHeaders(t *testing.T) {
	setupVideoAssetServiceTestDB(t)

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
	ctx.Set("token_id", tokenID)
	return ctx
}
