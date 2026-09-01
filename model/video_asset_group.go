package model

import (
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	VideoAssetDefaultProjectName         = "default"
	VideoAssetGroupTypeAIGC              = "AIGC"
	VideoAssetGroupTypeLivenessFace      = "LivenessFace"
	VideoMaterialIdempotencyKeyMaxLength = 128
	maxVideoAssetFilterItems             = 100

	VideoAssetGroupStatusCreating = "creating"
	VideoAssetGroupStatusActive   = "active"
	VideoAssetGroupStatusDeleting = "deleting"
	VideoAssetGroupStatusFailed   = "failed"
	VideoAssetGroupStatusDeleted  = "deleted"
)

var ErrVideoAssetGroupNotEmpty = errors.New("video asset group is not empty")
var ErrVideoAssetGroupNotActive = errors.New("video asset group is not active")
var ErrVideoAssetGroupBindingChanged = errors.New("video asset group binding changed")

// VideoAssetGroup 在一行内保存平台素材组及其创建时固定的上游渠道绑定。
// TokenID 是客户权限边界；UserID 仅用于审计，不能用于资源访问授权。
type VideoAssetGroup struct {
	ID                         int     `json:"-" gorm:"primaryKey"`
	PublicGroupID              string  `json:"group_id" gorm:"type:varchar(64);uniqueIndex;not null"`
	UserID                     int     `json:"-" gorm:"index;not null"`
	TokenID                    int     `json:"-" gorm:"index;not null;index:idx_video_asset_groups_token_project,priority:1;index:idx_video_asset_groups_token_channel,priority:1;uniqueIndex:idx_video_asset_groups_token_idem,priority:1"`
	IdempotencyKey             *string `json:"-" gorm:"type:varchar(128);uniqueIndex:idx_video_asset_groups_token_idem,priority:2"`
	RequestFingerprint         string  `json:"-" gorm:"type:varchar(64)"`
	ChannelID                  int     `json:"-" gorm:"index;not null;index:idx_video_asset_groups_token_channel,priority:2"`
	Provider                   string  `json:"-" gorm:"type:varchar(64);index;not null"`
	UpstreamGroupID            string  `json:"-" gorm:"type:varchar(128);index"`
	Name                       string  `json:"name" gorm:"type:varchar(255)"`
	Description                string  `json:"description" gorm:"type:text"`
	GroupType                  string  `json:"group_type" gorm:"type:varchar(64)"`
	ProjectName                string  `json:"project_name" gorm:"type:varchar(255);index:idx_video_asset_groups_token_project,priority:2"`
	Status                     string  `json:"status" gorm:"type:varchar(32);index;not null;index:idx_video_asset_groups_delete_queue,priority:1"`
	Error                      string  `json:"-" gorm:"type:text"`
	CascadeDeleteAt            int64   `json:"-" gorm:"bigint;not null;default:0;index:idx_video_asset_groups_delete_queue,priority:2"`
	DeleteRequestID            string  `json:"-" gorm:"type:varchar(64)"`
	DeleteAttempts             int     `json:"-" gorm:"not null;default:0"`
	NextDeleteAt               int64   `json:"-" gorm:"bigint;not null;default:0;index:idx_video_asset_groups_delete_queue,priority:3"`
	DeletedAt                  int64   `json:"-" gorm:"bigint;not null;index;index:idx_video_asset_groups_token_project,priority:3;index:idx_video_asset_groups_token_channel,priority:3;index:idx_video_asset_groups_delete_queue,priority:4"`
	CreatedAt                  int64   `json:"created_at" gorm:"bigint"`
	UpdatedAt                  int64   `json:"updated_at" gorm:"bigint"`
	SelectedMaterialLibraryID  int     `json:"-" gorm:"-"`
	SelectedMaterialLibraryKey string  `json:"-" gorm:"-"`
}

// NewVideoAssetGroupID 生成不暴露数据库主键的平台素材组 ID。
func NewVideoAssetGroupID() string {
	return "group-" + time.Now().UTC().Format("20060102150405") + "-" + strings.ToLower(common.GetRandomString(5))
}

func NormalizeVideoAssetGroupID(value string) string {
	return strings.TrimSpace(value)
}

// InsertVideoAssetGroup 创建素材组。渠道绑定必须在写入前已经唯一确定。
func InsertVideoAssetGroup(group *VideoAssetGroup) error {
	if group == nil || group.UserID <= 0 || group.TokenID <= 0 || group.ChannelID <= 0 ||
		NormalizeVideoAssetGroupID(group.PublicGroupID) == "" || strings.TrimSpace(group.Provider) == "" {
		return gorm.ErrInvalidData
	}
	group.PublicGroupID = NormalizeVideoAssetGroupID(group.PublicGroupID)
	normalizedKey, fingerprint, err := normalizeVideoMaterialIdempotency(group.IdempotencyKey, group.RequestFingerprint)
	if err != nil {
		return err
	}
	group.IdempotencyKey = normalizedKey
	group.RequestFingerprint = fingerprint
	if strings.TrimSpace(group.GroupType) == "" {
		group.GroupType = VideoAssetGroupTypeAIGC
	}
	if strings.TrimSpace(group.ProjectName) == "" {
		group.ProjectName = VideoAssetDefaultProjectName
	}
	if strings.TrimSpace(group.Status) == "" {
		group.Status = VideoAssetGroupStatusCreating
	}
	now := common.GetTimestamp()
	if group.CreatedAt == 0 {
		group.CreatedAt = now
	}
	group.UpdatedAt = now
	return DB.Create(group).Error
}

// GetVideoAssetGroupByTokenAndIdempotencyKey 查询创建请求占位，包括失败或已删除记录。
func GetVideoAssetGroupByTokenAndIdempotencyKey(tokenID int, idempotencyKey string) (*VideoAssetGroup, bool, error) {
	idempotencyKey = strings.TrimSpace(idempotencyKey)
	if tokenID <= 0 || idempotencyKey == "" {
		return nil, false, nil
	}
	var group VideoAssetGroup
	result := DB.Where("token_id = ? and idempotency_key = ?", tokenID, idempotencyKey).Limit(1).Find(&group)
	if result.Error != nil {
		return nil, false, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, false, nil
	}
	return &group, true, nil
}

func normalizeVideoMaterialIdempotency(idempotencyKey *string, requestFingerprint string) (*string, string, error) {
	if idempotencyKey == nil {
		return nil, "", nil
	}
	key := strings.TrimSpace(*idempotencyKey)
	if key == "" || len(key) > VideoMaterialIdempotencyKeyMaxLength || len(requestFingerprint) != 64 {
		return nil, "", gorm.ErrInvalidData
	}
	return &key, requestFingerprint, nil
}

// GetVideoAssetGroupByTokenAndPublicID 仅按调用 Token 查询素材组，不允许回退到 UserID。
func GetVideoAssetGroupByTokenAndPublicID(tokenID int, publicGroupID string) (*VideoAssetGroup, bool, error) {
	publicGroupID = NormalizeVideoAssetGroupID(publicGroupID)
	if tokenID <= 0 || publicGroupID == "" {
		return nil, false, nil
	}
	var group VideoAssetGroup
	result := DB.Where("token_id = ? and public_group_id = ? and deleted_at = ?", tokenID, publicGroupID, 0).
		Limit(1).Find(&group)
	if result.Error != nil {
		return nil, false, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, false, nil
	}
	return &group, true, nil
}

// GetVideoAssetGroupByTokenAndID 用于把素材记录中的内部组主键还原为当前 Token 的公开素材组。
func GetVideoAssetGroupByTokenAndID(tokenID, groupID int) (*VideoAssetGroup, bool, error) {
	if tokenID <= 0 || groupID <= 0 {
		return nil, false, nil
	}
	var group VideoAssetGroup
	result := DB.Where("token_id = ? and id = ? and deleted_at = ?", tokenID, groupID, 0).
		Limit(1).Find(&group)
	if result.Error != nil {
		return nil, false, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, false, nil
	}
	return &group, true, nil
}

// GetVideoAssetGroupsByTokenAndIDs 批量还原一页素材对应的公开素材组。
func GetVideoAssetGroupsByTokenAndIDs(tokenID int, groupIDs []int) ([]*VideoAssetGroup, error) {
	if tokenID <= 0 || len(groupIDs) == 0 {
		return nil, nil
	}
	if len(groupIDs) > maxVideoAssetFilterItems {
		return nil, gorm.ErrInvalidData
	}
	var groups []*VideoAssetGroup
	err := DB.Where("token_id = ? and id IN ? and deleted_at = ?", tokenID, groupIDs, 0).Find(&groups).Error
	return groups, err
}

// GetUnifiedTurboVideoAssetGroupUpstreamIDs 返回统一协议已经登记的上游素材组 ID。
// 旧 TurboVideo 门面必须排除这些 ID，不能依赖可伪造的名称前缀判断归属。
func GetUnifiedTurboVideoAssetGroupUpstreamIDs(channelID int, upstreamGroupIDs []string) ([]string, error) {
	if channelID <= 0 || len(upstreamGroupIDs) == 0 {
		return nil, nil
	}
	var ids []string
	err := DB.Model(&VideoAssetGroup{}).
		Where("channel_id = ? and upstream_group_id IN ? and provider = ?", channelID, upstreamGroupIDs, VideoAssetProviderTurboVideo).
		Distinct().Pluck("upstream_group_id", &ids).Error
	return ids, err
}

type VideoAssetGroupListQuery struct {
	TokenID        int
	Provider       string
	Providers      []string
	PublicGroupIDs []string
	ProjectName    string
	ProjectNames   []string
	Name           string
	Names          []string
	Query          string
	GroupType      string
	Status         string
	SortBy         string
	SortOrder      string
	Offset         int
	Limit          int
}

// ListVideoAssetGroups 返回当前 Token 的本地素材组，不访问共享的上游素材库。
func ListVideoAssetGroups(query VideoAssetGroupListQuery) ([]*VideoAssetGroup, int64, error) {
	if query.TokenID <= 0 {
		return nil, 0, nil
	}
	if len(query.Providers) > maxVideoAssetFilterItems || len(query.PublicGroupIDs) > maxVideoAssetFilterItems ||
		len(query.ProjectNames) > maxVideoAssetFilterItems || len(query.Names) > maxVideoAssetFilterItems {
		return nil, 0, gorm.ErrInvalidData
	}
	db := DB.Model(&VideoAssetGroup{}).
		Where("token_id = ? and deleted_at = ?", query.TokenID, 0)
	if provider := strings.TrimSpace(query.Provider); provider != "" {
		db = db.Where("provider = ?", provider)
	} else if len(query.Providers) > 0 {
		db = db.Where("provider IN ?", query.Providers)
	}
	if len(query.PublicGroupIDs) > 0 {
		db = db.Where("public_group_id IN ?", query.PublicGroupIDs)
	}
	if len(query.ProjectNames) > 0 {
		db = db.Where("project_name IN ?", query.ProjectNames)
	}
	if projectName := strings.TrimSpace(query.ProjectName); projectName != "" {
		db = db.Where("project_name = ?", projectName)
	}
	if len(query.Names) > 0 {
		db = db.Where("name IN ?", query.Names)
	}
	keyword := strings.TrimSpace(query.Name)
	if keyword == "" {
		keyword = strings.TrimSpace(query.Query)
	}
	if keyword != "" {
		db = db.Where("(name LIKE ? or public_group_id LIKE ?)", "%"+keyword+"%", "%"+keyword+"%")
	}
	if groupType := strings.TrimSpace(query.GroupType); groupType != "" {
		db = db.Where("group_type = ?", groupType)
	}
	if status := strings.TrimSpace(query.Status); status != "" {
		db = db.Where("status = ?", status)
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if query.Offset < 0 {
		query.Offset = 0
	}
	var groups []*VideoAssetGroup
	direction := "desc"
	if strings.EqualFold(strings.TrimSpace(query.SortOrder), "asc") {
		direction = "asc"
	}
	sortColumn := "created_at"
	if strings.EqualFold(strings.TrimSpace(query.SortBy), "UpdateTime") {
		sortColumn = "updated_at"
	}
	page := db.Order(sortColumn + " " + direction + ", id " + direction).Offset(query.Offset)
	if query.Limit > 0 {
		page = page.Limit(query.Limit)
	}
	if err := page.Find(&groups).Error; err != nil {
		return nil, 0, err
	}
	return groups, total, nil
}

// InsertVideoAssetForActiveGroup 在短事务中锁定素材组并写入创建占位，
// 防止删除空组与创建素材并发时产生“素材挂在已删除组下”的孤儿记录。
func InsertVideoAssetForActiveGroup(group *VideoAssetGroup, asset *VideoAsset) error {
	if group == nil || asset == nil || group.ID <= 0 || group.TokenID <= 0 {
		return gorm.ErrInvalidData
	}
	if asset.TokenID != group.TokenID || asset.GroupID != group.ID {
		return gorm.ErrInvalidData
	}
	normalizedKey, fingerprint, err := normalizeVideoMaterialIdempotency(asset.IdempotencyKey, asset.RequestFingerprint)
	if err != nil {
		return err
	}
	asset.IdempotencyKey = normalizedKey
	asset.RequestFingerprint = fingerprint
	return DB.Transaction(func(tx *gorm.DB) error {
		var lockedGroup VideoAssetGroup
		result := lockForUpdate(tx).
			Where("id = ? and token_id = ? and deleted_at = ?", group.ID, group.TokenID, 0).
			Limit(1).Find(&lockedGroup)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 || lockedGroup.Status != VideoAssetGroupStatusActive {
			return ErrVideoAssetGroupNotActive
		}
		if asset.ChannelID != lockedGroup.ChannelID || asset.Provider != lockedGroup.Provider {
			if asset.MaterialLibraryID <= 0 || strings.TrimSpace(asset.MaterialLibraryKey) == "" {
				return ErrVideoAssetGroupBindingChanged
			}
			var bindingCount int64
			if err := tx.Model(&VideoAssetGroupMaterialBinding{}).
				Where("group_id = ? and material_library_id = ? and library_key = ? and channel_id = ? and provider = ? and status = ?",
					lockedGroup.ID, asset.MaterialLibraryID, asset.MaterialLibraryKey, asset.ChannelID, asset.Provider, VideoAssetGroupBindingStatusActive).
				Count(&bindingCount).Error; err != nil {
				return err
			}
			if bindingCount != 1 {
				return ErrVideoAssetGroupBindingChanged
			}
		}
		asset.ProjectName = lockedGroup.ProjectName
		now := common.GetTimestamp()
		if asset.CreatedAt == 0 {
			asset.CreatedAt = now
		}
		asset.UpdatedAt = now
		return tx.Create(asset).Error
	})
}

// VideoAssetGroupBinding 描述素材组固定的有状态上游绑定。
// UpstreamGroupID 可以为空，例如不提供实体素材组能力的上游。
type VideoAssetGroupBinding struct {
	ChannelID       int
	Provider        string
	UpstreamGroupID string
}

// RebindActiveVideoAssetGroup 在短事务内锁定素材组，并按期望旧绑定执行 CAS 换绑。
// 上游素材组创建必须在调用本方法前完成，禁止在数据库事务内执行 RPC。
func RebindActiveVideoAssetGroup(tokenID int, publicGroupID string, expected, replacement VideoAssetGroupBinding) (*VideoAssetGroup, bool, error) {
	publicGroupID = NormalizeVideoAssetGroupID(publicGroupID)
	expected.Provider = strings.TrimSpace(expected.Provider)
	expected.UpstreamGroupID = strings.TrimSpace(expected.UpstreamGroupID)
	replacement.Provider = strings.TrimSpace(replacement.Provider)
	replacement.UpstreamGroupID = strings.TrimSpace(replacement.UpstreamGroupID)
	if tokenID <= 0 || publicGroupID == "" || expected.ChannelID <= 0 || expected.Provider == "" ||
		replacement.ChannelID <= 0 || replacement.Provider == "" {
		return nil, false, gorm.ErrInvalidData
	}

	var current *VideoAssetGroup
	rebound := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var group VideoAssetGroup
		result := lockForUpdate(tx).
			Where("token_id = ? and public_group_id = ? and deleted_at = ?", tokenID, publicGroupID, 0).
			Limit(1).Find(&group)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		current = &group
		if group.Status != VideoAssetGroupStatusActive {
			return nil
		}
		if group.ChannelID == replacement.ChannelID && group.Provider == replacement.Provider &&
			strings.TrimSpace(group.UpstreamGroupID) == replacement.UpstreamGroupID {
			return nil
		}
		if group.ChannelID != expected.ChannelID || group.Provider != expected.Provider ||
			strings.TrimSpace(group.UpstreamGroupID) != expected.UpstreamGroupID {
			return nil
		}

		now := common.GetTimestamp()
		updateQuery := tx.Model(&VideoAssetGroup{}).
			Where("id = ? and token_id = ? and channel_id = ? and provider = ? and status = ? and deleted_at = ?",
				group.ID, tokenID, expected.ChannelID, expected.Provider, VideoAssetGroupStatusActive, 0)
		if expected.UpstreamGroupID == "" {
			updateQuery = updateQuery.Where("(upstream_group_id = ? OR upstream_group_id IS NULL)", "")
		} else {
			updateQuery = updateQuery.Where("upstream_group_id = ?", expected.UpstreamGroupID)
		}
		update := updateQuery.Updates(map[string]any{
			"channel_id":        replacement.ChannelID,
			"provider":          replacement.Provider,
			"upstream_group_id": replacement.UpstreamGroupID,
			"error":             "",
			"updated_at":        now,
		})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return nil
		}
		group.ChannelID = replacement.ChannelID
		group.Provider = replacement.Provider
		group.UpstreamGroupID = replacement.UpstreamGroupID
		group.Error = ""
		group.UpdatedAt = now
		current = &group
		rebound = true
		return nil
	})
	return current, rebound, err
}

// VideoAssetGroupUpdate 通过指针区分“未更新”和“显式写入空字符串”。
type VideoAssetGroupUpdate struct {
	PublicGroupID   *string
	UpstreamGroupID *string
	Name            *string
	Description     *string
	GroupType       *string
	ProjectName     *string
	Status          *string
	Error           *string
	RequireStatus   *string
}

// UpdateVideoAssetGroup 使用 Token 和平台组 ID 双重约束更新，避免跨 Token 修改。
func UpdateVideoAssetGroup(tokenID int, publicGroupID string, update VideoAssetGroupUpdate) (bool, error) {
	publicGroupID = NormalizeVideoAssetGroupID(publicGroupID)
	if tokenID <= 0 || publicGroupID == "" {
		return false, nil
	}
	updates := make(map[string]any, 9)
	if update.PublicGroupID != nil {
		replacement := NormalizeVideoAssetGroupID(*update.PublicGroupID)
		if replacement == "" {
			return false, gorm.ErrInvalidData
		}
		updates["public_group_id"] = replacement
	}
	if update.UpstreamGroupID != nil {
		updates["upstream_group_id"] = *update.UpstreamGroupID
	}
	if update.Name != nil {
		updates["name"] = *update.Name
	}
	if update.Description != nil {
		updates["description"] = *update.Description
	}
	if update.GroupType != nil {
		updates["group_type"] = *update.GroupType
	}
	if update.ProjectName != nil {
		updates["project_name"] = *update.ProjectName
	}
	if update.Status != nil {
		updates["status"] = *update.Status
	}
	if update.Error != nil {
		updates["error"] = *update.Error
	}
	if len(updates) == 0 {
		_, found, err := GetVideoAssetGroupByTokenAndPublicID(tokenID, publicGroupID)
		return found, err
	}
	updates["updated_at"] = common.GetTimestamp()
	db := DB.Model(&VideoAssetGroup{}).
		Where("token_id = ? and public_group_id = ? and deleted_at = ?", tokenID, publicGroupID, 0)
	if update.RequireStatus != nil {
		db = db.Where("status = ?", *update.RequireStatus)
	}
	result := db.Updates(updates)
	if result.Error != nil || result.RowsAffected == 1 {
		return result.RowsAffected == 1, result.Error
	}
	// MySQL 默认只统计实际变更行；幂等更新同值时需再确认资源确实存在。
	group, found, err := GetVideoAssetGroupByTokenAndPublicID(tokenID, publicGroupID)
	if err != nil || !found || update.RequireStatus == nil {
		return found, err
	}
	return group.Status == *update.RequireStatus, nil
}

// CountActiveVideoAssetsInGroup 为删除前检查提供严格的 Token + 内部组主键作用域。
func CountActiveVideoAssetsInGroup(tokenID, groupID int) (int64, error) {
	if tokenID <= 0 || groupID <= 0 {
		return 0, nil
	}
	var count int64
	err := DB.Model(&VideoAsset{}).
		Where("token_id = ? and group_id = ? and deleted_at = ?", tokenID, groupID, 0).
		Count(&count).Error
	return count, err
}

// ClaimVideoAssetGroupCascadeDeletion 为统一协议持久化异步级联删除请求。
// 素材组先进入 deleting，阻止并发创建；已经具备稳定绑定的子素材同时冻结，
// pending/repairing 素材保留原状态，允许正在执行的创建或修复先提交上游标识。
func ClaimVideoAssetGroupCascadeDeletion(tokenID int, publicGroupID, requestID string) (*VideoAssetGroup, bool, error) {
	publicGroupID = NormalizeVideoAssetGroupID(publicGroupID)
	requestID = strings.TrimSpace(requestID)
	if tokenID <= 0 || publicGroupID == "" {
		return nil, false, nil
	}

	var claimedGroup *VideoAssetGroup
	claimed := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var group VideoAssetGroup
		result := lockForUpdate(tx).
			Where("token_id = ? and public_group_id = ? and deleted_at = ?", tokenID, publicGroupID, 0).
			Limit(1).Find(&group)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		claimedGroup = &group
		now := common.GetTimestamp()
		if group.Status == VideoAssetGroupStatusDeleting {
			if group.CascadeDeleteAt > 0 {
				return nil
			}
			updates := map[string]any{
				"cascade_delete_at": now,
				"delete_request_id": requestID,
				"delete_attempts":   0,
				"next_delete_at":    now,
				"updated_at":        now,
			}
			promoted := tx.Model(&VideoAssetGroup{}).
				Where("id = ? and token_id = ? and status = ? and deleted_at = ? and cascade_delete_at = ?", group.ID, tokenID, VideoAssetGroupStatusDeleting, 0, 0).
				Updates(updates)
			if promoted.Error != nil {
				return promoted.Error
			}
			if promoted.RowsAffected != 1 {
				return nil
			}
			if err := tx.Model(&VideoAsset{}).
				Where("token_id = ? and group_id = ? and deleted_at = ? and status NOT IN ?", tokenID, group.ID, 0, []string{"pending", VideoAssetStatusRepairing, VideoAssetStatusDeleting, VideoAssetStatusDeleted}).
				Updates(map[string]any{
					"status":       VideoAssetStatusDeleting,
					"error":        "",
					"next_poll_at": 0,
					"updated_at":   now,
				}).Error; err != nil {
				return err
			}
			claimed = true
			return nil
		}
		if group.Status != VideoAssetGroupStatusActive && group.Status != VideoAssetGroupStatusFailed {
			return nil
		}

		updateResult := tx.Model(&VideoAssetGroup{}).
			Where("id = ? and token_id = ? and status = ? and deleted_at = ?", group.ID, tokenID, group.Status, 0).
			Updates(map[string]any{
				"status":            VideoAssetGroupStatusDeleting,
				"error":             "",
				"cascade_delete_at": now,
				"delete_request_id": requestID,
				"delete_attempts":   0,
				"next_delete_at":    now,
				"updated_at":        now,
			})
		if updateResult.Error != nil {
			return updateResult.Error
		}
		if updateResult.RowsAffected != 1 {
			return nil
		}

		// pending/repairing 可能仍有上游请求在途，提前改状态会让其无法保存新素材 ID，
		// 从而失去后续清理依据。其它状态可以立即冻结，避免删除受理后继续用于视频任务。
		if err := tx.Model(&VideoAsset{}).
			Where("token_id = ? and group_id = ? and deleted_at = ? and status NOT IN ?", tokenID, group.ID, 0, []string{"pending", VideoAssetStatusRepairing, VideoAssetStatusDeleting, VideoAssetStatusDeleted}).
			Updates(map[string]any{
				"status":       VideoAssetStatusDeleting,
				"error":        "",
				"next_poll_at": 0,
				"updated_at":   now,
			}).Error; err != nil {
			return err
		}
		claimed = true
		return nil
	})
	return claimedGroup, claimed, err
}

// HasDueVideoAssetGroupCascadeDeletions 判断是否存在应由后台继续处理的统一级联删除。
func HasDueVideoAssetGroupCascadeDeletions(now int64) bool {
	var id int
	err := DB.Model(&VideoAssetGroup{}).
		Where("status = ? and cascade_delete_at > ? and next_delete_at <= ? and deleted_at = ?", VideoAssetGroupStatusDeleting, 0, now, 0).
		Limit(1).Pluck("id", &id).Error
	return err == nil && id > 0
}

// ListDueVideoAssetGroupCascadeDeletions 以固定批次读取待清理素材组，避免大表全量加载。
func ListDueVideoAssetGroupCascadeDeletions(now int64, limit int) ([]*VideoAssetGroup, error) {
	if limit <= 0 {
		limit = 1
	}
	var groups []*VideoAssetGroup
	err := DB.Where("status = ? and cascade_delete_at > ? and next_delete_at <= ? and deleted_at = ?", VideoAssetGroupStatusDeleting, 0, now, 0).
		Order("next_delete_at asc, id asc").
		Limit(limit).
		Find(&groups).Error
	return groups, err
}

// ScheduleVideoAssetGroupCascadeDeletion 保存退避状态；素材组保持不可见且不可再写入。
func ScheduleVideoAssetGroupCascadeDeletion(groupID int, attempts int, nextDeleteAt int64, message string) error {
	if groupID <= 0 || attempts < 0 || nextDeleteAt < 0 {
		return gorm.ErrInvalidData
	}
	return DB.Model(&VideoAssetGroup{}).
		Where("id = ? and status = ? and cascade_delete_at > ? and deleted_at = ?", groupID, VideoAssetGroupStatusDeleting, 0, 0).
		Updates(map[string]any{
			"delete_attempts": attempts,
			"next_delete_at":  nextDeleteAt,
			"error":           strings.TrimSpace(message),
			"updated_at":      common.GetTimestamp(),
		}).Error
}

// ClaimVideoAssetGroupDeletion 在上游 RPC 前把空组原子切换到 deleting。
// claimed=true 时返回记录中的 Status 是声明前状态，供明确失败时恢复。
func ClaimVideoAssetGroupDeletion(tokenID int, publicGroupID string) (*VideoAssetGroup, bool, error) {
	publicGroupID = NormalizeVideoAssetGroupID(publicGroupID)
	if tokenID <= 0 || publicGroupID == "" {
		return nil, false, nil
	}
	var claimedGroup *VideoAssetGroup
	claimed := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var group VideoAssetGroup
		result := lockForUpdate(tx).
			Where("token_id = ? and public_group_id = ? and deleted_at = ?", tokenID, publicGroupID, 0).
			Limit(1).Find(&group)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		claimedGroup = &group
		if group.Status != VideoAssetGroupStatusActive && group.Status != VideoAssetGroupStatusFailed {
			return nil
		}

		var assetCount int64
		if err := tx.Model(&VideoAsset{}).
			Where("token_id = ? and group_id = ? and deleted_at = ?", tokenID, group.ID, 0).
			Count(&assetCount).Error; err != nil {
			return err
		}
		if assetCount > 0 {
			return ErrVideoAssetGroupNotEmpty
		}

		updateResult := tx.Model(&VideoAssetGroup{}).
			Where("id = ? and token_id = ? and status = ? and deleted_at = ?", group.ID, tokenID, group.Status, 0).
			Updates(map[string]any{
				"status":     VideoAssetGroupStatusDeleting,
				"error":      "",
				"updated_at": common.GetTimestamp(),
			})
		if updateResult.Error != nil {
			return updateResult.Error
		}
		claimed = updateResult.RowsAffected == 1
		return nil
	})
	return claimedGroup, claimed, err
}

// CompleteVideoAssetGroupDeletion 只完成已成功声明的删除，避免并发请求重复删除上游资源。
func CompleteVideoAssetGroupDeletion(tokenID int, publicGroupID string) (bool, error) {
	now := common.GetTimestamp()
	result := DB.Model(&VideoAssetGroup{}).
		Where("token_id = ? and public_group_id = ? and status = ? and deleted_at = ?", tokenID, NormalizeVideoAssetGroupID(publicGroupID), VideoAssetGroupStatusDeleting, 0).
		Updates(map[string]any{
			"status":     VideoAssetGroupStatusDeleted,
			"deleted_at": now,
			"updated_at": now,
		})
	return result.RowsAffected == 1, result.Error
}

// RestoreVideoAssetGroupAfterDeleteFailure 仅处理上游明确拒绝的删除；结果未知时不得恢复原状态。
func RestoreVideoAssetGroupAfterDeleteFailure(tokenID int, publicGroupID, previousStatus, message string) (bool, error) {
	previousStatus = strings.TrimSpace(previousStatus)
	if previousStatus != VideoAssetGroupStatusActive && previousStatus != VideoAssetGroupStatusFailed {
		return false, gorm.ErrInvalidData
	}
	result := DB.Model(&VideoAssetGroup{}).
		Where("token_id = ? and public_group_id = ? and status = ? and deleted_at = ?", tokenID, NormalizeVideoAssetGroupID(publicGroupID), VideoAssetGroupStatusDeleting, 0).
		Updates(map[string]any{
			"status":     previousStatus,
			"error":      message,
			"updated_at": common.GetTimestamp(),
		})
	return result.RowsAffected == 1, result.Error
}

func RecordVideoAssetGroupDeleteUnknown(tokenID int, publicGroupID, message string) error {
	return DB.Model(&VideoAssetGroup{}).
		Where("token_id = ? and public_group_id = ? and status = ? and deleted_at = ?", tokenID, NormalizeVideoAssetGroupID(publicGroupID), VideoAssetGroupStatusDeleting, 0).
		Updates(map[string]any{
			"error":      message,
			"updated_at": common.GetTimestamp(),
		}).Error
}
