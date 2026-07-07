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
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v1/assets?model=seedance-video&page=1", strings.NewReader(`{"model":"seedance-video","group_id":"group-1","url":"https://example.com/input.png"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	ctx.Set("token_model_limit_enabled", false)

	resp, proxyErr := ProxyVideoMaterial(ctx, "/api/v1/assets")
	require.Nil(t, proxyErr)
	require.NotNil(t, resp)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	require.Equal(t, "application/json; charset=utf-8", resp.ContentType)
	require.JSONEq(t, `{"id":"asset-1","status":"processing"}`, string(resp.Body))
	require.Equal(t, "/api/v1/assets", upstreamPath)
	require.Equal(t, "page=1", upstreamQuery)
	require.Equal(t, "Bearer upstream-key", upstreamAuthorization)
	require.JSONEq(t, `{"group_id":"group-1","url":"https://example.com/input.png"}`, upstreamBody)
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
