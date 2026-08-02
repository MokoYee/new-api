package controller

import (
	"encoding/base64"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	keyLookupLogLimit               = 100
	keyLookupMaxBillingExprByteSize = 64 << 10
)

var turnstileVerifyURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"
var turnstileHTTPClient = &http.Client{Timeout: 10 * time.Second}

type keyLookupRequest struct {
	Key       string `json:"key"`
	Turnstile string `json:"turnstile"`
}

type keyLookupTokenDTO struct {
	Name               string          `json:"name"`
	Key                string          `json:"key"`
	Status             int             `json:"status"`
	CreatedTime        int64           `json:"created_time"`
	AccessedTime       int64           `json:"accessed_time"`
	ExpiredTime        int64           `json:"expired_time"`
	RemainQuota        int             `json:"remain_quota"`
	UsedQuota          int             `json:"used_quota"`
	TotalQuota         int             `json:"total_quota"`
	UnlimitedQuota     bool            `json:"unlimited_quota"`
	ModelLimitsEnabled bool            `json:"model_limits_enabled"`
	ModelLimits        map[string]bool `json:"model_limits"`
	CurrentGroupRatio  *float64        `json:"current_group_ratio,omitempty"`
	HasSpecialRatio    bool            `json:"has_special_group_ratio"`
}

type keyLookupLogDTO struct {
	CreatedAt           int64                `json:"created_at"`
	Type                int                  `json:"type"`
	ModelName           string               `json:"model_name"`
	PromptTokens        int                  `json:"prompt_tokens"`
	CompletionTokens    int                  `json:"completion_tokens"`
	TotalTokens         int                  `json:"total_tokens"`
	CacheTokens         int                  `json:"cache_tokens"`
	CacheWriteTokens    int                  `json:"cache_write_tokens"`
	CacheWrite5m        int                  `json:"cache_write_5m_tokens"`
	CacheWrite1h        int                  `json:"cache_write_1h_tokens"`
	Quota               int                  `json:"quota"`
	UseTime             int                  `json:"use_time"`
	FirstResponseTimeMs *float64             `json:"first_response_time_ms,omitempty"`
	IsStream            bool                 `json:"is_stream"`
	Detail              string               `json:"detail"`
	RequestPath         string               `json:"request_path"`
	Pricing             *keyLookupPricingDTO `json:"pricing,omitempty"`
}

// keyLookupPricingDTO 只公开生成基础价格文案所需的历史快照。
type keyLookupPricingDTO struct {
	ModelRatio      *float64 `json:"model_ratio,omitempty"`
	CompletionRatio *float64 `json:"completion_ratio,omitempty"`
	ModelPrice      *float64 `json:"model_price,omitempty"`
	InputPrice      *float64 `json:"input_price,omitempty"`
	OutputPrice     *float64 `json:"output_price,omitempty"`
}

type keyLookupSummaryDTO struct {
	RequestCount     int   `json:"request_count"`
	PromptTokens     int   `json:"prompt_tokens"`
	CompletionTokens int   `json:"completion_tokens"`
	TotalTokens      int   `json:"total_tokens"`
	CacheTokens      int   `json:"cache_tokens"`
	CacheWriteTokens int   `json:"cache_write_tokens"`
	CacheWrite5m     int   `json:"cache_write_5m_tokens"`
	CacheWrite1h     int   `json:"cache_write_1h_tokens"`
	ConsumeQuota     int   `json:"consume_quota"`
	RefundQuota      int   `json:"refund_quota"`
	NetQuota         int   `json:"net_quota"`
	LatestAccessedAt int64 `json:"latest_accessed_at"`
}

type keyLookupResponse struct {
	Token   keyLookupTokenDTO   `json:"token"`
	Summary keyLookupSummaryDTO `json:"summary"`
	Logs    []keyLookupLogDTO   `json:"logs"`
}

type turnstileVerifyResponse struct {
	Success bool `json:"success"`
}

func verifyTurnstileOnce(c *gin.Context, token string) error {
	if !common.TurnstileCheckEnabled && !common.TurnstileKeyLookupEnabled {
		return errors.New("Turnstile 校验未启用")
	}
	if strings.TrimSpace(token) == "" {
		return errors.New("Turnstile token 为空")
	}
	if strings.TrimSpace(common.TurnstileSiteKey) == "" || strings.TrimSpace(common.TurnstileSecretKey) == "" {
		return errors.New("Turnstile 校验配置不完整")
	}

	rawRes, err := turnstileHTTPClient.PostForm(turnstileVerifyURL, url.Values{
		"secret":   {common.TurnstileSecretKey},
		"response": {token},
		"remoteip": {c.ClientIP()},
	})
	if err != nil {
		return err
	}
	defer rawRes.Body.Close()

	var res turnstileVerifyResponse
	if err := common.DecodeJson(rawRes.Body, &res); err != nil {
		return err
	}
	if !res.Success {
		return errors.New("Turnstile 校验失败，请刷新重试！")
	}
	return nil
}

func normalizeLookupKey(key string) string {
	key = strings.TrimSpace(key)
	fields := strings.Fields(key)
	if len(fields) == 2 && strings.EqualFold(fields[0], "Bearer") {
		key = fields[1]
	}
	key = strings.TrimSpace(key)
	key = strings.TrimPrefix(key, "sk-")
	return strings.TrimSpace(key)
}

func intFromLogOther(other map[string]interface{}, keys ...string) int {
	if other == nil {
		return 0
	}
	for _, key := range keys {
		value, ok := other[key]
		if !ok {
			continue
		}
		switch v := value.(type) {
		case int:
			return v
		case int64:
			return int(v)
		case float64:
			return int(v)
		case float32:
			return int(v)
		}
	}
	return 0
}

func stringFromLogOther(other map[string]interface{}, keys ...string) string {
	if other == nil {
		return ""
	}
	for _, key := range keys {
		value, ok := other[key]
		if !ok {
			continue
		}
		if s, ok := value.(string); ok {
			return s
		}
	}
	return ""
}

func numberFromLogOther(other map[string]interface{}, key string) *float64 {
	if other == nil {
		return nil
	}
	value, ok := other[key]
	if !ok {
		return nil
	}

	var number float64
	switch v := value.(type) {
	case int:
		number = float64(v)
	case int64:
		number = float64(v)
	case float64:
		number = v
	case float32:
		number = float64(v)
	default:
		return nil
	}
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return nil
	}
	return &number
}

func buildKeyLookupPricing(other map[string]interface{}) *keyLookupPricingDTO {
	if stringFromLogOther(other, "billing_mode") == "tiered_expr" {
		exprBase64 := strings.TrimSpace(stringFromLogOther(other, "expr_b64"))
		matchedTier := stringFromLogOther(other, "matched_tier")
		if exprBase64 != "" && base64.StdEncoding.DecodedLen(len(exprBase64)) <= keyLookupMaxBillingExprByteSize {
			exprBytes, err := base64.StdEncoding.DecodeString(exprBase64)
			if err == nil {
				prices, extractErr := billingexpr.ExtractMatchedTierTokenPrices(string(exprBytes), matchedTier)
				if extractErr == nil {
					pricing := keyLookupPricingDTO{}
					if prices.HasInputPrice {
						pricing.InputPrice = &prices.InputPrice
					}
					if prices.HasOutputPrice {
						pricing.OutputPrice = &prices.OutputPrice
					}
					return &pricing
				}
			}
		}
	}

	pricing := keyLookupPricingDTO{
		ModelRatio:      numberFromLogOther(other, "model_ratio"),
		CompletionRatio: numberFromLogOther(other, "completion_ratio"),
		ModelPrice:      numberFromLogOther(other, "model_price"),
	}
	if pricing == (keyLookupPricingDTO{}) {
		return nil
	}
	if pricing.ModelPrice == nil && (pricing.ModelRatio == nil || *pricing.ModelRatio <= 0) {
		return nil
	}
	return &pricing
}

func buildKeyLookupLog(log *model.Log) keyLookupLogDTO {
	other, _ := common.StrToMap(log.Other)
	cacheTokens := intFromLogOther(other, "cache_tokens")
	cacheWriteTokens := intFromLogOther(other, "cache_write_tokens", "cache_creation_tokens")
	cacheWrite5m := intFromLogOther(other, "cache_creation_tokens_5m")
	cacheWrite1h := intFromLogOther(other, "cache_creation_tokens_1h")
	requestPath := stringFromLogOther(other, "request_path")

	return keyLookupLogDTO{
		CreatedAt:           log.CreatedAt,
		Type:                log.Type,
		ModelName:           log.ModelName,
		PromptTokens:        log.PromptTokens,
		CompletionTokens:    log.CompletionTokens,
		TotalTokens:         log.PromptTokens + log.CompletionTokens,
		CacheTokens:         cacheTokens,
		CacheWriteTokens:    cacheWriteTokens,
		CacheWrite5m:        cacheWrite5m,
		CacheWrite1h:        cacheWrite1h,
		Quota:               log.Quota,
		UseTime:             log.UseTime,
		FirstResponseTimeMs: numberFromLogOther(other, "frt"),
		IsStream:            log.IsStream,
		Detail:              log.Content,
		RequestPath:         requestPath,
		Pricing:             buildKeyLookupPricing(other),
	}
}

func buildKeyLookupSummary(logs []*model.Log) keyLookupSummaryDTO {
	summary := keyLookupSummaryDTO{}
	for _, log := range logs {
		row := buildKeyLookupLog(log)
		if log.Type == model.LogTypeConsume {
			summary.RequestCount++
			summary.ConsumeQuota += log.Quota
			summary.PromptTokens += log.PromptTokens
			summary.CompletionTokens += log.CompletionTokens
			summary.TotalTokens += row.TotalTokens
			summary.CacheTokens += row.CacheTokens
			if row.CacheWrite5m > 0 || row.CacheWrite1h > 0 {
				summary.CacheWriteTokens += row.CacheWrite5m + row.CacheWrite1h
			} else {
				summary.CacheWriteTokens += row.CacheWriteTokens
			}
			summary.CacheWrite5m += row.CacheWrite5m
			summary.CacheWrite1h += row.CacheWrite1h
		}
		if log.Type == model.LogTypeRefund {
			summary.RefundQuota += log.Quota
		}
		if log.CreatedAt > summary.LatestAccessedAt {
			summary.LatestAccessedAt = log.CreatedAt
		}
	}
	summary.NetQuota = summary.ConsumeQuota - summary.RefundQuota
	return summary
}

func QueryKeyUsage(c *gin.Context) {
	var req keyLookupRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiError(c, err)
		return
	}

	if err := verifyTurnstileOnce(c, req.Turnstile); err != nil {
		common.ApiError(c, err)
		return
	}

	key := normalizeLookupKey(req.Key)
	if key == "" {
		common.ApiErrorMsg(c, "令牌不能为空")
		return
	}

	var token model.Token
	err := model.DB.Where(&model.Token{Key: key}).First(&token).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorMsg(c, "令牌不存在")
			return
		}
		common.ApiError(c, err)
		return
	}

	var logs []*model.Log
	if err := model.LOG_DB.Model(&model.Log{}).
		Where("token_id = ? AND type IN ?", token.Id, []int{model.LogTypeConsume, model.LogTypeRefund, model.LogTypeError}).
		Order("id desc").
		Limit(keyLookupLogLimit).
		Find(&logs).Error; err != nil {
		common.ApiError(c, err)
		return
	}

	items := make([]keyLookupLogDTO, 0, len(logs))
	for _, log := range logs {
		items = append(items, buildKeyLookupLog(log))
	}

	var currentGroupRatio *float64
	hasSpecialGroupRatio := false
	if token.Group != "auto" {
		user, err := model.GetUserCache(token.UserId)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		userGroup := user.Group
		usingGroup := token.Group
		if usingGroup == "" {
			usingGroup = userGroup
		}
		if usingGroup != "" {
			ratio, hasSpecialRatio := ratio_setting.GetGroupGroupRatio(userGroup, usingGroup)
			if !hasSpecialRatio {
				ratio = ratio_setting.GetGroupRatio(usingGroup)
			}
			hasSpecialGroupRatio = hasSpecialRatio
			currentGroupRatio = &ratio
		}
	}

	response := keyLookupResponse{
		Token: keyLookupTokenDTO{
			Name:               token.Name,
			Key:                token.GetMaskedKey(),
			Status:             token.Status,
			CreatedTime:        token.CreatedTime,
			AccessedTime:       token.AccessedTime,
			ExpiredTime:        token.ExpiredTime,
			RemainQuota:        token.RemainQuota,
			UsedQuota:          token.UsedQuota,
			TotalQuota:         token.RemainQuota + token.UsedQuota,
			UnlimitedQuota:     token.UnlimitedQuota,
			ModelLimitsEnabled: token.ModelLimitsEnabled,
			ModelLimits:        token.GetModelLimitsMap(),
			CurrentGroupRatio:  currentGroupRatio,
			HasSpecialRatio:    hasSpecialGroupRatio,
		},
		Summary: buildKeyLookupSummary(logs),
		Logs:    items,
	}
	common.ApiSuccess(c, response)
}
