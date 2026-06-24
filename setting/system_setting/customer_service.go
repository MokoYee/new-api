package system_setting

import "sync"

type CustomerServiceSettings struct {
	Enabled            bool   `json:"enabled"`
	WorkTime           string `json:"work_time"`
	TelegramQRCodeURL  string `json:"telegram_qrcode_url"`
	TelegramAccount    string `json:"telegram_account"`
	TelegramContactURL string `json:"telegram_contact_url"`
	WhatsAppQRCodeURL  string `json:"whatsapp_qrcode_url"`
	WhatsAppPhone      string `json:"whatsapp_phone"`
	WhatsAppContactURL string `json:"whatsapp_contact_url"`
}

var customerServiceSettings = CustomerServiceSettings{
	Enabled:  false,
	WorkTime: "09:30-23:30",
}

var customerServiceSettingsMu sync.RWMutex

func GetCustomerServiceSettings() CustomerServiceSettings {
	customerServiceSettingsMu.RLock()
	defer customerServiceSettingsMu.RUnlock()
	return customerServiceSettings
}

func SetCustomerServiceEnabled(enabled bool) {
	customerServiceSettingsMu.Lock()
	defer customerServiceSettingsMu.Unlock()
	customerServiceSettings.Enabled = enabled
}

func SetCustomerServiceWorkTime(value string) {
	customerServiceSettingsMu.Lock()
	defer customerServiceSettingsMu.Unlock()
	customerServiceSettings.WorkTime = value
}

func SetCustomerServiceTelegramQRCodeURL(value string) {
	customerServiceSettingsMu.Lock()
	defer customerServiceSettingsMu.Unlock()
	customerServiceSettings.TelegramQRCodeURL = value
}

func SetCustomerServiceTelegramAccount(value string) {
	customerServiceSettingsMu.Lock()
	defer customerServiceSettingsMu.Unlock()
	customerServiceSettings.TelegramAccount = value
}

func SetCustomerServiceTelegramContactURL(value string) {
	customerServiceSettingsMu.Lock()
	defer customerServiceSettingsMu.Unlock()
	customerServiceSettings.TelegramContactURL = value
}

func SetCustomerServiceWhatsAppQRCodeURL(value string) {
	customerServiceSettingsMu.Lock()
	defer customerServiceSettingsMu.Unlock()
	customerServiceSettings.WhatsAppQRCodeURL = value
}

func SetCustomerServiceWhatsAppPhone(value string) {
	customerServiceSettingsMu.Lock()
	defer customerServiceSettingsMu.Unlock()
	customerServiceSettings.WhatsAppPhone = value
}

func SetCustomerServiceWhatsAppContactURL(value string) {
	customerServiceSettingsMu.Lock()
	defer customerServiceSettingsMu.Unlock()
	customerServiceSettings.WhatsAppContactURL = value
}
