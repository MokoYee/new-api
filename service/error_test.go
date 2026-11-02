package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalErrorTypeIsNotExposedToClients(t *testing.T) {
	localErrors := []struct {
		name  string
		value *types.NewAPIError
	}{
		{name: "default status", value: types.NewError(errors.New("quota exhausted"), types.ErrorCodeInsufficientUserQuota)},
		{name: "explicit status", value: types.NewErrorWithStatusCode(errors.New("quota exhausted"), types.ErrorCodeInsufficientUserQuota, http.StatusForbidden)},
	}
	for _, tc := range localErrors {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, types.ErrorTypeNewAPIError, tc.value.GetErrorType())

			openAIBody, err := common.Marshal(tc.value.ToOpenAIError())
			require.NoError(t, err)
			require.JSONEq(t, `{"message":"quota exhausted","param":"","code":"insufficient_user_quota"}`, string(openAIBody))

			claudeBody, err := common.Marshal(tc.value.ToClaudeError())
			require.NoError(t, err)
			require.JSONEq(t, `{"type":"api_error","message":"quota exhausted"}`, string(claudeBody))
		})
	}

	upstreamError := types.WithOpenAIError(types.OpenAIError{
		Message: "upstream unavailable",
		Type:    "server_error",
		Code:    "upstream_failure",
	}, http.StatusBadGateway)
	upstreamBody, err := common.Marshal(upstreamError.ToOpenAIError())
	require.NoError(t, err)
	require.JSONEq(t, `{"message":"upstream unavailable","type":"server_error","param":"","code":"upstream_failure"}`, string(upstreamBody))
}

func TestResetStatusCode(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name             string
		statusCode       int
		statusCodeConfig string
		errorMessage     string
		expectedCode     int
	}{
		{
			name:             "skip invalid string value",
			statusCode:       429,
			statusCodeConfig: `{"429":"bad-code"}`,
			expectedCode:     429,
		},
		{
			name:             "ignore scalar mapping without rule object",
			statusCode:       429,
			statusCodeConfig: `{"429":503}`,
			expectedCode:     429,
		},
		{
			name:             "skip status code 200",
			statusCode:       200,
			statusCodeConfig: `{"200":503}`,
			expectedCode:     200,
		},
		{
			name:             "conditional mapping matches keyword",
			statusCode:       502,
			statusCodeConfig: `{"502":{"code":400,"keywords":["context window"]}}`,
			expectedCode:     400,
		},
		{
			name:             "conditional mapping skips unmatched keyword",
			statusCode:       502,
			statusCodeConfig: `{"502":{"code":400,"keywords":["context window"]}}`,
			errorMessage:     "temporary upstream gateway error",
			expectedCode:     502,
		},
		{
			name:             "conditional mapping matches keyword case insensitive",
			statusCode:       502,
			statusCodeConfig: `{"502":{"code":"400","keywords":["CONTEXT WINDOW"]}}`,
			expectedCode:     400,
		},
		{
			name:             "conditional mapping matches newline keyword string",
			statusCode:       502,
			statusCodeConfig: "{\"502\":{\"code\":\"400\",\"keyword\":\"quota exceeded\\ncontext window\"}}",
			expectedCode:     400,
		},
		{
			name:             "conditional mapping replaces error message",
			statusCode:       429,
			statusCodeConfig: `{"429":{"code":429,"keywords":["token-plan"],"passthrough_body":false,"custom_message":"Token plan quota exhausted."}}`,
			errorMessage:     "Your token-plan 1-week quota has been exhausted.",
			expectedCode:     429,
		},
		{
			name:             "conditional custom message does not match keyword",
			statusCode:       429,
			statusCodeConfig: `{"429":{"code":429,"keywords":["token-plan"],"passthrough_body":false,"custom_message":"Token plan quota exhausted."}}`,
			errorMessage:     "upstream rate limit exceeded",
			expectedCode:     429,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			errorMessage := tc.errorMessage
			if errorMessage == "" {
				errorMessage = "Your input exceeds the context window of this model. Please adjust your input and try again."
			}
			newAPIError := &types.NewAPIError{
				StatusCode: tc.statusCode,
				Err:        fmt.Errorf("%s", errorMessage),
			}
			ResetStatusCode(newAPIError, tc.statusCodeConfig)
			require.Equal(t, tc.expectedCode, newAPIError.StatusCode)
			if tc.name == "conditional mapping replaces error message" {
				require.Equal(t, "Token plan quota exhausted.", newAPIError.Error())
			}
		})
	}
}

func TestResetStatusCodeClientErrorMessage(t *testing.T) {
	t.Parallel()

	const originalMessage = "Your token-plan quota has been exhausted."
	const customMessage = "渠道额度已用尽，请稍后重试。"
	testCases := []struct {
		name            string
		mapping         string
		expectedCode    int
		expectedMessage string
	}{
		{
			name:            "匹配后替换客户端消息并映射状态码",
			mapping:         `{"429":{"code":400,"keywords":["token-plan"],"passthrough_body":false,"custom_message":"渠道额度已用尽，请稍后重试。"}}`,
			expectedCode:    http.StatusBadRequest,
			expectedMessage: customMessage,
		},
		{
			name:            "关键词不匹配时保留原始错误",
			mapping:         `{"429":{"code":400,"keywords":["context window"],"passthrough_body":false,"custom_message":"渠道额度已用尽，请稍后重试。"}}`,
			expectedCode:    http.StatusTooManyRequests,
			expectedMessage: originalMessage,
		},
		{
			name:            "开启透传时只映射状态码",
			mapping:         `{"429":{"code":400,"keywords":["token-plan"],"passthrough_body":true}}`,
			expectedCode:    http.StatusBadRequest,
			expectedMessage: originalMessage,
		},
	}
	for _, protocol := range []string{"OpenAI", "Claude"} {
		for _, tc := range testCases {
			t.Run(protocol+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				apiErr := types.WithOpenAIError(types.OpenAIError{
					Message: originalMessage,
					Type:    "invalid_request_error",
					Code:    "quota_exceeded",
					Param:   "model",
				}, http.StatusTooManyRequests, types.ErrOptionWithSkipRetry())
				if protocol == "Claude" {
					apiErr = types.WithClaudeError(types.ClaudeError{
						Message: originalMessage,
						Type:    "rate_limit_error",
					}, http.StatusTooManyRequests, types.ErrOptionWithSkipRetry())
				}
				expectedOpenAI := apiErr.ToOpenAIError()
				expectedOpenAI.Message = tc.expectedMessage
				expectedClaude := apiErr.ToClaudeError()
				expectedClaude.Message = tc.expectedMessage

				ResetStatusCode(apiErr, tc.mapping)

				// WARNING：必须检查最终协议输出，仅检查内部错误会漏掉上游原文继续暴露的回归。
				assert.Equal(t, tc.expectedCode, apiErr.StatusCode)
				assert.Equal(t, tc.expectedMessage, apiErr.Error())
				assert.Equal(t, expectedOpenAI, apiErr.ToOpenAIError())
				assert.Equal(t, expectedClaude, apiErr.ToClaudeError())
				assert.True(t, types.IsSkipRetryError(apiErr))
			})
		}
	}
}

func TestValidateStatusCodeMappingMessageOptions(t *testing.T) {
	t.Parallel()

	require.NoError(t, ValidateStatusCodeMapping(`{"429":{"code":429,"passthrough_body":true}}`))
	require.NoError(t, ValidateStatusCodeMapping(`{"429":{"code":429,"passthrough_body":false,"custom_message":"quota exhausted"}}`))
	require.Error(t, ValidateStatusCodeMapping(`{"429":503}`))
	require.Error(t, ValidateStatusCodeMapping(`{"429":"503"}`))
	require.Error(t, ValidateStatusCodeMapping(`{"429":{"code":429,"passthrough_body":false}}`))
	require.Error(t, ValidateStatusCodeMapping(`{"429":{"code":429,"custom_message":"quota exhausted"}}`))
	require.Error(t, ValidateStatusCodeMapping(`{"429":{"code":429,"passthrough_body":"true"}}`))
}

func TestRelayErrorHandlerTruncatesInvalidJSONBodyInLog(t *testing.T) {
	withDebugEnabled(t, false)

	body := strings.Repeat("b", common.LocalLogContentLimit+256)
	var logBuffer bytes.Buffer

	common.LogWriterMu.Lock()
	oldWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logBuffer
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = oldWriter
		common.LogWriterMu.Unlock()
	})

	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, "bad response status code 500", newAPIError.Error())
	require.Contains(t, logBuffer.String(), "[truncated")
	require.Contains(t, logBuffer.String(), fmt.Sprintf("original_length=%d", len(body)))
	require.NotContains(t, logBuffer.String(), strings.Repeat("b", common.LocalLogContentLimit+1))
}

func TestRelayErrorHandlerKeepsStructuredErrorMessage(t *testing.T) {
	message := strings.Repeat("c", common.LocalLogContentLimit+256)
	body := `{"message":"` + message + `"}`
	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, message, newAPIError.Error())
}

func TestRelayErrorHandlerKeepsOpenAIErrorMessage(t *testing.T) {
	message := strings.Repeat("d", common.LocalLogContentLimit+256)
	body := `{"error":{"message":"` + message + `","type":"server_error","code":"server_error"}}`
	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, message, newAPIError.Error())
}

func TestRelayErrorHandlerKeepsInvalidJSONBodyInDebugLog(t *testing.T) {
	withDebugEnabled(t, true)

	body := strings.Repeat("e", common.LocalLogContentLimit+256)
	var logBuffer bytes.Buffer

	common.LogWriterMu.Lock()
	oldWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logBuffer
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = oldWriter
		common.LogWriterMu.Unlock()
	})

	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.NotContains(t, logBuffer.String(), "[truncated")
	require.Contains(t, logBuffer.String(), body)
}

func withDebugEnabled(t *testing.T, enabled bool) {
	t.Helper()

	oldDebug := common.DebugEnabled
	common.DebugEnabled = enabled
	t.Cleanup(func() {
		common.DebugEnabled = oldDebug
	})
}

func TestRelayErrorHandlerParsesSSEErrorBody(t *testing.T) {
	body := "event: error\ndata: {\"error\":{\"code\":\"data_inspection_failed\",\"message\":\"Input text data may contain inappropriate content.\",\"type\":\"data_inspection_failed\"}}\n\ndata: [DONE]\n\n"
	resp := &http.Response{
		StatusCode: http.StatusBadRequest,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, "Input text data may contain inappropriate content.", newAPIError.Error())
	require.Equal(t, types.ErrorCode("data_inspection_failed"), newAPIError.GetErrorCode())
	require.Equal(t, http.StatusBadRequest, newAPIError.StatusCode)
	openAIError, ok := newAPIError.RelayError.(types.OpenAIError)
	require.True(t, ok)
	require.Equal(t, "data_inspection_failed", openAIError.Type)
	require.Equal(t, "data_inspection_failed", openAIError.Code)
}

func TestRelayErrorHandlerParsesFirstSSEErrorEvent(t *testing.T) {
	body := "data: {\"id\":\"chatcmpl-1\",\"choices\":[]}\n\n" +
		"event: error\ndata: {\"error\":{\"message\":\"upstream rejected the request\",\"type\":\"invalid_request_error\",\"code\":\"invalid_request_error\"}}\n\n"
	resp := &http.Response{
		StatusCode: http.StatusBadRequest,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, "upstream rejected the request", newAPIError.Error())
	require.Equal(t, types.ErrorCode("invalid_request_error"), newAPIError.GetErrorCode())
}

func TestRelayErrorHandlerFallsBackForMalformedSSEBody(t *testing.T) {
	body := "event: error\ndata: {not-json}\n\ndata: [DONE]\n\n"
	resp := &http.Response{
		StatusCode: http.StatusBadRequest,
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	newAPIError := RelayErrorHandler(context.Background(), resp, false)

	require.NotNil(t, newAPIError)
	require.Equal(t, "bad response status code 400", newAPIError.Error())
}
