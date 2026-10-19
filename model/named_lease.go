package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AcquireNamedLease 基于 system_task_locks 提供与具体 SystemTask 无关的跨节点资源租约。
func AcquireNamedLease(ctx context.Context, name string, owner string, ttl time.Duration) (bool, error) {
	if name == "" || len(name) > 64 || owner == "" || ttl <= 0 {
		return false, fmt.Errorf("invalid named lease identity")
	}
	leaseToken := namedLeaseToken(owner)
	now := common.GetTimestamp()
	lockUntil := now + int64(ttl.Seconds())
	lock := &SystemTaskLock{
		Type:        name,
		TaskID:      leaseToken,
		LockedBy:    leaseToken,
		LockedUntil: lockUntil,
		UpdatedAt:   now,
	}
	if err := DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(lock).Error; err != nil {
		return false, err
	}

	var existing SystemTaskLock
	if err := DB.WithContext(ctx).Where("type = ?", name).First(&existing).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, fmt.Errorf("named lease row is missing after create")
		}
		return false, err
	}
	if existing.LockedUntil >= now {
		if existing.TaskID == leaseToken && existing.LockedBy == leaseToken {
			return true, nil
		}
		return false, nil
	}
	result := DB.WithContext(ctx).Model(&SystemTaskLock{}).
		Where("type = ? AND locked_until < ?", name, now).
		Updates(map[string]any{
			"task_id":      leaseToken,
			"locked_by":    leaseToken,
			"locked_until": lockUntil,
			"updated_at":   now,
		})
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 1 {
		return true, nil
	}
	var count int64
	err := DB.WithContext(ctx).Model(&SystemTaskLock{}).
		Where("type = ? AND task_id = ? AND locked_by = ? AND locked_until >= ?", name, leaseToken, leaseToken, now).
		Count(&count).Error
	return count == 1, err
}

// RenewNamedLease 仅在调用方仍持有租约且租约未过期时延长有效期。
func RenewNamedLease(ctx context.Context, name string, owner string, ttl time.Duration) (bool, error) {
	if name == "" || len(name) > 64 || owner == "" || ttl <= 0 {
		return false, fmt.Errorf("invalid named lease identity")
	}
	leaseToken := namedLeaseToken(owner)
	now := common.GetTimestamp()
	result := DB.WithContext(ctx).Model(&SystemTaskLock{}).
		Where("type = ? AND task_id = ? AND locked_by = ? AND locked_until >= ?", name, leaseToken, leaseToken, now).
		Updates(map[string]any{
			"locked_until": now + int64(ttl.Seconds()),
			"updated_at":   now,
		})
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 1 {
		return true, nil
	}
	// MySQL 在同秒续约且值未变化时可能返回 RowsAffected=0，必须回查所有权。
	var count int64
	err := DB.WithContext(ctx).Model(&SystemTaskLock{}).
		Where("type = ? AND task_id = ? AND locked_by = ? AND locked_until >= ?", name, leaseToken, leaseToken, now).
		Count(&count).Error
	return count == 1, err
}

// ReleaseNamedLease 仅释放调用方持有的租约，不会删除其他 owner 已接管的租约。
func ReleaseNamedLease(ctx context.Context, name string, owner string) error {
	if name == "" || len(name) > 64 || owner == "" {
		return fmt.Errorf("invalid named lease identity")
	}
	leaseToken := namedLeaseToken(owner)
	return DB.WithContext(ctx).
		Where("type = ? AND task_id = ? AND locked_by = ?", name, leaseToken, leaseToken).
		Delete(&SystemTaskLock{}).Error
}

func namedLeaseToken(owner string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(owner)))
}

// ReserveTaskSubmission 使用已有锁表的唯一主键保留客户端幂等键，不持有跨 HTTP 事务。
// 结果未知时保留 24 小时占位，禁止客户端重发产生第二个付费任务。
func ReserveTaskSubmission(ctx context.Context, key, fingerprint, taskID string) (*SystemTaskLock, bool, error) {
	if key == "" || len(key) > 64 || len(fingerprint) != 64 || taskID == "" || len(taskID) > 128 {
		return nil, false, fmt.Errorf("invalid task submission identity")
	}
	now := common.GetTimestamp()
	reservation := &SystemTaskLock{Type: key, TaskID: fingerprint, LockedBy: taskID, LockedUntil: now + 24*60*60, UpdatedAt: now}
	result := DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(reservation)
	if result.Error != nil {
		return nil, false, result.Error
	}
	// MySQL 的 clientFoundRows 会改变冲突插入的 RowsAffected，按持有者确认是否新建。
	var existing SystemTaskLock
	if err := DB.WithContext(ctx).Where("type = ?", key).First(&existing).Error; err != nil {
		return nil, false, err
	}
	if existing.LockedBy == taskID && existing.TaskID == fingerprint {
		return &existing, true, nil
	}
	// 过期键仅由一个请求接管；旧任务仍保留随机公开 ID，不与新任务碰撞。
	result = DB.WithContext(ctx).Model(&SystemTaskLock{}).Where("type = ? AND locked_until < ?", key, now).
		Updates(map[string]any{"task_id": fingerprint, "locked_by": taskID, "locked_until": reservation.LockedUntil, "updated_at": now})
	if result.Error != nil {
		return nil, false, result.Error
	}
	if result.RowsAffected == 1 {
		return reservation, true, nil
	}
	if err := DB.WithContext(ctx).Where("type = ?", key).First(reservation).Error; err != nil {
		return nil, false, err
	}
	return reservation, false, nil
}
