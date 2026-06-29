package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const VideoAssetURLPrefix = "asset://"

type VideoAsset struct {
	ID               int    `json:"-" gorm:"primaryKey"`
	PublicAssetID    string `json:"id" gorm:"type:varchar(64);uniqueIndex;not null"`
	UserID           int    `json:"user_id" gorm:"index;not null"`
	TokenID          int    `json:"token_id" gorm:"index"`
	Model            string `json:"model" gorm:"type:varchar(255);index;not null"`
	ModelFamily      string `json:"model_family" gorm:"type:varchar(128);index"`
	ChannelID        int    `json:"channel_id" gorm:"index;not null"`
	Provider         string `json:"provider" gorm:"type:varchar(64);index"`
	AssetType        string `json:"asset_type" gorm:"type:varchar(32)"`
	Status           string `json:"status" gorm:"type:varchar(32);index"`
	SourceURL        string `json:"source_url" gorm:"type:text"`
	UpstreamAssetID  string `json:"upstream_asset_id" gorm:"type:varchar(128);index"`
	UpstreamAssetURL string `json:"upstream_asset_url" gorm:"type:text;not null"`
	RawResponse      string `json:"raw_response" gorm:"type:text"`
	Error            string `json:"error" gorm:"type:text"`
	CreatedAt        int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt        int64  `json:"updated_at" gorm:"bigint"`
}

func (a *VideoAsset) PublicAssetURL() string {
	if a == nil || strings.TrimSpace(a.PublicAssetID) == "" {
		return ""
	}
	return VideoAssetURLPrefix + a.PublicAssetID
}

func NewVideoAssetID() string {
	return "asset-" + common.GetTimeString() + "-" + strings.ToLower(common.GetRandomString(5))
}

func NormalizeVideoAssetID(value string) string {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, VideoAssetURLPrefix)
	return value
}

func GetVideoAssetByPublicID(userID int, publicAssetID string) (*VideoAsset, bool, error) {
	publicAssetID = NormalizeVideoAssetID(publicAssetID)
	if publicAssetID == "" {
		return nil, false, nil
	}
	var asset VideoAsset
	err := DB.Where("user_id = ? and public_asset_id = ?", userID, publicAssetID).First(&asset).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &asset, true, nil
}

func InsertVideoAsset(asset *VideoAsset) error {
	now := common.GetTimestamp()
	if asset.CreatedAt == 0 {
		asset.CreatedAt = now
	}
	asset.UpdatedAt = now
	return DB.Create(asset).Error
}
