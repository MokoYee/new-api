package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type agentRouteSecurityFixture struct {
	engine        *gin.Engine
	tokens        map[int]string
	sessionTokens map[int]string
	roleTokens    map[int]string
	commonUser    model.User
	agentA        model.User
	agentB        model.User
	managedA      model.User
	managedB      model.User
}

func newSecurityTestAPIRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetApiRouter(engine)
	return engine
}

func setupAgentRouteSecurityFixture(t *testing.T) agentRouteSecurityFixture {
	t.Helper()
	originalDB := model.DB
	originalLogDB := model.LOG_DB
	originalMainType := common.MainDatabaseType()
	originalLogType := common.LogDatabaseType()
	originalRedisEnabled := common.RedisEnabled
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.Log{}, &model.CasbinRule{}, &model.Option{}))
	model.DB = db
	model.LOG_DB = db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled = false
	// 这些夹具使用 rc51 迁移前的 users.access_token。初始化过渡期配置，
	// 让路由鉴权测试覆盖实际兼容期行为，而不是因测试数据库没有 options
	// 记录被误判为已退休。
	require.NoError(t, model.EnsureLegacyAccessTokenRetireAt(time.Now().Unix()))

	tokens := make(map[int]string)
	createUser := func(username string, role int, agentID int) model.User {
		t.Helper()
		token := "agent-route-token-" + username
		user := model.User{
			Username: username, Password: "password-placeholder", Role: role,
			Status: common.UserStatusEnabled, Group: "default", AgentId: agentID,
			AccessToken: &token, AuthVersion: 1, AffCode: "agent-route-aff-" + username,
		}
		require.NoError(t, db.Create(&user).Error)
		tokens[user.Id] = token
		return user
	}

	commonUser := createUser("common-user", common.RoleCommonUser, 0)
	agentA := createUser("agent-a", common.RoleAgentUser, 0)
	agentB := createUser("agent-b", common.RoleAgentUser, 0)
	admin := createUser("administrator", common.RoleAdminUser, 0)
	root := createUser("root-user", common.RoleRootUser, 0)
	managedA := createUser("managed-a", common.RoleCommonUser, agentA.Id)
	managedB := createUser("managed-b", common.RoleCommonUser, agentB.Id)
	agentSession, err := service.CreateLoginSession(agentA.Id, "password", "127.0.0.1", "agent-route-test")
	require.NoError(t, err)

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

	return agentRouteSecurityFixture{
		engine: newSecurityTestAPIRouter(), tokens: tokens,
		sessionTokens: map[int]string{agentA.Id: agentSession.AccessToken},
		commonUser:    commonUser,
		roleTokens: map[int]string{
			common.RoleCommonUser: tokens[commonUser.Id],
			common.RoleAgentUser:  tokens[agentA.Id],
			common.RoleAdminUser:  tokens[admin.Id],
			common.RoleRootUser:   tokens[root.Id],
		},
		agentA: agentA, agentB: agentB, managedA: managedA, managedB: managedB,
	}
}

func performSecurityRequest(engine *gin.Engine, token string, target string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, target, nil)
	request.Header.Set("Authorization", "Bearer "+token)
	engine.ServeHTTP(response, request)
	return response
}

func performSecurityJSONRequest(engine *gin.Engine, token string, method string, target string, body string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(response, request)
	return response
}

func TestLegacyUserGroupsRouteRejectsAnonymousRequests(t *testing.T) {
	engine := newSecurityTestAPIRouter()

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/user/groups", nil)
	engine.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusUnauthorized, recorder.Code)
}

// 覆盖实际前端使用的读取/保存方法，防止控制器存在却未注册到生产路由。
func TestModelPricingRoutesRequireRootAndReachConfigHandlers(t *testing.T) {
	fixture := setupAgentRouteSecurityFixture(t)
	previousMaster := common.IsMasterNode
	common.IsMasterNode = false
	t.Cleanup(func() { common.IsMasterNode = previousMaster })
	t.Setenv("LOG_SQL_DSN", "")
	// 初始化模型层的方言列名，测试同样经过生产初始化入口。
	require.NoError(t, model.InitLogDB())
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}, &model.AuditLog{}))
	require.NoError(t, model.DB.Create(&model.Option{Key: "ModelPrice", Value: `{"route-pricing-model":0.25}`}).Error)
	const target = "/api/option/model_pricing"
	for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodPut} {
		for _, tc := range []struct {
			name, token string
			status      int
		}{
			{"anonymous", "", http.StatusUnauthorized},
			{"user", fixture.roleTokens[common.RoleCommonUser], http.StatusForbidden},
			{"agent", fixture.roleTokens[common.RoleAgentUser], http.StatusForbidden},
			{"admin", fixture.roleTokens[common.RoleAdminUser], http.StatusForbidden},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				response := performSecurityJSONRequest(fixture.engine, tc.token, method, target, `{}`)
				assert.Equal(t, tc.status, response.Code, response.Body.String())
			})
		}
	}
	rootToken := fixture.roleTokens[common.RoleRootUser]
	response := performSecurityRequest(fixture.engine, rootToken, target+"?model=route-pricing-model")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
	var result struct {
		Success bool                       `json:"success"`
		Data    model.ModelPricingSnapshot `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success)
	require.Len(t, result.Data.Entries, 1)
	assert.Equal(t, "route-pricing-model", result.Data.Entries[0].ModelName)
	assert.Equal(t, 0.25, result.Data.Entries[0].Configured["ModelPrice"])
	assert.NotEmpty(t, result.Data.Entries[0].Version)
	assert.NotEmpty(t, result.Data.Options)

	// PATCH 必须进入按模型版本校验的保存处理器，不能误用全量 PUT 的报文契约。
	response = performSecurityJSONRequest(fixture.engine, rootToken, http.MethodPatch, target,
		`{"changes":[{"model_name":"route-pricing-model","expected_version":"stale","pricing":{"ModelPrice":0.5}}]}`)
	require.Equal(t, http.StatusConflict, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "model pricing changed")
	var stored model.Option
	require.NoError(t, model.DB.Where("key = ?", "ModelPrice").First(&stored).Error)
	assert.JSONEq(t, `{"route-pricing-model":0.25}`, stored.Value)

	response = performSecurityJSONRequest(fixture.engine, rootToken, http.MethodPatch, target, `{}`)
	assert.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	response = performSecurityJSONRequest(fixture.engine, rootToken, http.MethodPut, target, `{}`)
	assert.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "缺少公开倍率配置")
}

func TestAnonymousPerfMetricsResponseRequiresModelSquareLogin(t *testing.T) {
	engine := newSecurityTestAPIRouter()

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/perf-metrics?model=test-model", nil)
	engine.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusUnauthorized, recorder.Code)
}

func TestPricingRouteMatchesModelSquareAccessPermission(t *testing.T) {
	fixture := setupAgentRouteSecurityFixture(t)
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	previous, hadPrevious := common.OptionMap["HeaderNavModules"]
	common.OptionMap["HeaderNavModules"] = `{"pricing":{"enabled":true,"requireAuth":true}}`
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		defer common.OptionMapRWMutex.Unlock()
		if hadPrevious {
			common.OptionMap["HeaderNavModules"] = previous
			return
		}
		delete(common.OptionMap, "HeaderNavModules")
	})

	userToken := fixture.roleTokens[common.RoleCommonUser]
	response := performSecurityRequest(fixture.engine, userToken, "/api/pricing")
	require.Equal(t, http.StatusOK, response.Code)
	require.Contains(t, response.Body.String(), `"success":false`)

	require.NoError(t, model.UpdateUserSetting(fixture.commonUser.Id, dto.UserSetting{ModelSquareAccess: true}))
	response = performSecurityRequest(fixture.engine, userToken, "/api/pricing")
	require.Equal(t, http.StatusOK, response.Code)
	require.Contains(t, response.Body.String(), `"success":true`)

	agent := fixture.agentA
	agent.SetSetting(dto.UserSetting{ModelSquareAccess: true})
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", agent.Id).Update("setting", agent.Setting).Error)
	response = performSecurityRequest(fixture.engine, fixture.roleTokens[common.RoleAgentUser], "/api/pricing")
	require.Equal(t, http.StatusOK, response.Code)
	require.Contains(t, response.Body.String(), `"success":false`)

	response = performSecurityRequest(fixture.engine, fixture.roleTokens[common.RoleAdminUser], "/api/pricing")
	require.Equal(t, http.StatusOK, response.Code)
	require.Contains(t, response.Body.String(), `"success":true`)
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
		"/api/video-material-log/stat",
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
	accessToken := "intraday-route-scope-test-token"
	user := model.User{
		Id: 901, Username: "intraday-scope-user", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AccessToken: &accessToken, AuthVersion: 1,
	}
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
	SetApiRouter(engine)

	perform := func(path string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("Authorization", "Bearer "+accessToken)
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

	agentToken := "intraday-route-agent-token"
	agent := model.User{
		Id: 902, Username: "intraday-agent", Role: common.RoleAgentUser,
		Status: common.UserStatusEnabled, Group: "default", AccessToken: &agentToken, AuthVersion: 1,
		AffCode: "intraday-agent-aff",
	}
	agent.SetSetting(dto.UserSetting{AnalyticsScope: "all"})
	require.NoError(t, db.Create(&agent).Error)
	agentRecorder := httptest.NewRecorder()
	agentRequest := httptest.NewRequest(http.MethodGet, "/api/usage-stats/intraday/user", nil)
	agentRequest.Header.Set("Authorization", "Bearer "+agentToken)
	engine.ServeHTTP(agentRecorder, agentRequest)
	require.Equal(t, http.StatusOK, agentRecorder.Code)
	require.Contains(t, agentRecorder.Body.String(), `"success":false`)
}

func TestAgentRoutesRequireExactAgentRole(t *testing.T) {
	fixture := setupAgentRouteSecurityFixture(t)

	for _, testCase := range []struct {
		name string
		role int
	}{
		{name: "common user", role: common.RoleCommonUser},
		{name: "administrator", role: common.RoleAdminUser},
		{name: "root", role: common.RoleRootUser},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			for _, target := range []string{"/api/agent/users", "/api/usage-stats/managed/user"} {
				response := performSecurityRequest(fixture.engine, fixture.roleTokens[testCase.role], target)
				require.Equal(t, http.StatusForbidden, response.Code, target)
				require.Contains(t, response.Body.String(), "AUTH_INSUFFICIENT_PRIVILEGE", target)
			}
		})
	}

	agentResponse := performSecurityRequest(fixture.engine, fixture.sessionTokens[fixture.agentA.Id], "/api/agent/users")
	require.Equal(t, http.StatusOK, agentResponse.Code)
	require.Contains(t, agentResponse.Body.String(), `"success":true`)
}

func TestUserRoleRouteRequiresRoot(t *testing.T) {
	fixture := setupAgentRouteSecurityFixture(t)
	body := fmt.Sprintf(`{"role":%d}`, common.RoleAgentUser)

	for _, role := range []int{common.RoleCommonUser, common.RoleAdminUser, common.RoleAgentUser} {
		response := performSecurityJSONRequest(
			fixture.engine,
			fixture.roleTokens[role],
			http.MethodPut,
			fmt.Sprintf("/api/user/%d/role", fixture.managedA.Id),
			body,
		)
		require.Equal(t, http.StatusForbidden, response.Code)
	}

	response := performSecurityJSONRequest(
		fixture.engine,
		fixture.roleTokens[common.RoleRootUser],
		http.MethodPut,
		fmt.Sprintf("/api/user/%d/role", fixture.commonUser.Id),
		body,
	)
	require.Equal(t, http.StatusOK, response.Code)
	require.Contains(t, response.Body.String(), `"success":true`)
}

func TestSeedanceUpstreamRoutesRequireRoot(t *testing.T) {
	fixture := setupAgentRouteSecurityFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Task{}, &model.Channel{}, &model.VideoAsset{}))

	for _, role := range []int{common.RoleCommonUser, common.RoleAgentUser, common.RoleAdminUser} {
		for _, target := range []string{
			"/api/seedance/upstream/assets/asset-missing",
			"/api/seedance/upstream/tasks/task-missing",
		} {
			response := performSecurityRequest(fixture.engine, fixture.roleTokens[role], target)
			require.Equal(t, http.StatusForbidden, response.Code, target)
		}
	}

	for _, target := range []string{
		"/api/seedance/upstream/assets/asset-missing",
		"/api/seedance/upstream/tasks/task-missing",
	} {
		response := performSecurityRequest(fixture.engine, fixture.roleTokens[common.RoleRootUser], target)
		require.Equal(t, http.StatusNotFound, response.Code, target)
	}
}

func TestAgentCannotReadAnotherAgentsUser(t *testing.T) {
	fixture := setupAgentRouteSecurityFixture(t)
	target := fmt.Sprintf("/api/agent/users/%d", fixture.managedB.Id)

	response := performSecurityRequest(fixture.engine, fixture.sessionTokens[fixture.agentA.Id], target)

	require.Equal(t, http.StatusOK, response.Code)
	var payload struct {
		Success bool                    `json:"success"`
		Data    *model.AgentManagedUser `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
	assert.False(t, payload.Success)
	assert.Nil(t, payload.Data)
	assert.NotContains(t, response.Body.String(), fixture.managedB.Username)
}

func TestAgentCannotAccessAdministratorRoutes(t *testing.T) {
	fixture := setupAgentRouteSecurityFixture(t)
	token := fixture.tokens[fixture.agentA.Id]

	for _, target := range []string{
		"/api/user/",
		"/api/log",
		"/api/video-material-log/",
		"/api/video-material-log/stat",
	} {
		response := performSecurityRequest(fixture.engine, token, target)
		assert.Equal(t, http.StatusForbidden, response.Code, target)
		assert.Contains(t, response.Body.String(), "AUTH_INSUFFICIENT_PRIVILEGE", target)
	}
}

func TestAdminLogRouteUsesCanonicalPathWithoutRedirect(t *testing.T) {
	fixture := setupAgentRouteSecurityFixture(t)

	response := performSecurityRequest(
		fixture.engine,
		fixture.roleTokens[common.RoleAdminUser],
		"/api/log?p=1&page_size=20&cursor_mode=1",
	)

	require.Equal(t, http.StatusOK, response.Code)
	assert.Empty(t, response.Header().Get("Location"))
}

func TestManagedLogRouteEnforcesOwnershipFiltersAndRedaction(t *testing.T) {
	fixture := setupAgentRouteSecurityFixture(t)
	sharedRequestID := "shared-agent-request"
	require.NoError(t, model.LOG_DB.Create(&model.Log{
		UserId: fixture.managedA.Id, Username: fixture.managedA.Username,
		CreatedAt: 100, Type: model.LogTypeConsume, ModelName: "managed-model",
		ChannelId: 88, RequestId: sharedRequestID, UpstreamRequestId: "upstream-managed-a",
		Other: common.MapToJsonStr(map[string]interface{}{
			"channel_id": 88, "channel_name": "private-channel", "channel_type": 10020,
			"upstream_model_name": "provider-model", "is_model_mapped": true,
			"admin_info": map[string]interface{}{"use_channel": []int{88}},
		}),
	}).Error)
	require.NoError(t, model.LOG_DB.Create(&model.Log{
		UserId: fixture.managedB.Id, Username: fixture.managedB.Username,
		CreatedAt: 101, Type: model.LogTypeConsume, ModelName: "foreign-model",
		ChannelId: 99, RequestId: sharedRequestID, UpstreamRequestId: "upstream-managed-b",
	}).Error)

	query := url.Values{"request_id": {sharedRequestID}}
	response := performSecurityRequest(
		fixture.engine,
		fixture.tokens[fixture.agentA.Id],
		"/api/log/managed?"+query.Encode(),
	)
	require.Equal(t, http.StatusOK, response.Code)
	var payload struct {
		Success bool `json:"success"`
		Data    struct {
			Items   []model.Log `json:"items"`
			HasMore bool        `json:"has_more"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
	require.True(t, payload.Success)
	require.Len(t, payload.Data.Items, 1)
	assert.False(t, payload.Data.HasMore)
	item := payload.Data.Items[0]
	assert.Equal(t, fixture.managedA.Id, item.UserId)
	assert.Equal(t, sharedRequestID, item.RequestId)
	assert.Zero(t, item.ChannelId)
	assert.Empty(t, item.ChannelName)
	assert.Empty(t, item.UpstreamRequestId)
	assert.NotContains(t, item.Other, "private-channel")
	assert.NotContains(t, item.Other, "provider-model")
	assert.NotContains(t, item.Other, "admin_info")

	foreignUsernameQuery := url.Values{"username": {fixture.managedB.Username}}
	foreignResponse := performSecurityRequest(
		fixture.engine,
		fixture.tokens[fixture.agentA.Id],
		"/api/log/managed?"+foreignUsernameQuery.Encode(),
	)
	require.Equal(t, http.StatusOK, foreignResponse.Code)
	require.NoError(t, common.Unmarshal(foreignResponse.Body.Bytes(), &payload))
	assert.True(t, payload.Success)
	assert.Empty(t, payload.Data.Items)
	assert.False(t, payload.Data.HasMore)
}
