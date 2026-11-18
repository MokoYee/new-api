package controller

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type volcArkTaskRequestContext struct {
	Content []struct {
		Type      string `json:"type"`
		DraftTask *struct {
			ID string `json:"id"`
		} `json:"draft_task"`
	} `json:"content"`
	ServiceTier           string `json:"service_tier"`
	ExecutionExpiresAfter *int   `json:"execution_expires_after"`
	GenerateAudio         *bool  `json:"generate_audio"`
	Draft                 *bool  `json:"draft"`
	Priority              *int   `json:"priority"`
	OutputFormat          string `json:"output_format"`
	Resolution            string `json:"resolution"`
	Ratio                 string `json:"ratio"`
	Duration              *int   `json:"duration"`
	Frames                *int   `json:"frames"`
	SafetyIdentifier      string `json:"safety_identifier"`
	CallbackURL           string `json:"callback_url"`
}

func buildVolcArkTaskContext(c *gin.Context) *model.VolcArkTaskContext {
	context := &model.VolcArkTaskContext{
		ServiceTier:           dto.VolcArkDefaultServiceTier,
		ExecutionExpiresAfter: dto.VolcArkDefaultExecutionExpiresAfter,
		GenerateAudio:         true,
		OutputFormat:          dto.VolcArkDefaultOutputFormat,
	}
	var request volcArkTaskRequestContext
	if c == nil || common.UnmarshalBodyReusable(c, &request) != nil {
		return context
	}
	if value := strings.TrimSpace(request.ServiceTier); value != "" {
		context.ServiceTier = value
	}
	if request.ExecutionExpiresAfter != nil {
		context.ExecutionExpiresAfter = *request.ExecutionExpiresAfter
	}
	if request.GenerateAudio != nil {
		context.GenerateAudio = *request.GenerateAudio
	}
	if request.Draft != nil {
		context.Draft = *request.Draft
	}
	if request.Priority != nil {
		context.Priority = *request.Priority
	}
	if value := strings.TrimSpace(request.OutputFormat); value != "" {
		context.OutputFormat = value
	}
	context.Resolution = strings.TrimSpace(request.Resolution)
	context.Ratio = strings.TrimSpace(request.Ratio)
	if request.Duration != nil {
		context.Duration = *request.Duration
	}
	if request.Frames != nil {
		context.Frames = *request.Frames
	}
	context.SafetyIdentifier = request.SafetyIdentifier
	context.CallbackURL = request.CallbackURL
	for _, item := range request.Content {
		if item.Type == "draft_task" && item.DraftTask != nil {
			context.DraftTaskID = strings.TrimSpace(item.DraftTask.ID)
			break
		}
	}
	return context
}

func volcArkTaskErrorResponse(taskErr *dto.TaskError) (int, dto.VolcArkTaskErrorResponse) {
	statusCode := http.StatusInternalServerError
	if taskErr != nil && taskErr.StatusCode >= 100 && taskErr.StatusCode <= 599 {
		statusCode = taskErr.StatusCode
	}
	response := dto.VolcArkTaskErrorResponse{Error: dto.NewVolcArkTaskFallbackError(statusCode)}
	if taskErr == nil {
		return statusCode, response
	}

	// 平台内部错误不得暴露实现细节；上游和边界校验错误保留具体原因。
	if taskErr.StatusCode >= http.StatusInternalServerError &&
		(taskErr.LocalError || taskErr.Code != "fail_to_fetch_task") {
		return statusCode, response
	}
	if message := strings.TrimSpace(taskErr.Message); message != "" {
		response.Error.Message = message
	}
	if param := strings.TrimSpace(taskErr.ArkParam); param != "" {
		response.Error.Param = &param
	}
	if taskErr.Code == "NotFound.TaskId" || taskErr.Code == "InvalidAction.RunningTaskDeletion" {
		response.Error.Code = taskErr.Code
		emptyParam := ""
		response.Error.Param = &emptyParam
	}
	if taskErr.LocalError {
		var materialErr *service.UnifiedVideoMaterialError
		if errors.As(taskErr.Error, &materialErr) && materialErr.AssetRejected {
			// 审核拒绝虽然发生在本地素材准备阶段，公开错误码仍取真实上游业务原因。
			response.Error.Code = materialErr.Code
		}
		if statusCode == http.StatusBadRequest && taskErr.Code == "asset_reupload_required" {
			// 下载失败用请求字段定位素材，请求标识使用平台本次请求的编号。
			response.Error.Message = "The request failed because the source file for a referenced asset could not be downloaded."
			if response.Error.Param != nil {
				response.Error.Message = fmt.Sprintf("The request failed because the source file for the asset referenced in '%s' could not be downloaded.", *response.Error.Param)
			}
			if requestID := strings.TrimSpace(taskErr.RequestID); requestID != "" {
				response.Error.Message += " Request id: " + requestID
			}
		}
		return statusCode, response
	}
	if code := strings.TrimSpace(taskErr.Code); code != "" && code != "fail_to_fetch_task" {
		response.Error.Code = code
	}

	upstreamError := gjson.Parse(strings.TrimSpace(taskErr.Message))
	if upstreamError.IsObject() {
		// 无可识别错误字段时使用通用提示，不能把上游整段 JSON 放入 message。
		response.Error.Message = dto.NewVolcArkTaskFallbackError(statusCode).Message
		if value := firstVolcArkErrorField(upstreamError, "error.code", "code", "error_code", "errorCode"); value != "" {
			response.Error.Code = value
		}
		if value := firstVolcArkErrorField(upstreamError, "error.message", "message", "msg", "error_msg", "errorMessage"); value != "" {
			response.Error.Message = value
		} else if errorValue := upstreamError.Get("error"); errorValue.Type == gjson.String && strings.TrimSpace(errorValue.String()) != "" {
			response.Error.Message = strings.TrimSpace(errorValue.String())
		}
		if param := firstVolcArkErrorField(upstreamError, "error.param", "param", "data.param"); param != "" {
			response.Error.Param = &param
		}
	}
	return statusCode, response
}

// DeleteVolcArkVideoTask 仅更新严格 Ark 协议的记录可见性，不改变真实任务生命周期。
func DeleteVolcArkVideoTask(c *gin.Context) {
	taskID := strings.TrimSpace(c.Param("task_id"))
	requestID := strings.TrimSpace(c.GetString(common.RequestIdKey))
	if requestID == "" {
		requestID = common.NewRequestId()
		c.Set(common.RequestIdKey, requestID)
	}
	task, visible, err := service.FindVisibleVolcArkTask(c.GetInt("id"), c.GetInt("token_id"), taskID, time.Now())
	if err != nil {
		respondTaskError(c, service.TaskErrorWrapperLocal(err, "delete_task_failed", http.StatusInternalServerError))
		return
	}
	if !visible {
		respondTaskError(c, dto.NewVolcArkTaskNotFound(taskID))
		return
	}
	arkStatus := relay.VolcArkVideoTaskStatus(task)
	if arkStatus != "succeeded" && arkStatus != "failed" && arkStatus != "expired" {
		respondTaskError(c, dto.NewVolcArkRunningTaskDeletionError(taskID, requestID))
		return
	}
	if err := model.MarkVolcArkTaskDeleted(task.PrivateData.TokenId, task.ID, time.Now().Unix()); err != nil {
		respondTaskError(c, service.TaskErrorWrapperLocal(err, "delete_task_failed", http.StatusInternalServerError))
		return
	}
	c.Status(http.StatusNoContent)
}

func firstVolcArkErrorField(value gjson.Result, paths ...string) string {
	for _, path := range paths {
		if field := strings.TrimSpace(value.Get(path).String()); field != "" {
			return field
		}
	}
	return ""
}
