package dto

import (
	"strconv"
	"strings"
)

const (
	VideoStatusUnknown    = "unknown"
	VideoStatusQueued     = "queued"
	VideoStatusInProgress = "in_progress"
	VideoStatusCompleted  = "completed"
	VideoStatusFailed     = "failed"
)

type OpenAIVideo struct {
	ID                 string            `json:"id"`
	TaskID             string            `json:"task_id,omitempty"` //兼容旧接口 待废弃
	Object             string            `json:"object"`
	Model              string            `json:"model"`
	Status             string            `json:"status"` // Should use VideoStatus constants: VideoStatusQueued, VideoStatusInProgress, VideoStatusCompleted, VideoStatusFailed
	Progress           int               `json:"progress"`
	CreatedAt          int64             `json:"created_at"`
	CompletedAt        int64             `json:"completed_at,omitempty"`
	ExpiresAt          int64             `json:"expires_at,omitempty"`
	Seconds            string            `json:"seconds,omitempty"`
	Size               string            `json:"size,omitempty"`
	RemixedFromVideoID string            `json:"remixed_from_video_id,omitempty"`
	Error              *OpenAIVideoError `json:"error,omitempty"`
	Metadata           map[string]any    `json:"metadata,omitempty"`
}

func (m *OpenAIVideo) SetProgressStr(progress string) {
	progress = strings.TrimSuffix(progress, "%")
	m.Progress, _ = strconv.Atoi(progress)
}
func (m *OpenAIVideo) SetMetadata(k string, v any) {
	if m.Metadata == nil {
		m.Metadata = make(map[string]any)
	}
	m.Metadata[k] = v
}
func NewOpenAIVideo() *OpenAIVideo {
	return &OpenAIVideo{
		Object: "video",
		Status: VideoStatusQueued,
	}
}

type OpenAIVideoError struct {
	Message string `json:"message"`
	Code    string `json:"code"`
}

// LegacyVideoGenerationMetadata 是旧视频查询接口公开的结果元数据。
type LegacyVideoGenerationMetadata struct {
	URL string `json:"url"`
}

// LegacyVideoGenerationTaskData 保留历史客户端可能读取的 data.* 字段，
// 严禁加入渠道、用户、计费、数据库主键、模型映射或原始上游响应。
type LegacyVideoGenerationTaskData struct {
	TaskID     string `json:"task_id"`
	CreatedAt  int64  `json:"created_at"`
	UpdatedAt  int64  `json:"updated_at"`
	Status     string `json:"status"`
	Progress   string `json:"progress"`
	ResultURL  string `json:"result_url,omitempty"`
	FailReason string `json:"fail_reason"`
	SubmitTime int64  `json:"submit_time"`
	StartTime  int64  `json:"start_time"`
	FinishTime int64  `json:"finish_time"`
}

// LegacyVideoGenerationTaskResponse 同时提供文档规定的顶层字段和脱敏后的
// data 兼容别名，便于存量客户端平滑迁移。
type LegacyVideoGenerationTaskResponse struct {
	ID          string                         `json:"id"`
	TaskID      string                         `json:"task_id"`
	Object      string                         `json:"object"`
	Model       string                         `json:"model"`
	Status      string                         `json:"status"`
	Progress    int                            `json:"progress"`
	CreatedAt   int64                          `json:"created_at"`
	CompletedAt int64                          `json:"completed_at,omitempty"`
	Metadata    *LegacyVideoGenerationMetadata `json:"metadata,omitempty"`
	Error       *OpenAIVideoError              `json:"error"`
	Code        string                         `json:"code"`
	Message     string                         `json:"message"`
	Data        LegacyVideoGenerationTaskData  `json:"data"`
}
