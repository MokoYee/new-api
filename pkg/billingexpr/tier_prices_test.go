package billingexpr_test

import (
	"testing"

	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExtractMatchedTierTokenPrices(t *testing.T) {
	tests := []struct {
		name        string
		expression  string
		matchedTier string
		wantInput   float64
		wantOutput  float64
		hasInput    bool
		hasOutput   bool
	}{
		{
			name:        "输入输出及缓存价格",
			expression:  `p <= 200000 ? tier("standard", p * 5 + c * 30 + cr * 0.5) : tier("long", p * 10 + c * 60)`,
			matchedTier: "standard",
			wantInput:   5,
			wantOutput:  30,
			hasInput:    true,
			hasOutput:   true,
		},
		{
			name:        "仅输出价格",
			expression:  `tier("video", c * 4.7)`,
			matchedTier: "video",
			wantOutput:  4.7,
			hasOutput:   true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			prices, err := billingexpr.ExtractMatchedTierTokenPrices(test.expression, test.matchedTier)
			require.NoError(t, err)
			assert.Equal(t, test.hasInput, prices.HasInputPrice)
			assert.Equal(t, test.hasOutput, prices.HasOutputPrice)
			assert.InDelta(t, test.wantInput, prices.InputPrice, 0.000001)
			assert.InDelta(t, test.wantOutput, prices.OutputPrice, 0.000001)
		})
	}
}

func TestExtractMatchedTierTokenPricesRejectsUnsupportedExpression(t *testing.T) {
	tests := []struct {
		name       string
		expression string
		tier       string
	}{
		{name: "非线性价格", expression: `tier("nonlinear", p * c)`, tier: "nonlinear"},
		{name: "负数价格", expression: `tier("negative", p * -1)`, tier: "negative"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := billingexpr.ExtractMatchedTierTokenPrices(test.expression, test.tier)
			require.Error(t, err)
		})
	}
}
