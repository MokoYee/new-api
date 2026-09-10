package controller

import (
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
		{
			name:         "channel user is accepted only for channel stats",
			rawQuery:     "group_by=channel_user",
			defaultValue: model.UsageStatsGroupByChannel,
			want:         model.UsageStatsGroupByChannelUser,
		},
		{
			name:         "channel user is rejected for user stats",
			rawQuery:     "group_by=channel_user",
			defaultValue: model.UsageStatsGroupByUser,
			want:         model.UsageStatsGroupByDetail,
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

func TestRecordUsageStatsAuditCreatesManageLogWithDateRange(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.AuditLog{}))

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

	var auditLog model.AuditLog
	require.NoError(t, model.LOG_DB.Order("id DESC").First(&auditLog).Error)
	assert.Equal(t, model.AuditCategoryOperation, auditLog.Category)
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
	otherBytes, err := common.Marshal(auditLog.Other)
	require.NoError(t, err)
	require.NoError(t, common.UnmarshalJsonStr(string(otherBytes), &other))
	assert.Equal(t, "usage_stats.export.user", other.Op.Action)
	assert.Equal(t, "2026-07-01", other.Op.Params.StartDate)
	assert.Equal(t, "2026-07-20", other.Op.Params.EndDate)
	assert.Equal(t, model.UsageStatsGroupByDate, other.Op.Params.GroupBy)
	assert.Equal(t, "all", other.Op.Params.Scope)
	assert.True(t, common.GetContextKeyBool(ctx, constant.ContextKeyAuditLogged))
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
	assert.Equal(t,
		[]string{"渠道名称", "用户名", "模型"},
		buildChannelStatsCSVHeader(model.UsageStatsGroupByChannelUser)[:3],
	)
	assert.Equal(t,
		[]string{"channel-a", "alice", "gpt-a"},
		buildChannelStatsCSVRecord(model.UsageChannelStats{
			ChannelId:   10,
			ChannelName: "channel-a",
			Username:    "alice",
			ModelName:   "gpt-a",
		}, model.UsageStatsGroupByChannelUser)[:3],
	)
}

func TestUsageUserStatsQueryKeepsChannelFilter(t *testing.T) {
	query := usageUserStatsQuery(model.UsageStatsQuery{
		ChannelId: 34,
		SortBy:    model.UsageStatsSortByNetQuota,
	})

	assert.Equal(t, 34, query.ChannelId)
	assert.Equal(t, model.UsageStatsSortByNetQuota, query.SortBy)
}

func TestUsageChannelStatsQueryKeepsUsernameFilter(t *testing.T) {
	query := usageChannelStatsQuery(model.UsageStatsQuery{
		Username: "alice",
		UserId:   34,
	})

	assert.Equal(t, "alice", query.Username)
	assert.Zero(t, query.UserId)
}
