package model

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"

	"gorm.io/gorm"
)

type usageQuotaRange struct {
	start int64
	end   int64
}

type usageQuotaFilter struct {
	userIds   []int
	modelName string
	username  string
	tokenName string
	channel   int
	group     string
}

// SumAllUsedQuota 使用历史日汇总与原始日志尾部计算管理员日志页的消费总额。
func SumAllUsedQuota(ctx context.Context, logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string, channel int, group string) (stat Stat, err error) {
	return sumScopedUsedQuota(ctx, logType, startTimestamp, endTimestamp, usageQuotaFilter{
		modelName: modelName,
		username:  username,
		tokenName: tokenName,
		channel:   channel,
		group:     group,
	})
}

// SumAllUsedQuotaByUserID 按用户 ID 统计管理员日志，避免用户名变更导致统计结果漂移。
func SumAllUsedQuotaByUserID(ctx context.Context, userId int, logType int, startTimestamp int64, endTimestamp int64, modelName string, tokenName string, channel int, group string) (Stat, error) {
	if userId <= 0 {
		return Stat{}, errors.New("查询统计数据失败")
	}
	return sumScopedUsedQuota(ctx, logType, startTimestamp, endTimestamp, usageQuotaFilter{
		userIds:   []int{userId},
		modelName: modelName,
		tokenName: tokenName,
		channel:   channel,
		group:     group,
	})
}

// SumUserUsedQuota 只按认证用户 ID 统计，避免用户名变更影响历史数据归属。
func SumUserUsedQuota(ctx context.Context, userId int, logType int, startTimestamp int64, endTimestamp int64, modelName string, tokenName string, channel int, group string) (Stat, error) {
	if userId <= 0 {
		return Stat{}, errors.New("查询统计数据失败")
	}
	return sumScopedUsedQuota(ctx, logType, startTimestamp, endTimestamp, usageQuotaFilter{
		userIds:   []int{userId},
		modelName: modelName,
		tokenName: tokenName,
		channel:   channel,
		group:     group,
	})
}

func sumScopedUsedQuota(ctx context.Context, logType int, startTimestamp int64, endTimestamp int64, filter usageQuotaFilter) (stat Stat, err error) {
	// 日志页的顶部额度始终表达消费量，保持既有不随日志类型切换的契约。
	_ = logType
	stat.Quota, err = sumAllUsedQuota(ctx, startTimestamp, endTimestamp, filter)
	if err != nil {
		common.SysError("failed to query log quota stat: " + err.Error())
		return stat, errors.New("查询统计数据失败")
	}

	// RPM/TPM 的契约始终是当前 60 秒，不随日志页历史时间范围变化。
	rpmTpmQuery := LOG_DB.WithContext(ctx).Table("logs").
		Select("count(*) rpm, COALESCE(sum(prompt_tokens), 0) + COALESCE(sum(completion_tokens), 0) tpm")
	if rpmTpmQuery, err = applyRawUsageQuotaFilter(rpmTpmQuery, filter); err != nil {
		return stat, err
	}
	rpmTpmQuery = rpmTpmQuery.
		Where("type = ?", LogTypeConsume).
		Where("created_at >= ?", time.Now().Add(-60*time.Second).Unix())
	// 不要直接 Scan 到 stat：当前 RPM/TPM 查询不返回 quota，GORM 会把
	// 已经计算好的额度字段清零，导致前端总额显示为 0。
	var recent Stat
	if err = rpmTpmQuery.Scan(&recent).Error; err != nil {
		common.SysError("failed to query log rpm/tpm stat: " + err.Error())
		return stat, errors.New("查询统计数据失败")
	}
	stat.Rpm = recent.Rpm
	stat.Tpm = recent.Tpm
	return stat, nil
}

func sumAllUsedQuota(ctx context.Context, startTimestamp int64, endTimestamp int64, filter usageQuotaFilter) (int64, error) {
	startedAt := time.Now()
	fullHistoricalDays := 0
	summaryFallbackDays := 0
	intradayAsOf := int64(0)
	intradayFallback := false
	openBoundFallback := false
	defer func() {
		elapsed := time.Since(startedAt)
		if summaryFallbackDays > 0 || intradayFallback || openBoundFallback || elapsed >= 500*time.Millisecond {
			logger.LogWarn(ctx, fmt.Sprintf(
				"usage quota aggregation diagnostics start_timestamp=%d end_timestamp=%d summary_days=%d summary_fallback_days=%d intraday_as_of=%d intraday_fallback=%t open_bound_fallback=%t elapsed_ms=%d",
				startTimestamp,
				endTimestamp,
				fullHistoricalDays,
				summaryFallbackDays,
				intradayAsOf,
				intradayFallback,
				openBoundFallback,
				elapsed.Milliseconds(),
			))
		}
	}()

	if startTimestamp == 0 || endTimestamp == 0 || startTimestamp > endTimestamp || endTimestamp == int64(^uint64(0)>>1) {
		openBoundFallback = true
		return sumRawUsedQuota(ctx, usageQuotaRange{start: startTimestamp, end: endTimestamp}, filter, true)
	}

	now := time.Now()
	endExclusive := endTimestamp + 1
	todayStart := beginningOfLocalDay(now)
	fullHistoricalDayRanges := make([]time.Time, 0)
	rawRanges := make([]usageQuotaRange, 0, 2)
	useIntraday := false
	intradayEnd := int64(0)

	for cursor := startTimestamp; cursor < endExclusive; {
		dayStart := beginningOfLocalDay(time.Unix(cursor, 0))
		dayStartUnix := dayStart.Unix()
		dayEndUnix := dayStart.AddDate(0, 0, 1).Unix()
		segmentEnd := min(endExclusive, dayEndUnix)
		isFullDay := cursor == dayStartUnix && segmentEnd == dayEndUnix

		switch {
		case isFullDay && dayStart.Before(todayStart):
			fullHistoricalDayRanges = append(fullHistoricalDayRanges, dayStart)
		case dayStart.Equal(todayStart) && cursor == dayStartUnix && endTimestamp >= now.Unix():
			useIntraday = true
			intradayEnd = segmentEnd
		default:
			rawRanges = append(rawRanges, usageQuotaRange{start: cursor, end: segmentEnd})
		}
		cursor = segmentEnd
	}

	fullHistoricalDays = len(fullHistoricalDayRanges)
	successfulDates, err := getSuccessfulUsageSummaryDates(ctx, fullHistoricalDayRanges)
	if err != nil {
		return 0, err
	}
	dailyRanges := make([]usageQuotaRange, 0)
	for _, day := range fullHistoricalDayRanges {
		rangeForDay := usageQuotaRange{start: day.Unix(), end: day.AddDate(0, 0, 1).Unix()}
		if _, ok := successfulDates[day.Format("2006-01-02")]; ok {
			dailyRanges = append(dailyRanges, rangeForDay)
		} else {
			rawRanges = append(rawRanges, rangeForDay)
			summaryFallbackDays++
		}
	}

	var quota int64
	for _, dateRange := range mergeUsageQuotaRanges(dailyRanges) {
		part, queryErr := sumDailyUsedQuota(ctx, dateRange, filter)
		if queryErr != nil {
			return 0, queryErr
		}
		quota += part
	}
	// 原始日志回退严格按自然日执行，不能把连续缺失日重新合并成大范围扫描。
	for _, rawRange := range rawRanges {
		part, queryErr := sumRawUsedQuota(ctx, rawRange, filter, false)
		if queryErr != nil {
			return 0, queryErr
		}
		quota += part
	}

	if useIntraday {
		state, stateErr := GetUsageIntradayUserState(ctx)
		if stateErr != nil {
			return 0, stateErr
		}
		if state != nil {
			intradayAsOf = state.AsOf
		}
		if state != nil && state.StatDate == todayStart.Format("2006-01-02") && state.AsOf > todayStart.Unix() && state.AsOf < intradayEnd {
			part, queryErr := sumScopedIntradayGrossQuota(ctx, todayStart.Format("2006-01-02"), state.AsOf, filter)
			if queryErr != nil {
				return 0, queryErr
			}
			quota += part
			part, queryErr = sumRawUsedQuota(ctx, usageQuotaRange{start: state.AsOf, end: intradayEnd}, filter, false)
			if queryErr != nil {
				return 0, queryErr
			}
			quota += part
		} else {
			intradayFallback = true
			part, queryErr := sumRawUsedQuota(ctx, usageQuotaRange{start: todayStart.Unix(), end: intradayEnd}, filter, false)
			if queryErr != nil {
				return 0, queryErr
			}
			quota += part
		}
	}
	return quota, nil
}

func getSuccessfulUsageSummaryDates(ctx context.Context, days []time.Time) (map[string]struct{}, error) {
	result := make(map[string]struct{}, len(days))
	if len(days) == 0 {
		return result, nil
	}
	var dates []string
	err := DB.WithContext(ctx).Model(&UsageSummaryRun{}).
		Where("status = ? AND stat_date >= ? AND stat_date <= ?", UsageSummaryStatusSuccess, days[0].Format("2006-01-02"), days[len(days)-1].Format("2006-01-02")).
		Pluck("stat_date", &dates).Error
	if err != nil {
		return nil, err
	}
	for _, date := range dates {
		result[date] = struct{}{}
	}
	return result, nil
}

func sumDailyUsedQuota(ctx context.Context, dateRange usageQuotaRange, filter usageQuotaFilter) (int64, error) {
	var result struct {
		Quota int64 `gorm:"column:quota"`
	}
	startDate := time.Unix(dateRange.start, 0).In(time.Local).Format("2006-01-02")
	endDate := time.Unix(dateRange.end, 0).In(time.Local).AddDate(0, 0, -1).Format("2006-01-02")
	tx := DB.WithContext(ctx).Model(&UsageDailyStats{}).
		Select("COALESCE(sum(gross_quota), 0) quota").
		Where("stat_date >= ? AND stat_date <= ?", startDate, endDate)
	tx, err := applyDailyUsageQuotaFilter(tx, filter)
	if err != nil {
		return 0, err
	}
	if err = tx.Scan(&result).Error; err != nil {
		return 0, err
	}
	return result.Quota, nil
}

func sumScopedIntradayGrossQuota(ctx context.Context, statDate string, asOf int64, filter usageQuotaFilter) (int64, error) {
	var result struct {
		Quota int64 `gorm:"column:quota"`
	}
	tx := DB.WithContext(ctx).Model(&UsageIntradayUserStats{}).
		Select("COALESCE(sum(gross_quota), 0) quota").
		Where("stat_date = ? AND bucket_start < ?", statDate, asOf)
	tx, err := applyDailyUsageQuotaFilter(tx, filter)
	if err != nil {
		return 0, err
	}
	if err = tx.Scan(&result).Error; err != nil {
		return 0, err
	}
	return result.Quota, nil
}

func sumRawUsedQuota(ctx context.Context, dateRange usageQuotaRange, filter usageQuotaFilter, preserveOpenBounds bool) (int64, error) {
	var result struct {
		Quota int64 `gorm:"column:quota"`
	}
	tx := LOG_DB.WithContext(ctx).Table("logs").Select("COALESCE(sum(quota), 0) quota")
	tx, err := applyRawUsageQuotaFilter(tx, filter)
	if err != nil {
		return 0, err
	}
	if preserveOpenBounds {
		if dateRange.start != 0 {
			tx = tx.Where("created_at >= ?", dateRange.start)
		}
		if dateRange.end != 0 {
			tx = tx.Where("created_at <= ?", dateRange.end)
		}
	} else {
		tx = tx.Where("created_at >= ? AND created_at < ?", dateRange.start, dateRange.end)
	}
	if err = tx.Where("type = ?", LogTypeConsume).Scan(&result).Error; err != nil {
		return 0, err
	}
	return result.Quota, nil
}

func applyRawUsageQuotaFilter(tx *gorm.DB, filter usageQuotaFilter) (*gorm.DB, error) {
	if len(filter.userIds) > 0 {
		tx = tx.Where("user_id IN ?", filter.userIds)
	} else {
		var err error
		if tx, err = applyExplicitLogTextFilter(tx, "username", filter.username); err != nil {
			return nil, err
		}
	}
	var err error
	if tx, err = applyExplicitLogTextFilter(tx, "model_name", filter.modelName); err != nil {
		return nil, err
	}
	if filter.tokenName != "" {
		tx = tx.Where("token_name = ?", filter.tokenName)
	}
	if filter.channel != 0 {
		tx = tx.Where("channel_id = ?", filter.channel)
	}
	if filter.group != "" {
		tx = tx.Where(logGroupCol+" = ?", filter.group)
	}
	return tx, nil
}

func applyDailyUsageQuotaFilter(tx *gorm.DB, filter usageQuotaFilter) (*gorm.DB, error) {
	username := filter.username
	if len(filter.userIds) > 0 {
		username = ""
	}
	tx, err := ApplyUsageStatsQuery(tx, UsageStatsQuery{
		ChannelId: filter.channel,
		Username:  username,
		TokenName: filter.tokenName,
		ModelName: filter.modelName,
		GroupName: filter.group,
	})
	if err != nil {
		return nil, err
	}
	if len(filter.userIds) > 0 {
		tx = tx.Where("user_id IN ?", filter.userIds)
	}
	return tx, nil
}

func mergeUsageQuotaRanges(ranges []usageQuotaRange) []usageQuotaRange {
	if len(ranges) < 2 {
		return ranges
	}
	sort.Slice(ranges, func(i, j int) bool {
		return ranges[i].start < ranges[j].start
	})
	merged := make([]usageQuotaRange, 0, len(ranges))
	for _, current := range ranges {
		last := len(merged) - 1
		if last >= 0 && current.start <= merged[last].end {
			if current.end > merged[last].end {
				merged[last].end = current.end
			}
			continue
		}
		merged = append(merged, current)
	}
	return merged
}

func beginningOfLocalDay(value time.Time) time.Time {
	local := value.In(time.Local)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.Local)
}
