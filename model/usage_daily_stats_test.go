package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateUsageStatsQuery_ClampsTodayToCompletedDay(t *testing.T) {
	today := time.Now()
	query, err := ValidateUsageStatsQuery(UsageStatsQuery{
		StartDate: today.AddDate(0, 0, -1).Format("2006-01-02"),
		EndDate:   today.Format("2006-01-02"),
	})

	require.NoError(t, err)
	assert.False(t, query.NoCompletedDays)
	assert.Equal(t, today.AddDate(0, 0, -1).Format("2006-01-02"), query.StartDate)
	assert.Equal(t, today.AddDate(0, 0, -1).Format("2006-01-02"), query.EndDate)
}

func TestValidateUsageStatsQuery_TodayOnlyHasNoCompletedDays(t *testing.T) {
	today := time.Now().Format("2006-01-02")
	query, err := ValidateUsageStatsQuery(UsageStatsQuery{
		StartDate: today,
		EndDate:   today,
	})

	require.NoError(t, err)
	assert.True(t, query.NoCompletedDays)
}

func TestValidateUsageStatsQuery_DefaultsOpenEndedStartToYesterday(t *testing.T) {
	today := time.Now()
	query, err := ValidateUsageStatsQuery(UsageStatsQuery{
		StartDate: today.AddDate(0, 0, -3).Format("2006-01-02"),
	})

	require.NoError(t, err)
	assert.False(t, query.NoCompletedDays)
	assert.Equal(t, today.AddDate(0, 0, -3).Format("2006-01-02"), query.StartDate)
	assert.Equal(t, today.AddDate(0, 0, -1).Format("2006-01-02"), query.EndDate)
}

func TestValidateUsageStatsQuery_DefaultsOpenEndedEndToMaxRange(t *testing.T) {
	today := time.Now()
	query, err := ValidateUsageStatsQuery(UsageStatsQuery{
		EndDate: today.Format("2006-01-02"),
	})

	require.NoError(t, err)
	assert.False(t, query.NoCompletedDays)
	assert.Equal(t, today.AddDate(0, 0, -120).Format("2006-01-02"), query.StartDate)
	assert.Equal(t, today.AddDate(0, 0, -1).Format("2006-01-02"), query.EndDate)
}

func TestValidateUsageStatsQuery_RejectsRangeOverMaxAfterClamp(t *testing.T) {
	today := time.Now()
	_, err := ValidateUsageStatsQuery(UsageStatsQuery{
		StartDate: today.AddDate(0, 0, -121).Format("2006-01-02"),
		EndDate:   today.AddDate(0, 0, -1).Format("2006-01-02"),
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "date range cannot exceed")
}

func TestUsageDailyStatsColumnsUseUnderscoreDurationNames(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&UsageDailyStats{}))

	assert.True(t, DB.Migrator().HasColumn(&UsageDailyStats{}, "cache_write_5m_tokens"))
	assert.True(t, DB.Migrator().HasColumn(&UsageDailyStats{}, "cache_write_1h_tokens"))
	assert.True(t, DB.Migrator().HasColumn(&UsageDailyStats{}, "cost_base_quota"))
	assert.False(t, DB.Migrator().HasColumn(&UsageDailyStats{}, "cache_write5m_tokens"))
	assert.False(t, DB.Migrator().HasColumn(&UsageDailyStats{}, "cache_write1h_tokens"))
}

func TestGetUsageUserStatsPageCountsGroupedRows(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&UsageDailyStats{}))
	truncateUsageDailyStatsForTest(t)

	rows := []UsageDailyStats{
		{
			StatDate:          "2026-06-01",
			UserId:            1,
			UsernameSnapshot:  "alice",
			TokenId:           10,
			TokenNameSnapshot: "alice-main",
			ModelName:         "gpt-4.1",
			BillingSource:     "default",
			RequestCount:      1,
			PromptTokens:      100,
			CompletionTokens:  20,
			TotalTokens:       120,
			NetQuota:          1000,
		},
		{
			StatDate:          "2026-06-01",
			UserId:            1,
			UsernameSnapshot:  "alice",
			TokenId:           11,
			TokenNameSnapshot: "alice-report",
			ModelName:         "gpt-4.1",
			BillingSource:     "default",
			RequestCount:      2,
			PromptTokens:      200,
			CompletionTokens:  40,
			TotalTokens:       240,
			NetQuota:          2000,
		},
		{
			StatDate:          "2026-06-01",
			UserId:            2,
			UsernameSnapshot:  "bob",
			TokenId:           12,
			TokenNameSnapshot: "bob-main",
			ModelName:         "gpt-4.1-mini",
			BillingSource:     "default",
			RequestCount:      1,
			PromptTokens:      50,
			CompletionTokens:  10,
			TotalTokens:       60,
			NetQuota:          500,
		},
	}
	require.NoError(t, DB.Create(&rows).Error)

	query := UsageStatsQuery{
		StartDate: "2026-06-01",
		EndDate:   "2026-06-01",
	}
	stats, total, err := GetUsageUserStatsPage(query, 0, 1)

	require.NoError(t, err)
	assert.EqualValues(t, 3, total)
	require.Len(t, stats, 1)
	assert.Equal(t, 1, stats[0].UserId)
	assert.Equal(t, 11, stats[0].TokenId)
	assert.Equal(t, "alice-report", stats[0].TokenName)
	assert.EqualValues(t, 2, stats[0].RequestCount)
	assert.EqualValues(t, 200, stats[0].PromptTokens)
	assert.EqualValues(t, 40, stats[0].CompletionTokens)
	assert.EqualValues(t, 240, stats[0].TotalTokens)
	assert.EqualValues(t, 2000, stats[0].NetQuota)

	tokenQuery := UsageStatsQuery{
		StartDate: "2026-06-01",
		EndDate:   "2026-06-01",
		TokenName: "alice-report",
	}
	tokenStats, tokenTotal, err := GetUsageUserStatsPage(tokenQuery, 0, 10)

	require.NoError(t, err)
	assert.EqualValues(t, 1, tokenTotal)
	require.Len(t, tokenStats, 1)
	assert.Equal(t, 11, tokenStats[0].TokenId)
	assert.Equal(t, "alice-report", tokenStats[0].TokenName)
	assert.EqualValues(t, 2, tokenStats[0].RequestCount)
}

func TestUsageStatsOrderByUsesAllowListedSort(t *testing.T) {
	orderBy := usageStatsOrderBy(UsageStatsQuery{
		GroupBy:   UsageStatsGroupByDetail,
		SortBy:    UsageStatsSortByRequests,
		SortOrder: UsageStatsSortOrderAsc,
	}, "stat_date desc, request_count desc, net_quota desc")

	assert.Equal(t, "request_count asc, stat_date desc, net_quota desc", orderBy)
}

func TestUsageStatsOrderByRejectsInvalidSort(t *testing.T) {
	orderBy := usageStatsOrderBy(UsageStatsQuery{
		GroupBy:   UsageStatsGroupByDetail,
		SortBy:    "net_quota desc; drop table usage_daily_stats",
		SortOrder: UsageStatsSortOrderAsc,
	}, "stat_date desc, net_quota desc")

	assert.Equal(t, "stat_date desc, net_quota desc", orderBy)
}

func TestUsageStatsOrderByRejectsDateSortForNonDateGroup(t *testing.T) {
	orderBy := usageStatsOrderBy(UsageStatsQuery{
		GroupBy:   UsageStatsGroupByUser,
		SortBy:    UsageStatsSortByDate,
		SortOrder: UsageStatsSortOrderAsc,
	}, "net_quota desc, user_id asc")

	assert.Equal(t, "net_quota desc, user_id asc", orderBy)
}

func TestApplyUsageDailyStatsCostUsesModelRulesAndKeepsUnknownDistinct(t *testing.T) {
	defaultRatio := 0.4
	rules := dto.ChannelCostRules{
		DefaultRatio: &defaultRatio,
		ModelRatios: []dto.ChannelModelCostRatio{
			{Model: "claude-sonnet-4", Ratio: 0.5},
			{UpstreamModel: "gpt-4.1-2025-04-14", Ratio: 0.6},
			{Model: "gpt-4.1", UpstreamModel: "gpt-4.1-2025-04-14", Ratio: 0.7},
		},
	}

	row := UsageDailyStats{
		ModelName:         "gpt-4.1",
		UpstreamModelName: "gpt-4.1-2025-04-14",
		NetQuota:          10000,
	}
	applyUsageDailyStatsCost(&row, rules)

	assert.EqualValues(t, 700000, row.CostRatioSnapshot)
	assert.EqualValues(t, 7000, row.CostQuota)
	assert.EqualValues(t, 3000, row.GrossProfitQuota)
	assert.Equal(t, "model_upstream:gpt-4.1:gpt-4.1-2025-04-14", row.CostRuleSnapshot)

	freeRatio := 0.0
	row = UsageDailyStats{ModelName: "free-model", NetQuota: 10000}
	applyUsageDailyStatsCost(&row, dto.ChannelCostRules{DefaultRatio: &freeRatio})
	assert.EqualValues(t, 0, row.CostRatioSnapshot)
	assert.EqualValues(t, 0, row.CostQuota)
	assert.EqualValues(t, 10000, row.GrossProfitQuota)

	row = UsageDailyStats{ModelName: "unknown-model", NetQuota: 10000}
	applyUsageDailyStatsCost(&row, dto.ChannelCostRules{})
	assert.EqualValues(t, usageCostUnknownRatio, row.CostRatioSnapshot)
	assert.EqualValues(t, 0, row.CostQuota)
	assert.EqualValues(t, 0, row.GrossProfitQuota)
	assert.Empty(t, row.CostRuleSnapshot)
}

func TestAggregateUsageDailyStatsRestoresCostBaseFromHistoricalGroupRatio(t *testing.T) {
	defaultCostRatio := 0.2
	rows := aggregateUsageDailyStats("2026-06-01", []Log{
		{
			UserId:    1,
			Username:  "alice",
			TokenId:   10,
			ChannelId: 20,
			ModelName: "claude-sonnet-4",
			Type:      LogTypeConsume,
			Quota:     800,
			Other:     `{"group_ratio":0.5,"user_group_ratio":0.4}`,
		},
		{
			UserId:    1,
			Username:  "alice",
			TokenId:   10,
			ChannelId: 20,
			ModelName: "claude-sonnet-4",
			Type:      LogTypeRefund,
			Quota:     -200,
			Other:     `{"group_ratio":0.5}`,
		},
		{
			UserId:    1,
			Username:  "alice",
			TokenId:   10,
			ChannelId: 20,
			ModelName: "claude-sonnet-4",
			Type:      LogTypeConsume,
			Quota:     300,
			Other:     `{}`,
		},
	}, map[int]usageStatsChannelSnapshot{
		20: {
			Name: "upstream-a",
			CostRules: dto.ChannelCostRules{
				DefaultRatio: &defaultCostRatio,
			},
		},
	})

	require.Len(t, rows, 1)
	assert.EqualValues(t, 1100, rows[0].GrossQuota)
	assert.EqualValues(t, 200, rows[0].RefundQuota)
	assert.EqualValues(t, 900, rows[0].NetQuota)
	assert.EqualValues(t, 1900, rows[0].CostBaseQuota)
	assert.EqualValues(t, 380, rows[0].CostQuota)
	assert.EqualValues(t, 520, rows[0].GrossProfitQuota)
}

func TestUsageProfitStatsExcludesDeletedChannelRowsFromProfitCompleteness(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&UsageDailyStats{}))
	truncateUsageDailyStatsForTest(t)

	rows := []UsageDailyStats{
		{
			StatDate:            "2026-06-01",
			UserId:              1,
			UsernameSnapshot:    "alice",
			ChannelId:           10,
			ChannelNameSnapshot: "active",
			ModelName:           "gpt-4.1",
			RequestCount:        1,
			NetQuota:            1000,
			CostRatioSnapshot:   400000,
			CostQuota:           400,
			GrossProfitQuota:    600,
		},
		{
			StatDate:          "2026-06-01",
			UserId:            1,
			UsernameSnapshot:  "alice",
			ChannelId:         99,
			ModelName:         "legacy-model",
			RequestCount:      1,
			NetQuota:          500,
			CostRatioSnapshot: usageCostDeletedChannel,
		},
	}
	require.NoError(t, DB.Create(&rows).Error)

	query := UsageStatsQuery{
		StartDate: "2026-06-01",
		EndDate:   "2026-06-01",
		GroupBy:   UsageStatsGroupByUser,
	}
	stats, total, err := GetUsageProfitStatsPage(query, 0, 10)

	require.NoError(t, err)
	assert.EqualValues(t, 1, total)
	require.Len(t, stats, 1)
	assert.EqualValues(t, 1500, stats[0].NetQuota)
	assert.EqualValues(t, 400, stats[0].CostQuota)
	assert.EqualValues(t, 600, stats[0].GrossProfitQuota)
	assert.EqualValues(t, 0, stats[0].CostUnconfiguredCount)
	assert.EqualValues(t, 1, stats[0].ExcludedCostCount)
	assert.EqualValues(t, 500, stats[0].ExcludedNetQuota)

	query.GroupBy = UsageStatsGroupByChannel
	stats, total, err = GetUsageProfitStatsPage(query, 0, 10)

	require.NoError(t, err)
	assert.EqualValues(t, 2, total)
	require.Len(t, stats, 2)
	assert.EqualValues(t, 0, stats[0].UserId)
	assert.Equal(t, 10, stats[0].ChannelId)
	assert.Equal(t, "active", stats[0].ChannelName)
	assert.EqualValues(t, 1000, stats[0].NetQuota)
	assert.EqualValues(t, 400, stats[0].CostQuota)
	assert.EqualValues(t, 600, stats[0].GrossProfitQuota)
	assert.Equal(t, 99, stats[1].ChannelId)
	assert.EqualValues(t, 1, stats[1].ExcludedCostCount)
	assert.EqualValues(t, 500, stats[1].ExcludedNetQuota)

	query.GroupBy = UsageStatsGroupByDetail
	stats, total, err = GetUsageProfitStatsPage(query, 0, 10)

	require.NoError(t, err)
	assert.EqualValues(t, 2, total)
	require.Len(t, stats, 2)
	assert.Equal(t, 99, stats[1].ChannelId)
	assert.EqualValues(t, 0, stats[1].CostUnconfiguredCount)
	assert.EqualValues(t, 1, stats[1].ExcludedCostCount)
	assert.EqualValues(t, 500, stats[1].ExcludedNetQuota)
}

func truncateUsageDailyStatsForTest(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.Exec("DELETE FROM usage_daily_stats").Error)
	t.Cleanup(func() {
		_ = DB.Exec("DELETE FROM usage_daily_stats").Error
	})
}
