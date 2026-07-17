package model

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const VideoAssetURLPrefix = "asset://"

const VideoAssetProviderVVDance = "vvdance"

type VideoAsset struct {
	ID               int    `json:"-" gorm:"primaryKey"`
	PublicAssetID    string `json:"id" gorm:"type:varchar(64);uniqueIndex;not null"`
	UserID           int    `json:"user_id" gorm:"index;not null"`
	TokenID          int    `json:"token_id" gorm:"index;index:idx_video_assets_token_channel,priority:1"`
	Model            string `json:"model" gorm:"type:varchar(255);index;not null"`
	ModelFamily      string `json:"model_family" gorm:"type:varchar(128);index"`
	ChannelID        int    `json:"channel_id" gorm:"index;not null;index:idx_video_assets_token_channel,priority:2"`
	Provider         string `json:"provider" gorm:"type:varchar(64);index"`
	AssetType        string `json:"asset_type" gorm:"type:varchar(32)"`
	Status           string `json:"status" gorm:"type:varchar(32);index;index:idx_video_assets_poll,priority:1"`
	DisplayName      string `json:"display_name" gorm:"type:varchar(255)"`
	MimeType         string `json:"mime_type" gorm:"type:varchar(128)"`
	ImageCategory    string `json:"image_category" gorm:"type:varchar(64)"`
	SourceURL        string `json:"source_url" gorm:"type:text"`
	UpstreamRecordID string `json:"upstream_record_id" gorm:"type:varchar(128);index"`
	UpstreamAssetID  string `json:"upstream_asset_id" gorm:"type:varchar(128);index"`
	UpstreamAssetURL string `json:"upstream_asset_url" gorm:"type:text;not null"`
	RawResponse      string `json:"raw_response" gorm:"type:text"`
	Error            string `json:"error" gorm:"type:text"`
	NextPollAt       int64  `json:"next_poll_at" gorm:"bigint;not null;default:0;index:idx_video_assets_poll,priority:2"`
	PollAttempts     int    `json:"poll_attempts" gorm:"not null;default:0"`
	DeletedAt        int64  `json:"deleted_at" gorm:"bigint;not null;default:0;index;index:idx_video_assets_poll,priority:3"`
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
	err := DB.Where("user_id = ? and public_asset_id = ? and deleted_at = ?", userID, publicAssetID, 0).First(&asset).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &asset, true, nil
}

func GetVideoAssetByTokenAndPublicID(tokenID int, publicAssetID string) (*VideoAsset, bool, error) {
	publicAssetID = NormalizeVideoAssetID(publicAssetID)
	if tokenID <= 0 || publicAssetID == "" {
		return nil, false, nil
	}
	var asset VideoAsset
	err := DB.Where("token_id = ? and public_asset_id = ? and deleted_at = ?", tokenID, publicAssetID, 0).First(&asset).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &asset, true, nil
}

type VideoAssetListQuery struct {
	TokenID   int
	ChannelID int
	Query     string
	Kind      string
	Status    string
	Offset    int
	Limit     int
}

func ListVideoAssets(query VideoAssetListQuery) ([]*VideoAsset, int64, error) {
	db := DB.Model(&VideoAsset{}).
		Where("token_id = ? and channel_id = ? and provider = ? and deleted_at = ?", query.TokenID, query.ChannelID, VideoAssetProviderVVDance, 0)
	if query.Query != "" {
		db = db.Where("display_name LIKE ?", "%"+query.Query+"%")
	}
	if query.Kind != "" {
		db = db.Where("asset_type = ?", query.Kind)
	}
	if query.Status != "" {
		db = db.Where("status = ?", query.Status)
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var assets []*VideoAsset
	err := db.Order("created_at desc, id desc").Offset(query.Offset).Limit(query.Limit).Find(&assets).Error
	return assets, total, err
}

func GetVideoAssetsByTokenAndPublicIDs(tokenID int, publicAssetIDs []string) ([]*VideoAsset, error) {
	if tokenID <= 0 || len(publicAssetIDs) == 0 {
		return nil, nil
	}
	var assets []*VideoAsset
	err := DB.Where("token_id = ? and public_asset_id IN ? and provider = ?", tokenID, publicAssetIDs, VideoAssetProviderVVDance).
		Find(&assets).Error
	return assets, err
}

func GetDueVVDanceVideoAssets(ctx context.Context, now int64, limit int) ([]*VideoAsset, error) {
	if limit <= 0 {
		limit = 100
	}
	var assets []*VideoAsset
	err := DB.WithContext(ctx).
		Where("provider = ? and status = ? and deleted_at = ? and upstream_record_id <> ? and next_poll_at <= ?", VideoAssetProviderVVDance, "pending", 0, "", now).
		Order("next_poll_at, id").Limit(limit).Find(&assets).Error
	return assets, err
}

func HasDueVVDanceVideoAssets(now int64) bool {
	var id int
	err := DB.Model(&VideoAsset{}).
		Where("provider = ? and status = ? and deleted_at = ? and upstream_record_id <> ? and next_poll_at <= ?", VideoAssetProviderVVDance, "pending", 0, "", now).
		Limit(1).Pluck("id", &id).Error
	return err == nil && id != 0
}

func UpdateVVDanceVideoAssetPending(id int, upstreamRecordID string, rawResponse string, nextPollAt int64) error {
	return DB.Model(&VideoAsset{}).
		Where("id = ? and status = ? and deleted_at = ?", id, "pending", 0).
		Updates(map[string]any{
			"upstream_record_id": upstreamRecordID,
			"raw_response":       rawResponse,
			"next_poll_at":       nextPollAt,
			"updated_at":         common.GetTimestamp(),
		}).Error
}

func CompleteVVDanceVideoAsset(id int, upstreamAssetID, upstreamAssetURL, rawResponse string) (bool, error) {
	// 只允许 pending 记录进入完成态，避免迟到轮询恢复已删除或已失败的记录。
	result := DB.Model(&VideoAsset{}).
		Where("id = ? and status = ? and deleted_at = ?", id, "pending", 0).
		Updates(map[string]any{
			"status":             "completed",
			"upstream_asset_id":  upstreamAssetID,
			"upstream_asset_url": upstreamAssetURL,
			"raw_response":       rawResponse,
			"error":              "",
			"next_poll_at":       0,
			"updated_at":         common.GetTimestamp(),
		})
	return result.RowsAffected == 1, result.Error
}

func FailVVDanceVideoAsset(id int, message, rawResponse string) (bool, error) {
	// 与完成态使用相同的条件更新，保证多实例轮询只有一个状态迁移生效。
	result := DB.Model(&VideoAsset{}).
		Where("id = ? and status = ? and deleted_at = ?", id, "pending", 0).
		Updates(map[string]any{
			"status":       "failed",
			"error":        message,
			"raw_response": rawResponse,
			"next_poll_at": 0,
			"updated_at":   common.GetTimestamp(),
		})
	return result.RowsAffected == 1, result.Error
}

func RescheduleVVDanceVideoAsset(id int, nextPollAt int64, message string) error {
	return DB.Model(&VideoAsset{}).
		Where("id = ? and status = ? and deleted_at = ?", id, "pending", 0).
		Updates(map[string]any{
			"next_poll_at":  nextPollAt,
			"poll_attempts": gorm.Expr("poll_attempts + ?", 1),
			"error":         message,
			"updated_at":    common.GetTimestamp(),
		}).Error
}

func CountActiveVVDanceAssetMappings(channelID int, upstreamAssetID string) (int64, error) {
	var count int64
	err := DB.Model(&VideoAsset{}).
		Where("channel_id = ? and upstream_asset_id = ? and provider = ? and deleted_at = ?", channelID, upstreamAssetID, VideoAssetProviderVVDance, 0).
		Count(&count).Error
	return count, err
}

func MarkVVDanceVideoAssetsDeleted(tokenID int, publicAssetIDs []string) error {
	if len(publicAssetIDs) == 0 {
		return nil
	}
	now := common.GetTimestamp()
	return DB.Model(&VideoAsset{}).
		Where("token_id = ? and public_asset_id IN ? and provider = ? and deleted_at = ?", tokenID, publicAssetIDs, VideoAssetProviderVVDance, 0).
		Updates(map[string]any{
			"status":       "deleted",
			"deleted_at":   now,
			"next_poll_at": 0,
			"updated_at":   now,
		}).Error
}

func InsertVideoAsset(asset *VideoAsset) error {
	now := common.GetTimestamp()
	if asset.CreatedAt == 0 {
		asset.CreatedAt = now
	}
	asset.UpdatedAt = now
	return DB.Create(asset).Error
}
