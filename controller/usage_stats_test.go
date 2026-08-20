package controller

import (
	"encoding/csv"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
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

func TestBuildSelfUsageStatsResponsesHideCostFields(t *testing.T) {
	userRows := []model.UsageUserStats{
		{
			StatDate:     "2026-06-01",
			UserId:       1,
			Username:     "alice",
			TokenName:    "main",
			ModelName:    "gpt-4.1",
			RequestCount: 1,
			NetQuota:     1000,
		},
	}
	totals := &model.UsageStatsTotals{
		RequestCount: 1,
		NetQuota:     1000,
	}

	userPayload, err := common.Marshal(buildSelfUsageUserStatsRows(userRows))
	require.NoError(t, err)
	assert.NotContains(t, string(userPayload), "cost_quota")
	assert.NotContains(t, string(userPayload), "gross_profit_quota")
	assert.NotContains(t, string(userPayload), "cost_unconfigured_count")

	totalsPayload, err := common.Marshal(buildSelfUsageStatsTotals(totals))
	require.NoError(t, err)
	assert.NotContains(t, string(totalsPayload), "cost_quota")
	assert.NotContains(t, string(totalsPayload), "gross_profit_quota")
	assert.NotContains(t, string(totalsPayload), "cost_unconfigured_count")
}

func TestUsageProfitTotalsExposeCostFields(t *testing.T) {
	totals := &model.UsageProfitTotals{
		RequestCount:          1,
		NetQuota:              1000,
		CostBaseQuota:         2000,
		CostQuota:             400,
		GrossProfitQuota:      600,
		CostUnconfiguredCount: 0,
	}

	payload, err := common.Marshal(totals)

	require.NoError(t, err)
	body := string(payload)
	assert.Contains(t, body, "cost_quota")
	assert.Contains(t, body, "gross_profit_quota")
	assert.Contains(t, body, "cost_unconfigured_count")
	assert.Contains(t, body, "cost_base_quota")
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

func TestParseSelfUsageStatsQueryIgnoresChannelFilter(t *testing.T) {
	gin.SetMode(gin.TestMode)

	yesterday := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	ctx := &gin.Context{}
	ctx.Request = httptest.NewRequest(
		http.MethodGet,
		"/api/usage-stats/self/user?start_date="+yesterday+"&end_date="+yesterday+"&channel_id=34",
		nil,
	)

	query, err := parseUsageStatsQuery(ctx, true)

	require.NoError(t, err)
	assert.Zero(t, query.ChannelId)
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

func TestParseUsageProfitStatsGroupByAllowsUserChannelDateOrDetail(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name     string
		rawQuery string
		want     string
	}{
		{name: "empty defaults to user", want: model.UsageStatsGroupByUser},
		{name: "detail is accepted", rawQuery: "group_by=detail", want: model.UsageStatsGroupByDetail},
		{name: "date is accepted", rawQuery: "group_by=date", want: model.UsageStatsGroupByDate},
		{name: "channel is accepted", rawQuery: "group_by=channel", want: model.UsageStatsGroupByChannel},
		{name: "user stays user", rawQuery: "group_by=user", want: model.UsageStatsGroupByUser},
		{name: "invalid falls back to user", rawQuery: "group_by=invalid", want: model.UsageStatsGroupByUser},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := &gin.Context{}
			target := "/api/usage-stats/profit"
			if tt.rawQuery != "" {
				target += "?" + tt.rawQuery
			}
			ctx.Request = httptest.NewRequest(http.MethodGet, target, nil)

			assert.Equal(t, tt.want, parseUsageProfitStatsGroupBy(ctx))
		})
	}
}

func TestUsageProfitStatsSerializesDateOnlyForDateDimension(t *testing.T) {
	withoutDate, err := common.Marshal(model.UsageProfitStats{UserId: 1})
	require.NoError(t, err)
	assert.NotContains(t, string(withoutDate), `"stat_date"`)

	withDate, err := common.Marshal(model.UsageProfitStats{StatDate: "2026-06-02"})
	require.NoError(t, err)
	assert.Contains(t, string(withDate), `"stat_date":"2026-06-02"`)
}

func TestRecordUsageStatsAuditCreatesManageLogWithDateRange(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}))

	user := &model.User{
		Username: "stats-auditor",
		Role:     common.RoleAdminUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/usage-stats/user/export", nil)
	ctx.Request.RemoteAddr = "203.0.113.10:12345"
	ctx.Set("id", user.Id)
	ctx.Set("username", user.Username)
	ctx.Set("role", user.Role)

	recordUsageStatsAudit(ctx, "usage_stats.export.user", model.UsageStatsQuery{
		StartDate: "2026-07-01",
		EndDate:   "2026-07-20",
		GroupBy:   model.UsageStatsGroupByDate,
	}, map[string]interface{}{
		"scope": "all",
	})

	var auditLog model.Log
	require.NoError(t, db.Order("id DESC").First(&auditLog).Error)
	assert.Equal(t, model.LogTypeManage, auditLog.Type)
	assert.Equal(t, user.Id, auditLog.UserId)
	assert.Equal(t, user.Username, auditLog.Username)
	assert.Equal(t, "203.0.113.10", auditLog.Ip)
	assert.Equal(t, "Exported user usage statistics (2026-07-01 to 2026-07-20)", auditLog.Content)

	var other struct {
		Op struct {
			Action string `json:"action"`
			Params struct {
				StartDate string `json:"startDate"`
				EndDate   string `json:"endDate"`
				GroupBy   string `json:"groupBy"`
				Scope     string `json:"scope"`
			} `json:"params"`
		} `json:"op"`
	}
	require.NoError(t, common.UnmarshalJsonStr(auditLog.Other, &other))
	assert.Equal(t, "usage_stats.export.user", other.Op.Action)
	assert.Equal(t, "2026-07-01", other.Op.Params.StartDate)
	assert.Equal(t, "2026-07-20", other.Op.Params.EndDate)
	assert.Equal(t, model.UsageStatsGroupByDate, other.Op.Params.GroupBy)
	assert.Equal(t, "all", other.Op.Params.Scope)
	assert.True(t, common.GetContextKeyBool(ctx, constant.ContextKeyAuditLogged))
}

func TestWriteProfitStatsCSVDateGroupUsesDateDimension(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)

	writeProfitStatsCSV(ctx, []model.UsageProfitStats{
		{StatDate: "2026-06-02", RequestCount: 3, GrossProfitQuota: 120},
	}, model.UsageStatsGroupByDate)

	records, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(recorder.Body.String(), "\ufeff"))).ReadAll()
	require.NoError(t, err)
	require.Len(t, records, 2)
	assert.Equal(t, "日期", records[0][0])
	assert.Equal(t, "2026-06-02", records[1][0])
	assert.Len(t, records[1], len(records[0]))
}

func TestUsageStatsCSVDateGroupIncludesScopedEntity(t *testing.T) {
	assert.Equal(t,
		[]string{"日期", "用户名", "用户备注"},
		buildUserStatsCSVHeader(true, model.UsageStatsGroupByDate)[:3],
	)
	assert.Equal(t,
		[]string{"2026-06-02", "alice", "重点客户"},
		buildUserStatsCSVRecord(model.UsageUserStats{
			StatDate:   "2026-06-02",
			UserId:     1,
			Username:   "alice",
			UserRemark: "重点客户",
		}, true, model.UsageStatsGroupByDate)[:3],
	)
	assert.Equal(t,
		[]string{"日期", "渠道名称"},
		buildChannelStatsCSVHeader(model.UsageStatsGroupByDate)[:2],
	)
	assert.Equal(t,
		[]string{"2026-06-02", "channel-a"},
		buildChannelStatsCSVRecord(model.UsageChannelStats{
			StatDate:    "2026-06-02",
			ChannelId:   10,
			ChannelName: "channel-a",
		}, model.UsageStatsGroupByDate)[:2],
	)
}

func TestNormalizeUsageStatsSortByKeepsCostSortOnlyForProfit(t *testing.T) {
	assert.Equal(t, "", normalizeUsageStatsSortBy(model.UsageStatsSortByCost, false))
	assert.Equal(t, "", normalizeUsageStatsSortBy(model.UsageStatsSortByProfit, false))
	assert.Equal(t, "", normalizeUsageStatsSortBy(model.UsageStatsSortByProfitRate, false))
	assert.Equal(t, model.UsageStatsSortByCost, normalizeUsageStatsSortBy(model.UsageStatsSortByCost, true))
	assert.Equal(t, model.UsageStatsSortByProfitRate, normalizeUsageStatsSortBy(model.UsageStatsSortByProfitRate, true))
	assert.Equal(t, model.UsageStatsSortByNetQuota, normalizeUsageStatsSortBy(model.UsageStatsSortByNetQuota, false))
}

func TestUsageUserStatsQueryKeepsChannelFilter(t *testing.T) {
	query := usageUserStatsQuery(model.UsageStatsQuery{
		ChannelId: 34,
		SortBy:    model.UsageStatsSortByNetQuota,
	})

	assert.Equal(t, 34, query.ChannelId)
	assert.Equal(t, model.UsageStatsSortByNetQuota, query.SortBy)
}

func TestUsageProfitStatsQueryClearsUserFiltersForChannelGroup(t *testing.T) {
	query := usageProfitStatsQuery(model.UsageStatsQuery{
		GroupBy:       model.UsageStatsGroupByChannel,
		UserId:        12,
		Username:      "alice",
		UserRemark:    "finance",
		TokenName:     "token-a",
		BillingSource: "wallet",
		ChannelId:     34,
		ModelName:     "gpt-4.1",
	})

	assert.Equal(t, model.UsageStatsGroupByChannel, query.GroupBy)
	assert.EqualValues(t, 0, query.UserId)
	assert.Empty(t, query.Username)
	assert.Empty(t, query.UserRemark)
	assert.Empty(t, query.TokenName)
	assert.Empty(t, query.BillingSource)
	assert.EqualValues(t, 34, query.ChannelId)
	assert.Equal(t, "gpt-4.1", query.ModelName)
}
