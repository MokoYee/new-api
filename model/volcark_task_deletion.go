package model

import (
	"errors"

	"gorm.io/gorm/clause"
)

// VolcArkTaskDeletion 仅记录严格 Ark 协议中的任务软删除状态。
// 真实任务状态仍保存在 tasks 表中，后台轮询、计费和管理页面不得读取此表。
type VolcArkTaskDeletion struct {
	ID           int64 `gorm:"primaryKey"`
	TaskRecordID int64 `gorm:"not null;uniqueIndex:idx_volc_ark_task_deletion_task;index:idx_volc_ark_task_deletion_token_task,priority:2"`
	TokenID      int   `gorm:"not null;index:idx_volc_ark_task_deletion_token_task,priority:1"`
	DeletedAt    int64 `gorm:"bigint;not null"`
}

// IsVolcArkTaskDeleted 判断任务是否已从严格 Ark 协议中软删除。
func IsVolcArkTaskDeleted(tokenID int, taskRecordID int64) (bool, error) {
	if tokenID <= 0 || taskRecordID <= 0 {
		return false, nil
	}
	var deletion VolcArkTaskDeletion
	result := DB.Select("id").
		Where("token_id = ? and task_record_id = ?", tokenID, taskRecordID).
		Limit(1).
		Find(&deletion)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// MarkVolcArkTaskDeleted 通过任务唯一索引保证并发 DELETE 幂等。
func MarkVolcArkTaskDeleted(tokenID int, taskRecordID int64, deletedAt int64) error {
	if tokenID <= 0 || taskRecordID <= 0 || deletedAt <= 0 {
		return errors.New("invalid volc ark task deletion marker")
	}
	deletion := VolcArkTaskDeletion{
		TaskRecordID: taskRecordID,
		TokenID:      tokenID,
		DeletedAt:    deletedAt,
	}
	return DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "task_record_id"}},
		DoNothing: true,
	}).Create(&deletion).Error
}
