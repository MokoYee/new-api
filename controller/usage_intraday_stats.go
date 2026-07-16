package controller

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

type usageIntradayStatsResponse struct {
	Items        any    `json:"items"`
	Totals       any    `json:"totals"`
	Total        int64  `json:"total"`
	Page         int    `json:"page"`
	PageSize     int    `json:"page_size"`
	StatDate     string `json:"stat_date"`
	GroupBy      string `json:"group_by"`
	AsOf         int64  `json:"as_of"`
	Provisional  bool   `json:"provisional"`
	QuotaPerUnit int64  `json:"quota_per_unit"`
}

// GetUsageIntradayUserStats 返回具备用量分析权限的用户可查看的全局今日用量。
func GetUsageIntradayUserStats(c *gin.Context) {
	query, err := parseUsageIntradayUserQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeUsageIntradayUserStats(c, query, false)
}

// GetSelfUsageIntradayUserStats 返回当前登录用户自己的今日用量。
func GetSelfUsageIntradayUserStats(c *gin.Context) {
	query, err := parseUsageIntradayUserQuery(c, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.UserId = c.GetInt("id")
	writeUsageIntradayUserStats(c, query, true)
}

func parseUsageIntradayUserQuery(c *gin.Context, self bool) (model.UsageStatsQuery, error) {
	today := time.Now().Format("2006-01-02")
	query := model.UsageStatsQuery{
		StartDate:     today,
		EndDate:       today,
		TokenName:     c.Query("token_name"),
		ModelName:     c.Query("model_name"),
		GroupName:     c.Query("group_name"),
		BillingSource: c.Query("billing_source"),
		GroupBy:       model.UsageStatsGroupByUser,
		SortBy:        normalizeUsageStatsSortBy(c.Query("sort_by"), false),
		SortOrder:     c.Query("sort_order"),
	}
	if self {
		return query, nil
	}
	channelId, err := parseOptionalPositiveInt(c, "channel_id")
	if err != nil {
		return query, err
	}
	userId, err := parseOptionalPositiveInt(c, "user_id")
	if err != nil {
		return query, err
	}
	query.ChannelId = channelId
	query.UserId = userId
	query.Username = c.Query("username")
	query.UserRemark = c.Query("user_remark")
	return query, nil
}
func writeUsageIntradayUserStats(c *gin.Context, query model.UsageStatsQuery, self bool) {
	c.Header("Cache-Control", "private, no-store")
	pageInfo := common.GetPageQuery(c)
	if pageInfo.Page < 1 {
		pageInfo.Page = 1
	}
	if pageInfo.PageSize < 1 {
		pageInfo.PageSize = common.ItemsPerPage
	}
	rows, total, err := model.GetUsageIntradayUserStatsPage(
		c.Request.Context(), query, pageInfo.GetStartIdx(), pageInfo.GetPageSize(),
	)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	totals, err := model.GetUsageIntradayUserStatsTotals(c.Request.Context(), query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	state, err := model.GetUsageIntradayUserState(c.Request.Context())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	asOf := int64(0)
	if state != nil && state.StatDate == query.StartDate {
		asOf = state.AsOf
	}
	items := any(rows)
	totalsPayload := any(totals)
	if self {
		clearUsageUserStatsRemarks(rows)
		items = buildSelfUsageUserStatsRows(rows)
		totalsPayload = buildSelfUsageStatsTotals(totals)
	}
	common.ApiSuccess(c, usageIntradayStatsResponse{
		Items:        items,
		Totals:       totalsPayload,
		Total:        total,
		Page:         pageInfo.GetPage(),
		PageSize:     pageInfo.GetPageSize(),
		StatDate:     query.StartDate,
		GroupBy:      query.GroupBy,
		AsOf:         asOf,
		Provisional:  true,
		QuotaPerUnit: int64(common.QuotaPerUnit),
	})
}
