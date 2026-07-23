package service

import (
	"bytes"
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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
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
		_, _ = w.Write([]byte(`{"id":"asset-1","asset_url":"asset://asset-1","status":"processing"}`))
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
	publicAssetID := gjson.GetBytes(resp.Body, "id").String()
	require.Regexp(t, `^asset-[0-9]{23}-[a-z0-9]{5}$`, publicAssetID)
	require.NotEqual(t, "asset-1", publicAssetID)
	require.Equal(t, "asset://"+publicAssetID, gjson.GetBytes(resp.Body, "asset_url").String())
	require.Equal(t, "processing", gjson.GetBytes(resp.Body, "status").String())
	require.Equal(t, "/api/v1/assets", upstreamPath)
	require.Empty(t, upstreamQuery)
	require.Equal(t, "Bearer upstream-key", upstreamAuthorization)
	require.JSONEq(t, `{"url":"https://example.com/input.png","name":"bot-7-reference"}`, upstreamBody)
	stored, found, err := model.GetTurboVideoAssetByTokenAndPublicID(7, publicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, 1001, stored.ChannelID)
	require.Equal(t, "asset-1", stored.UpstreamAssetID)
	require.Equal(t, "asset://asset-1", stored.UpstreamAssetURL)
	require.Equal(t, "https://example.com/input.png", stored.SourceURL)
	require.Equal(t, "pending", stored.Status)
}

func TestProxyVideoMaterialFailedCreateDoesNotLeaveActiveMapping(t *testing.T) {
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"material service unavailable"}`))
	}))

	ctx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/assets", `{"url":"https://example.com/reference.png"}`, 42)
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets")

	require.Nil(t, proxyErr)
	require.NotNil(t, resp)
	require.Equal(t, http.StatusInternalServerError, resp.StatusCode)
	var activeMappings int64
	require.NoError(t, model.DB.Model(&model.VideoAsset{}).
		Where("token_id = ? and provider = ? and deleted_at = ?", 42, model.VideoAssetProviderTurboVideo, 0).
		Count(&activeMappings).Error)
	require.Zero(t, activeMappings)
}

func TestProxyVideoMaterialRebuildsMissingGroupForLegacyAssetCreate(t *testing.T) {
	requests := make([]string, 0, 5)
	assetBodies := make([]string, 0, 2)
	var groupBody string
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/groups/removed-group":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assetBodies = append(assetBodies, string(body))
			if len(assetBodies) == 1 {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"material resource not found"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"upstream-asset-new","asset_url":"asset://upstream-asset-new","group_id":"replacement-group","status":"Active","name":"bot-42-reference"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/groups":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			groupBody = string(body)
			_, _ = w.Write([]byte(`{"id":"replacement-group"}`))
		default:
			http.NotFound(w, r)
		}
	}))

	ctx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/assets", `{"group_id":"removed-group","url":"https://example.com/reference.png"}`, 42)
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets")

	require.Nil(t, proxyErr)
	require.NotNil(t, resp)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	publicAssetID := gjson.GetBytes(resp.Body, "id").String()
	require.Regexp(t, `^asset-[0-9]{23}-[a-z0-9]{5}$`, publicAssetID)
	assert.Equal(t, "replacement-group", gjson.GetBytes(resp.Body, "group_id").String())
	require.Equal(t, []string{
		"GET /api/v1/groups/removed-group",
		"POST /api/v1/assets",
		"POST /api/v1/groups",
		"POST /api/v1/assets",
	}, requests)
	require.Len(t, assetBodies, 2)
	require.JSONEq(t, `{"group_id":"removed-group","url":"https://example.com/reference.png","name":"bot-42-reference"}`, assetBodies[0])
	require.JSONEq(t, `{"group_id":"replacement-group","url":"https://example.com/reference.png","name":"bot-42-reference"}`, assetBodies[1])
	assert.Regexp(t, `^\{"name":"bot-42-group-[a-zA-Z0-9]{12}","description":""\}$`, groupBody)
	stored, found, err := model.GetTurboVideoAssetByTokenAndPublicID(42, publicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "upstream-asset-new", stored.UpstreamAssetID)
}

func TestProxyVideoMaterialCreatesHiddenGroupWhenLegacyRequestOmitsGroup(t *testing.T) {
	assetCalls := 0
	groupCalls := 0
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			assetCalls++
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			if assetCalls == 1 {
				require.NotContains(t, string(body), "group_id")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"group_id and url are required"}`))
				return
			}
			require.Contains(t, string(body), `"group_id":"replacement-group"`)
			_, _ = w.Write([]byte(`{"id":"upstream-asset-new","asset_url":"asset://upstream-asset-new","group_id":"replacement-group","status":"Active"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/groups":
			groupCalls++
			_, _ = w.Write([]byte(`{"id":"replacement-group"}`))
		default:
			http.NotFound(w, r)
		}
	}))

	ctx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/assets", `{"url":"https://example.com/reference.png"}`, 42)
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets")

	require.Nil(t, proxyErr)
	require.NotNil(t, resp)
	require.Equal(t, 2, assetCalls)
	require.Equal(t, 1, groupCalls)
	assert.False(t, gjson.GetBytes(resp.Body, "group_id").Exists())
	publicAssetID := gjson.GetBytes(resp.Body, "id").String()
	stored, found, err := model.GetTurboVideoAssetByTokenAndPublicID(42, publicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "upstream-asset-new", stored.UpstreamAssetID)
}

func TestProxyVideoMaterialLogsJSONRequestAndClientResponse(t *testing.T) {
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"InvalidParameter.DownloadFailed"}`))
	}))

	logBuffer := captureVideoMaterialTestLogs(t)

	requestBody := `{"model":"seedance-video","asset_type":"Image","url":"https://example.com/reference.png?signature=customer-value"}`
	ctx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/assets?model=seedance-video", requestBody, 42)
	ctx.Set(common.RequestIdKey, "req-material-log")
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets")

	require.Nil(t, proxyErr)
	require.NotNil(t, resp)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	logOutput := logBuffer.String()
	contextLine := lastVideoMaterialLogLine(t, logOutput, "video_material_proxy_context")
	requestLine := lastVideoMaterialLogLine(t, logOutput, "video_material_proxy_request")
	responseLine := lastVideoMaterialLogLine(t, logOutput, "video_material_proxy_response")
	assert.Contains(t, contextLine, `mode="material"`)
	assert.Contains(t, contextLine, `request_id="req-material-log"`)
	assert.Contains(t, contextLine, `uri="/api/v1/assets?model=seedance-video"`)
	assert.Contains(t, requestLine, "body="+requestBody)
	assert.Contains(t, responseLine, `body={"error":"InvalidParameter.DownloadFailed"}`)
	assert.Contains(t, responseLine, `upstream_body={"error":"InvalidParameter.DownloadFailed"}`)
	assert.NotContains(t, requestLine, `\"model\"`)
	assert.NotContains(t, logOutput, "upstream-key")
}

func TestProxyVideoMaterialLogsPutJSONRequest(t *testing.T) {
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			_, _ = w.Write([]byte(`{"group_id":"own","name":"bot-42-group"}`))
		case http.MethodPut:
			_, _ = w.Write([]byte(`{"group_id":"own","name":"bot-42-renamed"}`))
		default:
			http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
		}
	}))

	logBuffer := captureVideoMaterialTestLogs(t)
	requestBody := `{"name":"renamed"}`
	ctx := newVideoMaterialProxyTestContext(http.MethodPut, "/api/v1/groups/own?model=seedance-video", requestBody, 42)
	ctx.Set(common.RequestIdKey, "req-material-put-log")
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/groups/own")

	require.Nil(t, proxyErr)
	require.NotNil(t, resp)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	logOutput := logBuffer.String()
	contextLine := lastVideoMaterialLogLine(t, logOutput, "video_material_proxy_context")
	requestLine := lastVideoMaterialLogLine(t, logOutput, "video_material_proxy_request")
	responseLine := lastVideoMaterialLogLine(t, logOutput, "video_material_proxy_response")
	assert.Contains(t, contextLine, `method="PUT"`)
	assert.Contains(t, contextLine, `uri="/api/v1/groups/own?model=seedance-video"`)
	assert.Contains(t, requestLine, "body="+requestBody)
	assert.Contains(t, responseLine, `body={"group_id":"own","name":"renamed"}`)
}

func TestProxyVideoMaterialLogsDeleteJSONRequest(t *testing.T) {
	var upstreamDeleteBody string
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			_, _ = w.Write([]byte(`{"id":"own","name":"bot-42-reference"}`))
		case http.MethodDelete:
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			upstreamDeleteBody = string(body)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
		}
	}))

	logBuffer := captureVideoMaterialTestLogs(t)
	requestBody := `{"reason":"customer_cleanup"}`
	ctx := newVideoMaterialProxyTestContext(http.MethodDelete, "/api/v1/assets/own?model=seedance-video", requestBody, 42)
	ctx.Set(common.RequestIdKey, "req-material-delete-log")
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets/own")

	require.Nil(t, proxyErr)
	require.NotNil(t, resp)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Empty(t, upstreamDeleteBody, "日志读取不能改变该方法原有的上游请求体")
	logOutput := logBuffer.String()
	contextLine := lastVideoMaterialLogLine(t, logOutput, "video_material_proxy_context")
	requestLine := lastVideoMaterialLogLine(t, logOutput, "video_material_proxy_request")
	responseLine := lastVideoMaterialLogLine(t, logOutput, "video_material_proxy_response")
	assert.Contains(t, contextLine, `method="DELETE"`)
	assert.Contains(t, contextLine, `uri="/api/v1/assets/own?model=seedance-video"`)
	assert.Contains(t, requestLine, "body="+requestBody)
	assert.Contains(t, responseLine, "body={}")
}

func TestProxyVideoMaterialLogsGetURIAndResponseWithoutRequestBody(t *testing.T) {
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/api/v1/groups/group-own", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"group_id":"group-own","name":"bot-42-campaign"}`))
	}))

	logBuffer := captureVideoMaterialTestLogs(t)
	ctx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/groups/group-own", "", 42)
	ctx.Set(common.RequestIdKey, "req-material-get-log")
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/groups/group-own")

	require.Nil(t, proxyErr)
	require.NotNil(t, resp)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	logOutput := logBuffer.String()
	contextLine := lastVideoMaterialLogLine(t, logOutput, "video_material_proxy_context")
	requestLine := lastVideoMaterialLogLine(t, logOutput, "video_material_proxy_request")
	responseLine := lastVideoMaterialLogLine(t, logOutput, "video_material_proxy_response")
	assert.Contains(t, contextLine, `method="GET"`)
	assert.Contains(t, contextLine, `uri="/api/v1/groups/group-own"`)
	assert.Contains(t, requestLine, "body=<empty>")
	assert.Contains(t, responseLine, `body={"group_id":"group-own","name":"campaign"}`)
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
	publicAssetID := gjson.GetBytes(assetResp.Body, "id").String()
	require.Regexp(t, `^asset-[0-9]{23}-[a-z0-9]{5}$`, publicAssetID)
	require.NotEqual(t, "asset-1", publicAssetID)
	require.Equal(t, "Processing", gjson.GetBytes(assetResp.Body, "status").String())
	require.Equal(t, "", gjson.GetBytes(assetResp.Body, "group_id").String())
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
					{"asset_id":"asset-own","data":{"id":"asset-own","asset_url":"asset://asset-own","name":"bot-42-reference","asset_type":"Video","status":"Active","error":null}},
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
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-public-own",
		UserID:           7,
		TokenID:          42,
		Model:            "seedance-video",
		ChannelID:        1901,
		Provider:         model.VideoAssetProviderTurboVideo,
		AssetType:        "Video",
		Status:           "pending",
		DisplayName:      "reference",
		SourceURL:        "https://example.com/reference.mp4",
		UpstreamAssetID:  "asset-own",
		UpstreamAssetURL: "asset://asset-own",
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
			{"asset_id":"asset-public-own","data":{"id":"asset-public-own","asset_url":"asset://asset-public-own","name":"reference","asset_type":"Video","status":"Active","error":null}}
		],
		"total":1,"page":1,"size":20
	}`, string(assetResp.Body))
	stored, found, err := model.GetTurboVideoAssetByTokenAndPublicID(42, "asset-public-own")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "completed", stored.Status)
}

func TestProxyVideoMaterialMappedListUsesLocalNameWhenUpstreamNameIsMissing(t *testing.T) {
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"items":[
				{"asset_id":"mapped-upstream","data":{"id":"mapped-upstream","asset_url":"asset://mapped-upstream","status":"Active"}},
				{"asset_id":"legacy-upstream","data":{"id":"legacy-upstream","name":"bot-42-legacy","status":"Active"}}
			],
			"total":2
		}`))
	}))
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-public",
		UserID:           7,
		TokenID:          42,
		ChannelID:        1901,
		Provider:         model.VideoAssetProviderTurboVideo,
		Status:           "pending",
		DisplayName:      "local-reference",
		UpstreamAssetID:  "mapped-upstream",
		UpstreamAssetURL: "asset://mapped-upstream",
	}))

	ctx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/assets", "", 42)
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets")

	require.Nil(t, proxyErr)
	require.JSONEq(t, `{
		"items":[
			{"asset_id":"asset-public","data":{"id":"asset-public","asset_url":"asset://asset-public","name":"local-reference","status":"Active"}},
			{"asset_id":"legacy-upstream","data":{"id":"legacy-upstream","name":"legacy","status":"Active"}}
		],
		"total":2
	}`, string(resp.Body))
}

func TestProxyVideoMaterialLegacyRoutesHideUnifiedTurboResources(t *testing.T) {
	listCalls := 0
	resourceCalls := 0
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/groups":
			listCalls++
			_, _ = w.Write([]byte(`{"items":[{"group_id":"unified-group-upstream","name":"bot-42-collision"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets":
			listCalls++
			_, _ = w.Write([]byte(`{"items":[{"asset_id":"unified-asset-upstream","data":{"id":"unified-asset-upstream","name":"bot-42-collision","status":"Active"}}],"total":1}`))
		default:
			resourceCalls++
			_, _ = w.Write([]byte(`{"id":"should-not-be-visible","name":"bot-42-collision"}`))
		}
	}))
	group := &model.VideoAssetGroup{
		PublicGroupID:   "group-public",
		UserID:          7,
		TokenID:         7,
		ChannelID:       1901,
		Provider:        model.VideoAssetProviderTurboVideo,
		UpstreamGroupID: "unified-group-upstream",
		Name:            "bot-42-collision",
		Status:          model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-public",
		UserID:           7,
		TokenID:          7,
		GroupID:          group.ID,
		ChannelID:        1901,
		Provider:         model.VideoAssetProviderTurboVideo,
		Status:           "completed",
		DisplayName:      "bot-42-collision",
		UpstreamAssetID:  "unified-asset-upstream",
		UpstreamAssetURL: "asset://unified-asset-upstream",
	}))

	groupListCtx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/groups", "", 42)
	groupListResp, proxyErr := ProxyVideoMaterial(groupListCtx, "/api/v1/groups")
	require.Nil(t, proxyErr)
	require.JSONEq(t, `{"items":[]}`, string(groupListResp.Body))

	assetListCtx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/assets", "", 42)
	assetListResp, proxyErr := ProxyVideoMaterial(assetListCtx, "/api/v1/assets")
	require.Nil(t, proxyErr)
	require.JSONEq(t, `{"items":[],"total":0}`, string(assetListResp.Body))

	requests := []struct {
		method string
		path   string
		body   string
	}{
		{method: http.MethodGet, path: "/api/v1/groups/unified-group-upstream"},
		{method: http.MethodPut, path: "/api/v1/groups/unified-group-upstream", body: `{"name":"renamed"}`},
		{method: http.MethodDelete, path: "/api/v1/groups/unified-group-upstream"},
		{method: http.MethodGet, path: "/api/v1/assets/unified-asset-upstream"},
		{method: http.MethodPut, path: "/api/v1/assets/unified-asset-upstream", body: `{"name":"renamed"}`},
		{method: http.MethodDelete, path: "/api/v1/assets/unified-asset-upstream"},
		{method: http.MethodPost, path: "/api/v1/assets", body: `{"group_id":"unified-group-upstream","url":"https://example.com/reference.png"}`},
	}
	for _, request := range requests {
		ctx := newVideoMaterialProxyTestContext(request.method, request.path, request.body, 42)
		resp, requestErr := ProxyVideoMaterial(ctx, request.path)
		require.Nil(t, resp)
		require.NotNil(t, requestErr)
		assert.Equal(t, http.StatusNotFound, requestErr.StatusCode)
	}
	assert.Equal(t, 2, listCalls)
	assert.Zero(t, resourceCalls)
}

func TestProxyVideoMaterialMappedDeleteTreatsUpstreamNotFoundAsSuccess(t *testing.T) {
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodDelete, r.Method)
		require.Equal(t, "/api/v1/assets/missing-upstream", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"upstream internal details"}`))
	}))
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-public",
		UserID:           7,
		TokenID:          42,
		ChannelID:        1901,
		Provider:         model.VideoAssetProviderTurboVideo,
		Status:           "completed",
		DisplayName:      "reference",
		UpstreamAssetID:  "missing-upstream",
		UpstreamAssetURL: "asset://missing-upstream",
	}))

	ctx := newVideoMaterialProxyTestContext(http.MethodDelete, "/api/v1/assets/asset-public", "", 42)
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets/asset-public")

	require.Nil(t, proxyErr)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.JSONEq(t, `{}`, string(resp.Body))
	assert.NotContains(t, string(resp.Body), "upstream internal details")
	_, found, err := model.GetTurboVideoAssetByTokenAndPublicID(42, "asset-public")
	require.NoError(t, err)
	assert.False(t, found)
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

func TestProxyVideoMaterialMappedDetailUsesTokenMappingAndHidesUpstreamID(t *testing.T) {
	var requestedPath string
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestedPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/v1/assets/upstream-secret" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"id":"upstream-secret","name":"upstream-renamed","asset_type":"Image","status":"Active"}`))
	}))
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-public",
		UserID:           7,
		TokenID:          42,
		Model:            "seedance-video",
		ChannelID:        1901,
		Provider:         model.VideoAssetProviderTurboVideo,
		AssetType:        "Image",
		Status:           "pending",
		DisplayName:      "reference",
		SourceURL:        "https://example.com/reference.png",
		UpstreamAssetID:  "upstream-secret",
		UpstreamAssetURL: "asset://upstream-secret",
	}))

	ctx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/assets/asset-public", "", 42)
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets/asset-public")

	require.Nil(t, proxyErr)
	require.Equal(t, "/api/v1/assets/upstream-secret", requestedPath)
	require.JSONEq(t, `{"id":"asset-public","name":"reference","asset_type":"Image","status":"Active"}`, string(resp.Body))
	stored, found, err := model.GetTurboVideoAssetByTokenAndPublicID(42, "asset-public")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "completed", stored.Status)

	requestedPath = ""
	otherTokenCtx := newVideoMaterialProxyTestContext(http.MethodGet, "/api/v1/assets/asset-public", "", 7)
	otherTokenResp, otherTokenErr := ProxyVideoMaterial(otherTokenCtx, "/api/v1/assets/asset-public")
	require.Nil(t, otherTokenResp)
	require.NotNil(t, otherTokenErr)
	require.Equal(t, http.StatusNotFound, otherTokenErr.StatusCode)
	require.Equal(t, "/api/v1/assets/asset-public", requestedPath)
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

func TestProxyVideoMaterialMappedRecreateKeepsPublicIDAndUpdatesMapping(t *testing.T) {
	requests := make([]string, 0, 3)
	setupVideoMaterialProxyTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets/upstream-old/recreate":
			_, _ = w.Write([]byte(`{"old_asset_id":"upstream-old","id":"upstream-new","status":"Processing"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/assets/upstream-new":
			_, _ = w.Write([]byte(`{"id":"upstream-new","name":"bot-42-reference","status":"Processing"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID:    "asset-public",
		UserID:           7,
		TokenID:          42,
		Model:            "seedance-video",
		ChannelID:        1901,
		Provider:         model.VideoAssetProviderTurboVideo,
		AssetType:        "Image",
		Status:           "completed",
		DisplayName:      "reference",
		SourceURL:        "https://example.com/reference.png",
		UpstreamAssetID:  "upstream-old",
		UpstreamAssetURL: "asset://upstream-old",
	}))

	ctx := newVideoMaterialProxyTestContext(http.MethodPost, "/api/v1/assets/asset-public/recreate", "{}", 42)
	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets/asset-public/recreate")

	require.Nil(t, proxyErr)
	require.JSONEq(t, `{"old_asset_id":"asset-public","id":"asset-public","status":"Processing"}`, string(resp.Body))
	require.Equal(t, []string{
		"POST /api/v1/assets/upstream-old/recreate",
		"PUT /api/v1/assets/upstream-new",
	}, requests)
	stored, found, err := model.GetTurboVideoAssetByTokenAndPublicID(42, "asset-public")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "upstream-new", stored.UpstreamAssetID)
	require.Equal(t, "asset://upstream-new", stored.UpstreamAssetURL)
	require.Equal(t, "pending", stored.Status)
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
	requestLine := lastVideoMaterialLogLine(t, logOutput, "video_material_proxy_request")
	responseLine := lastVideoMaterialLogLine(t, logOutput, "video_material_proxy_response")
	assert.Contains(t, requestLine, `body={"name":"client-credential"}`)
	assert.Contains(t, responseLine, `body={"access_key":"ak-test"}`)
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
	ctx.Set("token_id", tokenID)
	return ctx
}
