package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm/clause"
)

const (
	SeedancePublicAssetStatusVerifying = "verifying"
	SeedancePublicAssetStatusActive    = "active"
	SeedancePublicAssetStatusInvalid   = "invalid"
	SeedancePublicAssetStatusError     = "error"
)

var ErrSeedancePublicAssetInvalid = errors.New("invalid seedance public asset")

// SeedancePublicAsset 保存经目标素材库确认可访问的官方公共素材。
// 它不属于任何用户或 Token，也不参与私有素材的管理、迁移和容量回收。
type SeedancePublicAsset struct {
	ID                     int    `json:"-" gorm:"primaryKey"`
	MaterialLibraryID      int    `json:"-" gorm:"not null;uniqueIndex:idx_seedance_public_assets_scope,priority:1"`
	Provider               string `json:"-" gorm:"type:varchar(64);not null"`
	UpstreamAssetID        string `json:"-" gorm:"type:varchar(128);not null;uniqueIndex:idx_seedance_public_assets_scope,priority:2"`
	UpstreamGroupID        string `json:"-" gorm:"type:varchar(128)"`
	Status                 string `json:"-" gorm:"type:varchar(16);not null"`
	LastVerifiedAt         int64  `json:"-" gorm:"bigint;not null;default:0"`
	ValidationExpiresAt    int64  `json:"-" gorm:"bigint;not null;default:0"`
	LastUsedAt             int64  `json:"-" gorm:"bigint;not null;default:0"`
	VerificationLeaseOwner string `json:"-" gorm:"type:varchar(128)"`
	VerificationLeaseUntil int64  `json:"-" gorm:"bigint;not null;default:0"`
	CreatedAt              int64  `json:"-" gorm:"bigint"`
	UpdatedAt              int64  `json:"-" gorm:"bigint"`
}

func NormalizeSeedancePublicAssetID(value string) string {
	value = NormalizeVideoAssetID(value)
	if len(value) <= len("asset-") || len(value) > 128 || !strings.HasPrefix(value, "asset-") {
		return ""
	}
	for _, char := range value[len("asset-"):] {
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '-' {
			continue
		}
		return ""
	}
	return value
}

func GetSeedancePublicAsset(materialLibraryID int, upstreamAssetID string) (*SeedancePublicAsset, bool, error) {
	upstreamAssetID = NormalizeSeedancePublicAssetID(upstreamAssetID)
	if materialLibraryID <= 0 || upstreamAssetID == "" {
		return nil, false, nil
	}
	var asset SeedancePublicAsset
	result := DB.Where("material_library_id = ? and upstream_asset_id = ?", materialLibraryID, upstreamAssetID).
		Limit(1).Find(&asset)
	if result.Error != nil {
		return nil, false, result.Error
	}
	return &asset, result.RowsAffected == 1, nil
}

// ClaimSeedancePublicAssetVerification 抢占首次验证或过期复核租约。
// 有效缓存和尚未到期的失败缓存不会被重复请求上游。
func ClaimSeedancePublicAssetVerification(materialLibraryID int, provider, upstreamAssetID, owner string, leaseUntil int64) (*SeedancePublicAsset, bool, error) {
	provider = strings.TrimSpace(provider)
	upstreamAssetID = NormalizeSeedancePublicAssetID(upstreamAssetID)
	owner = strings.TrimSpace(owner)
	now := common.GetTimestamp()
	if materialLibraryID <= 0 || provider == "" || upstreamAssetID == "" || owner == "" || leaseUntil <= now {
		return nil, false, ErrSeedancePublicAssetInvalid
	}
	candidate := &SeedancePublicAsset{
		MaterialLibraryID:      materialLibraryID,
		Provider:               provider,
		UpstreamAssetID:        upstreamAssetID,
		Status:                 SeedancePublicAssetStatusVerifying,
		VerificationLeaseOwner: owner,
		VerificationLeaseUntil: leaseUntil,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	created := DB.Clauses(clause.OnConflict{DoNothing: true}).Create(candidate)
	if created.Error != nil {
		return nil, false, created.Error
	}
	if created.RowsAffected == 1 {
		current, found, err := GetSeedancePublicAsset(materialLibraryID, upstreamAssetID)
		if err != nil || !found {
			return current, false, err
		}
		claimed := current.Status == SeedancePublicAssetStatusVerifying &&
			current.VerificationLeaseOwner == owner && current.VerificationLeaseUntil == leaseUntil
		if claimed {
			return current, true, nil
		}
	}

	claimed := DB.Model(&SeedancePublicAsset{}).
		Where("material_library_id = ? and upstream_asset_id = ?", materialLibraryID, upstreamAssetID).
		Where("validation_expires_at <= ? and verification_lease_until <= ?", now, now).
		Updates(map[string]any{
			"provider":                 provider,
			"status":                   SeedancePublicAssetStatusVerifying,
			"verification_lease_owner": owner,
			"verification_lease_until": leaseUntil,
			"updated_at":               now,
		})
	if claimed.Error != nil {
		return nil, false, claimed.Error
	}
	asset, found, err := GetSeedancePublicAsset(materialLibraryID, upstreamAssetID)
	if err != nil || !found {
		return asset, false, err
	}
	return asset, claimed.RowsAffected == 1, nil
}

func CompleteSeedancePublicAssetVerification(id int, owner, upstreamGroupID string, expiresAt int64) (bool, error) {
	owner = strings.TrimSpace(owner)
	if id <= 0 || owner == "" || expiresAt <= common.GetTimestamp() {
		return false, ErrSeedancePublicAssetInvalid
	}
	now := common.GetTimestamp()
	result := DB.Model(&SeedancePublicAsset{}).
		Where("id = ? and status = ? and verification_lease_owner = ? and verification_lease_until > ?", id, SeedancePublicAssetStatusVerifying, owner, now).
		Updates(map[string]any{
			"upstream_group_id":        strings.TrimSpace(upstreamGroupID),
			"status":                   SeedancePublicAssetStatusActive,
			"last_verified_at":         now,
			"validation_expires_at":    expiresAt,
			"last_used_at":             now,
			"verification_lease_owner": "",
			"verification_lease_until": 0,
			"updated_at":               now,
		})
	return result.RowsAffected == 1, result.Error
}

func FailSeedancePublicAssetVerification(id int, owner, status string, retryAt int64) (bool, error) {
	owner = strings.TrimSpace(owner)
	if id <= 0 || owner == "" || retryAt <= common.GetTimestamp() || (status != SeedancePublicAssetStatusInvalid && status != SeedancePublicAssetStatusError) {
		return false, ErrSeedancePublicAssetInvalid
	}
	now := common.GetTimestamp()
	result := DB.Model(&SeedancePublicAsset{}).
		Where("id = ? and status = ? and verification_lease_owner = ?", id, SeedancePublicAssetStatusVerifying, owner).
		Updates(map[string]any{
			"status":                   status,
			"validation_expires_at":    retryAt,
			"verification_lease_owner": "",
			"verification_lease_until": 0,
			"updated_at":               now,
		})
	return result.RowsAffected == 1, result.Error
}

// TouchSeedancePublicAsset 每天最多写一次使用时间，避免热门公共素材制造写放大。
func TouchSeedancePublicAsset(id int, now int64) error {
	if id <= 0 || now <= 0 {
		return ErrSeedancePublicAssetInvalid
	}
	return DB.Model(&SeedancePublicAsset{}).
		Where("id = ? and status = ? and last_used_at < ?", id, SeedancePublicAssetStatusActive, now-86400).
		Updates(map[string]any{"last_used_at": now, "updated_at": now}).Error
}

// IsKnownPrivateVideoAssetID 防止把平台已经登记的私有公开 ID 或上游 ID
// 误判为官方公共素材。查询只使用现有唯一索引和上游 ID 索引。
func IsKnownPrivateVideoAssetID(assetID string) (bool, error) {
	assetID = NormalizeVideoAssetID(assetID)
	if assetID == "" {
		return false, nil
	}
	checks := []struct {
		model  any
		column string
	}{
		{model: &VideoAsset{}, column: "public_asset_id"},
		{model: &VideoAsset{}, column: "upstream_asset_id"},
		{model: &VideoAssetBinding{}, column: "upstream_asset_id"},
	}
	for _, check := range checks {
		var row struct {
			ID int `gorm:"column:id"`
		}
		result := DB.Model(check.model).Select("id").Where(check.column+" = ?", assetID).Limit(1).Find(&row)
		if result.Error != nil {
			return false, result.Error
		}
		if result.RowsAffected == 1 {
			return true, nil
		}
	}
	return false, nil
}
