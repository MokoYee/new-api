package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func MidjourneyErrorWrapper(code int, desc string) *taskdto.MidjourneyResponse {
	return &taskdto.MidjourneyResponse{
		Code:        code,
		Description: desc,
	}
}

func MidjourneyErrorWithStatusCodeWrapper(code int, desc string, statusCode int) *taskdto.MidjourneyResponseWithStatusCode {
	return &taskdto.MidjourneyResponseWithStatusCode{
		StatusCode: statusCode,
		Response:   *MidjourneyErrorWrapper(code, desc),
	}
}

//// OpenAIErrorWrapper wraps an error into an OpenAIErrorWithStatusCode
//func OpenAIErrorWrapper(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	text := err.Error()
//	lowerText := strings.ToLower(text)
//	if !strings.HasPrefix(lowerText, "get file base64 from url") && !strings.HasPrefix(lowerText, "mime type is not supported") {
//		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
//			common.SysLog(fmt.Sprintf("error: %s", text))
//			text = "请求上游地址失败"
//		}
//	}
//	openAIError := dto.OpenAIError{
//		Message: text,
//		Type:    "new_api_error",
//		Code:    code,
//	}
//	return &dto.OpenAIErrorWithStatusCode{
//		Error:      openAIError,
//		StatusCode: statusCode,
//	}
//}
//
//func OpenAIErrorWrapperLocal(err error, code string, statusCode int) *dto.OpenAIErrorWithStatusCode {
//	openaiErr := OpenAIErrorWrapper(err, code, statusCode)
//	openaiErr.LocalError = true
//	return openaiErr
//}

func ClaudeErrorWrapper(err error, code string, statusCode int) *dto.ClaudeErrorWithStatusCode {
	text := err.Error()
	lowerText := strings.ToLower(text)
	if !strings.HasPrefix(lowerText, "get file base64 from url") {
		if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
			common.SysLog(fmt.Sprintf("error: %s", text))
			text = "请求上游地址失败"
		}
	}
	claudeError := types.ClaudeError{
		Message: text,
		Type:    "new_api_error",
	}
	return &dto.ClaudeErrorWithStatusCode{
		Error:      claudeError,
		StatusCode: statusCode,
	}
}

func ClaudeErrorWrapperLocal(err error, code string, statusCode int) *dto.ClaudeErrorWithStatusCode {
	claudeErr := ClaudeErrorWrapper(err, code, statusCode)
	claudeErr.LocalError = true
	return claudeErr
}

func RelayErrorHandler(ctx context.Context, resp *http.Response, showBodyWhenFail bool) (newApiErr *types.NewAPIError) {
	newApiErr = types.InitOpenAIError(types.ErrorCodeBadResponseStatusCode, resp.StatusCode)

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return
	}
	CloseResponseBodyGracefully(resp)

	// 仅在 4xx + 开关开启时 stash 原始上游响应体与原始状态码，随 newApiErr 回流到错误
	// 日志记录点。使用 defer + 命名返回值：本函数后续会在多个分支重新赋值 newApiErr
	// （见下方 WithOpenAIError / NewOpenAIError 分支），defer 闭包按引用读取命名返回值，
	// 故能落到最终返回的那个对象上。
	// 注意：上面 io.ReadAll 失败的早退分支在此 defer 注册之前 return，不会 stash（无 body 可存），是预期行为。
	// 记录原始 resp.StatusCode，而非 ResetStatusCode 重映射后的值——避免 4xx→5xx 映射后漏记。
	if constant.ErrorLogEnabled && constant.ErrorLogDetailEnabled &&
		resp.StatusCode >= 400 && resp.StatusCode < 500 {
		stash := TruncateForErrorDetail(responseBody)
		upstreamStatus := resp.StatusCode
		defer func() {
			if newApiErr != nil {
				newApiErr.SetResponseBody(stash)
				newApiErr.SetUpstreamStatusCode(upstreamStatus)
			}
		}()
	}

	responseBodyText := string(responseBody)
	responseBodyPreview := common.LocalLogPreview(responseBodyText)
	buildErrWithBody := func(message string) error {
		if message == "" {
			return fmt.Errorf("bad response status code %d, body: %s", resp.StatusCode, responseBodyText)
		}
		return fmt.Errorf("bad response status code %d, message: %s, body: %s", resp.StatusCode, message, responseBodyText)
	}

	errResponse, parsed := parseGeneralErrorResponse(responseBody)
	if !parsed {
		if showBodyWhenFail {
			newApiErr.Err = buildErrWithBody("")
		} else {
			logger.LogError(ctx, fmt.Sprintf("bad response status code %d, body: %s", resp.StatusCode, responseBodyPreview))
			newApiErr.Err = fmt.Errorf("bad response status code %d", resp.StatusCode)
		}
		return
	}

	if common.GetJsonType(errResponse.Error) == "object" {
		// General format error (OpenAI, Anthropic, Gemini, etc.)
		oaiError := errResponse.TryToOpenAIError()
		if oaiError != nil {
			newApiErr = types.WithOpenAIError(*oaiError, resp.StatusCode)
			if showBodyWhenFail {
				newApiErr.Err = buildErrWithBody(newApiErr.Error())
			}
			return
		}
	}
	message := errResponse.ToMessage()
	if message == "" {
		// The body parsed as JSON but carried no usable error message; log the
		// raw body so the upstream failure remains diagnosable.
		logger.LogError(ctx, fmt.Sprintf("bad response status code %d with empty error message, body: %s", resp.StatusCode, responseBodyPreview))
	}
	newApiErr = types.NewOpenAIError(errors.New(message), types.ErrorCodeBadResponseStatusCode, resp.StatusCode)
	if showBodyWhenFail {
		newApiErr.Err = buildErrWithBody(newApiErr.Error())
	}
	return
}

func ResetStatusCode(newApiErr *types.NewAPIError, statusCodeMappingStr string) {
	if newApiErr == nil {
		return
	}
	newApiErr.StatusCode = mappedStatusCode(newApiErr.StatusCode, newApiErr.Error(), statusCodeMappingStr)
}

func mappedStatusCode(statusCode int, errorMessage, statusCodeMappingStr string) int {
	if statusCodeMappingStr == "" || statusCodeMappingStr == "{}" {
		return statusCode
	}
	statusCodeMapping := make(map[string]any)
	err := common.Unmarshal([]byte(statusCodeMappingStr), &statusCodeMapping)
	if err != nil {
		return statusCode
	}
	if statusCode == http.StatusOK {
		return statusCode
	}
	codeStr := strconv.Itoa(statusCode)
	if value, ok := statusCodeMapping[codeStr]; ok {
		intCode, ok := parseStatusCodeMappingValueWithError(value, errorMessage)
		if !ok {
			return statusCode
		}
		return intCode
	}
	return statusCode
}

func parseStatusCodeMappingValueWithError(value any, errorMessage string) (int, bool) {
	if intCode, ok := parseStatusCodeMappingValue(value); ok {
		return intCode, true
	}
	rule, ok := value.(map[string]any)
	if !ok {
		return 0, false
	}
	intCode, ok := parseStatusCodeConditionalTarget(rule)
	if !ok {
		return 0, false
	}
	keywords := parseStatusCodeConditionalKeywords(rule)
	if len(keywords) == 0 {
		return intCode, true
	}
	normalizedMessage := strings.ToLower(errorMessage)
	for _, keyword := range keywords {
		if strings.Contains(normalizedMessage, strings.ToLower(keyword)) {
			return intCode, true
		}
	}
	return 0, false
}

func parseStatusCodeConditionalTarget(rule map[string]any) (int, bool) {
	for _, key := range []string{"code", "to", "mapped_code", "status_code"} {
		value, ok := rule[key]
		if !ok {
			continue
		}
		return parseStatusCodeMappingValue(value)
	}
	return 0, false
}

func parseStatusCodeConditionalKeywords(rule map[string]any) []string {
	value, ok := rule["keywords"]
	if !ok {
		value = rule["keyword"]
	}
	switch typed := value.(type) {
	case string:
		return splitStatusCodeMappingKeywords(typed)
	case []any:
		keywords := make([]string, 0, len(typed))
		for _, item := range typed {
			if keyword, ok := item.(string); ok {
				keywords = append(keywords, splitStatusCodeMappingKeywords(keyword)...)
			}
		}
		return keywords
	case []string:
		keywords := make([]string, 0, len(typed))
		for _, item := range typed {
			keywords = append(keywords, splitStatusCodeMappingKeywords(item)...)
		}
		return keywords
	default:
		return nil
	}
}

func splitStatusCodeMappingKeywords(value string) []string {
	parts := strings.FieldsFunc(value, func(r rune) bool {
		return r == '\n' || r == '\r'
	})
	keywords := make([]string, 0, len(parts))
	for _, part := range parts {
		keyword := strings.TrimSpace(part)
		if keyword != "" {
			keywords = append(keywords, keyword)
		}
	}
	return keywords
}

func parseStatusCodeMappingValue(value any) (int, bool) {
	switch v := value.(type) {
	case string:
		statusCodeText := strings.TrimSpace(v)
		if statusCodeText == "" {
			return 0, false
		}
		statusCode, err := strconv.Atoi(statusCodeText)
		if err != nil {
			return 0, false
		}
		return statusCode, true
	case float64:
		if v != math.Trunc(v) {
			return 0, false
		}
		return int(v), true
	case int:
		return v, true
	case json.Number:
		statusCode, err := strconv.Atoi(v.String())
		if err != nil {
			return 0, false
		}
		return statusCode, true
	default:
		return 0, false
	}
}

func TaskErrorWrapperLocal(err error, code string, statusCode int) *taskdto.TaskError {
	openaiErr := TaskErrorWrapper(err, code, statusCode)
	openaiErr.LocalError = true
	return openaiErr
}

func TaskErrorWrapper(err error, code string, statusCode int) *taskdto.TaskError {
	text := err.Error()
	lowerText := strings.ToLower(text)
	if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
		common.SysLog(fmt.Sprintf("error: %s", text))
		//text = "请求上游地址失败"
		text = common.MaskSensitiveInfo(text)
	}
	//避免暴露内部错误
	taskError := &taskdto.TaskError{
		Code:       code,
		Message:    text,
		StatusCode: statusCode,
		Error:      err,
	}

	return taskError
}

// TaskErrorFromAPIError 将 PreConsumeBilling 返回的 NewAPIError 转换为 TaskError。
func TaskErrorFromAPIError(apiErr *types.NewAPIError) *taskdto.TaskError {
	if apiErr == nil {
		return nil
	}
	return &taskdto.TaskError{
		Code:       string(apiErr.GetErrorCode()),
		Message:    apiErr.Err.Error(),
		StatusCode: apiErr.StatusCode,
		Error:      apiErr.Err,
	}
}

// parseGeneralErrorResponse accepts the regular JSON error shape and the SSE
// error shape used by some upstreams for non-2xx responses. SSE parsing is
// deliberately content-based because upstreams do not always set the header
// to text/event-stream.
func parseGeneralErrorResponse(body []byte) (dto.GeneralErrorResponse, bool) {
	var response dto.GeneralErrorResponse
	if common.Unmarshal(body, &response) == nil {
		return response, true
	}

	for _, rawLine := range strings.Split(string(body), "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}

		var candidate dto.GeneralErrorResponse
		if common.Unmarshal([]byte(data), &candidate) != nil {
			continue
		}
		if candidate.TryToOpenAIError() != nil || candidate.ToMessage() != "" {
			return candidate, true
		}
	}

	return dto.GeneralErrorResponse{}, false
}
