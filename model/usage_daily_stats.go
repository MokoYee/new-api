package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	UsageSummaryStatusRunning  = "running"
	UsageSummaryStatusSuccess  = "success"
	UsageSummaryStatusFailed   = "failed"
	UsageStatsGroupByDetail    = "detail"
	UsageStatsGroupByDate      = "date"
	UsageStatsGroupByUser      = "user"
	UsageStatsGroupByChannel   = "channel"
	UsageStatsSortByDate       = "date"
	UsageStatsSortByNetQuota   = "net_quota"
	UsageStatsSortByRequests   = "request_count"
	UsageStatsSortByTokens     = "total_tokens"
	UsageStatsSortByCache      = "cache_tokens"
	UsageStatsSortByCost       = "cost_quota"
	UsageStatsSortByProfit     = "gross_profit_quota"
	UsageStatsSortByProfitRate = "profit_rate"
	UsageStatsSortOrderAsc     = "asc"
	UsageStatsSortOrderDesc    = "desc"
	usageStatsMaxRangeDays     = 120
	usageCostUnknownRatio      = -1
	usageCostDeletedChannel    = -2
	usageCostRatioScale        = 1000000
	usageSummaryFailureTimeout = 5 * time.Second
)

type UsageDailyStats struct {
	Id                   int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	StatDate             string `json:"stat_date" gorm:"type:varchar(10);not null;uniqueIndex:idx_usage_daily_stats_unique,priority:1;index:idx_usage_daily_stats_date;index:idx_usage_daily_stats_date_channel_model,priority:1;index:idx_usage_daily_stats_date_user_model,priority:1;index:idx_usage_daily_stats_date_model,priority:1"`
	UserId               int    `json:"user_id" gorm:"not null;default:0;uniqueIndex:idx_usage_daily_stats_unique,priority:2;index:idx_usage_daily_stats_date_user_model,priority:2"`
	UsernameSnapshot     string `json:"username_snapshot" gorm:"type:varchar(64);not null;default:''"`
	TokenId              int    `json:"token_id" gorm:"not null;default:0;uniqueIndex:idx_usage_daily_stats_unique,priority:3"`
	TokenNameSnapshot    string `json:"token_name_snapshot" gorm:"type:varchar(128);not null;default:''"`
	ChannelId            int    `json:"channel_id" gorm:"not null;default:0;uniqueIndex:idx_usage_daily_stats_unique,priority:4;index:idx_usage_daily_stats_date_channel_model,priority:2"`
	ChannelNameSnapshot  string `json:"channel_name_snapshot" gorm:"type:varchar(128);not null;default:''"`
	ModelName            string `json:"model_name" gorm:"type:varchar(191);not null;default:'';uniqueIndex:idx_usage_daily_stats_unique,priority:5;index:idx_usage_daily_stats_date_channel_model,priority:3;index:idx_usage_daily_stats_date_user_model,priority:3;index:idx_usage_daily_stats_date_model,priority:2"`
	UpstreamModelName    string `json:"upstream_model_name" gorm:"type:varchar(191);not null;default:'';uniqueIndex:idx_usage_daily_stats_unique,priority:6"`
	GroupName            string `json:"group_name" gorm:"type:varchar(64);not null;default:'';uniqueIndex:idx_usage_daily_stats_unique,priority:7"`
	BillingSource        string `json:"billing_source" gorm:"type:varchar(32);not null;default:'';uniqueIndex:idx_usage_daily_stats_unique,priority:8"`
	IsStream             bool   `json:"is_stream" gorm:"not null;default:false;uniqueIndex:idx_usage_daily_stats_unique,priority:9"`
	RequestCount         int64  `json:"request_count" gorm:"not null;default:0"`
	StreamCount          int64  `json:"stream_count" gorm:"not null;default:0"`
	PromptTokens         int64  `json:"prompt_tokens" gorm:"not null;default:0"`
	CompletionTokens     int64  `json:"completion_tokens" gorm:"not null;default:0"`
	TotalTokens          int64  `json:"total_tokens" gorm:"not null;default:0"`
	CacheReadTokens      int64  `json:"cache_read_tokens" gorm:"not null;default:0"`
	CacheWriteTokens     int64  `json:"cache_write_tokens" gorm:"not null;default:0"`
	CacheWrite5mTokens   int64  `json:"cache_write_5m_tokens" gorm:"column:cache_write_5m_tokens;not null;default:0"`
	CacheWrite1hTokens   int64  `json:"cache_write_1h_tokens" gorm:"column:cache_write_1h_tokens;not null;default:0"`
	AudioInputTokens     int64  `json:"audio_input_tokens" gorm:"not null;default:0"`
	AudioOutputTokens    int64  `json:"audio_output_tokens" gorm:"not null;default:0"`
	ImageInputTokens     int64  `json:"image_input_tokens" gorm:"not null;default:0"`
	ImageOutputTokens    int64  `json:"image_output_tokens" gorm:"not null;default:0"`
	GrossQuota           int64  `json:"gross_quota" gorm:"not null;default:0"`
	RefundQuota          int64  `json:"refund_quota" gorm:"not null;default:0"`
	NetQuota             int64  `json:"net_quota" gorm:"not null;default:0"`
	CostBaseQuota        int64  `json:"cost_base_quota" gorm:"not null;default:0"`
	CostRatioSnapshot    int64  `json:"cost_ratio_snapshot" gorm:"not null;default:-1"`
	CostQuota            int64  `json:"cost_quota" gorm:"not null;default:0"`
	GrossProfitQuota     int64  `json:"gross_profit_quota" gorm:"not null;default:0"`
	CostRuleSnapshot     string `json:"cost_rule_snapshot" gorm:"type:varchar(191);not null;default:''"`
	UseTimeSum           int64  `json:"use_time_sum" gorm:"not null;default:0"`
	FirstResponseTimeSum int64  `json:"first_response_time_sum" gorm:"not null;default:0"`
	CreatedAt            int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt            int64  `json:"updated_at" gorm:"bigint"`
}

type UsageSummaryRun struct {
	Id           int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	StatDate     string `json:"stat_date" gorm:"type:varchar(10);not null;uniqueIndex"`
	Status       string `json:"status" gorm:"type:varchar(16);not null;default:''"`
	StartedAt    int64  `json:"started_at" gorm:"bigint;not null;default:0"`
	FinishedAt   int64  `json:"finished_at" gorm:"bigint;not null;default:0"`
	ErrorMessage string `json:"error_message" gorm:"type:text"`
	InstanceId   string `json:"instance_id" gorm:"type:varchar(128);not null;default:''"`
	CreatedAt    int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt    int64  `json:"updated_at" gorm:"bigint"`
}

type UsageStatsQuery struct {
	StartDate       string
	EndDate         string
	ChannelId       int
	UserId          int
	AgentId         int
	Username        string
	UserRemark      string
	TokenName       string
	ModelName       string
	GroupName       string
	BillingSource   string
	GroupBy         string
	SortBy          string
	SortOrder       string
	NoCompletedDays bool
}

type UsageChannelStats struct {
	StatDate             string `json:"stat_date"`
	ChannelId            int    `json:"channel_id"`
	ChannelName          string `json:"channel_name"`
	ModelName            string `json:"model_name"`
	UpstreamModelName    string `json:"upstream_model_name"`
	RequestCount         int64  `json:"request_count"`
	StreamCount          int64  `json:"stream_count"`
	PromptTokens         int64  `json:"prompt_tokens"`
	CompletionTokens     int64  `json:"completion_tokens"`
	TotalTokens          int64  `json:"total_tokens"`
	CacheReadTokens      int64  `json:"cache_read_tokens"`
	CacheWriteTokens     int64  `json:"cache_write_tokens"`
	CacheWrite5mTokens   int64  `json:"cache_write_5m_tokens" gorm:"column:cache_write_5m_tokens"`
	CacheWrite1hTokens   int64  `json:"cache_write_1h_tokens" gorm:"column:cache_write_1h_tokens"`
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

type UsageUserStats struct {
	StatDate             string `json:"stat_date"`
	UserId               int    `json:"user_id"`
	Username             string `json:"username"`
	UserRemark           string `json:"user_remark"`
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
	CacheWrite5mTokens   int64  `json:"cache_write_5m_tokens" gorm:"column:cache_write_5m_tokens"`
	CacheWrite1hTokens   int64  `json:"cache_write_1h_tokens" gorm:"column:cache_write_1h_tokens"`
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

type UsageProfitStats struct {
	StatDate              string `json:"stat_date,omitempty"`
	UserId                int    `json:"user_id"`
	Username              string `json:"username"`
	UserRemark            string `json:"user_remark"`
	ChannelId             int    `json:"channel_id"`
	ChannelName           string `json:"channel_name"`
	ModelName             string `json:"model_name"`
	UpstreamModelName     string `json:"upstream_model_name"`
	RequestCount          int64  `json:"request_count"`
	GrossQuota            int64  `json:"gross_quota"`
	RefundQuota           int64  `json:"refund_quota"`
	NetQuota              int64  `json:"net_quota"`
	CostBaseQuota         int64  `json:"cost_base_quota"`
	CostRatioSnapshot     int64  `json:"cost_ratio_snapshot"`
	CostQuota             int64  `json:"cost_quota"`
	GrossProfitQuota      int64  `json:"gross_profit_quota"`
	CostUnconfiguredCount int64  `json:"cost_unconfigured_count"`
	ExcludedCostCount     int64  `json:"excluded_cost_count"`
	ExcludedNetQuota      int64  `json:"excluded_net_quota"`
}

type UsageSummaryStats struct {
	StatDate             string `json:"stat_date"`
	RequestCount         int64  `json:"request_count"`
	StreamCount          int64  `json:"stream_count"`
	ActiveUserCount      int64  `json:"active_user_count"`
	ActiveChannelCount   int64  `json:"active_channel_count"`
	ActiveModelCount     int64  `json:"active_model_count"`
	PromptTokens         int64  `json:"prompt_tokens"`
	CompletionTokens     int64  `json:"completion_tokens"`
	TotalTokens          int64  `json:"total_tokens"`
	CacheReadTokens      int64  `json:"cache_read_tokens"`
	CacheWriteTokens     int64  `json:"cache_write_tokens"`
	CacheWrite5mTokens   int64  `json:"cache_write_5m_tokens" gorm:"column:cache_write_5m_tokens"`
	CacheWrite1hTokens   int64  `json:"cache_write_1h_tokens" gorm:"column:cache_write_1h_tokens"`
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

type UsageStatsTotals struct {
	RequestCount         int64 `json:"request_count"`
	StreamCount          int64 `json:"stream_count"`
	PromptTokens         int64 `json:"prompt_tokens"`
	CompletionTokens     int64 `json:"completion_tokens"`
	TotalTokens          int64 `json:"total_tokens"`
	CacheReadTokens      int64 `json:"cache_read_tokens"`
	CacheWriteTokens     int64 `json:"cache_write_tokens"`
	CacheWrite5mTokens   int64 `json:"cache_write_5m_tokens" gorm:"column:cache_write_5m_tokens"`
	CacheWrite1hTokens   int64 `json:"cache_write_1h_tokens" gorm:"column:cache_write_1h_tokens"`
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

type UsageProfitTotals struct {
	RequestCount          int64 `json:"request_count"`
	GrossQuota            int64 `json:"gross_quota"`
	RefundQuota           int64 `json:"refund_quota"`
	NetQuota              int64 `json:"net_quota"`
	CostBaseQuota         int64 `json:"cost_base_quota"`
	CostRatioSnapshot     int64 `json:"cost_ratio_snapshot"`
	CostQuota             int64 `json:"cost_quota"`
	GrossProfitQuota      int64 `json:"gross_profit_quota"`
	CostUnconfiguredCount int64 `json:"cost_unconfigured_count"`
	ExcludedCostCount     int64 `json:"excluded_cost_count"`
	ExcludedNetQuota      int64 `json:"excluded_net_quota"`
}

type usageLogOtherStats struct {
	UpstreamModelName    string          `json:"upstream_model_name"`
	BillingSource        string          `json:"billing_source"`
	CacheReadTokens      int64           `json:"cache_tokens"`
	CacheWriteTokens     int64           `json:"cache_creation_tokens"`
	CacheWrite5mTokens   int64           `json:"cache_creation_tokens_5m"`
	CacheWrite1hTokens   int64           `json:"cache_creation_tokens_1h"`
	AudioInputTokens     int64           `json:"audio_input"`
	AudioOutputTokens    int64           `json:"audio_output"`
	ImageInputTokens     int64           `json:"image_input"`
	ImageOutputTokens    int64           `json:"image_output"`
	FirstResponseTimeRaw float64         `json:"frt"`
	GroupRatio           float64         `json:"group_ratio"`
	UserGroupRatio       float64         `json:"user_group_ratio"`
	IsTask               bool            `json:"is_task"`
	TaskID               json.RawMessage `json:"task_id"`
	PreConsumedQuota     json.RawMessage `json:"pre_consumed_quota"`
	ActualQuota          json.RawMessage `json:"actual_quota"`
}

func todayDateString() string {
	return time.Now().Format("2006-01-02")
}

func ApplyUsageStatsQuery(tx *gorm.DB, query UsageStatsQuery) (*gorm.DB, error) {
	if query.NoCompletedDays {
		return tx.Where("1 = 0"), nil
	}
	if strings.TrimSpace(query.StartDate) != "" {
		tx = tx.Where("stat_date >= ?", strings.TrimSpace(query.StartDate))
	}
	if strings.TrimSpace(query.EndDate) != "" {
		tx = tx.Where("stat_date <= ?", strings.TrimSpace(query.EndDate))
	}
	if query.ChannelId > 0 {
		tx = tx.Where("channel_id = ?", query.ChannelId)
	}
	if query.AgentId > 0 {
		// 使用主库子查询按归属过滤，避免将直属用户 ID 全量加载到应用内存。
		managedUserIds := DB.Unscoped().Model(&User{}).
			Select("id").
			Where("agent_id = ? AND role = ?", query.AgentId, common.RoleCommonUser)
		tx = tx.Where("(user_id = ? OR user_id IN (?))", query.AgentId, managedUserIds)
	}
	if query.UserId > 0 {
		tx = tx.Where("user_id = ?", query.UserId)
	}
	var err error
	if tx, err = applyUsageStatsTextFilter(tx, "model_name", strings.TrimSpace(query.ModelName)); err != nil {
		return nil, err
	}
	if tx, err = applyUsageStatsTextFilter(tx, "username_snapshot", strings.TrimSpace(query.Username)); err != nil {
		return nil, err
	}
	if tx, err = applyUsageStatsTextFilter(tx, "token_name_snapshot", strings.TrimSpace(query.TokenName)); err != nil {
		return nil, err
	}
	if strings.TrimSpace(query.GroupName) != "" {
		tx = tx.Where("group_name = ?", strings.TrimSpace(query.GroupName))
	}
	if strings.TrimSpace(query.BillingSource) != "" {
		tx = tx.Where("billing_source = ?", strings.TrimSpace(query.BillingSource))
	}
	return tx, nil
}

func applyUsageUserStatsQuery(tx *gorm.DB, query UsageStatsQuery) (*gorm.DB, error) {
	var err error
	if tx, err = ApplyUsageStatsQuery(tx, query); err != nil {
		return nil, err
	}
	return applyUsageStatsUserRemarkFilter(tx, query.UserRemark)
}

func applyUsageStatsTextFilter(tx *gorm.DB, column string, value string) (*gorm.DB, error) {
	if value == "" {
		return tx, nil
	}
	if !strings.Contains(value, "%") {
		return tx.Where(column+" = ?", value), nil
	}
	// 用量汇总表固定存放在主库，不能按 LOG_DB 的 ClickHouse 方言生成过滤条件。
	pattern, err := sanitizeLikePattern(value)
	if err != nil {
		return nil, err
	}
	return tx.Where(column+" LIKE ? ESCAPE '!'", pattern), nil
}

func applyUsageStatsUserRemarkFilter(tx *gorm.DB, value string) (*gorm.DB, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return tx, nil
	}
	pattern := escapeUsageStatsLikeContainsPattern(value)
	userIdSubQuery := DB.Model(&User{}).Select("id").Where("remark LIKE ? ESCAPE '!'", pattern)
	return tx.Where("user_id IN (?)", userIdSubQuery), nil
}

func escapeUsageStatsLikeContainsPattern(value string) string {
	value = strings.ReplaceAll(value, "!", "!!")
	value = strings.ReplaceAll(value, "%", "!%")
	value = strings.ReplaceAll(value, `_`, `!_`)
	return "%" + value + "%"
}

func GetLatestUsageStatsDate() (string, error) {
	var result struct {
		StatDate *string `gorm:"column:stat_date"`
	}
	err := DB.Model(&UsageDailyStats{}).Select("max(stat_date) as stat_date").Scan(&result).Error
	if result.StatDate == nil {
		return "", err
	}
	return *result.StatDate, err
}

func GetLatestSuccessfulUsageSummaryRunDate() (string, error) {
	var result struct {
		StatDate *string `gorm:"column:stat_date"`
	}
	err := DB.Model(&UsageSummaryRun{}).
		Select("max(stat_date) as stat_date").
		Where("status = ?", UsageSummaryStatusSuccess).
		Scan(&result).Error
	if result.StatDate == nil {
		return "", err
	}
	return *result.StatDate, err
}

func GetUsageChannelStats(query UsageStatsQuery) ([]UsageChannelStats, error) {
	var rows []UsageChannelStats
	tx, err := buildUsageChannelStatsQuery(query)
	if err != nil {
		return nil, err
	}
	err = tx.Find(&rows).Error
	return rows, err
}

func GetUsageChannelStatsPage(query UsageStatsQuery, startIdx int, num int) ([]UsageChannelStats, int64, error) {
	var rows []UsageChannelStats
	groupSelect, groupBy := usageChannelStatsGroupFields(query.GroupBy)
	total, err := countUsageStatsGroups(query, groupSelect, groupBy)
	if err != nil || total == 0 {
		return rows, total, err
	}
	tx, err := buildUsageChannelStatsQuery(query)
	if err != nil {
		return nil, total, err
	}
	err = tx.Offset(startIdx).Limit(num).Find(&rows).Error
	return rows, total, err
}

func buildUsageChannelStatsQuery(query UsageStatsQuery) (*gorm.DB, error) {
	dimensionSelect, groupBy := usageChannelStatsSelectFields(query.GroupBy)
	tx := DB.Model(&UsageDailyStats{}).
		Select(dimensionSelect + usageStatsAggregateSelect())
	tx, err := ApplyUsageStatsQuery(tx, query)
	if err != nil {
		return nil, err
	}
	return tx.Group(groupBy).Order(usageStatsOrderBy(query, usageChannelStatsDefaultOrderBy(query.GroupBy))), nil
}

func usageChannelStatsGroupFields(groupBy string) (string, string) {
	switch groupBy {
	case UsageStatsGroupByDate:
		return "stat_date, channel_id", "stat_date, channel_id"
	case UsageStatsGroupByChannel:
		return "channel_id", "channel_id"
	default:
		return "stat_date, channel_id, model_name, upstream_model_name", "stat_date, channel_id, model_name, upstream_model_name"
	}
}

func usageChannelStatsSelectFields(groupBy string) (string, string) {
	switch groupBy {
	case UsageStatsGroupByDate:
		return "stat_date, channel_id, max(channel_name_snapshot) as channel_name, '' as model_name, '' as upstream_model_name,",
			"stat_date, channel_id"
	case UsageStatsGroupByChannel:
		return "'' as stat_date, channel_id, max(channel_name_snapshot) as channel_name, '' as model_name, '' as upstream_model_name,",
			"channel_id"
	default:
		return "stat_date, channel_id, max(channel_name_snapshot) as channel_name, model_name, upstream_model_name,",
			"stat_date, channel_id, model_name, upstream_model_name"
	}
}

func usageChannelStatsDefaultOrderBy(groupBy string) string {
	switch groupBy {
	case UsageStatsGroupByDate:
		return "stat_date desc, net_quota desc, channel_id asc"
	case UsageStatsGroupByChannel:
		return "net_quota desc, channel_id asc"
	default:
		return "stat_date desc, net_quota desc, channel_id asc, model_name asc"
	}
}

func GetUsageUserStats(query UsageStatsQuery) ([]UsageUserStats, error) {
	var rows []UsageUserStats
	tx, err := buildUsageUserStatsQuery(query)
	if err != nil {
		return nil, err
	}
	if err = tx.Find(&rows).Error; err != nil {
		return nil, err
	}
	if err = fillUsageUserStatsRemarks(rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func GetUsageUserStatsPage(query UsageStatsQuery, startIdx int, num int) ([]UsageUserStats, int64, error) {
	var rows []UsageUserStats
	groupSelect, groupBy := usageUserStatsGroupFields(query.GroupBy)
	total, err := countUsageUserStatsGroups(query, groupSelect, groupBy)
	if err != nil || total == 0 {
		return rows, total, err
	}
	tx, err := buildUsageUserStatsQuery(query)
	if err != nil {
		return nil, total, err
	}
	if err = tx.Offset(startIdx).Limit(num).Find(&rows).Error; err != nil {
		return nil, total, err
	}
	if err = fillUsageUserStatsRemarks(rows); err != nil {
		return nil, total, err
	}
	return rows, total, nil
}

func buildUsageUserStatsQuery(query UsageStatsQuery) (*gorm.DB, error) {
	dimensionSelect, groupBy := usageUserStatsSelectFields(query.GroupBy)
	tx := DB.Model(&UsageDailyStats{}).
		Select(dimensionSelect + usageStatsAggregateSelect())
	tx, err := applyUsageUserStatsQuery(tx, query)
	if err != nil {
		return nil, err
	}
	return tx.Group(groupBy).Order(usageStatsOrderBy(query, usageUserStatsDefaultOrderBy(query.GroupBy))), nil
}

func usageUserStatsGroupFields(groupBy string) (string, string) {
	switch groupBy {
	case UsageStatsGroupByDate:
		return "stat_date, user_id", "stat_date, user_id"
	case UsageStatsGroupByUser:
		return "user_id", "user_id"
	default:
		return "stat_date, user_id, token_id, model_name, upstream_model_name, billing_source",
			"stat_date, user_id, token_id, model_name, upstream_model_name, billing_source"
	}
}

func usageUserStatsSelectFields(groupBy string) (string, string) {
	switch groupBy {
	case UsageStatsGroupByDate:
		return "stat_date, user_id, max(username_snapshot) as username, 0 as token_id, '' as token_name, '' as model_name, '' as upstream_model_name, '' as billing_source,",
			"stat_date, user_id"
	case UsageStatsGroupByUser:
		return "'' as stat_date, user_id, max(username_snapshot) as username, 0 as token_id, '' as token_name, '' as model_name, '' as upstream_model_name, '' as billing_source,",
			"user_id"
	default:
		return "stat_date, user_id, max(username_snapshot) as username, token_id, max(token_name_snapshot) as token_name, model_name, upstream_model_name, billing_source,",
			"stat_date, user_id, token_id, model_name, upstream_model_name, billing_source"
	}
}

func usageUserStatsDefaultOrderBy(groupBy string) string {
	switch groupBy {
	case UsageStatsGroupByDate:
		return "stat_date desc, net_quota desc, user_id asc"
	case UsageStatsGroupByUser:
		return "net_quota desc, user_id asc"
	default:
		return "stat_date desc, net_quota desc, user_id asc, token_id asc, model_name asc"
	}
}

func usageStatsAggregateSelect() string {
	return `sum(request_count) as request_count, sum(stream_count) as stream_count,
sum(prompt_tokens) as prompt_tokens, sum(completion_tokens) as completion_tokens, sum(total_tokens) as total_tokens,
sum(cache_read_tokens) as cache_read_tokens, sum(cache_write_tokens) as cache_write_tokens,
sum(cache_write_5m_tokens) as cache_write_5m_tokens, sum(cache_write_1h_tokens) as cache_write_1h_tokens,
sum(audio_input_tokens) as audio_input_tokens, sum(audio_output_tokens) as audio_output_tokens,
sum(image_input_tokens) as image_input_tokens, sum(image_output_tokens) as image_output_tokens,
sum(gross_quota) as gross_quota, sum(refund_quota) as refund_quota, sum(net_quota) as net_quota,
sum(use_time_sum) as use_time_sum, sum(first_response_time_sum) as first_response_time_sum`
}

func fillUsageUserStatsRemarks(rows []UsageUserStats) error {
	userIds := make([]int, 0)
	seen := make(map[int]struct{})
	for _, row := range rows {
		if row.UserId <= 0 {
			continue
		}
		if _, ok := seen[row.UserId]; ok {
			continue
		}
		seen[row.UserId] = struct{}{}
		userIds = append(userIds, row.UserId)
	}
	if len(userIds) == 0 {
		return nil
	}
	var users []struct {
		Id     int    `gorm:"column:id"`
		Remark string `gorm:"column:remark"`
	}
	if err := DB.Model(&User{}).Select("id, remark").Where("id IN ?", userIds).Find(&users).Error; err != nil {
		return err
	}
	remarks := make(map[int]string, len(users))
	for _, user := range users {
		remarks[user.Id] = user.Remark
	}
	for i := range rows {
		rows[i].UserRemark = remarks[rows[i].UserId]
	}
	return nil
}

func GetUsageUserStatsTotals(query UsageStatsQuery) (*UsageStatsTotals, error) {
	tx := buildUsageStatsTotalsQuery()
	tx, err := applyUsageUserStatsQuery(tx, query)
	if err != nil {
		return nil, err
	}
	return scanUsageStatsTotals(tx)
}

func GetUsageProfitStatsTotals(query UsageStatsQuery) (*UsageProfitTotals, error) {
	tx := buildUsageProfitStatsTotalsQuery()
	tx, err := applyUsageUserStatsQuery(tx, query)
	if err != nil {
		return nil, err
	}
	var totals UsageProfitTotals
	if err := tx.Scan(&totals).Error; err != nil {
		return nil, err
	}
	return &totals, nil
}

func GetUsageProfitStats(query UsageStatsQuery) ([]UsageProfitStats, error) {
	var rows []UsageProfitStats
	tx, err := buildUsageProfitStatsQuery(query)
	if err != nil {
		return nil, err
	}
	if err = tx.Find(&rows).Error; err != nil {
		return nil, err
	}
	if err = fillUsageProfitStatsRemarks(rows); err != nil {
		return nil, err
	}
	return rows, nil
}

func GetUsageProfitStatsPage(query UsageStatsQuery, startIdx int, num int) ([]UsageProfitStats, int64, error) {
	var rows []UsageProfitStats
	groupSelect, groupBy := usageProfitStatsGroupFields(query.GroupBy)
	total, err := countUsageUserStatsGroups(query, groupSelect, groupBy)
	if err != nil || total == 0 {
		return rows, total, err
	}
	tx, err := buildUsageProfitStatsQuery(query)
	if err != nil {
		return nil, total, err
	}
	if err = tx.Offset(startIdx).Limit(num).Find(&rows).Error; err != nil {
		return nil, total, err
	}
	if err = fillUsageProfitStatsRemarks(rows); err != nil {
		return nil, total, err
	}
	return rows, total, nil
}

func buildUsageProfitStatsQuery(query UsageStatsQuery) (*gorm.DB, error) {
	dimensionSelect, groupBy := usageProfitStatsSelectFields(query.GroupBy)
	tx := DB.Model(&UsageDailyStats{}).
		Select(dimensionSelect + usageProfitStatsAggregateSelect())
	tx, err := applyUsageUserStatsQuery(tx, query)
	if err != nil {
		return nil, err
	}
	defaultOrderBy := usageProfitStatsDefaultOrderBy(query.GroupBy)
	orderBy := usageStatsOrderBy(query, defaultOrderBy)
	if strings.TrimSpace(query.SortBy) == UsageStatsSortByProfitRate {
		orderBy = usageProfitRateOrderBy(query.GroupBy, query.SortOrder, defaultOrderBy)
	}
	return tx.Group(groupBy).Order(orderBy), nil
}

func buildUsageProfitStatsTotalsQuery() *gorm.DB {
	return DB.Model(&UsageDailyStats{}).
		Select(fmt.Sprintf(`coalesce(sum(request_count), 0) as request_count,
coalesce(sum(gross_quota), 0) as gross_quota,
coalesce(sum(refund_quota), 0) as refund_quota,
coalesce(sum(net_quota), 0) as net_quota,
coalesce(sum(case when cost_ratio_snapshot = %[1]d then 0 else cost_base_quota end), 0) as cost_base_quota,
case when count(*) > 0 and min(cost_ratio_snapshot) = max(cost_ratio_snapshot) then min(cost_ratio_snapshot) else -1 end as cost_ratio_snapshot,
coalesce(sum(case when cost_ratio_snapshot = %[1]d then 0 else cost_quota end), 0) as cost_quota,
coalesce(sum(case when cost_ratio_snapshot = %[1]d then 0 else gross_profit_quota end), 0) as gross_profit_quota,
coalesce(sum(case when cost_ratio_snapshot = %[2]d then 1 else 0 end), 0) as cost_unconfigured_count,
coalesce(sum(case when cost_ratio_snapshot = %[1]d then 1 else 0 end), 0) as excluded_cost_count,
coalesce(sum(case when cost_ratio_snapshot = %[1]d then net_quota else 0 end), 0) as excluded_net_quota`, usageCostDeletedChannel, usageCostUnknownRatio))
}

func usageProfitStatsGroupFields(groupBy string) (string, string) {
	switch groupBy {
	case UsageStatsGroupByDate:
		return "stat_date", "stat_date"
	case UsageStatsGroupByDetail:
		return "user_id, channel_id, model_name, upstream_model_name",
			"user_id, channel_id, model_name, upstream_model_name"
	case UsageStatsGroupByChannel:
		return "channel_id", "channel_id"
	default:
		return "user_id", "user_id"
	}
}

func usageProfitStatsSelectFields(groupBy string) (string, string) {
	switch groupBy {
	case UsageStatsGroupByDate:
		return "stat_date, 0 as user_id, '' as username, 0 as channel_id, '' as channel_name, '' as model_name, '' as upstream_model_name,",
			"stat_date"
	case UsageStatsGroupByDetail:
		return "user_id, max(username_snapshot) as username, channel_id, max(channel_name_snapshot) as channel_name, model_name, upstream_model_name,",
			"user_id, channel_id, model_name, upstream_model_name"
	case UsageStatsGroupByChannel:
		return "0 as user_id, '' as username, channel_id, max(channel_name_snapshot) as channel_name, '' as model_name, '' as upstream_model_name,",
			"channel_id"
	default:
		return "user_id, max(username_snapshot) as username, 0 as channel_id, '' as channel_name, '' as model_name, '' as upstream_model_name,",
			"user_id"
	}
}

func usageProfitStatsAggregateSelect() string {
	return fmt.Sprintf(`sum(request_count) as request_count,
sum(gross_quota) as gross_quota, sum(refund_quota) as refund_quota, sum(net_quota) as net_quota,
sum(case when cost_ratio_snapshot = %[1]d then 0 else cost_base_quota end) as cost_base_quota,
case when count(*) > 0 and min(cost_ratio_snapshot) = max(cost_ratio_snapshot) then min(cost_ratio_snapshot) else -1 end as cost_ratio_snapshot,
sum(case when cost_ratio_snapshot = %[1]d then 0 else cost_quota end) as cost_quota,
sum(case when cost_ratio_snapshot = %[1]d then 0 else gross_profit_quota end) as gross_profit_quota,
sum(case when cost_ratio_snapshot = %[2]d then 1 else 0 end) as cost_unconfigured_count,
sum(case when cost_ratio_snapshot = %[1]d then 1 else 0 end) as excluded_cost_count,
sum(case when cost_ratio_snapshot = %[1]d then net_quota else 0 end) as excluded_net_quota`, usageCostDeletedChannel, usageCostUnknownRatio)
}

func usageProfitStatsDefaultOrderBy(groupBy string) string {
	switch groupBy {
	case UsageStatsGroupByDate:
		return "stat_date desc"
	case UsageStatsGroupByDetail:
		return "gross_profit_quota desc, user_id asc, channel_id asc, model_name asc"
	case UsageStatsGroupByChannel:
		return "gross_profit_quota desc, channel_id asc"
	default:
		return "gross_profit_quota desc, user_id asc"
	}
}

// usageProfitRateOrderBy 按前端展示口径计算毛利率，并将无法计算的记录稳定放到末尾。
// 使用聚合表达式而不是 SELECT 别名，保证 PostgreSQL、MySQL 和 SQLite 行为一致。
func usageProfitRateOrderBy(groupBy, sortOrder, defaultOrderBy string) string {
	unconfiguredCount := fmt.Sprintf("sum(case when cost_ratio_snapshot = %d then 1 else 0 end)", usageCostUnknownRatio)
	excludedCount := fmt.Sprintf("sum(case when cost_ratio_snapshot = %d then 1 else 0 end)", usageCostDeletedChannel)
	excludedNetQuota := fmt.Sprintf("sum(case when cost_ratio_snapshot = %d then net_quota else 0 end)", usageCostDeletedChannel)
	effectiveNetQuota := fmt.Sprintf("(sum(net_quota) - %s)", excludedNetQuota)
	grossProfitQuota := fmt.Sprintf("sum(case when cost_ratio_snapshot = %d then 0 else gross_profit_quota end)", usageCostDeletedChannel)

	invalidConditions := []string{unconfiguredCount + " > 0", effectiveNetQuota + " = 0"}
	if groupBy == UsageStatsGroupByChannel || groupBy == UsageStatsGroupByDetail {
		invalidConditions = append(invalidConditions, excludedCount+" > 0")
	}
	invalidRank := "case when " + strings.Join(invalidConditions, " or ") + " then 1 else 0 end"
	rate := fmt.Sprintf("(1.0 * %s / case when %s = 0 then 1 else %s end)", grossProfitQuota, effectiveNetQuota, effectiveNetQuota)
	return fmt.Sprintf("%s asc, %s %s, %s", invalidRank, rate, usageStatsSortOrder(sortOrder), defaultOrderBy)
}

func fillUsageProfitStatsRemarks(rows []UsageProfitStats) error {
	userIds := make([]int, 0)
	seen := make(map[int]struct{})
	for _, row := range rows {
		if row.UserId <= 0 {
			continue
		}
		if _, ok := seen[row.UserId]; ok {
			continue
		}
		seen[row.UserId] = struct{}{}
		userIds = append(userIds, row.UserId)
	}
	if len(userIds) == 0 {
		return nil
	}
	var users []struct {
		Id     int    `gorm:"column:id"`
		Remark string `gorm:"column:remark"`
	}
	if err := DB.Model(&User{}).Select("id, remark").Where("id IN ?", userIds).Find(&users).Error; err != nil {
		return err
	}
	remarks := make(map[int]string, len(users))
	for _, user := range users {
		remarks[user.Id] = user.Remark
	}
	for i := range rows {
		rows[i].UserRemark = remarks[rows[i].UserId]
	}
	return nil
}

func GetUsageSummaryStats(query UsageStatsQuery) ([]UsageSummaryStats, error) {
	var rows []UsageSummaryStats
	tx, err := buildUsageSummaryStatsQuery(query)
	if err != nil {
		return nil, err
	}
	err = tx.Find(&rows).Error
	return rows, err
}

func GetUsageSummaryStatsPage(query UsageStatsQuery, startIdx int, num int) ([]UsageSummaryStats, int64, error) {
	var rows []UsageSummaryStats
	total, err := countUsageStatsGroups(query, "stat_date", "stat_date")
	if err != nil || total == 0 {
		return rows, total, err
	}
	tx, err := buildUsageSummaryStatsQuery(query)
	if err != nil {
		return nil, total, err
	}
	err = tx.Offset(startIdx).Limit(num).Find(&rows).Error
	return rows, total, err
}

func buildUsageSummaryStatsQuery(query UsageStatsQuery) (*gorm.DB, error) {
	tx := DB.Model(&UsageDailyStats{}).
		Select(`stat_date,
sum(request_count) as request_count, sum(stream_count) as stream_count,
count(distinct user_id) as active_user_count,
count(distinct channel_id) as active_channel_count, count(distinct model_name) as active_model_count,
sum(prompt_tokens) as prompt_tokens, sum(completion_tokens) as completion_tokens, sum(total_tokens) as total_tokens,
sum(cache_read_tokens) as cache_read_tokens, sum(cache_write_tokens) as cache_write_tokens,
sum(cache_write_5m_tokens) as cache_write_5m_tokens, sum(cache_write_1h_tokens) as cache_write_1h_tokens,
sum(audio_input_tokens) as audio_input_tokens, sum(audio_output_tokens) as audio_output_tokens,
sum(image_input_tokens) as image_input_tokens, sum(image_output_tokens) as image_output_tokens,
sum(gross_quota) as gross_quota, sum(refund_quota) as refund_quota, sum(net_quota) as net_quota,
sum(use_time_sum) as use_time_sum, sum(first_response_time_sum) as first_response_time_sum`)
	tx, err := ApplyUsageStatsQuery(tx, query)
	if err != nil {
		return nil, err
	}
	return tx.Group("stat_date").Order(usageStatsOrderBy(query, "stat_date desc")), nil
}

func usageStatsOrderBy(query UsageStatsQuery, defaultOrderBy string) string {
	sortExpr := usageStatsSortExpression(query.SortBy, query.GroupBy)
	if sortExpr == "" {
		return defaultOrderBy
	}
	stableOrderBy := usageStatsDropOrderTerm(defaultOrderBy, sortExpr)
	if stableOrderBy == "" {
		return fmt.Sprintf("%s %s", sortExpr, usageStatsSortOrder(query.SortOrder))
	}
	return fmt.Sprintf("%s %s, %s", sortExpr, usageStatsSortOrder(query.SortOrder), stableOrderBy)
}

func usageStatsSortExpression(sortBy string, groupBy string) string {
	switch strings.TrimSpace(sortBy) {
	case UsageStatsSortByDate:
		if groupBy == UsageStatsGroupByDate || groupBy == UsageStatsGroupByDetail || groupBy == "" {
			return "stat_date"
		}
	case UsageStatsSortByNetQuota:
		return "net_quota"
	case UsageStatsSortByRequests:
		return "request_count"
	case UsageStatsSortByTokens:
		return "total_tokens"
	case UsageStatsSortByCache:
		return "sum(cache_read_tokens) + case when sum(cache_write_5m_tokens) + sum(cache_write_1h_tokens) > 0 then sum(cache_write_5m_tokens) + sum(cache_write_1h_tokens) else sum(cache_write_tokens) end"
	case UsageStatsSortByCost:
		return "cost_quota"
	case UsageStatsSortByProfit:
		return "gross_profit_quota"
	}
	return ""
}

func usageStatsSortOrder(sortOrder string) string {
	if strings.TrimSpace(strings.ToLower(sortOrder)) == UsageStatsSortOrderAsc {
		return UsageStatsSortOrderAsc
	}
	return UsageStatsSortOrderDesc
}

func usageStatsDropOrderTerm(orderBy string, expr string) string {
	terms := strings.Split(orderBy, ",")
	kept := make([]string, 0, len(terms))
	for _, term := range terms {
		normalized := strings.TrimSpace(term)
		if normalized == "" {
			continue
		}
		if strings.EqualFold(usageStatsOrderTermExpression(normalized), expr) {
			continue
		}
		kept = append(kept, normalized)
	}
	return strings.Join(kept, ", ")
}

func usageStatsOrderTermExpression(term string) string {
	fields := strings.Fields(term)
	if len(fields) == 0 {
		return ""
	}
	last := strings.ToLower(fields[len(fields)-1])
	if last == UsageStatsSortOrderAsc || last == UsageStatsSortOrderDesc {
		fields = fields[:len(fields)-1]
	}
	return strings.Join(fields, " ")
}

func GetUsageStatsTotals(query UsageStatsQuery) (*UsageStatsTotals, error) {
	tx := buildUsageStatsTotalsQuery()
	tx, err := ApplyUsageStatsQuery(tx, query)
	if err != nil {
		return nil, err
	}
	return scanUsageStatsTotals(tx)
}

func buildUsageStatsTotalsQuery() *gorm.DB {
	return DB.Model(&UsageDailyStats{}).
		Select(`coalesce(sum(request_count), 0) as request_count,
coalesce(sum(stream_count), 0) as stream_count,
coalesce(sum(prompt_tokens), 0) as prompt_tokens,
coalesce(sum(completion_tokens), 0) as completion_tokens,
coalesce(sum(total_tokens), 0) as total_tokens,
coalesce(sum(cache_read_tokens), 0) as cache_read_tokens,
coalesce(sum(cache_write_tokens), 0) as cache_write_tokens,
coalesce(sum(cache_write_5m_tokens), 0) as cache_write_5m_tokens,
coalesce(sum(cache_write_1h_tokens), 0) as cache_write_1h_tokens,
coalesce(sum(audio_input_tokens), 0) as audio_input_tokens,
coalesce(sum(audio_output_tokens), 0) as audio_output_tokens,
coalesce(sum(image_input_tokens), 0) as image_input_tokens,
coalesce(sum(image_output_tokens), 0) as image_output_tokens,
coalesce(sum(gross_quota), 0) as gross_quota,
coalesce(sum(refund_quota), 0) as refund_quota,
coalesce(sum(net_quota), 0) as net_quota,
coalesce(sum(use_time_sum), 0) as use_time_sum,
coalesce(sum(first_response_time_sum), 0) as first_response_time_sum`)
}

func scanUsageStatsTotals(tx *gorm.DB) (*UsageStatsTotals, error) {
	var totals UsageStatsTotals
	if err := tx.Scan(&totals).Error; err != nil {
		return nil, err
	}
	return &totals, nil
}

func countUsageStatsGroups(query UsageStatsQuery, groupSelect string, groupBy string) (int64, error) {
	tx := DB.Model(&UsageDailyStats{}).Select(groupSelect)
	tx, err := ApplyUsageStatsQuery(tx, query)
	if err != nil {
		return 0, err
	}
	var total int64
	err = DB.Table("(?) as usage_stats_groups", tx.Group(groupBy)).Count(&total).Error
	return total, err
}

func countUsageUserStatsGroups(query UsageStatsQuery, groupSelect string, groupBy string) (int64, error) {
	tx := DB.Model(&UsageDailyStats{}).Select(groupSelect)
	tx, err := applyUsageUserStatsQuery(tx, query)
	if err != nil {
		return 0, err
	}
	var total int64
	err = DB.Table("(?) as usage_stats_groups", tx.Group(groupBy)).Count(&total).Error
	return total, err
}

func RebuildUsageDailyStatsForDates(dates []time.Time, instanceId string) error {
	normalized := normalizeUsageStatDates(dates)
	for _, date := range normalized {
		if err := RebuildUsageDailyStatsForDate(date, instanceId); err != nil {
			return err
		}
	}
	return nil
}

func RebuildUsageDailyStatsForDate(date time.Time, instanceId string) error {
	return RebuildUsageDailyStatsForDateWithContext(context.Background(), date, instanceId)
}

// RepriceUsageDailyStatsForDateWithContext 使用当前渠道成本规则刷新指定日期的成本与毛利快照。
// 该操作只读取汇总表，不回扫日志，也不会改变请求、Token 或用量字段。
func RepriceUsageDailyStatsForDateWithContext(ctx context.Context, date time.Time) error {
	if ctx == nil {
		ctx = context.Background()
	}
	statDate := date.Format("2006-01-02")
	var channelIdValues []int
	if err := DB.WithContext(ctx).Model(&UsageDailyStats{}).
		Distinct("channel_id").
		Where("stat_date = ?", statDate).
		Pluck("channel_id", &channelIdValues).Error; err != nil {
		return err
	}
	channelIds := make(map[int]struct{}, len(channelIdValues))
	for _, channelId := range channelIdValues {
		if channelId > 0 {
			channelIds[channelId] = struct{}{}
		}
	}
	channelSnapshots, err := getUsageDailyStatsChannelSnapshotsWithContext(ctx, channelIds)
	if err != nil {
		return err
	}

	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		rows := make([]UsageDailyStats, 0, 500)
		return tx.Model(&UsageDailyStats{}).
			Where("stat_date = ?", statDate).
			Order("id asc").
			FindInBatches(&rows, 500, func(_ *gorm.DB, _ int) error {
				now := common.GetTimestamp()
				for i := range rows {
					channelSnapshot, ok := channelSnapshots[rows[i].ChannelId]
					if !ok && rows[i].ChannelId > 0 {
						markUsageDailyStatsDeletedChannelCost(&rows[i])
					} else {
						applyUsageDailyStatsCost(&rows[i], channelSnapshot.CostRules)
					}
					rows[i].UpdatedAt = now
				}
				return tx.Clauses(clause.OnConflict{
					Columns: []clause.Column{{Name: "id"}},
					DoUpdates: clause.AssignmentColumns([]string{
						"cost_ratio_snapshot",
						"cost_quota",
						"gross_profit_quota",
						"cost_rule_snapshot",
						"updated_at",
					}),
				}).CreateInBatches(&rows, 500).Error
			}).Error
	})
}

// RebuildUsageDailyStatsForDateWithContext 在调用方上下文有效期间重建指定日期的用量汇总。
func RebuildUsageDailyStatsForDateWithContext(ctx context.Context, date time.Time, instanceId string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	statDate := date.Format("2006-01-02")
	now := common.GetTimestamp()
	if err := upsertUsageSummaryRunWithContext(ctx, statDate, UsageSummaryStatusRunning, now, 0, "", instanceId); err != nil {
		return err
	}
	if err := rebuildUsageDailyStatsForDateWithContext(ctx, date); err != nil {
		// 失败状态必须脱离任务取消信号，但仅允许当前 owner 更新，避免旧 worker 覆盖新租约状态。
		failureCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), usageSummaryFailureTimeout)
		_ = markUsageSummaryRunFailedWithContext(failureCtx, statDate, common.GetTimestamp(), err.Error(), instanceId)
		cancel()
		return err
	}
	return upsertUsageSummaryRunWithContext(ctx, statDate, UsageSummaryStatusSuccess, now, common.GetTimestamp(), "", instanceId)
}

func rebuildUsageDailyStatsForDate(date time.Time) error {
	return rebuildUsageDailyStatsForDateWithContext(context.Background(), date)
}

func rebuildUsageDailyStatsForDateWithContext(ctx context.Context, date time.Time) error {
	start := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.Local)
	end := start.AddDate(0, 0, 1)
	statDate := start.Format("2006-01-02")

	accumulator, err := accumulateUsageLogsForDailyStatsWithContext(ctx, statDate, start.Unix(), end.Unix())
	if err != nil {
		return err
	}
	channelSnapshots, err := getUsageDailyStatsChannelSnapshotsWithContext(ctx, accumulator.channelIds)
	if err != nil {
		return err
	}
	rows := accumulator.finalize(channelSnapshots)
	now := common.GetTimestamp()
	for i := range rows {
		rows[i].CreatedAt = now
		rows[i].UpdatedAt = now
	}

	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("stat_date = ?", statDate).Delete(&UsageDailyStats{}).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		return tx.CreateInBatches(rows, 500).Error
	})
}

func accumulateUsageLogsForDailyStatsWithContext(ctx context.Context, statDate string, startUnix, endUnix int64) (accumulator *usageDailyStatsAccumulator, err error) {
	order := "created_at asc, id asc"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order = "created_at asc, request_id asc"
	}
	rows, err := LOG_DB.WithContext(ctx).Model(&Log{}).
		Select([]string{
			"id",
			"user_id",
			"username",
			"created_at",
			"type",
			"prompt_tokens",
			"completion_tokens",
			"quota",
			"use_time",
			"is_stream",
			"channel_id",
			"token_id",
			"token_name",
			"model_name",
			logGroupCol,
			"other",
		}).
		Where("created_at >= ? AND created_at < ?", startUnix, endUnix).
		Where("type IN ?", []int{LogTypeConsume, LogTypeRefund}).
		Order(order).
		Rows()
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); err == nil && closeErr != nil {
			accumulator = nil
			err = closeErr
		}
	}()

	accumulator = newUsageDailyStatsAccumulator(statDate)
	for rows.Next() {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		var log Log
		if scanErr := LOG_DB.ScanRows(rows, &log); scanErr != nil {
			return nil, scanErr
		}
		accumulator.add(log)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, rowsErr
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	return accumulator, nil
}

type usageDailyStatsKey struct {
	UserId            int
	TokenId           int
	ChannelId         int
	ModelName         string
	UpstreamModelName string
	GroupName         string
	BillingSource     string
	IsStream          bool
}

type usageDailyStatsAccumulator struct {
	statDate   string
	stats      map[usageDailyStatsKey]*UsageDailyStats
	channelIds map[int]struct{}
}

func newUsageDailyStatsAccumulator(statDate string) *usageDailyStatsAccumulator {
	return &usageDailyStatsAccumulator{
		statDate:   statDate,
		stats:      make(map[usageDailyStatsKey]*UsageDailyStats),
		channelIds: make(map[int]struct{}),
	}
}

func (accumulator *usageDailyStatsAccumulator) add(log Log) {
	if log.ChannelId > 0 {
		accumulator.channelIds[log.ChannelId] = struct{}{}
	}
	other := parseUsageLogOtherStats(log.Other)
	groupName := strings.TrimSpace(log.Group)
	upstreamModelName := strings.TrimSpace(other.UpstreamModelName)
	billingSource := strings.TrimSpace(other.BillingSource)
	key := usageDailyStatsKey{
		UserId:            log.UserId,
		TokenId:           log.TokenId,
		ChannelId:         log.ChannelId,
		ModelName:         emptyIfNil(log.ModelName),
		UpstreamModelName: upstreamModelName,
		GroupName:         groupName,
		BillingSource:     billingSource,
		IsStream:          log.IsStream,
	}
	row, ok := accumulator.stats[key]
	if !ok {
		row = &UsageDailyStats{
			StatDate:          accumulator.statDate,
			UserId:            log.UserId,
			UsernameSnapshot:  emptyIfNil(log.Username),
			TokenId:           log.TokenId,
			TokenNameSnapshot: emptyIfNil(log.TokenName),
			ChannelId:         log.ChannelId,
			ModelName:         key.ModelName,
			UpstreamModelName: upstreamModelName,
			GroupName:         groupName,
			BillingSource:     billingSource,
			IsStream:          log.IsStream,
			CostRatioSnapshot: usageCostUnknownRatio,
		}
		accumulator.stats[key] = row
	}

	businessKind := billingBusinessKindFromSignals(log.ModelName, other.IsTask, len(other.TaskID) > 0)
	_, businessRequestCount := billingEventSemanticsFromSignals(
		log.Type,
		businessKind,
		len(other.PreConsumedQuota) > 0,
		len(other.ActualQuota) > 0,
	)
	if businessRequestCount > 0 {
		row.RequestCount++
		if log.IsStream {
			row.StreamCount++
		}
		row.PromptTokens += int64(log.PromptTokens)
		row.CompletionTokens += int64(log.CompletionTokens)
		row.TotalTokens += int64(log.PromptTokens + log.CompletionTokens)
		row.CacheReadTokens += other.CacheReadTokens
		row.CacheWriteTokens += other.CacheWriteTokens
		row.CacheWrite5mTokens += other.CacheWrite5mTokens
		row.CacheWrite1hTokens += other.CacheWrite1hTokens
		row.AudioInputTokens += other.AudioInputTokens
		row.AudioOutputTokens += other.AudioOutputTokens
		row.ImageInputTokens += other.ImageInputTokens
		row.ImageOutputTokens += other.ImageOutputTokens
		row.UseTimeSum += int64(log.UseTime)
		if other.FirstResponseTimeRaw > 0 {
			row.FirstResponseTimeSum += int64(math.Round(other.FirstResponseTimeRaw))
		}
	}
	quota := int64(log.Quota)
	if quota < 0 {
		quota = -quota
	}
	if log.Type == LogTypeRefund {
		row.RefundQuota += quota
		row.NetQuota -= quota
	} else {
		row.GrossQuota += int64(log.Quota)
		row.NetQuota += int64(log.Quota)
	}
	costBaseQuota := usageLogCostBaseQuota(quota, other)
	if log.Type == LogTypeRefund {
		row.CostBaseQuota -= costBaseQuota
	} else {
		row.CostBaseQuota += costBaseQuota
	}
}

func (accumulator *usageDailyStatsAccumulator) finalize(channelSnapshots map[int]usageStatsChannelSnapshot) []UsageDailyStats {
	rows := make([]UsageDailyStats, 0, len(accumulator.stats))
	for _, row := range accumulator.stats {
		channelSnapshot, ok := channelSnapshots[row.ChannelId]
		row.ChannelNameSnapshot = channelSnapshot.Name
		if !ok && row.ChannelId > 0 {
			markUsageDailyStatsDeletedChannelCost(row)
		} else {
			applyUsageDailyStatsCost(row, channelSnapshot.CostRules)
		}
		rows = append(rows, *row)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].UserId != rows[j].UserId {
			return rows[i].UserId < rows[j].UserId
		}
		if rows[i].ChannelId != rows[j].ChannelId {
			return rows[i].ChannelId < rows[j].ChannelId
		}
		if rows[i].ModelName != rows[j].ModelName {
			return rows[i].ModelName < rows[j].ModelName
		}
		return rows[i].TokenId < rows[j].TokenId
	})
	return rows
}

func aggregateUsageDailyStats(statDate string, logs []Log, channelSnapshots map[int]usageStatsChannelSnapshot) []UsageDailyStats {
	accumulator := newUsageDailyStatsAccumulator(statDate)
	for _, log := range logs {
		accumulator.add(log)
	}
	return accumulator.finalize(channelSnapshots)
}

type usageStatsChannelSnapshot struct {
	Name      string
	CostRules dto.ChannelCostRules
}

func applyUsageDailyStatsCost(row *UsageDailyStats, rules dto.ChannelCostRules) {
	ratio, ruleName, ok := matchUsageDailyStatsCostRatio(rules, row.ModelName, row.UpstreamModelName)
	if !ok {
		row.CostRatioSnapshot = usageCostUnknownRatio
		row.CostQuota = 0
		row.GrossProfitQuota = 0
		row.CostRuleSnapshot = ""
		return
	}
	ratioSnapshot := int64(math.Round(ratio * usageCostRatioScale))
	costBaseQuota := row.CostBaseQuota
	if costBaseQuota == 0 && row.NetQuota != 0 {
		costBaseQuota = row.NetQuota
	}
	row.CostRatioSnapshot = ratioSnapshot
	row.CostQuota = int64(math.Round(float64(costBaseQuota) * ratio))
	row.GrossProfitQuota = row.NetQuota - row.CostQuota
	row.CostRuleSnapshot = truncateUsageCostRuleSnapshot(ruleName)
}

func usageLogCostBaseQuota(quota int64, other usageLogOtherStats) int64 {
	if quota == 0 {
		return 0
	}
	groupRatio := usageLogEffectiveGroupRatio(other)
	return int64(math.Round(float64(quota) / groupRatio))
}

func usageLogEffectiveGroupRatio(other usageLogOtherStats) float64 {
	if other.UserGroupRatio > 0 {
		return other.UserGroupRatio
	}
	if other.GroupRatio > 0 {
		return other.GroupRatio
	}
	return 1
}

func markUsageDailyStatsDeletedChannelCost(row *UsageDailyStats) {
	row.CostRatioSnapshot = usageCostDeletedChannel
	row.CostQuota = 0
	row.GrossProfitQuota = 0
	row.CostRuleSnapshot = "deleted_channel"
}

func matchUsageDailyStatsCostRatio(rules dto.ChannelCostRules, modelName, upstreamModelName string) (float64, string, bool) {
	modelName = strings.TrimSpace(modelName)
	upstreamModelName = strings.TrimSpace(upstreamModelName)
	for _, rule := range rules.ModelRatios {
		ruleModel := strings.TrimSpace(rule.Model)
		ruleUpstreamModel := strings.TrimSpace(rule.UpstreamModel)
		if ruleModel == "" || ruleUpstreamModel == "" {
			continue
		}
		if ruleModel == modelName && ruleUpstreamModel == upstreamModelName {
			return rule.Ratio, "model_upstream:" + ruleModel + ":" + ruleUpstreamModel, true
		}
	}
	if upstreamModelName != "" {
		for _, rule := range rules.ModelRatios {
			ruleModel := strings.TrimSpace(rule.Model)
			ruleUpstreamModel := strings.TrimSpace(rule.UpstreamModel)
			if ruleModel != "" || ruleUpstreamModel == "" {
				continue
			}
			if ruleUpstreamModel == upstreamModelName {
				return rule.Ratio, "upstream_model:" + ruleUpstreamModel, true
			}
		}
	}
	for _, rule := range rules.ModelRatios {
		ruleModel := strings.TrimSpace(rule.Model)
		ruleUpstreamModel := strings.TrimSpace(rule.UpstreamModel)
		if ruleModel == "" || ruleUpstreamModel != "" {
			continue
		}
		if ruleModel == modelName {
			return rule.Ratio, "model:" + ruleModel, true
		}
	}
	if rules.DefaultRatio != nil {
		return *rules.DefaultRatio, "channel_default", true
	}
	return 0, "", false
}

func truncateUsageCostRuleSnapshot(value string) string {
	runes := []rune(strings.TrimSpace(value))
	if len(runes) <= 191 {
		return string(runes)
	}
	return string(runes[:191])
}

func parseUsageLogOtherStats(other string) usageLogOtherStats {
	if strings.TrimSpace(other) == "" {
		return usageLogOtherStats{}
	}
	var parsed usageLogOtherStats
	if err := common.UnmarshalJsonStr(other, &parsed); err != nil {
		return usageLogOtherStats{}
	}
	return parsed
}

func getUsageDailyStatsChannelSnapshots(channelIds map[int]struct{}) (map[int]usageStatsChannelSnapshot, error) {
	return getUsageDailyStatsChannelSnapshotsWithContext(context.Background(), channelIds)
}

func getUsageDailyStatsChannelSnapshotsWithContext(ctx context.Context, channelIds map[int]struct{}) (map[int]usageStatsChannelSnapshot, error) {
	const batchSize = 500

	if len(channelIds) == 0 {
		return map[int]usageStatsChannelSnapshot{}, nil
	}
	ids := make([]int, 0, len(channelIds))
	for id := range channelIds {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	result := make(map[int]usageStatsChannelSnapshot, len(ids))
	for start := 0; start < len(ids); start += batchSize {
		end := start + batchSize
		if end > len(ids) {
			end = len(ids)
		}
		var channels []struct {
			Id       int    `gorm:"column:id"`
			Name     string `gorm:"column:name"`
			Settings string `gorm:"column:settings"`
		}
		if err := DB.WithContext(ctx).Table("channels").Select([]string{"id", "name", "settings"}).Where("id IN ?", ids[start:end]).Find(&channels).Error; err != nil {
			return nil, err
		}
		for _, channel := range channels {
			settings := dto.ChannelOtherSettings{}
			if strings.TrimSpace(channel.Settings) != "" {
				_ = common.UnmarshalJsonStr(channel.Settings, &settings)
			}
			costRules := dto.ChannelCostRules{}
			if settings.CostRules != nil {
				costRules = *settings.CostRules
			}
			result[channel.Id] = usageStatsChannelSnapshot{
				Name:      channel.Name,
				CostRules: costRules,
			}
		}
	}
	return result, nil
}

func upsertUsageSummaryRunWithContext(ctx context.Context, statDate, status string, startedAt, finishedAt int64, errMsg, instanceId string) error {
	now := common.GetTimestamp()
	var existing UsageSummaryRun
	tx := DB.WithContext(ctx)
	err := tx.Where("stat_date = ?", statDate).First(&existing).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		run := UsageSummaryRun{
			StatDate:     statDate,
			Status:       status,
			StartedAt:    startedAt,
			FinishedAt:   finishedAt,
			ErrorMessage: errMsg,
			InstanceId:   instanceId,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		return tx.Create(&run).Error
	}
	updates := map[string]interface{}{
		"status":        status,
		"started_at":    startedAt,
		"finished_at":   finishedAt,
		"error_message": errMsg,
		"instance_id":   instanceId,
		"updated_at":    now,
	}
	return tx.Model(&UsageSummaryRun{}).Where("stat_date = ?", statDate).Updates(updates).Error
}

func markUsageSummaryRunFailedWithContext(ctx context.Context, statDate string, finishedAt int64, errMsg, instanceId string) error {
	now := common.GetTimestamp()
	return DB.WithContext(ctx).
		Model(&UsageSummaryRun{}).
		Where("stat_date = ? AND instance_id = ? AND status = ?", statDate, instanceId, UsageSummaryStatusRunning).
		Updates(map[string]interface{}{
			"status":        UsageSummaryStatusFailed,
			"finished_at":   finishedAt,
			"error_message": errMsg,
			"updated_at":    now,
		}).Error
}

func normalizeUsageStatDates(dates []time.Time) []time.Time {
	seen := make(map[string]time.Time)
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	for _, date := range dates {
		normalized := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.Local)
		if !normalized.Before(today) {
			continue
		}
		seen[normalized.Format("2006-01-02")] = normalized
	}
	keys := make([]string, 0, len(seen))
	for key := range seen {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]time.Time, 0, len(keys))
	for _, key := range keys {
		result = append(result, seen[key])
	}
	return result
}

func emptyIfNil(value string) string {
	return strings.TrimSpace(value)
}

func UsageStatsDateRangeFromPreset(preset string) (string, string) {
	now := time.Now()
	yesterday := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local).AddDate(0, 0, -1)
	switch strings.TrimSpace(preset) {
	case "recent7":
		return yesterday.AddDate(0, 0, -6).Format("2006-01-02"), yesterday.Format("2006-01-02")
	case "this_month":
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
		return start.Format("2006-01-02"), yesterday.Format("2006-01-02")
	case "last_month":
		thisMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
		start := thisMonth.AddDate(0, -1, 0)
		end := thisMonth.AddDate(0, 0, -1)
		return start.Format("2006-01-02"), end.Format("2006-01-02")
	case "recent30":
		return yesterday.AddDate(0, 0, -29).Format("2006-01-02"), yesterday.Format("2006-01-02")
	default:
		return yesterday.Format("2006-01-02"), yesterday.Format("2006-01-02")
	}
}

func ValidateUsageStatsQuery(query UsageStatsQuery) (UsageStatsQuery, error) {
	query.StartDate = strings.TrimSpace(query.StartDate)
	query.EndDate = strings.TrimSpace(query.EndDate)
	if query.StartDate == "" && query.EndDate == "" {
		query.StartDate, query.EndDate = UsageStatsDateRangeFromPreset("yesterday")
	}
	needDefaultStart := query.StartDate == ""
	if query.EndDate == "" {
		query.EndDate = todayDateString()
	}
	rawEnd, err := time.ParseInLocation("2006-01-02", query.EndDate, time.Local)
	if err != nil {
		return query, fmt.Errorf("invalid end_date")
	}
	if needDefaultStart {
		query.StartDate = rawEnd.AddDate(0, 0, -usageStatsMaxRangeDays+1).Format("2006-01-02")
	}
	start, err := time.ParseInLocation("2006-01-02", query.StartDate, time.Local)
	if err != nil {
		return query, fmt.Errorf("invalid start_date")
	}
	if start.After(rawEnd) {
		return query, fmt.Errorf("start_date cannot be later than end_date")
	}
	end := rawEnd
	today := time.Date(time.Now().Year(), time.Now().Month(), time.Now().Day(), 0, 0, 0, 0, time.Local)
	if !end.Before(today) {
		end = today.AddDate(0, 0, -1)
	}
	if needDefaultStart {
		query.StartDate = end.AddDate(0, 0, -usageStatsMaxRangeDays+1).Format("2006-01-02")
		start, err = time.ParseInLocation("2006-01-02", query.StartDate, time.Local)
		if err != nil {
			return query, fmt.Errorf("invalid start_date")
		}
	}
	if start.After(end) {
		query.StartDate = start.Format("2006-01-02")
		query.EndDate = end.Format("2006-01-02")
		query.NoCompletedDays = true
		return query, nil
	}
	if int(end.Sub(start).Hours()/24)+1 > usageStatsMaxRangeDays {
		return query, fmt.Errorf("date range cannot exceed %d days", usageStatsMaxRangeDays)
	}
	query.StartDate = start.Format("2006-01-02")
	query.EndDate = end.Format("2006-01-02")
	return query, nil
}
