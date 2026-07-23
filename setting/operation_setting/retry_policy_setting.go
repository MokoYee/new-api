package operation_setting

import "github.com/QuantumNous/new-api/setting/config"

type RetryPolicySetting struct {
	SafetyEnabled     bool `json:"safety_enabled"`
	MaxElapsedSeconds int  `json:"max_elapsed_seconds"`
}

var retryPolicySetting = RetryPolicySetting{
	SafetyEnabled:     false,
	MaxElapsedSeconds: 300,
}

func init() {
	config.GlobalConfig.Register("retry_policy_setting", &retryPolicySetting)
}

func GetRetryPolicySetting() *RetryPolicySetting {
	return &retryPolicySetting
}
