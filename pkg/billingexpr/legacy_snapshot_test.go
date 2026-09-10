package billingexpr_test

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 复用 rc23 持久化快照，验证升级后仍按百万 Token 口径结算且条件边界不变。
func TestRC23ExpressionSnapshotSettlement(t *testing.T) {
	var snapshot billingexpr.BillingSnapshot
	require.NoError(t, common.Unmarshal([]byte(`{
		"billing_mode":"tiered_expr","model_name":"customer-model",
		"expr_string":"len <= 272000 ? tier(\"standard\", p * 2 + c * 12 + cr * 0.2 + cc * 2.5) : len > 272000 ? tier(\"long_context\", p * 4 + c * 18 + cr * 0.4 + cc * 5) : p * 0 + c * 0",
		"group_ratio":1,"quota_per_unit":500000,"expr_version":1,"estimated_tier":"standard"
	}`), &snapshot))
	for _, tc := range []struct {
		name      string
		params    billingexpr.TokenParams
		wantTier  string
		wantQuota int
	}{
		{"reported log", billingexpr.TokenParams{P: 572, C: 34, Len: 572}, "standard", 776},
		{"exact boundary", billingexpr.TokenParams{P: 272000, C: 34, Len: 272000}, "standard", 272204},
		{"above boundary", billingexpr.TokenParams{P: 272001, C: 34, Len: 272001}, "long_context", 544308},
		{"cache keeps full context length", billingexpr.TokenParams{P: 2001, C: 34, Len: 272001, CR: 270000}, "long_context", 58308},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := billingexpr.ComputeTieredQuota(&snapshot, tc.params)
			require.NoError(t, err)
			assert.Equal(t, tc.wantTier, result.MatchedTier)
			assert.Equal(t, tc.wantQuota, result.ActualQuotaAfterGroup)
			assert.Nil(t, result.Clamp)
		})
	}
}
