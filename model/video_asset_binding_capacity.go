package model

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var errVideoAssetCapacityClaimChanged = errors.New("video asset capacity claim changed")

type VideoAssetCapacityResourceClaim struct {
	LibraryKey       string
	Provider         string
	UpstreamAssetID  string
	PrimaryAssetIDs  []int
	CachedBindingIDs []int
}

// FindOldestEvictableVideoAssetBinding 返回物理素材库中最冷的非主绑定快照。
// 共享同一上游 ID 的全部引用都已冷却时，该物理资源仍可被选择。
func FindOldestEvictableVideoAssetBinding(ctx context.Context, libraryKey string, channelIDs []int, provider string, protectedAfter int64) (*VideoAssetBinding, bool, error) {
	libraryKey = strings.TrimSpace(libraryKey)
	provider = strings.TrimSpace(provider)
	if libraryKey == "" || len(channelIDs) == 0 || provider == "" {
		return nil, false, gorm.ErrInvalidData
	}
	now := common.GetTimestamp()
	hotBinding := DB.WithContext(ctx).Table("video_asset_bindings AS hot_binding").
		Select("1").
		Where("hot_binding.library_key = video_asset_bindings.library_key").
		Where("hot_binding.provider = video_asset_bindings.provider").
		Where("hot_binding.upstream_asset_id = video_asset_bindings.upstream_asset_id").
		Where("hot_binding.status = ?", VideoAssetBindingStatusActive).
		Where("(hot_binding.last_used_at >= ? OR hot_binding.binding_lease_until > ?)", protectedAfter, now)
	blockedBinding := DB.WithContext(ctx).Table("video_asset_bindings AS blocked_binding").
		Select("1").
		Where("blocked_binding.library_key = video_asset_bindings.library_key").
		Where("blocked_binding.provider = video_asset_bindings.provider").
		Where("blocked_binding.upstream_asset_id = video_asset_bindings.upstream_asset_id").
		Where("blocked_binding.status NOT IN ?", []string{
			VideoAssetBindingStatusActive, VideoAssetBindingStatusFailed, VideoAssetBindingStatusStale,
		})
	hotPrimary := DB.WithContext(ctx).Table("video_assets AS hot_primary").
		Select("1").
		Where("hot_primary.channel_id IN ?", channelIDs).
		Where("(hot_primary.material_library_key = video_asset_bindings.library_key OR hot_primary.material_library_key = ?)", "").
		Where("hot_primary.provider = video_asset_bindings.provider").
		Where("hot_primary.upstream_asset_id = video_asset_bindings.upstream_asset_id").
		Where("hot_primary.status = ? and hot_primary.deleted_at = ?", VideoAssetStatusCompleted, 0).
		Where("(hot_primary.last_used_at >= ? OR hot_primary.repair_lease_until > ?)", protectedAfter, now)
	blockedPrimary := DB.WithContext(ctx).Table("video_assets AS blocked_primary").
		Select("1").
		Where("blocked_primary.channel_id IN ?", channelIDs).
		Where("(blocked_primary.material_library_key = video_asset_bindings.library_key OR blocked_primary.material_library_key = ?)", "").
		Where("blocked_primary.provider = video_asset_bindings.provider").
		Where("blocked_primary.upstream_asset_id = video_asset_bindings.upstream_asset_id").
		Where("blocked_primary.deleted_at = ?", 0).
		Where("blocked_primary.status NOT IN ?", []string{
			VideoAssetStatusCompleted, "failed", VideoAssetStatusStale,
			VideoAssetStatusRepairFailed, VideoAssetStatusRepairUnknown, VideoAssetStatusDeleted,
		})
	var binding VideoAssetBinding
	query := DB.WithContext(ctx).
		Where("library_key = ? and provider = ? and is_primary = ? and status = ?", libraryKey, provider, false, VideoAssetBindingStatusActive).
		Where("upstream_asset_id <> ? and binding_lease_until <= ? and last_used_at < ?", "", now, protectedAfter)
	result := query.
		Where("NOT EXISTS (?)", hotBinding).
		Where("NOT EXISTS (?)", hotPrimary).
		Where("NOT EXISTS (?)", blockedBinding).
		Where("NOT EXISTS (?)", blockedPrimary).
		Order("last_used_at asc, id asc").Limit(1).Find(&binding)
	if result.Error != nil {
		return nil, false, result.Error
	}
	return &binding, result.RowsAffected == 1, nil
}

// ClaimVideoAssetCapacityResource 原子声明一个物理上游素材的全部本地引用。
func ClaimVideoAssetCapacityResource(ctx context.Context, libraryKey string, channelIDs []int, provider, upstreamAssetID string, protectedAfter int64) (*VideoAssetCapacityResourceClaim, bool, error) {
	libraryKey = strings.TrimSpace(libraryKey)
	provider = strings.TrimSpace(provider)
	upstreamAssetID = NormalizeVideoAssetID(upstreamAssetID)
	if libraryKey == "" || len(channelIDs) == 0 || provider == "" || upstreamAssetID == "" {
		return nil, false, gorm.ErrInvalidData
	}
	claim := &VideoAssetCapacityResourceClaim{
		LibraryKey: libraryKey, Provider: provider, UpstreamAssetID: upstreamAssetID,
	}
	claimed := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := common.GetTimestamp()
		var primaries []VideoAsset
		if err := lockForUpdate(tx).
			Select("id", "status", "last_used_at", "repair_lease_until").
			Where("channel_id IN ? and provider = ? and upstream_asset_id = ? and deleted_at = ?", channelIDs, provider, upstreamAssetID, 0).
			Where("(material_library_key = ? OR material_library_key = ?)", libraryKey, "").
			Find(&primaries).Error; err != nil {
			return err
		}
		var bindings []VideoAssetBinding
		if err := lockForUpdate(tx).
			Select("id", "status", "last_used_at", "binding_lease_until").
			Where("library_key = ? and provider = ? and upstream_asset_id = ?", libraryKey, provider, upstreamAssetID).
			Find(&bindings).Error; err != nil {
			return err
		}
		if len(primaries) == 0 && len(bindings) == 0 {
			return nil
		}
		for _, primary := range primaries {
			switch primary.Status {
			case VideoAssetStatusCompleted:
			case "failed", VideoAssetStatusStale, VideoAssetStatusRepairFailed, VideoAssetStatusRepairUnknown, VideoAssetStatusDeleted:
				continue
			default:
				return nil
			}
			if primary.LastUsedAt >= protectedAfter || primary.RepairLeaseUntil > now {
				return nil
			}
			claim.PrimaryAssetIDs = append(claim.PrimaryAssetIDs, primary.ID)
		}
		for _, binding := range bindings {
			switch binding.Status {
			case VideoAssetBindingStatusActive:
			case VideoAssetBindingStatusFailed, VideoAssetBindingStatusStale:
				continue
			default:
				return nil
			}
			if binding.LastUsedAt >= protectedAfter || binding.BindingLeaseUntil > now {
				return nil
			}
			claim.CachedBindingIDs = append(claim.CachedBindingIDs, binding.ID)
		}
		if len(claim.PrimaryAssetIDs) > 0 {
			result := tx.Model(&VideoAsset{}).
				Where("id IN ? and status = ? and deleted_at = ? and last_used_at < ? and repair_lease_until <= ?",
					claim.PrimaryAssetIDs, VideoAssetStatusCompleted, 0, protectedAfter, now).
				Updates(map[string]any{
					"status": VideoAssetStatusDeleting, "error": "", "next_poll_at": 0,
					"updated_at": now,
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != int64(len(claim.PrimaryAssetIDs)) {
				return errVideoAssetCapacityClaimChanged
			}
		}
		if len(claim.CachedBindingIDs) > 0 {
			result := tx.Model(&VideoAssetBinding{}).
				Where("id IN ? and status = ? and last_used_at < ? and binding_lease_until <= ?",
					claim.CachedBindingIDs, VideoAssetBindingStatusActive, protectedAfter, now).
				Updates(map[string]any{
					"status": VideoAssetBindingStatusDeleting, "error_code": "", "error": "",
					"binding_version": gorm.Expr("binding_version + ?", 1), "updated_at": now,
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != int64(len(claim.CachedBindingIDs)) {
				return errVideoAssetCapacityClaimChanged
			}
		}
		claimed = len(claim.PrimaryAssetIDs) > 0 || len(claim.CachedBindingIDs) > 0
		return nil
	})
	if errors.Is(err, errVideoAssetCapacityClaimChanged) {
		return claim, false, nil
	}
	return claim, claimed, err
}

func CompleteVideoAssetCapacityResource(claim *VideoAssetCapacityResourceClaim) error {
	if claim == nil || NormalizeVideoAssetID(claim.UpstreamAssetID) == "" {
		return gorm.ErrInvalidData
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		now := common.GetTimestamp()
		if len(claim.PrimaryAssetIDs) > 0 {
			result := tx.Model(&VideoAsset{}).
				Where("id IN ? and upstream_asset_id = ? and status = ?", claim.PrimaryAssetIDs, claim.UpstreamAssetID, VideoAssetStatusDeleting).
				Updates(map[string]any{
					"status": VideoAssetStatusStale, "error": "upstream asset evicted for capacity recovery",
					"next_poll_at": 0, "updated_at": now,
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != int64(len(claim.PrimaryAssetIDs)) {
				return gorm.ErrRecordNotFound
			}
		}
		if len(claim.CachedBindingIDs) > 0 {
			result := tx.Model(&VideoAssetBinding{}).
				Where("id IN ? and upstream_asset_id = ? and status = ?", claim.CachedBindingIDs, claim.UpstreamAssetID, VideoAssetBindingStatusDeleting).
				Updates(map[string]any{
					"status": VideoAssetBindingStatusStale, "error": "upstream asset evicted for capacity recovery",
					"upstream_record_id": "", "upstream_asset_id": "", "upstream_asset_url": "", "raw_response": "",
					"binding_version": gorm.Expr("binding_version + ?", 1), "last_verified_at": now,
					"next_poll_at": 0, "updated_at": now,
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != int64(len(claim.CachedBindingIDs)) {
				return gorm.ErrRecordNotFound
			}
		}
		return nil
	})
}

func RestoreVideoAssetCapacityResource(claim *VideoAssetCapacityResourceClaim, message string, outcomeUnknown bool) error {
	if claim == nil || NormalizeVideoAssetID(claim.UpstreamAssetID) == "" {
		return gorm.ErrInvalidData
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		now := common.GetTimestamp()
		if len(claim.PrimaryAssetIDs) > 0 {
			updates := map[string]any{"error": strings.TrimSpace(message), "updated_at": now}
			if !outcomeUnknown {
				updates["status"] = VideoAssetStatusCompleted
			}
			result := tx.Model(&VideoAsset{}).
				Where("id IN ? and upstream_asset_id = ? and status = ?", claim.PrimaryAssetIDs, claim.UpstreamAssetID, VideoAssetStatusDeleting).
				Updates(updates)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != int64(len(claim.PrimaryAssetIDs)) {
				return gorm.ErrRecordNotFound
			}
		}
		if len(claim.CachedBindingIDs) > 0 {
			status := VideoAssetBindingStatusActive
			if outcomeUnknown {
				status = VideoAssetBindingStatusUnknown
			}
			result := tx.Model(&VideoAssetBinding{}).
				Where("id IN ? and upstream_asset_id = ? and status = ?", claim.CachedBindingIDs, claim.UpstreamAssetID, VideoAssetBindingStatusDeleting).
				Updates(map[string]any{
					"status": status, "error": strings.TrimSpace(message),
					"binding_version": gorm.Expr("binding_version + ?", 1), "updated_at": now,
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != int64(len(claim.CachedBindingIDs)) {
				return gorm.ErrRecordNotFound
			}
		}
		return nil
	})
}
