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
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}))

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
	user.SetSetting(dto.UserSetting{AnalyticsScope: analyticsScopeAll, Language: "zh"})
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
	assert.Equal(t, "zh", stored.GetSetting().Language)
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
	db := setupUserUpdateControllerTestDB(t)
	oldPasswordHash, err := common.Password2Hash("OldPassword123")
	require.NoError(t, err)
	user := model.User{
		Username:              "self-user",
		Password:              oldPasswordHash,
		DisplayName:           "Before",
		Role:                  common.RoleCommonUser,
		Status:                common.UserStatusEnabled,
		Group:                 "default",
		PasswordResetRequired: true,
	}
	require.NoError(t, db.Create(&user).Error)

	const callbackName = "test:reject_self_password_reset_update"
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callbackName, func(tx *gorm.DB) {
		updates, ok := tx.Statement.Dest.(map[string]interface{})
		if !ok {
			return
		}
		if _, exists := updates["password_reset_required"]; exists {
			tx.AddError(errors.New("injected password reset flag failure"))
		}
	}))
	t.Cleanup(func() {
		_ = db.Callback().Update().Remove(callbackName)
	})

	body, err := common.Marshal(map[string]interface{}{
		"username":          user.Username,
		"display_name":      "After",
		"original_password": "OldPassword123",
		"password":          "NewPassword123",
	})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPut, "/api/user/self", bytes.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set("id", user.Id)

	UpdateSelf(ctx)

	var response map[string]interface{}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, false, response["success"])
	var stored model.User
	require.NoError(t, db.First(&stored, user.Id).Error)
	assert.Equal(t, "Before", stored.DisplayName)
	assert.True(t, stored.PasswordResetRequired)
	assert.True(t, common.ValidatePasswordAndHash("OldPassword123", stored.Password))
	assert.False(t, common.ValidatePasswordAndHash("NewPassword123", stored.Password))
}
