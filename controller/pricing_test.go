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

type pricingControllerResponse struct {
	Success      bool               `json:"success"`
	Message      string             `json:"message"`
	Data         []model.Pricing    `json:"data"`
	GroupRatio   map[string]float64 `json:"group_ratio"`
	UsableGroup  map[string]string  `json:"usable_group"`
	AutoGroups   []string           `json:"auto_groups"`
	PricingToken string             `json:"pricing_version"`
}

func configurePricingControllerSettings(
	t *testing.T,
	userUsableGroups string,
	groupRatios string,
	groupGroupRatios string,
	autoGroups string,
	specialUsableGroups map[string]map[string]string,
) {
	t.Helper()

	originalUserUsableGroups := setting.UserUsableGroups2JSONString()
	originalGroupRatios := ratio_setting.GroupRatio2JSONString()
	originalGroupGroupRatios := ratio_setting.GroupGroupRatio2JSONString()
	originalAutoGroups := setting.AutoGroups2JsonString()
	specialGroupsSetting := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
	originalSpecialUsableGroups := specialGroupsSetting.ReadAll()

	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(userUsableGroups))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groupRatios))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(groupGroupRatios))
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(autoGroups))
	specialGroupsSetting.Clear()
	specialGroupsSetting.AddAll(specialUsableGroups)
	model.InvalidatePricingCache()

	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUserUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalGroupRatios))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(originalGroupGroupRatios))
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		specialGroupsSetting.Clear()
		specialGroupsSetting.AddAll(originalSpecialUsableGroups)
		model.InvalidatePricingCache()
	})
}

func insertPricingAbilities(t *testing.T, abilities ...model.Ability) {
	t.Helper()
	require.NoError(t, model.DB.Create(&abilities).Error)
	model.InvalidatePricingCache()
}

func performGetPricing(t *testing.T, userID any) pricingControllerResponse {
	t.Helper()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/pricing", nil)
	if userID != nil {
		ctx.Set("id", userID)
	}

	GetPricing(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	var response pricingControllerResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	return response
}

func pricingResponseByModel(pricing []model.Pricing) map[string]model.Pricing {
	result := make(map[string]model.Pricing, len(pricing))
	for _, item := range pricing {
		result[item.ModelName] = item
	}
	return result
}

func TestFilterPricingByUsableGroupsCopiesAndSanitizesGroups(t *testing.T) {
	source := []model.Pricing{
		{ModelName: "shared", EnableGroup: []string{"public", "private", "public"}},
		{ModelName: "private-only", EnableGroup: []string{"private"}},
		{ModelName: "wildcard", EnableGroup: []string{"all", "private"}},
		{ModelName: "auto-only", EnableGroup: []string{"auto"}},
	}
	originalGroups := make([][]string, len(source))
	for i := range source {
		originalGroups[i] = append([]string(nil), source[i].EnableGroup...)
	}

	filtered := filterPricingByUsableGroups(source, map[string]string{
		"public": "公共分组",
		"auto":   "自动分组",
	}, true)
	byModel := pricingResponseByModel(filtered)

	require.Len(t, filtered, 3)
	assert.Equal(t, []string{"public"}, byModel["shared"].EnableGroup)
	assert.Equal(t, []string{"public"}, byModel["wildcard"].EnableGroup)
	assert.Equal(t, []string{"auto"}, byModel["auto-only"].EnableGroup)
	assert.NotContains(t, byModel, "private-only")
	for i := range source {
		assert.Equal(t, originalGroups[i], source[i].EnableGroup)
	}

	filtered[0].EnableGroup[0] = "changed"
	assert.Equal(t, originalGroups[0], source[0].EnableGroup)
}

func TestFilterPricingByUsableGroupsRedactsAnonymousGroups(t *testing.T) {
	source := []model.Pricing{
		{ModelName: "public", EnableGroup: []string{"public", "private"}},
		{ModelName: "private", EnableGroup: []string{"private"}},
		{ModelName: "wildcard", EnableGroup: []string{"all"}},
	}

	filtered := filterPricingByUsableGroups(source, map[string]string{"public": "公共分组"}, false)
	byModel := pricingResponseByModel(filtered)

	require.Len(t, filtered, 2)
	assert.Empty(t, byModel["public"].EnableGroup)
	assert.Empty(t, byModel["wildcard"].EnableGroup)
	assert.NotContains(t, byModel, "private")
	assert.Equal(t, []string{"public", "private"}, source[0].EnableGroup)
	assert.Equal(t, []string{"all"}, source[2].EnableGroup)
}

func TestGetPricingAnonymousUsesPublicCatalogWithoutLeakingGroups(t *testing.T) {
	setupModelListControllerTestDB(t)
	configurePricingControllerSettings(
		t,
		`{"public":"公共分组","auto":"自动分组"}`,
		`{"public":1,"private":0.2}`,
		`{}`,
		`["public"]`,
		nil,
	)
	insertPricingAbilities(t,
		model.Ability{Group: "public", Model: "catalog-shared", ChannelId: 1, Enabled: true},
		model.Ability{Group: "private", Model: "catalog-shared", ChannelId: 2, Enabled: true},
		model.Ability{Group: "private", Model: "catalog-private", ChannelId: 3, Enabled: true},
		model.Ability{Group: "all", Model: "catalog-wildcard", ChannelId: 4, Enabled: true},
	)

	response := performGetPricing(t, nil)
	byModel := pricingResponseByModel(response.Data)

	require.True(t, response.Success)
	require.Len(t, response.Data, 2)
	assert.Contains(t, byModel, "catalog-shared")
	assert.Contains(t, byModel, "catalog-wildcard")
	assert.NotContains(t, byModel, "catalog-private")
	assert.Empty(t, byModel["catalog-shared"].EnableGroup)
	assert.Empty(t, byModel["catalog-wildcard"].EnableGroup)
	assert.Empty(t, response.GroupRatio)
	assert.Empty(t, response.UsableGroup)
	assert.Empty(t, response.AutoGroups)
}

func TestGetPricingAuthenticatedReturnsOnlyTokenSelectableGroups(t *testing.T) {
	setupModelListControllerTestDB(t)
	configurePricingControllerSettings(
		t,
		`{"public":"公共分组","auto":"自动分组","stale":"无倍率分组"}`,
		`{"public":1,"customer":0.4,"private":0.2}`,
		`{"customer":{"public":0.6}}`,
		`["public","customer","private","stale"]`,
		nil,
	)
	require.NoError(t, model.DB.Create(&model.User{
		Id:       2101,
		Username: "pricing-customer",
		Password: "password",
		Group:    "customer",
		Status:   common.UserStatusEnabled,
		AffCode:  "pricing-customer-aff",
	}).Error)
	insertPricingAbilities(t,
		model.Ability{Group: "public", Model: "catalog-shared", ChannelId: 1, Enabled: true},
		model.Ability{Group: "private", Model: "catalog-shared", ChannelId: 2, Enabled: true},
		model.Ability{Group: "customer", Model: "catalog-customer", ChannelId: 3, Enabled: true},
		model.Ability{Group: "private", Model: "catalog-private", ChannelId: 4, Enabled: true},
		model.Ability{Group: "all", Model: "catalog-wildcard", ChannelId: 5, Enabled: true},
	)

	response := performGetPricing(t, 2101)
	byModel := pricingResponseByModel(response.Data)

	require.True(t, response.Success)
	require.Len(t, response.Data, 3)
	assert.Equal(t, []string{"public"}, byModel["catalog-shared"].EnableGroup)
	assert.Equal(t, []string{"customer"}, byModel["catalog-customer"].EnableGroup)
	assert.Equal(t, []string{"customer", "public"}, byModel["catalog-wildcard"].EnableGroup)
	assert.NotContains(t, byModel, "catalog-private")
	assert.Equal(t, map[string]string{
		"auto":     "自动分组",
		"customer": "用户分组",
		"public":   "公共分组",
	}, response.UsableGroup)
	assert.Equal(t, map[string]float64{
		"customer": 0.4,
		"public":   0.6,
	}, response.GroupRatio)
	assert.ElementsMatch(t, []string{"public", "customer"}, response.AutoGroups)

	// 响应清洗不能改变全局定价缓存，否则不同用户会在一分钟缓存窗口内串组。
	cachedByModel := pricingResponseByModel(model.GetPricing())
	assert.ElementsMatch(t, []string{"public", "private"}, cachedByModel["catalog-shared"].EnableGroup)
	assert.Equal(t, []string{"all"}, cachedByModel["catalog-wildcard"].EnableGroup)
}

func TestGetPricingFailsClosedForInvalidAuthenticatedUser(t *testing.T) {
	tests := []struct {
		name   string
		userID any
		user   *model.User
	}{
		{name: "missing user", userID: 2201},
		{name: "invalid context id", userID: "2202"},
		{
			name:   "disabled user",
			userID: 2203,
			user: &model.User{
				Id:       2203,
				Username: "disabled-pricing-user",
				Password: "password",
				Group:    "public",
				Status:   common.UserStatusDisabled,
				AffCode:  "disabled-pricing-aff",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupModelListControllerTestDB(t)
			configurePricingControllerSettings(t, `{"public":"公共分组"}`, `{"public":1}`, `{}`, `[]`, nil)
			if tt.user != nil {
				require.NoError(t, model.DB.Create(tt.user).Error)
			}

			response := performGetPricing(t, tt.userID)

			assert.False(t, response.Success)
			assert.Empty(t, response.Data)
			assert.Empty(t, response.GroupRatio)
			assert.Empty(t, response.UsableGroup)
			assert.Empty(t, response.AutoGroups)
			assert.NotEmpty(t, response.Message)
		})
	}
}
