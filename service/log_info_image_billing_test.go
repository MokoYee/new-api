package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAppendImageBillingLogInfoPreservesSettlementFacts(t *testing.T) {
	other := make(map[string]interface{})
	usage := &dto.Usage{ImageBilling: &dto.ImageBillingUsage{
		InputCount:       3,
		OutputCount:      2,
		LargeOutputCount: 1,
		OutputSizes:      []string{"2048x1024", "2048x2048"},
	}}

	appendImageBillingLogInfo(other, usage)

	stored, ok := other["image_billing"].(imageBillingLogInfo)
	require.True(t, ok)
	assert.Equal(t, 3, stored.InputCount)
	assert.Equal(t, 2, stored.OutputCount)
	assert.Equal(t, 1, stored.LargeOutputCount)
	assert.Equal(t, []string{"2048x1024", "2048x2048"}, stored.OutputSizes)
	encoded, err := common.Marshal(other)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"image_billing": {
			"input_count": 3,
			"output_count": 2,
			"large_output_count": 1,
			"output_sizes": ["2048x1024", "2048x2048"]
		}
	}`, string(encoded))
}
