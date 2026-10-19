package controller

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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

func setupUserUpdateControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	dsn := fmt.Sprintf("file:user-update-controller-%s?mode=memory&cache=shared", t.Name())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}, &model.AuditLog{}))

	originalDB := model.DB
	originalLogDB := model.LOG_DB
	originalRedisEnabled := common.RedisEnabled
	model.DB = db
	model.LOG_DB = db
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.DB = originalDB
		model.LOG_DB = originalLogDB
		common.RedisEnabled = originalRedisEnabled
		sqlDB, sqlErr := db.DB()
		if sqlErr == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func performUserUpdate(t *testing.T, payload map[string]interface{}) (*httptest.ResponseRecorder, map[string]interface{}) {
	t.Helper()

	body, err := common.Marshal(payload)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPut, "/api/user/", bytes.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set("role", common.RoleAdminUser)

	UpdateUser(ctx)

	var response map[string]interface{}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	return recorder, response
}

func TestUpdateUserPreservesOptionalCustomFieldsWhenOmitted(t *testing.T) {
	db := setupUserUpdateControllerTestDB(t)
	user := model.User{
		Username:              "before",
		Password:              "hashed-password",
		DisplayName:           "Before",
		Role:                  common.RoleCommonUser,
		Status:                common.UserStatusEnabled,
		Group:                 "default",
		VideoMaterialRPM:      17,
		PasswordResetRequired: true,
	}
	user.SetSetting(dto.UserSetting{AnalyticsScope: analyticsScopeAll, ModelSquareAccess: true, Language: "zh"})
	require.NoError(t, db.Create(&user).Error)

	recorder, response := performUserUpdate(t, map[string]interface{}{
		"id":           user.Id,
		"username":     "after",
		"display_name": "After",
		"role":         common.RoleCommonUser,
		"group":        "default",
	})

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, true, response["success"])
	var stored model.User
	require.NoError(t, db.First(&stored, user.Id).Error)
	assert.Equal(t, "after", stored.Username)
	assert.True(t, stored.PasswordResetRequired)
	assert.Equal(t, 17, stored.VideoMaterialRPM)
	assert.Equal(t, analyticsScopeAll, stored.GetSetting().AnalyticsScope)
	assert.True(t, stored.GetSetting().ModelSquareAccess)
	assert.Equal(t, "zh", stored.GetSetting().Language)
}

func TestUpdateUserPersistsModelSquareAccess(t *testing.T) {
	db := setupUserUpdateControllerTestDB(t)
	user := model.User{
		Username: "model-square-user", Password: "hashed-password", DisplayName: "Model Square User",
		Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default",
	}
	user.SetSetting(dto.UserSetting{AnalyticsScope: analyticsScopeAll, Language: "zh"})
	require.NoError(t, db.Create(&user).Error)

	recorder, response := performUserUpdate(t, map[string]interface{}{
		"id": user.Id, "username": user.Username, "display_name": user.DisplayName,
		"role": user.Role, "group": user.Group, "model_square_access": true,
	})

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, true, response["success"])
	var stored model.User
	require.NoError(t, db.First(&stored, user.Id).Error)
	assert.True(t, stored.GetSetting().ModelSquareAccess)
	assert.Equal(t, analyticsScopeAll, stored.GetSetting().AnalyticsScope)
	assert.Equal(t, "zh", stored.GetSetting().Language)

	recorder, response = performUserUpdate(t, map[string]interface{}{
		"id": user.Id, "username": user.Username, "display_name": user.DisplayName,
		"role": user.Role, "group": user.Group, "model_square_access": false,
	})
	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, true, response["success"])
	require.NoError(t, db.First(&stored, user.Id).Error)
	assert.False(t, stored.GetSetting().ModelSquareAccess)
}

func TestUpdateUserSettingPreservesManagedPermissions(t *testing.T) {
	for _, granted := range []bool{false, true} {
		t.Run(fmt.Sprintf("granted=%t", granted), func(t *testing.T) {
			db := setupUserUpdateControllerTestDB(t)
			user := model.User{Username: "settings-user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
			user.SetSetting(dto.UserSetting{
				ModelSquareAccess: granted, AnalyticsScope: analyticsScopeAll,
				SidebarModules: `{"console":true}`, BillingPreference: "wallet_only", Language: "zh",
			})
			require.NoError(t, db.Create(&user).Error)
			// 自助接口不得接受伪造的管理员授权，也不能清除已授予的权限。
			body, err := common.Marshal(map[string]any{
				"notify_type": dto.NotifyTypeEmail, "quota_warning_threshold": 1,
				"model_square_access": !granted, "analytics_scope": "",
			})
			require.NoError(t, err)
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPut, "/api/user/setting", bytes.NewReader(body))
			ctx.Request.Header.Set("Content-Type", "application/json")
			ctx.Set("id", user.Id)

			UpdateUserSetting(ctx)

			var response map[string]any
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			require.Equal(t, true, response["success"])
			var stored model.User
			require.NoError(t, db.First(&stored, user.Id).Error)
			settings := stored.GetSetting()
			assert.Equal(t, granted, settings.ModelSquareAccess)
			assert.Equal(t, analyticsScopeAll, settings.AnalyticsScope)
			assert.Equal(t, `{"console":true}`, settings.SidebarModules)
			assert.Equal(t, "wallet_only", settings.BillingPreference)
			assert.Equal(t, "zh", settings.Language)
			assert.Equal(t, dto.NotifyTypeEmail, settings.NotifyType)
			assert.Equal(t, float64(1), settings.QuotaWarningThreshold)
		})
	}
}

func TestUserPermissionsIncludeSanitizedModelSquareAccess(t *testing.T) {
	setting := dto.UserSetting{AnalyticsScope: analyticsScopeAll, ModelSquareAccess: true, Language: "zh"}
	settingBytes, err := common.Marshal(setting)
	require.NoError(t, err)

	permissions := calculateUserPermissions(common.RoleCommonUser, setting)
	assert.Equal(t, true, permissions["model_square_access"])
	assert.Equal(t, true, permissions["analytics_scope"])
	assert.JSONEq(t, `{"gotify_priority":0,"language":"zh"}`, sanitizeUserSettingForSelf(string(settingBytes)))

	agentPermissions := calculateUserPermissions(common.RoleAgentUser, setting)
	assert.Equal(t, false, agentPermissions["model_square_access"])
	adminPermissions := calculateUserPermissions(common.RoleAdminUser, dto.UserSetting{})
	assert.Equal(t, true, adminPermissions["model_square_access"])
}

func TestUpdateUserPersistsExplicitZeroVideoMaterialRPM(t *testing.T) {
	db := setupUserUpdateControllerTestDB(t)
	user := model.User{
		Username:         "material-limit-user",
		Password:         "hashed-password",
		DisplayName:      "Material Limit User",
		Role:             common.RoleCommonUser,
		Status:           common.UserStatusEnabled,
		Group:            "default",
		VideoMaterialRPM: 30,
	}
	require.NoError(t, db.Create(&user).Error)

	recorder, response := performUserUpdate(t, map[string]interface{}{
		"id":                 user.Id,
		"username":           user.Username,
		"display_name":       user.DisplayName,
		"role":               common.RoleCommonUser,
		"group":              user.Group,
		"video_material_rpm": 0,
	})

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, true, response["success"])
	var stored model.User
	require.NoError(t, db.First(&stored, user.Id).Error)
	assert.Zero(t, stored.VideoMaterialRPM)
}

func TestUpdateUserRejectsOutOfRangeVideoMaterialRPM(t *testing.T) {
	testCases := []struct {
		name  string
		value int
	}{
		{name: "negative", value: -1},
		{name: "above maximum", value: model.MaxVideoMaterialRPM + 1},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			db := setupUserUpdateControllerTestDB(t)
			user := model.User{
				Username:         "material-limit-" + strings.ReplaceAll(testCase.name, " ", "-"),
				Password:         "hashed-password",
				DisplayName:      "Material Limit User",
				Role:             common.RoleCommonUser,
				Status:           common.UserStatusEnabled,
				Group:            "default",
				VideoMaterialRPM: 30,
			}
			require.NoError(t, db.Create(&user).Error)

			recorder, response := performUserUpdate(t, map[string]interface{}{
				"id":                 user.Id,
				"username":           user.Username,
				"display_name":       user.DisplayName,
				"role":               common.RoleCommonUser,
				"group":              user.Group,
				"video_material_rpm": testCase.value,
			})

			require.Equal(t, http.StatusOK, recorder.Code)
			assert.Equal(t, false, response["success"])
			var stored model.User
			require.NoError(t, db.First(&stored, user.Id).Error)
			assert.Equal(t, 30, stored.VideoMaterialRPM)
		})
	}
}

func TestUpdateUserRollsBackBasicFieldsWhenCustomFieldUpdateFails(t *testing.T) {
	db := setupUserUpdateControllerTestDB(t)
	user := model.User{
		Username:              "before",
		Password:              "hashed-password",
		DisplayName:           "Before",
		Role:                  common.RoleCommonUser,
		Status:                common.UserStatusEnabled,
		Group:                 "default",
		PasswordResetRequired: true,
	}
	user.SetSetting(dto.UserSetting{AnalyticsScope: analyticsScopeAll, Language: "zh"})
	require.NoError(t, db.Create(&user).Error)

	const callbackName = "test:reject_password_reset_update"
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callbackName, func(tx *gorm.DB) {
		updates, ok := tx.Statement.Dest.(map[string]interface{})
		if !ok {
			return
		}
		if _, exists := updates["password_reset_required"]; exists {
			tx.AddError(errors.New("injected custom field update failure"))
		}
	}))
	t.Cleanup(func() {
		_ = db.Callback().Update().Remove(callbackName)
	})

	recorder, response := performUserUpdate(t, map[string]interface{}{
		"id":                      user.Id,
		"username":                "after",
		"display_name":            "After",
		"role":                    common.RoleCommonUser,
		"group":                   "default",
		"analytics_scope":         "",
		"password_reset_required": false,
	})

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, false, response["success"])
	var stored model.User
	require.NoError(t, db.First(&stored, user.Id).Error)
	assert.Equal(t, "before", stored.Username)
	assert.Equal(t, "Before", stored.DisplayName)
	assert.True(t, stored.PasswordResetRequired)
	assert.Equal(t, analyticsScopeAll, stored.GetSetting().AnalyticsScope)
	assert.Equal(t, "zh", stored.GetSetting().Language)
}

func TestUpdateSelfRollsBackPasswordWhenResetFlagUpdateFails(t *testing.T) {
	user, identity := setupSecurityEnrollmentTest(t)
	db := model.DB
	require.NoError(t, db.Model(user).Updates(map[string]any{"display_name": "Before", "password_reset_required": true}).Error)
	proof := issueSecurityEnrollmentProof(t, identity, service.VerificationOperation{Scope: service.VerificationScopePasswordChange}, service.VerificationMethodPassword)

	const callbackName = "test:reject_self_password_reset_update"
	injected := false
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callbackName, func(tx *gorm.DB) {
		updates, ok := tx.Statement.Dest.(map[string]interface{})
		if !ok {
			return
		}
		if _, exists := updates["password_reset_required"]; exists {
			injected = true
			tx.AddError(errors.New("injected password reset flag failure"))
		}
	}))
	t.Cleanup(func() {
		_ = db.Callback().Update().Remove(callbackName)
	})

	body, err := common.Marshal(map[string]interface{}{
		"username":          user.Username,
		"display_name":      "After",
		"original_password": "enrollment-password",
		"password":          "NewPassword123",
	})
	require.NoError(t, err)
	recorder := securityEnrollmentRequest(http.MethodPut, "/api/user/self", string(body), proof, identity, UpdateSelf)

	var response map[string]interface{}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, injected, "安全证明通过后必须实际进入密码更新事务")
	require.Equal(t, http.StatusInternalServerError, recorder.Code)
	assert.Equal(t, false, response["success"])
	var stored model.User
	require.NoError(t, db.First(&stored, user.Id).Error)
	assert.Equal(t, "Before", stored.DisplayName)
	assert.True(t, stored.PasswordResetRequired)
	assert.Equal(t, user.AuthVersion, stored.AuthVersion)
	assert.True(t, common.ValidatePasswordAndHash("enrollment-password", stored.Password))
	assert.False(t, common.ValidatePasswordAndHash("NewPassword123", stored.Password))
}
