package model

import (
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
func ClaimVideoAssetBinding(id, targetChannelID int, provider, owner string, leaseUntil int64) (*VideoAssetBinding, bool, error) {
	provider = strings.TrimSpace(provider)
	owner = strings.TrimSpace(owner)
	if id <= 0 || targetChannelID <= 0 || provider == "" || owner == "" || leaseUntil <= common.GetTimestamp() {
		return nil, false, ErrVideoAssetBindingInvalid
	}
	now := common.GetTimestamp()
	unknownResult := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and status = ? and binding_lease_until <= ? and create_started_at > ? and upstream_asset_id = ?", id, VideoAssetBindingStatusCreating, now, 0, "").
		Updates(map[string]any{
			"status":              VideoAssetBindingStatusUnknown,
			"error":               "target asset creation result is unknown",
			"binding_lease_owner": "",
			"binding_lease_until": 0,
			"updated_at":          now,
		})
	if unknownResult.Error != nil {
		return nil, false, unknownResult.Error
	}
	if unknownResult.RowsAffected == 1 {
		return nil, false, nil
	}
	result := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and status IN ? and binding_lease_until <= ?", id,
			[]string{VideoAssetBindingStatusCreating, VideoAssetBindingStatusPending, VideoAssetBindingStatusFailed, VideoAssetBindingStatusStale}, now).
		Updates(map[string]any{
			"target_channel_id":   targetChannelID,
			"provider":            provider,
			"status":              VideoAssetBindingStatusCreating,
			"error_code":          "",
			"error":               "",
			"binding_lease_owner": owner,
			"binding_lease_until": leaseUntil,
			"create_started_at":   0,
			"updated_at":          now,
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

// SaveVideoAssetBindingCandidate 保存已拿到上游 ID 的待确认绑定。
// 即使进程随后退出，其他节点也只能继续查询该 ID，不会重复 CreateAsset。
func SaveVideoAssetBindingCandidate(id int, owner, upstreamRecordID, upstreamAssetID, upstreamAssetURL, rawResponse, errorCode, errorMessage string, nextPollAt int64) (bool, error) {
	owner = strings.TrimSpace(owner)
	upstreamAssetID = NormalizeVideoAssetID(upstreamAssetID)
	if id <= 0 || owner == "" || upstreamAssetID == "" {
		return false, ErrVideoAssetBindingInvalid
	}
	now := common.GetTimestamp()
	result := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and status IN ? and binding_lease_owner = ? and binding_lease_until > ?", id,
			[]string{VideoAssetBindingStatusCreating, VideoAssetBindingStatusPending}, owner, now).
		Updates(map[string]any{
			"upstream_record_id": strings.TrimSpace(upstreamRecordID),
			"upstream_asset_id":  upstreamAssetID,
			"upstream_asset_url": strings.TrimSpace(upstreamAssetURL),
			"status":             VideoAssetBindingStatusPending,
			"raw_response":       rawResponse,
			"error_code":         strings.TrimSpace(errorCode),
			"error":              strings.TrimSpace(errorMessage),
			"next_poll_at":       nextPollAt,
			"updated_at":         now,
		})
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

// CompleteVideoAssetBinding 将已确认可用的目标上游素材绑定为 active。
func CompleteVideoAssetBinding(id int, owner, upstreamRecordID, upstreamAssetID, upstreamAssetURL, rawResponse, errorCode, errorMessage string) (bool, error) {
	owner = strings.TrimSpace(owner)
	upstreamAssetID = NormalizeVideoAssetID(upstreamAssetID)
	if id <= 0 || owner == "" || upstreamAssetID == "" {
		return false, ErrVideoAssetBindingInvalid
	}
	now := common.GetTimestamp()
	result := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and status IN ? and binding_lease_owner = ?", id,
			[]string{VideoAssetBindingStatusCreating, VideoAssetBindingStatusPending}, owner).
		Updates(map[string]any{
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
		})
	if result.Error != nil || result.RowsAffected == 1 {
		return result.RowsAffected == 1, result.Error
	}
	var current VideoAssetBinding
	if err := DB.Where("id = ?", id).First(&current).Error; err != nil {
		return false, err
	}
	return current.Status == VideoAssetBindingStatusActive && current.BindingLeaseOwner == "" &&
		current.UpstreamAssetID == upstreamAssetID, nil
}

// UpdateVideoAssetBindingVerification 更新缓存的最近一次上游确认结果。
// 只允许更新没有被其他节点创建租约占用的 active/pending 绑定。
func UpdateVideoAssetBindingVerification(id, targetChannelID int, provider, expectedAssetID, upstreamRecordID, upstreamAssetID, upstreamAssetURL, status, rawResponse, errorCode, errorMessage string, nextPollAt int64) (bool, error) {
	provider = strings.TrimSpace(provider)
	expectedAssetID = NormalizeVideoAssetID(expectedAssetID)
	upstreamAssetID = NormalizeVideoAssetID(upstreamAssetID)
	status = strings.TrimSpace(status)
	if id <= 0 || targetChannelID <= 0 || provider == "" || expectedAssetID == "" || upstreamAssetID == "" ||
		(status != VideoAssetBindingStatusActive && status != VideoAssetBindingStatusPending) {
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
	}
	result := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and status IN ? and upstream_asset_id = ? and binding_lease_until <= ?", id,
			[]string{VideoAssetBindingStatusActive, VideoAssetBindingStatusPending}, expectedAssetID, now).
		Updates(updates)
	if result.Error != nil || result.RowsAffected == 1 {
		return result.RowsAffected == 1, result.Error
	}
	var current VideoAssetBinding
	if err := DB.Where("id = ?", id).First(&current).Error; err != nil {
		return false, err
	}
	return current.Status == status && current.BindingLeaseUntil <= now &&
		current.UpstreamAssetID == upstreamAssetID, nil
}

// MarkVideoAssetBindingStale 标记上游确认不存在的缓存绑定，等待下一次任务按需重传。
func MarkVideoAssetBindingStale(id int, expectedAssetID, errorCode, errorMessage string) (bool, error) {
	expectedAssetID = NormalizeVideoAssetID(expectedAssetID)
	if id <= 0 || expectedAssetID == "" {
		return false, ErrVideoAssetBindingInvalid
	}
	result := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and status = ? and upstream_asset_id = ? and binding_lease_until <= ?", id,
			VideoAssetBindingStatusActive, expectedAssetID, common.GetTimestamp()).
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

// FailVideoAssetBinding 记录确认失败或结果未知。unknown 保留已拿到的上游 ID。
func FailVideoAssetBinding(id int, owner, status, errorCode, errorMessage string, clearCandidate bool) (bool, error) {
	owner = strings.TrimSpace(owner)
	status = strings.TrimSpace(status)
	if id <= 0 || owner == "" || (status != VideoAssetBindingStatusFailed && status != VideoAssetBindingStatusUnknown) {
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
	result := DB.Model(&VideoAssetBinding{}).
		Where("id = ? and status IN ? and binding_lease_owner = ?", id,
			[]string{VideoAssetBindingStatusCreating, VideoAssetBindingStatusPending}, owner).
		Updates(updates)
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
			"binding_lease_owner": "",
			"binding_lease_until": 0,
			"updated_at":          common.GetTimestamp(),
		})
	return result.RowsAffected == 1, result.Error
}

// IsVideoAssetBindingCandidate 返回绑定是否已经拥有可续查的上游素材 ID。
func IsVideoAssetBindingCandidate(binding *VideoAssetBinding) bool {
	return binding != nil && NormalizeVideoAssetID(binding.UpstreamAssetID) != ""
}
