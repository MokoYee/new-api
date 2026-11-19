package controller

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupManageUserTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	require.NoError(t, i18n.Init())
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousRedisEnabled, previousSecret := common.RedisEnabled, common.SessionSecret
	previousMainDatabaseType, previousLogDatabaseType := common.MainDatabaseType(), common.LogDatabaseType()
	dialect := os.Getenv("TEST_MANAGE_USER_DIALECT")
	if dialect == "" {
		dialect = "sqlite"
	}
	databaseTypes := map[string]common.DatabaseType{
		"sqlite": common.DatabaseTypeSQLite, "mysql": common.DatabaseTypeMySQL, "postgres": common.DatabaseTypePostgreSQL,
	}
	require.Contains(t, databaseTypes, dialect)
	dsn := os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
	db, _ := newAuditTestDatabase(t, dialect, dsn)
	logDB := db
	if os.Getenv("TEST_MANAGE_USER_SEPARATE_LOG_DB") == "1" {
		logDB, _ = newAuditTestDatabase(t, dialect, dsn)
	}
	model.DB, model.LOG_DB = db, logDB
	common.RedisEnabled = false
	common.SessionSecret = "manage-user-test-secret"
	common.SetDatabaseTypes(databaseTypes[dialect], databaseTypes[dialect])

	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.RedisEnabled, common.SessionSecret = previousRedisEnabled, previousSecret
		common.SetDatabaseTypes(previousMainDatabaseType, previousLogDatabaseType)
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
		if logDB != db {
			sqlLogDB, err := logDB.DB()
			if err == nil {
				_ = sqlLogDB.Close()
			}
		}
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSession{}, &model.CasbinRule{}, &model.AuthzRole{}, &model.AuthFlow{}, &model.TwoFA{}, &model.PasskeyCredential{}, &model.UserAccessToken{}))
	require.NoError(t, logDB.AutoMigrate(&model.Log{}, &model.AuditLog{}))
	versionQuery := "SELECT version()"
	if dialect == "sqlite" {
		versionQuery = "SELECT sqlite_version()"
	}
	var version string
	require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
	t.Logf("database: %s %s, separate log database: %v", dialect, version, logDB != db)
	return db
}

func performManageUserRequest(t *testing.T, body string) *httptest.ResponseRecorder {
	return performManageUserRequestAsRole(t, common.RoleRootUser, body)
}

func performManageUserRequestAsRole(t *testing.T, role int, body string) *httptest.ResponseRecorder {
	t.Helper()
	return performVerifiedManageUserRequest(t, body, service.AuthIdentity{UserID: 9999}, "")
}

// performVerifiedManageUserRequest drives ManageUser as the root operator from
// a dashboard login session, carrying the step-up proof status or role changes need.
func performVerifiedManageUserRequest(t *testing.T, body string, identity service.AuthIdentity, proof string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/user/manage", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 9999)
	c.Set("role", common.RoleRootUser)
	c.Set("username", "root-operator")
	c.Set("session_id", identity.SessionID)
	c.Set("auth_version", identity.UserAuthVersion)
	c.Set("session_version", identity.SessionVersion)
	c.Set(common.RequestIdKey, "quota-test-request")
	ManageUser(c)
	return recorder
}

func manageUserProof(t *testing.T, db *gorm.DB, operation service.VerificationOperation) (service.AuthIdentity, string) {
	t.Helper()
	operator := createQuotaTestOperator(t, db, common.RoleRootUser)
	require.NoError(t, model.PublishUserAuthCache(operator.Id))
	bundle, err := service.CreateLoginSession(operator.Id, "password", "127.0.0.1", "manage-user-test")
	require.NoError(t, err)
	identity, err := service.ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	binding, err := service.BindVerificationOperation(operation)
	require.NoError(t, err)
	proof, _, err := service.IssueSecurityProof(identity, service.VerificationMethodPassword, binding)
	require.NoError(t, err)
	return identity, proof
}

func createQuotaTestOperator(t *testing.T, db *gorm.DB, role int) model.User {
	t.Helper()
	if role == 0 {
		role = common.RoleRootUser
	}
	operator := model.User{Id: 9999, Username: "root-operator", Password: "root-operator-hash", Role: role, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "root-operator-aff"}
	require.NoError(t, db.Create(&operator).Error)
	return operator
}

func performCreateUserRequestAsRole(t *testing.T, role int, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/user/", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 9999)
	c.Set("role", role)
	c.Set("username", "operator")
	CreateUser(c)
	return recorder
}

func performUpdateUserRoleRequest(t *testing.T, operatorRole int, userId int, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPut, fmt.Sprintf("/api/user/%d/role", userId), strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(userId)}}
	c.Set("id", 9999)
	c.Set("role", operatorRole)
	c.Set("username", "root-operator")
	UpdateUserRole(c)
	return recorder
}

func TestOnlyRootCanCreateOrDisableAgent(t *testing.T) {
	db := setupManageUserTestDB(t)

	adminCreate := performCreateUserRequestAsRole(t, common.RoleAdminUser,
		`{"username":"admin-created-agent","password":"password123","display_name":"Agent","role":5}`)
	assert.Contains(t, adminCreate.Body.String(), `"success":false`)
	var count int64
	require.NoError(t, db.Model(&model.User{}).Where("username = ?", "admin-created-agent").Count(&count).Error)
	assert.Zero(t, count)

	rootCreate := performCreateUserRequestAsRole(t, common.RoleRootUser,
		`{"username":"root-created-agent","password":"password123","display_name":"Agent","role":5}`)
	assert.Contains(t, rootCreate.Body.String(), `"success":true`)
	var agent model.User
	require.NoError(t, db.Where("username = ?", "root-created-agent").First(&agent).Error)
	assert.Equal(t, common.RoleAgentUser, agent.Role)
	assert.Equal(t, common.UserStatusEnabled, agent.Status)

	adminDisable := performManageUserRequestAsRole(t, common.RoleAdminUser,
		fmt.Sprintf(`{"id":%d,"action":"disable"}`, agent.Id))
	assert.Contains(t, adminDisable.Body.String(), `"success":false`)
	require.NoError(t, db.First(&agent, agent.Id).Error)
	assert.Equal(t, common.UserStatusEnabled, agent.Status)

	rootDisable := performManageUserRequestAsRole(t, common.RoleRootUser,
		fmt.Sprintf(`{"id":%d,"action":"disable"}`, agent.Id))
	assert.Contains(t, rootDisable.Body.String(), `"success":true`)
	require.NoError(t, db.First(&agent, agent.Id).Error)
	assert.Equal(t, common.UserStatusDisabled, agent.Status)
}

func TestUpdateUserRoleSupportsStoredAgentPromotionAndGuardsOwnership(t *testing.T) {
	db := setupManageUserTestDB(t)
	commonUser := model.User{
		Username: "stored-common-user", Password: "password", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "stored-common-code",
	}
	agent := model.User{
		Username: "stored-agent", Password: "password", Role: common.RoleAgentUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "stored-agent-code",
	}
	require.NoError(t, db.Create(&commonUser).Error)
	require.NoError(t, db.Create(&agent).Error)

	recorder := performUpdateUserRoleRequest(t, common.RoleRootUser, commonUser.Id,
		fmt.Sprintf(`{"role":%d}`, common.RoleAgentUser))
	assert.Contains(t, recorder.Body.String(), `"success":true`)
	var stored model.User
	require.NoError(t, db.First(&stored, commonUser.Id).Error)
	assert.Equal(t, common.RoleAgentUser, stored.Role)
	assert.Zero(t, stored.AgentId)

	managed := model.User{
		Username: "stored-managed-user", Password: "password", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AgentId: agent.Id, AffCode: "stored-managed-code",
	}
	require.NoError(t, db.Create(&managed).Error)
	recorder = performUpdateUserRoleRequest(t, common.RoleRootUser, agent.Id,
		fmt.Sprintf(`{"role":%d}`, common.RoleAdminUser))
	assert.Contains(t, recorder.Body.String(), `"success":false`)
	stored = model.User{}
	require.NoError(t, db.First(&stored, agent.Id).Error)
	assert.Equal(t, common.RoleAgentUser, stored.Role)

	assignedCommon := model.User{
		Username: "assigned-common-user", Password: "password", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AgentId: agent.Id, AffCode: "stored-assigned-code",
	}
	require.NoError(t, db.Create(&assignedCommon).Error)
	recorder = performUpdateUserRoleRequest(t, common.RoleRootUser, assignedCommon.Id,
		fmt.Sprintf(`{"role":%d}`, common.RoleAgentUser))
	assert.Contains(t, recorder.Body.String(), `"success":false`)
	recorder = performUpdateUserRoleRequest(t, common.RoleRootUser, assignedCommon.Id,
		fmt.Sprintf(`{"role":%d}`, common.RoleAdminUser))
	assert.Contains(t, recorder.Body.String(), `"success":false`)
}

func TestManageUserDisableAdvancesAuthVersionOnceAndRevokesSession(t *testing.T) {
	db := setupManageUserTestDB(t)
	now := time.Now().Unix()
	user := model.User{
		Username: "managed-disable-user", Password: "password", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1,
	}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&model.UserSession{
		SID: "managed-disable-session", UserID: user.Id, Version: 1, UserAuthVersion: 1,
		Status: model.UserSessionStatusActive, RefreshHash: "refresh-hash", LoginMethod: "password",
		LastActiveAt: now, ExpiresAt: now + 3600,
	}).Error)

	identity, proof := manageUserProof(t, db, service.VerificationOperation{Scope: service.VerificationScopeAdminUserManage, Context: []byte(fmt.Sprintf(`{"user_id":%d,"action":"disable"}`, user.Id))})
	recorder := performVerifiedManageUserRequest(t, fmt.Sprintf(`{"id":%d,"action":"disable"}`, user.Id), identity, proof)
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"success":true`)

	var updated model.User
	require.NoError(t, db.First(&updated, user.Id).Error)
	assert.Equal(t, common.UserStatusDisabled, updated.Status)
	assert.EqualValues(t, 2, updated.AuthVersion)
	var session model.UserSession
	require.NoError(t, db.First(&session, "sid = ?", "managed-disable-session").Error)
	assert.Equal(t, model.UserSessionStatusRevoked, session.Status)
}

func TestManageUserDemoteAdvancesAuthVersionAndRevokesSessionsOnce(t *testing.T) {
	db := setupManageUserTestDB(t)
	previousMaster := common.IsMasterNode
	common.IsMasterNode = false
	t.Cleanup(func() { common.IsMasterNode = previousMaster })
	require.NoError(t, authz.Init(db))

	now := time.Now().Unix()
	user := model.User{
		Username: "managed-demote-user", Password: "password", Role: common.RoleAdminUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1,
	}
	require.NoError(t, db.Create(&user).Error)
	for _, sid := range []string{"managed-demote-session-one", "managed-demote-session-two"} {
		require.NoError(t, db.Create(&model.UserSession{
			SID: sid, UserID: user.Id, Version: 1, UserAuthVersion: 1,
			Status: model.UserSessionStatusActive, RefreshHash: "refresh-" + sid, LoginMethod: "password",
			LastActiveAt: now, ExpiresAt: now + 3600,
		}).Error)
	}

	sessionUpdateCount := 0
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:count_demote_session_updates", func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Table == "user_sessions" {
			sessionUpdateCount++
		}
	}))

	identity, proof := manageUserProof(t, db, service.VerificationOperation{Scope: service.VerificationScopeAdminUserManage, Context: []byte(fmt.Sprintf(`{"user_id":%d,"action":"demote"}`, user.Id))})
	recorder := performVerifiedManageUserRequest(t, fmt.Sprintf(`{"id":%d,"action":"demote"}`, user.Id), identity, proof)
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"success":true`)

	var updated model.User
	require.NoError(t, db.First(&updated, user.Id).Error)
	assert.Equal(t, common.RoleAgentUser, updated.Role)
	assert.EqualValues(t, 2, updated.AuthVersion)
	var sessions []model.UserSession
	require.NoError(t, db.Where("user_id = ?", user.Id).Order("sid asc").Find(&sessions).Error)
	require.Len(t, sessions, 2)
	for _, session := range sessions {
		assert.Equal(t, model.UserSessionStatusRevoked, session.Status)
		assert.Equal(t, "role_changed", session.RevokedReason)
	}
	assert.Equal(t, 1, sessionUpdateCount)
}

func TestManageUserDeleteReturnsImmediatelyAndUnknownActionFails(t *testing.T) {
	db := setupManageUserTestDB(t)
	deleted := model.User{
		Username: "managed-delete-user", Password: "password", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "delete-aff",
	}
	require.NoError(t, db.Create(&deleted).Error)

	identity, proof := manageUserProof(t, db, service.VerificationOperation{Scope: service.VerificationScopeAdminUserDelete, Context: []byte(fmt.Sprintf(`{"user_id":%d}`, deleted.Id))})
	recorder := performVerifiedManageUserRequest(t, fmt.Sprintf(`{"id":%d,"action":"delete"}`, deleted.Id), identity, proof)
	assert.Contains(t, recorder.Body.String(), `"success":true`)
	var deletedCount int64
	require.NoError(t, db.Unscoped().Model(&model.User{}).Where("id = ? AND deleted_at IS NOT NULL", deleted.Id).Count(&deletedCount).Error)
	assert.EqualValues(t, 1, deletedCount)

	unchanged := model.User{
		Username: "managed-unknown-user", Password: "password", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1, AffCode: "unknown-aff",
	}
	require.NoError(t, db.Create(&unchanged).Error)
	recorder = performManageUserRequest(t, fmt.Sprintf(`{"id":%d,"action":"unknown"}`, unchanged.Id))
	assert.Contains(t, recorder.Body.String(), `"success":false`)
	require.NoError(t, db.First(&unchanged, unchanged.Id).Error)
	assert.EqualValues(t, 1, unchanged.AuthVersion)
	assert.Equal(t, common.UserStatusEnabled, unchanged.Status)
}

func TestManageUserQuotaAdjustmentCreatesTargetOwnedAudit(t *testing.T) {
	db := setupManageUserTestDB(t)
	previousExchangeRate := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 6.8
	t.Cleanup(func() {
		operation_setting.USDExchangeRate = previousExchangeRate
	})
	testCases := []struct {
		name            string
		mode            string
		value           int
		note            string
		exchangeRate    *float64
		expectedQuota   int
		expectedAction  string
		expectedContent string
		expectedRate    string
		expectedSource  string
	}{
		{
			name:            "add with visible note",
			mode:            "add",
			value:           250,
			note:            "August service credit",
			exchangeRate:    common.GetPointer(6.75),
			expectedQuota:   1_250,
			expectedAction:  "user.quota_add",
			expectedContent: "Administrator increased quota by",
			expectedRate:    "6.75",
			expectedSource:  "manual",
		},
		{
			name:            "subtract without note",
			mode:            "subtract",
			value:           250,
			expectedQuota:   750,
			expectedAction:  "user.quota_subtract",
			expectedContent: "Administrator decreased quota by",
			expectedRate:    "6.8",
			expectedSource:  "system_setting",
		},
		{
			name:            "override with visible note",
			mode:            "override",
			value:           2_000,
			note:            "Renewal adjustment",
			expectedQuota:   2_000,
			expectedAction:  "user.quota_override",
			expectedContent: "Administrator changed quota from",
			expectedRate:    "6.8",
			expectedSource:  "system_setting",
		},
	}

	for index, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			user := model.User{
				Username: fmt.Sprintf("quota-target-%d", index), Password: "password",
				Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", Quota: 1_000,
				AffCode: fmt.Sprintf("quota-aff-%d", index),
			}
			require.NoError(t, db.Create(&user).Error)
			request := map[string]interface{}{
				"id": user.Id, "action": "add_quota", "mode": testCase.mode,
				"value": testCase.value, "note": testCase.note,
			}
			if testCase.exchangeRate != nil {
				request["exchange_rate"] = *testCase.exchangeRate
			}
			body, err := common.Marshal(request)
			require.NoError(t, err)

			recorder := performManageUserRequest(t, string(body))

			assert.Contains(t, recorder.Body.String(), `"success":true`)
			var updated model.User
			require.NoError(t, db.First(&updated, user.Id).Error)
			assert.Equal(t, testCase.expectedQuota, updated.Quota)

			var auditLogs []model.AuditLog
			require.NoError(t, model.LOG_DB.Where("user_id = ?", user.Id).Find(&auditLogs).Error)
			require.Len(t, auditLogs, 1)
			auditLog := auditLogs[0]
			assert.Equal(t, model.AuditCategoryQuota, auditLog.Category)
			assert.Equal(t, user.Username, auditLog.Username)
			assert.Contains(t, auditLog.Content, testCase.expectedContent)
			if testCase.note == "" {
				assert.NotContains(t, auditLog.Content, "Note:")
			} else {
				assert.Contains(t, auditLog.Content, "Note: "+testCase.note)
			}

			otherBytes, err := common.Marshal(auditLog.Other)
			require.NoError(t, err)
			other, err := common.StrToMap(string(otherBytes))
			require.NoError(t, err)
			op, ok := other["op"].(map[string]interface{})
			require.True(t, ok)
			assert.Equal(t, testCase.expectedAction, op["action"])
			params, ok := op["params"].(map[string]interface{})
			require.True(t, ok)
			if testCase.note == "" {
				assert.NotContains(t, params, "note")
			} else {
				assert.Equal(t, testCase.note, params["note"])
			}
			rateSnapshot, ok := params["exchange_rate_snapshot"].(map[string]interface{})
			require.True(t, ok)
			assert.Equal(t, testCase.expectedRate, rateSnapshot["exchange_rate"])
			assert.Equal(t, testCase.expectedSource, rateSnapshot["rate_source"])
			assert.NotContains(t, rateSnapshot, "amount")
			assert.NotContains(t, rateSnapshot, "currency")
			adminInfo, ok := other["admin_info"].(map[string]interface{})
			require.True(t, ok)
			assert.Equal(t, "root-operator", adminInfo["admin_username"])

			assert.Equal(t, "192.0.2.1", auditLog.Ip)
			assert.NotEmpty(t, auditLog.RequestId)
		})
	}
}

func TestManageUserQuotaAdjustmentRejectsInvalidVisibleNoteBeforeUpdate(t *testing.T) {
	db := setupManageUserTestDB(t)
	user := model.User{
		Username: "quota-invalid-note", Password: "password", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", Quota: 1_000,
	}
	require.NoError(t, db.Create(&user).Error)

	for _, note := range []string{strings.Repeat("界", manageUserQuotaNoteMaxRunes+1), "line one\nline two"} {
		body, err := common.Marshal(map[string]interface{}{
			"id": user.Id, "action": "add_quota", "mode": "add", "value": 250, "note": note,
		})
		require.NoError(t, err)
		recorder := performManageUserRequest(t, string(body))
		assert.Contains(t, recorder.Body.String(), `"success":false`)
	}

	var updated model.User
	require.NoError(t, db.First(&updated, user.Id).Error)
	assert.Equal(t, 1_000, updated.Quota)
	var logCount int64
	require.NoError(t, db.Model(&model.Log{}).Count(&logCount).Error)
	assert.Zero(t, logCount)
}

func TestManageUserQuotaAdjustmentRejectsInvalidExchangeRateSnapshot(t *testing.T) {
	db := setupManageUserTestDB(t)
	user := model.User{
		Username: "quota-invalid-rate", Password: "password", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", Quota: 1_000,
	}
	require.NoError(t, db.Create(&user).Error)

	recorder := performManageUserRequest(t, fmt.Sprintf(
		`{"id":%d,"action":"add_quota","mode":"add","value":250,"exchange_rate":0}`,
		user.Id,
	))
	assert.Contains(t, recorder.Body.String(), `"success":false`)

	var updated model.User
	require.NoError(t, db.First(&updated, user.Id).Error)
	assert.Equal(t, 1_000, updated.Quota)
	var auditCount int64
	require.NoError(t, model.LOG_DB.Model(&model.AuditLog{}).Count(&auditCount).Error)
	assert.Zero(t, auditCount)
}

func TestManageUserQuotaAdjustmentFallsBackForNonFiniteSystemExchangeRate(t *testing.T) {
	db := setupManageUserTestDB(t)
	previousExchangeRate := operation_setting.USDExchangeRate
	t.Cleanup(func() {
		operation_setting.USDExchangeRate = previousExchangeRate
	})

	for index, rate := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		t.Run(fmt.Sprintf("rate-%d", index), func(t *testing.T) {
			operation_setting.USDExchangeRate = rate
			user := model.User{
				Username: fmt.Sprintf("quota-nonfinite-rate-%d", index), Password: "password",
				Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", Quota: 1_000,
				AffCode: fmt.Sprintf("quota-nonfinite-aff-%d", index),
			}
			require.NoError(t, db.Create(&user).Error)

			recorder := performManageUserRequest(t, fmt.Sprintf(
				`{"id":%d,"action":"add_quota","mode":"add","value":250}`,
				user.Id,
			))
			assert.Contains(t, recorder.Body.String(), `"success":true`)

			var updated model.User
			require.NoError(t, db.First(&updated, user.Id).Error)
			assert.Equal(t, 1_250, updated.Quota)

			var auditLog model.AuditLog
			require.NoError(t, model.LOG_DB.Where("user_id = ?", user.Id).First(&auditLog).Error)
			otherBytes, err := common.Marshal(auditLog.Other)
			require.NoError(t, err)
			other, err := common.StrToMap(string(otherBytes))
			require.NoError(t, err)
			op, ok := other["op"].(map[string]interface{})
			require.True(t, ok)
			params, ok := op["params"].(map[string]interface{})
			require.True(t, ok)
			rateSnapshot, ok := params["exchange_rate_snapshot"].(map[string]interface{})
			require.True(t, ok)
			assert.Equal(t, "1", rateSnapshot["exchange_rate"])
			assert.Equal(t, "system_setting_fallback", rateSnapshot["rate_source"])
			assert.NotContains(t, rateSnapshot, "amount")
			assert.NotContains(t, rateSnapshot, "currency")
		})
	}
}

// Saving notification settings starts from what the user stored: fields the
// form does not manage stay, and switches an older client leaves out keep
// their stored values. Only administrators change the channel and upstream
// switches, and a threshold of 0 means the site default.
func TestUpdateUserSettingKeepsWhatTheRequestLeavesOut(t *testing.T) {
	on, off := true, false
	stored := dto.UserSetting{
		NotifyType:                       dto.NotifyTypeBark,
		BarkUrl:                          "https://api.day.app/key/{{title}}/{{content}}",
		QuotaWarningThreshold:            500000,
		QuotaWarningEnabled:              &off,
		ChannelNotifyEnabled:             &on,
		UpstreamModelUpdateNotifyEnabled: true,
		Language:                         "zhCN",
		SidebarModules:                   `{"chat":{"enabled":true}}`,
		BillingPreference:                "wallet_only",
	}
	kept := func(setting dto.UserSetting) dto.UserSetting {
		setting.Language, setting.SidebarModules, setting.BillingPreference = stored.Language, stored.SidebarModules, stored.BillingPreference
		return setting
	}
	switchesChanged := `{"notify_type":"email","quota_warning_threshold":0,"quota_warning_enabled":true,"channel_notify_enabled":false,"upstream_model_update_notify_enabled":false}`
	for _, tc := range []struct {
		name        string
		role        int
		body        string
		wantSuccess bool
		want        dto.UserSetting
	}{
		{
			name:        "older client without the new switches",
			role:        common.RoleAdminUser,
			body:        `{"notify_type":"webhook","quota_warning_threshold":2000,"webhook_url":"https://example.com/hook","webhook_secret":"hook-secret","accept_unset_model_ratio_model":true,"record_ip_log":true}`,
			wantSuccess: true,
			want: kept(dto.UserSetting{
				NotifyType: dto.NotifyTypeWebhook, WebhookUrl: "https://example.com/hook", WebhookSecret: "hook-secret",
				QuotaWarningThreshold: 2000, QuotaWarningEnabled: &off, ChannelNotifyEnabled: &on, UpstreamModelUpdateNotifyEnabled: true,
				AcceptUnsetRatioModel: true, RecordIpLog: true,
			}),
		},
		{
			name:        "administrator changes the switches and uses the site default threshold",
			role:        common.RoleAdminUser,
			body:        switchesChanged,
			wantSuccess: true,
			want:        kept(dto.UserSetting{NotifyType: dto.NotifyTypeEmail, QuotaWarningEnabled: &on, ChannelNotifyEnabled: &off}),
		},
		{
			name:        "user cannot change the administrator switches",
			role:        common.RoleCommonUser,
			body:        switchesChanged,
			wantSuccess: true,
			want:        kept(dto.UserSetting{NotifyType: dto.NotifyTypeEmail, QuotaWarningEnabled: &on, ChannelNotifyEnabled: &on, UpstreamModelUpdateNotifyEnabled: true}),
		},
		{
			name: "negative threshold",
			role: common.RoleCommonUser,
			body: `{"notify_type":"email","quota_warning_threshold":-1}`,
			want: stored,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupManageUserTestDB(t)
			setting, err := common.Marshal(stored)
			require.NoError(t, err)
			user := model.User{Username: "setting-owner", Role: tc.role, Status: common.UserStatusEnabled, AffCode: "setting-owner-aff", Setting: string(setting)}
			require.NoError(t, db.Create(&user).Error)

			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPut, "/api/user/setting", strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set("id", user.Id)
			UpdateUserSetting(c)

			assert.Contains(t, recorder.Body.String(), fmt.Sprintf(`"success":%t`, tc.wantSuccess))
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.Equal(t, tc.want, user.GetSetting())
		})
	}
}
