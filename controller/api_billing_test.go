package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	apidto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// 真实配置用于约束价格展开与最终扣费采用相同的分辨率及美元单价。
const (
	wan3APIBillingExpression      = `param("resolution") == "480p" ? tier("480p", fixed(param("duration") * 0.04411764705882353)) : param("resolution") == "720p" ? tier("720p", fixed(param("duration") * 0.08823529411764706)) : tier("1080p", fixed(param("duration") * 0.17647058823529413))`
	wan3PrimeAPIBillingExpression = `param("resolution") == "480p" ? tier("480p", fixed(param("duration") * 0.0661764705882353)) : param("resolution") == "720p" ? tier("720p", fixed(param("duration") * 0.1323529411764706)) : tier("1080p", fixed(param("duration") * 0.2647058823529412))`
)

// 权限测试同时覆盖管理员授权、即时撤销以及用户偏好写入不能自行提权。
func TestAPIBillingPermissionIsAdminManaged(t *testing.T) {
	db := setupUserUpdateControllerTestDB(t)
	user := model.User{Username: "api-billing-user", DisplayName: "Billing user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, db.Create(&user).Error)
	for _, enabled := range []bool{true, false} {
		_, response := performUserUpdate(t, map[string]any{"id": user.Id, "username": user.Username, "display_name": user.DisplayName, "group": "default", "api_billing_enabled": enabled})
		require.Equal(t, true, response["success"])
		actual, err := model.GetUserAPIBillingEnabled(user.Id)
		require.NoError(t, err)
		assert.Equal(t, enabled, actual)
		require.NoError(t, model.UpdateUserSetting(user.Id, dto.UserSetting{APIBillingEnabled: !enabled, Language: "en"}))
		actual, err = model.GetUserAPIBillingEnabled(user.Id)
		require.NoError(t, err)
		assert.Equal(t, enabled, actual)
	}
	require.NoError(t, db.Model(&user).Update("setting", `{"api_billing_enabled":true`).Error)
	enabled, err := model.GetUserAPIBillingEnabled(user.Id)
	require.Error(t, err)
	assert.False(t, enabled)
}

func TestAPIBillingModelsPreserveUnauthorizedResponse(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	withSelfUseModeDisabled(t)
	withTieredBillingConfig(t, map[string]string{"billing-contract-model": "tiered_expr"}, map[string]string{"billing-contract-model": `tier("base",p * 2 + c * 8)`})
	user := model.User{Username: "price-contract-user", Group: "default", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 42, Name: "pricing", Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Models: "billing-contract-model", Group: "default"}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "billing-contract-model", ChannelId: 42, Enabled: true}).Error)
	query := func(modelType int) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		ctx.Set("id", user.Id)
		ListModels(ctx, modelType)
		return recorder
	}
	model.GetPricing() // 显式初始化端点缓存，使前后比较只观察授权差异。
	original := query(constant.ChannelTypeOpenAI)
	assert.False(t, gjson.GetBytes(original.Body.Bytes(), "data.0.pricing_variants").Exists())
	user.SetSetting(dto.UserSetting{APIBillingEnabled: true})
	require.NoError(t, db.Model(&user).Update("setting", user.Setting).Error)
	enabled := query(constant.ChannelTypeOpenAI)
	require.Equal(t, "available", gjson.GetBytes(enabled.Body.Bytes(), "data.0.pricing_status").String())
	assert.Equal(t, "USD", gjson.GetBytes(enabled.Body.Bytes(), "data.0.pricing_variants.0.currency").String())
	assert.Equal(t, "billing-contract-model", gjson.GetBytes(enabled.Body.Bytes(), "data.0.model_name").String())
	assert.Equal(t, "per_million_tokens", gjson.GetBytes(enabled.Body.Bytes(), "data.0.pricing_policy_name").String())
	for _, path := range []string{"data.0.pricing", "data.0.rules", "data.0.expression"} {
		assert.False(t, gjson.GetBytes(enabled.Body.Bytes(), path).Exists(), path)
	}
	assert.NotContains(t, enabled.Body.String(), "tier(")
	assert.Equal(t, "private, no-store", enabled.Header().Get("Cache-Control"))
	assert.False(t, gjson.GetBytes(query(constant.ChannelTypeAnthropic).Body.Bytes(), "data.0.pricing_variants").Exists())
	user.SetSetting(dto.UserSetting{})
	require.NoError(t, db.Model(&user).Update("setting", user.Setting).Error)
	assert.JSONEq(t, original.Body.String(), query(constant.ChannelTypeOpenAI).Body.String())
}

// 模型列表必须完整提供两种 Wan 定价的三档折后秒价。
func TestAPIBillingWanModelsListResolutionPrices(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	withSelfUseModeDisabled(t)
	configurePricingControllerSettings(t, `{"default":"默认"}`, `{"default":0.65}`, `{}`, `[]`, nil)
	withTieredBillingConfig(t,
		map[string]string{"wan3.0-video": "tiered_expr", "wan3.0-video-prime": "tiered_expr"},
		map[string]string{"wan3.0-video": wan3APIBillingExpression, "wan3.0-video-prime": wan3PrimeAPIBillingExpression})
	user := model.User{Username: "wan-pricing-user", Group: "default", Status: common.UserStatusEnabled}
	user.SetSetting(dto.UserSetting{APIBillingEnabled: true})
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 42, Name: "wan", Type: constant.ChannelTypeAli, Status: common.ChannelStatusEnabled, Models: "wan3.0-video,wan3.0-video-prime", Group: "default"}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "default", Model: "wan3.0-video", ChannelId: 42, Enabled: true},
		{Group: "default", Model: "wan3.0-video-prime", ChannelId: 42, Enabled: true},
	}).Error)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	ctx.Set("id", user.Id)
	ListModels(ctx, constant.ChannelTypeOpenAI)
	require.Equal(t, http.StatusOK, recorder.Code)
	models := gjson.GetBytes(recorder.Body.Bytes(), "data").Array()
	require.Len(t, models, 2)
	for _, entry := range models {
		require.Equal(t, "available", entry.Get("pricing_status").String())
		assert.Equal(t, "per_second", entry.Get("pricing_policy_name").String())
		variants := entry.Get("pricing_variants").Array()
		require.Len(t, variants, 3)
		rates := map[string]float64{"480p": 0.04411764705882353, "720p": 0.08823529411764706, "1080p": 0.17647058823529413}
		if entry.Get("id").String() == "wan3.0-video-prime" {
			rates = map[string]float64{"480p": 0.0661764705882353, "720p": 0.1323529411764706, "1080p": 0.2647058823529412}
		}
		for _, variant := range variants {
			resolution := variant.Get("resolution").String()
			require.Contains(t, rates, resolution)
			assert.Equal(t, resolution+"_no_ref", variant.Get("key").String())
			assert.Equal(t, "seconds", variant.Get("usage_field").String())
			assert.Equal(t, "second", variant.Get("unit").String())
			assert.InDelta(t, rates[resolution]*0.65, variant.Get("effective_price").Float(), 1e-12)
			delete(rates, resolution)
		}
		assert.Empty(t, rates)
	}
	assert.NotContains(t, recorder.Body.String(), "param(")
}

// 静态展开必须覆盖真实折扣、按秒/百万 Token 单位、零价及条件回退。
func TestAPIBillingPricesRespectUnitsAndConditions(t *testing.T) {
	oldRatio := ratio_setting.GroupRatio2JSONString()
	oldSpecial := ratio_setting.GroupGroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatio))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(oldSpecial))
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"retail":1,"discount":0.8}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{"vip":{"discount":0.6}}`))
	cases := []struct {
		name, expression, unit string
		schema                 map[string]jsplugin.UsageFieldSchema
		want                   []float64
		status                 string
	}{
		{name: "per second", expression: `tier("720p",u("seconds") * 0.4)`, unit: "second", schema: map[string]jsplugin.UsageFieldSchema{"seconds": {Unit: "second"}}, want: []float64{0.24}, status: "available"},
		{name: "per million tokens", expression: `tier("720p",u("tokens") * 9.8 / 1000000)`, unit: "million_tokens", schema: map[string]jsplugin.UsageFieldSchema{"tokens": {Unit: "token"}}, want: []float64{5.88}, status: "available"},
		{name: "reference video", expression: `param("input_has_video") ? tier("reference",c * 6) : tier("plain",c * 10)`, unit: "million_tokens", want: []float64{6, 3.6}, status: "available"},
		{name: "free request", expression: `tier("free",fixed(0))`, unit: "request", want: []float64{0}, status: "available"},
		{name: "fixed task cost without usage", expression: `tier("request",0.1)`, unit: "request", schema: map[string]jsplugin.UsageFieldSchema{}, want: []float64{0.06}, status: "available"},
		{name: "nonlinear fallback", expression: `tier("dynamic",c * c)`, status: "unavailable"},
		{name: "numeric context threshold", expression: `len > 100 ? tier("long",c * 4) : tier("short",c * 2)`, status: "unavailable"},
		{name: "conflicting fallback label", expression: `param("resolution") == "720p" ? tier("720p",c * 4) : tier("720p",c * 2)`, status: "unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pricing := model.Pricing{ModelName: "test-video", EnableGroup: []string{"discount"}, BillingMode: "tiered_expr", BillingExpr: tc.expression, BillingUsageSchema: tc.schema}
			result := service.BuildAPIModelPricing(pricing, "vip", []string{"discount"})
			require.Equal(t, tc.status, result.Status)
			require.Len(t, result.PricingVariants, len(tc.want))
			for i, want := range tc.want {
				assert.InDelta(t, want, result.PricingVariants[i].EffectivePrice, 1e-9)
				assert.Equal(t, tc.unit, result.PricingVariants[i].Unit)
			}
			if tc.name == "reference video" {
				require.NotNil(t, result.PricingVariants[0].WithReference)
				assert.False(t, *result.PricingVariants[0].WithReference)
				assert.True(t, *result.PricingVariants[1].WithReference)
			}
			assert.Equal(t, tc.expression, pricing.BillingExpr)
			body, err := common.Marshal(result)
			require.NoError(t, err)
			assert.NotContains(t, string(body), "expression")
			assert.NotContains(t, string(body), tc.expression)
			assert.False(t, gjson.GetBytes(body, "rules").Exists())
		})
	}
	// 用户配置的原生表达式按输出 Token 计价；插件枚举不能覆盖原生参考视频条件。
	seedanceExpression := `param("resolution") == "1080p" ? (param("input_has_video") == true ? tier("1080p_video_input", c * 6.764705882352941) : tier("1080p_image_text_input", c * 11.323529411764707)) : param("input_has_video") == true ? tier("480p_720p_video_input", c * 6.176470588235294) : tier("480p_720p_image_text_input", c * 10.294117647058824)`
	// 价格矩阵直接返回业务变体，单位由实际计价用量决定。
	matrices := []struct {
		name, expression string
		schema           map[string]jsplugin.UsageFieldSchema
		want             map[string]float64
		unit             string
		usageField       string
	}{
		{
			name: "seedance native token matrix with plugin metadata", expression: seedanceExpression,
			schema: map[string]jsplugin.UsageFieldSchema{
				"tokens": {Unit: "token"}, "resolution": {Enum: []string{"480p", "720p", "1080p", "4k"}}, "video_input": {Enum: []string{"none", "video"}},
			},
			want: map[string]float64{
				"480p_no_ref": 10.294117647058824 * 0.6, "480p_with_ref": 6.176470588235294 * 0.6,
				"720p_no_ref": 10.294117647058824 * 0.6, "720p_with_ref": 6.176470588235294 * 0.6,
				"1080p_no_ref": 11.323529411764707 * 0.6, "1080p_with_ref": 6.764705882352941 * 0.6,
				"4k_no_ref": 10.294117647058824 * 0.6, "4k_with_ref": 6.176470588235294 * 0.6,
			},
			unit: "million_tokens", usageField: "output_tokens",
		},
		{
			// 缺少分辨率枚举时忠实保留非 1080p 的默认规则，不由档位名称推测能力。
			name: "seedance native token fallback", expression: seedanceExpression,
			want: map[string]float64{
				"default_no_ref": 10.294117647058824 * 0.6, "default_with_ref": 6.176470588235294 * 0.6,
				"1080p_no_ref": 11.323529411764707 * 0.6, "1080p_with_ref": 6.764705882352941 * 0.6,
			},
			unit: "million_tokens", usageField: "output_tokens",
		},
		{
			name:       "native per-second resolution matrix",
			expression: `param("resolution") == "720p" ? tier("720p", fixed(param("duration") * 0.12)) : tier("1080p", fixed(param("duration") * 0.18))`,
			want:       map[string]float64{"720p_no_ref": 0.072, "1080p_no_ref": 0.108}, unit: "second",
		},
		{
			// 原生计费会把分辨率转为小写，插件元数据的大写枚举不能改变实际命中档位。
			name:       "wan3 native with uppercase metadata",
			expression: wan3APIBillingExpression,
			schema:     map[string]jsplugin.UsageFieldSchema{"seconds": {Unit: "second"}, "resolution": {Enum: []string{"480P", "720P", "1080P"}}},
			want:       map[string]float64{"480p_no_ref": 0.04411764705882353 * 0.6, "720p_no_ref": 0.08823529411764706 * 0.6, "1080p_no_ref": 0.17647058823529413 * 0.6},
			unit:       "second", usageField: "seconds",
		},
		{
			name:       "wan3 prime native with uppercase metadata",
			expression: wan3PrimeAPIBillingExpression,
			schema:     map[string]jsplugin.UsageFieldSchema{"seconds": {Unit: "second"}, "resolution": {Enum: []string{"480P", "720P", "1080P"}}},
			want:       map[string]float64{"480p_no_ref": 0.0661764705882353 * 0.6, "720p_no_ref": 0.1323529411764706 * 0.6, "1080p_no_ref": 0.2647058823529412 * 0.6},
			unit:       "second", usageField: "seconds",
		},
		{
			// 插件用量字符串仍按声明值精确比较，不能一并改成忽略大小写。
			name:       "plugin uppercase resolution remains case sensitive",
			expression: `u("resolution") == "480p" ? tier("lower", u("seconds") * 10) : tier("upper", u("seconds") * 0.2)`,
			schema:     map[string]jsplugin.UsageFieldSchema{"seconds": {Unit: "second"}, "resolution": {Enum: []string{"480P"}}},
			want:       map[string]float64{"480P_no_ref": 0.12}, unit: "second", usageField: "seconds",
		},
		{
			// 非按秒视频的原生请求参数同样不能被本次 Wan 修复改变语义。
			name:       "other native resolution remains case sensitive",
			expression: `param("resolution") == "480P" ? tier("upper", c * 0.2) : tier("lower", c * 10)`,
			schema:     map[string]jsplugin.UsageFieldSchema{"resolution": {Enum: []string{"480P"}}},
			want:       map[string]float64{"480P_no_ref": 0.12}, unit: "million_tokens", usageField: "output_tokens",
		},
		{
			name:       "native token reference matrix",
			expression: `param("resolution") == "720p" ? (param("input_has_video") == true ? tier("ref720", c * 6) : tier("plain720", c * 10)) : (param("input_has_video") == true ? tier("ref1080", c * 9) : tier("plain1080", c * 15))`,
			schema:     map[string]jsplugin.UsageFieldSchema{"resolution": {Enum: []string{"720p", "1080p"}}},
			want:       map[string]float64{"720p_no_ref": 6, "720p_with_ref": 3.6, "1080p_no_ref": 9, "1080p_with_ref": 5.4}, unit: "million_tokens",
		},
		{
			name:       "plugin token reference matrix",
			expression: `u("video_input") == "video" ? tier("ref", u("tokens") * 6.3 / 1000000) : tier("plain", u("tokens") * 10.53 / 1000000)`,
			schema:     map[string]jsplugin.UsageFieldSchema{"tokens": {Unit: "token"}, "resolution": {Enum: []string{"720p", "1080p"}}, "video_input": {Enum: []string{"none", "video"}}},
			want:       map[string]float64{"720p_no_ref": 6.318, "720p_with_ref": 3.78, "1080p_no_ref": 6.318, "1080p_with_ref": 3.78}, unit: "million_tokens",
		},
		{
			// 字符串 true 与布尔 true 不相等，两种参考输入都应走相同默认价。
			name:       "typed reference condition",
			expression: `param("input_has_video") == "true" ? tier("wrong", c * 100) : tier("base", c * 10)`,
			schema:     map[string]jsplugin.UsageFieldSchema{"resolution": {Enum: []string{"720p"}}},
			want:       map[string]float64{"720p_no_ref": 6, "720p_with_ref": 6}, unit: "million_tokens",
		},
		{
			name:       "audio variants",
			expression: `param("generate_audio") ? tier("sound", u("seconds") * 0.2) : tier("silent", u("seconds") * 0.1)`,
			schema:     map[string]jsplugin.UsageFieldSchema{"seconds": {Unit: "second"}, "resolution": {Enum: []string{"720p"}}},
			want:       map[string]float64{"720p_no_ref_with_audio": 0.12, "720p_no_ref_no_audio": 0.06}, unit: "second",
		},
	}
	for _, tc := range matrices {
		t.Run(tc.name, func(t *testing.T) {
			originalSchema, err := common.Marshal(tc.schema)
			require.NoError(t, err)
			result := service.BuildAPIModelPricing(model.Pricing{ModelName: "video-contract", EnableGroup: []string{"discount"}, BillingMode: "tiered_expr", BillingExpr: tc.expression, BillingUsageSchema: tc.schema}, "vip", []string{"discount"})
			require.Equal(t, "available", result.Status)
			require.Len(t, result.PricingVariants, len(tc.want))
			for _, variant := range result.PricingVariants {
				want, exists := tc.want[variant.Key]
				require.True(t, exists, "unexpected variant %s", variant.Key)
				assert.InDelta(t, want, variant.EffectivePrice, 1e-9)
				assert.Equal(t, tc.unit, variant.Unit)
				assert.Equal(t, "USD", variant.Currency)
				assert.Equal(t, "discount", variant.Group)
				if tc.usageField != "" {
					assert.Equal(t, tc.usageField, variant.UsageField)
				}
				if variant.Resolution == "default" {
					assert.Equal(t, []string{"1080p"}, variant.ExcludedResolutions)
				}
				assert.NotEmpty(t, variant.Resolution)
				require.NotNil(t, variant.WithReference)
				assert.Empty(t, variant.Conditions)
			}
			body, err := common.Marshal(result)
			require.NoError(t, err)
			assert.NotContains(t, string(body), "expression")
			assert.NotContains(t, string(body), "param(")
			assert.NotContains(t, string(body), "official_price")
			actualSchema, err := common.Marshal(tc.schema)
			require.NoError(t, err)
			assert.JSONEq(t, string(originalSchema), string(actualSchema))
		})
	}
	// 旧倍率模式的音频输出单价必须包含音频输入倍率，不能少乘一次倍率。
	audioInputRatio, audioOutputRatio := 3.0, 4.0
	legacy := service.BuildAPIModelPricing(model.Pricing{
		ModelName: "legacy-audio", EnableGroup: []string{"discount"}, ModelRatio: 1, CompletionRatio: 2,
		AudioRatio: &audioInputRatio, AudioCompletionRatio: &audioOutputRatio,
	}, "vip", []string{"discount"})
	prices := make(map[string]float64)
	for _, variant := range legacy.PricingVariants {
		prices[variant.UsageField] = variant.EffectivePrice
	}
	assert.InDelta(t, 1e6/common.QuotaPerUnit*0.6, prices["input_tokens"], 1e-9)
	assert.InDelta(t, 1e6/common.QuotaPerUnit*2*0.6, prices["output_tokens"], 1e-9)
	assert.InDelta(t, 1e6/common.QuotaPerUnit*3*4*0.6, prices["audio_output_tokens"], 1e-9)
}

// 结算信息是可选扩展，缺少凭据仍正常返回任务详情，不能把预扣或缺失值当最终费用。
func TestAPIBillingArkQueryOnlyIncludesConfirmedCharges(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.VolcArkTaskDeletion{}, &model.Token{}, &model.Log{}, &model.SeedanceTaskLog{}))
	user := model.User{Username: "ark-billing-user", Group: "default", Status: common.UserStatusEnabled, Quota: 10000}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&model.Token{Id: 77, UserId: user.Id, Key: "billing-test-token", Status: common.TokenStatusEnabled, RemainQuota: 10000}).Error)
	task := model.Task{TaskID: "cgt-billing-contract", UserId: user.Id, Status: model.TaskStatusSuccess, Quota: 900, CreatedAt: time.Now().Unix(), Data: []byte(`{"usage":{"total_tokens":41550,"completion_tokens":41550}}`), PrivateData: model.TaskPrivateData{TokenId: 77, ResultURL: "https://example.com/video.mp4", VolcArkContext: &model.VolcArkTaskContext{}}}
	require.NoError(t, db.Create(&task).Error)
	query := func(tokenID int) (*httptest.ResponseRecorder, *apidto.TaskError) {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/ark/api/v3/contents/generations/tasks/"+task.TaskID, nil)
		ctx.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
		ctx.Set("id", user.Id)
		ctx.Set("token_id", tokenID)
		err := relay.RelayTaskFetch(ctx, relayconstant.RelayModeVideoFetchByID)
		return recorder, err
	}
	original, taskErr := query(77)
	require.Nil(t, taskErr)
	assert.False(t, gjson.GetBytes(original.Body.Bytes(), "quota").Exists())
	user.SetSetting(dto.UserSetting{APIBillingEnabled: true})
	require.NoError(t, db.Model(&user).Update("setting", user.Setting).Error)
	// 历史任务无论是否残留预扣，都应完整返回详情，缺少凭据不能虚报零费用。
	for _, quota := range []int{900, 0} {
		require.NoError(t, db.Model(&task).UpdateColumn("quota", quota).Error)
		pending, taskErr := query(77)
		require.Nil(t, taskErr)
		assert.Equal(t, http.StatusOK, pending.Code)
		assert.JSONEq(t, original.Body.String(), pending.Body.String())
		assert.Equal(t, "succeeded", gjson.GetBytes(pending.Body.Bytes(), "status").String())
		assert.Equal(t, "https://example.com/video.mp4", gjson.GetBytes(pending.Body.Bytes(), "content.video_url").String())
		assert.Equal(t, int64(41550), gjson.GetBytes(pending.Body.Bytes(), "usage.total_tokens").Int())
		assert.Empty(t, pending.Header().Get("Retry-After"))
		for _, field := range []string{"quota", "cost_usd", "quota_per_unit"} {
			assert.False(t, gjson.GetBytes(pending.Body.Bytes(), field).Exists(), field)
		}
	}
	require.NoError(t, db.Model(&task).UpdateColumn("quota", 900).Error)
	task.Quota = 900
	// 与实际额度相同也必须落凭据，不能只有差额非零才发布结算。
	service.RecalculateTaskQuota(context.Background(), &task, 900, "exact reservation")
	completed, taskErr := query(77)
	require.Nil(t, taskErr)
	assert.Equal(t, int64(900), gjson.GetBytes(completed.Body.Bytes(), "quota").Int())
	assert.InDelta(t, 900/common.QuotaPerUnit, gjson.GetBytes(completed.Body.Bytes(), "cost_usd").Float(), 1e-12)
	assert.Equal(t, int64(41550), gjson.GetBytes(completed.Body.Bytes(), "usage.total_tokens").Int())
	// 结算凭据重复发布必须幂等，不依赖 MySQL 对相同 UPDATE 的行数语义。
	require.NoError(t, task.UpdateSettledQuota(common.QuotaPerUnit))
	service.RecalculateTaskQuota(context.Background(), &task, 700, "actual usage lower than reservation")
	adjusted, taskErr := query(77)
	require.Nil(t, taskErr)
	assert.Equal(t, int64(700), gjson.GetBytes(adjusted.Body.Bytes(), "quota").Int())
	assert.InDelta(t, 700/common.QuotaPerUnit, gjson.GetBytes(adjusted.Body.Bytes(), "cost_usd").Float(), 1e-12)
	_, taskErr = query(78)
	require.NotNil(t, taskErr)
	assert.Equal(t, http.StatusNotFound, taskErr.StatusCode)
	// 失败态即使残留预扣，也不能虚报零扣费；退款成功后才返回显式零值。
	task.Status = model.TaskStatusFailure
	task.PrivateData.BillingSettlement = nil
	require.NoError(t, db.Model(&task).Updates(map[string]any{"status": task.Status, "private_data": task.PrivateData}).Error)
	pendingRefund, taskErr := query(77)
	require.Nil(t, taskErr)
	assert.Equal(t, http.StatusOK, pendingRefund.Code)
	assert.Equal(t, "failed", gjson.GetBytes(pendingRefund.Body.Bytes(), "status").String())
	for _, field := range []string{"quota", "cost_usd", "quota_per_unit"} {
		assert.False(t, gjson.GetBytes(pendingRefund.Body.Bytes(), field).Exists(), field)
	}
	require.True(t, service.RefundTaskQuota(context.Background(), &task, "cancelled"))
	refunded, taskErr := query(77)
	require.Nil(t, taskErr)
	require.True(t, gjson.GetBytes(refunded.Body.Bytes(), "quota").Exists())
	assert.Zero(t, gjson.GetBytes(refunded.Body.Bytes(), "quota").Int())
	require.True(t, gjson.GetBytes(refunded.Body.Bytes(), "cost_usd").Exists())
	assert.Zero(t, gjson.GetBytes(refunded.Body.Bytes(), "cost_usd").Float())
	user.SetSetting(dto.UserSetting{})
	require.NoError(t, db.Model(&user).Update("setting", user.Setting).Error)
	revoked, taskErr := query(77)
	require.Nil(t, taskErr)
	assert.False(t, gjson.GetBytes(revoked.Body.Bytes(), "quota").Exists())
}

// Wan 查询复用冻结价格和结算凭据；请求的预估秒数不能冒充上游最终用量。
func TestAPIBillingWanQueryUsesSettledDurationCharges(t *testing.T) {
	for _, unchanged := range []bool{true, false} {
		t.Run(map[bool]string{true: "exact reservation", false: "refund difference"}[unchanged], func(t *testing.T) {
			db := setupModelListControllerTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.Task{}, &model.Token{}, &model.Log{}, &model.SeedanceTaskLog{}))
			user := model.User{Username: "wan-billing-user", Group: "default", Status: common.UserStatusEnabled, Quota: 1000000}
			require.NoError(t, db.Create(&user).Error)
			require.NoError(t, db.Create(&model.Token{Id: 77, UserId: user.Id, Key: "wan-test-token", Status: common.TokenStatusEnabled, RemainQuota: 1000000}).Error)
			actualQuota := common.QuotaRound(11.5 * 0.08823529411764706 * 0.65 * common.QuotaPerUnit)
			reservation := actualQuota
			if !unchanged {
				reservation += 1000
			}
			inputHasVideo := true
			task := model.Task{
				TaskID: "wan-billing-contract", UserId: user.Id, Status: model.TaskStatusSuccess, Quota: reservation,
				Platform: constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeAli)), Properties: model.Properties{OriginModelName: "wan3.0-video"},
				Data: []byte(`{"output":{"task_status":"SUCCEEDED","video_url":"https://example.com/wan.mp4"},"usage":{"duration":11.5,"sr":720,"input_video_duration":3.5,"output_video_duration":8}}`),
				PrivateData: model.TaskPrivateData{TokenId: 77, ResultURL: "https://example.com/wan.mp4", BillingContext: &model.TaskBillingContext{
					BillingUsageType: relaycommon.TaskBillingUsageTypeVideoDuration, Resolution: "1080p", Duration: 30, InputHasVideo: &inputHasVideo,
					TieredBillingSnapshot: &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: wan3APIBillingExpression, ExprVersion: 1, GroupRatio: 0.65, QuotaPerUnit: common.QuotaPerUnit},
				}},
			}
			require.NoError(t, db.Create(&task).Error)
			// 之后修改运营分组折扣也不能改变已创建任务的冻结结算价格。
			oldRatios := ratio_setting.GroupRatio2JSONString()
			t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios)) })
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":0.1}`))
			query := func(tokenID int) (*httptest.ResponseRecorder, *apidto.TaskError) {
				recorder := httptest.NewRecorder()
				ctx, _ := gin.CreateTestContext(recorder)
				ctx.Request = httptest.NewRequest(http.MethodGet, "/api/v3/contents/generations/tasks/"+task.TaskID, nil)
				ctx.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
				ctx.Set("id", user.Id)
				ctx.Set("token_id", tokenID)
				return recorder, relay.RelayTaskFetch(ctx, relayconstant.RelayModeVideoFetchByID)
			}
			original, taskErr := query(77)
			require.Nil(t, taskErr)
			assert.False(t, gjson.GetBytes(original.Body.Bytes(), "quota").Exists())
			assert.True(t, gjson.GetBytes(original.Body.Bytes(), "usage").Type == gjson.Null)
			user.SetSetting(dto.UserSetting{APIBillingEnabled: true})
			require.NoError(t, db.Model(&user).Update("setting", user.Setting).Error)
			historical, taskErr := query(77)
			require.Nil(t, taskErr)
			assert.JSONEq(t, original.Body.String(), historical.Body.String())
			service.RecalculateTaskQuotaByVideoUsage(context.Background(), &task, &relaycommon.TaskInfo{BillingResolution: "720p"})
			missingUsage, taskErr := query(77)
			require.Nil(t, taskErr)
			assert.JSONEq(t, original.Body.String(), missingUsage.Body.String())
			service.RecalculateTaskQuotaByVideoUsage(context.Background(), &task, &relaycommon.TaskInfo{BillingDuration: 11.5, BillingResolution: "720p"})
			completed, taskErr := query(77)
			require.Nil(t, taskErr)
			require.True(t, gjson.GetBytes(completed.Body.Bytes(), "quota").Exists())
			assert.Equal(t, int64(actualQuota), gjson.GetBytes(completed.Body.Bytes(), "quota").Int())
			assert.InDelta(t, float64(actualQuota)/common.QuotaPerUnit, gjson.GetBytes(completed.Body.Bytes(), "cost_usd").Float(), 1e-12)
			assert.Equal(t, common.QuotaPerUnit, gjson.GetBytes(completed.Body.Bytes(), "quota_per_unit").Float())
			assert.Equal(t, 11.5, gjson.GetBytes(completed.Body.Bytes(), "usage.seconds").Float())
			assert.Equal(t, "720p", gjson.GetBytes(completed.Body.Bytes(), "usage.resolution").String())
			assert.Equal(t, 3.5, gjson.GetBytes(completed.Body.Bytes(), "usage.input_video_seconds").Float())
			assert.Equal(t, float64(8), gjson.GetBytes(completed.Body.Bytes(), "usage.output_video_seconds").Float())
			assert.False(t, gjson.GetBytes(completed.Body.Bytes(), "usage.total_tokens").Exists())
			assert.Equal(t, "private, no-store", completed.Header().Get("Cache-Control"))
			var persisted model.Task
			require.NoError(t, db.First(&persisted, task.ID).Error)
			require.NotNil(t, persisted.PrivateData.BillingContext)
			assert.Equal(t, 30, persisted.PrivateData.BillingContext.Duration)
			assert.Equal(t, "1080p", persisted.PrivateData.BillingContext.Resolution)
			require.NotNil(t, persisted.PrivateData.BillingContext.TieredBillingSnapshot)
			assert.Equal(t, 0.65, persisted.PrivateData.BillingContext.TieredBillingSnapshot.GroupRatio)
			user.SetSetting(dto.UserSetting{})
			require.NoError(t, db.Model(&user).Update("setting", user.Setting).Error)
			unauthorized, taskErr := query(77)
			require.Nil(t, taskErr)
			assert.JSONEq(t, original.Body.String(), unauthorized.Body.String())
			user.SetSetting(dto.UserSetting{APIBillingEnabled: true})
			require.NoError(t, db.Model(&user).Update("setting", user.Setting).Error)
			// 错 Token 继续拒绝，不能因为授权金额查询扩大任务可见范围。
			_, taskErr = query(78)
			require.NotNil(t, taskErr)
			// 退款前不能暴露旧结算金额；实际退款完成后明确返回零费用。
			task.Status = model.TaskStatusFailure
			require.NoError(t, db.Model(&task).Update("status", task.Status).Error)
			failed, taskErr := query(77)
			require.Nil(t, taskErr)
			assert.False(t, gjson.GetBytes(failed.Body.Bytes(), "quota").Exists())
			require.True(t, service.RefundTaskQuota(context.Background(), &task, "failed"))
			refunded, taskErr := query(77)
			require.Nil(t, taskErr)
			require.True(t, gjson.GetBytes(refunded.Body.Bytes(), "quota").Exists())
			assert.Zero(t, gjson.GetBytes(refunded.Body.Bytes(), "quota").Int())
			assert.Zero(t, gjson.GetBytes(refunded.Body.Bytes(), "cost_usd").Float())
			// 零额度退款重试仍能幂等发布凭据，不再次改变资金。
			require.True(t, service.RefundTaskQuota(context.Background(), &task, "already refunded"))
			refundedAgain, taskErr := query(77)
			require.Nil(t, taskErr)
			assert.JSONEq(t, refunded.Body.String(), refundedAgain.Body.String())
			user.SetSetting(dto.UserSetting{})
			require.NoError(t, db.Model(&user).Update("setting", user.Setting).Error)
			revoked, taskErr := query(77)
			require.Nil(t, taskErr)
			assert.False(t, gjson.GetBytes(revoked.Body.Bytes(), "quota").Exists())
		})
	}
}
