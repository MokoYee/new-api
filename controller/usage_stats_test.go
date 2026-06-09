package controller

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildSelfUsageSummaryStatsRowsHidesSystemScopeCounts(t *testing.T) {
	rows := []model.UsageSummaryStats{
		{
			StatDate:           "2026-06-01",
			RequestCount:       12,
			ActiveUserCount:    1,
			ActiveChannelCount: 3,
			ActiveModelCount:   2,
			PromptTokens:       100,
			CompletionTokens:   30,
			TotalTokens:        130,
			NetQuota:           5000,
		},
	}

	payload, err := common.Marshal(buildSelfUsageSummaryStatsRows(rows))

	require.NoError(t, err)
	body := string(payload)
	assert.NotContains(t, body, "active_user_count")
	assert.NotContains(t, body, "active_channel_count")
	assert.True(t, strings.Contains(body, "active_model_count"))
	assert.True(t, strings.Contains(body, "request_count"))
}
