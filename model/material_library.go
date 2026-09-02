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

// MaterialLibrary 是多个渠道共享的上游素材命名空间稳定边界。
// IdentityHash 和 CompatibilityHash 都是无密钥明文的哈希，禁止保存凭证原文。
type MaterialLibrary struct {
	ID                int    `json:"-" gorm:"primaryKey"`
	IdentityHash      string `json:"-" gorm:"type:varchar(64);not null;uniqueIndex"`
	CompatibilityHash string `json:"-" gorm:"type:varchar(64);not null;index"`
	Provider          string `json:"-" gorm:"type:varchar(64);not null;index"`
	Region            string `json:"-" gorm:"type:varchar(64);not null;default:''"`
	Status            string `json:"-" gorm:"type:varchar(16);not null;index"`
	// ChannelID 保留首次登记该素材库的渠道，作为历史兼容和审计信息，不代表唯一所属渠道。
	ChannelID int   `json:"-" gorm:"not null;default:0;index"`
	CreatedAt int64 `json:"-" gorm:"bigint"`
	UpdatedAt int64 `json:"-" gorm:"bigint"`
}

// EnsureMaterialLibrary 幂等登记物理素材库身份。
func EnsureMaterialLibrary(identityHash, compatibilityHash, provider, region string, channelID int) (*MaterialLibrary, error) {
	identityHash = strings.TrimSpace(identityHash)
	compatibilityHash = strings.TrimSpace(compatibilityHash)
	provider = strings.TrimSpace(provider)
	region, regionErr := normalizeMaterialLibraryRegion(region)
	if len(identityHash) != 64 || len(compatibilityHash) != 64 || provider == "" || channelID <= 0 || regionErr != nil {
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
				Provider: provider, Region: region, Status: MaterialLibraryStatusActive,
				ChannelID: channelID, CreatedAt: now, UpdatedAt: now,
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&candidate).Error; err != nil {
				return err
			}
			if err := lockForUpdate(tx).Where("identity_hash = ?", identityHash).First(&current).Error; err != nil {
				return err
			}
		}
		if current.Provider != provider || current.CompatibilityHash != compatibilityHash {
			return ErrMaterialLibraryConflict
		}
		updates := map[string]any{}
		if current.Status != MaterialLibraryStatusActive {
			updates["status"] = MaterialLibraryStatusActive
			current.Status = MaterialLibraryStatusActive
		}
		if current.Region == "" && region != "" {
			updates["region"] = region
			current.Region = region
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

// InitializeMaterialLibraryRegion 保存首次观测到的 Region 快照。
// 已有快照永不覆盖；空值表示上游尚未提供，不能写入兼容默认值。
func InitializeMaterialLibraryRegion(id int, region string) (bool, error) {
	region, err := normalizeMaterialLibraryRegion(region)
	if id <= 0 || err != nil || region == "" {
		return false, ErrMaterialLibraryInvalid
	}
	result := DB.Model(&MaterialLibrary{}).
		Where("id = ? and (region = ? or region IS NULL)", id, "").
		Updates(map[string]any{"region": region, "updated_at": common.GetTimestamp()})
	return result.RowsAffected > 0, result.Error
}

// GetMaterialLibraryRegions 批量读取素材库 Region，供本地素材投影响应使用。
func GetMaterialLibraryRegions(ids []int) (map[int]string, error) {
	uniqueIDs := make([]int, 0, len(ids))
	seen := make(map[int]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		return map[int]string{}, nil
	}
	var libraries []MaterialLibrary
	if err := DB.Select("id", "region").Where("id IN ?", uniqueIDs).Find(&libraries).Error; err != nil {
		return nil, err
	}
	regions := make(map[int]string, len(libraries))
	for _, library := range libraries {
		regions[library.ID] = strings.TrimSpace(library.Region)
	}
	return regions, nil
}

func normalizeMaterialLibraryRegion(region string) (string, error) {
	region = strings.TrimSpace(region)
	if len(region) > 64 || strings.IndexFunc(region, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return "", ErrMaterialLibraryInvalid
	}
	return region, nil
}

// MaterialLibraryChannel 保存物理素材库可由哪些渠道访问。
// 同一素材库可以对应多个视频渠道，例如同一套素材凭证下拆分的不同模型渠道。
type MaterialLibraryChannel struct {
	ID                int    `json:"-" gorm:"primaryKey"`
	MaterialLibraryID int    `json:"-" gorm:"not null;uniqueIndex:idx_material_library_channels_scope,priority:1;index"`
	ChannelID         int    `json:"-" gorm:"not null;uniqueIndex:idx_material_library_channels_scope,priority:2;index"`
	Provider          string `json:"-" gorm:"type:varchar(64);not null;index"`
	CreatedAt         int64  `json:"-" gorm:"bigint"`
	UpdatedAt         int64  `json:"-" gorm:"bigint"`
}

func (MaterialLibraryChannel) TableName() string {
	return "material_library_channels"
}

// EnsureMaterialLibraryChannel 幂等登记渠道与物理素材库的关联。
func EnsureMaterialLibraryChannel(materialLibraryID, channelID int, provider string) error {
	provider = strings.TrimSpace(provider)
	if materialLibraryID <= 0 || channelID <= 0 || provider == "" {
		return ErrMaterialLibraryInvalid
	}
	now := common.GetTimestamp()
	association := &MaterialLibraryChannel{
		MaterialLibraryID: materialLibraryID, ChannelID: channelID, Provider: provider,
		CreatedAt: now, UpdatedAt: now,
	}
	return DB.Clauses(clause.OnConflict{DoNothing: true}).Create(association).Error
}

// ListMaterialLibraryChannelIDs 返回素材库已登记的渠道，并始终保留当前调用渠道作为兜底。
func ListMaterialLibraryChannelIDs(materialLibraryID int, provider string, currentChannelID int) ([]int, error) {
	provider = strings.TrimSpace(provider)
	if materialLibraryID <= 0 || provider == "" || currentChannelID <= 0 {
		return nil, ErrMaterialLibraryInvalid
	}
	var associations []MaterialLibraryChannel
	if err := DB.Select("channel_id").Where("material_library_id = ? and provider = ?", materialLibraryID, provider).
		Find(&associations).Error; err != nil {
		return nil, err
	}
	result := make([]int, 0, len(associations)+1)
	seen := make(map[int]struct{}, len(associations)+1)
	for _, association := range associations {
		if association.ChannelID <= 0 {
			continue
		}
		if _, exists := seen[association.ChannelID]; exists {
			continue
		}
		seen[association.ChannelID] = struct{}{}
		result = append(result, association.ChannelID)
	}
	if _, exists := seen[currentChannelID]; !exists {
		result = append(result, currentChannelID)
	}
	return result, nil
}
