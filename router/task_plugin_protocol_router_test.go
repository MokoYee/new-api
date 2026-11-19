package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestHostProtocolRegistryDrivesProtocolRoutesOnce(t *testing.T) {
	engine := gin.New()
	SetTaskPluginProtocolRouter(engine)

	expected := []string{
		"POST /v2/video_generation",
		"GET /v2/query/video_generation/:task_id",
		"POST /v1/responses",
		"GET /v1/responses/:response_id",
		"POST /v1/images/generations",
		"POST /v1/images/edits",
	}
	actual := make([]string, 0, len(engine.Routes()))
	for _, route := range engine.Routes() {
		actual = append(actual, fmt.Sprintf("%s %s", route.Method, route.Path))
	}
	sort.Strings(expected)
	sort.Strings(actual)
	assert.Equal(t, expected, actual)
}

// 贯穿生产路由的鉴权与渠道分发，确保无渠道时返回具体网关错误。
func TestMiniMaxProtocolRoutePreservesUnavailableChannelError(t *testing.T) {
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMemoryCache := common.MemoryCacheEnabled
	previousRateLimit := setting.ModelRequestRateLimitEnabled
	previousPerformance := common.GetPerformanceMonitorConfig()
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.MemoryCacheEnabled = previousMemoryCache
		setting.ModelRequestRateLimitEnabled = previousRateLimit
		common.SetPerformanceMonitorConfig(previousPerformance)
	})
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	common.MemoryCacheEnabled = false
	setting.ModelRequestRateLimitEnabled = false
	common.SetPerformanceMonitorConfig(common.PerformanceMonitorConfig{Enabled: false})
	user := model.User{Username: "minimax-user", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&model.Token{
		UserId: user.Id, Key: "minimaxgatewaytestkey", Status: common.TokenStatusEnabled,
		ExpiredTime: -1, UnlimitedQuota: true,
	}).Error)
	engine := gin.New()
	engine.Use(middleware.RequestId())
	SetTaskPluginProtocolRouter(engine)
	request := httptest.NewRequest(http.MethodPost, "/v2/video_generation", strings.NewReader(
		`{"model":"MiniMax-H3","content":[{"type":"text","text":"A quiet lake"}],"resolution":"768P","duration":5,"ratio":"16:9"}`))
	request.Header.Set("Authorization", "Bearer minimaxgatewaytestkey")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept-Language", "en")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusServiceUnavailable, recorder.Code, recorder.Body.String())
	response := gjson.ParseBytes(recorder.Body.Bytes())
	assert.Equal(t, "model_not_found", response.Get("error.code").String())
	assert.Contains(t, response.Get("error.message").String(), "No available channel")
	assert.Contains(t, response.Get("error.message").String(), "MiniMax-H3")
	assert.Contains(t, response.Get("error.message").String(), "default")
	assert.Contains(t, response.Get("error.message").String(), recorder.Header().Get(common.RequestIdKey))
	assert.False(t, response.Get("type").Exists())
	assert.NotContains(t, recorder.Body.String(), "minimaxgatewaytestkey")
}
