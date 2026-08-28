package model

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

const (
	// TaskCallbackMaxAttempts 限制单个状态的回调投递次数，避免客户端异常时持续放大请求。
	TaskCallbackMaxAttempts = 3
	// TaskCallbackAttemptLeaseSeconds 应大于单次 HTTP 超时时间，避免租约在请求收尾前过期。
	TaskCallbackAttemptLeaseSeconds int64 = 10
)

type TaskCallbackAttempt struct {
	CallbackURL string
	Status      string
	Attempt     int
}

// StartTaskCallbackAttempt 为一个新的任务状态启动回调投递，或继续该状态尚未完成的投递。
// 状态切换会废弃旧状态的未完成尝试；旧请求回来时由 CompleteTaskCallbackAttempt 的条件更新丢弃。
func StartTaskCallbackAttempt(taskID int64, status string, now int64) (*TaskCallbackAttempt, bool, error) {
	return claimTaskCallbackAttempt(taskID, status, now, true)
}

// RetryTaskCallbackAttempt 仅重试当前仍处于 pending 的同一状态，不会重新打开已切换的旧状态。
func RetryTaskCallbackAttempt(taskID int64, status string, now int64) (*TaskCallbackAttempt, bool, error) {
	return claimTaskCallbackAttempt(taskID, status, now, false)
}

func claimTaskCallbackAttempt(taskID int64, status string, now int64, allowStatusSwitch bool) (*TaskCallbackAttempt, bool, error) {
	status = strings.TrimSpace(status)
	if taskID <= 0 || status == "" {
		return nil, false, errors.New("invalid task callback attempt")
	}
	if now <= 0 {
		now = time.Now().Unix()
	}

	var attempt *TaskCallbackAttempt
	err := DB.Transaction(func(tx *gorm.DB) error {
		var task Task
		if err := lockForUpdate(tx).Where("id = ?", taskID).First(&task).Error; err != nil {
			return err
		}
		if strings.TrimSpace(task.CallbackURL) == "" || task.CallbackLastStatus == status {
			return nil
		}
		if task.CallbackPendingStatus != status {
			if !allowStatusSwitch {
				return nil
			}
			task.CallbackPendingStatus = status
			task.CallbackAttempts = 0
			task.CallbackNextAttemptAt = 0
		}
		if task.CallbackAttempts >= TaskCallbackMaxAttempts || task.CallbackNextAttemptAt > now {
			return nil
		}

		task.CallbackAttempts++
		task.CallbackNextAttemptAt = now + TaskCallbackAttemptLeaseSeconds
		if err := tx.Model(&Task{}).Where("id = ?", taskID).Updates(map[string]any{
			"callback_pending_status":  task.CallbackPendingStatus,
			"callback_attempts":        task.CallbackAttempts,
			"callback_next_attempt_at": task.CallbackNextAttemptAt,
		}).Error; err != nil {
			return err
		}
		attempt = &TaskCallbackAttempt{
			CallbackURL: strings.TrimSpace(task.CallbackURL),
			Status:      status,
			Attempt:     task.CallbackAttempts,
		}
		return nil
	})
	return attempt, attempt != nil, err
}

// CompleteTaskCallbackAttempt 只完成仍属于本次状态和尝试编号的投递，避免旧请求覆盖新状态。
func CompleteTaskCallbackAttempt(taskID int64, status string, attempt int, delivered bool) error {
	status = strings.TrimSpace(status)
	if taskID <= 0 || status == "" || attempt <= 0 {
		return errors.New("invalid task callback completion")
	}
	updates := map[string]any{}
	if delivered {
		updates["callback_last_status"] = status
		updates["callback_pending_status"] = ""
		updates["callback_attempts"] = 0
		updates["callback_next_attempt_at"] = 0
	} else {
		updates["callback_next_attempt_at"] = 0
	}
	return DB.Model(&Task{}).
		Where("id = ? AND callback_pending_status = ? AND callback_attempts = ?", taskID, status, attempt).
		Updates(updates).Error
}

// GetPendingTaskCallbacks 返回进程中断后仍需继续投递的任务状态。
// 只返回租约已到期且未超过重试上限的记录，避免多个节点重复发送同一状态。
func GetPendingTaskCallbacks(now int64, limit int) []*Task {
	if now <= 0 {
		now = time.Now().Unix()
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	var tasks []*Task
	err := DB.Where("callback_url <> ?", "").
		Where("callback_pending_status <> ?", "").
		Where("callback_attempts < ?", TaskCallbackMaxAttempts).
		Where("callback_next_attempt_at <= ?", now).
		Order("id ASC").Limit(limit).Find(&tasks).Error
	if err != nil {
		return nil
	}
	return tasks
}

// HasPendingTaskCallbacks 判断是否存在已到重试时间的回调任务，供调度器快速启用轮询。
func HasPendingTaskCallbacks(now int64) bool {
	if now <= 0 {
		now = time.Now().Unix()
	}
	var id int64
	err := DB.Model(&Task{}).
		Where("callback_url <> ?", "").
		Where("callback_pending_status <> ?", "").
		Where("callback_attempts < ?", TaskCallbackMaxAttempts).
		Where("callback_next_attempt_at <= ?", now).
		Limit(1).Pluck("id", &id).Error
	return err == nil && id != 0
}
