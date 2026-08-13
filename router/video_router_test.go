package router

import (
	"net/http"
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
