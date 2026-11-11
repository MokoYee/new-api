package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	sqlitedriver "github.com/glebarez/go-sqlite"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

const VideoAssetURLPrefix = "asset://"

const (
	VideoAssetProviderVVDance        = "vvdance"
	VideoAssetProviderTurboVideo     = "turbo_video"
	VideoAssetProviderECloudDance    = "ecloud_dance"
	VideoAssetProviderBytePlusDance  = "byteplus_dance"
	VideoAssetProviderSeedanceBearer = "seedance_bearer"
	VideoAssetProviderAIPing         = "aiping"
	VideoAssetProviderDXSeedance     = "dx_seedance"
	VideoAssetProviderSophnet        = "sophnet"
	VideoAssetProviderMLSVNEX        = "mlsvnex"
	VideoAssetStatusCompleted        = "completed"
	VideoAssetStatusStale            = "stale"
	VideoAssetStatusRepairing        = "repairing"
	VideoAssetStatusRepairFailed     = "repair_failed"
	VideoAssetStatusRepairUnknown    = "repair_unknown"
	VideoAssetStatusDeleting         = "deleting"
	VideoAssetStatusDeleted          = "deleted"
	VideoAssetErrorPollTimeout       = "asset_poll_timeout"
)

var ErrVideoAssetNotReady = errors.New("video asset is not ready")

type VideoAsset struct {
	ID                     int     `json:"-" gorm:"primaryKey;index:idx_video_assets_provider_poll,priority:5"`
	PublicAssetID          string  `json:"id" gorm:"type:varchar(64);uniqueIndex;not null"`
	UserID                 int     `json:"user_id" gorm:"index;not null"`
	TokenID                int     `json:"token_id" gorm:"index;index:idx_video_assets_token_channel,priority:1;index:idx_video_assets_token_group,priority:1;uniqueIndex:idx_video_assets_token_idem,priority:1"`
	IdempotencyKey         *string `json:"-" gorm:"type:varchar(128);uniqueIndex:idx_video_assets_token_idem,priority:2"`
	RequestFingerprint     string  `json:"-" gorm:"type:varchar(64)"`
	GroupID                int     `json:"-" gorm:"index;index:idx_video_assets_token_group,priority:2"`
	ProjectName            string  `json:"project_name,omitempty" gorm:"type:varchar(255)"`
	Model                  string  `json:"model" gorm:"type:varchar(255);index;not null"`
	ModelFamily            string  `json:"model_family" gorm:"type:varchar(128);index"`
	ChannelID              int     `json:"channel_id" gorm:"index;not null;index:idx_video_assets_token_channel,priority:2"`
	Provider               string  `json:"provider" gorm:"type:varchar(64);index:idx_video_assets_provider_poll,priority:1"`
	MaterialLibraryID      int     `json:"-" gorm:"not null;default:0;index"`
	MaterialLibraryKey     string  `json:"-" gorm:"type:varchar(64);not null;default:'';index"`
	AssetType              string  `json:"asset_type" gorm:"type:varchar(32)"`
	Status                 string  `json:"status" gorm:"type:varchar(32);index:idx_video_assets_provider_poll,priority:2"`
	DisplayName            string  `json:"display_name" gorm:"type:varchar(255)"`
	MimeType               string  `json:"mime_type" gorm:"type:varchar(128)"`
	ImageCategory          string  `json:"image_category" gorm:"type:varchar(64)"`
	SourceURL              string  `json:"source_url" gorm:"type:text"`
	UpstreamRecordID       string  `json:"upstream_record_id" gorm:"type:varchar(128);index"`
	UpstreamAssetID        string  `json:"upstream_asset_id" gorm:"type:varchar(128);index"`
	UpstreamAssetURL       string  `json:"upstream_asset_url" gorm:"type:text;not null"`
	CreationAttemptID      int     `json:"-" gorm:"not null;default:0;index"`
	BindingVersion         int64   `json:"-" gorm:"bigint;not null;default:0"`
	LastUsedAt             int64   `json:"-" gorm:"bigint;not null;default:0;index"`
	RepairLeaseOwner       string  `json:"-" gorm:"type:varchar(128)"`
	RepairLeaseUntil       int64   `json:"-" gorm:"bigint;not null;default:0"`
	RepairCreateStartedAt  int64   `json:"-" gorm:"bigint;not null;default:0"`
	RepairUpstreamRecordID string  `json:"-" gorm:"type:varchar(128)"`
	RepairUpstreamAssetID  string  `json:"-" gorm:"type:varchar(128)"`
	RepairUpstreamAssetURL string  `json:"-" gorm:"type:text"`
	RepairTargetChannelID  int     `json:"-" gorm:"not null;default:0"`
	RepairTargetProvider   string  `json:"-" gorm:"type:varchar(64)"`
	LastRepairedAt         int64   `json:"-" gorm:"bigint;not null;default:0"`
	RawResponse            string  `json:"raw_response" gorm:"type:text"`
	ErrorCode              string  `json:"error_code,omitempty" gorm:"type:varchar(128);not null;default:''"`
	Error                  string  `json:"error" gorm:"type:text"`
	NextPollAt             int64   `json:"next_poll_at" gorm:"bigint;not null;default:0;index:idx_video_assets_provider_poll,priority:4"`
	PollAttempts           int     `json:"poll_attempts" gorm:"not null;default:0"`
	DeletedAt              int64   `json:"deleted_at" gorm:"bigint;not null;default:0;index:idx_video_assets_provider_poll,priority:3;index:idx_video_assets_token_group,priority:3"`
	CreatedAt              int64   `json:"created_at" gorm:"bigint"`
	UpdatedAt              int64   `json:"updated_at" gorm:"bigint"`
}

func (a *VideoAsset) PublicAssetURL() string {
	if a == nil || strings.TrimSpace(a.PublicAssetID) == "" {
		return ""
	}
	return VideoAssetURLPrefix + a.PublicAssetID
}

func NewVideoAssetID() string {
	return "asset-" + time.Now().UTC().Format("20060102150405") + "-" + strings.ToLower(common.GetRandomString(5))
}

// IsVideoAssetPublicIDConflict 仅识别平台素材公开 ID 的唯一索引冲突。
// 幂等键等其他唯一约束必须交给调用方处理，不能通过更换素材 ID 掩盖。
func IsVideoAssetPublicIDConflict(err error) bool {
	if err == nil {
		return false
	}
	const publicIDIndex = "idx_video_assets_public_asset_id"
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		return mysqlErr.Number == 1062 && strings.Contains(strings.ToLower(mysqlErr.Message), publicIDIndex)
	}
	var postgresErr *pgconn.PgError
	if errors.As(err, &postgresErr) {
		return postgresErr.Code == "23505" && strings.EqualFold(postgresErr.ConstraintName, publicIDIndex)
	}
	var sqliteErr *sqlitedriver.Error
	if errors.As(err, &sqliteErr) {
		return sqliteErr.Code() == 2067 && strings.Contains(strings.ToLower(sqliteErr.Error()), "video_assets.public_asset_id")
	}
	return false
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

// GetVideoAssetByPublicIDForRoot 仅供 Root 诊断接口使用，按平台公开素材 ID 查询。
// 普通素材接口必须继续使用 TokenID 边界，不能复用此方法绕过租户隔离。
func GetVideoAssetByPublicIDForRoot(publicAssetID string) (*VideoAsset, bool, error) {
	publicAssetID = NormalizeVideoAssetID(publicAssetID)
	if publicAssetID == "" {
		return nil, false, nil
	}
	var asset VideoAsset
	err := DB.Where("public_asset_id = ? and deleted_at = ?", publicAssetID, 0).First(&asset).Error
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

// GetRepairableTurboVideoAssetsByTokenAndPublicIDs 批量读取当前 Token 实际上传并登记过的 Turbo 素材。
// 同时包含统一 Action 素材和历史 /api/v1/assets 门面素材，不允许回退到 UserID。
func GetRepairableTurboVideoAssetsByTokenAndPublicIDs(tokenID int, publicAssetIDs []string) ([]*VideoAsset, error) {
	if tokenID <= 0 || len(publicAssetIDs) == 0 {
		return nil, nil
	}
	var assets []*VideoAsset
	err := DB.Where("token_id = ? and public_asset_id IN ? and provider = ? and deleted_at = ?", tokenID, publicAssetIDs, VideoAssetProviderTurboVideo, 0).
		Find(&assets).Error
	return assets, err
}

// GetRepairableUnifiedVideoAssetsByTokenAndPublicIDs 读取当前 Token 真实登记过的统一视频素材。
// 查询不按 UserID 回退，也不接受未接入统一素材适配器的普通视频资产记录。
func GetRepairableUnifiedVideoAssetsByTokenAndPublicIDs(tokenID int, publicAssetIDs, providers []string) ([]*VideoAsset, error) {
	if tokenID <= 0 || len(publicAssetIDs) == 0 || len(publicAssetIDs) > maxVideoAssetFilterItems || len(providers) == 0 {
		return nil, nil
	}
	var assets []*VideoAsset
	err := DB.Where(
		"token_id = ? and public_asset_id IN ? and provider IN ? and deleted_at = ?",
		tokenID,
		publicAssetIDs,
		providers,
		0,
	).Find(&assets).Error
	return assets, err
}

func FindOldestEvictableVideoAssetForChannels(ctx context.Context, libraryKey string, channelIDs []int, provider string, protectedAfter int64) (*VideoAsset, bool, error) {
	libraryKey = strings.TrimSpace(libraryKey)
	provider = strings.TrimSpace(provider)
	if libraryKey == "" || len(channelIDs) == 0 || provider == "" {
		return nil, false, gorm.ErrInvalidData
	}

	now := common.GetTimestamp()
	hotPrimary := DB.WithContext(ctx).
		Table("video_assets AS hot_primary").
		Select("1").
		Where("hot_primary.channel_id IN ?", channelIDs).
		Where("(hot_primary.material_library_key = ? OR hot_primary.material_library_key = ?)", libraryKey, "").
		Where("hot_primary.provider = video_assets.provider").
		Where("hot_primary.upstream_asset_id = video_assets.upstream_asset_id").
		Where("hot_primary.status = ? and hot_primary.deleted_at = ?", VideoAssetStatusCompleted, 0).
		Where("(hot_primary.last_used_at >= ? OR hot_primary.repair_lease_until > ?)", protectedAfter, now)
	blockedPrimary := DB.WithContext(ctx).
		Table("video_assets AS blocked_primary").
		Select("1").
		Where("blocked_primary.channel_id IN ?", channelIDs).
		Where("(blocked_primary.material_library_key = ? OR blocked_primary.material_library_key = ?)", libraryKey, "").
		Where("blocked_primary.provider = video_assets.provider").
		Where("blocked_primary.upstream_asset_id = video_assets.upstream_asset_id").
		Where("blocked_primary.deleted_at = ?", 0).
		Where("blocked_primary.status NOT IN ?", []string{
			VideoAssetStatusCompleted, "failed", VideoAssetStatusStale,
			VideoAssetStatusRepairFailed, VideoAssetStatusRepairUnknown, VideoAssetStatusDeleted,
		})
	hotBinding := DB.WithContext(ctx).
		Table("video_asset_bindings AS hot_binding").
		Select("1").
		Where("hot_binding.library_key = ?", libraryKey).
		Where("hot_binding.provider = video_assets.provider").
		Where("hot_binding.upstream_asset_id = video_assets.upstream_asset_id").
		Where("hot_binding.status = ?", VideoAssetBindingStatusActive).
		Where("(hot_binding.last_used_at >= ? OR hot_binding.binding_lease_until > ?)", protectedAfter, now)
	blockedBinding := DB.WithContext(ctx).
		Table("video_asset_bindings AS blocked_binding").
		Select("1").
		Where("blocked_binding.library_key = ?", libraryKey).
		Where("blocked_binding.provider = video_assets.provider").
		Where("blocked_binding.upstream_asset_id = video_assets.upstream_asset_id").
		Where("blocked_binding.status NOT IN ?", []string{
			VideoAssetBindingStatusActive, VideoAssetBindingStatusFailed, VideoAssetBindingStatusStale,
		})

	var asset VideoAsset
	query := DB.WithContext(ctx).
		Select("id", "public_asset_id", "token_id", "channel_id", "provider", "upstream_record_id", "upstream_asset_id", "binding_version", "last_used_at", "status", "created_at").
		Where("channel_id IN ? and provider = ? and status = ? and deleted_at = ?", channelIDs, provider, VideoAssetStatusCompleted, 0).
		Where("(material_library_key = ? OR material_library_key = ?)", libraryKey, "").
		Where("upstream_asset_id <> ?", "").
		Where("last_used_at < ?", protectedAfter)
	result := query.
		Where("NOT EXISTS (?)", hotPrimary).
		Where("NOT EXISTS (?)", blockedPrimary).
		Where("NOT EXISTS (?)", hotBinding).
		Where("NOT EXISTS (?)", blockedBinding).
		// 自增主键稳定表达创建先后；渠道租约保证同一渠道每次只选择一个候选。
		Order("id asc").
		Limit(1).
		Find(&asset)
	if result.Error != nil {
		return nil, false, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, false, nil
	}
	return &asset, true, nil
}

func TouchVideoAsset(id int) error {
	if id <= 0 {
		return gorm.ErrInvalidData
	}
	now := common.GetTimestamp()
	result := DB.Model(&VideoAsset{}).
		Where("id = ? and status NOT IN ? and deleted_at = ?", id, []string{VideoAssetStatusDeleting, VideoAssetStatusDeleted}, 0).
		Updates(map[string]any{"last_used_at": now, "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		var eligibleCount int64
		verifyErr := DB.Model(&VideoAsset{}).
			Where("id = ? and status NOT IN ? and deleted_at = ?", id, []string{VideoAssetStatusDeleting, VideoAssetStatusDeleted}, 0).
			Count(&eligibleCount).Error
		if verifyErr != nil {
			return verifyErr
		}
		// MySQL 默认只统计实际发生变化的行；同一秒内重复 touch 时，0 行不代表素材不可用。
		if eligibleCount == 1 {
			return nil
		}
		return ErrVideoAssetNotReady
	}
	return nil
}

func TouchVideoAssets(ids []int) error {
	if len(ids) == 0 {
		return nil
	}
	uniqueIDs := make([]int, 0, len(ids))
	seen := make(map[int]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return gorm.ErrInvalidData
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	now := common.GetTimestamp()
	result := DB.Model(&VideoAsset{}).
		Where("id IN ? and status NOT IN ? and deleted_at = ?", uniqueIDs, []string{VideoAssetStatusDeleting, VideoAssetStatusDeleted}, 0).
		Updates(map[string]any{"last_used_at": now, "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != int64(len(uniqueIDs)) {
		var eligibleCount int64
		verifyErr := DB.Model(&VideoAsset{}).
			Where("id IN ? and status NOT IN ? and deleted_at = ?", uniqueIDs, []string{VideoAssetStatusDeleting, VideoAssetStatusDeleted}, 0).
			Count(&eligibleCount).Error
		if verifyErr != nil {
			return verifyErr
		}
		// 批量更新同样不能直接用 RowsAffected 判断；只有不满足条件的素材才算真正失败。
		if eligibleCount == int64(len(uniqueIDs)) {
			return nil
		}
		return ErrVideoAssetNotReady
	}
	return nil
}

func UpdateVideoAssetMaterialLibrary(id, materialLibraryID int, libraryKey string, bindingVersion int64) error {
	libraryKey = strings.TrimSpace(libraryKey)
	if id <= 0 || materialLibraryID <= 0 || libraryKey == "" || bindingVersion < 0 {
		return gorm.ErrInvalidData
	}
	// 旧任务的惰性回填不能把已换绑素材的库信息改回历史值，未命中时交给后续请求补齐。
	return DB.Model(&VideoAsset{}).Where("id = ? and binding_version = ? and deleted_at = ?", id, bindingVersion, 0).
		Updates(map[string]any{
			"material_library_id": materialLibraryID, "material_library_key": libraryKey,
			"updated_at": common.GetTimestamp(),
		}).Error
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
	Provider       string
	Providers      []string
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

// ListVideoAssetsByTokenAndGroup 返回当前 Token 的本地素材记录，同时兼容未归组素材。
func ListVideoAssetsByTokenAndGroup(query VideoAssetGroupAssetListQuery) ([]*VideoAsset, int64, error) {
	if query.TokenID <= 0 {
		return nil, 0, nil
	}
	if len(query.Providers) > maxVideoAssetFilterItems || len(query.GroupIDs) > maxVideoAssetFilterItems || len(query.PublicAssetIDs) > maxVideoAssetFilterItems ||
		len(query.ProjectNames) > maxVideoAssetFilterItems || len(query.Names) > maxVideoAssetFilterItems ||
		len(query.AssetTypes) > maxVideoAssetFilterItems || len(query.Statuses) > maxVideoAssetFilterItems {
		return nil, 0, gorm.ErrInvalidData
	}
	assetTable := DB.NamingStrategy.TableName("VideoAsset")
	groupTable := DB.NamingStrategy.TableName("VideoAssetGroup")
	db := DB.Model(&VideoAsset{}).
		Joins("LEFT JOIN "+groupTable+" AS asset_group_filter ON asset_group_filter.id = "+assetTable+".group_id AND asset_group_filter.token_id = "+assetTable+".token_id AND asset_group_filter.status = ? AND asset_group_filter.deleted_at = ?", VideoAssetGroupStatusActive, 0).
		Where(assetTable+".token_id = ? and "+assetTable+".deleted_at = ? and ("+assetTable+".group_id = ? OR asset_group_filter.id IS NOT NULL)", query.TokenID, 0, 0)
	if provider := strings.TrimSpace(query.Provider); provider != "" {
		db = db.Where(assetTable+".provider = ?", provider)
	} else if len(query.Providers) > 0 {
		db = db.Where(assetTable+".provider IN ?", query.Providers)
	}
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
		db = db.Where(assetTable+".project_name = ? and ("+assetTable+".group_id = ? OR asset_group_filter.project_name = ?)", projectName, 0, projectName)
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
		db = db.Where("("+assetTable+".group_id = ? OR asset_group_filter.group_type = ?)", 0, groupType)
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
	// CreationAttemptStatus 仅用于没有素材终态的创建结果未知场景，不改变客户可见状态。
	CreationAttemptStatus string
	PublicAssetID         *string
	GroupID               *int
	ProjectName           *string
	DisplayName           *string
	UpstreamRecordID      *string
	UpstreamAssetID       *string
	UpstreamAssetURL      *string
	Status                *string
	RawResponse           *string
	ErrorCode             *string
	Error                 *string
	NextPollAt            *int64
	PollAttempts          *int
	RequireStatus         *string
	// RequireBindingVersion 防止旧详情查询覆盖并发修复后的新绑定，即使前后状态都是 completed。
	RequireBindingVersion *int64
}

// VideoAssetRepairBinding 是素材修复完成后准备原子替换的上游绑定。
type VideoAssetRepairBinding struct {
	ChannelID          int
	Provider           string
	MaterialLibraryID  int
	MaterialLibraryKey string
	UpstreamRecordID   string
	UpstreamAssetID    string
	UpstreamAssetURL   string
	Status             string
	RawResponse        string
	Error              string
}

// ClaimVideoAssetRepair 通过绑定版本和旧上游 ID原子抢占有限期修复租约。
// 调用方只能在抢占成功后访问上游，且不得在数据库事务内执行远程调用。
func ClaimVideoAssetRepair(tokenID int, publicAssetID string, channelID int, provider, expectedUpstreamAssetID string, expectedBindingVersion int64, leaseOwner string, leaseUntil int64) (*VideoAsset, bool, error) {
	return ClaimVideoAssetRepairToChannel(
		tokenID, publicAssetID, channelID, provider, expectedUpstreamAssetID,
		expectedBindingVersion, channelID, provider, leaseOwner, leaseUntil,
	)
}

// ClaimVideoAssetRepairToChannel 以旧绑定作为 CAS 条件，并记录本次修复的目标渠道。
// 目标渠道可以与旧绑定不同，但只有当前租约持有者能提交新的绑定。
func ClaimVideoAssetRepairToChannel(tokenID int, publicAssetID string, channelID int, provider, expectedUpstreamAssetID string, expectedBindingVersion int64, targetChannelID int, targetProvider, leaseOwner string, leaseUntil int64) (*VideoAsset, bool, error) {
	publicAssetID = NormalizeVideoAssetID(publicAssetID)
	provider = strings.TrimSpace(provider)
	targetProvider = strings.TrimSpace(targetProvider)
	expectedUpstreamAssetID = NormalizeVideoAssetID(expectedUpstreamAssetID)
	leaseOwner = strings.TrimSpace(leaseOwner)
	if tokenID <= 0 || publicAssetID == "" || channelID <= 0 || provider == "" || expectedUpstreamAssetID == "" ||
		expectedBindingVersion < 0 || targetChannelID <= 0 || targetProvider == "" || leaseOwner == "" || leaseUntil <= common.GetTimestamp() {
		return nil, false, gorm.ErrInvalidData
	}

	now := common.GetTimestamp()
	baseQuery := func() *gorm.DB {
		return DB.Model(&VideoAsset{}).
			Where("token_id = ? and public_asset_id = ? and channel_id = ? and provider = ? and binding_version = ? and upstream_asset_id = ? and deleted_at = ?", tokenID, publicAssetID, channelID, provider, expectedBindingVersion, expectedUpstreamAssetID, 0)
	}
	claimResult := baseQuery().
		Where("status IN ?", []string{VideoAssetStatusCompleted, VideoAssetStatusStale}).
		Updates(map[string]any{
			"status":                    VideoAssetStatusRepairing,
			"repair_lease_owner":        leaseOwner,
			"repair_lease_until":        leaseUntil,
			"repair_create_started_at":  0,
			"repair_upstream_record_id": "",
			"repair_upstream_asset_id":  "",
			"repair_upstream_asset_url": "",
			"repair_target_channel_id":  targetChannelID,
			"repair_target_provider":    targetProvider,
			"error":                     "",
			"updated_at":                now,
		})
	if claimResult.Error != nil {
		return nil, false, claimResult.Error
	}
	if claimResult.RowsAffected == 1 {
		asset, found, err := GetVideoAssetByTokenAndPublicID(tokenID, publicAssetID)
		return asset, found, err
	}

	asset, found, err := GetVideoAssetByTokenAndPublicID(tokenID, publicAssetID)
	if err != nil || !found {
		return asset, false, err
	}
	if asset.ChannelID != channelID || asset.Provider != provider || asset.BindingVersion != expectedBindingVersion || NormalizeVideoAssetID(asset.UpstreamAssetID) != expectedUpstreamAssetID {
		return asset, false, nil
	}
	if asset.Status != VideoAssetStatusRepairing || asset.RepairLeaseUntil > now {
		return asset, false, nil
	}

	expiredLeaseQuery := baseQuery().
		Where("status = ? and repair_lease_owner = ? and repair_lease_until = ?", VideoAssetStatusRepairing, asset.RepairLeaseOwner, asset.RepairLeaseUntil)
	// CreateAsset 已开始但没有任何可续查的候选标识时，无法判断 POST 是否成功；
	// 禁止过期接管后重复创建。异步供应商可能先返回记录 ID，稍后才生成最终素材 ID。
	hasRepairCandidate := strings.TrimSpace(asset.RepairUpstreamRecordID) != "" || NormalizeVideoAssetID(asset.RepairUpstreamAssetID) != ""
	if asset.RepairCreateStartedAt > 0 && !hasRepairCandidate {
		unknownResult := updateVideoAssetCreationState(expiredLeaseQuery, DB.Model(&VideoAsset{}).Select("creation_attempt_id").Where("id = ?", asset.ID), map[string]any{
			"status":             VideoAssetStatusRepairUnknown,
			"repair_lease_owner": "",
			"repair_lease_until": 0,
			"error":              "upstream asset repair result is unknown",
			"updated_at":         now,
		}, VideoAssetCreationStatusUnknown, "", "", "", "upstream asset repair result is unknown")
		if unknownResult.Error != nil {
			return nil, false, unknownResult.Error
		}
		latest, latestFound, lookupErr := GetVideoAssetByTokenAndPublicID(tokenID, publicAssetID)
		if lookupErr != nil || latestFound {
			return latest, false, lookupErr
		}
		return nil, false, gorm.ErrRecordNotFound
	}

	updates := map[string]any{
		"repair_lease_owner": leaseOwner,
		"repair_lease_until": leaseUntil,
		"error":              "",
		"updated_at":         now,
	}
	targetChanged := asset.RepairTargetChannelID > 0 && asset.RepairTargetChannelID != targetChannelID ||
		strings.TrimSpace(asset.RepairTargetProvider) != "" && strings.TrimSpace(asset.RepairTargetProvider) != targetProvider
	if targetChanged {
		// 旧目标已经返回可续查标识，因此不会重复创建同一个未知请求。
		// 当前单绑定模型不保留旧渠道副本，切换目标时丢弃旧候选并在新渠道按需重传。
		updates["repair_target_channel_id"] = targetChannelID
		updates["repair_target_provider"] = targetProvider
		updates["repair_create_started_at"] = 0
		updates["repair_upstream_record_id"] = ""
		updates["repair_upstream_asset_id"] = ""
		updates["repair_upstream_asset_url"] = ""
	} else if asset.RepairTargetChannelID == 0 && strings.TrimSpace(asset.RepairTargetProvider) == "" {
		// 兼容旧版未记录目标渠道的修复候选。旧逻辑只允许同渠道修复，
		// 因此用本次已校验的目标补齐语义不会改变原候选的归属。
		updates["repair_target_channel_id"] = targetChannelID
		updates["repair_target_provider"] = targetProvider
	}
	if !targetChanged && asset.RepairCreateStartedAt == 0 {
		updates["repair_target_channel_id"] = targetChannelID
		updates["repair_target_provider"] = targetProvider
		updates["repair_upstream_record_id"] = ""
		updates["repair_upstream_asset_id"] = ""
		updates["repair_upstream_asset_url"] = ""
	}
	if targetChanged {
		claimResult = updateVideoAssetCreationState(expiredLeaseQuery, DB.Model(&VideoAsset{}).Select("creation_attempt_id").Where("id = ?", asset.ID), updates,
			VideoAssetCreationStatusFailed, "", "", "asset_repair_target_changed", "asset repair target changed before activation")
	} else {
		claimResult = expiredLeaseQuery.Updates(updates)
	}
	if claimResult.Error != nil {
		return nil, false, claimResult.Error
	}
	latest, latestFound, lookupErr := GetVideoAssetByTokenAndPublicID(tokenID, publicAssetID)
	if lookupErr != nil || latestFound {
		return latest, claimResult.RowsAffected == 1, lookupErr
	}
	return nil, false, gorm.ErrRecordNotFound
}

// RequeueFailedVideoAssetRepair 对明确匹配的历史失败状态执行一次 CAS 重排队。
// 调用方必须提供原绑定和原错误文案，避免把其它终态失败误恢复为可重试状态。
func RequeueFailedVideoAssetRepair(tokenID int, publicAssetID string, channelID int, provider, expectedUpstreamAssetID string, expectedBindingVersion int64, expectedError string) (bool, error) {
	publicAssetID = NormalizeVideoAssetID(publicAssetID)
	provider = strings.TrimSpace(provider)
	expectedUpstreamAssetID = NormalizeVideoAssetID(expectedUpstreamAssetID)
	expectedError = strings.TrimSpace(expectedError)
	if tokenID <= 0 || publicAssetID == "" || channelID <= 0 || provider == "" || expectedUpstreamAssetID == "" || expectedBindingVersion < 0 || expectedError == "" {
		return false, gorm.ErrInvalidData
	}
	result := DB.Model(&VideoAsset{}).
		Where("token_id = ? and public_asset_id = ? and channel_id = ? and provider = ? and binding_version = ? and upstream_asset_id = ? and status = ? and error = ? and deleted_at = ?", tokenID, publicAssetID, channelID, provider, expectedBindingVersion, expectedUpstreamAssetID, VideoAssetStatusRepairFailed, expectedError, 0).
		Updates(map[string]any{
			"status":     VideoAssetStatusStale,
			"error":      "",
			"updated_at": common.GetTimestamp(),
		})
	return result.RowsAffected == 1, result.Error
}

// MarkVideoAssetRepairCreateStarted 在发送不可安全重试的 CreateAsset 前持久化阶段标记。
func MarkVideoAssetRepairCreateStarted(tokenID int, publicAssetID, leaseOwner string, bindingVersion int64) (bool, error) {
	if tokenID <= 0 || bindingVersion < 0 || strings.TrimSpace(leaseOwner) == "" {
		return false, gorm.ErrInvalidData
	}
	now := common.GetTimestamp()
	result := DB.Model(&VideoAsset{}).
		Where("token_id = ? and public_asset_id = ? and status = ? and repair_lease_owner = ? and binding_version = ? and repair_create_started_at = ? and deleted_at = ?", tokenID, NormalizeVideoAssetID(publicAssetID), VideoAssetStatusRepairing, strings.TrimSpace(leaseOwner), bindingVersion, 0, 0).
		Updates(map[string]any{
			"repair_create_started_at": now,
			"updated_at":               now,
		})
	return result.RowsAffected == 1, result.Error
}

// SaveVideoAssetRepairCandidate 保存已经创建但尚未确认可用的新上游素材。
func SaveVideoAssetRepairCandidate(tokenID int, publicAssetID, leaseOwner string, bindingVersion int64, upstreamRecordID, upstreamAssetID, upstreamAssetURL string) (bool, error) {
	upstreamRecordID = strings.TrimSpace(upstreamRecordID)
	upstreamAssetID = NormalizeVideoAssetID(upstreamAssetID)
	upstreamAssetURL = strings.TrimSpace(upstreamAssetURL)
	if tokenID <= 0 || bindingVersion < 0 || strings.TrimSpace(leaseOwner) == "" || (upstreamRecordID == "" && upstreamAssetID == "") {
		return false, gorm.ErrInvalidData
	}
	query := DB.Model(&VideoAsset{}).
		Where("token_id = ? and public_asset_id = ? and status = ? and repair_lease_owner = ? and binding_version = ? and repair_create_started_at > ? and deleted_at = ?", tokenID, NormalizeVideoAssetID(publicAssetID), VideoAssetStatusRepairing, strings.TrimSpace(leaseOwner), bindingVersion, 0, 0)
	result := updateVideoAssetCreationState(query, DB.Model(&VideoAsset{}).Select("creation_attempt_id").Where("token_id = ? and public_asset_id = ?", tokenID, NormalizeVideoAssetID(publicAssetID)), map[string]any{
		"repair_upstream_record_id": upstreamRecordID,
		"repair_upstream_asset_id":  upstreamAssetID,
		"repair_upstream_asset_url": upstreamAssetURL,
		"updated_at":                common.GetTimestamp(),
	}, VideoAssetCreationStatusPending, upstreamRecordID, upstreamAssetID, "", "")
	if result.Error != nil || result.RowsAffected != 0 {
		return result.RowsAffected == 1, result.Error
	}
	// WARNING: 接管租约后同秒续存已有候选，MySQL 可能报告零行变更。
	// 只有原 CAS 条件仍成立且候选内容完全一致时才视为幂等成功，不能掩盖租约接管或删除。
	var current VideoAsset
	err := query.Select("repair_upstream_record_id", "repair_upstream_asset_id", "repair_upstream_asset_url").Take(&current).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return current.RepairUpstreamRecordID == upstreamRecordID && current.RepairUpstreamAssetID == upstreamAssetID &&
		current.RepairUpstreamAssetURL == upstreamAssetURL, nil
}

// ExpireVideoAssetRepairLease 提前结束当前租约但保留候选绑定，供后续请求安全续查。
func ExpireVideoAssetRepairLease(tokenID int, publicAssetID, leaseOwner string, bindingVersion int64) (bool, error) {
	if tokenID <= 0 || bindingVersion < 0 || strings.TrimSpace(leaseOwner) == "" {
		return false, gorm.ErrInvalidData
	}
	result := DB.Model(&VideoAsset{}).
		Where("token_id = ? and public_asset_id = ? and status = ? and repair_lease_owner = ? and binding_version = ? and deleted_at = ?", tokenID, NormalizeVideoAssetID(publicAssetID), VideoAssetStatusRepairing, strings.TrimSpace(leaseOwner), bindingVersion, 0).
		Updates(map[string]any{
			"repair_lease_until": 0,
			"updated_at":         common.GetTimestamp(),
		})
	return result.RowsAffected == 1, result.Error
}

// CompleteVideoAssetRepair 仅允许当前租约持有者替换预期版本的绑定。
func CompleteVideoAssetRepair(tokenID int, publicAssetID, leaseOwner string, bindingVersion int64, binding VideoAssetRepairBinding) (bool, error) {
	status := strings.TrimSpace(binding.Status)
	if status == "" {
		status = VideoAssetStatusCompleted
	}
	upstreamAssetID := NormalizeVideoAssetID(binding.UpstreamAssetID)
	leaseOwner = strings.TrimSpace(leaseOwner)
	if tokenID <= 0 || bindingVersion < 0 || leaseOwner == "" || upstreamAssetID == "" || status != VideoAssetStatusCompleted {
		return false, gorm.ErrInvalidData
	}
	asset, found, err := GetVideoAssetByTokenAndPublicID(tokenID, publicAssetID)
	if err != nil {
		return false, err
	}
	if !found {
		return false, nil
	}
	if asset.Status != VideoAssetStatusRepairing || asset.RepairLeaseOwner != leaseOwner || asset.BindingVersion != bindingVersion {
		return false, nil
	}
	targetChannelID := binding.ChannelID
	if targetChannelID <= 0 {
		targetChannelID = asset.RepairTargetChannelID
	}
	targetProvider := strings.TrimSpace(binding.Provider)
	if targetProvider == "" {
		targetProvider = strings.TrimSpace(asset.RepairTargetProvider)
	}
	if targetChannelID <= 0 || targetProvider == "" {
		return false, gorm.ErrInvalidData
	}
	// 同渠道旧调用未携带库信息时沿用已登记身份，跨渠道必须由服务显式提供目标库。
	if binding.MaterialLibraryKey == "" && targetChannelID == asset.ChannelID && targetProvider == asset.Provider {
		binding.MaterialLibraryID, binding.MaterialLibraryKey = asset.MaterialLibraryID, asset.MaterialLibraryKey
	}
	completed := false
	err = DB.Transaction(func(tx *gorm.DB) error {
		now := common.GetTimestamp()
		query := tx.Model(&VideoAsset{}).
			Where("token_id = ? and public_asset_id = ? and status = ? and repair_lease_owner = ? and binding_version = ? and repair_upstream_asset_id = ? and repair_target_channel_id = ? and repair_target_provider = ? and deleted_at = ?", tokenID, NormalizeVideoAssetID(publicAssetID), VideoAssetStatusRepairing, leaseOwner, bindingVersion, upstreamAssetID, targetChannelID, targetProvider, 0)
		result := updateVideoAssetCreationState(query, tx.Model(&VideoAsset{}).Select("creation_attempt_id").Where("token_id = ? and public_asset_id = ?", tokenID, NormalizeVideoAssetID(publicAssetID)), map[string]any{
			"channel_id": targetChannelID,
			"provider":   targetProvider,
			// WARNING: 新上游 ID 和目标库必须同时切换，不能让修复成功的素材继续挂在旧库快照。
			"material_library_id":       binding.MaterialLibraryID,
			"material_library_key":      strings.TrimSpace(binding.MaterialLibraryKey),
			"upstream_record_id":        strings.TrimSpace(binding.UpstreamRecordID),
			"upstream_asset_id":         upstreamAssetID,
			"upstream_asset_url":        strings.TrimSpace(binding.UpstreamAssetURL),
			"status":                    status,
			"raw_response":              binding.RawResponse,
			"error_code":                "",
			"error":                     binding.Error,
			"binding_version":           bindingVersion + 1,
			"repair_lease_owner":        "",
			"repair_lease_until":        0,
			"repair_create_started_at":  0,
			"repair_upstream_record_id": "",
			"repair_upstream_asset_id":  "",
			"repair_upstream_asset_url": "",
			"repair_target_channel_id":  0,
			"repair_target_provider":    "",
			"last_repaired_at":          now,
			"next_poll_at":              0,
			"poll_attempts":             0,
			"updated_at":                now,
		}, VideoAssetCreationStatusActive, binding.UpstreamRecordID, upstreamAssetID, "", "")
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		completed = true
		// 旧主记录修复与同库快照一起提交，防止迟到 GetAsset 再次看到旧上游 ID。
		if binding.MaterialLibraryKey == "" || asset.MaterialLibraryKey != binding.MaterialLibraryKey {
			return nil
		}
		return tx.Model(&VideoAssetBinding{}).
			Where("source_asset_id = ? and target_token_id = ? and library_key = ? and upstream_asset_id = ? and is_primary = ? and status IN ? and binding_lease_until <= ?",
				asset.PublicAssetID, tokenID, binding.MaterialLibraryKey, asset.UpstreamAssetID, true,
				[]string{VideoAssetBindingStatusActive, VideoAssetBindingStatusPending}, now).
			Updates(map[string]any{
				"upstream_record_id": binding.UpstreamRecordID, "upstream_asset_id": upstreamAssetID,
				"upstream_asset_url": binding.UpstreamAssetURL, "raw_response": binding.RawResponse,
				"status": VideoAssetBindingStatusActive, "error_code": "", "error": binding.Error,
				"creation_attempt_id": asset.CreationAttemptID, "create_started_at": 0,
				"last_verified_at": now, "next_poll_at": 0, "binding_version": gorm.Expr("binding_version + ?", 1), "updated_at": now,
			}).Error
	})
	return completed && err == nil, err
}

// FailVideoAssetRepair 释放当前修复租约；结果未知时使用 repair_unknown 阻止自动重复 POST。
func FailVideoAssetRepair(tokenID int, publicAssetID, leaseOwner string, bindingVersion int64, status, message string, clearCandidate bool) (bool, error) {
	status = strings.TrimSpace(status)
	if tokenID <= 0 || bindingVersion < 0 || strings.TrimSpace(leaseOwner) == "" ||
		(status != VideoAssetStatusStale && status != VideoAssetStatusRepairFailed && status != VideoAssetStatusRepairUnknown) {
		return false, gorm.ErrInvalidData
	}
	updates := map[string]any{
		"status":                   status,
		"error":                    message,
		"repair_lease_owner":       "",
		"repair_lease_until":       0,
		"updated_at":               common.GetTimestamp(),
		"repair_target_channel_id": 0,
		"repair_target_provider":   "",
	}
	if clearCandidate {
		updates["repair_create_started_at"] = 0
		updates["repair_upstream_record_id"] = ""
		updates["repair_upstream_asset_id"] = ""
		updates["repair_upstream_asset_url"] = ""
	}
	creationStatus := VideoAssetCreationStatusFailed
	if status == VideoAssetStatusRepairUnknown {
		creationStatus = VideoAssetCreationStatusUnknown
	}
	query := DB.Model(&VideoAsset{}).
		Where("token_id = ? and public_asset_id = ? and status = ? and repair_lease_owner = ? and binding_version = ? and deleted_at = ?", tokenID, NormalizeVideoAssetID(publicAssetID), VideoAssetStatusRepairing, strings.TrimSpace(leaseOwner), bindingVersion, 0)
	result := updateVideoAssetCreationState(query, DB.Model(&VideoAsset{}).Select("creation_attempt_id").Where("token_id = ? and public_asset_id = ?", tokenID, NormalizeVideoAssetID(publicAssetID)), updates, creationStatus, "", "", "", message)
	return result.RowsAffected == 1, result.Error
}

// FailVideoAssetProcessingTimeout 终止查询方已确认超时的同一轮创建或修复。
// 只有真正完成状态转换的请求返回 true，用于避免并发 GetAsset 重复记录超时日志。
func FailVideoAssetProcessingTimeout(asset *VideoAsset, message string) (bool, error) {
	if asset == nil || asset.ID <= 0 || asset.TokenID <= 0 {
		return false, gorm.ErrInvalidData
	}
	query := DB.Model(&VideoAsset{}).
		Where("id = ? and token_id = ? and public_asset_id = ? and status = ? and binding_version = ? and deleted_at = ?",
			asset.ID, asset.TokenID, asset.PublicAssetID, asset.Status, asset.BindingVersion, 0)
	status := "failed"
	switch asset.Status {
	case "pending":
		query = query.Where("created_at = ?", asset.CreatedAt)
	case VideoAssetStatusRepairing:
		// 同一版本也可能已经被其他节点接管；必须同时匹配修复租约和候选，不能终止新一轮修复。
		query = query.Where("repair_lease_owner = ? and repair_lease_until = ? and repair_create_started_at = ? and repair_upstream_asset_id = ? and repair_upstream_record_id = ? and repair_target_channel_id = ? and repair_target_provider = ?",
			asset.RepairLeaseOwner, asset.RepairLeaseUntil, asset.RepairCreateStartedAt, asset.RepairUpstreamAssetID, asset.RepairUpstreamRecordID, asset.RepairTargetChannelID, asset.RepairTargetProvider)
		status = VideoAssetStatusRepairFailed
	default:
		return false, nil
	}
	result := updateVideoAssetCreationState(query, DB.Model(&VideoAsset{}).Select("creation_attempt_id").Where("id = ?", asset.ID), map[string]any{
		"status": status, "error_code": VideoAssetErrorPollTimeout, "error": message,
		"repair_lease_owner": "", "repair_lease_until": 0, "next_poll_at": 0,
		"updated_at": common.GetTimestamp(),
	}, VideoAssetCreationStatusTimeout, "", "", VideoAssetErrorPollTimeout, message)
	return result.RowsAffected == 1, result.Error
}

// UpdateVideoAssetByTokenAndPublicID 按 Token 权限边界更新统一素材记录。
func UpdateVideoAssetByTokenAndPublicID(tokenID int, publicAssetID string, update VideoAssetUpdate) (bool, error) {
	publicAssetID = NormalizeVideoAssetID(publicAssetID)
	if tokenID <= 0 || publicAssetID == "" {
		return false, nil
	}
	updates := make(map[string]any, 13)
	if update.PublicAssetID != nil {
		replacement := NormalizeVideoAssetID(*update.PublicAssetID)
		if replacement == "" {
			return false, gorm.ErrInvalidData
		}
		updates["public_asset_id"] = replacement
	}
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
	if update.ErrorCode != nil {
		updates["error_code"] = *update.ErrorCode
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
	if update.RequireBindingVersion != nil {
		db = db.Where("binding_version = ?", *update.RequireBindingVersion)
	}
	var result *gorm.DB
	creationStatus := update.CreationAttemptStatus
	if update.Status != nil {
		switch *update.Status {
		case VideoAssetStatusCompleted:
			creationStatus = VideoAssetCreationStatusActive
		case "pending":
			creationStatus = VideoAssetCreationStatusPending
		case "failed":
			creationStatus = VideoAssetCreationStatusFailed
		}
	}
	if creationStatus == "" {
		result = db.Updates(updates)
	} else {
		upstreamRecordID, _ := updates["upstream_record_id"].(string)
		upstreamAssetID, _ := updates["upstream_asset_id"].(string)
		errorCode, _ := updates["error_code"].(string)
		message, _ := updates["error"].(string)
		result = updateVideoAssetCreationState(db, DB.Model(&VideoAsset{}).Select("creation_attempt_id").Where("token_id = ? and public_asset_id = ?", tokenID, publicAssetID), updates,
			creationStatus, upstreamRecordID, upstreamAssetID, errorCode, message)
	}
	if result.Error != nil || result.RowsAffected == 1 {
		return result.RowsAffected == 1, result.Error
	}
	// MySQL 默认只统计实际变更行；幂等更新同值时需再确认资源确实存在。
	asset, found, err := GetVideoAssetByTokenAndPublicID(tokenID, publicAssetID)
	if err != nil || !found {
		return found, err
	}
	if update.RequireBindingVersion != nil && asset.BindingVersion != *update.RequireBindingVersion {
		return false, nil
	}
	if update.RequireStatus == nil {
		return true, nil
	}
	if asset.Status == *update.RequireStatus {
		return true, nil
	}
	// CAS 期间可能已有轮询流程把素材推进到本次更新的目标状态；只要上游素材 ID
	// 也已经收敛，就视为幂等成功，不能把并发正常更新误报成内部 500。
	if update.Status != nil && asset.Status == *update.Status &&
		(update.UpstreamAssetID == nil || NormalizeVideoAssetID(asset.UpstreamAssetID) == NormalizeVideoAssetID(*update.UpstreamAssetID)) {
		return true, nil
	}
	return false, nil
}

// HasOtherVideoAssetsUsingUpstreamRecordID 检查同一上游兜底组是否仍被其它素材引用。
// 这是历史单素材兜底组清理的保护条件；当前共享兜底组由独立映射表标识，永不随单个素材删除。
func HasOtherVideoAssetsUsingUpstreamRecordID(tokenID int, provider, upstreamRecordID string, assetID int) (bool, error) {
	provider = strings.TrimSpace(provider)
	upstreamRecordID = strings.TrimSpace(upstreamRecordID)
	if tokenID <= 0 || provider == "" || upstreamRecordID == "" {
		return false, nil
	}
	query := DB.Model(&VideoAsset{}).
		Where("token_id = ? and provider = ? and upstream_record_id = ? and deleted_at = ?", tokenID, provider, upstreamRecordID, 0)
	if assetID > 0 {
		query = query.Where("id <> ?", assetID)
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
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
			Where("token_id = ? and public_asset_id = ? and deleted_at = ?", tokenID, publicAssetID, 0).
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
		if asset.Status == VideoAssetStatusRepairing || (asset.Status == "pending" && strings.TrimSpace(asset.UpstreamRecordID) != "" && strings.TrimSpace(asset.UpstreamAssetID) == "") {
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

// ListVideoAssetsForGroupCleanup 返回当前批次可安全接管删除的子素材。
// 没有最终素材 ID 的 pending 记录继续交给原轮询完成；有效修复租约也不能被抢占。
func ListVideoAssetsForGroupCleanup(tokenID, groupID int, now int64, limit int) ([]*VideoAsset, error) {
	if tokenID <= 0 || groupID <= 0 {
		return nil, gorm.ErrInvalidData
	}
	if limit <= 0 {
		limit = 1
	}
	var assets []*VideoAsset
	err := DB.Where(
		"token_id = ? and group_id = ? and deleted_at = ? and (status NOT IN ? OR (status = ? and upstream_asset_id <> ?) OR (status = ? and repair_lease_until <= ?))",
		tokenID,
		groupID,
		0,
		[]string{"pending", VideoAssetStatusRepairing},
		"pending",
		"",
		VideoAssetStatusRepairing,
		now,
	).
		Order("id asc").
		Limit(limit).
		Find(&assets).Error
	return assets, err
}

// CountVideoAssetsPendingGroupCleanup 统计素材组仍未完成软删除的记录。
func CountVideoAssetsPendingGroupCleanup(tokenID, groupID int) (int64, error) {
	if tokenID <= 0 || groupID <= 0 {
		return 0, gorm.ErrInvalidData
	}
	var count int64
	err := DB.Model(&VideoAsset{}).
		Where("token_id = ? and group_id = ? and deleted_at = ?", tokenID, groupID, 0).
		Count(&count).Error
	return count, err
}

// ClaimVideoAssetDeletionForGroupCleanup 将级联删除中的可处理素材切换到 deleting。
// 已处于 deleting 的记录由后台任务继续执行幂等上游 DELETE。
func ClaimVideoAssetDeletionForGroupCleanup(tokenID int, publicAssetID string, now int64) (*VideoAsset, bool, error) {
	publicAssetID = NormalizeVideoAssetID(publicAssetID)
	if tokenID <= 0 || publicAssetID == "" {
		return nil, false, nil
	}
	var claimedAsset *VideoAsset
	ready := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var asset VideoAsset
		result := lockForUpdate(tx).
			Where("token_id = ? and public_asset_id = ? and deleted_at = ?", tokenID, publicAssetID, 0).
			Limit(1).Find(&asset)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		claimedAsset = &asset
		if asset.Status == VideoAssetStatusDeleting {
			ready = true
			return nil
		}
		if asset.Status == VideoAssetStatusDeleted {
			return nil
		}
		if asset.Status == "pending" && NormalizeVideoAssetID(asset.UpstreamAssetID) == "" {
			return nil
		}
		if asset.Status == VideoAssetStatusRepairing && asset.RepairLeaseUntil > now {
			return nil
		}
		updated := tx.Model(&VideoAsset{}).
			Where("id = ? and token_id = ? and status = ? and deleted_at = ?", asset.ID, tokenID, asset.Status, 0).
			Updates(map[string]any{
				"status":       VideoAssetStatusDeleting,
				"error":        "",
				"next_poll_at": 0,
				"updated_at":   now,
			})
		if updated.Error != nil {
			return updated.Error
		}
		ready = updated.RowsAffected == 1
		return nil
	})
	return claimedAsset, ready, err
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
	query := DB.Model(&VideoAsset{}).
		Where("id = ? and status = ? and deleted_at = ?", id, "pending", 0)
	result := updateVideoAssetCreationState(query, DB.Model(&VideoAsset{}).Select("creation_attempt_id").Where("id = ?", id), map[string]any{
		"upstream_record_id": upstreamRecordID,
		"raw_response":       rawResponse,
		"next_poll_at":       nextPollAt,
		"updated_at":         common.GetTimestamp(),
	}, VideoAssetCreationStatusPending, upstreamRecordID, "", "", "")
	return result.Error
}

func CompleteVVDanceVideoAsset(id int, upstreamAssetID, upstreamAssetURL, rawResponse string) (bool, error) {
	// 只允许 pending 记录进入完成态，避免迟到轮询恢复已删除或已失败的记录。
	query := DB.Model(&VideoAsset{}).
		Where("id = ? and status = ? and deleted_at = ?", id, "pending", 0)
	result := updateVideoAssetCreationState(query, DB.Model(&VideoAsset{}).Select("creation_attempt_id").Where("id = ?", id), map[string]any{
		"status":             "completed",
		"upstream_asset_id":  upstreamAssetID,
		"upstream_asset_url": upstreamAssetURL,
		"raw_response":       rawResponse,
		"error_code":         "",
		"error":              "",
		"next_poll_at":       0,
		"updated_at":         common.GetTimestamp(),
	}, VideoAssetCreationStatusActive, "", upstreamAssetID, "", "")
	return result.RowsAffected == 1, result.Error
}

func FailVVDanceVideoAsset(id int, code, message, rawResponse string) (bool, error) {
	// 与完成态使用相同的条件更新，保证多实例轮询只有一个状态迁移生效。
	query := DB.Model(&VideoAsset{}).
		Where("id = ? and status = ? and deleted_at = ?", id, "pending", 0)
	result := updateVideoAssetCreationState(query, DB.Model(&VideoAsset{}).Select("creation_attempt_id").Where("id = ?", id), map[string]any{
		"status":       "failed",
		"error_code":   strings.TrimSpace(code),
		"error":        message,
		"raw_response": rawResponse,
		"next_poll_at": 0,
		"updated_at":   common.GetTimestamp(),
	}, VideoAssetCreationStatusFailed, "", "", code, message)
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

// MarkVVDanceAssetMappingsStale 将容量回收时被物理删除的上游素材标记为待修复。
// 逻辑素材、Token 归属和源地址保持不变，后续使用时由统一修复链路重新上传。
func MarkVVDanceAssetMappingsStale(channelID int, upstreamAssetID string) error {
	upstreamAssetID = NormalizeVideoAssetID(upstreamAssetID)
	if channelID <= 0 || upstreamAssetID == "" {
		return gorm.ErrInvalidData
	}
	now := common.GetTimestamp()
	return DB.Model(&VideoAsset{}).
		Where(
			"channel_id = ? and upstream_asset_id = ? and provider = ? and status = ? and deleted_at = ?",
			channelID,
			upstreamAssetID,
			VideoAssetProviderVVDance,
			VideoAssetStatusCompleted,
			0,
		).
		Updates(map[string]any{
			"status":       VideoAssetStatusStale,
			"error":        "upstream asset evicted for capacity recovery",
			"next_poll_at": 0,
			"updated_at":   now,
		}).Error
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
