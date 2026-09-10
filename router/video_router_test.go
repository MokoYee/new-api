package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOfficialVideoTaskFetchRouteIsRegistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetVideoRouter(engine)

	for _, route := range engine.Routes() {
		if route.Method == http.MethodGet && route.Path == "/api/v3/contents/generations/tasks/:task_id" {
			assert.Contains(t, route.Handler, "controller.RelayTaskFetch")
			return
		}
	}
	t.Fatal("official video task fetch route is not registered")
}

func TestVideoTaskCallbackRouteAcceptsAnonymousProviderCallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetVideoRouter(engine)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(
		http.MethodPost,
		"/ark/api/v3/contents/generations/tasks/callback",
		strings.NewReader(`{"id":"cgt-callback-route","status":"running"}`),
	)
	request.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Empty(t, recorder.Body.String())
}

func TestVideoVisualValidationCallbackRouteAcceptsAnonymousBrowserRedirect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetVideoRouter(engine)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(
		http.MethodGet,
		"/api/v3/visual-validation/callback?bytedToken=vvs-route-secret&resultCode=10000",
		nil,
	)
	engine.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Empty(t, recorder.Body.String())
}

func TestVolcArkVideoTaskRoutesAreRegistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetVideoRouter(engine)

	wanted := map[string]string{
		http.MethodPost + " /ark/api/v3/contents/generations/tasks":            "controller.RelayTask",
		http.MethodGet + " /ark/api/v3/contents/generations/tasks/:task_id":    "controller.RelayTaskFetch",
		http.MethodDelete + " /ark/api/v3/contents/generations/tasks/:task_id": "controller.DeleteVolcArkVideoTask",
	}
	for _, route := range engine.Routes() {
		key := route.Method + " " + route.Path
		if handler, ok := wanted[key]; ok {
			assert.Contains(t, route.Handler, handler)
			delete(wanted, key)
		}
	}
	assert.Empty(t, wanted)
}

func TestVVDancePrivateAssetRouteIsNotRegistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("FRONTEND_BASE_URL", "https://frontend.example.com")
	previousIsMasterNode := common.IsMasterNode
	common.IsMasterNode = false
	t.Cleanup(func() { common.IsMasterNode = previousIsMasterNode })

	engine := gin.New()
	SetRouter(engine, WebAssets{})
	for _, route := range engine.Routes() {
		require.NotEqual(t, "/api/open/v1/local-assets", route.Path, "VVDance 私有素材公网路由必须保持下线")
	}
}

func TestTurboPrivateMaterialRoutesUseRetiredHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetVideoRouter(engine)

	wanted := map[string]struct{}{
		http.MethodPost + " /api/v1/groups":              {},
		http.MethodGet + " /api/v1/groups":               {},
		http.MethodGet + " /api/v1/groups/:id":           {},
		http.MethodPut + " /api/v1/groups/:id":           {},
		http.MethodDelete + " /api/v1/groups/:id":        {},
		http.MethodPost + " /api/v1/assets":              {},
		http.MethodGet + " /api/v1/assets":               {},
		http.MethodPost + " /api/v1/assets/:id/recreate": {},
		http.MethodGet + " /api/v1/assets/:id":           {},
		http.MethodPut + " /api/v1/assets/:id":           {},
		http.MethodDelete + " /api/v1/assets/:id":        {},
	}
	for _, route := range engine.Routes() {
		key := route.Method + " " + route.Path
		if _, exists := wanted[key]; !exists {
			continue
		}
		assert.Contains(t, route.Handler, "controller.RetiredTurboVideoMaterialEndpoint")
		delete(wanted, key)
	}
	assert.Empty(t, wanted)
}

func TestTurboAuxiliaryRoutesRemainProxied(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetVideoRouter(engine)

	wanted := map[string]string{
		http.MethodGet + " /api/v1/auth/me":                              "controller.ProxyVideoMaterialAuthMe",
		http.MethodPost + " /api/v1/credentials":                         "controller.ProxyVideoMaterialCredentials",
		http.MethodPost + " /api/v1/avatars/sessions":                    "controller.ProxyVideoMaterialAvatarSessions",
		http.MethodGet + " /api/v1/avatars/sessions/:byted_token/result": "controller.ProxyVideoMaterialAvatarSessionResult",
		http.MethodGet + " /api/v1/avatars/sessions/:byted_token/status": "controller.ProxyVideoMaterialAvatarSessionStatus",
	}
	for _, route := range engine.Routes() {
		key := route.Method + " " + route.Path
		handler, exists := wanted[key]
		if !exists {
			continue
		}
		assert.Contains(t, route.Handler, handler)
		assert.NotContains(t, route.Handler, "controller.RetiredTurboVideoMaterialEndpoint")
		delete(wanted, key)
	}
	assert.Empty(t, wanted)
}

func TestUnifiedMaterialAndSharedVideoRoutesRemainRegistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetVideoRouter(engine)

	wanted := map[string]string{
		http.MethodPost + " /api/v3":                                    "controller.ProxyVideoMaterialVolcArk",
		http.MethodPost + " /api/v3/":                                   "controller.ProxyVideoMaterialVolcArk",
		http.MethodPost + " /api/v3/contents/generations/tasks":         "controller.RelayTask",
		http.MethodGet + " /api/v3/contents/generations/tasks/:task_id": "controller.RelayTaskFetch",
		http.MethodGet + " /v1/video/generations/:task_id":              "controller.RelayTaskFetch",
	}
	for _, route := range engine.Routes() {
		key := route.Method + " " + route.Path
		handler, exists := wanted[key]
		if !exists {
			continue
		}
		assert.Contains(t, route.Handler, handler)
		delete(wanted, key)
	}
	assert.Empty(t, wanted)
	for _, route := range engine.Routes() {
		if route.Path == "/v1/video/generations" {
			assert.NotEqual(t, http.MethodPost, route.Method)
		}
	}
}
