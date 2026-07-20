package model

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const VideoAssetURLPrefix = "asset://"

const (
	VideoAssetProviderVVDance    = "vvdance"
	VideoAssetProviderTurboVideo = "turbo_video"
	VideoAssetStatusDeleting     = "deleting"
	VideoAssetStatusDeleted      = "deleted"
)

var ErrVideoAssetNotReady = errors.New("video asset is not ready")

type VideoAsset struct {
	ID                 int     `json:"-" gorm:"primaryKey"`
	PublicAssetID      string  `json:"id" gorm:"type:varchar(64);uniqueIndex;not null"`
	UserID             int     `json:"user_id" gorm:"index;not null"`
	TokenID            int     `json:"token_id" gorm:"index;index:idx_video_assets_token_channel,priority:1;index:idx_video_assets_token_group,priority:1;uniqueIndex:idx_video_assets_token_idem,priority:1"`
	IdempotencyKey     *string `json:"-" gorm:"type:varchar(128);uniqueIndex:idx_video_assets_token_idem,priority:2"`
	RequestFingerprint string  `json:"-" gorm:"type:varchar(64)"`
	GroupID            int     `json:"-" gorm:"index;index:idx_video_assets_token_group,priority:2"`
	ProjectName        string  `json:"project_name,omitempty" gorm:"type:varchar(255)"`
	Model              string  `json:"model" gorm:"type:varchar(255);index;not null"`
	ModelFamily        string  `json:"model_family" gorm:"type:varchar(128);index"`
	ChannelID          int     `json:"channel_id" gorm:"index;not null;index:idx_video_assets_token_channel,priority:2"`
	Provider           string  `json:"provider" gorm:"type:varchar(64);index"`
	AssetType          string  `json:"asset_type" gorm:"type:varchar(32)"`
	Status             string  `json:"status" gorm:"type:varchar(32);index;index:idx_video_assets_poll,priority:1"`
	DisplayName        string  `json:"display_name" gorm:"type:varchar(255)"`
	MimeType           string  `json:"mime_type" gorm:"type:varchar(128)"`
	ImageCategory      string  `json:"image_category" gorm:"type:varchar(64)"`
	SourceURL          string  `json:"source_url" gorm:"type:text"`
	UpstreamRecordID   string  `json:"upstream_record_id" gorm:"type:varchar(128);index"`
	UpstreamAssetID    string  `json:"upstream_asset_id" gorm:"type:varchar(128);index"`
	UpstreamAssetURL   string  `json:"upstream_asset_url" gorm:"type:text;not null"`
	RawResponse        string  `json:"raw_response" gorm:"type:text"`
	Error              string  `json:"error" gorm:"type:text"`
	NextPollAt         int64   `json:"next_poll_at" gorm:"bigint;not null;default:0;index:idx_video_assets_poll,priority:2"`
	PollAttempts       int     `json:"poll_attempts" gorm:"not null;default:0"`
	DeletedAt          int64   `json:"deleted_at" gorm:"bigint;not null;default:0;index;index:idx_video_assets_poll,priority:3;index:idx_video_assets_token_group,priority:3"`
	CreatedAt          int64   `json:"created_at" gorm:"bigint"`
	UpdatedAt          int64   `json:"updated_at" gorm:"bigint"`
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

// GetVideoAssetByTokenAndIdempotencyKey 查询创建请求占位，包括失败或已删除记录。
func GetVideoAssetByTokenAndIdempotencyKey(tokenID int, idempotencyKey string) (*VideoAsset, bool, error) {
	idempotencyKey = strings.TrimSpace(idempotencyKey)
	if tokenID <= 0 || idempotencyKey == "" {
		return nil, false, nil
	}
	var asset VideoAsset
	result := DB.Where("token_id = ? and idempotency_key = ?", tokenID, idempotencyKey).Limit(1).Find(&asset)
	if result.Error != nil {
		return nil, false, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, false, nil
	}
	return &asset, true, nil
}

// GetTurboVideoAssetByTokenAndPublicID 按令牌权限查询 TurboVideo 本地素材映射。
func GetTurboVideoAssetByTokenAndPublicID(tokenID int, publicAssetID string) (*VideoAsset, bool, error) {
	publicAssetID = NormalizeVideoAssetID(publicAssetID)
	if tokenID <= 0 || publicAssetID == "" {
		return nil, false, nil
	}
	var asset VideoAsset
	result := DB.Where("token_id = ? and public_asset_id = ? and provider = ? and deleted_at = ? and (group_id = ? OR group_id IS NULL)", tokenID, publicAssetID, VideoAssetProviderTurboVideo, 0, 0).
		Limit(1).Find(&asset)
	if result.Error != nil {
		return nil, false, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, false, nil
	}
	return &asset, true, nil
}

// GetTurboVideoAssetsByUpstreamIDs 批量查询当前令牌和渠道下的上游素材映射。
func GetTurboVideoAssetsByUpstreamIDs(tokenID, channelID int, upstreamAssetIDs []string) ([]*VideoAsset, error) {
	if tokenID <= 0 || channelID <= 0 || len(upstreamAssetIDs) == 0 {
		return nil, nil
	}
	var assets []*VideoAsset
	err := DB.Where("token_id = ? and channel_id = ? and upstream_asset_id IN ? and provider = ? and deleted_at = ? and (group_id = ? OR group_id IS NULL)", tokenID, channelID, upstreamAssetIDs, VideoAssetProviderTurboVideo, 0, 0).
		Find(&assets).Error
	return assets, err
}

// GetUnifiedTurboVideoAssetUpstreamIDs 返回已经由统一协议登记的上游素材 ID。
// 旧 TurboVideo 门面的名称前缀兜底必须排除这些 ID，避免把统一素材误识别为历史素材。
func GetUnifiedTurboVideoAssetUpstreamIDs(channelID int, upstreamAssetIDs []string) ([]string, error) {
	if channelID <= 0 || len(upstreamAssetIDs) == 0 {
		return nil, nil
	}
	var ids []string
	err := DB.Model(&VideoAsset{}).
		Where("channel_id = ? and upstream_asset_id IN ? and provider = ? and group_id > ?", channelID, upstreamAssetIDs, VideoAssetProviderTurboVideo, 0).
		Distinct().Pluck("upstream_asset_id", &ids).Error
	return ids, err
}

// GetUniqueTurboVideoAssetByTokenAndUpstreamID 兼容统一任务门面中的历史上游素材 ID。
// 同一 Token 出现重复映射时无法可靠确定渠道，必须拒绝而不是任意选择。
func GetUniqueTurboVideoAssetByTokenAndUpstreamID(tokenID int, upstreamAssetID string) (*VideoAsset, bool, error) {
	upstreamAssetID = NormalizeVideoAssetID(upstreamAssetID)
	if tokenID <= 0 || upstreamAssetID == "" {
		return nil, false, nil
	}
	var assets []*VideoAsset
	err := DB.Where("token_id = ? and upstream_asset_id = ? and provider = ? and deleted_at = ?", tokenID, upstreamAssetID, VideoAssetProviderTurboVideo, 0).
		Order("id asc").Limit(2).Find(&assets).Error
	if err != nil {
		return nil, false, err
	}
	if len(assets) == 0 {
		return nil, false, nil
	}
	if len(assets) > 1 {
		return nil, false, gorm.ErrInvalidData
	}
	return assets[0], true, nil
}

// TurboVideoAssetMappingUpdate 描述一次上游素材状态快照更新。
type TurboVideoAssetMappingUpdate struct {
	UpstreamAssetID  string
	UpstreamAssetURL string
	Status           string
	DisplayName      string
	RawResponse      string
	Error            string
}

// UpdateTurboVideoAssetMapping 更新 TurboVideo 素材的可变上游映射。
func UpdateTurboVideoAssetMapping(id int, update TurboVideoAssetMappingUpdate) error {
	result := DB.Model(&VideoAsset{}).
		Where("id = ? and provider = ? and deleted_at = ? and (group_id = ? OR group_id IS NULL)", id, VideoAssetProviderTurboVideo, 0, 0).
		Updates(map[string]any{
			"upstream_asset_id":  update.UpstreamAssetID,
			"upstream_asset_url": update.UpstreamAssetURL,
			"status":             update.Status,
			"display_name":       update.DisplayName,
			"raw_response":       update.RawResponse,
			"error":              update.Error,
			"updated_at":         common.GetTimestamp(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// MarkTurboVideoAssetDeleted 按令牌权限软删除 TurboVideo 本地素材映射。
func MarkTurboVideoAssetDeleted(tokenID int, publicAssetID string) error {
	publicAssetID = NormalizeVideoAssetID(publicAssetID)
	if tokenID <= 0 || publicAssetID == "" {
		return nil
	}
	now := common.GetTimestamp()
	return DB.Model(&VideoAsset{}).
		Where("token_id = ? and public_asset_id = ? and provider = ? and deleted_at = ? and (group_id = ? OR group_id IS NULL)", tokenID, publicAssetID, VideoAssetProviderTurboVideo, 0, 0).
		Updates(map[string]any{
			"status":     "deleted",
			"deleted_at": now,
			"updated_at": now,
		}).Error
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

// VideoAssetGroupAssetListQuery 描述统一素材协议下按 Token 和素材组查询的条件。
type VideoAssetGroupAssetListQuery struct {
	TokenID        int
	GroupID        int
	GroupIDs       []int
	PublicAssetIDs []string
	ProjectName    string
	ProjectNames   []string
	Name           string
	Names          []string
	Query          string
	GroupType      string
	AssetType      string
	AssetTypes     []string
	Kind           string
	Status         string
	Statuses       []string
	SortBy         string
	SortOrder      string
	Offset         int
	Limit          int
}

// ListVideoAssetsByTokenAndGroup 只返回当前 Token 在指定平台素材组中的本地记录。
func ListVideoAssetsByTokenAndGroup(query VideoAssetGroupAssetListQuery) ([]*VideoAsset, int64, error) {
	if query.TokenID <= 0 {
		return nil, 0, nil
	}
	if len(query.GroupIDs) > maxVideoAssetFilterItems || len(query.PublicAssetIDs) > maxVideoAssetFilterItems ||
		len(query.ProjectNames) > maxVideoAssetFilterItems || len(query.Names) > maxVideoAssetFilterItems ||
		len(query.AssetTypes) > maxVideoAssetFilterItems || len(query.Statuses) > maxVideoAssetFilterItems {
		return nil, 0, gorm.ErrInvalidData
	}
	assetTable := DB.NamingStrategy.TableName("VideoAsset")
	groupTable := DB.NamingStrategy.TableName("VideoAssetGroup")
	db := DB.Model(&VideoAsset{}).
		Joins("JOIN "+groupTable+" AS asset_group_filter ON asset_group_filter.id = "+assetTable+".group_id AND asset_group_filter.token_id = "+assetTable+".token_id AND asset_group_filter.status = ? AND asset_group_filter.deleted_at = ?", VideoAssetGroupStatusActive, 0).
		Where(assetTable+".token_id = ? and "+assetTable+".group_id > ? and "+assetTable+".deleted_at = ?", query.TokenID, 0, 0)
	if len(query.GroupIDs) > 0 {
		db = db.Where(assetTable+".group_id IN ?", query.GroupIDs)
	} else if query.GroupID > 0 {
		db = db.Where(assetTable+".group_id = ?", query.GroupID)
	}
	if len(query.PublicAssetIDs) > 0 {
		db = db.Where(assetTable+".public_asset_id IN ?", query.PublicAssetIDs)
	}
	if len(query.ProjectNames) > 0 {
		db = db.Where(assetTable+".project_name IN ?", query.ProjectNames)
	}
	if projectName := strings.TrimSpace(query.ProjectName); projectName != "" {
		db = db.Where(assetTable+".project_name = ? and asset_group_filter.project_name = ?", projectName, projectName)
	}
	if len(query.Names) > 0 {
		db = db.Where(assetTable+".display_name IN ?", query.Names)
	}
	keyword := strings.TrimSpace(query.Name)
	if keyword == "" {
		keyword = strings.TrimSpace(query.Query)
	}
	if keyword != "" {
		db = db.Where("("+assetTable+".display_name LIKE ? or "+assetTable+".public_asset_id LIKE ?)", "%"+keyword+"%", "%"+keyword+"%")
	}
	if groupType := strings.TrimSpace(query.GroupType); groupType != "" {
		db = db.Where("asset_group_filter.group_type = ?", groupType)
	}
	assetType := strings.TrimSpace(query.AssetType)
	if assetType == "" {
		assetType = strings.TrimSpace(query.Kind)
	}
	if assetType != "" {
		db = db.Where(assetTable+".asset_type = ?", assetType)
	}
	if len(query.AssetTypes) > 0 {
		db = db.Where(assetTable+".asset_type IN ?", query.AssetTypes)
	}
	if status := strings.TrimSpace(query.Status); status != "" {
		db = db.Where(assetTable+".status = ?", status)
	}
	if len(query.Statuses) > 0 {
		db = db.Where(assetTable+".status IN ?", query.Statuses)
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if query.Offset < 0 {
		query.Offset = 0
	}
	var assets []*VideoAsset
	direction := "desc"
	if strings.EqualFold(strings.TrimSpace(query.SortOrder), "asc") {
		direction = "asc"
	}
	sortColumn := assetTable + ".created_at"
	if strings.EqualFold(strings.TrimSpace(query.SortBy), "UpdateTime") {
		sortColumn = assetTable + ".updated_at"
	} else if strings.EqualFold(strings.TrimSpace(query.SortBy), "GroupId") {
		sortColumn = "asset_group_filter.public_group_id"
	}
	page := db.Order(sortColumn + " " + direction + ", " + assetTable + ".id " + direction).Offset(query.Offset)
	if query.Limit > 0 {
		page = page.Limit(query.Limit)
	}
	if err := page.Find(&assets).Error; err != nil {
		return nil, 0, err
	}
	return assets, total, nil
}

// VideoAssetUpdate 通过指针保留显式空字符串和零值更新语义。
type VideoAssetUpdate struct {
	GroupID          *int
	ProjectName      *string
	DisplayName      *string
	UpstreamRecordID *string
	UpstreamAssetID  *string
	UpstreamAssetURL *string
	Status           *string
	RawResponse      *string
	Error            *string
	NextPollAt       *int64
	PollAttempts     *int
	RequireStatus    *string
}

// UpdateVideoAssetByTokenAndPublicID 按 Token 权限边界更新统一素材记录。
func UpdateVideoAssetByTokenAndPublicID(tokenID int, publicAssetID string, update VideoAssetUpdate) (bool, error) {
	publicAssetID = NormalizeVideoAssetID(publicAssetID)
	if tokenID <= 0 || publicAssetID == "" {
		return false, nil
	}
	updates := make(map[string]any, 12)
	if update.GroupID != nil {
		updates["group_id"] = *update.GroupID
	}
	if update.ProjectName != nil {
		updates["project_name"] = *update.ProjectName
	}
	if update.DisplayName != nil {
		updates["display_name"] = *update.DisplayName
	}
	if update.UpstreamRecordID != nil {
		updates["upstream_record_id"] = *update.UpstreamRecordID
	}
	if update.UpstreamAssetID != nil {
		updates["upstream_asset_id"] = *update.UpstreamAssetID
	}
	if update.UpstreamAssetURL != nil {
		updates["upstream_asset_url"] = *update.UpstreamAssetURL
	}
	if update.Status != nil {
		updates["status"] = *update.Status
	}
	if update.RawResponse != nil {
		updates["raw_response"] = *update.RawResponse
	}
	if update.Error != nil {
		updates["error"] = *update.Error
	}
	if update.NextPollAt != nil {
		updates["next_poll_at"] = *update.NextPollAt
	}
	if update.PollAttempts != nil {
		updates["poll_attempts"] = *update.PollAttempts
	}
	if len(updates) == 0 {
		_, found, err := GetVideoAssetByTokenAndPublicID(tokenID, publicAssetID)
		return found, err
	}
	updates["updated_at"] = common.GetTimestamp()
	db := DB.Model(&VideoAsset{}).
		Where("token_id = ? and public_asset_id = ? and deleted_at = ?", tokenID, publicAssetID, 0)
	if update.RequireStatus != nil {
		db = db.Where("status = ?", *update.RequireStatus)
	}
	result := db.Updates(updates)
	if result.Error != nil || result.RowsAffected == 1 {
		return result.RowsAffected == 1, result.Error
	}
	// MySQL 默认只统计实际变更行；幂等更新同值时需再确认资源确实存在。
	asset, found, err := GetVideoAssetByTokenAndPublicID(tokenID, publicAssetID)
	if err != nil || !found || update.RequireStatus == nil {
		return found, err
	}
	return asset.Status == *update.RequireStatus, nil
}

// ClaimVideoAssetDeletion 在上游删除前原子声明删除，避免并发请求重复调用上游。
// claimed=true 时返回记录中的 Status 是声明前状态，供明确失败时恢复。
func ClaimVideoAssetDeletion(tokenID int, publicAssetID string) (*VideoAsset, bool, error) {
	publicAssetID = NormalizeVideoAssetID(publicAssetID)
	if tokenID <= 0 || publicAssetID == "" {
		return nil, false, nil
	}
	var claimedAsset *VideoAsset
	claimed := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var asset VideoAsset
		result := lockForUpdate(tx).
			Where("token_id = ? and public_asset_id = ? and group_id > ? and deleted_at = ?", tokenID, publicAssetID, 0, 0).
			Limit(1).Find(&asset)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		claimedAsset = &asset
		if asset.Status == VideoAssetStatusDeleting || asset.Status == VideoAssetStatusDeleted {
			return nil
		}
		if asset.Status == "pending" && strings.TrimSpace(asset.UpstreamRecordID) != "" && strings.TrimSpace(asset.UpstreamAssetID) == "" {
			return ErrVideoAssetNotReady
		}
		updateResult := tx.Model(&VideoAsset{}).
			Where("id = ? and token_id = ? and status = ? and deleted_at = ?", asset.ID, tokenID, asset.Status, 0).
			Updates(map[string]any{
				"status":     VideoAssetStatusDeleting,
				"error":      "",
				"updated_at": common.GetTimestamp(),
			})
		if updateResult.Error != nil {
			return updateResult.Error
		}
		claimed = updateResult.RowsAffected == 1
		return nil
	})
	return claimedAsset, claimed, err
}

// CompleteVideoAssetDeletion 只完成已经声明的删除，并停止后台轮询。
func CompleteVideoAssetDeletion(tokenID int, publicAssetID string) (bool, error) {
	now := common.GetTimestamp()
	result := DB.Model(&VideoAsset{}).
		Where("token_id = ? and public_asset_id = ? and status = ? and deleted_at = ?", tokenID, NormalizeVideoAssetID(publicAssetID), VideoAssetStatusDeleting, 0).
		Updates(map[string]any{
			"status":       VideoAssetStatusDeleted,
			"deleted_at":   now,
			"next_poll_at": 0,
			"updated_at":   now,
		})
	return result.RowsAffected == 1, result.Error
}

// RestoreVideoAssetAfterDeleteFailure 仅在上游明确拒绝删除时恢复声明前状态。
func RestoreVideoAssetAfterDeleteFailure(tokenID int, publicAssetID, previousStatus, message string) (bool, error) {
	previousStatus = strings.TrimSpace(previousStatus)
	if previousStatus == "" || previousStatus == VideoAssetStatusDeleting || previousStatus == VideoAssetStatusDeleted {
		return false, gorm.ErrInvalidData
	}
	result := DB.Model(&VideoAsset{}).
		Where("token_id = ? and public_asset_id = ? and status = ? and deleted_at = ?", tokenID, NormalizeVideoAssetID(publicAssetID), VideoAssetStatusDeleting, 0).
		Updates(map[string]any{
			"status":     previousStatus,
			"error":      message,
			"updated_at": common.GetTimestamp(),
		})
	return result.RowsAffected == 1, result.Error
}

func RecordVideoAssetDeleteUnknown(tokenID int, publicAssetID, message string) error {
	return DB.Model(&VideoAsset{}).
		Where("token_id = ? and public_asset_id = ? and status = ? and deleted_at = ?", tokenID, NormalizeVideoAssetID(publicAssetID), VideoAssetStatusDeleting, 0).
		Updates(map[string]any{
			"error":      message,
			"updated_at": common.GetTimestamp(),
		}).Error
}

// MarkVideoAssetDeleted 按 Token 软删除统一素材，并停止异步轮询。
func MarkVideoAssetDeleted(tokenID int, publicAssetID string) (bool, error) {
	publicAssetID = NormalizeVideoAssetID(publicAssetID)
	if tokenID <= 0 || publicAssetID == "" {
		return false, nil
	}
	now := common.GetTimestamp()
	result := DB.Model(&VideoAsset{}).
		Where("token_id = ? and public_asset_id = ? and deleted_at = ?", tokenID, publicAssetID, 0).
		Updates(map[string]any{
			"status":       "deleted",
			"deleted_at":   now,
			"next_poll_at": 0,
			"updated_at":   now,
		})
	return result.RowsAffected == 1, result.Error
}

func ListVideoAssets(query VideoAssetListQuery) ([]*VideoAsset, int64, error) {
	db := DB.Model(&VideoAsset{}).
		Where("token_id = ? and channel_id = ? and provider = ? and deleted_at = ? and (group_id = ? OR group_id IS NULL)", query.TokenID, query.ChannelID, VideoAssetProviderVVDance, 0, 0)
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
	err := DB.Where("token_id = ? and public_asset_id IN ? and provider = ? and (group_id = ? OR group_id IS NULL)", tokenID, publicAssetIDs, VideoAssetProviderVVDance, 0).
		Find(&assets).Error
	return assets, err
}

// GetUnifiedVideoAssetsByTokenAndPublicIDs 批量读取统一协议素材，不包含历史私有门面记录。
func GetUnifiedVideoAssetsByTokenAndPublicIDs(tokenID int, publicAssetIDs []string) ([]*VideoAsset, error) {
	if tokenID <= 0 || len(publicAssetIDs) == 0 {
		return nil, nil
	}
	if len(publicAssetIDs) > maxVideoAssetFilterItems {
		return nil, gorm.ErrInvalidData
	}
	var assets []*VideoAsset
	err := DB.Where("token_id = ? and public_asset_id IN ? and group_id > ? and deleted_at = ?", tokenID, publicAssetIDs, 0, 0).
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
		Where("token_id = ? and public_asset_id IN ? and provider = ? and deleted_at = ? and (group_id = ? OR group_id IS NULL)", tokenID, publicAssetIDs, VideoAssetProviderVVDance, 0, 0).
		Updates(map[string]any{
			"status":       "deleted",
			"deleted_at":   now,
			"next_poll_at": 0,
			"updated_at":   now,
		}).Error
}

func InsertVideoAsset(asset *VideoAsset) error {
	if asset == nil {
		return gorm.ErrInvalidData
	}
	normalizedKey, fingerprint, err := normalizeVideoMaterialIdempotency(asset.IdempotencyKey, asset.RequestFingerprint)
	if err != nil {
		return err
	}
	asset.IdempotencyKey = normalizedKey
	asset.RequestFingerprint = fingerprint
	if strings.TrimSpace(asset.ProjectName) == "" {
		asset.ProjectName = VideoAssetDefaultProjectName
	}
	now := common.GetTimestamp()
	if asset.CreatedAt == 0 {
		asset.CreatedAt = now
	}
	asset.UpdatedAt = now
	return DB.Create(asset).Error
}
