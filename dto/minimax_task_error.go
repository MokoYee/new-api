package dto

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// MiniMaxTaskErrorResponse 保留 MiniMax H3 的同步错误信封；上游请求 ID 不替换为本站 ID。
type MiniMaxTaskErrorResponse struct {
	Type      string           `json:"type"`
	Error     MiniMaxTaskError `json:"error"`
	RequestID string           `json:"request_id,omitempty"`
}

type MiniMaxTaskError struct {
	Type     string `json:"type"`
	Message  string `json:"message"`
	HTTPCode string `json:"http_code"`
}

// ParseMiniMaxTaskError 验证官方错误字段类型与 HTTP 状态，调用方仍可透传原始正文中的扩展字段。
func ParseMiniMaxTaskError(statusCode int, body []byte) (MiniMaxTaskErrorResponse, bool) {
	var response MiniMaxTaskErrorResponse
	if common.Unmarshal(body, &response) != nil {
		return response, false
	}
	valid := response.Type == "error" && strings.TrimSpace(response.Error.Type) != "" &&
		strings.TrimSpace(response.Error.Message) != "" && response.Error.HTTPCode == strconv.Itoa(statusCode)
	return response, valid
}

// NewMiniMaxTaskErrorResponse 将网关错误映射为 MiniMax 错误类型，内部故障统一使用安全提示。
func NewMiniMaxTaskErrorResponse(statusCode int, message, requestID string) MiniMaxTaskErrorResponse {
	errorType := "bad_request_error"
	switch statusCode {
	case http.StatusUnauthorized:
		errorType = "authorized_error"
	case http.StatusPaymentRequired:
		errorType = "insufficient_balance_error"
	case http.StatusForbidden:
		errorType = "permission_error"
	case http.StatusNotFound:
		errorType = "not_found_error"
	case http.StatusUnprocessableEntity:
		errorType = "unprocessable_entity_error"
	case http.StatusTooManyRequests:
		errorType = "rate_limit_error"
	case http.StatusServiceUnavailable, 529:
		errorType = "overloaded_error"
	default:
		if statusCode >= http.StatusInternalServerError {
			errorType = "server_error"
		}
	}
	if statusCode >= http.StatusInternalServerError {
		message = "The service encountered an internal error."
	} else if strings.TrimSpace(message) == "" {
		message = http.StatusText(statusCode)
	}
	return MiniMaxTaskErrorResponse{
		Type: "error", RequestID: requestID,
		Error: MiniMaxTaskError{Type: errorType, Message: message, HTTPCode: strconv.Itoa(statusCode)},
	}
}
