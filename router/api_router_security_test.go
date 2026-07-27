package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func newSecurityTestAPIRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("user-groups-route-test"))))
	SetApiRouter(engine)
	return engine
}

func TestLegacyUserGroupsRouteRejectsAnonymousRequests(t *testing.T) {
	engine := newSecurityTestAPIRouter()

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/user/groups", nil)
	engine.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusUnauthorized, recorder.Code)
}

func TestAnonymousPerfMetricsResponseDisablesSharedCaching(t *testing.T) {
	engine := newSecurityTestAPIRouter()

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/perf-metrics?model=test-model", nil)
	engine.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")
}

func TestIntradayUsageRoutesRejectAnonymousRequests(t *testing.T) {
	engine := newSecurityTestAPIRouter()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/usage-stats/intraday/user", nil)
	engine.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusUnauthorized, recorder.Code)
}

func TestVideoMaterialLogRoutesRejectAnonymousRequests(t *testing.T) {
	engine := newSecurityTestAPIRouter()
	for _, target := range []string{
		"/api/video-material-log/",
		"/api/video-material-log/request-id",
	} {
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, target, nil))
		require.Equal(t, http.StatusUnauthorized, recorder.Code, target)
	}
}

func TestIntradayUsageRouteMatchesAnalyticsScopePermission(t *testing.T) {
	originalDB := model.DB
	originalLogDB := model.LOG_DB
	originalMainType := common.MainDatabaseType()
	originalLogType := common.LogDatabaseType()
	originalRedisEnabled := common.RedisEnabled
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled = false
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UsageIntradayUserStats{}, &model.UsageIntradayUserState{}))
	user := model.User{Id: 901, Username: "intraday-scope-user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default"}
	user.SetSetting(dto.UserSetting{})
	require.NoError(t, db.Create(&user).Error)
	t.Cleanup(func() {
		model.DB = originalDB
		model.LOG_DB = originalLogDB
		common.SetDatabaseTypes(originalMainType, originalLogType)
		common.RedisEnabled = originalRedisEnabled
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("intraday-route-scope-test"))))
	engine.GET("/__test_login", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set("username", user.Username)
		session.Set("role", user.Role)
		session.Set("id", user.Id)
		session.Set("status", user.Status)
		session.Set("group", user.Group)
		require.NoError(t, session.Save())
		c.Status(http.StatusNoContent)
	})
	SetApiRouter(engine)

	loginRecorder := httptest.NewRecorder()
	engine.ServeHTTP(loginRecorder, httptest.NewRequest(http.MethodGet, "/__test_login", nil))
	require.NotEmpty(t, loginRecorder.Result().Cookies())
	perform := func(path string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("New-Api-User", "901")
		for _, authCookie := range loginRecorder.Result().Cookies() {
			request.AddCookie(authCookie)
		}
		engine.ServeHTTP(recorder, request)
		return recorder
	}

	globalRecorder := perform("/api/usage-stats/intraday/user")
	require.Equal(t, http.StatusOK, globalRecorder.Code)
	require.Contains(t, globalRecorder.Body.String(), `"success":false`)
	selfRecorder := perform("/api/usage-stats/self/intraday/user")
	require.Equal(t, http.StatusNotFound, selfRecorder.Code)

	require.NoError(t, model.UpdateUserSetting(user.Id, dto.UserSetting{AnalyticsScope: "all"}))
	globalRecorder = perform("/api/usage-stats/intraday/user")
	require.Equal(t, http.StatusOK, globalRecorder.Code)
	require.Contains(t, globalRecorder.Body.String(), `"success":true`)
}
