package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

const (
	TaskRefundUserStatsAdjustedKey    = "task_refund_user_stats_adjusted"
	TaskRefundChannelStatsAdjustedKey = "task_refund_channel_stats_adjusted"
	taskRefundStatsRepairIDWindow     = int64(50_000)
)

type taskRefundStatsRepairLogRow struct {
	ID        int64  `gorm:"column:id"`
	UserID    int    `gorm:"column:user_id"`
	ChannelID int    `gorm:"column:channel_id"`
	Quota     int    `gorm:"column:quota"`
	Other     string `gorm:"column:other"`
}

type taskRefundStatsRepairLogMetadata struct {
	TaskID    string `json:"task_id"`
	AdminInfo struct {
		UserAdjusted    bool `json:"task_refund_user_stats_adjusted"`
		ChannelAdjusted bool `json:"task_refund_channel_stats_adjusted"`
	} `json:"admin_info"`
}

type TaskRefundUserStatsAdjustment struct {
	UserID      int   `json:"user_id" gorm:"column:user_id"`
	RefundQuota int64 `json:"refund_quota" gorm:"column:refund_quota"`
}

type TaskRefundChannelStatsAdjustment struct {
	ChannelID   int   `json:"channel_id" gorm:"column:channel_id"`
	RefundQuota int64 `json:"refund_quota" gorm:"column:refund_quota"`
}

type TaskRefundStatsRepairPlan struct {
	CutoffLogID        int64                              `json:"cutoff_log_id"`
	CandidateLogCount  int64                              `json:"candidate_log_count"`
	UserAdjustments    []TaskRefundUserStatsAdjustment    `json:"user_adjustments"`
	ChannelAdjustments []TaskRefundChannelStatsAdjustment `json:"channel_adjustments"`
}

type TaskRefundStatsRepairResult struct {
	CutoffLogID        int64 `json:"cutoff_log_id"`
	CandidateLogCount  int64 `json:"candidate_log_count"`
	AffectedUsers      int   `json:"affected_users"`
	AffectedChannels   int   `json:"affected_channels"`
	MissingUsers       int   `json:"missing_users"`
	MissingChannels    int   `json:"missing_channels"`
	UserRefundQuota    int64 `json:"user_refund_quota"`
	ChannelRefundQuota int64 `json:"channel_refund_quota"`
}

func addTaskRefundStatsAdjustment(adjustments map[int]int64, id int, quota int) error {
	if id <= 0 || quota <= 0 {
		return nil
	}
	current := adjustments[id]
	if current > math.MaxInt64-int64(quota) {
		return fmt.Errorf("task refund statistics adjustment overflow for id %d", id)
	}
	adjustments[id] = current + int64(quota)
	return nil
}

// BuildTaskRefundStatsRepairPlan 汇总修复版本上线前未回冲的异步任务退款。
// 日志库只读，实际用户和渠道更新由主库事务一次性提交。
func BuildTaskRefundStatsRepairPlan(ctx context.Context) (*TaskRefundStatsRepairPlan, error) {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return nil, errors.New("task refund statistics repair does not support ClickHouse log storage")
	}

	var bounds struct {
		MinID int64 `gorm:"column:min_id"`
		MaxID int64 `gorm:"column:max_id"`
	}
	if err := LOG_DB.WithContext(ctx).Model(&Log{}).
		Select("COALESCE(MIN(id), 0) AS min_id, COALESCE(MAX(id), 0) AS max_id").
		Scan(&bounds).Error; err != nil {
		return nil, err
	}
	plan := &TaskRefundStatsRepairPlan{CutoffLogID: bounds.MaxID}
	if bounds.MaxID == 0 {
		return plan, nil
	}

	userTotals := make(map[int]int64)
	channelTotals := make(map[int]int64)
	cursor := bounds.MinID - 1
	for cursor < bounds.MaxID {
		windowEnd := cursor + taskRefundStatsRepairIDWindow
		if windowEnd < cursor || windowEnd > bounds.MaxID {
			windowEnd = bounds.MaxID
		}

		var rows []taskRefundStatsRepairLogRow
		if err := LOG_DB.WithContext(ctx).Model(&Log{}).
			Select("id, user_id, channel_id, quota, other").
			Where("id > ? AND id <= ?", cursor, windowEnd).
			Where("type = ? AND quota > 0", LogTypeRefund).
			Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			if strings.TrimSpace(row.Other) == "" {
				continue
			}
			var metadata taskRefundStatsRepairLogMetadata
			if err := common.UnmarshalJsonStr(row.Other, &metadata); err != nil {
				return nil, fmt.Errorf("decode task refund log %d metadata: %w", row.ID, err)
			}
			if strings.TrimSpace(metadata.TaskID) == "" {
				continue
			}

			needsUserAdjustment := row.UserID > 0 && !metadata.AdminInfo.UserAdjusted
			needsChannelAdjustment := row.ChannelID > 0 && !metadata.AdminInfo.ChannelAdjusted
			if !needsUserAdjustment && !needsChannelAdjustment {
				continue
			}
			if plan.CandidateLogCount == math.MaxInt64 {
				return nil, errors.New("task refund statistics candidate count overflow")
			}
			plan.CandidateLogCount++
			if needsUserAdjustment {
				if err := addTaskRefundStatsAdjustment(userTotals, row.UserID, row.Quota); err != nil {
					return nil, err
				}
			}
			if needsChannelAdjustment {
				if err := addTaskRefundStatsAdjustment(channelTotals, row.ChannelID, row.Quota); err != nil {
					return nil, err
				}
			}
		}
		cursor = windowEnd
	}

	for userID, refundQuota := range userTotals {
		plan.UserAdjustments = append(plan.UserAdjustments, TaskRefundUserStatsAdjustment{
			UserID: userID, RefundQuota: refundQuota,
		})
	}
	for channelID, refundQuota := range channelTotals {
		plan.ChannelAdjustments = append(plan.ChannelAdjustments, TaskRefundChannelStatsAdjustment{
			ChannelID: channelID, RefundQuota: refundQuota,
		})
	}
	sort.Slice(plan.UserAdjustments, func(i, j int) bool {
		return plan.UserAdjustments[i].UserID < plan.UserAdjustments[j].UserID
	})
	sort.Slice(plan.ChannelAdjustments, func(i, j int) bool {
		return plan.ChannelAdjustments[i].ChannelID < plan.ChannelAdjustments[j].ChannelID
	})
	return plan, nil
}

// CompleteTaskRefundStatsRepair 在一个主库事务内完成统计校准和系统任务终态更新。
// 任务终态与额度更新原子提交，进程中断后不会因任务重跑而重复回冲。
func CompleteTaskRefundStatsRepair(taskID string, runnerID string, plan *TaskRefundStatsRepairPlan) (*TaskRefundStatsRepairResult, error) {
	if plan == nil {
		return nil, errors.New("task refund statistics repair plan is required")
	}

	userAdjustments := append([]TaskRefundUserStatsAdjustment(nil), plan.UserAdjustments...)
	channelAdjustments := append([]TaskRefundChannelStatsAdjustment(nil), plan.ChannelAdjustments...)
	sort.Slice(userAdjustments, func(i, j int) bool { return userAdjustments[i].UserID < userAdjustments[j].UserID })
	sort.Slice(channelAdjustments, func(i, j int) bool { return channelAdjustments[i].ChannelID < channelAdjustments[j].ChannelID })

	result := &TaskRefundStatsRepairResult{
		CutoffLogID:       plan.CutoffLogID,
		CandidateLogCount: plan.CandidateLogCount,
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		now := common.GetTimestamp()
		var task SystemTask
		if err := lockForUpdate(tx).
			Where("task_id = ? AND type = ? AND status = ? AND locked_by = ?", taskID, SystemTaskTypeTaskRefundStatsRepairV1, SystemTaskStatusRunning, runnerID).
			First(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSystemTaskLockLost
			}
			return err
		}
		var lease SystemTaskLock
		if err := lockForUpdate(tx).
			Where("type = ? AND task_id = ? AND locked_by = ? AND locked_until >= ?", task.Type, taskID, runnerID, now).
			First(&lease).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSystemTaskLockLost
			}
			return err
		}

		for _, adjustment := range userAdjustments {
			if adjustment.UserID <= 0 || adjustment.RefundQuota <= 0 {
				continue
			}
			var current struct {
				ID        int   `gorm:"column:id"`
				UsedQuota int64 `gorm:"column:used_quota"`
			}
			err := lockForUpdate(tx.Unscoped().Model(&User{})).
				Select("id, used_quota").
				Where("id = ?", adjustment.UserID).
				Take(&current).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				result.MissingUsers++
				continue
			}
			if err != nil {
				return err
			}
			if current.UsedQuota < adjustment.RefundQuota {
				return fmt.Errorf("user %d used quota %d is lower than refund adjustment %d", adjustment.UserID, current.UsedQuota, adjustment.RefundQuota)
			}
			update := tx.Unscoped().Model(&User{}).Where("id = ?", adjustment.UserID).
				UpdateColumn("used_quota", gorm.Expr("used_quota - ?", adjustment.RefundQuota))
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected != 1 {
				return fmt.Errorf("user %d refund statistics adjustment was not applied", adjustment.UserID)
			}
			result.AffectedUsers++
			result.UserRefundQuota += adjustment.RefundQuota
		}

		for _, adjustment := range channelAdjustments {
			if adjustment.ChannelID <= 0 || adjustment.RefundQuota <= 0 {
				continue
			}
			var current struct {
				ID        int   `gorm:"column:id"`
				UsedQuota int64 `gorm:"column:used_quota"`
			}
			err := lockForUpdate(tx.Model(&Channel{})).
				Select("id, used_quota").
				Where("id = ?", adjustment.ChannelID).
				Take(&current).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				result.MissingChannels++
				continue
			}
			if err != nil {
				return err
			}
			if current.UsedQuota < adjustment.RefundQuota {
				return fmt.Errorf("channel %d used quota %d is lower than refund adjustment %d", adjustment.ChannelID, current.UsedQuota, adjustment.RefundQuota)
			}
			update := tx.Model(&Channel{}).Where("id = ?", adjustment.ChannelID).
				UpdateColumn("used_quota", gorm.Expr("used_quota - ?", adjustment.RefundQuota))
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected != 1 {
				return fmt.Errorf("channel %d refund statistics adjustment was not applied", adjustment.ChannelID)
			}
			result.AffectedChannels++
			result.ChannelRefundQuota += adjustment.RefundQuota
		}

		resultText, err := marshalSystemTaskJSON(result)
		if err != nil {
			return err
		}
		finish := tx.Model(&SystemTask{}).
			Where("task_id = ? AND status = ? AND locked_by = ?", taskID, SystemTaskStatusRunning, runnerID).
			Updates(map[string]any{
				"status":     SystemTaskStatusSucceeded,
				"active_key": nil,
				"result":     resultText,
				"error":      "",
				"updated_at": now,
			})
		if finish.Error != nil {
			return finish.Error
		}
		if finish.RowsAffected != 1 {
			return ErrSystemTaskLockLost
		}
		return tx.Where("type = ? AND task_id = ? AND locked_by = ?", task.Type, taskID, runnerID).
			Delete(&SystemTaskLock{}).Error
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
