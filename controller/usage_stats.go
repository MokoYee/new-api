package controller

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type usageStatsResponse struct {
	Items        any    `json:"items"`
	Totals       any    `json:"totals,omitempty"`
	Total        int64  `json:"total"`
	Page         int    `json:"page"`
	PageSize     int    `json:"page_size"`
	LatestDate   string `json:"latest_date"`
	StartDate    string `json:"start_date"`
	EndDate      string `json:"end_date"`
	QuotaPerUnit int64  `json:"quota_per_unit"`
}

type usageStatsRebuildRequest struct {
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
}

type usageStatsRebuildResponse struct {
	Count     int      `json:"count"`
	StartDate string   `json:"start_date"`
	EndDate   string   `json:"end_date"`
	Dates     []string `json:"dates"`
	Status    string   `json:"status"`
}

type usageSelfSummaryStats struct {
	StatDate             string `json:"stat_date"`
	RequestCount         int64  `json:"request_count"`
	StreamCount          int64  `json:"stream_count"`
	ActiveModelCount     int64  `json:"active_model_count"`
	PromptTokens         int64  `json:"prompt_tokens"`
	CompletionTokens     int64  `json:"completion_tokens"`
	TotalTokens          int64  `json:"total_tokens"`
	CacheReadTokens      int64  `json:"cache_read_tokens"`
	CacheWriteTokens     int64  `json:"cache_write_tokens"`
	CacheWrite5mTokens   int64  `json:"cache_write_5m_tokens"`
	CacheWrite1hTokens   int64  `json:"cache_write_1h_tokens"`
	AudioInputTokens     int64  `json:"audio_input_tokens"`
	AudioOutputTokens    int64  `json:"audio_output_tokens"`
	ImageInputTokens     int64  `json:"image_input_tokens"`
	ImageOutputTokens    int64  `json:"image_output_tokens"`
	GrossQuota           int64  `json:"gross_quota"`
	RefundQuota          int64  `json:"refund_quota"`
	NetQuota             int64  `json:"net_quota"`
	UseTimeSum           int64  `json:"use_time_sum"`
	FirstResponseTimeSum int64  `json:"first_response_time_sum"`
}

type usageSelfUserStats struct {
	StatDate             string `json:"stat_date"`
	UserId               int    `json:"user_id"`
	Username             string `json:"username"`
	TokenId              int    `json:"token_id"`
	TokenName            string `json:"token_name"`
	ModelName            string `json:"model_name"`
	UpstreamModelName    string `json:"upstream_model_name"`
	BillingSource        string `json:"billing_source"`
	RequestCount         int64  `json:"request_count"`
	StreamCount          int64  `json:"stream_count"`
	PromptTokens         int64  `json:"prompt_tokens"`
	CompletionTokens     int64  `json:"completion_tokens"`
	TotalTokens          int64  `json:"total_tokens"`
	CacheReadTokens      int64  `json:"cache_read_tokens"`
	CacheWriteTokens     int64  `json:"cache_write_tokens"`
	CacheWrite5mTokens   int64  `json:"cache_write_5m_tokens"`
	CacheWrite1hTokens   int64  `json:"cache_write_1h_tokens"`
	AudioInputTokens     int64  `json:"audio_input_tokens"`
	AudioOutputTokens    int64  `json:"audio_output_tokens"`
	ImageInputTokens     int64  `json:"image_input_tokens"`
	ImageOutputTokens    int64  `json:"image_output_tokens"`
	GrossQuota           int64  `json:"gross_quota"`
	RefundQuota          int64  `json:"refund_quota"`
	NetQuota             int64  `json:"net_quota"`
	UseTimeSum           int64  `json:"use_time_sum"`
	FirstResponseTimeSum int64  `json:"first_response_time_sum"`
}

type usageSelfTotals struct {
	RequestCount         int64 `json:"request_count"`
	StreamCount          int64 `json:"stream_count"`
	PromptTokens         int64 `json:"prompt_tokens"`
	CompletionTokens     int64 `json:"completion_tokens"`
	TotalTokens          int64 `json:"total_tokens"`
	CacheReadTokens      int64 `json:"cache_read_tokens"`
	CacheWriteTokens     int64 `json:"cache_write_tokens"`
	CacheWrite5mTokens   int64 `json:"cache_write_5m_tokens"`
	CacheWrite1hTokens   int64 `json:"cache_write_1h_tokens"`
	AudioInputTokens     int64 `json:"audio_input_tokens"`
	AudioOutputTokens    int64 `json:"audio_output_tokens"`
	ImageInputTokens     int64 `json:"image_input_tokens"`
	ImageOutputTokens    int64 `json:"image_output_tokens"`
	GrossQuota           int64 `json:"gross_quota"`
	RefundQuota          int64 `json:"refund_quota"`
	NetQuota             int64 `json:"net_quota"`
	UseTimeSum           int64 `json:"use_time_sum"`
	FirstResponseTimeSum int64 `json:"first_response_time_sum"`
}

func GetUsageChannelStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.GroupBy = parseUsageStatsGroupBy(c, model.UsageStatsGroupByChannel)
	query = usageChannelStatsQuery(query)
	pageInfo := common.GetPageQuery(c)
	rows, total, err := model.GetUsageChannelStatsPage(query, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	totals, err := model.GetUsageStatsTotals(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeUsageStatsResponse(c, rows, totals, query, total, pageInfo.GetPage(), pageInfo.GetPageSize())
}

func ExportUsageChannelStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.GroupBy = parseUsageStatsGroupBy(c, model.UsageStatsGroupByChannel)
	query = usageChannelStatsQuery(query)
	rows, err := model.GetUsageChannelStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordUsageStatsAudit(c, "usage_stats.export.channel", query, map[string]interface{}{
		"scope": "all",
	})
	writeCSV(c, "usage-channel-stats", buildChannelStatsCSVHeader(query.GroupBy), func(w *csv.Writer) error {
		for _, row := range rows {
			if err := w.Write(buildChannelStatsCSVRecord(row, query.GroupBy)); err != nil {
				return err
			}
		}
		return nil
	})
}

func buildChannelStatsCSVHeader(groupBy string) []string {
	header := []string{}
	switch groupBy {
	case model.UsageStatsGroupByDate:
		header = append(header, "日期", "渠道名称")
	case model.UsageStatsGroupByChannel:
		header = append(header, "渠道名称")
	default:
		header = append(header, "日期", "渠道名称", "模型", "上游模型")
	}
	return append(header,
		"请求次数", "输入Token", "输出Token", "总Token",
		"缓存读取Token", "缓存写入Token", "缓存写入5m Token", "缓存写入1h Token", "音频输入Token", "音频输出Token",
		"图片输入Token", "图片输出Token", "下游消费额度", "下游消费金额", "退款额度", "净消费额度", "净消费金额",
	)
}

func buildChannelStatsCSVRecord(row model.UsageChannelStats, groupBy string) []string {
	record := []string{}
	switch groupBy {
	case model.UsageStatsGroupByDate:
		record = append(record, row.StatDate, displayNameOrId(row.ChannelName, row.ChannelId))
	case model.UsageStatsGroupByChannel:
		record = append(record, displayNameOrId(row.ChannelName, row.ChannelId))
	default:
		record = append(record, row.StatDate, displayNameOrId(row.ChannelName, row.ChannelId), row.ModelName, row.UpstreamModelName)
	}
	return append(record,
		formatInt64(row.RequestCount),
		formatInt64(row.PromptTokens),
		formatInt64(row.CompletionTokens),
		formatInt64(row.TotalTokens),
		formatInt64(row.CacheReadTokens),
		formatInt64(row.CacheWriteTokens),
		formatInt64(row.CacheWrite5mTokens),
		formatInt64(row.CacheWrite1hTokens),
		formatInt64(row.AudioInputTokens),
		formatInt64(row.AudioOutputTokens),
		formatInt64(row.ImageInputTokens),
		formatInt64(row.ImageOutputTokens),
		formatInt64(row.GrossQuota),
		formatQuotaAmount(row.GrossQuota),
		formatInt64(row.RefundQuota),
		formatInt64(row.NetQuota),
		formatQuotaAmount(row.NetQuota),
	)
}

func GetUsageUserStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.GroupBy = parseUsageStatsGroupBy(c, model.UsageStatsGroupByUser)
	query = usageUserStatsQuery(query)
	pageInfo := common.GetPageQuery(c)
	rows, total, err := model.GetUsageUserStatsPage(query, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	totals, err := model.GetUsageUserStatsTotals(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeUsageStatsResponse(c, rows, totals, query, total, pageInfo.GetPage(), pageInfo.GetPageSize())
}

func ExportUsageUserStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.GroupBy = parseUsageStatsGroupBy(c, model.UsageStatsGroupByUser)
	query = usageUserStatsQuery(query)
	rows, err := model.GetUsageUserStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordUsageStatsAudit(c, "usage_stats.export.user", query, map[string]interface{}{
		"scope": "all",
	})
	writeUserStatsCSV(c, rows, true, query.GroupBy)
}

func GetSelfUsageUserStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.UserId = c.GetInt("id")
	query = usageUserStatsQuery(query)
	pageInfo := common.GetPageQuery(c)
	rows, total, err := model.GetUsageUserStatsPage(query, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	totals, err := model.GetUsageStatsTotals(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	clearUsageUserStatsRemarks(rows)
	writeUsageStatsResponse(c, buildSelfUsageUserStatsRows(rows), buildSelfUsageStatsTotals(totals), query, total, pageInfo.GetPage(), pageInfo.GetPageSize())
}

func ExportSelfUsageUserStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.UserId = c.GetInt("id")
	query = usageUserStatsQuery(query)
	rows, err := model.GetUsageUserStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordUsageStatsAudit(c, "usage_stats.export.user", query, map[string]interface{}{
		"scope": "self",
	})
	writeUserStatsCSV(c, rows, false, model.UsageStatsGroupByDetail)
}

func GetManagedUsageUserStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.AgentId = c.GetInt("id")
	query = managedUsageUserStatsQuery(query)
	query.GroupBy = parseUsageStatsGroupBy(c, model.UsageStatsGroupByUser)
	pageInfo := common.GetPageQuery(c)
	rows, total, err := model.GetUsageUserStatsPage(query, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	totals, err := model.GetUsageUserStatsTotals(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	clearUsageUserStatsRemarks(rows)
	writeUsageStatsResponse(c, buildSelfUsageUserStatsRows(rows), buildSelfUsageStatsTotals(totals), query, total, pageInfo.GetPage(), pageInfo.GetPageSize())
}

func ExportManagedUsageUserStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.AgentId = c.GetInt("id")
	query = managedUsageUserStatsQuery(query)
	query.GroupBy = parseUsageStatsGroupBy(c, model.UsageStatsGroupByUser)
	rows, err := model.GetUsageUserStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordUsageStatsAudit(c, "usage_stats.export.user", query, map[string]interface{}{
		"scope": "managed",
	})
	writeUserStatsCSV(c, rows, true, query.GroupBy, false)
}

func writeUserStatsCSV(c *gin.Context, rows []model.UsageUserStats, includeUser bool, groupBy string, includeUserRemark ...bool) {
	showUserRemark := includeUser && (len(includeUserRemark) == 0 || includeUserRemark[0])
	header := buildUserStatsCSVHeader(includeUser, groupBy, showUserRemark)
	writeCSV(c, "usage-user-stats", header, func(w *csv.Writer) error {
		for _, row := range rows {
			record := buildUserStatsCSVRecord(row, includeUser, groupBy, showUserRemark)
			if err := w.Write(record); err != nil {
				return err
			}
		}
		return nil
	})
}

func buildUserStatsCSVHeader(includeUser bool, groupBy string, includeUserRemark ...bool) []string {
	showUserRemark := includeUser && (len(includeUserRemark) == 0 || includeUserRemark[0])
	header := []string{}
	switch groupBy {
	case model.UsageStatsGroupByDate:
		header = append(header, "日期")
		if includeUser {
			header = append(header, "用户名")
			if showUserRemark {
				header = append(header, "用户备注")
			}
		}
	case model.UsageStatsGroupByUser:
		header = append(header, "用户名")
		if showUserRemark {
			header = append(header, "用户备注")
		}
	default:
		header = append(header, "日期")
		if includeUser {
			header = append(header, "用户名")
			if showUserRemark {
				header = append(header, "用户备注")
			}
		}
		header = append(header, "令牌名称", "模型", "上游模型", "计费来源")
	}
	header = append(header,
		"请求次数", "输入Token", "输出Token", "总Token", "缓存读取Token", "缓存写入Token", "缓存写入5m Token", "缓存写入1h Token",
		"音频输入Token", "音频输出Token", "图片输入Token", "图片输出Token", "用户消费金额",
		"退款金额", "净消费金额", "平均单次消费金额",
	)
	return header
}

func buildUserStatsCSVRecord(row model.UsageUserStats, includeUser bool, groupBy string, includeUserRemark ...bool) []string {
	showUserRemark := includeUser && (len(includeUserRemark) == 0 || includeUserRemark[0])
	record := []string{}
	switch groupBy {
	case model.UsageStatsGroupByDate:
		record = append(record, row.StatDate)
		if includeUser {
			record = append(record, displayNameOrId(row.Username, row.UserId))
			if showUserRemark {
				record = append(record, row.UserRemark)
			}
		}
	case model.UsageStatsGroupByUser:
		record = append(record, displayNameOrId(row.Username, row.UserId))
		if showUserRemark {
			record = append(record, row.UserRemark)
		}
	default:
		record = append(record, row.StatDate)
		if includeUser {
			record = append(record, displayNameOrId(row.Username, row.UserId))
			if showUserRemark {
				record = append(record, row.UserRemark)
			}
		}
		record = append(record, displayNameOrId(row.TokenName, row.TokenId), row.ModelName, row.UpstreamModelName, formatBillingSource(row.BillingSource))
	}
	record = append(record,
		formatInt64(row.RequestCount),
		formatInt64(row.PromptTokens),
		formatInt64(row.CompletionTokens),
		formatInt64(row.TotalTokens),
		formatInt64(row.CacheReadTokens),
		formatInt64(row.CacheWriteTokens),
		formatInt64(row.CacheWrite5mTokens),
		formatInt64(row.CacheWrite1hTokens),
		formatInt64(row.AudioInputTokens),
		formatInt64(row.AudioOutputTokens),
		formatInt64(row.ImageInputTokens),
		formatInt64(row.ImageOutputTokens),
		formatQuotaAmount(row.GrossQuota),
		formatQuotaAmount(row.RefundQuota),
		formatQuotaAmount(row.NetQuota),
		formatAverageQuotaAmount(row.NetQuota, row.RequestCount),
	)
	return record
}

func GetUsageSummaryStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query = usageSummaryStatsQuery(query)
	pageInfo := common.GetPageQuery(c)
	rows, total, err := model.GetUsageSummaryStatsPage(query, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	totals, err := model.GetUsageStatsTotals(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeUsageStatsResponse(c, rows, totals, query, total, pageInfo.GetPage(), pageInfo.GetPageSize())
}

func ExportUsageSummaryStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query = usageSummaryStatsQuery(query)
	rows, err := model.GetUsageSummaryStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordUsageStatsAudit(c, "usage_stats.export.summary", query, map[string]interface{}{
		"scope": "all",
	})
	writeSummaryStatsCSV(c, rows, true)
}

func GetSelfUsageSummaryStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.UserId = c.GetInt("id")
	query = usageSummaryStatsQuery(query)
	pageInfo := common.GetPageQuery(c)
	rows, total, err := model.GetUsageSummaryStatsPage(query, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	totals, err := model.GetUsageStatsTotals(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeUsageStatsResponse(c, buildSelfUsageSummaryStatsRows(rows), buildSelfUsageStatsTotals(totals), query, total, pageInfo.GetPage(), pageInfo.GetPageSize())
}

func ExportSelfUsageSummaryStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.UserId = c.GetInt("id")
	query = usageSummaryStatsQuery(query)
	rows, err := model.GetUsageSummaryStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordUsageStatsAudit(c, "usage_stats.export.summary", query, map[string]interface{}{
		"scope": "self",
	})
	writeSummaryStatsCSV(c, rows, false)
}

func GetManagedUsageSummaryStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.AgentId = c.GetInt("id")
	query = managedUsageSummaryStatsQuery(query)
	pageInfo := common.GetPageQuery(c)
	rows, total, err := model.GetUsageSummaryStatsPage(query, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	totals, err := model.GetUsageStatsTotals(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeUsageStatsResponse(c, buildSelfUsageSummaryStatsRows(rows), buildSelfUsageStatsTotals(totals), query, total, pageInfo.GetPage(), pageInfo.GetPageSize())
}

func ExportManagedUsageSummaryStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.AgentId = c.GetInt("id")
	query = managedUsageSummaryStatsQuery(query)
	rows, err := model.GetUsageSummaryStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordUsageStatsAudit(c, "usage_stats.export.summary", query, map[string]interface{}{
		"scope": "managed",
	})
	writeSummaryStatsCSV(c, rows, false)
}

func GetUsageProfitStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.GroupBy = parseUsageProfitStatsGroupBy(c)
	query = usageProfitStatsQuery(query)
	pageInfo := common.GetPageQuery(c)
	rows, total, err := model.GetUsageProfitStatsPage(query, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	totals, err := model.GetUsageProfitStatsTotals(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeUsageStatsResponse(c, rows, totals, query, total, pageInfo.GetPage(), pageInfo.GetPageSize())
}

func ExportUsageProfitStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.GroupBy = parseUsageProfitStatsGroupBy(c)
	query = usageProfitStatsQuery(query)
	rows, err := model.GetUsageProfitStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordUsageStatsAudit(c, "usage_stats.export.profit", query, map[string]interface{}{
		"scope": "all",
	})
	writeProfitStatsCSV(c, rows, query.GroupBy)
}

func RebuildUsageStats(c *gin.Context) {
	query, dates, dateStrings, err := parseUsageStatsMaintenanceRequest(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := service.StartUsageStatsRebuildForDates(dates, fmt.Sprintf("manual-rebuild:%d:%d", c.GetInt("id"), time.Now().UnixNano())); err != nil {
		common.ApiError(c, err)
		return
	}
	recordUsageStatsAudit(c, "usage_stats.rebuild", query, map[string]interface{}{
		"count": len(dateStrings),
	})
	common.ApiSuccess(c, usageStatsRebuildResponse{
		Count:     len(dateStrings),
		StartDate: query.StartDate,
		EndDate:   query.EndDate,
		Dates:     dateStrings,
		Status:    model.UsageSummaryStatusRunning,
	})
}

func RepriceUsageStats(c *gin.Context) {
	query, dates, dateStrings, err := parseUsageStatsMaintenanceRequest(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := service.StartUsageStatsRepriceForDates(dates, fmt.Sprintf("manual-reprice:%d:%d", c.GetInt("id"), time.Now().UnixNano())); err != nil {
		common.ApiError(c, err)
		return
	}
	recordUsageStatsAudit(c, "usage_stats.reprice", query, map[string]interface{}{
		"count": len(dateStrings),
	})
	common.ApiSuccess(c, usageStatsRebuildResponse{
		Count:     len(dateStrings),
		StartDate: query.StartDate,
		EndDate:   query.EndDate,
		Dates:     dateStrings,
		Status:    model.UsageSummaryStatusRunning,
	})
}

func parseUsageStatsMaintenanceRequest(c *gin.Context) (model.UsageStatsQuery, []time.Time, []string, error) {
	var req usageStatsRebuildRequest
	if err := common.UnmarshalBodyReusable(c, &req); err != nil {
		return model.UsageStatsQuery{}, nil, nil, err
	}
	query, err := model.ValidateUsageStatsQuery(model.UsageStatsQuery{
		StartDate: req.StartDate,
		EndDate:   req.EndDate,
	})
	if err != nil {
		return model.UsageStatsQuery{}, nil, nil, err
	}
	if query.NoCompletedDays {
		return model.UsageStatsQuery{}, nil, nil, fmt.Errorf("no completed dates in selected range")
	}
	start, err := time.ParseInLocation("2006-01-02", query.StartDate, time.Local)
	if err != nil {
		return model.UsageStatsQuery{}, nil, nil, fmt.Errorf("invalid start_date")
	}
	end, err := time.ParseInLocation("2006-01-02", query.EndDate, time.Local)
	if err != nil {
		return model.UsageStatsQuery{}, nil, nil, fmt.Errorf("invalid end_date")
	}
	dates := make([]time.Time, 0)
	dateStrings := make([]string, 0)
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		dates = append(dates, d)
		dateStrings = append(dateStrings, d.Format("2006-01-02"))
	}
	return query, dates, dateStrings, nil
}

func recordUsageStatsAudit(c *gin.Context, action string, query model.UsageStatsQuery, extra map[string]interface{}) {
	params := map[string]interface{}{
		"startDate": query.StartDate,
		"endDate":   query.EndDate,
	}
	if query.GroupBy != "" {
		params["groupBy"] = query.GroupBy
	}
	for key, value := range extra {
		params[key] = value
	}
	recordManageAudit(c, action, params)
}

func writeSummaryStatsCSV(c *gin.Context, rows []model.UsageSummaryStats, includeActiveUserAndChannel bool) {
	header := []string{
		"日期", "请求次数", "输入Token", "输出Token", "总Token", "缓存读取Token", "缓存写入Token", "缓存写入5m Token",
		"缓存写入1h Token", "音频输入Token", "音频输出Token", "图片输入Token", "图片输出Token",
		"总消费金额", "退款金额", "净消费金额",
	}
	if includeActiveUserAndChannel {
		header = append(header, "活跃用户数", "活跃渠道数")
	}
	header = append(header, "活跃模型数", "平均单次消费金额")
	writeCSV(c, "usage-summary-stats", header, func(w *csv.Writer) error {
		for _, row := range rows {
			record := []string{
				row.StatDate,
				formatInt64(row.RequestCount),
				formatInt64(row.PromptTokens),
				formatInt64(row.CompletionTokens),
				formatInt64(row.TotalTokens),
				formatInt64(row.CacheReadTokens),
				formatInt64(row.CacheWriteTokens),
				formatInt64(row.CacheWrite5mTokens),
				formatInt64(row.CacheWrite1hTokens),
				formatInt64(row.AudioInputTokens),
				formatInt64(row.AudioOutputTokens),
				formatInt64(row.ImageInputTokens),
				formatInt64(row.ImageOutputTokens),
				formatQuotaAmount(row.GrossQuota),
				formatQuotaAmount(row.RefundQuota),
				formatQuotaAmount(row.NetQuota),
			}
			if includeActiveUserAndChannel {
				record = append(record, formatInt64(row.ActiveUserCount), formatInt64(row.ActiveChannelCount))
			}
			record = append(record, formatInt64(row.ActiveModelCount), formatAverageQuotaAmount(row.NetQuota, row.RequestCount))
			if err := w.Write(record); err != nil {
				return err
			}
		}
		return nil
	})
}

func writeProfitStatsCSV(c *gin.Context, rows []model.UsageProfitStats, groupBy string) {
	header := []string{}
	switch groupBy {
	case model.UsageStatsGroupByDate:
		header = append(header, "日期")
	case model.UsageStatsGroupByChannel:
		header = append(header, "渠道名称")
	case model.UsageStatsGroupByDetail:
		header = append(header, "用户名", "用户备注")
		header = append(header, "渠道名称", "模型", "上游模型")
	default:
		header = append(header, "用户名", "用户备注")
	}
	header = append(header,
		"请求次数", "用户消费金额", "退款金额", "净消费金额",
		"成本基准金额", "渠道成本金额", "毛利润金额", "毛利率", "成本未配置条目数",
		"已排除历史渠道条目数", "已排除历史渠道消费金额",
	)
	writeCSV(c, "usage-profit-stats", header, func(w *csv.Writer) error {
		for _, row := range rows {
			record := []string{}
			switch groupBy {
			case model.UsageStatsGroupByDate:
				record = append(record, row.StatDate)
			case model.UsageStatsGroupByChannel:
				record = append(record, displayNameOrId(row.ChannelName, row.ChannelId))
			case model.UsageStatsGroupByDetail:
				record = append(record, displayNameOrId(row.Username, row.UserId), row.UserRemark)
				record = append(record, displayNameOrId(row.ChannelName, row.ChannelId), row.ModelName, row.UpstreamModelName)
			default:
				record = append(record, displayNameOrId(row.Username, row.UserId), row.UserRemark)
			}
			record = append(record,
				formatInt64(row.RequestCount),
				formatQuotaAmount(row.GrossQuota),
				formatQuotaAmount(row.RefundQuota),
				formatQuotaAmount(row.NetQuota),
				formatQuotaAmount(row.CostBaseQuota),
				formatUsageStatsCostAmount(row.CostQuota, row.CostUnconfiguredCount),
				formatUsageStatsCostAmount(row.GrossProfitQuota, row.CostUnconfiguredCount),
				formatUsageStatsProfitRate(row.NetQuota-row.ExcludedNetQuota, row.GrossProfitQuota, row.CostUnconfiguredCount),
				formatInt64(row.CostUnconfiguredCount),
				formatInt64(row.ExcludedCostCount),
				formatQuotaAmount(row.ExcludedNetQuota),
			)
			if err := w.Write(record); err != nil {
				return err
			}
		}
		return nil
	})
}

func parseUsageStatsQuery(c *gin.Context, self bool) (model.UsageStatsQuery, error) {
	preset := c.DefaultQuery("date_preset", "yesterday")
	startDate := strings.TrimSpace(c.Query("start_date"))
	endDate := strings.TrimSpace(c.Query("end_date"))
	if startDate == "" && endDate == "" {
		startDate, endDate = model.UsageStatsDateRangeFromPreset(preset)
	}
	query := model.UsageStatsQuery{
		StartDate:     startDate,
		EndDate:       endDate,
		TokenName:     c.Query("token_name"),
		ModelName:     c.Query("model_name"),
		GroupName:     c.Query("group_name"),
		BillingSource: c.Query("billing_source"),
		SortBy:        c.Query("sort_by"),
		SortOrder:     c.Query("sort_order"),
	}
	if !self {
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
	}
	return model.ValidateUsageStatsQuery(query)
}

func parseOptionalPositiveInt(c *gin.Context, key string) (int, error) {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("invalid %s", key)
	}
	return value, nil
}

func parseUsageStatsGroupBy(c *gin.Context, scopedGroupBy string) string {
	switch strings.TrimSpace(c.Query("group_by")) {
	case model.UsageStatsGroupByDetail:
		return model.UsageStatsGroupByDetail
	case model.UsageStatsGroupByDate:
		return model.UsageStatsGroupByDate
	case model.UsageStatsGroupByUser:
		if scopedGroupBy == model.UsageStatsGroupByUser {
			return model.UsageStatsGroupByUser
		}
	case model.UsageStatsGroupByChannel:
		if scopedGroupBy == model.UsageStatsGroupByChannel {
			return model.UsageStatsGroupByChannel
		}
	}
	return model.UsageStatsGroupByDetail
}

func parseUsageProfitStatsGroupBy(c *gin.Context) string {
	switch strings.TrimSpace(c.Query("group_by")) {
	case model.UsageStatsGroupByDetail:
		return model.UsageStatsGroupByDetail
	case model.UsageStatsGroupByDate:
		return model.UsageStatsGroupByDate
	case model.UsageStatsGroupByChannel:
		return model.UsageStatsGroupByChannel
	default:
		return model.UsageStatsGroupByUser
	}
}

func usageChannelStatsQuery(query model.UsageStatsQuery) model.UsageStatsQuery {
	query.UserId = 0
	query.Username = ""
	query.UserRemark = ""
	query.TokenName = ""
	query.SortBy = normalizeUsageStatsSortBy(query.SortBy, false)
	return query
}

func usageUserStatsQuery(query model.UsageStatsQuery) model.UsageStatsQuery {
	query.SortBy = normalizeUsageStatsSortBy(query.SortBy, false)
	return query
}

func managedUsageUserStatsQuery(query model.UsageStatsQuery) model.UsageStatsQuery {
	query.ChannelId = 0
	query.UserRemark = ""
	return usageUserStatsQuery(query)
}

func usageSummaryStatsQuery(query model.UsageStatsQuery) model.UsageStatsQuery {
	query.TokenName = ""
	query.UserRemark = ""
	query.SortBy = normalizeUsageStatsSortBy(query.SortBy, false)
	return query
}

func managedUsageSummaryStatsQuery(query model.UsageStatsQuery) model.UsageStatsQuery {
	query.ChannelId = 0
	query.UserRemark = ""
	return usageSummaryStatsQuery(query)
}

func usageProfitStatsQuery(query model.UsageStatsQuery) model.UsageStatsQuery {
	query.TokenName = ""
	query.BillingSource = ""
	if query.GroupBy == model.UsageStatsGroupByChannel {
		query.UserId = 0
		query.Username = ""
		query.UserRemark = ""
	}
	query.SortBy = normalizeUsageStatsSortBy(query.SortBy, true)
	return query
}

func normalizeUsageStatsSortBy(sortBy string, allowCostSort bool) string {
	if allowCostSort {
		return sortBy
	}
	switch strings.TrimSpace(sortBy) {
	case model.UsageStatsSortByCost, model.UsageStatsSortByProfit, model.UsageStatsSortByProfitRate:
		return ""
	default:
		return sortBy
	}
}

func clearUsageUserStatsRemarks(rows []model.UsageUserStats) {
	for i := range rows {
		rows[i].UserRemark = ""
	}
}

func buildSelfUsageSummaryStatsRows(rows []model.UsageSummaryStats) []usageSelfSummaryStats {
	result := make([]usageSelfSummaryStats, 0, len(rows))
	for _, row := range rows {
		result = append(result, usageSelfSummaryStats{
			StatDate:             row.StatDate,
			RequestCount:         row.RequestCount,
			StreamCount:          row.StreamCount,
			ActiveModelCount:     row.ActiveModelCount,
			PromptTokens:         row.PromptTokens,
			CompletionTokens:     row.CompletionTokens,
			TotalTokens:          row.TotalTokens,
			CacheReadTokens:      row.CacheReadTokens,
			CacheWriteTokens:     row.CacheWriteTokens,
			CacheWrite5mTokens:   row.CacheWrite5mTokens,
			CacheWrite1hTokens:   row.CacheWrite1hTokens,
			AudioInputTokens:     row.AudioInputTokens,
			AudioOutputTokens:    row.AudioOutputTokens,
			ImageInputTokens:     row.ImageInputTokens,
			ImageOutputTokens:    row.ImageOutputTokens,
			GrossQuota:           row.GrossQuota,
			RefundQuota:          row.RefundQuota,
			NetQuota:             row.NetQuota,
			UseTimeSum:           row.UseTimeSum,
			FirstResponseTimeSum: row.FirstResponseTimeSum,
		})
	}
	return result
}

func buildSelfUsageUserStatsRows(rows []model.UsageUserStats) []usageSelfUserStats {
	result := make([]usageSelfUserStats, 0, len(rows))
	for _, row := range rows {
		result = append(result, usageSelfUserStats{
			StatDate:             row.StatDate,
			UserId:               row.UserId,
			Username:             row.Username,
			TokenId:              row.TokenId,
			TokenName:            row.TokenName,
			ModelName:            row.ModelName,
			UpstreamModelName:    row.UpstreamModelName,
			BillingSource:        row.BillingSource,
			RequestCount:         row.RequestCount,
			StreamCount:          row.StreamCount,
			PromptTokens:         row.PromptTokens,
			CompletionTokens:     row.CompletionTokens,
			TotalTokens:          row.TotalTokens,
			CacheReadTokens:      row.CacheReadTokens,
			CacheWriteTokens:     row.CacheWriteTokens,
			CacheWrite5mTokens:   row.CacheWrite5mTokens,
			CacheWrite1hTokens:   row.CacheWrite1hTokens,
			AudioInputTokens:     row.AudioInputTokens,
			AudioOutputTokens:    row.AudioOutputTokens,
			ImageInputTokens:     row.ImageInputTokens,
			ImageOutputTokens:    row.ImageOutputTokens,
			GrossQuota:           row.GrossQuota,
			RefundQuota:          row.RefundQuota,
			NetQuota:             row.NetQuota,
			UseTimeSum:           row.UseTimeSum,
			FirstResponseTimeSum: row.FirstResponseTimeSum,
		})
	}
	return result
}

func buildSelfUsageStatsTotals(totals *model.UsageStatsTotals) *usageSelfTotals {
	if totals == nil {
		return nil
	}
	return &usageSelfTotals{
		RequestCount:         totals.RequestCount,
		StreamCount:          totals.StreamCount,
		PromptTokens:         totals.PromptTokens,
		CompletionTokens:     totals.CompletionTokens,
		TotalTokens:          totals.TotalTokens,
		CacheReadTokens:      totals.CacheReadTokens,
		CacheWriteTokens:     totals.CacheWriteTokens,
		CacheWrite5mTokens:   totals.CacheWrite5mTokens,
		CacheWrite1hTokens:   totals.CacheWrite1hTokens,
		AudioInputTokens:     totals.AudioInputTokens,
		AudioOutputTokens:    totals.AudioOutputTokens,
		ImageInputTokens:     totals.ImageInputTokens,
		ImageOutputTokens:    totals.ImageOutputTokens,
		GrossQuota:           totals.GrossQuota,
		RefundQuota:          totals.RefundQuota,
		NetQuota:             totals.NetQuota,
		UseTimeSum:           totals.UseTimeSum,
		FirstResponseTimeSum: totals.FirstResponseTimeSum,
	}
}

func writeUsageStatsResponse(c *gin.Context, rows any, totals any, query model.UsageStatsQuery, total int64, page int, pageSize int) {
	latest, _ := model.GetLatestSuccessfulUsageSummaryRunDate()
	common.ApiSuccess(c, usageStatsResponse{
		Items:        rows,
		Totals:       totals,
		Total:        total,
		Page:         page,
		PageSize:     pageSize,
		LatestDate:   latest,
		StartDate:    query.StartDate,
		EndDate:      query.EndDate,
		QuotaPerUnit: int64(common.QuotaPerUnit),
	})
}

func writeCSV(c *gin.Context, name string, header []string, writeRows func(*csv.Writer) error) {
	filename := fmt.Sprintf("%s-%s.csv", name, time.Now().Format("20060102150405"))
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Status(http.StatusOK)
	_, _ = c.Writer.Write([]byte{0xEF, 0xBB, 0xBF})
	writer := csv.NewWriter(c.Writer)
	_ = writer.Write(header)
	if err := writeRows(writer); err != nil {
		common.SysError("failed to write usage stats csv: " + err.Error())
	}
	writer.Flush()
}

func displayNameOrId(name string, id int) string {
	trimmed := strings.TrimSpace(name)
	if trimmed != "" {
		return trimmed
	}
	if id > 0 {
		return fmt.Sprintf("#%d", id)
	}
	return ""
}

func formatInt64(value int64) string {
	return strconv.FormatInt(value, 10)
}

func formatQuotaAmount(quota int64) string {
	if common.QuotaPerUnit <= 0 {
		return "0.000000"
	}
	return fmt.Sprintf("%.6f", float64(quota)/common.QuotaPerUnit)
}

func formatAverageQuotaAmount(quota int64, count int64) string {
	if count <= 0 || common.QuotaPerUnit <= 0 {
		return "0.000000"
	}
	return fmt.Sprintf("%.6f", float64(quota)/float64(count)/common.QuotaPerUnit)
}

func formatUsageStatsCostAmount(quota int64, unconfiguredCount int64) string {
	if unconfiguredCount > 0 {
		return "未配置"
	}
	return formatQuotaAmount(quota)
}

func formatUsageStatsProfitRate(netQuota int64, profitQuota int64, unconfiguredCount int64) string {
	if unconfiguredCount > 0 || netQuota == 0 {
		return ""
	}
	return fmt.Sprintf("%.2f%%", float64(profitQuota)/float64(netQuota)*100)
}

func formatBillingSource(source string) string {
	switch strings.TrimSpace(source) {
	case "wallet":
		return "余额"
	case "subscription":
		return "订阅"
	case "", "default":
		return "默认"
	default:
		return source
	}
}
