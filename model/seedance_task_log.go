package model

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	commonRelay "github.com/QuantumNous/new-api/relay/common"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SeedanceTaskLog 是异步 Seedance 任务的一任务一行查询投影。
// tasks 继续负责状态机、轮询和计费；ResponseData 保存脱敏后的完整上游详情，
// 便于后续增加官方字段时从中央投影层补齐，不需要修改每个适配器。
type SeedanceTaskLog struct {
	ID                int64                 `json:"id" gorm:"primaryKey;autoIncrement:false"`
	TaskID            string                `json:"task_id" gorm:"type:varchar(191);index"`
	UpstreamTaskID    string                `json:"-" gorm:"type:varchar(191)"`
	Platform          constant.TaskPlatform `json:"platform" gorm:"type:varchar(30);index"`
	UserID            int                   `json:"user_id" gorm:"index"`
	Username          string                `json:"username" gorm:"type:varchar(191);index"`
	Group             string                `json:"group" gorm:"type:varchar(64);index"`
	TokenID           int                   `json:"token_id" gorm:"index"`
	TokenName         string                `json:"token_name" gorm:"type:varchar(255);index"`
	ChannelID         int                   `json:"channel_id" gorm:"index"`
	ModelName         string                `json:"model_name" gorm:"type:varchar(191);index"`
	UpstreamModelName string                `json:"upstream_model_name,omitempty" gorm:"type:varchar(191)"`
	Action            string                `json:"action" gorm:"type:varchar(40);index"`
	Status            TaskStatus            `json:"status" gorm:"type:varchar(20);index"`
	SubmitTime        int64                 `json:"submit_time" gorm:"index:idx_seedance_submit_id,priority:1,sort:desc"`
	StartTime         int64                 `json:"start_time"`
	FinishTime        int64                 `json:"finish_time"`
	UpdatedAt         int64                 `json:"updated_at" gorm:"index"`
	Progress          string                `json:"progress" gorm:"type:varchar(20)"`
	Resolution        string                `json:"resolution,omitempty" gorm:"type:varchar(32)"`
	Ratio             string                `json:"ratio,omitempty" gorm:"type:varchar(16)"`
	Duration          int                   `json:"duration,omitempty"`
	Frames            int                   `json:"frames,omitempty"`
	FramesPerSecond   int                   `json:"framespersecond,omitempty"`
	GenerateAudio     *bool                 `json:"generate_audio,omitempty"`
	InputHasVideo     *bool                 `json:"input_has_video,omitempty"`
	ModelPrice        float64               `json:"model_price,omitempty"`
	GroupRatio        float64               `json:"group_ratio"`
	PreConsumedQuota  int                   `json:"pre_consumed_quota"`
	ActualQuota       int                   `json:"actual_quota"`
	QuotaDelta        int                   `json:"quota_delta"`
	CompletionTokens  int                   `json:"completion_tokens"`
	TotalTokens       int                   `json:"total_tokens"`
	MatchedTier       string                `json:"matched_tier,omitempty"`
	BillingExprB64    string                `json:"-" gorm:"type:text"`
	ResultURL         string                `json:"result_url,omitempty"`
	FailReason        string                `json:"fail_reason,omitempty" gorm:"type:text"`
	RequestID         string                `json:"request_id,omitempty" gorm:"type:varchar(64);index"`
	ResponseData      json.RawMessage       `json:"-" gorm:"type:json"`
}

type SeedanceTaskQueryParams struct {
	ModelName      string
	Group          string
	TokenName      string
	ChannelID      string
	TaskID         string
	Status         string
	Username       string
	StartTimestamp int64
	EndTimestamp   int64
	UserIDs        []int
}

type SeedanceTaskSummary struct {
	TotalCount      int64 `json:"total_count"`
	SuccessCount    int64 `json:"success_count"`
	FailureCount    int64 `json:"failure_count"`
	TotalQuota      int64 `json:"total_quota"`
	TotalTokens     int64 `json:"total_tokens"`
	TotalPreConsume int64 `json:"total_pre_consume"`
}

var seedanceTaskPlatforms = []constant.TaskPlatform{
	constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeDoubaoVideo)),
	constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeTurboVideo)),
	constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeVVDance)),
	constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeECloudDance)),
	constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeBytePlusDance)),
	constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSeedanceBearer)),
	constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeAIPing)),
	constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeDXSeedance)),
	constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSophnet)),
}

func IsSeedanceTaskPlatform(platform constant.TaskPlatform) bool {
	for _, supported := range seedanceTaskPlatforms {
		if platform == supported {
			return true
		}
	}
	return false
}

func seedanceTaskLogQuery(params SeedanceTaskQueryParams) *gorm.DB {
	query := DB.Model(&SeedanceTaskLog{}).Where("platform IN ?", seedanceTaskPlatforms)
	if len(params.UserIDs) > 0 {
		query = query.Where("user_id IN ?", params.UserIDs)
	}
	if params.ModelName != "" {
		query = query.Where("model_name = ?", params.ModelName)
	}
	if params.Group != "" {
		query = query.Where(commonGroupCol+" = ?", params.Group)
	}
	if params.TokenName != "" {
		query = query.Where("token_name = ?", params.TokenName)
	}
	if params.ChannelID != "" {
		query = query.Where("channel_id = ?", params.ChannelID)
	}
	if params.TaskID != "" {
		query = query.Where("task_id = ?", params.TaskID)
	}
	if params.Status != "" {
		query = query.Where("status = ?", params.Status)
	}
	if params.Username != "" {
		query = query.Where("username = ?", params.Username)
	}
	if params.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", params.StartTimestamp)
	}
	if params.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", params.EndTimestamp)
	}
	return query
}

func GetSeedanceTaskLogs(startIdx, limit int, params SeedanceTaskQueryParams) ([]*SeedanceTaskLog, error) {
	if limit <= 0 {
		limit = common.ItemsPerPage
	}
	var logs []*SeedanceTaskLog
	err := seedanceTaskLogQuery(params).Order("submit_time DESC, id DESC").Limit(limit).Offset(startIdx).Find(&logs).Error
	return logs, err
}

func CountSeedanceTaskLogs(params SeedanceTaskQueryParams) (int64, error) {
	var total int64
	err := seedanceTaskLogQuery(params).Count(&total).Error
	return total, err
}

// GetSeedanceTaskUsageLogs 返回指定提交日期内的成功任务用量事实。
// 统计只读取一任务一行的投影，不再把 logs 中的预扣/结算流水当作 token 来源。
func GetSeedanceTaskUsageLogs(startTimestamp, endTimestamp int64) ([]*SeedanceTaskLog, error) {
	if endTimestamp <= startTimestamp {
		return nil, nil
	}
	var logs []*SeedanceTaskLog
	err := DB.Select(
		"id", "task_id", "platform", "user_id", "username", "group", "token_id", "token_name",
		"channel_id", "model_name", "upstream_model_name", "status", "submit_time",
		"request_id", "completion_tokens", "total_tokens",
	).Where("platform IN ? and status = ? and submit_time >= ? and submit_time < ?", seedanceTaskPlatforms, TaskStatusSuccess, startTimestamp, endTimestamp).
		Where("completion_tokens > ? or total_tokens > ?", 0, 0).
		Order("submit_time asc, id asc").Find(&logs).Error
	return logs, err
}

func GetSeedanceTaskLogSummary(params SeedanceTaskQueryParams) (SeedanceTaskSummary, error) {
	var row SeedanceTaskSummary
	query := seedanceTaskLogQuery(params)
	query = query.Clauses(clause.Select{Expression: clause.Expr{
		SQL: `COUNT(*) AS total_count,
		 SUM(CASE WHEN status = ? THEN 1 ELSE 0 END) AS success_count,
		 SUM(CASE WHEN status = ? THEN 1 ELSE 0 END) AS failure_count,
		 COALESCE(SUM(actual_quota), 0) AS total_quota,
		 COALESCE(SUM(total_tokens), 0) AS total_tokens,
		 COALESCE(SUM(pre_consumed_quota), 0) AS total_pre_consume`,
		Vars: []any{TaskStatusSuccess, TaskStatusFailure},
	}})
	err := query.Scan(&row).Error
	return row, err
}

// UpsertSeedanceTaskLog 将任务状态投影到独立表。非 Seedance 任务直接跳过。
// 创建和轮询节点都可能调用，tasks.id 作为投影主键，避免不同用户的上游任务 ID 碰撞。
func UpsertSeedanceTaskLog(task *Task) error {
	return upsertSeedanceTaskLog(task, "")
}

// UpsertSeedanceTaskLogSettlement 将终态实际计费档位写入投影，不修改冻结的计费快照。
func UpsertSeedanceTaskLogSettlement(task *Task, matchedTier string) error {
	return upsertSeedanceTaskLog(task, strings.TrimSpace(matchedTier))
}

func upsertSeedanceTaskLog(task *Task, matchedTier string) error {
	if task == nil || task.ID <= 0 || !IsSeedanceTaskPlatform(task.Platform) {
		return nil
	}
	projection := seedanceTaskLogFromTask(task)
	if matchedTier != "" {
		projection.MatchedTier = matchedTier
	}
	return DB.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		// 预扣额度只在创建投影时写入；后续结算/退款更新不得用实际额度覆盖它。
		DoUpdates: clause.AssignmentColumns([]string{
			"task_id", "upstream_task_id", "platform", "user_id", "username", "group", "token_id", "token_name",
			"channel_id", "model_name", "upstream_model_name", "action", "status", "submit_time",
			"start_time", "finish_time", "updated_at", "progress", "resolution", "ratio", "duration",
			"frames", "frames_per_second", "generate_audio", "input_has_video", "model_price", "group_ratio",
			"actual_quota", "quota_delta", "completion_tokens", "total_tokens", "matched_tier",
			"billing_expr_b64", "result_url", "fail_reason", "request_id", "response_data",
		}),
	}).Create(projection).Error
}

func seedanceTaskLogFromTask(task *Task) *SeedanceTaskLog {
	modelName := strings.TrimSpace(task.Properties.OriginModelName)
	upstreamModelName := strings.TrimSpace(task.Properties.UpstreamModelName)
	billing := task.PrivateData.BillingContext
	if modelName == "" && billing != nil {
		modelName = strings.TrimSpace(billing.OriginModelName)
	}
	tokenID := task.PrivateData.TokenId
	tokenName := ""
	if tokenID > 0 {
		var token Token
		if err := DB.Unscoped().Select("name").Where("id = ?", tokenID).First(&token).Error; err == nil {
			tokenName = token.Name
		}
	}
	username := ""
	_ = DB.Unscoped().Model(&User{}).Where("id = ?", task.UserId).Pluck("username", &username).Error
	preConsumedQuota := task.Quota
	modelPrice := 0.0
	groupRatio := 1.0
	resolution := firstSeedanceString(task.Data, "resolution")
	ratio := firstSeedanceString(task.Data, "ratio")
	duration := firstSeedanceInt(task.Data, "duration")
	var inputHasVideo *bool
	matchedTier := ""
	billingExprB64 := ""
	if billing != nil {
		if billing.PreConsumedQuota != nil {
			preConsumedQuota = *billing.PreConsumedQuota
		}
		modelPrice = billing.ModelPrice
		groupRatio = billing.GroupRatio
		if billing.Resolution != "" {
			resolution = billing.Resolution
		}
		if billing.Duration != 0 {
			duration = billing.Duration
		}
		inputHasVideo = billing.InputHasVideo
		if snapshot := billing.TieredBillingSnapshot; snapshot != nil {
			matchedTier = snapshot.EstimatedTier
			billingExprB64 = base64.StdEncoding.EncodeToString([]byte(snapshot.ExprString))
			if billing.PreConsumedQuota == nil && (task.Status == TaskStatusSuccess || task.Status == TaskStatusFailure || preConsumedQuota == 0) {
				preConsumedQuota = snapshot.EstimatedQuotaAfterGroup
			}
		}
	}
	completionTokens, totalTokens := commonRelay.ExtractTaskUsageTokens(task.Data)
	actualQuota := 0
	if task.Status == TaskStatusSuccess || task.Status == TaskStatusFailure {
		actualQuota = task.Quota
	}
	projection := &SeedanceTaskLog{
		ID: task.ID, TaskID: task.TaskID, UpstreamTaskID: task.PrivateData.UpstreamTaskID,
		Platform: task.Platform, UserID: task.UserId, Username: username,
		Group: task.Group, TokenID: tokenID, TokenName: tokenName, ChannelID: task.ChannelId,
		ModelName: modelName, UpstreamModelName: upstreamModelName, Action: task.Action,
		Status: task.Status, SubmitTime: task.SubmitTime, StartTime: task.StartTime,
		FinishTime: task.FinishTime, UpdatedAt: task.UpdatedAt, Progress: task.Progress,
		Resolution: resolution, Ratio: ratio, Duration: duration,
		Frames: firstSeedanceInt(task.Data, "frames"), FramesPerSecond: firstSeedanceInt(task.Data, "framespersecond"),
		ModelPrice: modelPrice, GroupRatio: groupRatio, PreConsumedQuota: preConsumedQuota,
		ActualQuota: actualQuota, QuotaDelta: actualQuota - preConsumedQuota,
		CompletionTokens: completionTokens, TotalTokens: totalTokens, MatchedTier: matchedTier,
		BillingExprB64: billingExprB64,
		ResultURL:      task.GetResultURL(), FailReason: task.FailReason, RequestID: task.GetRequestID(),
		ResponseData: append(json.RawMessage(nil), task.Data...),
	}
	if inputHasVideo != nil {
		value := *inputHasVideo
		projection.InputHasVideo = &value
	}
	if value, ok := firstSeedanceBool(task.Data, "generate_audio"); ok {
		projection.GenerateAudio = &value
	}
	return projection
}

func firstSeedanceString(data []byte, field string) string {
	for _, path := range seedanceDataPaths(field) {
		value := gjson.GetBytes(data, path)
		if value.Exists() && value.Type == gjson.String && strings.TrimSpace(value.String()) != "" {
			return strings.TrimSpace(value.String())
		}
	}
	return ""
}

func firstSeedanceInt(data []byte, field string) int {
	for _, path := range seedanceDataPaths(field) {
		value := gjson.GetBytes(data, path)
		if value.Exists() && value.Type == gjson.Number {
			return int(value.Int())
		}
	}
	return 0
}

func firstSeedanceBool(data []byte, field string) (bool, bool) {
	for _, path := range seedanceDataPaths(field) {
		value := gjson.GetBytes(data, path)
		if value.Type == gjson.True {
			return true, true
		}
		if value.Type == gjson.False {
			return false, true
		}
	}
	return false, false
}

func seedanceDataPaths(field string) []string {
	return []string{
		field, "task." + field, "data." + field, "data.task." + field,
		"data.data." + field, "response." + field, "response.data." + field,
		"content." + field, "data.content." + field, "data.data.content." + field,
		"usage." + field, "data.usage." + field, "data.data.usage." + field,
	}
}

// BackfillSeedanceTaskLogs 批量将历史 tasks.data 投影到新表；不在启动流程中执行。
func BackfillSeedanceTaskLogs(afterID int64, batchSize int) (int64, int64, error) {
	if batchSize <= 0 || batchSize > 1000 {
		batchSize = 200
	}
	var tasks []*Task
	if err := DB.Where("id > ? AND platform IN ?", afterID, seedanceTaskPlatforms).
		Order("id ASC").Limit(batchSize).Find(&tasks).Error; err != nil {
		return 0, afterID, err
	}
	lastID := afterID
	processed := int64(0)
	for _, task := range tasks {
		if err := UpsertSeedanceTaskLog(task); err != nil {
			return processed, lastID, err
		}
		lastID = task.ID
		processed++
	}
	return processed, lastID, nil
}
