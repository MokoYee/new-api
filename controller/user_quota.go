package controller

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const maxQuotaAuditExchangeRate = 1_000_000

type quotaExchangeRateSnapshot struct {
	Amount       string `json:"amount"`
	Currency     string `json:"currency"`
	ExchangeRate string `json:"exchange_rate"`
	RateSource   string `json:"rate_source"`
}

func buildQuotaExchangeRateSnapshot(value int, manualRate *float64) (quotaExchangeRateSnapshot, error) {
	rate := operation_setting.USDExchangeRate
	source := "system_setting"
	if manualRate != nil {
		rate = *manualRate
		source = "manual"
		if math.IsNaN(rate) || math.IsInf(rate, 0) || rate <= 0 || rate > maxQuotaAuditExchangeRate {
			return quotaExchangeRateSnapshot{}, errors.New("invalid exchange rate snapshot")
		}
	} else if math.IsNaN(rate) || math.IsInf(rate, 0) || rate <= 0 {
		rate = 1
		source = "system_setting_fallback"
	}
	displayType := operation_setting.GetQuotaDisplayType()
	currency := displayType
	amount := decimal.NewFromInt(int64(value))
	if displayType != operation_setting.QuotaDisplayTypeTokens {
		if !isFinitePositive(common.QuotaPerUnit) {
			common.SysError("invalid quota per unit while building quota exchange rate snapshot")
		} else {
			quotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
			displayRate := operation_setting.GetUsdToCurrencyRate(rate)
			if !isFinitePositive(displayRate) {
				common.SysError("invalid display exchange rate while building quota exchange rate snapshot")
				displayRate = 1
			}
			amount = amount.Div(quotaPerUnit).Mul(decimal.NewFromFloat(displayRate))
		}
		if displayType == operation_setting.QuotaDisplayTypeCustom {
			currency = operation_setting.GetCurrencySymbol()
		}
	}
	return quotaExchangeRateSnapshot{
		Amount:       amount.String(),
		Currency:     currency,
		ExchangeRate: strconv.FormatFloat(rate, 'f', -1, 64),
		RateSource:   source,
	}, nil
}

func isFinitePositive(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value > 0
}

func manageUserQuota(c *gin.Context, req ManageRequest) {
	note := strings.TrimSpace(req.Note)
	if utf8.RuneCountInString(note) > manageUserQuotaNoteMaxRunes || strings.IndexFunc(note, unicode.IsControl) >= 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	// 汇率仅用于审计快照；额度事务始终以 req.Value 为唯一依据。
	exchangeRateSnapshot, err := buildQuotaExchangeRateSnapshot(req.Value, req.ExchangeRate)
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	action := "generic"
	params := model.AuditFields{
		"target_user_id":         req.Id,
		"mode":                   req.Mode,
		"requested_quota":        req.Value,
		"exchange_rate_snapshot": exchangeRateSnapshot,
	}
	switch req.Mode {
	case "add":
		action = "user.quota_add"
	case "subtract":
		action = "user.quota_subtract"
	case "override":
		action = "user.quota_override"
	default:
		params["action"] = "add_quota"
		params["method"] = c.Request.Method
		params["route"] = c.FullPath()
	}
	success := false
	defer func() {
		content := auditContentEN(action, params)
		if !success {
			// Failed requests have no committed balance changes to render.
			content = "Failed user quota adjustment"
		}
		model.RecordOperationAuditLog(req.Id, c.GetInt("role"), content, c.ClientIP(), action, params,
			auditOperatorInfo(c), &model.AuditRequestInfo{
				Method: c.Request.Method, Route: c.FullPath(), Status: c.Writer.Status(), Success: success,
			}, c)
		markAuditLogged(c)
	}()

	adjustment, err := model.AdjustUserQuota(req.Id, c.GetInt("role"), req.Mode, req.Value)
	if err != nil {
		switch {
		case errors.Is(err, model.ErrInvalidUserQuotaAdjustment):
			params["failure_reason"] = "invalid_parameters"
			if (req.Mode == "add" || req.Mode == "subtract") && req.Value <= 0 {
				common.ApiErrorI18n(c, i18n.MsgUserQuotaChangeZero)
			} else {
				common.ApiErrorI18n(c, i18n.MsgInvalidParams)
			}
		case errors.Is(err, model.ErrUserQuotaPermission):
			params["failure_reason"] = "permission_denied"
			common.ApiErrorI18n(c, i18n.MsgUserNoPermissionHigherLevel)
		case errors.Is(err, gorm.ErrRecordNotFound):
			params["failure_reason"] = "target_not_found"
			common.ApiErrorI18n(c, i18n.MsgUserNotExists)
		case errors.Is(err, model.ErrWalletQuotaLimitExceeded):
			params["failure_reason"] = "quota_limit_exceeded"
			common.ApiError(c, err)
		default:
			params["failure_reason"] = "database_error"
			common.ApiError(c, err)
		}
		return
	}

	params["target_username"] = adjustment.Username
	if note != "" {
		params["note"] = note
	}
	params["from"] = adjustment.Before
	params["to"] = adjustment.After
	if req.Mode != "override" {
		params["quota"] = req.Value
	}
	success = true
	c.JSON(http.StatusOK, gin.H{"success": true, "message": ""})
}
