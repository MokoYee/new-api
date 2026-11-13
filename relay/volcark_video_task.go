package relay

import (
	"errors"
	"math"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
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
	}
	if task == nil {
		return response
	}

	response.ID = task.TaskID
	response.Model = strings.TrimSpace(task.Properties.OriginModelName)
	if response.Model == "" && task.PrivateData.BillingContext != nil {
		response.Model = strings.TrimSpace(task.PrivateData.BillingContext.OriginModelName)
	}
	response.Status = VolcArkVideoTaskStatus(task)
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
		if response.Status == "failed" {
			publicError := publicVideoGenerationTaskError(task)
			response.Error = &dto.VolcArkVideoTaskRuntimeError{
				Code:    publicError.Code,
				Message: publicError.Message,
			}
		}
	}
	return response
}

// VolcArkVideoTaskStatus 禁止透传供应商私有状态，并将内部状态映射到 Ark 公共状态。
// 平台没有本地排队队列；任务已被上游受理后，queued 对客户端统一表现为 running。
func VolcArkVideoTaskStatus(task *model.Task) string {
	if task == nil {
		return "running"
	}

	switch task.Status {
	case model.TaskStatusSuccess:
		return "succeeded"
	case model.TaskStatusFailure:
		// 内部失败态无法区分取消与超时，只读取上游明确的 Ark 终态。
		for _, path := range volcArkTaskDataPaths("status") {
			status := strings.ToLower(strings.TrimSpace(gjson.GetBytes(task.Data, path).String()))
			switch status {
			case "expired":
				return "expired"
			case "cancelled", "canceled":
				return "cancelled"
			}
		}
		return "failed"
	case model.TaskStatusNotStart, model.TaskStatusSubmitted, model.TaskStatusQueued:
		return "running"
	case model.TaskStatusInProgress:
		return "running"
	default:
		return "running"
	}
}

// BuildVolcArkTaskCallbackPayload 构造与 Ark 任务详情一致的回调报文。
// 客户端使用的平台模型名只用于计费和路由，回调详情沿用任务实际映射到的上游模型名。
func BuildVolcArkTaskCallbackPayload(task *model.Task) (string, []byte, error) {
	response := TaskModel2VolcArkVideoTask(task)
	if task != nil && strings.TrimSpace(task.Properties.UpstreamModelName) != "" {
		response.Model = strings.TrimSpace(task.Properties.UpstreamModelName)
	}
	payload, err := common.Marshal(response)
	if err != nil {
		return "", nil, err
	}
	return response.Status, payload, nil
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
	response.OutputFormat = context.OutputFormat
	response.Draft = context.Draft
	response.Priority = context.Priority
	response.SafetyIdentifier = context.SafetyIdentifier
	response.DraftTaskID = context.DraftTaskID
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
	if value := firstVolcArkTaskDataString(data, "output_format"); value != "" {
		response.OutputFormat = value
	}
	if value, ok := firstVolcArkTaskDataBool(data, "draft"); ok {
		response.Draft = value
	}
	if value, ok := firstVolcArkTaskDataInt(data, "priority"); ok {
		response.Priority = int(value)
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

// applyAuthorizedVolcArkBilling 只对已授权查询发布最终金额，不影响回调或其他协议。
// WARNING: 成功态先于结算可见时返回可重试错误，不能泄露预扣费作为最终费用。
func applyAuthorizedVolcArkBilling(c *gin.Context, task *model.Task, response *dto.VolcArkVideoTaskResponse) *dto.TaskError {
	enabled, err := model.GetUserAPIBillingEnabled(c.GetInt("id"))
	if err != nil {
		common.SysError("read API billing permission: " + err.Error())
		return nil
	}
	if !enabled {
		return nil
	}
	c.Header("Cache-Control", "private, no-store")
	if task.Status != model.TaskStatusSuccess && task.Status != model.TaskStatusFailure {
		return nil
	}
	settlement := task.PrivateData.BillingSettlement
	if settlement == nil || settlement.Quota != task.Quota || settlement.Quota < 0 || settlement.QuotaPerUnit <= 0 || math.IsNaN(settlement.QuotaPerUnit) || math.IsInf(settlement.QuotaPerUnit, 0) || (task.Status == model.TaskStatusFailure && settlement.Quota != 0) {
		c.Header("Retry-After", "1")
		return service.TaskErrorWrapperLocal(errors.New("Task billing has not been confirmed; retry the query later"), "Billing.NotSettled", http.StatusServiceUnavailable)
	}
	quota := settlement.Quota
	cost := float64(quota) / settlement.QuotaPerUnit
	if math.IsNaN(cost) || math.IsInf(cost, 0) {
		return service.TaskErrorWrapperLocal(errors.New("Task billing conversion is invalid"), "Billing.InvalidConversion", http.StatusInternalServerError)
	}
	unit := settlement.QuotaPerUnit
	response.Quota = &quota
	response.CostUSD = &cost
	response.QuotaPerUnit = &unit
	return nil
}
