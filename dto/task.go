package dto

import (
	"encoding/json"
)

type TaskError struct {
	// NoRetry 防止上游已受理后再次提交同一个任务。
	NoRetry   bool   `json:"-"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Data      any    `json:"data"`
	RequestID string `json:"request_id,omitempty"`
	// UsageErrorLogged 仅在本次失败已调用使用日志记录后置位，防止最终提交出口重复记录。
	UsageErrorLogged bool `json:"-"`
	// GatewayError 仅由本站定价、预扣入口设置，不能根据上游返回的同名错误码推断。
	GatewayError bool `json:"-"`
	// ArkParam 仅供严格 Ark 任务错误响应使用，不进入普通任务错误 JSON。
	ArkParam   string `json:"-"`
	StatusCode int    `json:"-"`
	LocalError bool   `json:"-"`
	Error      error  `json:"-"`
}

// IsGatewayError 根据可信来源标记识别平台前置错误，避免上游同名错误码绕过业务协议及日志。
func (e *TaskError) IsGatewayError() bool {
	return e != nil && e.GatewayError
}

type TaskData interface {
	SunoDataResponse | []SunoDataResponse | string | any
}

const TaskSuccessCode = "success"

type TaskResponse[T TaskData] struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Data    T      `json:"data"`
}

func (t *TaskResponse[T]) IsSuccess() bool {
	return t.Code == TaskSuccessCode
}

type TaskDto struct {
	ID        int64  `json:"id"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
	TaskID    string `json:"task_id"`
	RequestID string `json:"request_id,omitempty"`
	// UpstreamTaskID 仅由管理员任务日志接口填充，不得进入普通用户响应。
	UpstreamTaskID       string          `json:"upstream_task_id,omitempty"`
	Platform             string          `json:"platform"`
	Model                string          `json:"model,omitempty"`
	UserId               int             `json:"user_id"`
	Group                string          `json:"group"`
	ChannelId            int             `json:"channel_id,omitempty"`
	ChannelName          string          `json:"channel_name,omitempty"` // 仅由管理员任务日志接口填充，不得进入普通用户响应。
	Quota                int             `json:"quota"`
	Action               string          `json:"action"`
	Status               string          `json:"status"`
	FailReason           string          `json:"fail_reason"`
	ResultURL            string          `json:"result_url,omitempty"` // 任务结果 URL（视频地址等）
	LegacyVideoAvailable bool            `json:"legacy_video_available,omitempty"`
	ResultDiscarded      bool            `json:"result_discarded,omitempty"`
	SubmitTime           int64           `json:"submit_time"`
	StartTime            int64           `json:"start_time"`
	FinishTime           int64           `json:"finish_time"`
	Duration             int             `json:"duration,omitempty"`
	Progress             string          `json:"progress"`
	Properties           any             `json:"properties"`
	Username             string          `json:"username,omitempty"`
	Data                 json.RawMessage `json:"data,omitempty"`
	AdminInfo            *TaskAdminInfo  `json:"admin_info,omitempty"`
	RootInfo             *TaskRootInfo   `json:"root_info,omitempty"`
}

type TaskPluginInfo struct {
	Key     string                `json:"key"`
	Name    string                `json:"name"`
	Version string                `json:"version,omitempty"`
	Author  *TaskPluginAuthorInfo `json:"author,omitempty"`
}

type TaskPluginAuthorInfo struct {
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

type TaskPluginRuntimeInfo struct {
	Key        string `json:"key"`
	Version    string `json:"version"`
	APIVersion int    `json:"api_version"`
	Generation uint64 `json:"generation"`
}

type TaskAdminInfo struct {
	RequestID   string          `json:"request_id,omitempty"`
	RequestPath string          `json:"request_path,omitempty"`
	TaskPlugin  *TaskPluginInfo `json:"task_plugin,omitempty"`
}

type TaskRootInfo struct {
	TaskPlugin     *TaskPluginRuntimeInfo `json:"task_plugin,omitempty"`
	UpstreamTaskID string                 `json:"upstream_task_id,omitempty"`
	NodeName       string                 `json:"node_name,omitempty"`
}

// SeedanceTaskLogDto 是视频任务日志的稳定公开契约，type 区分 Seedance、Wan 和 MiniMax。
// 原始任务响应、凭证和私有计费上下文不得进入该结构。
type SeedanceTaskLogDto struct {
	ID                     int64    `json:"id"`
	Type                   string   `json:"type"`
	UserID                 int      `json:"user_id"`
	Username               string   `json:"username,omitempty"`
	Group                  string   `json:"group"`
	TokenID                int      `json:"token_id"`
	TokenName              string   `json:"token_name"`
	SubmitTime             int64    `json:"submit_time"`
	FinishTime             int64    `json:"finish_time,omitempty"`
	TaskID                 string   `json:"task_id"`
	RequestID              string   `json:"request_id,omitempty"`
	Status                 string   `json:"status"`
	Model                  string   `json:"model"`
	Resolution             string   `json:"resolution,omitempty"`
	Duration               int      `json:"duration,omitempty"`
	InputHasVideo          *bool    `json:"input_has_video,omitempty"`
	ModelPrice             float64  `json:"model_price,omitempty"`
	BillingExprB64         string   `json:"expr_b64,omitempty"`
	MatchedTier            string   `json:"matched_tier,omitempty"`
	GroupRatio             float64  `json:"group_ratio"`
	PreConsumedQuota       int      `json:"pre_consumed_quota"`
	ActualQuota            *int     `json:"actual_quota,omitempty"`
	QuotaDelta             *int     `json:"quota_delta,omitempty"`
	TotalTokens            int      `json:"total_tokens"`
	CompletionTokens       int      `json:"completion_tokens"`
	UsageTotalSeconds      *float64 `json:"usage_total_seconds,omitempty"`
	UsageInputSeconds      *float64 `json:"usage_input_seconds,omitempty"`
	UsageOutputSeconds     *float64 `json:"usage_output_seconds,omitempty"`
	UsageInputImages       *int     `json:"usage_input_images,omitempty"`
	UsageInputAudioSeconds *float64 `json:"usage_input_audio_seconds,omitempty"`
	FailReason             string   `json:"fail_reason,omitempty"`
	ResultURL              string   `json:"result_url,omitempty"`
	ChannelID              int      `json:"channel_id,omitempty"`
	ChannelName            string   `json:"channel_name,omitempty"`
	UpstreamTaskID         string   `json:"upstream_task_id,omitempty"`
}

type FetchReq struct {
	IDs []string `json:"ids"`
}
