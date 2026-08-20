package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupManageUserTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousRedisEnabled := common.RedisEnabled
	previousMainDatabaseType, previousLogDatabaseType := common.MainDatabaseType(), common.LogDatabaseType()
	common.RedisEnabled = false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB, model.LOG_DB = db, db
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.UserSession{}, &model.Log{}, &model.CasbinRule{}, &model.AuthzRole{},
	))

	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.RedisEnabled = previousRedisEnabled
		common.SetDatabaseTypes(previousMainDatabaseType, previousLogDatabaseType)
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func performManageUserRequest(t *testing.T, body string) *httptest.ResponseRecorder {
	return performManageUserRequestAsRole(t, common.RoleRootUser, body)
}

func performManageUserRequestAsRole(t *testing.T, role int, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/user/manage", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 9999)
	c.Set("role", role)
	c.Set("username", "root-operator")
	ManageUser(c)
	return recorder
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

	recorder := performManageUserRequest(t, fmt.Sprintf(`{"id":%d,"action":"disable"}`, user.Id))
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

	recorder := performManageUserRequest(t, fmt.Sprintf(`{"id":%d,"action":"demote"}`, user.Id))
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

	recorder := performManageUserRequest(t, fmt.Sprintf(`{"id":%d,"action":"delete"}`, deleted.Id))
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
	testCases := []struct {
		name            string
		mode            string
		value           int
		note            string
		expectedQuota   int
		expectedAction  string
		expectedContent string
	}{
		{
			name:            "add with visible note",
			mode:            "add",
			value:           250,
			note:            "August service credit",
			expectedQuota:   1_250,
			expectedAction:  "user.quota_add",
			expectedContent: "Administrator increased quota by",
		},
		{
			name:            "subtract without note",
			mode:            "subtract",
			value:           250,
			expectedQuota:   750,
			expectedAction:  "user.quota_subtract",
			expectedContent: "Administrator decreased quota by",
		},
		{
			name:            "override with visible note",
			mode:            "override",
			value:           2_000,
			note:            "Renewal adjustment",
			expectedQuota:   2_000,
			expectedAction:  "user.quota_override",
			expectedContent: "Administrator changed quota from",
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
			body, err := common.Marshal(map[string]interface{}{
				"id": user.Id, "action": "add_quota", "mode": testCase.mode,
				"value": testCase.value, "note": testCase.note,
			})
			require.NoError(t, err)

			recorder := performManageUserRequest(t, string(body))

			assert.Contains(t, recorder.Body.String(), `"success":true`)
			var updated model.User
			require.NoError(t, db.First(&updated, user.Id).Error)
			assert.Equal(t, testCase.expectedQuota, updated.Quota)

			var auditLogs []model.Log
			require.NoError(t, db.Where("user_id = ?", user.Id).Find(&auditLogs).Error)
			require.Len(t, auditLogs, 1)
			auditLog := auditLogs[0]
			assert.Equal(t, model.LogTypeManage, auditLog.Type)
			assert.Equal(t, user.Username, auditLog.Username)
			assert.Contains(t, auditLog.Content, testCase.expectedContent)
			if testCase.note == "" {
				assert.NotContains(t, auditLog.Content, "Note:")
			} else {
				assert.Contains(t, auditLog.Content, "Note: "+testCase.note)
			}

			other, err := common.StrToMap(auditLog.Other)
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
			adminInfo, ok := other["admin_info"].(map[string]interface{})
			require.True(t, ok)
			assert.Equal(t, "root-operator", adminInfo["admin_username"])

			userLogs, total, err := model.GetUserLogs(user.Id, model.LogTypeManage, 0, 0, "", "", 0, 10, "", "", "")
			require.NoError(t, err)
			assert.Equal(t, int64(1), total)
			require.Len(t, userLogs, 1)
			assert.Empty(t, userLogs[0].Ip)
			userOther, err := common.StrToMap(userLogs[0].Other)
			require.NoError(t, err)
			assert.NotContains(t, userOther, "admin_info")
			assert.Contains(t, userOther, "op")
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
