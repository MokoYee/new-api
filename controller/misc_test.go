package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func callStatusForTest(t *testing.T) map[string]any {
	t.Helper()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/status", nil)

	GetStatus(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	var payload struct {
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
	require.True(t, payload.Success)
	return payload.Data
}

func resetCustomerServiceForTest(t *testing.T) {
	t.Helper()

	oldSetting := system_setting.GetCustomerServiceSettings()
	t.Cleanup(func() {
		system_setting.SetCustomerServiceEnabled(oldSetting.Enabled)
		system_setting.SetCustomerServiceWorkTime(oldSetting.WorkTime)
		system_setting.SetCustomerServiceTelegramQRCodeURL(oldSetting.TelegramQRCodeURL)
		system_setting.SetCustomerServiceTelegramAccount(oldSetting.TelegramAccount)
		system_setting.SetCustomerServiceTelegramContactURL(oldSetting.TelegramContactURL)
		system_setting.SetCustomerServiceWhatsAppQRCodeURL(oldSetting.WhatsAppQRCodeURL)
		system_setting.SetCustomerServiceWhatsAppPhone(oldSetting.WhatsAppPhone)
		system_setting.SetCustomerServiceWhatsAppContactURL(oldSetting.WhatsAppContactURL)
	})
}

func TestGetStatusHidesCustomerServiceDetailsWhenDisabled(t *testing.T) {
	resetCustomerServiceForTest(t)
	system_setting.SetCustomerServiceEnabled(false)
	system_setting.SetCustomerServiceTelegramQRCodeURL("https://example.com/tg.png")
	system_setting.SetCustomerServiceTelegramAccount("ipdeep_service")
	system_setting.SetCustomerServiceTelegramContactURL("https://t.me/ipdeep_service")

	data := callStatusForTest(t)
	customerService, ok := data["customer_service"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, false, customerService["enabled"])
	require.NotContains(t, customerService, "telegram_qrcode_url")
	require.NotContains(t, customerService, "telegram_account")
	require.NotContains(t, customerService, "telegram_contact_url")
}

func TestGetStatusReturnsCustomerServiceDetailsWhenEnabled(t *testing.T) {
	resetCustomerServiceForTest(t)
	system_setting.SetCustomerServiceEnabled(true)
	system_setting.SetCustomerServiceWorkTime("09:30-23:30")
	system_setting.SetCustomerServiceTelegramQRCodeURL("https://example.com/tg.png")
	system_setting.SetCustomerServiceTelegramAccount("ipdeep_service")
	system_setting.SetCustomerServiceTelegramContactURL("https://t.me/ipdeep_service")

	data := callStatusForTest(t)
	customerService, ok := data["customer_service"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, true, customerService["enabled"])
	require.Equal(t, "09:30-23:30", customerService["work_time"])
	require.Equal(t, "https://example.com/tg.png", customerService["telegram_qrcode_url"])
	require.Equal(t, "ipdeep_service", customerService["telegram_account"])
	require.Equal(t, "https://t.me/ipdeep_service", customerService["telegram_contact_url"])
}
