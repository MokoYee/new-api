package dto

import (
	"fmt"
	"net/http"
	"strings"
)

const (
	VolcArkDefaultServiceTier           = "default"
	VolcArkDefaultExecutionExpiresAfter = 172800
	VolcArkDefaultOutputFormat          = "mp4"
)

// VolcArkVideoTaskCreatedResponse 是火山方舟创建视频任务的严格响应契约。
type VolcArkVideoTaskCreatedResponse struct {
	ID string `json:"id"`
}

// VolcArkVideoTaskResponse 是火山方舟查询视频任务的严格响应契约。
// 可选字段使用 omitempty，避免向客户输出火山协议之外的空字段。
type VolcArkVideoTaskResponse struct {
	Quota        *int     `json:"quota,omitempty"`
	CostUSD      *float64 `json:"cost_usd,omitempty"`
	QuotaPerUnit *float64 `json:"quota_per_unit,omitempty"`

	ID                    string                        `json:"id"`
	Model                 string                        `json:"model"`
	Status                string                        `json:"status"`
	Content               *VolcArkVideoTaskContent      `json:"content,omitempty"`
	Usage                 *VolcArkVideoTaskUsage        `json:"usage,omitempty"`
	Error                 *VolcArkVideoTaskRuntimeError `json:"error"`
	CreatedAt             int64                         `json:"created_at"`
	UpdatedAt             int64                         `json:"updated_at"`
	Seed                  *int64                        `json:"seed,omitempty"`
	Resolution            string                        `json:"resolution,omitempty"`
	Ratio                 string                        `json:"ratio,omitempty"`
	Duration              *int                          `json:"duration,omitempty"`
	Frames                *int                          `json:"frames,omitempty"`
	FramesPerSecond       *int                          `json:"framespersecond,omitempty"`
	Tools                 []VolcArkVideoTaskTool        `json:"tools,omitempty"`
	SafetyIdentifier      string                        `json:"safety_identifier,omitempty"`
	DraftTaskID           string                        `json:"draft_task_id,omitempty"`
	ServiceTier           string                        `json:"service_tier"`
	ExecutionExpiresAfter int                           `json:"execution_expires_after"`
	GenerateAudio         bool                          `json:"generate_audio"`
	OutputFormat          string                        `json:"output_format,omitempty"`
	Draft                 bool                          `json:"draft"`
	Priority              int                           `json:"priority"`
}

type VolcArkVideoTaskContent struct {
	VideoURL     string `json:"video_url"`
	LastFrameURL string `json:"last_frame_url,omitempty"`
}

type VolcArkVideoTaskUsage struct {
	CompletionTokens int                        `json:"completion_tokens"`
	TotalTokens      int                        `json:"total_tokens"`
	ToolUsage        *VolcArkVideoTaskToolUsage `json:"tool_usage,omitempty"`
}

type VolcArkVideoTaskToolUsage struct {
	WebSearch int `json:"web_search"`
}

type VolcArkVideoTaskTool struct {
	Type string `json:"type"`
}

type VolcArkVideoTaskRuntimeError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// VolcArkTaskErrorResponse 是火山方舟任务同步请求失败时的严格错误信封。
type VolcArkTaskErrorResponse struct {
	Error VolcArkTaskError `json:"error"`
}

type VolcArkTaskError struct {
	Code    string  `json:"code"`
	Message string  `json:"message"`
	Param   *string `json:"param,omitempty"`
	Type    string  `json:"type"`
}

// NewVolcArkTaskNotFound 构造严格 Ark 协议的任务不存在错误。
func NewVolcArkTaskNotFound(taskID string) *TaskError {
	return &TaskError{
		Code:       "NotFound.TaskId",
		Message:    fmt.Sprintf("The specified Task %s is not found.", strings.TrimSpace(taskID)),
		StatusCode: http.StatusNotFound,
		LocalError: true,
	}
}

// NewVolcArkRunningTaskDeletionError 构造严格 Ark 协议的运行中任务删除冲突错误。
func NewVolcArkRunningTaskDeletionError(taskID string, requestID string) *TaskError {
	return &TaskError{
		Code:       "InvalidAction.RunningTaskDeletion",
		Message:    fmt.Sprintf("Cannot delete task `%s` because it is currently running. Request id: %s", strings.TrimSpace(taskID), strings.TrimSpace(requestID)),
		StatusCode: http.StatusConflict,
		LocalError: true,
	}
}

// NewVolcArkTaskFallbackError 将平台无法直接映射的错误收敛为火山方舟通用错误语义。
func NewVolcArkTaskFallbackError(statusCode int) VolcArkTaskError {
	errorResponse := VolcArkTaskError{
		Code:    "InvalidParameter",
		Message: "One or more parameters specified in the request are not valid.",
		Type:    VolcArkTaskErrorType(statusCode),
	}
	switch statusCode {
	case http.StatusUnauthorized:
		errorResponse.Code = "AuthenticationError"
		errorResponse.Message = "The authentication credentials are missing or invalid."
	case http.StatusForbidden:
		errorResponse.Code = "AccessDenied"
		errorResponse.Message = "You do not have access to the requested resource."
	case http.StatusNotFound:
		errorResponse.Code = "NotFound.Resource"
		errorResponse.Message = "The specified resource was not found."
	case http.StatusTooManyRequests:
		errorResponse.Code = "ServerOverloaded"
		errorResponse.Message = "The service is currently unable to handle additional requests. Please retry later."
	default:
		if statusCode >= http.StatusInternalServerError {
			errorResponse.Code = "InternalServiceError"
			errorResponse.Message = "The service encountered an internal error."
		}
	}
	return errorResponse
}

// VolcArkTaskErrorType 将 HTTP 状态映射为火山方舟错误类型。
func VolcArkTaskErrorType(statusCode int) string {
	switch statusCode {
	case http.StatusBadRequest:
		return "BadRequest"
	case http.StatusUnauthorized:
		return "Unauthorized"
	case http.StatusForbidden:
		return "Forbidden"
	case http.StatusNotFound:
		return "NotFound"
	case http.StatusConflict:
		return "Conflict"
	case http.StatusTooManyRequests:
		return "TooManyRequests"
	default:
		if statusCode >= http.StatusInternalServerError {
			return "InternalServerError"
		}
		return "BadRequest"
	}
}
