package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const usageIntradayStateID = 1

// UsageIntradayUserStats 保存一个五分钟用户用量桶；历史财务口径仍以 UsageDailyStats 为准。
type UsageIntradayUserStats struct {
	Id                   int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	BucketStart          int64  `json:"bucket_start" gorm:"bigint;not null;uniqueIndex:idx_usage_intraday_user_unique,priority:1;index:idx_usage_intraday_bucket"`
	DimensionHash        string `json:"-" gorm:"type:char(64);not null;default:'';uniqueIndex:idx_usage_intraday_user_unique,priority:2"`
	StatDate             string `json:"stat_date" gorm:"type:varchar(10);not null;index:idx_usage_intraday_date_user_model,priority:1;index:idx_usage_intraday_date_model,priority:1"`
	UserId               int    `json:"user_id" gorm:"not null;default:0;index:idx_usage_intraday_date_user_model,priority:2"`
	UsernameSnapshot     string `json:"username_snapshot" gorm:"type:varchar(64);not null;default:''"`
	TokenId              int    `json:"token_id" gorm:"not null;default:0"`
	TokenNameSnapshot    string `json:"token_name_snapshot" gorm:"type:varchar(128);not null;default:''"`
	ChannelId            int    `json:"channel_id" gorm:"not null;default:0"`
	ModelName            string `json:"model_name" gorm:"type:varchar(191);not null;default:'';index:idx_usage_intraday_date_user_model,priority:3;index:idx_usage_intraday_date_model,priority:2"`
	UpstreamModelName    string `json:"upstream_model_name" gorm:"type:varchar(191);not null;default:''"`
	GroupName            string `json:"group_name" gorm:"type:varchar(64);not null;default:''"`
	BillingSource        string `json:"billing_source" gorm:"type:varchar(32);not null;default:''"`
	IsStream             bool   `json:"is_stream" gorm:"not null"`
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
	UseTimeSum           int64  `json:"use_time_sum" gorm:"not null;default:0"`
	FirstResponseTimeSum int64  `json:"first_response_time_sum" gorm:"not null;default:0"`
	CreatedAt            int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt            int64  `json:"updated_at" gorm:"bigint"`
}

// UsageIntradayUserState 是单行连续水位；空桶成功后也会推进，不能用 MAX(bucket_start) 替代。
type UsageIntradayUserState struct {
	Id            int    `json:"id" gorm:"primaryKey;autoIncrement:false"`
	StatDate      string `json:"stat_date" gorm:"type:varchar(10);not null;default:''"`
	AsOf          int64  `json:"as_of" gorm:"bigint;not null;default:0"`
	LastSuccessAt int64  `json:"last_success_at" gorm:"bigint;not null;default:0"`
	CreatedAt     int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt     int64  `json:"updated_at" gorm:"bigint"`
}

type usageIntradayUserKey struct {
	UserId            int
	TokenId           int
	ChannelId         int
	ModelName         string
	UpstreamModelName string
	GroupName         string
	BillingSource     string
	IsStream          bool
}

// RebuildUsageIntradayUserStatsBucket 原子替换一个闭合桶，日志读取在主库短事务之前完成。
func RebuildUsageIntradayUserStatsBucket(ctx context.Context, bucketStart time.Time, bucketEnd time.Time) (int, error) {
	if !bucketEnd.After(bucketStart) {
		return 0, errors.New("intraday bucket end must be after start")
	}
	rows, err := aggregateUsageIntradayUserBucket(ctx, bucketStart, bucketEnd)
	if err != nil {
		return 0, err
	}
	now := common.GetTimestamp()
	for i := range rows {
		rows[i].CreatedAt = now
		rows[i].UpdatedAt = now
	}

	err = DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("bucket_start = ?", bucketStart.Unix()).Delete(&UsageIntradayUserStats{}).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		return tx.CreateInBatches(rows, 500).Error
	})
	return len(rows), err
}

func aggregateUsageIntradayUserBucket(ctx context.Context, bucketStart time.Time, bucketEnd time.Time) ([]UsageIntradayUserStats, error) {
	groupColumn := logGroupCol
	if groupColumn == "" {
		if common.UsingLogDatabase(common.DatabaseTypePostgreSQL) {
			groupColumn = `"group"`
		} else {
			groupColumn = "`group`"
		}
	}
	order := "created_at asc, id asc"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order = "created_at asc, request_id asc"
	}
	dbRows, err := LOG_DB.WithContext(ctx).Model(&Log{}).
		Select([]string{
			"user_id", "username", "type", "prompt_tokens", "completion_tokens", "quota", "use_time",
			"is_stream", "channel_id", "token_id", "token_name", "model_name", "request_id", groupColumn, "other",
		}).
		Where("created_at >= ? AND created_at < ?", bucketStart.Unix(), bucketEnd.Unix()).
		Where("type IN ?", []int{LogTypeConsume, LogTypeRefund}).
		Order(order).
		Rows()
	if err != nil {
		return nil, err
	}
	defer func() { _ = dbRows.Close() }()

	statDate := bucketStart.In(time.Local).Format("2006-01-02")
	stats := make(map[usageIntradayUserKey]*UsageIntradayUserStats)
	taskRequestKeys := make(map[string]usageIntradayUserKey)
	for dbRows.Next() {
		var log Log
		if err := LOG_DB.ScanRows(dbRows, &log); err != nil {
			return nil, err
		}
		other := parseUsageLogOtherStats(log.Other)
		key := usageIntradayUserKey{
			UserId:            log.UserId,
			TokenId:           log.TokenId,
			ChannelId:         log.ChannelId,
			ModelName:         strings.TrimSpace(log.ModelName),
			UpstreamModelName: strings.TrimSpace(other.UpstreamModelName),
			GroupName:         strings.TrimSpace(log.Group),
			BillingSource:     strings.TrimSpace(other.BillingSource),
			IsStream:          log.IsStream,
		}
		row, ok := stats[key]
		if !ok {
			dimensionData, err := common.Marshal(key)
			if err != nil {
				return nil, fmt.Errorf("marshal intraday usage dimension: %w", err)
			}
			row = &UsageIntradayUserStats{
				BucketStart:       bucketStart.Unix(),
				DimensionHash:     fmt.Sprintf("%x", sha256.Sum256(dimensionData)),
				StatDate:          statDate,
				UserId:            key.UserId,
				UsernameSnapshot:  strings.TrimSpace(log.Username),
				TokenId:           key.TokenId,
				TokenNameSnapshot: strings.TrimSpace(log.TokenName),
				ChannelId:         key.ChannelId,
				ModelName:         key.ModelName,
				UpstreamModelName: key.UpstreamModelName,
				GroupName:         key.GroupName,
				BillingSource:     key.BillingSource,
				IsStream:          key.IsStream,
			}
			stats[key] = row
		}

		businessKind := billingBusinessKindFromSignals(log.ModelName, other.IsTask, len(other.TaskID) > 0)
		_, businessRequestCount := billingEventSemanticsFromSignals(
			log.Type,
			businessKind,
			len(other.PreConsumedQuota) > 0,
			len(other.ActualQuota) > 0,
		)
		if businessRequestCount > 0 && businessKind == "video_task" {
			if requestID := strings.TrimSpace(log.RequestId); requestID != "" {
				taskRequestKeys[requestID] = key
			}
		}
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
	}
	if err := dbRows.Err(); err != nil {
		return nil, err
	}
	if err := dbRows.Close(); err != nil {
		return nil, err
	}
	if err := accumulateSeedanceTaskUsageForIntradayStats(ctx, stats, taskRequestKeys, bucketStart.Unix(), bucketEnd.Unix()); err != nil {
		return nil, err
	}

	result := make([]UsageIntradayUserStats, 0, len(stats))
	for _, row := range stats {
		result = append(result, *row)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].UserId != result[j].UserId {
			return result[i].UserId < result[j].UserId
		}
		if result[i].TokenId != result[j].TokenId {
			return result[i].TokenId < result[j].TokenId
		}
		if result[i].ChannelId != result[j].ChannelId {
			return result[i].ChannelId < result[j].ChannelId
		}
		if result[i].ModelName != result[j].ModelName {
			return result[i].ModelName < result[j].ModelName
		}
		if result[i].UpstreamModelName != result[j].UpstreamModelName {
			return result[i].UpstreamModelName < result[j].UpstreamModelName
		}
		if result[i].GroupName != result[j].GroupName {
			return result[i].GroupName < result[j].GroupName
		}
		if result[i].BillingSource != result[j].BillingSource {
			return result[i].BillingSource < result[j].BillingSource
		}
		return !result[i].IsStream && result[j].IsStream
	})
	return result, nil
}

func accumulateSeedanceTaskUsageForIntradayStats(ctx context.Context, stats map[usageIntradayUserKey]*UsageIntradayUserStats, taskRequestKeys map[string]usageIntradayUserKey, startUnix, endUnix int64) error {
	tasks, err := GetSeedanceTaskUsageLogs(startUnix, endUnix)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if task == nil {
			continue
		}
		completionTokens := int64(task.CompletionTokens)
		totalTokens := int64(task.TotalTokens)
		if completionTokens <= 0 {
			completionTokens = totalTokens
		}
		if completionTokens <= 0 {
			continue
		}
		if totalTokens < completionTokens {
			totalTokens = completionTokens
		}
		key := usageIntradayUserKey{
			UserId:            task.UserID,
			TokenId:           task.TokenID,
			ChannelId:         task.ChannelID,
			ModelName:         strings.TrimSpace(task.ModelName),
			UpstreamModelName: strings.TrimSpace(task.UpstreamModelName),
			GroupName:         strings.TrimSpace(task.Group),
		}
		if requestID := strings.TrimSpace(task.RequestID); requestID != "" {
			if linkedKey, linked := taskRequestKeys[requestID]; linked {
				key = linkedKey
			}
		}
		row, ok := stats[key]
		if !ok {
			dimensionData, err := common.Marshal(key)
			if err != nil {
				return fmt.Errorf("marshal intraday Seedance usage dimension: %w", err)
			}
			row = &UsageIntradayUserStats{
				BucketStart:       startUnix,
				DimensionHash:     fmt.Sprintf("%x", sha256.Sum256(dimensionData)),
				StatDate:          time.Unix(startUnix, 0).In(time.Local).Format("2006-01-02"),
				UserId:            key.UserId,
				UsernameSnapshot:  strings.TrimSpace(task.Username),
				TokenId:           key.TokenId,
				TokenNameSnapshot: strings.TrimSpace(task.TokenName),
				ChannelId:         key.ChannelId,
				ModelName:         key.ModelName,
				UpstreamModelName: key.UpstreamModelName,
				GroupName:         key.GroupName,
				BillingSource:     key.BillingSource,
				IsStream:          key.IsStream,
			}
			stats[key] = row
		}
		row.PromptTokens += totalTokens - completionTokens
		row.CompletionTokens += completionTokens
		row.TotalTokens += totalTokens
	}
	return nil
}

// DeleteUsageIntradayUserStatsBefore 保留今日全量以及仍处于三桶修复窗口内的昨日数据。
func DeleteUsageIntradayUserStatsBefore(ctx context.Context, cutoff int64) error {
	return DB.WithContext(ctx).Where("bucket_start < ?", cutoff).Delete(&UsageIntradayUserStats{}).Error
}

// SaveUsageIntradayUserState 推进当日连续水位；同一统计日内不允许水位倒退。
func SaveUsageIntradayUserState(ctx context.Context, statDate string, asOf int64) error {
	now := common.GetTimestamp()
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var state UsageIntradayUserState
		err := lockForUpdate(tx).Where("id = ?", usageIntradayStateID).First(&state).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return tx.Create(&UsageIntradayUserState{
				Id:            usageIntradayStateID,
				StatDate:      statDate,
				AsOf:          asOf,
				LastSuccessAt: now,
				CreatedAt:     now,
				UpdatedAt:     now,
			}).Error
		}
		if state.StatDate == statDate && state.AsOf > asOf {
			asOf = state.AsOf
		}
		return tx.Model(&UsageIntradayUserState{}).Where("id = ?", usageIntradayStateID).Updates(map[string]any{
			"stat_date":       statDate,
			"as_of":           asOf,
			"last_success_at": now,
			"updated_at":      now,
		}).Error
	})
}

// GetUsageIntradayUserState 返回当日用户用量任务的连续处理水位。
func GetUsageIntradayUserState(ctx context.Context) (*UsageIntradayUserState, error) {
	var state UsageIntradayUserState
	err := DB.WithContext(ctx).Where("id = ?", usageIntradayStateID).First(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &state, err
}

func buildUsageIntradayUserStatsQuery(query UsageStatsQuery) (*gorm.DB, error) {
	dimensionSelect, groupBy := usageUserStatsSelectFields(query.GroupBy)
	tx := DB.Model(&UsageIntradayUserStats{}).Select(dimensionSelect + usageStatsAggregateSelect())
	tx, err := applyUsageUserStatsQuery(tx, query)
	if err != nil {
		return nil, err
	}
	return tx.Group(groupBy).Order(usageStatsOrderBy(query, usageUserStatsDefaultOrderBy(query.GroupBy))), nil
}

// GetUsageIntradayUserStatsPage 按查询维度返回今日用户用量分页结果。
func GetUsageIntradayUserStatsPage(ctx context.Context, query UsageStatsQuery, startIdx int, num int) ([]UsageUserStats, int64, error) {
	groupSelect, groupBy := usageUserStatsGroupFields(query.GroupBy)
	grouped := DB.WithContext(ctx).Model(&UsageIntradayUserStats{}).Select(groupSelect)
	grouped, err := applyUsageUserStatsQuery(grouped, query)
	if err != nil {
		return nil, 0, err
	}
	grouped = grouped.Group(groupBy)
	var total int64
	if err := DB.WithContext(ctx).Table("(?) as usage_intraday_user_groups", grouped).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	rows := make([]UsageUserStats, 0)
	if total == 0 {
		return rows, 0, nil
	}
	tx, err := buildUsageIntradayUserStatsQuery(query)
	if err != nil {
		return nil, total, err
	}
	if err := tx.WithContext(ctx).Offset(startIdx).Limit(num).Find(&rows).Error; err != nil {
		return nil, total, err
	}
	if err := fillUsageUserStatsRemarks(rows); err != nil {
		return nil, total, err
	}
	return rows, total, nil
}

// GetUsageIntradayUserStatsTotals 返回与分页查询相同过滤条件下的今日用量总计。
func GetUsageIntradayUserStatsTotals(ctx context.Context, query UsageStatsQuery) (*UsageStatsTotals, error) {
	tx := buildUsageStatsTotalsQuery().WithContext(ctx)
	// 只切换查询表，继续复用历史统计经过跨数据库验证的聚合投影。
	tx = tx.Table("usage_intraday_user_stats")
	var err error
	tx, err = applyUsageUserStatsQuery(tx, query)
	if err != nil {
		return nil, err
	}
	return scanUsageStatsTotals(tx)
}

// SumUsageIntradayGrossQuota 返回连续水位之前的消费额度，供日志页拼接尚未聚合的原始日志尾部。
func SumUsageIntradayGrossQuota(ctx context.Context, query UsageStatsQuery, asOf int64) (int64, error) {
	var result struct {
		GrossQuota int64 `gorm:"column:gross_quota"`
	}
	tx := DB.WithContext(ctx).Model(&UsageIntradayUserStats{}).
		Select("coalesce(sum(gross_quota), 0) as gross_quota").
		Where("bucket_start < ?", asOf)
	tx, err := applyUsageUserStatsQuery(tx, query)
	if err != nil {
		return 0, err
	}
	if err := tx.Scan(&result).Error; err != nil {
		return 0, err
	}
	return result.GrossQuota, nil
}
