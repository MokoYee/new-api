package model

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/samber/hot"
	"gorm.io/gorm"
)

const (
	VideoMaterialLogModeUnified         = "unified"
	VideoMaterialLogModeTurboCompatible = "turbo_compatible"
	VideoMaterialLogOutcomeSuccess      = "success"
	VideoMaterialLogOutcomeFailure      = "failure"
)

// VideoMaterialLog 记录素材写请求的检索字段与结果摘要。
// 完整客户及上游报文仅写入带请求 ID 的服务日志，不在数据库重复持久化。
type VideoMaterialLog struct {
	RequestID     string `json:"request_id" gorm:"column:request_id;type:varchar(128);primaryKey;index:idx_vml_created_request,priority:2;index:idx_vml_channel_created_request,priority:3;index:idx_vml_username_created_request,priority:3;index:idx_vml_outcome_created_request,priority:3"`
	CreatedAt     int64  `json:"created_at" gorm:"column:created_at;bigint;index:idx_vml_created_request,priority:1;index:idx_vml_channel_created_request,priority:2;index:idx_vml_username_created_request,priority:2;index:idx_vml_outcome_created_request,priority:2"`
	DurationMs    int64  `json:"duration_ms" gorm:"column:duration_ms;bigint;not null;default:0"`
	UserID        int    `json:"user_id" gorm:"column:user_id"`
	Username      string `json:"username" gorm:"column:username;type:varchar(128);index:idx_vml_username_created_request,priority:1;default:''"`
	TokenID       int    `json:"token_id" gorm:"column:token_id;default:0"`
	TokenName     string `json:"token_name" gorm:"column:token_name;type:varchar(128);default:''"`
	GroupName     string `json:"group_name" gorm:"column:group_name;type:varchar(128);default:''"`
	ChannelID     int    `json:"channel_id" gorm:"column:channel_id;index:idx_vml_channel_created_request,priority:1;default:0"`
	ChannelName   string `json:"channel_name" gorm:"column:channel_name;type:varchar(255);default:''"`
	Provider      string `json:"provider" gorm:"column:provider;type:varchar(64);default:''"`
	Mode          string `json:"mode" gorm:"column:mode;type:varchar(32);not null"`
	Action        string `json:"action" gorm:"column:action;type:varchar(64);not null"`
	Method        string `json:"method" gorm:"column:method;type:varchar(16);not null"`
	Path          string `json:"path" gorm:"column:path;type:varchar(255);not null"`
	PublicAssetID string `json:"public_asset_id" gorm:"column:public_asset_id;type:varchar(128);index;default:''"`
	StatusCode    int    `json:"status_code" gorm:"column:status_code;not null;default:0"`
	Outcome       string `json:"outcome" gorm:"column:outcome;type:varchar(16);index:idx_vml_outcome_created_request,priority:1;not null"`
	ErrorCode     string `json:"error_code" gorm:"column:error_code;type:varchar(128);default:''"`
	ErrorMessage  string `json:"error_message,omitempty" gorm:"column:error_message;type:varchar(1024);default:''"`
	SourceURL     string `json:"source_url,omitempty" gorm:"-"`
}

type VideoMaterialLogQuery struct {
	StartTimestamp int64
	EndTimestamp   int64
	RequestID      string
	PublicAssetID  string
	ChannelID      int
	Username       string
	Mode           string
	Outcome        string
	Offset         int
	Limit          int
}

// VideoMaterialQPMStats 分别表示最近 24 小时内的整分钟峰值和最近 60 秒请求数。
type VideoMaterialQPMStats struct {
	Peak24H int64 `json:"peak_24h"`
	Current int64 `json:"current"`
}

const (
	videoMaterialPeakCacheTTL      = time.Minute
	videoMaterialPeakCacheCapacity = 128
)

type videoMaterialPeakCacheKey struct {
	Database      *gorm.DB
	RequestID     string
	PublicAssetID string
	ChannelID     int
	Username      string
	Mode          string
	Outcome       string
}

// 复用有界缓存合并相同筛选的并发聚合；不启用后台刷新，避免脱离请求超时继续查库。
var videoMaterialPeakCache = hot.NewHotCache[videoMaterialPeakCacheKey, int64](hot.LRU, videoMaterialPeakCacheCapacity).
	WithTTL(videoMaterialPeakCacheTTL).
	Build()

const videoMaterialLogListColumns = "request_id, created_at, duration_ms, user_id, username, token_id, token_name, group_name, channel_id, channel_name, provider, mode, action, method, path, public_asset_id, status_code, outcome, error_code, error_message"

type videoMaterialLogLegacyColumns struct {
	requestTruncated  bool
	responseTruncated bool
}

type videoMaterialLogLegacyInsert struct {
	VideoMaterialLog  `gorm:"embedded"`
	RequestTruncated  bool `gorm:"column:request_truncated"`
	ResponseTruncated bool `gorm:"column:response_truncated"`
}

var videoMaterialLogLegacyColumnCache sync.Map

func InsertVideoMaterialLog(ctx context.Context, entry *VideoMaterialLog) error {
	if entry == nil {
		return gorm.ErrInvalidData
	}
	normalizeVideoMaterialLog(entry)
	if entry.RequestID == "" || entry.CreatedAt <= 0 ||
		(entry.Mode != VideoMaterialLogModeUnified && entry.Mode != VideoMaterialLogModeTurboCompatible) ||
		(entry.Outcome != VideoMaterialLogOutcomeSuccess && entry.Outcome != VideoMaterialLogOutcomeFailure) {
		return gorm.ErrInvalidData
	}
	if ctx == nil {
		ctx = context.Background()
	}
	db := LOG_DB.WithContext(ctx)
	legacyColumns := detectVideoMaterialLogLegacyColumns(LOG_DB)
	if !legacyColumns.requestTruncated && !legacyColumns.responseTruncated {
		return db.Create(entry).Error
	}
	legacyEntry := &videoMaterialLogLegacyInsert{VideoMaterialLog: *entry}
	insert := db.Table("video_material_logs")
	if !legacyColumns.requestTruncated {
		insert = insert.Omit("RequestTruncated")
	}
	if !legacyColumns.responseTruncated {
		insert = insert.Omit("ResponseTruncated")
	}
	return insert.Create(legacyEntry).Error
}

// MarkVideoMaterialAssetCreateFailed 将已受理的创建日志更新为素材最终处理失败。
// 创建请求的 HTTP 状态保持不变，Outcome 表示素材生命周期的最终结果。
func MarkVideoMaterialAssetCreateFailed(ctx context.Context, tokenID int, publicAssetID, errorCode, errorMessage string) (bool, error) {
	publicAssetID, _ = truncateVideoMaterialLogUTF8(strings.TrimSpace(publicAssetID), 128)
	if tokenID <= 0 || publicAssetID == "" {
		return false, gorm.ErrInvalidData
	}
	errorCode, _ = truncateVideoMaterialLogUTF8(strings.TrimSpace(errorCode), 128)
	errorMessage, _ = truncateVideoMaterialLogUTF8(strings.TrimSpace(errorMessage), 1024)
	if ctx == nil {
		ctx = context.Background()
	}
	result := LOG_DB.WithContext(ctx).Model(&VideoMaterialLog{}).
		Where("token_id = ? and public_asset_id = ? and action = ? and outcome = ?", tokenID, publicAssetID, "CreateAsset", VideoMaterialLogOutcomeSuccess).
		Updates(map[string]any{
			"outcome":       VideoMaterialLogOutcomeFailure,
			"error_code":    errorCode,
			"error_message": errorMessage,
		})
	return result.RowsAffected > 0, result.Error
}

func detectVideoMaterialLogLegacyColumns(db *gorm.DB) videoMaterialLogLegacyColumns {
	if db == nil || common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return videoMaterialLogLegacyColumns{}
	}
	if cached, ok := videoMaterialLogLegacyColumnCache.Load(db); ok {
		return cached.(videoMaterialLogLegacyColumns)
	}
	columns := videoMaterialLogLegacyColumns{
		requestTruncated:  db.Migrator().HasColumn(&VideoMaterialLog{}, "request_truncated"),
		responseTruncated: db.Migrator().HasColumn(&VideoMaterialLog{}, "response_truncated"),
	}
	videoMaterialLogLegacyColumnCache.Store(db, columns)
	return columns
}

func normalizeVideoMaterialLog(entry *VideoMaterialLog) {
	entry.RequestID, _ = truncateVideoMaterialLogUTF8(strings.TrimSpace(entry.RequestID), 128)
	entry.Username, _ = truncateVideoMaterialLogUTF8(strings.TrimSpace(entry.Username), 128)
	entry.TokenName, _ = truncateVideoMaterialLogUTF8(strings.TrimSpace(entry.TokenName), 128)
	entry.GroupName, _ = truncateVideoMaterialLogUTF8(strings.TrimSpace(entry.GroupName), 128)
	entry.ChannelName, _ = truncateVideoMaterialLogUTF8(strings.TrimSpace(entry.ChannelName), 255)
	entry.Provider, _ = truncateVideoMaterialLogUTF8(strings.TrimSpace(entry.Provider), 64)
	entry.Mode, _ = truncateVideoMaterialLogUTF8(strings.TrimSpace(entry.Mode), 32)
	entry.Action, _ = truncateVideoMaterialLogUTF8(strings.TrimSpace(entry.Action), 64)
	entry.Method, _ = truncateVideoMaterialLogUTF8(strings.TrimSpace(entry.Method), 16)
	entry.Path, _ = truncateVideoMaterialLogUTF8(strings.TrimSpace(entry.Path), 255)
	entry.PublicAssetID, _ = truncateVideoMaterialLogUTF8(strings.TrimSpace(entry.PublicAssetID), 128)
	entry.ErrorCode, _ = truncateVideoMaterialLogUTF8(strings.TrimSpace(entry.ErrorCode), 128)
	entry.ErrorMessage, _ = truncateVideoMaterialLogUTF8(strings.TrimSpace(entry.ErrorMessage), 1024)
}

// truncateVideoMaterialLogUTF8 按字节限制日志字段，同时保证不会把 UTF-8 字符切成非法序列。
func truncateVideoMaterialLogUTF8(value string, maxBytes int) (string, bool) {
	normalized := strings.ToValidUTF8(value, "\uFFFD")
	changed := normalized != value
	if maxBytes <= 0 || len(normalized) <= maxBytes {
		return normalized, changed
	}
	end := maxBytes
	for end > 0 && !utf8.ValidString(normalized[:end]) {
		end--
	}
	return normalized[:end], true
}

func ListVideoMaterialLogs(ctx context.Context, query VideoMaterialLogQuery) ([]*VideoMaterialLog, int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	db := applyVideoMaterialLogQuery(LOG_DB.WithContext(ctx).Model(&VideoMaterialLog{}), query)
	if db.Error != nil {
		return nil, 0, db.Error
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if query.Offset < 0 {
		query.Offset = 0
	}
	if query.Limit <= 0 {
		query.Limit = common.ItemsPerPage
	} else if query.Limit > 100 {
		query.Limit = 100
	}
	var rows []*VideoMaterialLog
	err := db.Select(videoMaterialLogListColumns).
		Order("created_at DESC, request_id DESC").
		Offset(query.Offset).
		Limit(query.Limit).
		Find(&rows).Error
	if err == nil {
		fillVideoMaterialLogUsernames(ctx, rows)
	}
	return rows, total, err
}

// fillVideoMaterialLogUsernames 只为历史空用户名补充显示值，保留已有审计快照；每页最多批量查一次主库。
func fillVideoMaterialLogUsernames(ctx context.Context, entries []*VideoMaterialLog) {
	userIDs := make(map[int]struct{})
	for _, entry := range entries {
		if entry != nil && strings.TrimSpace(entry.Username) == "" && entry.UserID > 0 {
			userIDs[entry.UserID] = struct{}{}
		}
	}
	if len(userIDs) == 0 || DB == nil {
		return
	}
	ids := make([]int, 0, len(userIDs))
	for id := range userIDs {
		ids = append(ids, id)
	}
	var users []struct {
		ID       int
		Username string
	}
	if err := DB.WithContext(ctx).Unscoped().Model(&User{}).Select("id", "username").Where("id IN ?", ids).Find(&users).Error; err != nil {
		common.SysError("failed to enrich video material log usernames: " + err.Error())
		return
	}
	usernames := make(map[int]string, len(users))
	for _, user := range users {
		usernames[user.ID] = user.Username
	}
	for _, entry := range entries {
		if entry != nil && strings.TrimSpace(entry.Username) == "" {
			entry.Username = usernames[entry.UserID]
		}
	}
}

// GetVideoMaterialQPMStats 仅统计 CreateAsset 请求；时间窗口不受日志列表日期筛选影响。
func GetVideoMaterialQPMStats(ctx context.Context, query VideoMaterialLogQuery) (VideoMaterialQPMStats, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	now := time.Now().Unix()
	query.StartTimestamp = 0
	query.EndTimestamp = 0
	var stats VideoMaterialQPMStats
	key := videoMaterialPeakCacheKey{
		Database:      LOG_DB,
		RequestID:     strings.TrimSpace(query.RequestID),
		PublicAssetID: strings.TrimSpace(query.PublicAssetID),
		ChannelID:     query.ChannelID,
		Username:      strings.TrimSpace(query.Username),
		Mode:          strings.TrimSpace(query.Mode),
		Outcome:       strings.TrimSpace(query.Outcome),
	}
	peakQPM, _, err := videoMaterialPeakCache.GetWithLoaders(key, func(_ []videoMaterialPeakCacheKey) (map[videoMaterialPeakCacheKey]int64, error) {
		// 按 Unix 整分钟分桶；峰值最多缓存一分钟，实时值仍每次从日志库读取。
		var peak struct {
			QPM int64 `gorm:"column:qpm"`
		}
		base := applyVideoMaterialLogQuery(LOG_DB.WithContext(ctx).Model(&VideoMaterialLog{}), query).
			Where("created_at > ? AND created_at <= ? AND action = ?", now-24*60*60, now, "CreateAsset")
		if base.Error != nil {
			return nil, base.Error
		}
		if err := base.Select("count(*) AS qpm").
			Group("created_at - created_at % 60").
			Order("qpm DESC").
			Limit(1).
			Scan(&peak).Error; err != nil {
			return nil, err
		}
		return map[videoMaterialPeakCacheKey]int64{key: peak.QPM}, nil
	})
	if err != nil {
		return VideoMaterialQPMStats{}, err
	}
	stats.Peak24H = peakQPM
	currentQuery := applyVideoMaterialLogQuery(LOG_DB.WithContext(ctx).Model(&VideoMaterialLog{}), query).
		Where("created_at > ? AND created_at <= ? AND action = ?", now-60, now, "CreateAsset")
	err = currentQuery.Count(&stats.Current).Error
	return stats, err
}

func GetVideoMaterialLogByRequestID(ctx context.Context, requestID string) (*VideoMaterialLog, error) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return nil, gorm.ErrRecordNotFound
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var entry VideoMaterialLog
	err := LOG_DB.WithContext(ctx).
		Select(videoMaterialLogListColumns).
		Where("request_id = ?", requestID).
		Limit(1).
		First(&entry).Error
	if err != nil {
		return nil, err
	}
	fillVideoMaterialLogUsernames(ctx, []*VideoMaterialLog{&entry})
	if entry.Action != "CreateAsset" || entry.TokenID <= 0 || strings.TrimSpace(entry.PublicAssetID) == "" {
		return &entry, nil
	}
	if DB == nil {
		common.SysError("failed to enrich video material log source URL: database is not initialized")
		return &entry, nil
	}
	var assetSource struct {
		SourceURL string `gorm:"column:source_url"`
	}
	assetErr := DB.WithContext(ctx).
		Model(&VideoAsset{}).
		Select("source_url").
		Where("token_id = ? and public_asset_id = ?", entry.TokenID, NormalizeVideoAssetID(entry.PublicAssetID)).
		Limit(1).
		Take(&assetSource).Error
	if assetErr == nil {
		entry.SourceURL = strings.TrimSpace(assetSource.SourceURL)
	} else if !errors.Is(assetErr, gorm.ErrRecordNotFound) {
		common.SysError("failed to enrich video material log source URL: " + assetErr.Error())
	}
	return &entry, nil
}

func applyVideoMaterialLogQuery(db *gorm.DB, query VideoMaterialLogQuery) *gorm.DB {
	if query.StartTimestamp > 0 {
		db = db.Where("created_at >= ?", query.StartTimestamp)
	}
	if query.EndTimestamp > 0 {
		db = db.Where("created_at <= ?", query.EndTimestamp)
	}
	if requestID := strings.TrimSpace(query.RequestID); requestID != "" {
		// 页面复制的是原始请求 ID，检索时一并返回该请求内各素材的重传和超时日志。
		// 对输入按字面量转义，避免请求 ID 中的 %、_ 意外扩大查询范围。
		condition := "request_id LIKE ? ESCAPE '!'"
		prefix := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(requestID)
		if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			condition = "request_id LIKE ?"
			prefix = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(requestID)
		}
		db = db.Where("request_id = ? OR (action = ? AND "+condition+") OR (action = ? AND "+condition+")",
			requestID, "ReuploadAsset", prefix+":reupload:%", "AssetPollTimeout", prefix+":poll-timeout:%")
	}
	if publicAssetID := strings.TrimSpace(query.PublicAssetID); publicAssetID != "" {
		db = db.Where("public_asset_id = ?", publicAssetID)
	}
	if query.ChannelID > 0 {
		db = db.Where("channel_id = ?", query.ChannelID)
	}
	if username := strings.TrimSpace(query.Username); username != "" {
		filtered, err := applyExplicitLogTextFilter(db, "username", username)
		if err != nil {
			db.AddError(err)
			return db
		}
		db = filtered
	}
	if mode := strings.TrimSpace(query.Mode); mode != "" {
		db = db.Where("mode = ?", mode)
	}
	if outcome := strings.TrimSpace(query.Outcome); outcome != "" {
		db = db.Where("outcome = ?", outcome)
	}
	return db
}

func CountOldVideoMaterialLogs(ctx context.Context, targetTimestamp int64) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var total int64
	err := LOG_DB.WithContext(ctx).Model(&VideoMaterialLog{}).
		Where("created_at < ?", targetTimestamp).
		Count(&total).Error
	return total, err
}

func DeleteOldVideoMaterialLogsBatch(ctx context.Context, targetTimestamp int64, limit int) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		limit = 100
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		total, err := CountOldVideoMaterialLogs(ctx, targetTimestamp)
		if err != nil || total == 0 {
			return total, err
		}
		err = LOG_DB.WithContext(ctx).Exec(
			"ALTER TABLE video_material_logs DELETE WHERE created_at < ? SETTINGS mutations_sync = 1",
			targetTimestamp,
		).Error
		return total, err
	}
	var requestIDs []string
	if err := LOG_DB.WithContext(ctx).Model(&VideoMaterialLog{}).
		Where("created_at < ?", targetTimestamp).
		Order("created_at ASC, request_id ASC").
		Limit(limit).
		Pluck("request_id", &requestIDs).Error; err != nil {
		return 0, err
	}
	if len(requestIDs) == 0 {
		return 0, nil
	}
	result := LOG_DB.WithContext(ctx).
		Where("request_id IN ?", requestIDs).
		Delete(&VideoMaterialLog{})
	return result.RowsAffected, result.Error
}
