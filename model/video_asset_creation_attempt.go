package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	VideoAssetCreationOperationCreate   = "create"
	VideoAssetCreationOperationTransfer = "transfer"
	VideoAssetCreationOperationRepair   = "repair"

	VideoAssetCreationStatusCreating = "creating"
	VideoAssetCreationStatusPending  = "pending"
	VideoAssetCreationStatusActive   = "active"
	VideoAssetCreationStatusFailed   = "failed"
	VideoAssetCreationStatusUnknown  = "unknown"
	VideoAssetCreationStatusTimeout  = "timeout"
)

// VideoAssetCreationAttempt 记录一次逻辑素材创建尝试的完整生命周期。
// 一次跨渠道重传或主素材换绑只保留一条历史记录，后续请求继续查询同一候选时不会重复创建记录。
type VideoAssetCreationAttempt struct {
	ID                 int    `json:"-" gorm:"primaryKey"`
	PublicAssetID      string `json:"public_asset_id" gorm:"type:varchar(64);not null;index"`
	SourceVideoAssetID int    `json:"source_video_asset_id" gorm:"not null;default:0;index"`
	BindingID          int    `json:"binding_id" gorm:"not null;default:0;index"`
	TargetTokenID      int    `json:"target_token_id" gorm:"not null;default:0;index"`
	MaterialLibraryID  int    `json:"material_library_id" gorm:"not null;default:0;index"`
	ChannelID          int    `json:"channel_id" gorm:"not null;index"`
	Provider           string `json:"provider" gorm:"type:varchar(64);not null;index"`
	Operation          string `json:"operation" gorm:"type:varchar(16);not null;index"`
	RequestID          string `json:"request_id" gorm:"type:varchar(128);index"`
	UpstreamRecordID   string `json:"upstream_record_id" gorm:"type:varchar(128);index"`
	UpstreamAssetID    string `json:"upstream_asset_id" gorm:"type:varchar(128);index"`
	Status             string `json:"status" gorm:"type:varchar(16);not null;index"`
	CreateStartedAt    int64  `json:"create_started_at" gorm:"bigint;not null;default:0;index"`
	FirstActiveAt      int64  `json:"first_active_at" gorm:"bigint;not null;default:0;index"`
	FinishedAt         int64  `json:"finished_at" gorm:"bigint;not null;default:0;index"`
	ErrorCode          string `json:"error_code" gorm:"type:varchar(128);not null;default:''"`
	Error              string `json:"error" gorm:"type:text"`
	CreatedAt          int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt          int64  `json:"updated_at" gorm:"bigint"`
}

var errVideoAssetCreationConflict = errors.New("video asset creation attempt conflict")

// StartVideoAssetCreationAttempt 将创建阶段标记、当前记录关联和历史占位放在同一事务。
// 调用方仅在返回 true 后发送上游请求，防止租约丢失后产生游离历史或重复创建。
// ID 非零仅用于适配器已确认拒绝后的安全重试，旧记录先结为失败，再关联新记录。
func StartVideoAssetCreationAttempt(attempt *VideoAssetCreationAttempt, owner string, bindingVersion int64) (bool, error) {
	if attempt == nil || NormalizeVideoAssetID(attempt.PublicAssetID) == "" ||
		attempt.TargetTokenID <= 0 || attempt.ChannelID <= 0 || strings.TrimSpace(attempt.Provider) == "" {
		return false, gorm.ErrInvalidData
	}
	now := common.GetTimestamp()
	var started bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		var query *gorm.DB
		updates := map[string]any{"updated_at": now}
		switch attempt.Operation {
		case VideoAssetCreationOperationCreate:
			if attempt.SourceVideoAssetID <= 0 {
				return gorm.ErrInvalidData
			}
			query = tx.Model(&VideoAsset{}).Where("id = ? and token_id = ? and channel_id = ? and provider = ? and status = ? and creation_attempt_id = ? and deleted_at = ?",
				attempt.SourceVideoAssetID, attempt.TargetTokenID, attempt.ChannelID, attempt.Provider, "pending", attempt.ID, 0)
		case VideoAssetCreationOperationTransfer:
			if attempt.BindingID <= 0 || strings.TrimSpace(owner) == "" {
				return gorm.ErrInvalidData
			}
			query = tx.Model(&VideoAssetBinding{}).Where("id = ? and target_token_id = ? and target_channel_id = ? and provider = ? and status = ? and binding_lease_owner = ? and binding_lease_until > ? and upstream_asset_id = ?",
				attempt.BindingID, attempt.TargetTokenID, attempt.ChannelID, attempt.Provider, VideoAssetBindingStatusCreating, strings.TrimSpace(owner), now, "")
			if attempt.ID == 0 {
				query = query.Where("create_started_at = ?", 0)
			} else {
				query = query.Where("creation_attempt_id = ?", attempt.ID)
			}
			updates["create_started_at"] = now
		case VideoAssetCreationOperationRepair:
			if attempt.SourceVideoAssetID <= 0 || strings.TrimSpace(owner) == "" || bindingVersion < 0 {
				return gorm.ErrInvalidData
			}
			query = tx.Model(&VideoAsset{}).Where("id = ? and token_id = ? and status = ? and repair_lease_owner = ? and repair_lease_until > ? and binding_version = ? and repair_target_channel_id = ? and repair_target_provider = ? and repair_upstream_asset_id = ? and repair_upstream_record_id = ? and deleted_at = ?",
				attempt.SourceVideoAssetID, attempt.TargetTokenID, VideoAssetStatusRepairing, strings.TrimSpace(owner), now, bindingVersion, attempt.ChannelID, attempt.Provider, "", "", 0)
			if attempt.ID == 0 {
				query = query.Where("repair_create_started_at = ?", 0)
			} else {
				query = query.Where("creation_attempt_id = ?", attempt.ID)
			}
			updates["repair_create_started_at"] = now
		default:
			return gorm.ErrInvalidData
		}
		candidate := *attempt
		candidate.ID = 0
		candidate.PublicAssetID = NormalizeVideoAssetID(candidate.PublicAssetID)
		candidate.Status = VideoAssetCreationStatusCreating
		candidate.FirstActiveAt, candidate.FinishedAt = 0, 0
		candidate.UpstreamRecordID, candidate.UpstreamAssetID = "", ""
		candidate.ErrorCode, candidate.Error = "", ""
		candidate.CreateStartedAt, candidate.CreatedAt, candidate.UpdatedAt = now, now, now
		if err := tx.Create(&candidate).Error; err != nil {
			return err
		}
		// CAS 同时写入新记录 ID，避免 MySQL 把同秒 updated_at 更新视为零行变更。
		updates["creation_attempt_id"] = candidate.ID
		result := query.Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return errVideoAssetCreationConflict
		}
		if attempt.Operation == VideoAssetCreationOperationCreate {
			// 首次创建占位可能先被并发查询登记；同步创建记录关联，保证稍晚返回的 ID 能补齐同一占位。
			// 不更新已有候选、重传租约或终态；锁顺序仍为主素材、渠道绑定。
			if err := tx.Model(&VideoAssetBinding{}).Where("source_asset_id = ? and target_token_id = ? and material_library_id = ? and target_channel_id = ? and provider = ? and is_primary = ? and status = ? and upstream_asset_id = ? and creation_attempt_id = ? and binding_lease_until <= ?",
				candidate.PublicAssetID, attempt.TargetTokenID, attempt.MaterialLibraryID, attempt.ChannelID, attempt.Provider,
				true, VideoAssetBindingStatusPending, "", attempt.ID, now).
				Update("creation_attempt_id", candidate.ID).Error; err != nil {
				return err
			}
		}
		if attempt.ID > 0 {
			previous := tx.Model(&VideoAssetCreationAttempt{}).
				Where("id = ? and status IN ?", attempt.ID, []string{VideoAssetCreationStatusCreating, VideoAssetCreationStatusPending}).
				Updates(map[string]any{
					"status": VideoAssetCreationStatusFailed, "error_code": attempt.ErrorCode, "error": attempt.Error,
					"finished_at": now, "updated_at": now,
				})
			if previous.Error != nil {
				return previous.Error
			}
			if previous.RowsAffected != 1 {
				return errVideoAssetCreationConflict
			}
		}
		*attempt = candidate
		started = true
		return nil
	})
	if errors.Is(err, errVideoAssetCreationConflict) {
		return false, nil
	}
	return started && err == nil, err
}

// updateVideoAssetCreationState 将原状态机的 CAS 与对应历史更新放在同一事务。
// 历史只接受 creating/pending 的推进；Active、失败、未知及超时记录不会被陈旧查询覆盖。
func updateVideoAssetCreationState(query, attemptIDs *gorm.DB, updates map[string]any, status, upstreamRecordID, upstreamAssetID, errorCode, message string) *gorm.DB {
	result := &gorm.DB{}
	err := query.Transaction(func(tx *gorm.DB) error {
		result = tx.Updates(updates)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		now := common.GetTimestamp()
		state := map[string]any{"status": status, "updated_at": now}
		if upstreamRecordID != "" {
			state["upstream_record_id"] = strings.TrimSpace(upstreamRecordID)
		}
		if upstreamAssetID != "" {
			state["upstream_asset_id"] = NormalizeVideoAssetID(upstreamAssetID)
		}
		switch status {
		case VideoAssetCreationStatusActive:
			state["first_active_at"] = gorm.Expr("CASE WHEN first_active_at = 0 THEN ? ELSE first_active_at END", now)
			state["finished_at"] = now
		case VideoAssetCreationStatusFailed, VideoAssetCreationStatusUnknown, VideoAssetCreationStatusTimeout:
			state["finished_at"] = now
			state["error_code"] = strings.TrimSpace(errorCode)
			state["error"] = strings.TrimSpace(message)
		}
		// 存量素材没有创建记录，保持时间未知，不根据旧快照伪造激活历史。
		var attemptID int
		if err := tx.Session(&gorm.Session{NewDB: true}).Table("(?) AS creation_source", attemptIDs).
			Pluck("creation_attempt_id", &attemptID).Error; err != nil {
			return err
		}
		if attemptID <= 0 {
			return nil
		}
		return tx.Session(&gorm.Session{NewDB: true}).Model(&VideoAssetCreationAttempt{}).
			Where("id = ? and status IN ?", attemptID, []string{VideoAssetCreationStatusCreating, VideoAssetCreationStatusPending}).
			Updates(state).Error
	})
	if err != nil {
		result.Error, result.RowsAffected = err, 0
	}
	return result
}
