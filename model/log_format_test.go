package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"

	"github.com/stretchr/testify/require"
)

func TestFormatUserLogsStripsManageOperatorDetails(t *testing.T) {
	logs := []*Log{{
		Type: LogTypeManage,
		Ip:   "203.0.113.10",
		Other: common.MapToJsonStr(map[string]interface{}{
			"op": map[string]interface{}{
				"action": "user.quota_add",
				"params": map[string]interface{}{"note": "visible note"},
			},
			"admin_info": map[string]interface{}{
				"admin_id":       9,
				"admin_username": "operator",
			},
		}),
	}}

	formatUserLogs(logs, 0)

	require.Empty(t, logs[0].Ip)
	parsed, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	require.NotContains(t, parsed, "admin_info")
	require.Contains(t, parsed, "op")
}

// TestFormatUserLogsStripsQuotaSaturation verifies the admin-only quota
// saturation marker (nested under other.admin_info) is removed for non-admin
// log views, since formatUserLogs strips the whole admin_info object.
func TestFormatUserLogsStripsQuotaSaturation(t *testing.T) {
	other := common.MapToJsonStr(map[string]interface{}{
		"model_price": 0.004,
		"admin_info": map[string]interface{}{
			"quota_saturation": map[string]interface{}{
				"op":      "QuotaFromDecimal",
				"kind":    "overflow",
				"clamped": common.MaxQuota,
			},
		},
	})
	logs := []*Log{{Other: other}}

	formatUserLogs(logs, 0)

	parsed, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	_, hasAdminInfo := parsed["admin_info"]
	require.False(t, hasAdminInfo, "admin_info (and nested quota_saturation) must be stripped for non-admin views")
	// Non-admin billing fields remain visible.
	require.Contains(t, parsed, "model_price")
}
