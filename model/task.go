package model

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	commonRelay "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"gorm.io/gorm"
)

type TaskStatus string

func (t TaskStatus) ToVideoStatus() string {
	var status string
	switch t {
	case TaskStatusNotStart, TaskStatusQueued, TaskStatusSubmitted:
		status = dto.VideoStatusQueued
	case TaskStatusInProgress:
		status = dto.VideoStatusInProgress
	case TaskStatusSuccess:
		status = dto.VideoStatusCompleted
	case TaskStatusFailure:
		status = dto.VideoStatusFailed
	default:
		status = dto.VideoStatusUnknown // Default fallback
	}
	return status
}

const (
	TaskStatusNotStart   TaskStatus = "NOT_START"
	TaskStatusSubmitted             = "SUBMITTED"
	TaskStatusQueued                = "QUEUED"
	TaskStatusInProgress            = "IN_PROGRESS"
	TaskStatusFailure               = "FAILURE"
	TaskStatusSuccess               = "SUCCESS"
	TaskStatusUnknown               = "UNKNOWN"
)

// TaskRefundLegacyCutoff separates tasks created before timeout refunds were
// introduced. Those legacy tasks are failed without an automatic refund.
const TaskRefundLegacyCutoff int64 = 1771718400 // 2026-02-22 00:00:00 UTC

type Task struct {
	ID                    int64                 `json:"id" gorm:"primary_key;AUTO_INCREMENT;index:idx_task_callback_due,priority:3"`
	CreatedAt             int64                 `json:"created_at" gorm:"index"`
	UpdatedAt             int64                 `json:"updated_at"`
	TaskID                string                `json:"task_id" gorm:"type:varchar(191);index"` // 对外任务 ID；旧任务可能是第三方 ID
	RequestId             string                `json:"-" gorm:"type:varchar(64);index"`        // 创建请求 ID，用于任务日志精确检索
	Platform              constant.TaskPlatform `json:"platform" gorm:"type:varchar(30);index"` // 平台
	UserId                int                   `json:"user_id" gorm:"index"`
	Group                 string                `json:"group" gorm:"type:varchar(50)"` // 修正计费用
	ChannelId             int                   `json:"channel_id" gorm:"index"`
	Quota                 int                   `json:"quota"`
	Action                string                `json:"action" gorm:"type:varchar(40);index"` // 任务类型, song, lyrics, description-mode
	Status                TaskStatus            `json:"status" gorm:"type:varchar(20);index"` // 任务状态
	FailReason            string                `json:"fail_reason"`
	SubmitTime            int64                 `json:"submit_time" gorm:"index"`
	StartTime             int64                 `json:"start_time" gorm:"index"`
	FinishTime            int64                 `json:"finish_time" gorm:"index"`
	Progress              string                `json:"progress" gorm:"type:varchar(20);index"`
	CallbackURL           string                `json:"-" gorm:"type:text"`                                                        // Ark 请求指定的客户端回调地址
	CallbackLastStatus    string                `json:"-" gorm:"type:varchar(16)"`                                                 // 已成功送达的 Ark 状态
	CallbackPendingStatus string                `json:"-" gorm:"type:varchar(16);index:idx_task_callback_due,priority:1"`          // 当前正在投递的 Ark 状态
	CallbackAttempts      int                   `json:"-" gorm:"not null;default:0;index:idx_task_callback_due,priority:4"`        // 当前状态已尝试次数
	CallbackNextAttemptAt int64                 `json:"-" gorm:"bigint;not null;default:0;index:idx_task_callback_due,priority:2"` // 在途请求租约截止时间
	Properties            Properties            `json:"properties" gorm:"type:json"`
	Username              string                `json:"username,omitempty" gorm:"-"`
	// 禁止返回给用户，内部可能包含key等隐私信息
	PrivateData TaskPrivateData `json:"-" gorm:"column:private_data;type:json"`
	Data        json.RawMessage `json:"data" gorm:"type:json"`
}

func (t *Task) SetData(data any) {
	b, _ := common.Marshal(data)
	t.Data = json.RawMessage(b)
}

func (t *Task) GetData(v any) error {
	return common.Unmarshal(t.Data, &v)
}

type Properties struct {
	Input             string `json:"input"`
	UpstreamModelName string `json:"upstream_model_name,omitempty"`
	OriginModelName   string `json:"origin_model_name,omitempty"`
}

func (m *Properties) Scan(val any) error {
	bytesValue := jsonScanBytes(val)
	if len(bytesValue) == 0 {
		*m = Properties{}
		return nil
	}
	return common.Unmarshal(bytesValue, m)
}

func (m Properties) Value() (driver.Value, error) {
	if m == (Properties{}) {
		return nil, nil
	}
	// 必须返回 string 而非 []byte:PG simple protocol 下 []byte 按 bytea 编码,
	// 写 json 列会触发 SQLSTATE 22P02。
	b, err := common.Marshal(m)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// TaskBillingSettlement 只在实际资金调整完成后持久化；缺失时不能把预扣当最终扣费。
type TaskBillingSettlement struct {
	Quota        int     `json:"quota"`
	QuotaPerUnit float64 `json:"quota_per_unit"`
}

type TaskPrivateData struct {
	BillingSettlement *TaskBillingSettlement `json:"billing_settlement,omitempty"`

	Key            string `json:"key,omitempty"`
	UpstreamTaskID string `json:"upstream_task_id,omitempty"` // 上游真实 task ID
	ResultURL      string `json:"result_url,omitempty"`       // 任务成功后的结果 URL（视频地址等）
	// Execution 保存插件任务的无凭证执行快照，普通历史任务保持为空。
	Execution *TaskExecutionSnapshot `json:"execution,omitempty"`
	RequestId string                 `json:"request_id,omitempty"` // 任务创建请求 ID，用于关联异步计费日志
	// 计费上下文：用于异步退款/差额结算（轮询阶段读取）
	BillingSource  string              `json:"billing_source,omitempty"`   // "wallet" 或 "subscription"
	SubscriptionId int                 `json:"subscription_id,omitempty"`  // 订阅 ID，用于订阅退款
	TokenId        int                 `json:"token_id,omitempty"`         // 令牌 ID，用于令牌额度退款
	NodeName       string              `json:"node_name,omitempty"`        // 发起任务的节点名，轮询结算阶段据此归属日志而非最后查询节点
	BillingContext *TaskBillingContext `json:"billing_context,omitempty"`  // 计费参数快照（用于轮询阶段重新计算）
	VolcArkContext *VolcArkTaskContext `json:"volc_ark_context,omitempty"` // 火山方舟兼容查询所需的请求快照
	// ResponsesBackground 仅记录 Responses 协议的请求属性，不改变任务生命周期。
	ResponsesBackground bool `json:"responses_background,omitempty"`
	// PluginState 保存 JS 插件跨轮询周期使用的状态；旧 Go 任务不使用该字段。
	PluginState json.RawMessage `json:"plugin_state,omitempty"`
	// PollFailures 记录插件任务连续查询异常次数。
	PollFailures int `json:"poll_failures,omitempty"`
	// ResultDiscarded marks an immediate terminal result whose submit route
	// declared retainResult: false. The upstream snapshot was never written
	// and every retrieval surface treats the task as not found. The zero
	// value keeps historical rows retained and retrievable.
	ResultDiscarded bool `json:"result_discarded,omitempty"`
	// CredentialAccount is the account of the plugin credential that
	// submitted the task, which polls the task and fetches its content.
	CredentialAccount string `json:"credential_account,omitempty"`
	// RequestPlugins is set when a request plugin instance may report the
	// task: the task reports once, at its final state.
	RequestPlugins *TaskRequestPlugins `json:"request_plugins,omitempty"`
}

// TaskRequestPlugins is what the report of a task needs from its
// submission. The request id and path are in Execution; the model, group,
// user, channel and token are on the task.
type TaskRequestPlugins struct {
	// Instances are the ids of the report instances that matched.
	Instances   []string `json:"instances"`
	Format      string   `json:"format"`
	ChannelType int      `json:"channel_type,omitempty"`
	Attempt     int      `json:"attempt,omitempty"`
	Username    string   `json:"username,omitempty"`
	TokenName   string   `json:"token_name,omitempty"`
	// StartedAt is when the submission started, in Unix milliseconds.
	StartedAt int64 `json:"started_at"`
	// Request is the client body as a report shows it, inline media
	// replaced by references; null when it is not JSON or too large.
	Request json.RawMessage           `json:"request,omitempty"`
	Media   []jsplugin.TransformMedia `json:"media,omitempty"`
	// Record is the submission's public record.
	Record []commonRelay.RequestPluginRecord `json:"record,omitempty"`
}

// TaskExecutionSnapshot 记录任务创建时的插件身份，不保存插件源码和凭证。
type TaskExecutionSnapshot struct {
	RequestID   string              `json:"request_id,omitempty"`
	RequestPath string              `json:"request_path,omitempty"`
	TaskPlugin  *TaskPluginSnapshot `json:"task_plugin,omitempty"`
}

// TaskPluginSnapshot 用于在任务存量期间固定插件身份，避免插件升级后改变历史任务解析语义。
type TaskPluginSnapshot struct {
	Key        string                    `json:"key"`
	Name       string                    `json:"name"`
	Version    string                    `json:"version"`
	Author     *TaskPluginAuthorSnapshot `json:"author,omitempty"`
	APIVersion int                       `json:"api_version"`
	Generation uint64                    `json:"generation"`
}

type TaskPluginAuthorSnapshot struct {
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

// VolcArkTaskContext 仅保存官方查询响应需要的请求快照，不保存提示词和素材地址。
type VolcArkTaskContext struct {
	ServiceTier           string `json:"service_tier,omitempty"`
	ExecutionExpiresAfter int    `json:"execution_expires_after,omitempty"`
	GenerateAudio         bool   `json:"generate_audio"`
	Draft                 bool   `json:"draft"`
	Priority              int    `json:"priority"`
	OutputFormat          string `json:"output_format,omitempty"`
	Resolution            string `json:"resolution,omitempty"`
	Ratio                 string `json:"ratio,omitempty"`
	Duration              int    `json:"duration,omitempty"`
	Frames                int    `json:"frames,omitempty"`
	SafetyIdentifier      string `json:"safety_identifier,omitempty"`
	DraftTaskID           string `json:"draft_task_id,omitempty"`
	CallbackURL           string `json:"-"`
}

// TaskBillingContext 记录任务提交时的计费参数，以便轮询阶段可以重新计算额度。
type TaskBillingContext struct {
	ModelPrice            float64                          `json:"model_price,omitempty"`             // 模型单价
	GroupRatio            float64                          `json:"group_ratio,omitempty"`             // 分组倍率
	ModelRatio            float64                          `json:"model_ratio,omitempty"`             // 模型倍率
	OtherRatios           map[string]float64               `json:"other_ratios,omitempty"`            // 附加倍率（时长、分辨率等）
	OriginModelName       string                           `json:"origin_model_name,omitempty"`       // 模型名称，必须为OriginModelName
	PerCallBilling        bool                             `json:"per_call_billing,omitempty"`        // 按次计费：跳过轮询阶段的差额结算
	Resolution            string                           `json:"resolution,omitempty"`              // 视频任务提交时的分辨率
	Duration              int                              `json:"duration,omitempty"`                // 视频任务提交时的时长，-1 表示智能时长
	InputHasVideo         *bool                            `json:"input_has_video,omitempty"`         // 是否包含 video_url 输入；指针用于兼容旧任务
	PreConsumedQuota      *int                             `json:"pre_consumed_quota,omitempty"`      // 提交时实际预扣额度；指针用于区分旧任务与零费用任务
	BillingUsageType      commonRelay.TaskBillingUsageType `json:"billing_usage_type,omitempty"`      // 终态表达式结算使用的上游用量语义
	TieredBillingSnapshot *billingexpr.BillingSnapshot     `json:"tiered_billing_snapshot,omitempty"` // 表达式与分组倍率的提交时冻结快照
	// TieredSnapshot 是官方插件版本曾使用的字段名，仅用于读取兼容数据；
	// 新任务统一写入 TieredBillingSnapshot。
	TieredSnapshot *billingexpr.BillingSnapshot `json:"tiered_snapshot,omitempty"`
}

// ResultRetrievable reports whether retrieval surfaces (native query routes,
// protocol retrieve endpoints, artifact projection) may serve this task.
func (t *Task) ResultRetrievable() bool {
	return !t.PrivateData.ResultDiscarded
}

// GetUpstreamTaskID 获取上游真实 task ID（用于与 provider 通信）
// 旧数据没有 UpstreamTaskID 时，TaskID 本身就是上游 ID
func (t *Task) GetUpstreamTaskID() string {
	if t.PrivateData.UpstreamTaskID != "" {
		return t.PrivateData.UpstreamTaskID
	}
	return t.TaskID
}

// GetRequestID 兼容读取新增独立列之前保存在 private_data 中的请求 ID。
func (t *Task) GetRequestID() string {
	if t.RequestId != "" {
		return t.RequestId
	}
	return t.PrivateData.RequestId
}

// GetResultURL 获取任务结果 URL（视频地址等）
// 新数据存在 PrivateData.ResultURL 中；旧数据回退到 FailReason（历史兼容）
func (t *Task) GetResultURL() string {
	if t.PrivateData.ResultURL != "" {
		return t.PrivateData.ResultURL
	}
	return t.FailReason
}

// GenerateTaskID 生成对外暴露的 task_xxxx 格式 ID
func GenerateTaskID() string {
	key, _ := common.GenerateRandomCharsKey(32)
	return "task_" + key
}

// GenerateVolcArkTaskID 生成与火山方舟公开格式一致的平台任务 ID。
func GenerateVolcArkTaskID() string {
	key, err := common.GenerateRandomCharsKey(5)
	if err != nil {
		key = common.GetUUID()[:5]
	}
	return "cgt-" + time.Now().Format("20060102150405") + "-" + strings.ToLower(key)
}

func (p *TaskPrivateData) Scan(val interface{}) error {
	bytesValue := jsonScanBytes(val)
	if len(bytesValue) == 0 {
		return nil
	}
	return common.Unmarshal(bytesValue, p)
}

func (p TaskPrivateData) Value() (driver.Value, error) {
	if p.Key == "" && p.UpstreamTaskID == "" && p.ResultURL == "" &&
		p.Execution == nil && p.RequestId == "" && p.BillingSource == "" && p.SubscriptionId == 0 &&
		p.TokenId == 0 && p.NodeName == "" && p.BillingContext == nil &&
		p.VolcArkContext == nil && p.BillingSettlement == nil &&
		!p.ResponsesBackground && len(p.PluginState) == 0 && p.PollFailures == 0 &&
		!p.ResultDiscarded && p.CredentialAccount == "" && p.RequestPlugins == nil {
		return nil, nil
	}
	// 同 Properties.Value:string 避免 PG simple protocol 的 bytea 编码。
	b, err := common.Marshal(p)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// SyncTaskQueryParams 用于包含所有搜索条件的结构体，可以根据需求添加更多字段
type SyncTaskQueryParams struct {
	Platform       constant.TaskPlatform
	ChannelID      string
	TaskID         string
	RequestID      string
	Username       string
	UserID         string
	Action         string
	Status         string
	StartTimestamp int64
	EndTimestamp   int64
	UserIDs        []int
}

func InitTask(platform constant.TaskPlatform, relayInfo *commonRelay.RelayInfo) *Task {
	properties := Properties{}
	privateData := TaskPrivateData{RequestId: relayInfo.RequestId}
	if relayInfo != nil && relayInfo.ChannelMeta != nil {
		if relayInfo.TaskRelayInfo != nil && relayInfo.TaskRelayInfo.PollingKey != "" {
			privateData.Key = relayInfo.TaskRelayInfo.PollingKey
		} else if relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeGemini ||
			relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeVertexAi {
			privateData.Key = relayInfo.ChannelMeta.ApiKey
		}
		if relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeTaskPlugin {
			if credential, ok := jsplugin.ParseCredential(relayInfo.ChannelMeta.ApiKey); ok {
				privateData.CredentialAccount = credential.AccountID
			}
		}
		if relayInfo.UpstreamModelName != "" {
			properties.UpstreamModelName = relayInfo.UpstreamModelName
		}
		if relayInfo.OriginModelName != "" {
			properties.OriginModelName = relayInfo.OriginModelName
		}
	}

	// 使用预生成的平台公开 ID（如果有），否则新生成
	taskID := ""
	if relayInfo.TaskRelayInfo != nil && relayInfo.TaskRelayInfo.PublicTaskID != "" {
		taskID = relayInfo.TaskRelayInfo.PublicTaskID
	} else {
		taskID = GenerateTaskID()
	}

	t := &Task{
		TaskID:      taskID,
		RequestId:   relayInfo.RequestId,
		UserId:      relayInfo.UserId,
		Group:       relayInfo.UsingGroup,
		SubmitTime:  time.Now().Unix(),
		Status:      TaskStatusNotStart,
		Progress:    "0%",
		ChannelId:   relayInfo.ChannelId,
		Platform:    platform,
		Properties:  properties,
		PrivateData: privateData,
	}
	return t
}

func TaskGetAllUserTask(userId int, startIdx int, num int, queryParams SyncTaskQueryParams) []*Task {
	var tasks []*Task
	var err error

	// 初始化查询构建器
	query := DB.Where("user_id = ?", userId)

	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.RequestID != "" {
		query = query.Where("request_id = ?", queryParams.RequestID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.StartTimestamp != 0 {
		// 假设您已将前端传来的时间戳转换为数据库所需的时间格式，并处理了时间戳的验证和解析
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}

	// 获取数据
	// Task lists never render the persisted upstream snapshot; the dashboard
	// loads media through the artifacts endpoint instead.
	err = query.Omit("channel_id", "data").Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error
	if err != nil {
		return nil
	}

	return tasks
}

func TaskGetAllTasks(startIdx int, num int, queryParams SyncTaskQueryParams) []*Task {
	var tasks []*Task
	var err error

	// 初始化查询构建器
	query := DB

	// 添加过滤条件
	if queryParams.ChannelID != "" {
		query = query.Where("channel_id = ?", queryParams.ChannelID)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.UserID != "" {
		query = query.Where("user_id = ?", queryParams.UserID)
	}
	if len(queryParams.UserIDs) != 0 {
		query = query.Where("user_id in (?)", queryParams.UserIDs)
	}
	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.RequestID != "" {
		query = query.Where("request_id = ?", queryParams.RequestID)
	}
	if queryParams.Username != "" {
		userIDs := DB.Model(&User{}).Select("id").Where("username = ?", queryParams.Username)
		query = query.Where("user_id IN (?)", userIDs)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}

	// 获取数据
	err = query.Omit("data").Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error
	if err != nil {
		return nil
	}

	return tasks
}

func GetTimedOutUnfinishedTasks(cutoffUnix int64, limit int) []*Task {
	var tasks []*Task
	err := DB.Where("status NOT IN ?", []string{TaskStatusFailure, TaskStatusSuccess}).
		Where("submit_time < ?", cutoffUnix).
		Order("submit_time").
		Limit(limit).
		Find(&tasks).Error
	if err != nil {
		return nil
	}
	return tasks
}

func GetAllUnFinishSyncTasks(limit int) []*Task {
	var tasks []*Task
	var err error
	// get all tasks progress is not 100%
	err = DB.Where("progress != ?", "100%").Where("status != ?", TaskStatusFailure).Where("status != ?", TaskStatusSuccess).Limit(limit).Order("id").Find(&tasks).Error
	if err != nil {
		return nil
	}
	return tasks
}

// HasUnfinishedSyncTasks reports whether at least one async (Suno/video) task is
// still in progress. It is a cheap existence check (LIMIT 1) used to decide
// whether the async_task_poll system task needs to run; when no task is pending
// the scheduler skips creating a row entirely.
func HasUnfinishedSyncTasks() bool {
	var id int64
	err := DB.Model(&Task{}).
		Where("progress != ?", "100%").
		Where("status != ?", TaskStatusFailure).
		Where("status != ?", TaskStatusSuccess).
		Limit(1).
		Pluck("id", &id).Error
	return err == nil && id != 0
}

func GetByOnlyTaskId(taskId string) (*Task, bool, error) {
	if taskId == "" {
		return nil, false, nil
	}
	var task *Task
	var err error
	err = DB.Where("task_id = ?", taskId).First(&task).Error
	exist, err := RecordExist(err)
	if err != nil {
		return nil, false, err
	}
	return task, exist, err
}

// GetUniqueByOnlyTaskId resolves a public task identifier only when exactly one
// row owns it. Historical task identifiers were not globally unique, so
// capability-based reads must fail closed instead of selecting an arbitrary
// tenant's row.
func GetUniqueByOnlyTaskId(taskId string) (*Task, bool, error) {
	if taskId == "" {
		return nil, false, nil
	}
	var tasks []*Task
	if err := DB.Where("task_id = ?", taskId).Order("id").Limit(2).Find(&tasks).Error; err != nil {
		return nil, false, err
	}
	if len(tasks) != 1 {
		return nil, false, nil
	}
	return tasks[0], true, nil
}

func GetByTaskId(userId int, taskId string) (*Task, bool, error) {
	if taskId == "" {
		return nil, false, nil
	}
	var task *Task
	var err error
	err = DB.Where("user_id = ? and task_id = ?", userId, taskId).
		First(&task).Error
	exist, err := RecordExist(err)
	if err != nil {
		return nil, false, err
	}
	return task, exist, err
}

// GetByTaskIdCandidates 返回同一用户下匹配公开任务 ID 的全部候选。
// 历史 10025 渠道记录可能把上游 ID 作为公开 ID，查询方仍需按 Token 和协议上下文收紧可见性。
func GetByTaskIdCandidates(userID int, taskID string) ([]*Task, error) {
	taskID = strings.TrimSpace(taskID)
	if userID <= 0 || taskID == "" {
		return nil, nil
	}
	var tasks []*Task
	err := DB.Where("user_id = ? and task_id = ?", userID, taskID).Order("id desc").Find(&tasks).Error
	return tasks, err
}

// GetSeedanceTaskCandidatesForRoot 仅供 Root 诊断接口使用，按公开任务 ID 查询 Seedance 任务。
// 任务详情不能允许普通查询路径通过该方法绕过 UserID/TokenID 可见性边界。
func GetSeedanceTaskCandidatesForRoot(taskID string) ([]*Task, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, nil
	}
	var tasks []*Task
	err := DB.Where("task_id = ? AND platform IN ?", taskID, seedanceTaskPlatforms).
		Order("id DESC").Find(&tasks).Error
	return tasks, err
}

func GetByTaskIds(userId int, taskIds []any) ([]*Task, error) {
	if len(taskIds) == 0 {
		return nil, nil
	}
	var tasks []*Task
	err := DB.Where("user_id = ? and task_id in (?)", userId, taskIds).
		Find(&tasks).Error
	if err != nil {
		return nil, err
	}
	return tasks, nil
}

// GetByTaskIdsForPlatforms 用于插件查询时同时收紧用户、平台和任务 ID 边界。
func GetByTaskIdsForPlatforms(userID int, platforms []constant.TaskPlatform, taskIDs []string) ([]*Task, error) {
	if userID <= 0 || len(platforms) == 0 || len(taskIDs) == 0 {
		return nil, nil
	}
	var tasks []*Task
	err := DB.Where("user_id = ? AND platform IN ? AND task_id IN ?", userID, platforms, taskIDs).
		Find(&tasks).Error
	if err != nil {
		return nil, err
	}
	return tasks, nil
}

// GetTaskForProtocolObservation reloads one public task through the ownership
// boundary used by long-lived plugin protocol observers. A missing task,
// foreign user, and wrong plugin platform are deliberately indistinguishable.
func GetTaskForProtocolObservation(ctx context.Context, userID int, platform constant.TaskPlatform, taskID string) (*Task, bool, error) {
	if taskID == "" {
		return nil, false, nil
	}
	var task Task
	err := DB.WithContext(ctx).
		Where("user_id = ? AND platform = ? AND task_id = ?", userID, platform, taskID).
		First(&task).Error
	exists, err := RecordExist(err)
	if err != nil || !exists {
		return nil, exists, err
	}
	return &task, true, nil
}

func (Task *Task) Insert() error {
	return Task.InsertWithContext(context.Background())
}

// InsertWithContext creates the row. omitColumns are left out of the INSERT
// (for example "data" when the submit route discards the upstream snapshot)
// while the in-memory task keeps its values for presentation.
func (Task *Task) InsertWithContext(ctx context.Context, omitColumns ...string) error {
	tx := DB.WithContext(ctx)
	if len(omitColumns) > 0 {
		tx = tx.Omit(omitColumns...)
	}
	return tx.Create(Task).Error
}

type taskSnapshot struct {
	Status       TaskStatus
	Progress     string
	StartTime    int64
	FinishTime   int64
	FailReason   string
	ResultURL    string
	Data         json.RawMessage
	PluginState  json.RawMessage
	PollFailures int
}

func (s taskSnapshot) Equal(other taskSnapshot) bool {
	return s.Status == other.Status &&
		s.Progress == other.Progress &&
		s.StartTime == other.StartTime &&
		s.FinishTime == other.FinishTime &&
		s.FailReason == other.FailReason &&
		s.ResultURL == other.ResultURL &&
		bytes.Equal(s.Data, other.Data) &&
		bytes.Equal(s.PluginState, other.PluginState) &&
		s.PollFailures == other.PollFailures
}

func (t *Task) Snapshot() taskSnapshot {
	return taskSnapshot{
		Status:       t.Status,
		Progress:     t.Progress,
		StartTime:    t.StartTime,
		FinishTime:   t.FinishTime,
		FailReason:   t.FailReason,
		ResultURL:    t.PrivateData.ResultURL,
		Data:         t.Data,
		PluginState:  t.PrivateData.PluginState,
		PollFailures: t.PrivateData.PollFailures,
	}
}

func (Task *Task) Update() error {
	var err error
	err = DB.Save(Task).Error
	return err
}

// UpdateSettledQuota 将最终额度与结算凭据在同一个 UPDATE 中发布。
// WARNING: 保留数据库里的冻结快照，不能持久化结算日志临时覆盖的用量事实。
func (t *Task) UpdateSettledQuota(quotaPerUnit float64) error {
	settlement := &TaskBillingSettlement{Quota: t.Quota, QuotaPerUnit: quotaPerUnit}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		var stored Task
		if err := lockForUpdate(tx).Select("id", "status", "quota", "private_data").Where("id = ?", t.ID).First(&stored).Error; err != nil {
			return err
		}
		if stored.Status != t.Status {
			return fmt.Errorf("task settlement state changed: %s", t.TaskID)
		}
		// MySQL 对相同内容的 UPDATE 可能返回零行；先识别已经发布的相同结算。
		if previous := stored.PrivateData.BillingSettlement; previous != nil && *previous == *settlement && stored.Quota == t.Quota {
			return nil
		}
		stored.PrivateData.BillingSettlement = settlement
		return tx.Model(&Task{}).Where("id = ?", t.ID).Updates(map[string]any{
			"quota": t.Quota, "private_data": stored.PrivateData,
		}).Error
	}); err != nil {
		return err
	}
	t.PrivateData.BillingSettlement = settlement
	return nil
}

func (t *Task) UpdateQuota() error {
	return DB.Model(t).Update("quota", t.Quota).Error
}

const (
	TaskRefundUserStatsAdjustedKey    = "task_refund_user_stats_adjusted"
	TaskRefundChannelStatsAdjustedKey = "task_refund_channel_stats_adjusted"
)

// RefundTaskUsedQuota 在一个主库事务内回冲异步任务累计到用户和渠道的用量。
// 渠道可能在任务完成前被删除，此时只回冲仍存在的用户记录。
func RefundTaskUsedQuota(userID int, channelID int, refundQuota int) error {
	if userID <= 0 {
		return errors.New("task refund user id is required")
	}
	if refundQuota <= 0 {
		return errors.New("task refund quota must be positive")
	}

	return DB.Transaction(func(tx *gorm.DB) error {
		userUpdate := tx.Unscoped().Model(&User{}).
			Where("id = ?", userID).
			UpdateColumn("used_quota", gorm.Expr("used_quota - ?", refundQuota))
		if userUpdate.Error != nil {
			return userUpdate.Error
		}
		if userUpdate.RowsAffected != 1 {
			return fmt.Errorf("task refund user %d was not found", userID)
		}

		if channelID <= 0 {
			return nil
		}
		channelUpdate := tx.Model(&Channel{}).
			Where("id = ?", channelID).
			UpdateColumn("used_quota", gorm.Expr("used_quota - ?", refundQuota))
		if channelUpdate.Error != nil {
			return channelUpdate.Error
		}
		return nil
	})
}

// UpdateWithStatus performs a conditional UPDATE guarded by fromStatus (CAS).
// Returns (true, nil) if this caller won the update, (false, nil) if
// another process already moved the task out of fromStatus. MySQL commonly
// reports changed rows rather than matched rows, so a same-value no-op update
// can also return false even when the status predicate still matched.
//
// Uses Model().Select("*").Updates() instead of Save() because GORM's Save
// falls back to INSERT ON CONFLICT when the WHERE-guarded UPDATE matches
// zero rows, which silently bypasses the CAS guard.
func (t *Task) UpdateWithStatus(fromStatus TaskStatus) (bool, error) {
	// 回调投递器独立维护其状态；轮询任务的整行 CAS 不能把在途租约覆盖掉。
	result := DB.Model(t).Where("status = ?", fromStatus).
		Select("*").
		Omit("callback_url", "callback_last_status", "callback_pending_status", "callback_attempts", "callback_next_attempt_at").
		Updates(t)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// TaskBulkUpdateByID performs an unconditional bulk UPDATE by primary key IDs.
// WARNING: This function has NO CAS (Compare-And-Swap) guard — it will overwrite
// any concurrent status changes. DO NOT use in billing/quota lifecycle flows
// (e.g., timeout, success, failure transitions that trigger refunds or settlements).
// For status transitions that involve billing, use Task.UpdateWithStatus() instead.
func TaskBulkUpdateByID(ids []int64, params map[string]any) error {
	if len(ids) == 0 {
		return nil
	}
	return DB.Model(&Task{}).
		Where("id in (?)", ids).
		Updates(params).Error
}

type TaskQuotaUsage struct {
	Mode  string  `json:"mode"`
	Count float64 `json:"count"`
}

// TaskCountAllTasks returns total tasks that match the given query params (admin usage)
func TaskCountAllTasks(queryParams SyncTaskQueryParams) int64 {
	var total int64
	query := DB.Model(&Task{})
	if queryParams.ChannelID != "" {
		query = query.Where("channel_id = ?", queryParams.ChannelID)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.UserID != "" {
		query = query.Where("user_id = ?", queryParams.UserID)
	}
	if len(queryParams.UserIDs) != 0 {
		query = query.Where("user_id in (?)", queryParams.UserIDs)
	}
	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.RequestID != "" {
		query = query.Where("request_id = ?", queryParams.RequestID)
	}
	if queryParams.Username != "" {
		userIDs := DB.Model(&User{}).Select("id").Where("username = ?", queryParams.Username)
		query = query.Where("user_id IN (?)", userIDs)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}
	_ = query.Count(&total).Error
	return total
}

// TaskCountAllUserTask returns total tasks for given user
func TaskCountAllUserTask(userId int, queryParams SyncTaskQueryParams) int64 {
	var total int64
	query := DB.Model(&Task{}).Where("user_id = ?", userId)
	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.RequestID != "" {
		query = query.Where("request_id = ?", queryParams.RequestID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}
	_ = query.Count(&total).Error
	return total
}
func (t *Task) ToOpenAIVideo() *dto.OpenAIVideo {
	openAIVideo := dto.NewOpenAIVideo()
	openAIVideo.ID = t.TaskID
	openAIVideo.Status = t.Status.ToVideoStatus()
	openAIVideo.Model = t.Properties.OriginModelName
	openAIVideo.SetProgressStr(t.Progress)
	openAIVideo.CreatedAt = t.CreatedAt
	if t.Status == TaskStatusSuccess {
		if t.FinishTime != 0 {
			openAIVideo.CompletedAt = t.FinishTime
		} else {
			openAIVideo.CompletedAt = t.UpdatedAt
		}
	}
	return openAIVideo
}
