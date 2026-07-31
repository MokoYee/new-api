package relay

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/tidwall/gjson"
)

const (
	volcArkDefaultFramesPerSecond = 24
)

// TaskModel2VolcArkVideoTask 只构造火山方舟公开字段，不复用内部或统一层 DTO。
func TaskModel2VolcArkVideoTask(task *model.Task) *dto.VolcArkVideoTaskResponse {
	response := &dto.VolcArkVideoTaskResponse{
		ServiceTier:           dto.VolcArkDefaultServiceTier,
		ExecutionExpiresAfter: dto.VolcArkDefaultExecutionExpiresAfter,
		OutputFormat:          dto.VolcArkDefaultOutputFormat,
	}
	if task == nil {
		return response
	}

	response.ID = task.TaskID
	response.Model = strings.TrimSpace(task.Properties.OriginModelName)
	if response.Model == "" && task.PrivateData.BillingContext != nil {
		response.Model = strings.TrimSpace(task.PrivateData.BillingContext.OriginModelName)
	}
	response.Status = volcArkVideoTaskStatus(task)
	response.CreatedAt = task.CreatedAt
	if response.CreatedAt == 0 {
		response.CreatedAt = task.SubmitTime
	}
	response.UpdatedAt = task.UpdatedAt
	if response.UpdatedAt == 0 {
		response.UpdatedAt = response.CreatedAt
	}
	applyVolcArkTaskContext(response, task.PrivateData.VolcArkContext)
	applyVolcArkTaskData(response, task.Data)

	switch task.Status {
	case model.TaskStatusSuccess:
		applyVolcArkCompletedTaskContext(response, task.PrivateData.VolcArkContext)
		applyVolcArkCompletedTaskData(response, task.Data)
		videoURL := strings.TrimSpace(task.GetResultURL())
		if videoURL == "" {
			videoURL = firstVolcArkTaskDataString(task.Data, "content.video_url")
		}
		lastFrameURL := firstVolcArkTaskDataString(task.Data, "content.last_frame_url")
		if videoURL != "" || lastFrameURL != "" {
			response.Content = &dto.VolcArkVideoTaskContent{
				VideoURL:     videoURL,
				LastFrameURL: lastFrameURL,
			}
		}
		completionTokens, totalTokens := relaycommon.ExtractTaskUsageTokens(task.Data)
		if completionTokens > 0 || totalTokens > 0 {
			response.Usage = &dto.VolcArkVideoTaskUsage{
				CompletionTokens: completionTokens,
				TotalTokens:      totalTokens,
			}
			if webSearch, ok := firstVolcArkTaskDataInt(task.Data, "usage.tool_usage.web_search"); ok {
				response.Usage.ToolUsage = &dto.VolcArkVideoTaskToolUsage{WebSearch: int(webSearch)}
			}
		}
		if response.FramesPerSecond == nil {
			framesPerSecond := volcArkDefaultFramesPerSecond
			response.FramesPerSecond = &framesPerSecond
		}
	case model.TaskStatusFailure:
		publicError := publicVideoGenerationTaskError(task)
		response.Error = &dto.VolcArkVideoTaskRuntimeError{
			Code:    publicError.Code,
			Message: publicError.Message,
		}
	}
	return response
}

// volcArkVideoTaskStatus 只输出火山方舟公开的六种状态，禁止透传供应商私有状态。
func volcArkVideoTaskStatus(task *model.Task) string {
	if task == nil {
		return "queued"
	}

	if task.Status != model.TaskStatusSuccess {
		// 内部四态无法区分取消与超时，只读取这两个明确的火山终态。
		for _, path := range volcArkTaskDataPaths("status") {
			status := strings.ToLower(strings.TrimSpace(gjson.GetBytes(task.Data, path).String()))
			switch status {
			case "cancelled", "expired":
				return status
			case "canceled":
				return "cancelled"
			}
		}
	}

	switch task.Status {
	case model.TaskStatusInProgress:
		return "running"
	case model.TaskStatusSuccess:
		return "succeeded"
	case model.TaskStatusFailure:
		return "failed"
	default:
		return "queued"
	}
}

func applyVolcArkTaskContext(response *dto.VolcArkVideoTaskResponse, context *model.VolcArkTaskContext) {
	if response == nil || context == nil {
		return
	}
	if context.ServiceTier != "" {
		response.ServiceTier = context.ServiceTier
	}
	if context.ExecutionExpiresAfter > 0 {
		response.ExecutionExpiresAfter = context.ExecutionExpiresAfter
	}
	response.GenerateAudio = context.GenerateAudio
	response.Draft = context.Draft
	response.Priority = context.Priority
	response.SafetyIdentifier = context.SafetyIdentifier
	response.DraftTaskID = context.DraftTaskID
	if context.OutputFormat != "" {
		response.OutputFormat = context.OutputFormat
	}
}

func applyVolcArkTaskData(response *dto.VolcArkVideoTaskResponse, data []byte) {
	if response == nil || len(data) == 0 {
		return
	}
	if value := firstVolcArkTaskDataString(data, "service_tier"); value != "" {
		response.ServiceTier = value
	}
	if value, ok := firstVolcArkTaskDataInt(data, "execution_expires_after"); ok {
		response.ExecutionExpiresAfter = int(value)
	}
	if value, ok := firstVolcArkTaskDataBool(data, "generate_audio"); ok {
		response.GenerateAudio = value
	}
	if value, ok := firstVolcArkTaskDataBool(data, "draft"); ok {
		response.Draft = value
	}
	if value, ok := firstVolcArkTaskDataInt(data, "priority"); ok {
		response.Priority = int(value)
	}
	if value := firstVolcArkTaskDataString(data, "output_format"); value != "" {
		response.OutputFormat = value
	}
	if value := firstVolcArkTaskDataString(data, "safety_identifier"); value != "" {
		response.SafetyIdentifier = value
	}
	if value := firstVolcArkTaskDataString(data, "draft_task_id"); value != "" {
		response.DraftTaskID = value
	}
}

func applyVolcArkCompletedTaskContext(response *dto.VolcArkVideoTaskResponse, context *model.VolcArkTaskContext) {
	if response == nil || context == nil {
		return
	}
	response.Resolution = context.Resolution
	response.Ratio = context.Ratio
	if context.Frames > 0 {
		frames := context.Frames
		response.Frames = &frames
	} else if context.Duration > 0 {
		duration := context.Duration
		response.Duration = &duration
	}
}

func applyVolcArkCompletedTaskData(response *dto.VolcArkVideoTaskResponse, data []byte) {
	if response == nil || len(data) == 0 {
		return
	}
	if value := firstVolcArkTaskDataString(data, "resolution"); value != "" {
		response.Resolution = value
	}
	if value := firstVolcArkTaskDataString(data, "ratio"); value != "" {
		response.Ratio = value
	}
	if value, ok := firstVolcArkTaskDataInt(data, "frames"); ok && value > 0 {
		frames := int(value)
		response.Frames = &frames
		response.Duration = nil
	} else if response.Frames == nil {
		if value, ok := firstVolcArkTaskDataInt(data, "duration"); ok {
			duration := int(value)
			response.Duration = &duration
		}
	}
	if value, ok := firstVolcArkTaskDataInt(data, "framespersecond"); ok {
		framesPerSecond := int(value)
		response.FramesPerSecond = &framesPerSecond
	}
	if value, ok := firstVolcArkTaskDataInt(data, "seed"); ok {
		response.Seed = &value
	}
	for _, path := range volcArkTaskDataPaths("tools") {
		value := gjson.GetBytes(data, path)
		if !value.IsArray() {
			continue
		}
		var tools []dto.VolcArkVideoTaskTool
		if err := common.Unmarshal([]byte(value.Raw), &tools); err == nil && len(tools) > 0 {
			response.Tools = tools
			break
		}
	}
}

func firstVolcArkTaskDataString(data []byte, field string) string {
	for _, path := range volcArkTaskDataPaths(field) {
		value := gjson.GetBytes(data, path)
		if value.Exists() && (value.Type == gjson.String || value.Type == gjson.Number) {
			if text := strings.TrimSpace(value.String()); text != "" {
				return text
			}
		}
	}
	return ""
}

func firstVolcArkTaskDataInt(data []byte, field string) (int64, bool) {
	for _, path := range volcArkTaskDataPaths(field) {
		value := gjson.GetBytes(data, path)
		if value.Exists() && value.Type == gjson.Number {
			return value.Int(), true
		}
	}
	return 0, false
}

func firstVolcArkTaskDataBool(data []byte, field string) (bool, bool) {
	for _, path := range volcArkTaskDataPaths(field) {
		value := gjson.GetBytes(data, path)
		if value.Exists() && value.Type == gjson.True {
			return true, true
		}
		if value.Exists() && value.Type == gjson.False {
			return false, true
		}
	}
	return false, false
}

func volcArkTaskDataPaths(field string) []string {
	return []string{
		field,
		"task." + field,
		"data." + field,
		"data.task." + field,
		"data.data." + field,
		"data.data.task." + field,
		"response." + field,
		"response.data." + field,
		"response.data.task." + field,
	}
}
