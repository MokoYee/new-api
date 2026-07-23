package operation_setting

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRetryPolicySettingDefaults(t *testing.T) {
	setting := GetRetryPolicySetting()
	require.False(t, setting.SafetyEnabled)
	require.Equal(t, 300, setting.MaxElapsedSeconds)
}
