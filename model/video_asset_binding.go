package model

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	VideoAssetBindingStatusCreating = "creating"
	VideoAssetBindingStatusPending  = "pending"
	VideoAssetBindingStatusActive   = "active"
	VideoAssetBindingStatusFailed   = "failed"
	VideoAssetBindingStatusUnknown  = "unknown"
	VideoAssetBindingStatusStale    = "stale"
	VideoAssetBindingStatusDeleting = "deleting"
)

var (
	ErrVideoAssetBindingInvalid  = errors.New("invalid video asset binding")
	ErrVideoAssetBindingConflict = errors.New("video asset binding conflict")
)

// VideoAssetBinding 保存同一平台素材在目标 Token 和渠道级素材库中的内部上游绑定。
// 它是跨 Token 或跨渠道任务重传的缓存，不属于客户可见素材，也不改变源素材所有权。
type VideoAssetBinding struct {
	ID                int    `json:"-" gorm:"primaryKey"`
	SourceAssetID     string `json:"-" gorm:"type:varchar(64);not null;uniqueIndex:idx_video_asset_bindings_scope,priority:1;index"`
	TargetTokenID     int    `json:"-" gorm:"not null;uniqueIndex:idx_video_asset_bindings_scope,priority:2;index"`
	LibraryKey        string `json:"-" gorm:"type:varchar(128);not null;uniqueIndex:idx_video_asset_bindings_scope,priority:3;index"`
	MaterialLibraryID int    `json:"-" gorm:"not null;default:0;index"`
	TargetChannelID   int    `json:"-" gorm:"not null;index"`
	Provider          string `json:"-" gorm:"type:varchar(64);not null;index"`
	IsPrimary         bool   `json:"-" gorm:"not null;default:false;index"`
	UpstreamRecordID  string `json:"-" gorm:"type:varchar(128);index"`
	UpstreamAssetID   string `json:"-" gorm:"type:varchar(128);index"`
	UpstreamAssetURL  string `json:"-" gorm:"type:text"`
	Status            string `json:"-" gorm:"type:varchar(16);not null;index"`
	ErrorCode         string `json:"-" gorm:"type:varchar(128)"`
	Error             string `json:"-" gorm:"type:text"`
	RawResponse       string `json:"-" gorm:"type:text"`
	BindingLeaseOwner string `json:"-" gorm:"type:varchar(128)"`
	BindingLeaseUntil int64  `json:"-" gorm:"bigint;not null;default:0;index"`
	CreateStartedAt   int64  `json:"-" gorm:"bigint;not null;default:0"`
	CreationAttemptID int    `json:"-" gorm:"not null;default:0;index"`
	BindingVersion    int64  `json:"-" gorm:"bigint;not null;default:0"`
	LastUsedAt        int64  `json:"-" gorm:"bigint;not null;default:0;index"`
	LastVerifiedAt    int64  `json:"-" gorm:"bigint;not null;default:0;index"`
	NextPollAt        int64  `json:"-" gorm:"bigint;not null;default:0;index"`
	CreatedAt         int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt         int64  `json:"updated_at" gorm:"bigint"`
}

// GetVideoAssetBinding 按源平台素材、目标 Token 和物理素材库读取缓存绑定。
func GetVideoAssetBinding(sourceAssetID string, targetTokenID int, libraryKey string) (*VideoAssetBinding, bool, error) {
	sourceAssetID = NormalizeVideoAssetID(sourceAssetID)
	libraryKey = strings.TrimSpace(libraryKey)
	if sourceAssetID == "" || targetTokenID <= 0 || libraryKey == "" {
		return nil, false, nil
	}
	var binding VideoAssetBinding
	result := DB.Where("source_asset_id = ? and target_token_id = ? and library_key = ?", sourceAssetID, targetTokenID, libraryKey).
		Limit(1).Find(&binding)
	if result.Error != nil {
		return nil, false, result.Error
	}
	return &binding, result.RowsAffected == 1, nil
}

// ListPendingVideoAssetBindings 读取该 Token 已开始但未确认的候选，供详情查询续查，避免切路由重复上传。
func ListPendingVideoAssetBindings(sourceAssetID string, targetTokenID int) ([]*VideoAssetBinding, error) {
	var bindings []*VideoAssetBinding
	err := DB.Where("source_asset_id = ? and target_token_id = ? and status IN ? and create_started_at > ?",
		NormalizeVideoAssetID(sourceAssetID), targetTokenID, []string{VideoAssetBindingStatusCreating, VideoAssetBindingStatusPending, VideoAssetBindingStatusUnknown}, 0).
		Order("create_started_at DESC, id DESC").Find(&bindings).Error
	return bindings, err
}

// ListVideoAssetRecoveryBindings 读取源 Token 的历史有效绑定，按最近确认和使用时间降序选取恢复来源。
// 原始渠道也属于历史绑定来源。video_assets 上的渠道字段只作为兼容快照，不能排除最近一次成功验证的绑定。
// 旧快照可能没有回填验证时间，排序时使用 updated_at 保持历史记录可恢复。
func ListVideoAssetRecoveryBindings(ctx context.Context, source *VideoAsset, targetChannelID int) ([]VideoAssetBinding, error) {
	var bindings []VideoAssetBinding
	err := DB.WithContext(ctx).Model(&VideoAssetBinding{}).
		Select("id", "target_channel_id", "provider", "library_key", "material_library_id", "upstream_record_id", "upstream_asset_id", "upstream_asset_url", "binding_version", "last_verified_at", "last_used_at").
		Where("source_asset_id = ? and target_token_id = ? and status = ? and upstream_asset_id <> ''",
			NormalizeVideoAssetID(source.PublicAssetID), source.TokenID, VideoAssetBindingStatusActive).
		Order("CASE WHEN last_verified_at > 0 THEN last_verified_at ELSE updated_at END DESC, CASE WHEN last_used_at > 0 THEN last_used_at ELSE updated_at END DESC, id DESC").Find(&bindings).Error
	return bindings, err
}

// MigrateVideoAssetBindingLibrary 只升级同一渠道的旧库标识，不改变候选、租约、状态或创建时间。
// 调用方必须先确认旧标识与当前凭证兼容；版本 CAS 防止覆盖并发确认或迁移。
func MigrateVideoAssetBindingLibrary(binding *VideoAssetBinding, libraryID int, libraryKey string) error {
	if binding == nil || binding.ID <= 0 || libraryID <= 0 || strings.TrimSpace(libraryKey) == "" {
		return ErrVideoAssetBindingInvalid
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		// 与正常换绑保持先主记录、后渠道绑定的锁顺序。
		var source VideoAsset
		if err := lockForUpdate(tx).Where("public_asset_id = ? and token_id = ? and deleted_at = ?", binding.SourceAssetID, binding.TargetTokenID, 0).
			Limit(1).Find(&source).Error; err != nil {
			return err
		}
		result := tx.Model(&VideoAssetBinding{}).Where("id = ? and library_key = ? and binding_version = ?", binding.ID, binding.LibraryKey, binding.BindingVersion).
			Updates(map[string]any{"material_library_id": libraryID, "library_key": libraryKey, "binding_version": gorm.Expr("binding_version + ?", 1)})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrVideoAssetBindingConflict
		}
		if source.ID > 0 && source.ChannelID == binding.TargetChannelID && source.MaterialLibraryKey == binding.LibraryKey {
			// 同库标识升级不改变素材实体或状态，也不伪造新创建；避免下一次请求补回旧键快照。
			return tx.Model(&VideoAsset{}).Where("id = ?", source.ID).
				Updates(map[string]any{"material_library_id": libraryID, "material_library_key": libraryKey}).Error
		}
		return nil
	})
}

// EnsureVideoAssetPrimarySnapshot 补建主素材快照，或补齐同一次首次创建稍晚返回的上游 ID。
// 已有有效候选及重传状态不能被主记录覆盖。
// 主记录与快照按固定顺序加锁，兼容查询、任务重传和换绑并发。
func EnsureVideoAssetPrimarySnapshot(asset *VideoAsset) (*VideoAssetBinding, error) {
	if asset == nil || asset.ID <= 0 || asset.MaterialLibraryID <= 0 || asset.MaterialLibraryKey == "" {
		return nil, ErrVideoAssetBindingInvalid
	}
	existing, found, err := GetVideoAssetBinding(asset.PublicAssetID, asset.TokenID, asset.MaterialLibraryKey)
	if err != nil || found && !(existing.IsPrimary && existing.Status == VideoAssetBindingStatusPending &&
		!IsVideoAssetBindingCandidate(existing) && NormalizeVideoAssetID(asset.UpstreamAssetID) != "") {
		return existing, err
	}
	var binding VideoAssetBinding
	err = DB.Transaction(func(tx *gorm.DB) error {
		var current VideoAsset
		if err := lockForUpdate(tx).Where("id = ? and token_id = ? and binding_version = ? and deleted_at = ?",
			asset.ID, asset.TokenID, asset.BindingVersion, 0).First(&current).Error; err != nil {
			return err
		}
		if current.MaterialLibraryKey != asset.MaterialLibraryKey || current.MaterialLibraryID != asset.MaterialLibraryID {
			return ErrVideoAssetBindingConflict
		}
		status := current.Status
		if status == VideoAssetStatusCompleted {
			status = VideoAssetBindingStatusActive
		}
		if status != VideoAssetBindingStatusActive && status != VideoAssetBindingStatusPending && status != VideoAssetBindingStatusFailed && status != VideoAssetBindingStatusStale {
			return ErrVideoAssetBindingConflict
		}
		candidate := VideoAssetBinding{
			SourceAssetID: current.PublicAssetID, TargetTokenID: current.TokenID, LibraryKey: current.MaterialLibraryKey,
			MaterialLibraryID: current.MaterialLibraryID, TargetChannelID: current.ChannelID, Provider: current.Provider,
			IsPrimary: true, UpstreamRecordID: current.UpstreamRecordID, UpstreamAssetID: current.UpstreamAssetID,
			UpstreamAssetURL: current.UpstreamAssetURL, Status: status, ErrorCode: current.ErrorCode, Error: current.Error,
			RawResponse: current.RawResponse, CreationAttemptID: current.CreationAttemptID,
			CreatedAt: current.CreatedAt, UpdatedAt: current.UpdatedAt,
		}
		if status == VideoAssetBindingStatusPending {
			candidate.CreateStartedAt = current.CreatedAt
		}
		if status == VideoAssetBindingStatusStale {
			// 旧主记录保留的 ID 用于审计；明确失效的 ID 不能成为新绑定的待确认候选。
			candidate.UpstreamRecordID, candidate.UpstreamAssetID, candidate.UpstreamAssetURL = "", "", ""
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&candidate).Error; err != nil {
			return err
		}
		if err := tx.Where("source_asset_id = ? and target_token_id = ? and library_key = ?",
			current.PublicAssetID, current.TokenID, current.MaterialLibraryKey).First(&binding).Error; err != nil {
			return err
		}
		// WARNING: GetAsset/视频任务可能先登记无 ID 的首次创建占位，随后原创建请求才保存响应。
		// 只补齐同一次创建的空占位；版本、租约及创建记录必须匹配，禁止覆盖重传或超时终态。
		if binding.IsPrimary && binding.Status == VideoAssetBindingStatusPending && !IsVideoAssetBindingCandidate(&binding) &&
			NormalizeVideoAssetID(current.UpstreamAssetID) != "" &&
			(status == VideoAssetBindingStatusPending || status == VideoAssetBindingStatusActive) {
			updates := map[string]any{
				"upstream_record_id": current.UpstreamRecordID, "upstream_asset_id": current.UpstreamAssetID,
				"upstream_asset_url": current.UpstreamAssetURL, "raw_response": current.RawResponse,
				"status": status, "error_code": current.ErrorCode, "error": current.Error,
				"binding_version": gorm.Expr("binding_version + ?", 1), "updated_at": current.UpdatedAt,
			}
			if status == VideoAssetBindingStatusActive {
				updates["create_started_at"] = 0
			}
			result := tx.Model(&VideoAssetBinding{}).Where("id = ? and is_primary = ? and target_channel_id = ? and provider = ? and status = ? and upstream_asset_id = ? and binding_version = ? and creation_attempt_id = ? and binding_lease_until <= ?",
				binding.ID, true, current.ChannelID, current.Provider, VideoAssetBindingStatusPending, "", binding.BindingVersion, current.CreationAttemptID, common.GetTimestamp()).Updates(updates)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 1 {
				if err := tx.Where("id = ?", binding.ID).First(&binding).Error; err != nil {
					return err
				}
			}
		}
		if binding.CreationAttemptID > 0 && binding.CreationAttemptID == current.CreationAttemptID {
			return tx.Model(&VideoAssetCreationAttempt{}).Where("id = ?", binding.CreationAttemptID).
				Updates(map[string]any{"binding_id": binding.ID, "material_library_id": binding.MaterialLibraryID}).Error
		}
		return nil
	})
	return &binding, err
}

// SyncVideoAssetPrimaryBinding 同步当前库状态；只有目标激活后才切换主绑定，保留其它库的快照。
// WARNING: 跨 Token 的任务缓存不能改变源素材；旧请求不能覆盖并发完成的新主绑定。
func SyncVideoAssetPrimaryBinding(source *VideoAsset, binding *VideoAssetBinding) (bool, error) {
	if source == nil || binding == nil || source.TokenID != binding.TargetTokenID || source.PublicAssetID != binding.SourceAssetID {
		return false, ErrVideoAssetBindingInvalid
	}
	if binding.Status != VideoAssetBindingStatusActive && binding.Status != VideoAssetBindingStatusPending && binding.Status != VideoAssetBindingStatusFailed {
		return false, nil
	}
	var promoted bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		var current VideoAsset
		result := lockForUpdate(tx).Where("id = ? and token_id = ? and binding_version = ? and status NOT IN ? and deleted_at = ?",
			source.ID, source.TokenID, source.BindingVersion, []string{VideoAssetStatusDeleting, VideoAssetStatusDeleted, VideoAssetStatusRepairing}, 0).Limit(1).Find(&current)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		var target VideoAssetBinding
		result = lockForUpdate(tx).Where("id = ? and source_asset_id = ? and target_token_id = ? and binding_version = ? and status = ? and upstream_asset_id = ? and binding_lease_until <= ?",
			binding.ID, source.PublicAssetID, source.TokenID, binding.BindingVersion, binding.Status, binding.UpstreamAssetID, common.GetTimestamp()).Limit(1).Find(&target)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		sameBinding := current.ChannelID == target.TargetChannelID && current.MaterialLibraryKey == target.LibraryKey && current.UpstreamAssetID == target.UpstreamAssetID
		if !sameBinding && target.Status != VideoAssetBindingStatusActive {
			return nil
		}
		status := target.Status
		if status == VideoAssetBindingStatusActive {
			status = VideoAssetStatusCompleted
		}
		updates := map[string]any{
			"channel_id": target.TargetChannelID, "provider": target.Provider,
			"material_library_id": target.MaterialLibraryID, "material_library_key": target.LibraryKey,
			"upstream_record_id": target.UpstreamRecordID, "upstream_asset_id": target.UpstreamAssetID,
			"upstream_asset_url": target.UpstreamAssetURL, "raw_response": target.RawResponse,
			"status": status, "error_code": target.ErrorCode, "error": target.Error, "next_poll_at": target.NextPollAt,
			"creation_attempt_id": target.CreationAttemptID, "updated_at": common.GetTimestamp(),
		}
		if !sameBinding {
			updates["binding_version"] = gorm.Expr("binding_version + ?", 1)
			updates["repair_lease_owner"], updates["repair_lease_until"], updates["repair_create_started_at"] = "", 0, 0
			updates["repair_upstream_record_id"], updates["repair_upstream_asset_id"], updates["repair_upstream_asset_url"] = "", "", ""
			updates["repair_target_channel_id"], updates["repair_target_provider"] = 0, ""
		}
		if err := tx.Model(&VideoAsset{}).Where("id = ?", current.ID).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.Model(&VideoAssetBinding{}).Where("source_asset_id = ? and target_token_id = ? and is_primary = ? and id <> ?", source.PublicAssetID, source.TokenID, true, target.ID).
			Update("is_primary", false).Error; err != nil {
			return err
		}
		if !target.IsPrimary {
			if err := tx.Model(&VideoAssetBinding{}).Where("id = ?", target.ID).Update("is_primary", true).Error; err != nil {
				return err
			}
		}
		promoted = true
		return nil
	})
	return promoted, err
}

// InsertVideoAssetBinding 插入目标素材绑定占位。
func InsertVideoAssetBinding(binding *VideoAssetBinding) error {
	if binding == nil || NormalizeVideoAssetID(binding.SourceAssetID) == "" || binding.TargetTokenID <= 0 ||
		strings.TrimSpace(binding.LibraryKey) == "" || binding.TargetChannelID <= 0 || strings.TrimSpace(binding.Provider) == "" {
		return ErrVideoAssetBindingInvalid
	}
	binding.SourceAssetID = NormalizeVideoAssetID(binding.SourceAssetID)
	binding.LibraryKey = strings.TrimSpace(binding.LibraryKey)
	binding.Provider = strings.TrimSpace(binding.Provider)
	if strings.TrimSpace(binding.Status) == "" {
		binding.Status = VideoAssetBindingStatusCreating
	}
	switch binding.Status {
	case VideoAssetBindingStatusCreating, VideoAssetBindingStatusPending, VideoAssetBindingStatusActive,
		VideoAssetBindingStatusFailed, VideoAssetBindingStatusUnknown, VideoAssetBindingStatusStale, VideoAssetBindingStatusDeleting:
	default:
		return ErrVideoAssetBindingInvalid
	}
	now := common.GetTimestamp()
	if binding.CreatedAt == 0 {
		binding.CreatedAt = now
	}
	binding.UpdatedAt = now
	return DB.Create(binding).Error
}

// EnsureActiveVideoAssetBinding 将旧单绑定惰性登记为多绑定快照。
// 同一渠道级素材库已经存在不同 active 上游 ID 时拒绝覆盖，避免并发重传覆盖有效绑定。
func EnsureActiveVideoAssetBinding(asset *VideoAsset, targetTokenID, materialLibraryID int, libraryKey string, targetChannelID int, targetProvider string, isPrimary bool) (*VideoAssetBinding, error) {
	libraryKey = strings.TrimSpace(libraryKey)
	targetProvider = strings.TrimSpace(targetProvider)
	if asset == nil || asset.ID <= 0 || targetTokenID <= 0 || materialLibraryID <= 0 || libraryKey == "" ||
		targetChannelID <= 0 || targetProvider == "" || NormalizeVideoAssetID(asset.PublicAssetID) == "" ||
		NormalizeVideoAssetID(asset.UpstreamAssetID) == "" {
		return nil, ErrVideoAssetBindingInvalid
	}
	var binding *VideoAssetBinding
	err := DB.Transaction(func(tx *gorm.DB) error {
		if isPrimary {
			// 先锁主素材再锁快照，防止旧任务在并发修复完成后把有效快照覆盖回旧 ID。
			var primary VideoAsset
			result := lockForUpdate(tx).Select("id").Where("id = ? and token_id = ? and binding_version = ? and upstream_asset_id = ? and deleted_at = ?",
				asset.ID, targetTokenID, asset.BindingVersion, NormalizeVideoAssetID(asset.UpstreamAssetID), 0).Limit(1).Find(&primary)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return ErrVideoAssetBindingConflict
			}
		}
		var current VideoAssetBinding
		result := lockForUpdate(tx).
			Where("source_asset_id = ? and target_token_id = ? and library_key = ?", NormalizeVideoAssetID(asset.PublicAssetID), targetTokenID, libraryKey).
			Limit(1).Find(&current)
		if result.Error != nil {
			return result.Error
		}
		now := common.GetTimestamp()
		if result.RowsAffected == 0 {
			candidate := VideoAssetBinding{
				SourceAssetID: NormalizeVideoAssetID(asset.PublicAssetID), TargetTokenID: targetTokenID,
				LibraryKey: libraryKey, MaterialLibraryID: materialLibraryID, TargetChannelID: targetChannelID,
				Provider: targetProvider, IsPrimary: isPrimary, UpstreamRecordID: strings.TrimSpace(asset.UpstreamRecordID),
				UpstreamAssetID: NormalizeVideoAssetID(asset.UpstreamAssetID), UpstreamAssetURL: strings.TrimSpace(asset.UpstreamAssetURL),
				Status: VideoAssetBindingStatusActive, RawResponse: asset.RawResponse, LastVerifiedAt: now,
				LastUsedAt: now, CreatedAt: now, UpdatedAt: now,
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&candidate).Error; err != nil {
				return err
			}
			if err := lockForUpdate(tx).
				Where("source_asset_id = ? and target_token_id = ? and library_key = ?", NormalizeVideoAssetID(asset.PublicAssetID), targetTokenID, libraryKey).
				First(&current).Error; err != nil {
				return err
			}
		}
		// WARNING: 惰性回填只补齐有效快照，恢复状态和未知写入不能被旧主绑定重置。
		if current.Status != VideoAssetBindingStatusActive {
			return ErrVideoAssetBindingConflict
		}
		if NormalizeVideoAssetID(current.UpstreamAssetID) != NormalizeVideoAssetID(asset.UpstreamAssetID) &&
			!(current.IsPrimary && isPrimary) {
			return ErrVideoAssetBindingConflict
		}
		if current.BindingLeaseUntil > now && current.BindingLeaseOwner != "" {
			return ErrVideoAssetBindingConflict
		}
		updates := map[string]any{
			"material_library_id": materialLibraryID, "target_channel_id": targetChannelID,
			"provider": targetProvider, "is_primary": isPrimary, "upstream_record_id": strings.TrimSpace(asset.UpstreamRecordID),
			"upstream_asset_id": NormalizeVideoAssetID(asset.UpstreamAssetID), "upstream_asset_url": strings.TrimSpace(asset.UpstreamAssetURL),
			"status": VideoAssetBindingStatusActive, "raw_response": asset.RawResponse,
			"error_code": "", "error": "", "binding_lease_owner": "", "binding_lease_until": 0,
			"create_started_at": 0, "last_verified_at": now, "last_used_at": now,
			"next_poll_at": 0, "binding_version": gorm.Expr("binding_version + ?", 1), "updated_at": now,
		}
		if asset.CreationAttemptID > 0 && isPrimary {
			updates["creation_attempt_id"] = asset.CreationAttemptID
			if err := tx.Model(&VideoAssetCreationAttempt{}).Where("id = ?", asset.CreationAttemptID).
				Updates(map[string]any{"binding_id": current.ID, "material_library_id": materialLibraryID}).Error; err != nil {
				return err
			}
			current.CreationAttemptID = asset.CreationAttemptID
		}
		if err := tx.Model(&VideoAssetBinding{}).Where("id = ?", current.ID).Updates(updates).Error; err != nil {
			return err
		}
		current.MaterialLibraryID = materialLibraryID
		current.TargetChannelID = targetChannelID
		current.Provider = targetProvider
		current.IsPrimary = isPrimary
		current.UpstreamRecordID = strings.TrimSpace(asset.UpstreamRecordID)
		current.UpstreamAssetID = NormalizeVideoAssetID(asset.UpstreamAssetID)
		current.UpstreamAssetURL = strings.TrimSpace(asset.UpstreamAssetURL)
		current.Status = VideoAssetBindingStatusActive
		current.LastUsedAt = now
		current.BindingVersion++
		binding = &current
		return nil
	})
	return binding, err
}

// ClaimVideoAssetBinding 抢占可创建或可恢复的缓存绑定租约。
// unknown 不允许自动接管，避免上游写入结果未知时产生重复素材。
// 调用方判定可重试的版本必须仍有效，不能覆盖并发请求新写入的失败终态。
func ClaimVideoAssetBinding(id, targetChannelID int, provider, owner string, leaseUntil, expectedVersion int64) (*VideoAssetBinding, bool, error) {
	provider = strings.TrimSpace(provider)
	owner = strings.TrimSpace(owner)
	if id <= 0 || targetChannelID <= 0 || provider == "" || owner == "" || leaseUntil <= common.GetTimestamp() || expectedVersion < 0 {
		return nil, false, ErrVideoAssetBindingInvalid
	}
	now := common.GetTimestamp()
	unknownQuery := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and status = ? and binding_lease_until <= ? and create_started_at > ? and upstream_asset_id = ? and binding_version = ?", id, VideoAssetBindingStatusCreating, now, 0, "", expectedVersion)
	unknownResult := updateVideoAssetCreationState(unknownQuery, DB.Model(&VideoAssetBinding{}).Select("creation_attempt_id").Where("id = ?", id), map[string]any{
		"status":              VideoAssetBindingStatusUnknown,
		"error":               "target asset creation result is unknown",
		"binding_lease_owner": "",
		"binding_lease_until": 0,
		"updated_at":          now,
	}, VideoAssetCreationStatusUnknown, "", "", "", "target asset creation result is unknown")
	if unknownResult.Error != nil {
		return nil, false, unknownResult.Error
	}
	if unknownResult.RowsAffected == 1 {
		return nil, false, nil
	}
	result := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and status IN ? and binding_lease_until <= ? and binding_version = ?", id,
			[]string{VideoAssetBindingStatusCreating, VideoAssetBindingStatusPending, VideoAssetBindingStatusFailed, VideoAssetBindingStatusStale}, now, expectedVersion).
		// 首次创建未返回 ID 的 pending 占位不属于新的创建机会，不能清零阶段标记后重复 POST。
		Where("NOT (status = ? and upstream_asset_id = ?)", VideoAssetBindingStatusPending, "").
		Updates(map[string]any{
			"target_channel_id":   targetChannelID,
			"provider":            provider,
			"status":              VideoAssetBindingStatusCreating,
			"error_code":          "",
			"error":               "",
			"binding_lease_owner": owner,
			"binding_lease_until": leaseUntil,
			// 已创建的候选续查不能重新计时，否则永远无法达到累计处理超时。
			"create_started_at": gorm.Expr("CASE WHEN upstream_asset_id = '' THEN 0 ELSE create_started_at END"),
			"binding_version":   gorm.Expr("binding_version + ?", 1),
			"updated_at":        now,
		})
	if result.Error != nil || result.RowsAffected != 1 {
		return nil, false, result.Error
	}
	var binding VideoAssetBinding
	if err := DB.Where("id = ?", id).First(&binding).Error; err != nil {
		return nil, false, err
	}
	return &binding, true, nil
}

// RecoverUnknownVideoAssetBinding 为有限请求预算内的恢复重试重新开放状态，不直接授予创建权限。
// 已有 ID 只恢复续查；无 ID 重新开放创建机会，仍由正常租约串行创建。
// WARNING: 无 ID 的未知写入无法保证上游没有落库，旧尝试必须保留，不能伪装成明确失败。
func RecoverUnknownVideoAssetBinding(binding *VideoAssetBinding) (bool, error) {
	if binding == nil || binding.ID <= 0 || binding.BindingVersion < 0 || binding.Status != VideoAssetBindingStatusUnknown {
		return false, ErrVideoAssetBindingInvalid
	}
	now := common.GetTimestamp()
	hasCandidate := IsVideoAssetBindingCandidate(binding)
	status := VideoAssetBindingStatusPending
	if !hasCandidate {
		status = VideoAssetBindingStatusStale
	}
	var recovered bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		updates := map[string]any{
			"status": status, "binding_lease_owner": "", "binding_lease_until": 0,
			"binding_version": gorm.Expr("binding_version + ?", 1), "updated_at": now,
		}
		if !hasCandidate {
			updates["create_started_at"] = 0
			updates["upstream_record_id"] = ""
			updates["upstream_asset_url"] = ""
			updates["raw_response"] = ""
		}
		query := tx.Model(&VideoAssetBinding{}).
			Where("id = ? and status = ? and binding_version = ? and updated_at = ? and upstream_asset_id = ? and binding_lease_until <= ?",
				binding.ID, VideoAssetBindingStatusUnknown, binding.BindingVersion, binding.UpdatedAt, binding.UpstreamAssetID, now)
		result := query.Updates(updates)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		if hasCandidate && binding.CreationAttemptID > 0 {
			// 仍是同一次上游创建，重新打开其生命周期，后续真实 GET 才能写入激活时间。
			if err := tx.Model(&VideoAssetCreationAttempt{}).
				Where("id = ? and status = ?", binding.CreationAttemptID, VideoAssetCreationStatusUnknown).
				Updates(map[string]any{"status": VideoAssetCreationStatusPending, "finished_at": 0, "error_code": "", "error": "", "updated_at": now}).Error; err != nil {
				return err
			}
		}
		recovered = true
		return nil
	})
	return recovered && err == nil, err
}

// MarkVideoAssetBindingCreateStarted 在不可安全重试的 CreateAsset 前记录阶段。
// 节点在上游写入后崩溃时，后续节点会标记结果未知，避免重复创建素材。
func MarkVideoAssetBindingCreateStarted(id int, owner string) (bool, error) {
	owner = strings.TrimSpace(owner)
	if id <= 0 || owner == "" {
		return false, ErrVideoAssetBindingInvalid
	}
	result := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and status = ? and binding_lease_owner = ? and binding_lease_until > ? and upstream_asset_id = ?", id, VideoAssetBindingStatusCreating, owner, common.GetTimestamp(), "").
		Updates(map[string]any{
			"create_started_at": common.GetTimestamp(),
			"updated_at":        common.GetTimestamp(),
		})
	if result.Error != nil || result.RowsAffected == 1 {
		return result.RowsAffected == 1, result.Error
	}
	var current VideoAssetBinding
	if err := DB.Where("id = ?", id).First(&current).Error; err != nil {
		return false, err
	}
	return current.Status == VideoAssetBindingStatusCreating && current.BindingLeaseOwner == owner &&
		current.BindingLeaseUntil > common.GetTimestamp() && current.CreateStartedAt > 0, nil
}

// RenewVideoAssetBindingLease 在创建和轮询切换阶段续租，不接管已过期或已转交的租约。
// 上游请求仍在事务外执行；续租失败时调用方只能保留候选并退出。
func RenewVideoAssetBindingLease(id int, owner string, leaseUntil int64) (bool, error) {
	if id <= 0 || strings.TrimSpace(owner) == "" || leaseUntil <= common.GetTimestamp() {
		return false, ErrVideoAssetBindingInvalid
	}
	query := DB.Model(&VideoAssetBinding{}).Where("id = ? and binding_lease_owner = ? and binding_lease_until > ? and status IN ?",
		id, owner, common.GetTimestamp(), []string{VideoAssetBindingStatusCreating, VideoAssetBindingStatusPending})
	result := query.Updates(map[string]any{"binding_lease_until": leaseUntil, "updated_at": common.GetTimestamp()})
	if result.Error != nil || result.RowsAffected == 1 {
		return result.RowsAffected == 1, result.Error
	}
	// MySQL 同秒写入相同截止时间可能返回零变更，必须确认所有权仍在，不能误报租约丢失。
	var count int64
	err := query.Where("binding_lease_until >= ?", leaseUntil).Count(&count).Error
	return count == 1, err
}

// SaveVideoAssetBindingCandidate 保存已拿到上游 ID 的待确认绑定。
// 即使进程随后退出，其他节点也只能继续查询该 ID，不会重复 CreateAsset。
func SaveVideoAssetBindingCandidate(id int, owner, upstreamRecordID, upstreamAssetID, upstreamAssetURL, rawResponse, errorCode, errorMessage string, nextPollAt int64) (bool, error) {
	owner = strings.TrimSpace(owner)
	upstreamAssetID = NormalizeVideoAssetID(upstreamAssetID)
	if id <= 0 || owner == "" || upstreamAssetID == "" {
		return false, ErrVideoAssetBindingInvalid
	}
	now := common.GetTimestamp()
	query := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and status IN ? and binding_lease_owner = ? and binding_lease_until > ?", id,
			[]string{VideoAssetBindingStatusCreating, VideoAssetBindingStatusPending}, owner, now)
	result := updateVideoAssetCreationState(query, DB.Model(&VideoAssetBinding{}).Select("creation_attempt_id").Where("id = ?", id), map[string]any{
		"upstream_record_id": strings.TrimSpace(upstreamRecordID),
		"upstream_asset_id":  upstreamAssetID,
		"upstream_asset_url": strings.TrimSpace(upstreamAssetURL),
		"status":             VideoAssetBindingStatusPending,
		"raw_response":       rawResponse,
		"error_code":         strings.TrimSpace(errorCode),
		"error":              strings.TrimSpace(errorMessage),
		"next_poll_at":       nextPollAt,
		"updated_at":         now,
	}, VideoAssetCreationStatusPending, upstreamRecordID, upstreamAssetID, "", "")
	if result.Error != nil || result.RowsAffected == 1 {
		return result.RowsAffected == 1, result.Error
	}
	var current VideoAssetBinding
	if err := DB.Where("id = ?", id).First(&current).Error; err != nil {
		return false, err
	}
	return current.Status == VideoAssetBindingStatusPending && current.BindingLeaseOwner == owner &&
		current.BindingLeaseUntil > now && current.UpstreamAssetID == upstreamAssetID, nil
}

// CompleteVideoAssetBinding 确认已保存候选的激活状态；查询者也必须携带读取时的版本和持有者。
// WARNING: 不以查询成功代替版本校验，迟到 Active 不能覆盖已经重建或删除的候选。
func CompleteVideoAssetBinding(id int, owner, upstreamRecordID, upstreamAssetID, upstreamAssetURL, rawResponse, errorCode, errorMessage string, expectedVersion int64) (bool, error) {
	owner = strings.TrimSpace(owner)
	upstreamAssetID = NormalizeVideoAssetID(upstreamAssetID)
	if id <= 0 || owner == "" || upstreamAssetID == "" || expectedVersion < 0 {
		return false, ErrVideoAssetBindingInvalid
	}
	now := common.GetTimestamp()
	query := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and status IN ? and binding_lease_owner = ?", id,
			[]string{VideoAssetBindingStatusCreating, VideoAssetBindingStatusPending}, owner).
		Where("upstream_asset_id = ? and binding_version = ?", upstreamAssetID, expectedVersion)
	result := updateVideoAssetCreationState(query, DB.Model(&VideoAssetBinding{}).Select("creation_attempt_id").Where("id = ?", id), map[string]any{
		"upstream_record_id":  strings.TrimSpace(upstreamRecordID),
		"upstream_asset_id":   upstreamAssetID,
		"upstream_asset_url":  strings.TrimSpace(upstreamAssetURL),
		"status":              VideoAssetBindingStatusActive,
		"raw_response":        rawResponse,
		"error_code":          strings.TrimSpace(errorCode),
		"error":               strings.TrimSpace(errorMessage),
		"binding_lease_owner": "",
		"binding_lease_until": 0,
		"create_started_at":   0,
		"last_verified_at":    now,
		"last_used_at":        now,
		"next_poll_at":        0,
		"binding_version":     gorm.Expr("binding_version + ?", 1),
		"updated_at":          now,
	}, VideoAssetCreationStatusActive, upstreamRecordID, upstreamAssetID, "", "")
	if result.Error != nil || result.RowsAffected == 1 {
		return result.RowsAffected == 1, result.Error
	}
	var current VideoAssetBinding
	if err := DB.Where("id = ?", id).First(&current).Error; err != nil {
		return false, err
	}
	return current.Status == VideoAssetBindingStatusActive && current.BindingLeaseOwner == "" &&
		current.UpstreamAssetID == upstreamAssetID && current.BindingVersion == expectedVersion+1, nil
}

// UpdateVideoAssetBindingVerification 更新缓存的最近一次上游确认结果。
// 本地累计超时不代表上游失败，允许真实查询纠正超时绑定，仍须校验候选、版本和租约。
func UpdateVideoAssetBindingVerification(id, targetChannelID int, provider, expectedAssetID, upstreamRecordID, upstreamAssetID, upstreamAssetURL, status, rawResponse, errorCode, errorMessage string, nextPollAt, expectedVersion int64) (bool, error) {
	provider = strings.TrimSpace(provider)
	expectedAssetID = NormalizeVideoAssetID(expectedAssetID)
	upstreamAssetID = NormalizeVideoAssetID(upstreamAssetID)
	status = strings.TrimSpace(status)
	if id <= 0 || targetChannelID <= 0 || provider == "" || expectedAssetID == "" || upstreamAssetID == "" ||
		(status != VideoAssetBindingStatusActive && status != VideoAssetBindingStatusPending && status != VideoAssetBindingStatusFailed) {
		return false, ErrVideoAssetBindingInvalid
	}
	now := common.GetTimestamp()
	updates := map[string]any{
		"target_channel_id":  targetChannelID,
		"provider":           provider,
		"upstream_record_id": strings.TrimSpace(upstreamRecordID),
		"upstream_asset_id":  upstreamAssetID,
		"upstream_asset_url": strings.TrimSpace(upstreamAssetURL),
		"status":             status,
		"raw_response":       rawResponse,
		"error_code":         strings.TrimSpace(errorCode),
		"error":              strings.TrimSpace(errorMessage),
		"last_verified_at":   now,
		"next_poll_at":       nextPollAt,
		"binding_version":    gorm.Expr("binding_version + ?", 1),
		"updated_at":         now,
	}
	if status == VideoAssetBindingStatusActive {
		updates["next_poll_at"] = 0
		updates["last_used_at"] = now
		updates["create_started_at"] = 0
	} else if status == VideoAssetBindingStatusPending {
		updates["create_started_at"] = gorm.Expr("CASE WHEN create_started_at = 0 THEN ? ELSE create_started_at END", now)
	}
	query := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and upstream_asset_id = ? and binding_lease_until <= ? and binding_version = ?", id, expectedAssetID, now, expectedVersion).
		Where("(status IN ? OR (status = ? and error_code = ?))",
			[]string{VideoAssetBindingStatusActive, VideoAssetBindingStatusPending}, VideoAssetBindingStatusFailed, VideoAssetErrorPollTimeout)
	result := updateVideoAssetCreationState(query, DB.Model(&VideoAssetBinding{}).Select("creation_attempt_id").Where("id = ?", id), updates, status, upstreamRecordID, upstreamAssetID, errorCode, errorMessage)
	if result.Error != nil || result.RowsAffected == 1 {
		return result.RowsAffected == 1, result.Error
	}
	return false, nil
}

// MarkVideoAssetBindingStale 标记上游确认不存在的缓存绑定，等待下一次任务按需重传。
func MarkVideoAssetBindingStale(id int, expectedAssetID, errorCode, errorMessage string, expectedVersion int64) (bool, error) {
	expectedAssetID = NormalizeVideoAssetID(expectedAssetID)
	if id <= 0 || expectedAssetID == "" {
		return false, ErrVideoAssetBindingInvalid
	}
	result := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and upstream_asset_id = ? and binding_lease_until <= ? and binding_version = ?", id, expectedAssetID, common.GetTimestamp(), expectedVersion).
		Where("(status = ? OR (status = ? and error_code = ?))", VideoAssetBindingStatusActive, VideoAssetBindingStatusFailed, VideoAssetErrorPollTimeout).
		Updates(map[string]any{
			// 任务或详情已明确确认失效，旧 ID不能再作为可续查候选被陈旧 Active 响应复活。
			"upstream_record_id": "",
			"upstream_asset_id":  "",
			"upstream_asset_url": "",
			"create_started_at":  0,
			"status":             VideoAssetBindingStatusStale,
			"error_code":         strings.TrimSpace(errorCode),
			"error":              strings.TrimSpace(errorMessage),
			"last_verified_at":   common.GetTimestamp(),
			"next_poll_at":       0,
			"binding_version":    gorm.Expr("binding_version + ?", 1),
			"updated_at":         common.GetTimestamp(),
		})
	return result.RowsAffected == 1, result.Error
}

// PrepareFailedVideoAssetBindingRetry 将没有明确失败原因的历史失败绑定重新开放为可创建状态。
// 只清理旧上游候选，不清理 RawResponse，便于保留上一次上游失败报文供审计；错误字段会在下一次抢租约时清空。
func PrepareFailedVideoAssetBindingRetry(binding *VideoAssetBinding) (bool, error) {
	if binding == nil || binding.ID <= 0 || binding.BindingVersion < 0 {
		return false, ErrVideoAssetBindingInvalid
	}
	now := common.GetTimestamp()
	result := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and status = ? and binding_version = ? and binding_lease_until <= ?",
			binding.ID, VideoAssetBindingStatusFailed, binding.BindingVersion, now).
		Updates(map[string]any{
			"upstream_record_id": "", "upstream_asset_id": "", "upstream_asset_url": "",
			"create_started_at": 0, "status": VideoAssetBindingStatusStale,
			"binding_lease_owner": "", "binding_lease_until": 0, "next_poll_at": 0,
			"binding_version": gorm.Expr("binding_version + ?", 1), "updated_at": now,
		})
	return result.RowsAffected == 1, result.Error
}

// TouchVideoAssetBinding 更新缓存绑定的最近使用时间，避免复用新鲜快照时被容量回收误判为空闲。
// 通过版本和状态 CAS 防止并发重传已经淘汰绑定后，旧请求仍提交旧上游 ID。
func TouchVideoAssetBinding(id int, expectedVersion int64) (bool, error) {
	if id <= 0 || expectedVersion < 0 {
		return false, ErrVideoAssetBindingInvalid
	}
	now := common.GetTimestamp()
	result := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and status = ? and binding_version = ? and binding_lease_until <= ?",
			id, VideoAssetBindingStatusActive, expectedVersion, now).
		Updates(map[string]any{"last_used_at": now, "updated_at": now})
	if result.Error != nil || result.RowsAffected == 1 {
		return result.RowsAffected == 1, result.Error
	}
	// MySQL 同一秒内重复写入可能返回零行，但只要版本和状态仍一致就可以安全复用。
	var current VideoAssetBinding
	if err := DB.Where("id = ?", id).First(&current).Error; err != nil {
		return false, err
	}
	return current.Status == VideoAssetBindingStatusActive && current.BindingVersion == expectedVersion &&
		current.BindingLeaseUntil <= now, nil
}

// FailVideoAssetBinding 记录确认失败或结果未知；stale 表示明确拒绝后允许后续请求重新创建。
// unknown 保留已拿到的上游 ID，创建历史中的失败结果不会随重试资格改变。
func FailVideoAssetBinding(id int, owner, status, errorCode, errorMessage string, clearCandidate bool) (bool, error) {
	owner = strings.TrimSpace(owner)
	status = strings.TrimSpace(status)
	if id <= 0 || owner == "" || (status != VideoAssetBindingStatusFailed && status != VideoAssetBindingStatusUnknown && status != VideoAssetBindingStatusStale) {
		return false, ErrVideoAssetBindingInvalid
	}
	now := common.GetTimestamp()
	updates := map[string]any{
		"status":              status,
		"error_code":          strings.TrimSpace(errorCode),
		"error":               strings.TrimSpace(errorMessage),
		"binding_lease_owner": "",
		"binding_lease_until": 0,
		"next_poll_at":        0,
		"updated_at":          now,
	}
	if clearCandidate {
		updates["upstream_record_id"] = ""
		updates["upstream_asset_id"] = ""
		updates["upstream_asset_url"] = ""
		updates["raw_response"] = ""
		updates["create_started_at"] = 0
	}
	query := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and status IN ? and binding_lease_owner = ?", id,
			[]string{VideoAssetBindingStatusCreating, VideoAssetBindingStatusPending}, owner)
	creationStatus := status
	if status == VideoAssetBindingStatusStale {
		creationStatus = VideoAssetCreationStatusFailed
	}
	result := updateVideoAssetCreationState(query, DB.Model(&VideoAssetBinding{}).Select("creation_attempt_id").Where("id = ?", id), updates, creationStatus, "", "", errorCode, errorMessage)
	return result.RowsAffected == 1, result.Error
}

// ReleaseVideoAssetBindingLease 释放等待中的候选租约，不清理目标上游素材。
func ReleaseVideoAssetBindingLease(id int, owner string) (bool, error) {
	owner = strings.TrimSpace(owner)
	if id <= 0 || owner == "" {
		return false, ErrVideoAssetBindingInvalid
	}
	result := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and status IN ? and binding_lease_owner = ?", id,
			[]string{VideoAssetBindingStatusCreating, VideoAssetBindingStatusPending}, owner).
		Updates(map[string]any{
			// 续查租约会临时把 pending 改成 creating，释放时须恢复候选语义，不能留下新的创建占位。
			"status":              gorm.Expr("CASE WHEN upstream_asset_id <> '' THEN ? ELSE status END", VideoAssetBindingStatusPending),
			"binding_lease_owner": "",
			"binding_lease_until": 0,
			"updated_at":          common.GetTimestamp(),
		})
	return result.RowsAffected == 1, result.Error
}

// FailVideoAssetBindingProcessingTimeout 只结束本次创建候选，CAS 保证并发确认成功不会被超时覆盖。
// owner 为空表示被动详情查询，只能更新没有其他请求持有租约的候选。
func FailVideoAssetBindingProcessingTimeout(binding *VideoAssetBinding, owner string, cutoff int64, message string) (bool, error) {
	if binding == nil || binding.ID <= 0 || binding.CreateStartedAt <= 0 || binding.CreateStartedAt > cutoff {
		return false, nil
	}
	query := DB.Model(&VideoAssetBinding{}).Where("id = ? and binding_version = ? and status IN ? and create_started_at = ?",
		binding.ID, binding.BindingVersion, []string{VideoAssetBindingStatusCreating, VideoAssetBindingStatusPending}, binding.CreateStartedAt)
	if owner == "" {
		query = query.Where("binding_lease_until <= ?", common.GetTimestamp())
	} else {
		query = query.Where("binding_lease_owner = ?", owner)
	}
	result := updateVideoAssetCreationState(query, DB.Model(&VideoAssetBinding{}).Select("creation_attempt_id").Where("id = ?", binding.ID), map[string]any{
		"status": VideoAssetBindingStatusFailed, "error_code": VideoAssetErrorPollTimeout, "error": message,
		"binding_lease_owner": "", "binding_lease_until": 0, "next_poll_at": 0,
		"binding_version": gorm.Expr("binding_version + ?", 1), "updated_at": common.GetTimestamp(),
	}, VideoAssetCreationStatusTimeout, binding.UpstreamRecordID, binding.UpstreamAssetID, VideoAssetErrorPollTimeout, message)
	return result.RowsAffected == 1, result.Error
}

// IsVideoAssetBindingCandidate 返回绑定是否已经拥有可续查的上游素材 ID。
func IsVideoAssetBindingCandidate(binding *VideoAssetBinding) bool {
	return binding != nil && NormalizeVideoAssetID(binding.UpstreamAssetID) != ""
}

// IsVideoAssetBindingTimedOutCandidate 区分本地超时与上游明确失败；已有 ID 仍可续查，不能直接重建。
func IsVideoAssetBindingTimedOutCandidate(binding *VideoAssetBinding) bool {
	return IsVideoAssetBindingCandidate(binding) && binding.Status == VideoAssetBindingStatusFailed && binding.ErrorCode == VideoAssetErrorPollTimeout
}
