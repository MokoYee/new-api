package model

import (
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/require"
)

func TestUpdateOptionMapUpdatesAutomaticTaskRetryStatusCodes(t *testing.T) {
	oldMap := common.OptionMap
	oldRanges := operation_setting.AutomaticTaskRetryStatusCodeRanges
	t.Cleanup(func() {
		common.OptionMap = oldMap
		operation_setting.AutomaticTaskRetryStatusCodeRanges = oldRanges
	})
	common.OptionMap = map[string]string{}

	require.NoError(t, updateOptionMap("AutomaticTaskRetryStatusCodes", "429,504,524"))
	require.Equal(t, "429,504,524", common.OptionMap["AutomaticTaskRetryStatusCodes"])
	require.True(t, operation_setting.ShouldRetryTaskByStatusCode(429))
	require.True(t, operation_setting.ShouldRetryTaskByStatusCode(504))
	require.True(t, operation_setting.ShouldRetryTaskByStatusCode(524))
	require.False(t, operation_setting.ShouldRetryTaskByStatusCode(500))
}

func TestUpdateOptionMapUpdatesErrorLogSettings(t *testing.T) {
	oldMap := common.OptionMap
	oldErrorLogEnabled := constant.ErrorLogEnabled
	oldDetailEnabled := constant.ErrorLogDetailEnabled
	oldMaxBytes := constant.ErrorLogDetailMaxBytes
	t.Cleanup(func() {
		common.OptionMap = oldMap
		constant.ErrorLogEnabled = oldErrorLogEnabled
		constant.ErrorLogDetailEnabled = oldDetailEnabled
		constant.ErrorLogDetailMaxBytes = oldMaxBytes
	})
	common.OptionMap = map[string]string{}

	require.NoError(t, updateOptionMap("ErrorLogEnabled", "true"))
	require.NoError(t, updateOptionMap("ErrorLogDetailEnabled", "true"))
	require.NoError(t, updateOptionMap("ErrorLogDetailMaxBytes", "65536"))

	require.True(t, constant.ErrorLogEnabled)
	require.True(t, constant.ErrorLogDetailEnabled)
	require.Equal(t, 65536, constant.ErrorLogDetailMaxBytes)
	require.Equal(t, strconv.FormatBool(true), common.OptionMap["ErrorLogEnabled"])
	require.Equal(t, "65536", common.OptionMap["ErrorLogDetailMaxBytes"])
}

func TestUpdateOptionMapUpdatesTurnstileKeyLookupEnabled(t *testing.T) {
	oldMap := common.OptionMap
	oldEnabled := common.TurnstileKeyLookupEnabled
	t.Cleanup(func() {
		common.OptionMap = oldMap
		common.TurnstileKeyLookupEnabled = oldEnabled
	})
	common.OptionMap = map[string]string{}
	common.TurnstileKeyLookupEnabled = false

	require.NoError(t, updateOptionMap("TurnstileKeyLookupEnabled", "true"))

	require.True(t, common.TurnstileKeyLookupEnabled)
	require.Equal(t, strconv.FormatBool(true), common.OptionMap["TurnstileKeyLookupEnabled"])
}

func TestUpdateOptionMapRejectsInvalidErrorLogDetailMaxBytes(t *testing.T) {
	oldMap := common.OptionMap
	oldMaxBytes := constant.ErrorLogDetailMaxBytes
	t.Cleanup(func() {
		common.OptionMap = oldMap
		constant.ErrorLogDetailMaxBytes = oldMaxBytes
	})
	common.OptionMap = map[string]string{}
	constant.ErrorLogDetailMaxBytes = 32768

	err := updateOptionMap("ErrorLogDetailMaxBytes", "1023")

	require.Error(t, err)
	require.Equal(t, 32768, constant.ErrorLogDetailMaxBytes)
	require.Equal(t, "32768", common.OptionMap["ErrorLogDetailMaxBytes"])
}

func TestValidateOptionValueRejectsInvalidErrorLogDetailMaxBytesBeforePersist(t *testing.T) {
	require.Error(t, validateOptionValue("ErrorLogDetailMaxBytes", "1023"))
	require.Error(t, validateOptionValue("ErrorLogDetailMaxBytes", "1048577"))
	require.Error(t, validateOptionValue("ErrorLogDetailMaxBytes", "not-a-number"))
	require.NoError(t, validateOptionValue("ErrorLogDetailMaxBytes", "1024"))
	require.NoError(t, validateOptionValue("ErrorLogDetailMaxBytes", "1048576"))
}

func TestValidateOptionValueChecksRetryPolicySettings(t *testing.T) {
	require.NoError(t, validateOptionValue("AutomaticRetryStatusCodes", "200,413,504,524"))
	require.NoError(t, validateOptionValue("AutomaticTaskRetryStatusCodes", "429,500-503"))
	require.Error(t, validateOptionValue("AutomaticTaskRetryStatusCodes", "99,600"))
	require.NoError(t, validateOptionValue("retry_policy_setting.max_elapsed_seconds", "0"))
	require.NoError(t, validateOptionValue("retry_policy_setting.max_elapsed_seconds", "3600"))
	require.Error(t, validateOptionValue("retry_policy_setting.max_elapsed_seconds", "3601"))
	require.Error(t, validateOptionValue("retry_policy_setting.max_elapsed_seconds", "not-a-number"))
	require.NoError(t, validateOptionValue("retry_policy_setting.safety_enabled", "true"))
	require.Error(t, validateOptionValue("retry_policy_setting.safety_enabled", "enabled"))
}

func TestUpdateOptionMapUpdatesCustomerServiceSettings(t *testing.T) {
	oldMap := common.OptionMap
	oldSetting := system_setting.GetCustomerServiceSettings()
	t.Cleanup(func() {
		common.OptionMap = oldMap
		system_setting.SetCustomerServiceEnabled(oldSetting.Enabled)
		system_setting.SetCustomerServiceWorkTime(oldSetting.WorkTime)
		system_setting.SetCustomerServiceTelegramQRCodeURL(oldSetting.TelegramQRCodeURL)
		system_setting.SetCustomerServiceTelegramAccount(oldSetting.TelegramAccount)
		system_setting.SetCustomerServiceTelegramContactURL(oldSetting.TelegramContactURL)
		system_setting.SetCustomerServiceWhatsAppQRCodeURL(oldSetting.WhatsAppQRCodeURL)
		system_setting.SetCustomerServiceWhatsAppPhone(oldSetting.WhatsAppPhone)
		system_setting.SetCustomerServiceWhatsAppContactURL(oldSetting.WhatsAppContactURL)
	})
	common.OptionMap = map[string]string{}

	require.NoError(t, updateOptionMap("CustomerServiceEnabled", "true"))
	require.NoError(t, updateOptionMap("CustomerServiceWorkTime", "09:30-23:30"))
	require.NoError(t, updateOptionMap("CustomerServiceTelegramQRCodeURL", "https://example.com/tg.png"))
	require.NoError(t, updateOptionMap("CustomerServiceTelegramAccount", "ipdeep_service"))
	require.NoError(t, updateOptionMap("CustomerServiceTelegramContactURL", "https://t.me/ipdeep_service"))
	require.NoError(t, updateOptionMap("CustomerServiceWhatsAppQRCodeURL", "https://example.com/wa.png"))
	require.NoError(t, updateOptionMap("CustomerServiceWhatsAppPhone", "85254636218"))
	require.NoError(t, updateOptionMap("CustomerServiceWhatsAppContactURL", "https://wa.me/85254636218"))

	setting := system_setting.GetCustomerServiceSettings()
	require.True(t, setting.Enabled)
	require.Equal(t, "09:30-23:30", setting.WorkTime)
	require.Equal(t, "https://example.com/tg.png", setting.TelegramQRCodeURL)
	require.Equal(t, "ipdeep_service", setting.TelegramAccount)
	require.Equal(t, "https://t.me/ipdeep_service", setting.TelegramContactURL)
	require.Equal(t, "https://example.com/wa.png", setting.WhatsAppQRCodeURL)
	require.Equal(t, "85254636218", setting.WhatsAppPhone)
	require.Equal(t, "https://wa.me/85254636218", setting.WhatsAppContactURL)
	require.Equal(t, "true", common.OptionMap["CustomerServiceEnabled"])
}

func TestValidateOptionValueChecksCustomerServiceURLs(t *testing.T) {
	require.NoError(t, validateOptionValue("CustomerServiceTelegramQRCodeURL", ""))
	require.NoError(t, validateOptionValue("CustomerServiceTelegramQRCodeURL", "https://example.com/qr.png"))
	require.Error(t, validateOptionValue("CustomerServiceTelegramQRCodeURL", "http://example.com/qr.png"))
	require.Error(t, validateOptionValue("CustomerServiceTelegramContactURL", "javascript:alert(1)"))
	require.Error(t, validateOptionValue("CustomerServiceWhatsAppContactURL", "not-a-url"))
}
