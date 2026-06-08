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
	"github.com/gin-gonic/gin"
)

type usageStatsResponse struct {
	Items        any    `json:"items"`
	LatestDate   string `json:"latest_date"`
	StartDate    string `json:"start_date"`
	EndDate      string `json:"end_date"`
	QuotaPerUnit int64  `json:"quota_per_unit"`
}

func GetUsageChannelStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	rows, err := model.GetUsageChannelStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeUsageStatsResponse(c, rows, query)
}

func ExportUsageChannelStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	rows, err := model.GetUsageChannelStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeCSV(c, "usage-channel-stats", []string{
		"日期", "渠道ID", "渠道名称", "模型", "上游模型", "分组", "流式", "请求次数", "输入Token", "输出Token", "总Token",
		"缓存读取Token", "缓存写入Token", "缓存写入5m Token", "缓存写入1h Token", "音频输入Token", "音频输出Token",
		"图片输入Token", "图片输出Token", "下游消费额度", "下游消费金额", "退款额度", "净消费额度", "净消费金额",
		"平均耗时", "平均首包时间",
	}, func(w *csv.Writer) error {
		for _, row := range rows {
			if err := w.Write([]string{
				row.StatDate,
				strconv.Itoa(row.ChannelId),
				row.ChannelName,
				row.ModelName,
				row.UpstreamModelName,
				row.GroupName,
				formatBoolCN(row.IsStream),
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
				formatAverageSeconds(row.UseTimeSum, row.RequestCount),
				formatAverageMilliseconds(row.FirstResponseTimeSum, row.StreamCount),
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func GetUsageUserStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	rows, err := model.GetUsageUserStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeUsageStatsResponse(c, rows, query)
}

func ExportUsageUserStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	rows, err := model.GetUsageUserStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeUserStatsCSV(c, rows)
}

func GetSelfUsageUserStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.UserId = c.GetInt("id")
	rows, err := model.GetUsageUserStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeUsageStatsResponse(c, rows, query)
}

func ExportSelfUsageUserStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.UserId = c.GetInt("id")
	rows, err := model.GetUsageUserStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeUserStatsCSV(c, rows)
}

func writeUserStatsCSV(c *gin.Context, rows []model.UsageUserStats) {
	writeCSV(c, "usage-user-stats", []string{
		"日期", "用户ID", "用户名", "令牌ID", "令牌名称", "模型", "上游模型", "分组", "计费来源", "流式",
		"请求次数", "输入Token", "输出Token", "总Token", "缓存读取Token", "缓存写入Token", "缓存写入5m Token", "缓存写入1h Token",
		"音频输入Token", "音频输出Token", "图片输入Token", "图片输出Token", "下游消费额度", "下游消费金额",
		"退款额度", "净消费额度", "净消费金额", "平均单次消费金额",
	}, func(w *csv.Writer) error {
		for _, row := range rows {
			if err := w.Write([]string{
				row.StatDate,
				strconv.Itoa(row.UserId),
				row.Username,
				strconv.Itoa(row.TokenId),
				row.TokenName,
				row.ModelName,
				row.UpstreamModelName,
				row.GroupName,
				row.BillingSource,
				formatBoolCN(row.IsStream),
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
				formatAverageQuotaAmount(row.NetQuota, row.RequestCount),
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func GetUsageSummaryStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	rows, err := model.GetUsageSummaryStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeUsageStatsResponse(c, rows, query)
}

func ExportUsageSummaryStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	rows, err := model.GetUsageSummaryStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeSummaryStatsCSV(c, rows)
}

func GetSelfUsageSummaryStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.UserId = c.GetInt("id")
	rows, err := model.GetUsageSummaryStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeUsageStatsResponse(c, rows, query)
}

func ExportSelfUsageSummaryStats(c *gin.Context) {
	query, err := parseUsageStatsQuery(c, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query.UserId = c.GetInt("id")
	rows, err := model.GetUsageSummaryStats(query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeSummaryStatsCSV(c, rows)
}

func writeSummaryStatsCSV(c *gin.Context, rows []model.UsageSummaryStats) {
	writeCSV(c, "usage-summary-stats", []string{
		"日期", "请求次数", "输入Token", "输出Token", "总Token", "缓存读取Token", "缓存写入Token", "缓存写入5m Token",
		"缓存写入1h Token", "音频输入Token", "音频输出Token", "图片输入Token", "图片输出Token", "总消费额度",
		"总消费金额", "退款额度", "净消费额度", "净消费金额", "活跃用户数", "活跃令牌数", "活跃渠道数", "活跃模型数",
		"平均单次消费金额",
	}, func(w *csv.Writer) error {
		for _, row := range rows {
			if err := w.Write([]string{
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
				formatInt64(row.GrossQuota),
				formatQuotaAmount(row.GrossQuota),
				formatInt64(row.RefundQuota),
				formatInt64(row.NetQuota),
				formatQuotaAmount(row.NetQuota),
				formatInt64(row.ActiveUserCount),
				formatInt64(row.ActiveTokenCount),
				formatInt64(row.ActiveChannelCount),
				formatInt64(row.ActiveModelCount),
				formatAverageQuotaAmount(row.NetQuota, row.RequestCount),
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

func parseUsageStatsQuery(c *gin.Context, self bool) (model.UsageStatsQuery, error) {
	preset := c.DefaultQuery("date_preset", "recent30")
	startDate := strings.TrimSpace(c.Query("start_date"))
	endDate := strings.TrimSpace(c.Query("end_date"))
	if startDate == "" && endDate == "" {
		startDate, endDate = model.UsageStatsDateRangeFromPreset(preset)
	}
	query := model.UsageStatsQuery{
		StartDate:     startDate,
		EndDate:       endDate,
		ModelName:     c.Query("model_name"),
		GroupName:     c.Query("group_name"),
		BillingSource: c.Query("billing_source"),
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
		tokenId, err := parseOptionalPositiveInt(c, "token_id")
		if err != nil {
			return query, err
		}
		query.ChannelId = channelId
		query.UserId = userId
		query.TokenId = tokenId
	}
	if raw := strings.TrimSpace(c.Query("is_stream")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			return query, fmt.Errorf("invalid is_stream")
		}
		query.IsStream = &parsed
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

func writeUsageStatsResponse(c *gin.Context, rows any, query model.UsageStatsQuery) {
	latest, _ := model.GetLatestSuccessfulUsageSummaryRunDate()
	common.ApiSuccess(c, usageStatsResponse{
		Items:        rows,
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

func formatBoolCN(value bool) string {
	if value {
		return "是"
	}
	return "否"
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

func formatAverageSeconds(sum int64, count int64) string {
	if count <= 0 {
		return "0.000"
	}
	return fmt.Sprintf("%.3f", float64(sum)/float64(count))
}

func formatAverageMilliseconds(sum int64, count int64) string {
	if count <= 0 {
		return "0"
	}
	return fmt.Sprintf("%.0f", float64(sum)/float64(count))
}
