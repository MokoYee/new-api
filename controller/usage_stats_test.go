package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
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

func TestParseUsageStatsQueryKeepsSortParams(t *testing.T) {
	gin.SetMode(gin.TestMode)

	yesterday := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	ctx := &gin.Context{}
	ctx.Request = httptest.NewRequest(
		http.MethodGet,
		"/api/usage-stats/user?start_date="+yesterday+"&end_date="+yesterday+"&sort_by=net_quota&sort_order=asc",
		nil,
	)

	query, err := parseUsageStatsQuery(ctx, false)

	require.NoError(t, err)
	assert.Equal(t, model.UsageStatsSortByNetQuota, query.SortBy)
	assert.Equal(t, model.UsageStatsSortOrderAsc, query.SortOrder)
}

func TestParseUsageStatsGroupByKeepsDetailDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name         string
		rawQuery     string
		defaultValue string
		want         string
	}{
		{
			name:         "empty keeps detail compatibility",
			defaultValue: model.UsageStatsGroupByUser,
			want:         model.UsageStatsGroupByDetail,
		},
		{
			name:         "invalid keeps detail compatibility",
			rawQuery:     "group_by=channel",
			defaultValue: model.UsageStatsGroupByUser,
			want:         model.UsageStatsGroupByDetail,
		},
		{
			name:         "date is shared",
			rawQuery:     "group_by=date",
			defaultValue: model.UsageStatsGroupByUser,
			want:         model.UsageStatsGroupByDate,
		},
		{
			name:         "user is accepted only for user stats",
			rawQuery:     "group_by=user",
			defaultValue: model.UsageStatsGroupByUser,
			want:         model.UsageStatsGroupByUser,
		},
		{
			name:         "channel is accepted only for channel stats",
			rawQuery:     "group_by=channel",
			defaultValue: model.UsageStatsGroupByChannel,
			want:         model.UsageStatsGroupByChannel,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := &gin.Context{}
			target := "/api/usage-stats/user"
			if tt.rawQuery != "" {
				target += "?" + tt.rawQuery
			}
			ctx.Request = httptest.NewRequest(http.MethodGet, target, nil)

			assert.Equal(t, tt.want, parseUsageStatsGroupBy(ctx, tt.defaultValue))
		})
	}
}
