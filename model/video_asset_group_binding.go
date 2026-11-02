package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	VideoAssetGroupBindingStatusCreating = "creating"
	VideoAssetGroupBindingStatusActive   = "active"
	VideoAssetGroupBindingStatusFailed   = "failed"
	VideoAssetGroupBindingStatusUnknown  = "unknown"
	VideoAssetGroupBindingStatusStale    = "stale"
)

var ErrVideoAssetGroupBindingInvalid = errors.New("invalid video asset group binding")
var ErrVideoAssetGroupBindingConflict = errors.New("video asset group binding conflict")

// VideoAssetGroupMaterialBinding 保存逻辑素材组在一个物理素材库中的上游快照。
type VideoAssetGroupMaterialBinding struct {
	ID                int    `json:"-" gorm:"primaryKey"`
	GroupID           int    `json:"-" gorm:"not null;uniqueIndex:idx_video_asset_group_bindings_scope,priority:1;index"`
	LibraryKey        string `json:"-" gorm:"type:varchar(64);not null;uniqueIndex:idx_video_asset_group_bindings_scope,priority:2;index"`
	MaterialLibraryID int    `json:"-" gorm:"not null;default:0;index"`
	ChannelID         int    `json:"-" gorm:"not null;index"`
	Provider          string `json:"-" gorm:"type:varchar(64);not null;index"`
	UpstreamGroupID   string `json:"-" gorm:"type:varchar(128);index"`
	Status            string `json:"-" gorm:"type:varchar(16);not null;index"`
	BindingVersion    int64  `json:"-" gorm:"bigint;not null;default:0"`
	LeaseOwner        string `json:"-" gorm:"type:varchar(128)"`
	LeaseUntil        int64  `json:"-" gorm:"bigint;not null;default:0;index"`
	CreateStartedAt   int64  `json:"-" gorm:"bigint;not null;default:0"`
	ErrorCode         string `json:"-" gorm:"type:varchar(128)"`
	Error             string `json:"-" gorm:"type:text"`
	CreatedAt         int64  `json:"-" gorm:"bigint"`
	UpdatedAt         int64  `json:"-" gorm:"bigint"`
}

func (VideoAssetGroupMaterialBinding) TableName() string {
	return "video_asset_group_bindings"
}

func GetVideoAssetGroupMaterialBinding(groupID int, libraryKey string) (*VideoAssetGroupMaterialBinding, bool, error) {
	libraryKey = strings.TrimSpace(libraryKey)
	if groupID <= 0 || libraryKey == "" {
		return nil, false, nil
	}
	var binding VideoAssetGroupMaterialBinding
	result := DB.Where("group_id = ? and library_key = ?", groupID, libraryKey).Limit(1).Find(&binding)
	if result.Error != nil {
		return nil, false, result.Error
	}
	return &binding, result.RowsAffected == 1, nil
}

// ListActiveVideoAssetGroupMaterialBindings 批量读取素材组当前可用的素材库绑定。
// 调用方仍需按素材组持久化的渠道、Provider 和上游组 ID 识别主绑定。
func ListActiveVideoAssetGroupMaterialBindings(groupIDs []int) ([]*VideoAssetGroupMaterialBinding, error) {
	uniqueIDs := make([]int, 0, len(groupIDs))
	seen := make(map[int]struct{}, len(groupIDs))
	for _, groupID := range groupIDs {
		if groupID <= 0 {
			continue
		}
		if _, exists := seen[groupID]; exists {
			continue
		}
		seen[groupID] = struct{}{}
		uniqueIDs = append(uniqueIDs, groupID)
	}
	if len(uniqueIDs) == 0 {
		return nil, nil
	}
	var bindings []*VideoAssetGroupMaterialBinding
	err := DB.Select("group_id", "material_library_id", "channel_id", "provider", "upstream_group_id").
		Where("group_id IN ? and status = ?", uniqueIDs, VideoAssetGroupBindingStatusActive).
		Find(&bindings).Error
	return bindings, err
}

func InsertVideoAssetGroupMaterialBinding(binding *VideoAssetGroupMaterialBinding) error {
	if binding == nil || binding.GroupID <= 0 || strings.TrimSpace(binding.LibraryKey) == "" ||
		binding.MaterialLibraryID <= 0 || binding.ChannelID <= 0 || strings.TrimSpace(binding.Provider) == "" {
		return ErrVideoAssetGroupBindingInvalid
	}
	binding.LibraryKey = strings.TrimSpace(binding.LibraryKey)
	binding.Provider = strings.TrimSpace(binding.Provider)
	if binding.Status == "" {
		binding.Status = VideoAssetGroupBindingStatusCreating
	}
	now := common.GetTimestamp()
	if binding.CreatedAt == 0 {
		binding.CreatedAt = now
	}
	binding.UpdatedAt = now
	return DB.Create(binding).Error
}

func EnsureActiveVideoAssetGroupMaterialBinding(group *VideoAssetGroup, materialLibraryID int, libraryKey string, channelID int, provider, upstreamGroupID string) (*VideoAssetGroupMaterialBinding, error) {
	if NormalizeVideoAssetGroupID(upstreamGroupID) == "" {
		return nil, ErrVideoAssetGroupBindingInvalid
	}
	return ensureActiveVideoAssetGroupMaterialBinding(group, materialLibraryID, libraryKey, channelID, provider, upstreamGroupID)
}

// EnsureLocalVideoAssetGroupMaterialBinding 保存无上游实体的普通组绑定，认证组不能使用该路径。
func EnsureLocalVideoAssetGroupMaterialBinding(group *VideoAssetGroup, materialLibraryID int, libraryKey string, channelID int, provider string) (*VideoAssetGroupMaterialBinding, error) {
	if group == nil || group.GroupType != VideoAssetGroupTypeAIGC || group.Status != VideoAssetGroupStatusActive {
		return nil, ErrVideoAssetGroupBindingInvalid
	}
	return ensureActiveVideoAssetGroupMaterialBinding(group, materialLibraryID, libraryKey, channelID, provider, "")
}

func ensureActiveVideoAssetGroupMaterialBinding(group *VideoAssetGroup, materialLibraryID int, libraryKey string, channelID int, provider, upstreamGroupID string) (*VideoAssetGroupMaterialBinding, error) {
	libraryKey = strings.TrimSpace(libraryKey)
	provider = strings.TrimSpace(provider)
	upstreamGroupID = NormalizeVideoAssetGroupID(upstreamGroupID)
	if group == nil || group.ID <= 0 || materialLibraryID <= 0 || libraryKey == "" || channelID <= 0 ||
		provider == "" {
		return nil, ErrVideoAssetGroupBindingInvalid
	}
	var binding *VideoAssetGroupMaterialBinding
	err := DB.Transaction(func(tx *gorm.DB) error {
		candidate := VideoAssetGroupMaterialBinding{
			GroupID: group.ID, LibraryKey: libraryKey, MaterialLibraryID: materialLibraryID,
			ChannelID: channelID, Provider: provider,
			UpstreamGroupID: upstreamGroupID, Status: VideoAssetGroupBindingStatusActive,
			CreatedAt: common.GetTimestamp(), UpdatedAt: common.GetTimestamp(),
		}
		if upstreamGroupID == "" {
			// 本地组无需 RPC，先依靠唯一索引建行，避免并发首次创建时对空范围加锁。
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&candidate).Error; err != nil {
				return err
			}
		}
		var current VideoAssetGroupMaterialBinding
		result := lockForUpdate(tx).Where("group_id = ? and library_key = ?", group.ID, libraryKey).Limit(1).Find(&current)
		if result.Error != nil {
			return result.Error
		}
		now := common.GetTimestamp()
		if result.RowsAffected == 0 {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&candidate).Error; err != nil {
				return err
			}
			if err := lockForUpdate(tx).Where("group_id = ? and library_key = ?", group.ID, libraryKey).First(&current).Error; err != nil {
				return err
			}
		}
		// WARNING: 远端组的恢复必须走租约状态机，不能用旧主记录抹掉未知写入或待恢复状态。
		if upstreamGroupID != "" && current.Status != VideoAssetGroupBindingStatusActive {
			return ErrVideoAssetGroupBindingConflict
		}
		if current.Status == VideoAssetGroupBindingStatusActive && NormalizeVideoAssetGroupID(current.UpstreamGroupID) != upstreamGroupID &&
			NormalizeVideoAssetGroupID(current.UpstreamGroupID) != "" && upstreamGroupID != "" {
			return ErrVideoAssetGroupBindingConflict
		}
		if current.LeaseUntil > now && current.LeaseOwner != "" {
			return ErrVideoAssetGroupBindingConflict
		}
		// 普通本地组没有上游实体，允许纠正历史误登记的 ID；真实上游组之间仍禁止盲目覆盖。
		if upstreamGroupID == "" && NormalizeVideoAssetGroupID(current.UpstreamGroupID) == "" && current.Status == VideoAssetGroupBindingStatusActive &&
			current.MaterialLibraryID == materialLibraryID && current.ChannelID == channelID && current.Provider == provider {
			binding = &current
			return nil
		}
		if err := tx.Model(&VideoAssetGroupMaterialBinding{}).Where("id = ?", current.ID).Updates(map[string]any{
			"material_library_id": materialLibraryID, "channel_id": channelID,
			"provider": provider, "upstream_group_id": upstreamGroupID,
			"status": VideoAssetGroupBindingStatusActive, "lease_owner": "", "lease_until": 0,
			"create_started_at": 0, "error_code": "", "error": "",
			"binding_version": gorm.Expr("binding_version + ?", 1), "updated_at": now,
		}).Error; err != nil {
			return err
		}
		current.MaterialLibraryID = materialLibraryID
		current.ChannelID = channelID
		current.Provider = provider
		current.UpstreamGroupID = upstreamGroupID
		current.Status = VideoAssetGroupBindingStatusActive
		current.BindingVersion++
		binding = &current
		return nil
	})
	return binding, err
}

func ClaimVideoAssetGroupMaterialBinding(id, channelID, materialLibraryID int, provider, owner string, leaseUntil int64) (*VideoAssetGroupMaterialBinding, bool, error) {
	provider = strings.TrimSpace(provider)
	owner = strings.TrimSpace(owner)
	now := common.GetTimestamp()
	if id <= 0 || channelID <= 0 || materialLibraryID <= 0 || provider == "" || owner == "" || leaseUntil <= now {
		return nil, false, ErrVideoAssetGroupBindingInvalid
	}
	unknown := DB.Model(&VideoAssetGroupMaterialBinding{}).
		Where("id = ? and status = ? and lease_until <= ? and create_started_at > ?", id, VideoAssetGroupBindingStatusCreating, now, 0).
		Updates(map[string]any{
			"status": VideoAssetGroupBindingStatusUnknown, "error": "target group creation result is unknown",
			"lease_owner": "", "lease_until": 0, "binding_version": gorm.Expr("binding_version + ?", 1), "updated_at": now,
		})
	if unknown.Error != nil || unknown.RowsAffected == 1 {
		return nil, false, unknown.Error
	}
	result := DB.Model(&VideoAssetGroupMaterialBinding{}).
		Where("id = ? and lease_until <= ?", id, now).
		Where("status IN ? OR (status = ? AND (upstream_group_id = ? OR upstream_group_id IS NULL))",
			[]string{VideoAssetGroupBindingStatusCreating, VideoAssetGroupBindingStatusFailed, VideoAssetGroupBindingStatusStale}, VideoAssetGroupBindingStatusActive, "").
		Updates(map[string]any{
			"material_library_id": materialLibraryID, "channel_id": channelID, "provider": provider,
			"status": VideoAssetGroupBindingStatusCreating, "lease_owner": owner, "lease_until": leaseUntil,
			"create_started_at": 0, "error_code": "", "error": "", "updated_at": now,
		})
	if result.Error != nil || result.RowsAffected != 1 {
		return nil, false, result.Error
	}
	var binding VideoAssetGroupMaterialBinding
	if err := DB.First(&binding, id).Error; err != nil {
		return nil, false, err
	}
	return &binding, true, nil
}

// RecoverUnknownVideoAssetGroupMaterialBinding 重新开放无 ID 的建组机会，创建仍需抢占正常租约。
// 版本与原更新时间同时参与 CAS，旧请求不能覆盖已创建或已被其它节点接管的组。
func RecoverUnknownVideoAssetGroupMaterialBinding(binding *VideoAssetGroupMaterialBinding) (bool, error) {
	if binding == nil || binding.ID <= 0 || binding.Status != VideoAssetGroupBindingStatusUnknown {
		return false, ErrVideoAssetGroupBindingInvalid
	}
	if strings.TrimSpace(binding.UpstreamGroupID) != "" {
		return false, nil
	}
	now := common.GetTimestamp()
	result := DB.Model(&VideoAssetGroupMaterialBinding{}).
		Where("id = ? and status = ? and binding_version = ? and updated_at = ? and upstream_group_id = ? and lease_until <= ?",
			binding.ID, VideoAssetGroupBindingStatusUnknown, binding.BindingVersion, binding.UpdatedAt, "", now).
		Updates(map[string]any{
			"status": VideoAssetGroupBindingStatusStale, "create_started_at": 0,
			"lease_owner": "", "lease_until": 0,
			"binding_version": gorm.Expr("binding_version + ?", 1), "updated_at": now,
		})
	return result.RowsAffected == 1, result.Error
}

func MarkVideoAssetGroupMaterialBindingCreateStarted(id int, owner string) (bool, error) {
	owner = strings.TrimSpace(owner)
	if id <= 0 || owner == "" {
		return false, ErrVideoAssetGroupBindingInvalid
	}
	now := common.GetTimestamp()
	result := DB.Model(&VideoAssetGroupMaterialBinding{}).
		Where("id = ? and status = ? and lease_owner = ? and lease_until > ?", id, VideoAssetGroupBindingStatusCreating, owner, now).
		Updates(map[string]any{"create_started_at": now, "updated_at": now})
	if result.Error != nil || result.RowsAffected == 1 {
		return result.RowsAffected == 1, result.Error
	}
	var current VideoAssetGroupMaterialBinding
	if err := DB.First(&current, id).Error; err != nil {
		return false, err
	}
	return current.Status == VideoAssetGroupBindingStatusCreating && current.LeaseOwner == owner &&
		current.LeaseUntil > now && current.CreateStartedAt > 0, nil
}

func CompleteVideoAssetGroupMaterialBinding(id int, owner, upstreamGroupID string) (bool, error) {
	owner = strings.TrimSpace(owner)
	upstreamGroupID = NormalizeVideoAssetGroupID(upstreamGroupID)
	if id <= 0 || owner == "" || upstreamGroupID == "" {
		return false, ErrVideoAssetGroupBindingInvalid
	}
	result := DB.Model(&VideoAssetGroupMaterialBinding{}).
		Where("id = ? and status = ? and lease_owner = ?", id, VideoAssetGroupBindingStatusCreating, owner).
		Updates(map[string]any{
			"upstream_group_id": upstreamGroupID, "status": VideoAssetGroupBindingStatusActive,
			"lease_owner": "", "lease_until": 0, "create_started_at": 0, "error_code": "", "error": "",
			"binding_version": gorm.Expr("binding_version + ?", 1), "updated_at": common.GetTimestamp(),
		})
	if result.Error != nil || result.RowsAffected == 1 {
		return result.RowsAffected == 1, result.Error
	}
	var current VideoAssetGroupMaterialBinding
	if err := DB.First(&current, id).Error; err != nil {
		return false, err
	}
	return current.Status == VideoAssetGroupBindingStatusActive && current.LeaseOwner == "" &&
		NormalizeVideoAssetGroupID(current.UpstreamGroupID) == upstreamGroupID, nil
}

func UpdateActiveVideoAssetGroupMaterialBinding(groupID int, libraryKey, expectedGroupID, replacementGroupID string) (bool, error) {
	libraryKey = strings.TrimSpace(libraryKey)
	expectedGroupID = NormalizeVideoAssetGroupID(expectedGroupID)
	replacementGroupID = NormalizeVideoAssetGroupID(replacementGroupID)
	if groupID <= 0 || libraryKey == "" || expectedGroupID == "" || replacementGroupID == "" {
		return false, ErrVideoAssetGroupBindingInvalid
	}
	result := DB.Model(&VideoAssetGroupMaterialBinding{}).
		Where("group_id = ? and library_key = ? and upstream_group_id = ? and status = ?", groupID, libraryKey, expectedGroupID, VideoAssetGroupBindingStatusActive).
		Updates(map[string]any{
			"upstream_group_id": replacementGroupID, "binding_version": gorm.Expr("binding_version + ?", 1),
			"updated_at": common.GetTimestamp(),
		})
	if result.Error != nil || result.RowsAffected == 1 {
		return result.RowsAffected == 1, result.Error
	}
	// CAS 期间可能已有其它请求完成同一个换绑；目标状态已落库时按幂等成功处理。
	current, found, err := GetVideoAssetGroupMaterialBinding(groupID, libraryKey)
	if err != nil || !found || current == nil {
		return false, err
	}
	return current.Status == VideoAssetGroupBindingStatusActive &&
		NormalizeVideoAssetGroupID(current.UpstreamGroupID) == replacementGroupID, nil
}

func FailVideoAssetGroupMaterialBinding(id int, owner, status, code, message string) (bool, error) {
	owner = strings.TrimSpace(owner)
	if id <= 0 || owner == "" || (status != VideoAssetGroupBindingStatusFailed && status != VideoAssetGroupBindingStatusUnknown) {
		return false, ErrVideoAssetGroupBindingInvalid
	}
	result := DB.Model(&VideoAssetGroupMaterialBinding{}).
		Where("id = ? and status = ? and lease_owner = ?", id, VideoAssetGroupBindingStatusCreating, owner).
		Updates(map[string]any{
			"status": status, "error_code": strings.TrimSpace(code), "error": strings.TrimSpace(message),
			"lease_owner": "", "lease_until": 0, "binding_version": gorm.Expr("binding_version + ?", 1),
			"updated_at": common.GetTimestamp(),
		})
	return result.RowsAffected == 1, result.Error
}
