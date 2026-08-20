package model

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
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

func TestUsageStatsAgentScopeIncludesOnlyAgentAndDirectUsers(t *testing.T) {
	db := setupAgentTestDB(t)
	require.NoError(t, db.AutoMigrate(&UsageDailyStats{}))
	truncateUsageDailyStatsForTest(t)

	agent := User{Username: "usage-agent", Role: common.RoleAgentUser, Status: common.UserStatusEnabled, AffCode: "usage-agent-code"}
	managed := User{Username: "usage-managed", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "usage-managed-code"}
	otherAgent := User{Username: "usage-other-agent", Role: common.RoleAgentUser, Status: common.UserStatusEnabled, AffCode: "usage-other-agent-code"}
	otherManaged := User{Username: "usage-other-managed", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "usage-other-managed-code"}
	require.NoError(t, DB.Create(&agent).Error)
	require.NoError(t, DB.Create(&otherAgent).Error)
	managed.AgentId = agent.Id
	otherManaged.AgentId = otherAgent.Id
	require.NoError(t, DB.Create(&managed).Error)
	require.NoError(t, DB.Create(&otherManaged).Error)
	require.NoError(t, DB.Create(&[]UsageDailyStats{
		{StatDate: "2026-06-01", UserId: agent.Id, UsernameSnapshot: agent.Username, NetQuota: 100},
		{StatDate: "2026-06-01", UserId: managed.Id, UsernameSnapshot: managed.Username, NetQuota: 200},
		{StatDate: "2026-06-01", UserId: otherAgent.Id, UsernameSnapshot: otherAgent.Username, NetQuota: 400},
		{StatDate: "2026-06-01", UserId: otherManaged.Id, UsernameSnapshot: otherManaged.Username, NetQuota: 800},
	}).Error)

	rows, total, err := GetUsageUserStatsPage(UsageStatsQuery{
		StartDate: "2026-06-01",
		EndDate:   "2026-06-01",
		AgentId:   agent.Id,
		GroupBy:   UsageStatsGroupByUser,
	}, 0, 20)
	require.NoError(t, err)
	assert.EqualValues(t, 2, total)
	require.Len(t, rows, 2)
	assert.EqualValues(t, 200, rows[0].NetQuota)
	assert.Equal(t, managed.Username, rows[0].Username)
	assert.EqualValues(t, 100, rows[1].NetQuota)
	assert.Equal(t, agent.Username, rows[1].Username)

	rows, total, err = GetUsageUserStatsPage(UsageStatsQuery{
		StartDate: "2026-06-01",
		EndDate:   "2026-06-01",
		AgentId:   agent.Id,
		UserId:    otherManaged.Id,
		GroupBy:   UsageStatsGroupByUser,
	}, 0, 20)
	require.NoError(t, err)
	assert.Zero(t, total)
	assert.Empty(t, rows)

	totals, err := GetUsageStatsTotals(UsageStatsQuery{
		StartDate: "2026-06-01",
		EndDate:   "2026-06-01",
		AgentId:   agent.Id,
		Username:  otherManaged.Username,
	})
	require.NoError(t, err)
	assert.Zero(t, totals.NetQuota)
}

func TestUsageUserStatsDateGroupAggregatesEachUserPerDay(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&UsageDailyStats{}))
	truncateUsageDailyStatsForTest(t)
	require.NoError(t, DB.Create(&[]UsageDailyStats{
		{StatDate: "2026-06-01", UserId: 1, UsernameSnapshot: "alice", TokenId: 10, ModelName: "gpt-a", NetQuota: 400},
		{StatDate: "2026-06-01", UserId: 1, UsernameSnapshot: "alice", TokenId: 11, ModelName: "gpt-b", NetQuota: 600},
		{StatDate: "2026-06-01", UserId: 2, UsernameSnapshot: "bob", TokenId: 20, ModelName: "gpt-a", NetQuota: 1500},
		{StatDate: "2026-06-02", UserId: 1, UsernameSnapshot: "alice", TokenId: 10, ModelName: "gpt-a", NetQuota: 100},
		{StatDate: "2026-05-31", UserId: 3, UsernameSnapshot: "outside", TokenId: 30, ModelName: "gpt-a", NetQuota: 9999},
	}).Error)

	stats, total, err := GetUsageUserStatsPage(UsageStatsQuery{
		StartDate: "2026-06-01",
		EndDate:   "2026-06-02",
		GroupBy:   UsageStatsGroupByDate,
		SortBy:    UsageStatsSortByDate,
		SortOrder: UsageStatsSortOrderDesc,
	}, 0, 10)

	require.NoError(t, err)
	assert.EqualValues(t, 3, total)
	require.Len(t, stats, 3)
	assert.Equal(t, "2026-06-02", stats[0].StatDate)
	assert.Equal(t, 1, stats[0].UserId)
	assert.EqualValues(t, 100, stats[0].NetQuota)
	assert.Equal(t, "2026-06-01", stats[1].StatDate)
	assert.Equal(t, 2, stats[1].UserId)
	assert.Equal(t, "bob", stats[1].Username)
	assert.EqualValues(t, 1500, stats[1].NetQuota)
	assert.Equal(t, 1, stats[2].UserId)
	assert.Equal(t, "alice", stats[2].Username)
	assert.EqualValues(t, 1000, stats[2].NetQuota)
}

func TestUsageUserStatsFiltersChannelAcrossGroupingModes(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&UsageDailyStats{}))
	truncateUsageDailyStatsForTest(t)
	require.NoError(t, DB.Create(&[]UsageDailyStats{
		{StatDate: "2026-06-01", UserId: 1, TokenId: 10, ChannelId: 10, ModelName: "gpt-a", NetQuota: 100},
		{StatDate: "2026-06-01", UserId: 1, TokenId: 10, ChannelId: 20, ModelName: "gpt-a", NetQuota: 900},
		{StatDate: "2026-06-01", UserId: 1, TokenId: 11, ChannelId: 10, ModelName: "gpt-b", NetQuota: 200},
		{StatDate: "2026-06-01", UserId: 2, TokenId: 20, ChannelId: 10, ModelName: "gpt-a", NetQuota: 300},
		{StatDate: "2026-06-02", UserId: 1, TokenId: 10, ChannelId: 10, ModelName: "gpt-a", NetQuota: 400},
	}).Error)

	tests := []struct {
		groupBy   string
		wantTotal int64
	}{
		{groupBy: UsageStatsGroupByDate, wantTotal: 3},
		{groupBy: UsageStatsGroupByUser, wantTotal: 2},
		{groupBy: UsageStatsGroupByDetail, wantTotal: 4},
	}
	for _, test := range tests {
		t.Run(test.groupBy, func(t *testing.T) {
			query := UsageStatsQuery{
				StartDate: "2026-06-01",
				EndDate:   "2026-06-02",
				ChannelId: 10,
				GroupBy:   test.groupBy,
			}
			stats, total, err := GetUsageUserStatsPage(query, 0, 10)

			require.NoError(t, err)
			assert.Equal(t, test.wantTotal, total)
			var netQuota int64
			for _, row := range stats {
				netQuota += row.NetQuota
			}
			assert.EqualValues(t, 1000, netQuota)
		})
	}

	totals, err := GetUsageUserStatsTotals(UsageStatsQuery{
		StartDate: "2026-06-01",
		EndDate:   "2026-06-02",
		ChannelId: 10,
	})

	require.NoError(t, err)
	assert.EqualValues(t, 1000, totals.NetQuota)
}

func TestUsageChannelStatsDateGroupAggregatesEachChannelPerDay(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&UsageDailyStats{}))
	truncateUsageDailyStatsForTest(t)
	require.NoError(t, DB.Create(&[]UsageDailyStats{
		{StatDate: "2026-06-01", UserId: 1, TokenId: 10, ChannelId: 10, ChannelNameSnapshot: "channel-a", ModelName: "gpt-a", NetQuota: 300},
		{StatDate: "2026-06-01", UserId: 2, TokenId: 20, ChannelId: 10, ChannelNameSnapshot: "channel-a", ModelName: "gpt-b", NetQuota: 700},
		{StatDate: "2026-06-01", UserId: 1, TokenId: 10, ChannelId: 20, ChannelNameSnapshot: "channel-b", ModelName: "gpt-a", NetQuota: 1200},
		{StatDate: "2026-06-02", UserId: 1, TokenId: 10, ChannelId: 10, ChannelNameSnapshot: "channel-a", ModelName: "gpt-a", NetQuota: 50},
		{StatDate: "2026-05-31", UserId: 1, TokenId: 10, ChannelId: 30, ChannelNameSnapshot: "outside", ModelName: "gpt-a", NetQuota: 9999},
	}).Error)

	stats, total, err := GetUsageChannelStatsPage(UsageStatsQuery{
		StartDate: "2026-06-01",
		EndDate:   "2026-06-02",
		GroupBy:   UsageStatsGroupByDate,
		SortBy:    UsageStatsSortByDate,
		SortOrder: UsageStatsSortOrderDesc,
	}, 0, 10)

	require.NoError(t, err)
	assert.EqualValues(t, 3, total)
	require.Len(t, stats, 3)
	assert.Equal(t, "2026-06-02", stats[0].StatDate)
	assert.Equal(t, 10, stats[0].ChannelId)
	assert.EqualValues(t, 50, stats[0].NetQuota)
	assert.Equal(t, "2026-06-01", stats[1].StatDate)
	assert.Equal(t, 20, stats[1].ChannelId)
	assert.Equal(t, "channel-b", stats[1].ChannelName)
	assert.EqualValues(t, 1200, stats[1].NetQuota)
	assert.Equal(t, 10, stats[2].ChannelId)
	assert.Equal(t, "channel-a", stats[2].ChannelName)
	assert.EqualValues(t, 1000, stats[2].NetQuota)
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

func TestAggregateUsageDailyStatsCountsTaskSettlementAsAmountOnly(t *testing.T) {
	rows := aggregateUsageDailyStats("2026-06-01", []Log{
		{
			UserId: 1, TokenId: 10, ChannelId: 20, ModelName: "dreamina-seedance-2-0",
			Type: LogTypeConsume, Quota: 100, PromptTokens: 10, CompletionTokens: 5, UseTime: 2,
			Other: `{"is_task":true,"task_id":"task-1","cache_tokens":3}`,
		},
		{
			UserId: 1, TokenId: 10, ChannelId: 20, ModelName: "dreamina-seedance-2-0",
			Type: LogTypeConsume, Quota: 20, PromptTokens: 99, CompletionTokens: 88, UseTime: 30,
			Other: `{"task_id":"task-1","pre_consumed_quota":100,"actual_quota":120,"cache_tokens":77}`,
		},
	}, nil)

	require.Len(t, rows, 1)
	row := rows[0]
	assert.EqualValues(t, 1, row.RequestCount)
	assert.EqualValues(t, 10, row.PromptTokens)
	assert.EqualValues(t, 5, row.CompletionTokens)
	assert.EqualValues(t, 15, row.TotalTokens)
	assert.EqualValues(t, 3, row.CacheReadTokens)
	assert.EqualValues(t, 2, row.UseTimeSum)
	assert.EqualValues(t, 120, row.GrossQuota)
	assert.EqualValues(t, 120, row.NetQuota)
}

func TestRebuildUsageDailyStatsForDateStreamsLogsBeforeWritingSameSQLiteDatabase(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&UsageDailyStats{}))
	date := time.Date(2026, time.January, 15, 0, 0, 0, 0, time.Local)
	startUnix := date.Unix()
	endUnix := date.AddDate(0, 0, 1).Unix()
	statDate := date.Format("2006-01-02")
	channelId := 910015

	require.NoError(t, DB.Where("stat_date = ?", statDate).Delete(&UsageDailyStats{}).Error)
	require.NoError(t, DB.Where("created_at >= ? AND created_at < ?", startUnix, endUnix).Delete(&Log{}).Error)
	require.NoError(t, DB.Where("id = ?", channelId).Delete(&Channel{}).Error)
	t.Cleanup(func() {
		_ = DB.Where("stat_date = ?", statDate).Delete(&UsageDailyStats{}).Error
		_ = DB.Where("created_at >= ? AND created_at < ?", startUnix, endUnix).Delete(&Log{}).Error
		_ = DB.Where("id = ?", channelId).Delete(&Channel{}).Error
	})

	costRatio := 0.25
	settings, err := common.Marshal(dto.ChannelOtherSettings{
		CostRules: &dto.ChannelCostRules{DefaultRatio: &costRatio},
	})
	require.NoError(t, err)
	require.NoError(t, DB.Create(&Channel{
		Id:            channelId,
		Name:          "streamed-channel",
		Key:           "test-key",
		OtherSettings: string(settings),
	}).Error)

	logs := []Log{
		{
			UserId:           101,
			Username:         "alice-first",
			CreatedAt:        startUnix + 10,
			Type:             LogTypeConsume,
			TokenName:        "token-first",
			ModelName:        "gpt-streamed",
			PromptTokens:     100,
			CompletionTokens: 50,
			Quota:            1000,
			UseTime:          2,
			IsStream:         true,
			ChannelId:        channelId,
			TokenId:          201,
			Group:            "default",
			Other:            `{"upstream_model_name":"upstream-a","billing_source":"wallet","cache_tokens":10,"cache_creation_tokens":3,"cache_creation_tokens_5m":2,"cache_creation_tokens_1h":1,"audio_input":4,"audio_output":5,"image_input":6,"image_output":7,"frt":125.4,"group_ratio":0.5}`,
		},
		{
			UserId:    101,
			Username:  "alice-later",
			CreatedAt: startUnix + 20,
			Type:      LogTypeRefund,
			TokenName: "token-later",
			ModelName: "gpt-streamed",
			Quota:     -200,
			IsStream:  true,
			ChannelId: channelId,
			TokenId:   201,
			Group:     "default",
			Other:     `{"upstream_model_name":"upstream-a","billing_source":"wallet","group_ratio":0.5}`,
		},
		{
			CreatedAt: startUnix + 30,
			Type:      LogTypeError,
			Quota:     9999,
		},
		{
			CreatedAt: endUnix,
			Type:      LogTypeConsume,
			Quota:     9999,
		},
	}
	require.NoError(t, DB.Create(&logs).Error)

	require.NoError(t, rebuildUsageDailyStatsForDate(date))

	var rows []UsageDailyStats
	require.NoError(t, DB.Where("stat_date = ?", statDate).Find(&rows).Error)
	require.Len(t, rows, 1)
	row := rows[0]
	assert.Equal(t, "alice-first", row.UsernameSnapshot)
	assert.Equal(t, "token-first", row.TokenNameSnapshot)
	assert.Equal(t, "streamed-channel", row.ChannelNameSnapshot)
	assert.Equal(t, "upstream-a", row.UpstreamModelName)
	assert.Equal(t, "wallet", row.BillingSource)
	assert.EqualValues(t, 1, row.RequestCount)
	assert.EqualValues(t, 1, row.StreamCount)
	assert.EqualValues(t, 100, row.PromptTokens)
	assert.EqualValues(t, 50, row.CompletionTokens)
	assert.EqualValues(t, 150, row.TotalTokens)
	assert.EqualValues(t, 10, row.CacheReadTokens)
	assert.EqualValues(t, 3, row.CacheWriteTokens)
	assert.EqualValues(t, 2, row.CacheWrite5mTokens)
	assert.EqualValues(t, 1, row.CacheWrite1hTokens)
	assert.EqualValues(t, 4, row.AudioInputTokens)
	assert.EqualValues(t, 5, row.AudioOutputTokens)
	assert.EqualValues(t, 6, row.ImageInputTokens)
	assert.EqualValues(t, 7, row.ImageOutputTokens)
	assert.EqualValues(t, 1000, row.GrossQuota)
	assert.EqualValues(t, 200, row.RefundQuota)
	assert.EqualValues(t, 800, row.NetQuota)
	assert.EqualValues(t, 1600, row.CostBaseQuota)
	assert.EqualValues(t, 250000, row.CostRatioSnapshot)
	assert.EqualValues(t, 400, row.CostQuota)
	assert.EqualValues(t, 400, row.GrossProfitQuota)
	assert.EqualValues(t, 2, row.UseTimeSum)
	assert.EqualValues(t, 125, row.FirstResponseTimeSum)
	assert.Equal(t, "channel_default", row.CostRuleSnapshot)
}

func TestRepriceUsageDailyStatsForDateOnlyUpdatesCostSnapshots(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&UsageDailyStats{}))
	date := time.Date(2026, time.January, 18, 0, 0, 0, 0, time.Local)
	statDate := date.Format("2006-01-02")
	channelId := 910018
	deletedChannelId := 910019

	require.NoError(t, DB.Where("stat_date = ?", statDate).Delete(&UsageDailyStats{}).Error)
	require.NoError(t, DB.Where("id IN ?", []int{channelId, deletedChannelId}).Delete(&Channel{}).Error)
	t.Cleanup(func() {
		_ = DB.Where("stat_date = ?", statDate).Delete(&UsageDailyStats{}).Error
		_ = DB.Where("id IN ?", []int{channelId, deletedChannelId}).Delete(&Channel{}).Error
	})

	costRatio := 0.25
	settings, err := common.Marshal(dto.ChannelOtherSettings{
		CostRules: &dto.ChannelCostRules{DefaultRatio: &costRatio},
	})
	require.NoError(t, err)
	require.NoError(t, DB.Create(&Channel{
		Id:            channelId,
		Name:          "active-channel",
		Key:           "test-key",
		OtherSettings: string(settings),
	}).Error)

	original := []UsageDailyStats{
		{
			StatDate:             statDate,
			UserId:               101,
			UsernameSnapshot:     "alice",
			TokenId:              201,
			TokenNameSnapshot:    "main",
			ChannelId:            channelId,
			ChannelNameSnapshot:  "historical-name",
			ModelName:            "gpt-4.1",
			UpstreamModelName:    "gpt-4.1-2025-04-14",
			GroupName:            "vip",
			BillingSource:        "wallet",
			IsStream:             true,
			RequestCount:         3,
			StreamCount:          2,
			PromptTokens:         100,
			CompletionTokens:     50,
			TotalTokens:          150,
			GrossQuota:           1200,
			RefundQuota:          200,
			NetQuota:             1000,
			CostBaseQuota:        1600,
			CostRatioSnapshot:    900000,
			CostQuota:            1440,
			GrossProfitQuota:     -440,
			CostRuleSnapshot:     "old-rule",
			UseTimeSum:           9,
			FirstResponseTimeSum: 300,
			CreatedAt:            100,
			UpdatedAt:            100,
		},
		{
			StatDate:          statDate,
			UserId:            102,
			TokenId:           202,
			ChannelId:         deletedChannelId,
			ModelName:         "legacy-model",
			RequestCount:      1,
			NetQuota:          500,
			CostBaseQuota:     500,
			CostRatioSnapshot: 500000,
			CostQuota:         250,
			GrossProfitQuota:  250,
			CostRuleSnapshot:  "old-rule",
			CreatedAt:         100,
			UpdatedAt:         100,
		},
	}
	require.NoError(t, DB.Create(&original).Error)

	require.NoError(t, RepriceUsageDailyStatsForDateWithContext(context.Background(), date))

	var active UsageDailyStats
	require.NoError(t, DB.Where("stat_date = ? AND channel_id = ?", statDate, channelId).Take(&active).Error)
	assert.Equal(t, "alice", active.UsernameSnapshot)
	assert.Equal(t, "historical-name", active.ChannelNameSnapshot)
	assert.Equal(t, "vip", active.GroupName)
	assert.Equal(t, "wallet", active.BillingSource)
	assert.True(t, active.IsStream)
	assert.EqualValues(t, 3, active.RequestCount)
	assert.EqualValues(t, 2, active.StreamCount)
	assert.EqualValues(t, 100, active.PromptTokens)
	assert.EqualValues(t, 50, active.CompletionTokens)
	assert.EqualValues(t, 150, active.TotalTokens)
	assert.EqualValues(t, 1200, active.GrossQuota)
	assert.EqualValues(t, 200, active.RefundQuota)
	assert.EqualValues(t, 1000, active.NetQuota)
	assert.EqualValues(t, 1600, active.CostBaseQuota)
	assert.EqualValues(t, 250000, active.CostRatioSnapshot)
	assert.EqualValues(t, 400, active.CostQuota)
	assert.EqualValues(t, 600, active.GrossProfitQuota)
	assert.Equal(t, "channel_default", active.CostRuleSnapshot)
	assert.EqualValues(t, 9, active.UseTimeSum)
	assert.EqualValues(t, 300, active.FirstResponseTimeSum)
	assert.EqualValues(t, 100, active.CreatedAt)
	assert.Greater(t, active.UpdatedAt, int64(100))

	var deleted UsageDailyStats
	require.NoError(t, DB.Where("stat_date = ? AND channel_id = ?", statDate, deletedChannelId).Take(&deleted).Error)
	assert.EqualValues(t, usageCostDeletedChannel, deleted.CostRatioSnapshot)
	assert.Zero(t, deleted.CostQuota)
	assert.Zero(t, deleted.GrossProfitQuota)
	assert.Equal(t, "deleted_channel", deleted.CostRuleSnapshot)
}

func TestRepriceUsageDailyStatsForDateAllowsEmptyDate(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&UsageDailyStats{}))
	require.NoError(t, RepriceUsageDailyStatsForDateWithContext(
		context.Background(),
		time.Date(2040, time.January, 1, 0, 0, 0, 0, time.Local),
	))
}

func TestRebuildUsageDailyStatsForDateKeepsPreviousSnapshotWhenStreamingFails(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&UsageDailyStats{}))
	date := time.Date(2026, time.January, 16, 0, 0, 0, 0, time.Local)
	statDate := date.Format("2006-01-02")
	require.NoError(t, DB.Where("stat_date = ?", statDate).Delete(&UsageDailyStats{}).Error)
	t.Cleanup(func() {
		_ = DB.Where("stat_date = ?", statDate).Delete(&UsageDailyStats{}).Error
	})
	require.NoError(t, DB.Create(&UsageDailyStats{
		StatDate:          statDate,
		ModelName:         "existing-snapshot",
		RequestCount:      99,
		CostRatioSnapshot: usageCostUnknownRatio,
	}).Error)

	brokenLogDB, err := gorm.Open(sqlite.Open("file:usage-stats-stream-error?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, brokenLogDB.AutoMigrate(&Log{}))
	sqlDB, err := brokenLogDB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() {
		_ = sqlDB.Close()
	})
	require.NoError(t, brokenLogDB.Exec(
		"INSERT INTO logs (created_at, type, prompt_tokens) VALUES (?, ?, ?)",
		date.Unix()+1,
		LogTypeConsume,
		"not-an-integer",
	).Error)

	originalLogDB := LOG_DB
	LOG_DB = brokenLogDB
	t.Cleanup(func() {
		LOG_DB = originalLogDB
	})

	err = rebuildUsageDailyStatsForDate(date)
	require.Error(t, err)
	require.NoError(t, brokenLogDB.Exec("SELECT 1").Error, "stream rows must release the only database connection after failure")

	var snapshot UsageDailyStats
	require.NoError(t, DB.Where("stat_date = ?", statDate).Take(&snapshot).Error)
	assert.Equal(t, "existing-snapshot", snapshot.ModelName)
	assert.EqualValues(t, 99, snapshot.RequestCount)
}

func TestRebuildUsageDailyStatsForDateWithContextKeepsPreviousSnapshotWhenStreamIsCanceled(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&UsageDailyStats{}, &UsageSummaryRun{}))
	date := time.Date(2026, time.January, 17, 0, 0, 0, 0, time.Local)
	statDate := date.Format("2006-01-02")
	require.NoError(t, DB.Where("stat_date = ?", statDate).Delete(&UsageDailyStats{}).Error)
	require.NoError(t, DB.Where("stat_date = ?", statDate).Delete(&UsageSummaryRun{}).Error)
	t.Cleanup(func() {
		_ = DB.Where("stat_date = ?", statDate).Delete(&UsageDailyStats{}).Error
		_ = DB.Where("stat_date = ?", statDate).Delete(&UsageSummaryRun{}).Error
	})
	require.NoError(t, DB.Create(&UsageDailyStats{
		StatDate:          statDate,
		ModelName:         "snapshot-before-cancel",
		RequestCount:      77,
		CostRatioSnapshot: usageCostUnknownRatio,
	}).Error)

	cancelLogDB, err := gorm.Open(sqlite.Open("file:usage-stats-stream-cancel?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, cancelLogDB.AutoMigrate(&Log{}))
	require.NoError(t, cancelLogDB.Create(&Log{
		CreatedAt: date.Unix() + 1,
		Type:      LogTypeConsume,
		ModelName: "must-not-replace-snapshot",
	}).Error)
	sqlDB, err := cancelLogDB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() {
		_ = sqlDB.Close()
	})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	require.NoError(t, cancelLogDB.Callback().Row().After("gorm:row").Register(
		"test:cancel-usage-stats-stream",
		func(_ *gorm.DB) {
			cancel()
		},
	))
	originalLogDB := LOG_DB
	LOG_DB = cancelLogDB
	t.Cleanup(func() {
		LOG_DB = originalLogDB
	})

	err = RebuildUsageDailyStatsForDateWithContext(ctx, date, "context-cancel-test")
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, cancelLogDB.Exec("SELECT 1").Error, "canceled stream must release the only database connection")

	var snapshot UsageDailyStats
	require.NoError(t, DB.Where("stat_date = ?", statDate).Take(&snapshot).Error)
	assert.Equal(t, "snapshot-before-cancel", snapshot.ModelName)
	assert.EqualValues(t, 77, snapshot.RequestCount)
	var run UsageSummaryRun
	require.NoError(t, DB.Where("stat_date = ?", statDate).Take(&run).Error)
	assert.Equal(t, UsageSummaryStatusFailed, run.Status)
	assert.Equal(t, "context-cancel-test", run.InstanceId)
	assert.Contains(t, run.ErrorMessage, context.Canceled.Error())
	assert.NotZero(t, run.FinishedAt)
}

func TestMarkUsageSummaryRunFailedDoesNotOverwriteDifferentOwner(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&UsageSummaryRun{}))
	statDate := "2026-01-18"
	require.NoError(t, DB.Where("stat_date = ?", statDate).Delete(&UsageSummaryRun{}).Error)
	t.Cleanup(func() {
		_ = DB.Where("stat_date = ?", statDate).Delete(&UsageSummaryRun{}).Error
	})
	require.NoError(t, DB.Create(&UsageSummaryRun{
		StatDate:   statDate,
		Status:     UsageSummaryStatusRunning,
		InstanceId: "new-owner",
		StartedAt:  100,
	}).Error)

	err := markUsageSummaryRunFailedWithContext(context.Background(), statDate, 200, "old worker canceled", "old-owner")

	require.NoError(t, err)
	var run UsageSummaryRun
	require.NoError(t, DB.Where("stat_date = ?", statDate).Take(&run).Error)
	assert.Equal(t, UsageSummaryStatusRunning, run.Status)
	assert.Equal(t, "new-owner", run.InstanceId)
	assert.Zero(t, run.FinishedAt)
	assert.Empty(t, run.ErrorMessage)
}

func TestUsageStatsMainTableFilterDoesNotUseClickHouseLogDialect(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&UsageDailyStats{}))
	statDate := "2039-02-03"
	require.NoError(t, DB.Where("stat_date = ?", statDate).Delete(&UsageDailyStats{}).Error)
	t.Cleanup(func() {
		_ = DB.Where("stat_date = ?", statDate).Delete(&UsageDailyStats{}).Error
	})

	originalLogDatabaseType := common.LogDatabaseType()
	common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
	t.Cleanup(func() {
		common.SetLogDatabaseType(originalLogDatabaseType)
	})

	require.NoError(t, DB.Create(&[]UsageDailyStats{
		{StatDate: statDate, UserId: 9901, ModelName: "gpt_4-mini", RequestCount: 1, CostRatioSnapshot: usageCostUnknownRatio},
		{StatDate: statDate, UserId: 9902, ModelName: "gptX4-mini", RequestCount: 10, CostRatioSnapshot: usageCostUnknownRatio},
	}).Error)

	totals, err := GetUsageStatsTotals(UsageStatsQuery{
		StartDate: statDate,
		EndDate:   statDate,
		ModelName: "gpt_4%",
	})

	require.NoError(t, err)
	assert.EqualValues(t, 1, totals.RequestCount)
}

func TestGetUsageDailyStatsChannelSnapshotsLoadsMultipleBatches(t *testing.T) {
	const (
		firstChannelId = 920000
		channelCount   = 501
	)
	batchDB, err := gorm.Open(sqlite.Open("file:usage-stats-channel-batches?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, batchDB.AutoMigrate(&Channel{}))
	sqlDB, err := batchDB.DB()
	require.NoError(t, err)
	originalDB := DB
	DB = batchDB
	t.Cleanup(func() {
		DB = originalDB
		_ = sqlDB.Close()
	})

	channels := make([]Channel, 0, channelCount)
	channelIds := make(map[int]struct{}, channelCount+1)
	for i := 0; i < channelCount; i++ {
		id := firstChannelId + i
		channels = append(channels, Channel{Id: id, Name: "batch-channel", Key: "test-key"})
		channelIds[id] = struct{}{}
	}
	channelIds[firstChannelId+channelCount+1] = struct{}{}
	require.NoError(t, batchDB.CreateInBatches(channels, 100).Error)

	snapshots, err := getUsageDailyStatsChannelSnapshots(channelIds)

	require.NoError(t, err)
	assert.Len(t, snapshots, channelCount)
	assert.Equal(t, "batch-channel", snapshots[firstChannelId].Name)
	assert.Equal(t, "batch-channel", snapshots[firstChannelId+channelCount-1].Name)
	assert.NotContains(t, snapshots, firstChannelId+channelCount+1)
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

func TestUsageProfitStatsGroupsByDateAndOrdersNewestFirst(t *testing.T) {
	truncateUsageDailyStatsForTest(t)
	require.NoError(t, DB.Create(&[]UsageDailyStats{
		{
			StatDate:          "2026-06-01",
			UserId:            1,
			ChannelId:         10,
			ModelName:         "gpt-a",
			RequestCount:      2,
			NetQuota:          1000,
			CostRatioSnapshot: 400000,
			CostQuota:         400,
			GrossProfitQuota:  600,
		},
		{
			StatDate:          "2026-06-01",
			UserId:            2,
			ChannelId:         20,
			ModelName:         "gpt-b",
			RequestCount:      1,
			NetQuota:          300,
			CostRatioSnapshot: 500000,
			CostQuota:         150,
			GrossProfitQuota:  150,
		},
		{
			StatDate:          "2026-06-02",
			UserId:            1,
			ChannelId:         10,
			ModelName:         "gpt-a",
			RequestCount:      1,
			NetQuota:          100,
			CostRatioSnapshot: 400000,
			CostQuota:         40,
			GrossProfitQuota:  60,
		},
	}).Error)

	stats, total, err := GetUsageProfitStatsPage(UsageStatsQuery{
		StartDate: "2026-06-01",
		EndDate:   "2026-06-02",
		GroupBy:   UsageStatsGroupByDate,
	}, 0, 10)

	require.NoError(t, err)
	assert.EqualValues(t, 2, total)
	require.Len(t, stats, 2)
	assert.Equal(t, "2026-06-02", stats[0].StatDate)
	assert.EqualValues(t, 60, stats[0].GrossProfitQuota)
	assert.Equal(t, "2026-06-01", stats[1].StatDate)
	assert.EqualValues(t, 3, stats[1].RequestCount)
	assert.EqualValues(t, 750, stats[1].GrossProfitQuota)
	assert.Zero(t, stats[1].UserId)
	assert.Zero(t, stats[1].ChannelId)
}

func TestUsageProfitStatsOrdersByGrossMarginAndKeepsUnavailableRowsLast(t *testing.T) {
	truncateUsageDailyStatsForTest(t)
	require.NoError(t, DB.Create(&[]UsageDailyStats{
		{
			StatDate:          "2026-06-01",
			UserId:            1,
			UsernameSnapshot:  "high-margin",
			NetQuota:          1000,
			CostRatioSnapshot: 500000,
			GrossProfitQuota:  500,
		},
		{
			StatDate:          "2026-06-01",
			UserId:            2,
			UsernameSnapshot:  "low-margin",
			NetQuota:          1000,
			CostRatioSnapshot: 800000,
			GrossProfitQuota:  200,
		},
		{
			StatDate:          "2026-06-01",
			UserId:            3,
			UsernameSnapshot:  "unconfigured",
			NetQuota:          1000,
			CostRatioSnapshot: usageCostUnknownRatio,
			GrossProfitQuota:  900,
		},
	}).Error)

	query := UsageStatsQuery{
		StartDate: "2026-06-01",
		EndDate:   "2026-06-01",
		GroupBy:   UsageStatsGroupByUser,
		SortBy:    UsageStatsSortByProfitRate,
		SortOrder: UsageStatsSortOrderDesc,
	}
	stats, total, err := GetUsageProfitStatsPage(query, 0, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 3, total)
	require.Len(t, stats, 3)
	assert.Equal(t, []int{1, 2, 3}, []int{stats[0].UserId, stats[1].UserId, stats[2].UserId})

	query.SortOrder = UsageStatsSortOrderAsc
	stats, total, err = GetUsageProfitStatsPage(query, 0, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 3, total)
	require.Len(t, stats, 3)
	assert.Equal(t, []int{2, 1, 3}, []int{stats[0].UserId, stats[1].UserId, stats[2].UserId})
}

func truncateUsageDailyStatsForTest(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.Exec("DELETE FROM usage_daily_stats").Error)
	t.Cleanup(func() {
		_ = DB.Exec("DELETE FROM usage_daily_stats").Error
	})
}
