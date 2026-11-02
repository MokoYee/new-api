package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const (
	VideoAssetFallbackGroupStatusCreating = "creating"
	VideoAssetFallbackGroupStatusActive   = "active"
	VideoAssetFallbackGroupStatusFailed   = "failed"
	VideoAssetFallbackGroupStatusUnknown  = "unknown"
)

var ErrVideoAssetFallbackGroupInvalid = errors.New("invalid video asset fallback group")

// VideoAssetFallbackGroup 保存上游要求素材必须归组时的平台内部兜底组。
// 该表不属于公开素材组列表，TokenID 和物理素材库哈希共同构成复用边界。
type VideoAssetFallbackGroup struct {
	ID               int    `json:"-" gorm:"primaryKey"`
	TokenID          int    `json:"-" gorm:"not null;uniqueIndex:idx_video_asset_fallback_scope,priority:1;index"`
	Provider         string `json:"-" gorm:"type:varchar(64);not null;uniqueIndex:idx_video_asset_fallback_scope,priority:2"`
	LibraryKey       string `json:"-" gorm:"type:varchar(128);not null;uniqueIndex:idx_video_asset_fallback_scope,priority:3"`
	ChannelID        int    `json:"-" gorm:"not null;index"`
	UpstreamGroupID  string `json:"-" gorm:"type:varchar(128);index"`
	Status           string `json:"-" gorm:"type:varchar(16);not null;index"`
	Error            string `json:"-" gorm:"type:text"`
	CreateLeaseOwner string `json:"-" gorm:"type:varchar(128)"`
	CreateLeaseUntil int64  `json:"-" gorm:"bigint;not null;default:0;index"`
	CreatedAt        int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt        int64  `json:"updated_at" gorm:"bigint"`
}

// GetVideoAssetFallbackGroup 按 Token、适配器和物理素材库查询内部映射。
func GetVideoAssetFallbackGroup(tokenID int, provider, libraryKey string) (*VideoAssetFallbackGroup, bool, error) {
	provider = strings.TrimSpace(provider)
	libraryKey = strings.TrimSpace(libraryKey)
	if tokenID <= 0 || provider == "" || libraryKey == "" {
		return nil, false, nil
	}
	var group VideoAssetFallbackGroup
	result := DB.Where("token_id = ? and provider = ? and library_key = ?", tokenID, provider, libraryKey).
		Limit(1).Find(&group)
	if result.Error != nil {
		return nil, false, result.Error
	}
	return &group, result.RowsAffected == 1, nil
}

// InsertVideoAssetFallbackGroup 插入唯一作用域的兜底组占位。
func InsertVideoAssetFallbackGroup(group *VideoAssetFallbackGroup) error {
	if group == nil || group.TokenID <= 0 || strings.TrimSpace(group.Provider) == "" || strings.TrimSpace(group.LibraryKey) == "" || group.ChannelID <= 0 {
		return ErrVideoAssetFallbackGroupInvalid
	}
	if group.Status == "" {
		group.Status = VideoAssetFallbackGroupStatusCreating
	}
	now := common.GetTimestamp()
	if group.CreatedAt == 0 {
		group.CreatedAt = now
	}
	group.UpdatedAt = now
	return DB.Create(group).Error
}

// ClaimVideoAssetFallbackGroupCreation 抢占内部组创建租约。
// 只有 creating/failed 且租约已过期的记录可以被接管，unknown 必须先执行显式恢复。
func ClaimVideoAssetFallbackGroupCreation(id int, owner string, leaseUntil int64) (*VideoAssetFallbackGroup, bool, error) {
	owner = strings.TrimSpace(owner)
	if id <= 0 || owner == "" || leaseUntil <= common.GetTimestamp() {
		return nil, false, ErrVideoAssetFallbackGroupInvalid
	}
	now := common.GetTimestamp()
	// 过期持有者可能已完成上游写入；先记录未知状态，再由恢复流程决定是否重新创建。
	unknown := DB.Model(&VideoAssetFallbackGroup{}).
		Where("id = ? and status = ? and create_lease_owner <> ? and create_lease_until <= ?", id, VideoAssetFallbackGroupStatusCreating, "", now).
		Updates(map[string]any{
			"status": VideoAssetFallbackGroupStatusUnknown, "error": "fallback asset group creation result is unknown",
			"create_lease_owner": "", "create_lease_until": 0, "updated_at": now,
		})
	if unknown.Error != nil || unknown.RowsAffected == 1 {
		return nil, false, unknown.Error
	}
	result := DB.Model(&VideoAssetFallbackGroup{}).
		Where("id = ? and status IN ? and create_lease_until <= ?", id, []string{VideoAssetFallbackGroupStatusCreating, VideoAssetFallbackGroupStatusFailed}, now).
		Updates(map[string]any{
			"status":             VideoAssetFallbackGroupStatusCreating,
			"error":              "",
			"create_lease_owner": owner,
			"create_lease_until": leaseUntil,
			"updated_at":         now,
		})
	if result.Error != nil || result.RowsAffected != 1 {
		return nil, false, result.Error
	}
	var group VideoAssetFallbackGroup
	if err := DB.Where("id = ?", id).First(&group).Error; err != nil {
		return nil, false, err
	}
	return &group, true, nil
}

// RecoverUnknownVideoAssetFallbackGroup 恢复同一 Token、同一素材库的内部组占位。
// WARNING: 无上游 ID 时只能重新创建，不能确认前次请求是否留下了不可追踪的上游组。
func RecoverUnknownVideoAssetFallbackGroup(group *VideoAssetFallbackGroup) (bool, error) {
	if group == nil || group.ID <= 0 || group.Status != VideoAssetFallbackGroupStatusUnknown {
		return false, ErrVideoAssetFallbackGroupInvalid
	}
	if strings.TrimSpace(group.UpstreamGroupID) != "" {
		return false, nil
	}
	now := common.GetTimestamp()
	result := DB.Model(&VideoAssetFallbackGroup{}).
		Where("id = ? and status = ? and updated_at = ? and upstream_group_id = ? and create_lease_until <= ?",
			group.ID, VideoAssetFallbackGroupStatusUnknown, group.UpdatedAt, "", now).
		Updates(map[string]any{
			"status": VideoAssetFallbackGroupStatusFailed, "create_lease_owner": "", "create_lease_until": 0, "updated_at": now,
		})
	return result.RowsAffected == 1, result.Error
}

// CompleteVideoAssetFallbackGroupCreation 完成内部组绑定，清理创建租约。
func CompleteVideoAssetFallbackGroupCreation(id int, owner string, channelID int, upstreamGroupID string) (bool, error) {
	owner = strings.TrimSpace(owner)
	upstreamGroupID = strings.TrimSpace(upstreamGroupID)
	if id <= 0 || owner == "" || channelID <= 0 || upstreamGroupID == "" {
		return false, ErrVideoAssetFallbackGroupInvalid
	}
	result := DB.Model(&VideoAssetFallbackGroup{}).
		Where("id = ? and status = ? and create_lease_owner = ?", id, VideoAssetFallbackGroupStatusCreating, owner).
		Updates(map[string]any{
			"channel_id":         channelID,
			"upstream_group_id":  upstreamGroupID,
			"status":             VideoAssetFallbackGroupStatusActive,
			"error":              "",
			"create_lease_owner": "",
			"create_lease_until": 0,
			"updated_at":         common.GetTimestamp(),
		})
	return result.RowsAffected == 1, result.Error
}

// FailVideoAssetFallbackGroupCreation 记录已确认失败或结果未知的创建结果。
func FailVideoAssetFallbackGroupCreation(id int, owner, status, message string) (bool, error) {
	owner = strings.TrimSpace(owner)
	status = strings.TrimSpace(status)
	if id <= 0 || owner == "" || (status != VideoAssetFallbackGroupStatusFailed && status != VideoAssetFallbackGroupStatusUnknown) {
		return false, ErrVideoAssetFallbackGroupInvalid
	}
	result := DB.Model(&VideoAssetFallbackGroup{}).
		Where("id = ? and status = ? and create_lease_owner = ?", id, VideoAssetFallbackGroupStatusCreating, owner).
		Updates(map[string]any{
			"status":             status,
			"error":              strings.TrimSpace(message),
			"create_lease_owner": "",
			"create_lease_until": 0,
			"updated_at":         common.GetTimestamp(),
		})
	return result.RowsAffected == 1, result.Error
}

// IsVideoAssetFallbackGroup 判断上游组是否属于平台内部持久化兜底组。
func IsVideoAssetFallbackGroup(tokenID int, provider, upstreamGroupID string) (bool, error) {
	provider = strings.TrimSpace(provider)
	upstreamGroupID = strings.TrimSpace(upstreamGroupID)
	if tokenID <= 0 || provider == "" || upstreamGroupID == "" {
		return false, nil
	}
	var count int64
	err := DB.Model(&VideoAssetFallbackGroup{}).
		Where("token_id = ? and provider = ? and upstream_group_id = ? and status = ?", tokenID, provider, upstreamGroupID, VideoAssetFallbackGroupStatusActive).
		Count(&count).Error
	return count > 0, err
}
