package controller

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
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
	response := dto.VolcArkTaskErrorResponse{Error: dto.VolcArkTaskError{
		Code:    "InternalServiceError",
		Message: "The service encountered an internal error.",
		Type:    dto.VolcArkTaskErrorType(statusCode),
	}}
	if taskErr == nil {
		return statusCode, response
	}

	// 平台内部错误不得暴露实现细节；上游和边界校验错误保留具体原因。
	if taskErr.StatusCode >= http.StatusInternalServerError &&
		(taskErr.LocalError || taskErr.Code != "fail_to_fetch_task") {
		return statusCode, response
	}
	response.Error.Code = strings.TrimSpace(taskErr.Code)
	response.Error.Message = strings.TrimSpace(taskErr.Message)
	if response.Error.Code == "" {
		response.Error.Code = "InvalidRequest"
	}
	if response.Error.Message == "" {
		response.Error.Message = http.StatusText(statusCode)
	}

	upstreamError := gjson.Parse(strings.TrimSpace(taskErr.Message))
	if upstreamError.IsObject() {
		if value := firstVolcArkErrorField(upstreamError, "error.code", "code", "error_code", "errorCode"); value != "" {
			response.Error.Code = value
		}
		if value := firstVolcArkErrorField(upstreamError, "error.message", "message", "msg", "error_msg", "errorMessage"); value != "" {
			response.Error.Message = value
		} else if errorValue := upstreamError.Get("error"); errorValue.Type == gjson.String && strings.TrimSpace(errorValue.String()) != "" {
			response.Error.Message = strings.TrimSpace(errorValue.String())
		}
		response.Error.Param = firstVolcArkErrorField(upstreamError, "error.param", "param", "data.param")
	}
	return statusCode, response
}

func firstVolcArkErrorField(value gjson.Result, paths ...string) string {
	for _, path := range paths {
		if field := strings.TrimSpace(value.Get(path).String()); field != "" {
			return field
		}
	}
	return ""
}
