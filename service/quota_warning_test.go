package service

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQuotaWarningAmountUsesCurrentSystemCurrency(t *testing.T) {
	general := operation_setting.GetGeneralSetting()
	originalDisplayType := general.QuotaDisplayType
	originalCustomRate := general.CustomCurrencyExchangeRate
	originalUSDExchangeRate := operation_setting.USDExchangeRate
	originalQuotaPerUnit := common.QuotaPerUnit
	t.Cleanup(func() {
		general.QuotaDisplayType = originalDisplayType
		general.CustomCurrencyExchangeRate = originalCustomRate
		operation_setting.USDExchangeRate = originalUSDExchangeRate
		common.QuotaPerUnit = originalQuotaPerUnit
	})

	common.QuotaPerUnit = 500_000
	operation_setting.USDExchangeRate = 6.8
	general.CustomCurrencyExchangeRate = 0.8
	tests := []struct {
		name        string
		displayType string
		amount      float64
	}{
		{name: "USD", displayType: operation_setting.QuotaDisplayTypeUSD, amount: 1},
		{name: "CNY", displayType: operation_setting.QuotaDisplayTypeCNY, amount: 6.8},
		{name: "custom currency", displayType: operation_setting.QuotaDisplayTypeCustom, amount: 0.8},
		{name: "tokens", displayType: operation_setting.QuotaDisplayTypeTokens, amount: 500_000},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			general.QuotaDisplayType = test.displayType
			quota, err := QuotaWarningAmountToQuota(test.amount)
			require.NoError(t, err)
			assert.Equal(t, 500_000, quota)
		})
	}
}

func TestQuotaWarningThresholdUsesSystemCurrencyAmount(t *testing.T) {
	originalQuotaPerUnit := common.QuotaPerUnit
	originalDisplayType := operation_setting.GetGeneralSetting().QuotaDisplayType
	t.Cleanup(func() {
		common.QuotaPerUnit = originalQuotaPerUnit
		operation_setting.GetGeneralSetting().QuotaDisplayType = originalDisplayType
	})
	common.QuotaPerUnit = 500_000
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD

	threshold := quotaWarningThresholdInQuota(dto.UserSetting{QuotaWarningThreshold: 1})
	assert.Equal(t, 500_000, threshold)
}

func TestQuotaWarningTemplatesFollowUserLanguage(t *testing.T) {
	require.NoError(t, i18n.Init())
	assert.Equal(t, "Your quota is running low", i18n.Translate("en", i18n.MsgQuotaWarningSubject))
	assert.Equal(t, "您的额度即将用尽", i18n.Translate("zh", i18n.MsgQuotaWarningSubject))
	assert.Equal(t, "您的額度即將用盡", i18n.Translate("zh-TW", i18n.MsgQuotaWarningSubject))
	assert.Contains(t, i18n.Translate("en", i18n.MsgQuotaWarningEmailBody, map[string]any{
		"Balance":   "$1.00",
		"TopUpLink": "https://example.com/wallet",
	}), "$1.00")
}

func TestQuotaNotifyLogTargetMasksSecrets(t *testing.T) {
	assert.Equal(t, "***@example.com;***@example.org", quotaNotifyLogTarget(
		"fallback@example.net",
		dto.UserSetting{NotifyType: dto.NotifyTypeEmail, NotificationEmail: "first@example.com;second@example.org"},
	))
	assert.Equal(t, "https://notify.example.com", quotaNotifyLogTarget("", dto.UserSetting{
		NotifyType: dto.NotifyTypeWebhook,
		WebhookUrl: "https://notify.example.com/private/path?token=secret",
	}))
	assert.Equal(t, "https://push.example.com", quotaNotifyLogTarget("", dto.UserSetting{
		NotifyType:  dto.NotifyTypeGotify,
		GotifyUrl:   "https://push.example.com/message",
		GotifyToken: "secret-token",
	}))
	assert.Empty(t, quotaNotifyLogTarget("", dto.UserSetting{
		NotifyType: dto.NotifyTypeGotify,
		GotifyUrl:  "https://push.example.com/message",
	}))

	safeError := quotaNotifySafeError(
		errors.New("delivery to first@example.com via https://notify.example.com/private?token=secret failed"),
		"",
		dto.UserSetting{NotificationEmail: "first@example.com"},
	)
	assert.NotContains(t, safeError, "first@example.com")
	assert.NotContains(t, safeError, "token=secret")
}
