package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	MaterialLibraryStatusActive = "active"
)

var (
	ErrMaterialLibraryInvalid  = errors.New("invalid material library")
	ErrMaterialLibraryConflict = errors.New("material library compatibility conflict")
)

// MaterialLibrary 是渠道与上游素材命名空间之间的稳定边界。
// IdentityHash 和 CompatibilityHash 都是无密钥明文的哈希，禁止保存凭证原文。
type MaterialLibrary struct {
	ID                int    `json:"-" gorm:"primaryKey"`
	IdentityHash      string `json:"-" gorm:"type:varchar(64);not null;uniqueIndex"`
	CompatibilityHash string `json:"-" gorm:"type:varchar(64);not null;index"`
	Provider          string `json:"-" gorm:"type:varchar(64);not null;index"`
	Status            string `json:"-" gorm:"type:varchar(16);not null;index"`
	ChannelID         int    `json:"-" gorm:"not null;default:0;index"`
	CreatedAt         int64  `json:"-" gorm:"bigint"`
	UpdatedAt         int64  `json:"-" gorm:"bigint"`
}

// EnsureMaterialLibrary 幂等登记渠道级素材库身份。
func EnsureMaterialLibrary(identityHash, compatibilityHash, provider string, channelID int) (*MaterialLibrary, error) {
	identityHash = strings.TrimSpace(identityHash)
	compatibilityHash = strings.TrimSpace(compatibilityHash)
	provider = strings.TrimSpace(provider)
	if len(identityHash) != 64 || len(compatibilityHash) != 64 || provider == "" || channelID <= 0 {
		return nil, ErrMaterialLibraryInvalid
	}

	var library *MaterialLibrary
	err := DB.Transaction(func(tx *gorm.DB) error {
		var current MaterialLibrary
		result := lockForUpdate(tx).Where("identity_hash = ?", identityHash).Limit(1).Find(&current)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			now := common.GetTimestamp()
			candidate := MaterialLibrary{
				IdentityHash: identityHash, CompatibilityHash: compatibilityHash,
				Provider: provider, Status: MaterialLibraryStatusActive,
				ChannelID: channelID, CreatedAt: now, UpdatedAt: now,
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&candidate).Error; err != nil {
				return err
			}
			if err := lockForUpdate(tx).Where("identity_hash = ?", identityHash).First(&current).Error; err != nil {
				return err
			}
		}
		if current.Provider != provider || current.CompatibilityHash != compatibilityHash || current.ChannelID != channelID {
			return ErrMaterialLibraryConflict
		}
		updates := map[string]any{}
		if current.Status != MaterialLibraryStatusActive {
			updates["status"] = MaterialLibraryStatusActive
			current.Status = MaterialLibraryStatusActive
		}
		if len(updates) > 0 {
			updates["updated_at"] = common.GetTimestamp()
			if err := tx.Model(&MaterialLibrary{}).Where("id = ?", current.ID).Updates(updates).Error; err != nil {
				return err
			}
		}
		library = &current
		return nil
	})
	return library, err
}
