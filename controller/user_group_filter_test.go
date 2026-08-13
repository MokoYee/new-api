package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type userGroupFilterResponse struct {
	Success bool `json:"success"`
	Data    struct {
		Items []*model.User `json:"items"`
		Total int           `json:"total"`
	} `json:"data"`
}

func TestSearchUsersBySpecialUsableGroup(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&[]model.User{
		{Id: 1, Username: "direct", Password: "password", Group: "gpt0.1", Status: common.UserStatusEnabled, AffCode: "aff-1"},
		{Id: 2, Username: "user-1", Password: "password", Group: "test-user-1", Status: common.UserStatusEnabled, AffCode: "aff-2"},
		{Id: 3, Username: "user-2", Password: "password", Group: "test-user-2", Status: common.UserStatusEnabled, AffCode: "aff-3"},
		{Id: 4, Username: "user-3", Password: "password", Group: "test-user-3", Status: common.UserStatusEnabled, AffCode: "aff-4"},
	}).Error)
	specialGroups := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{}`))
	originalRules := specialGroups.ReadAll()
	specialGroups.Clear()
	specialGroups.AddAll(map[string]map[string]string{
		"test-user-1": {"+:gpt0.1": "visible", "+:gpt0.2": "visible"},
		"test-user-2": {"+:gpt0.1": "visible"},
		"test-user-3": {"+:gpt0.1": "visible"},
	})
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		specialGroups.Clear()
		specialGroups.AddAll(originalRules)
	})

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/user/search?group=gpt0.1&group=gpt0.2&page_size=20", nil)
	SearchUsers(ctx)
	var response userGroupFilterResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	assert.Equal(t, 4, response.Data.Total)
	assert.Len(t, response.Data.Items, 4)
}

func TestSearchUsersByGloballyUsableGroup(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.Create(&[]model.User{
		{Id: 1, Username: "ordinary", Password: "password", Group: "ordinary-user", Status: common.UserStatusEnabled, AffCode: "aff-1"},
		{Id: 2, Username: "hidden", Password: "password", Group: "hidden-user", Status: common.UserStatusEnabled, AffCode: "aff-2"},
	}).Error)
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"shared":"visible"}`))
	specialGroups := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
	originalRules := specialGroups.ReadAll()
	specialGroups.Clear()
	specialGroups.AddAll(map[string]map[string]string{"hidden-user": {"-:shared": "hidden"}})
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		specialGroups.Clear()
		specialGroups.AddAll(originalRules)
	})

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/user/search?group=shared&page_size=20", nil)
	SearchUsers(ctx)
	var response userGroupFilterResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	assert.Equal(t, 1, response.Data.Total)
	require.Len(t, response.Data.Items, 1)
	assert.Equal(t, 1, response.Data.Items[0].Id)
}
