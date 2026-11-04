package middleware

import (
	"bytes"
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type taskContractResponseWriter struct {
	gin.ResponseWriter
	body   bytes.Buffer
	status int
}

func (writer *taskContractResponseWriter) WriteHeader(statusCode int) {
	if writer.status == 0 {
		writer.status = statusCode
	}
}

func (writer *taskContractResponseWriter) Write(data []byte) (int, error) {
	if writer.status == 0 {
		writer.status = http.StatusOK
	}
	return writer.body.Write(data)
}

func (writer *taskContractResponseWriter) WriteString(data string) (int, error) {
	return writer.Write([]byte(data))
}

func (writer *taskContractResponseWriter) Status() int {
	if writer.status == 0 {
		return http.StatusOK
	}
	return writer.status
}

func (writer *taskContractResponseWriter) Size() int {
	return writer.body.Len()
}

func (writer *taskContractResponseWriter) Written() bool {
	return writer.status != 0 || writer.body.Len() > 0
}

func (writer *taskContractResponseWriter) WriteHeaderNow() {
	if writer.status == 0 {
		writer.status = http.StatusOK
	}
}

func (writer *taskContractResponseWriter) Flush() {
	writer.WriteHeaderNow()
}

const taskGatewayErrorContextKey = "task_gateway_error"

// RespondTaskGatewayError 让业务控制器内的本站定价、额度检查与文本接口使用同一平台错误协议。
func RespondTaskGatewayError(c *gin.Context, taskErr *dto.TaskError) {
	c.Set(taskGatewayErrorContextKey, true)
	message := common.MessageWithRequestId(taskErr.Message, c.GetString(common.RequestIdKey))
	apiErr := types.NewErrorWithStatusCode(errors.New(message), types.ErrorCode(taskErr.Code), taskErr.StatusCode)
	c.JSON(taskErr.StatusCode, gin.H{"error": apiErr.ToOpenAIError()})
}

// VolcArkTaskContract 转换业务错误；系统前置中间件须先执行，控制器内的平台检查显式绕过转换。
func VolcArkTaskContract() gin.HandlerFunc {
	return func(c *gin.Context) {
		originalWriter := c.Writer
		capture := &taskContractResponseWriter{ResponseWriter: originalWriter}
		c.Writer = capture
		// 异常退出时交还真实响应器，避免全局兜底写进未刷出的临时缓冲区。
		defer func() { c.Writer = originalWriter }()
		c.Next()
		c.Writer = originalWriter

		statusCode := capture.Status()
		body := capture.body.Bytes()
		if statusCode >= http.StatusBadRequest && !c.GetBool(taskGatewayErrorContextKey) && !isStrictVolcArkTaskError(statusCode, body) {
			body = normalizeVolcArkTaskMiddlewareError(statusCode, body)
		}
		originalWriter.Header().Del("Content-Length")
		if statusCode == http.StatusNoContent {
			originalWriter.Header().Del("Content-Type")
			originalWriter.WriteHeader(statusCode)
			return
		}
		originalWriter.Header().Set("Content-Type", "application/json; charset=utf-8")
		originalWriter.WriteHeader(statusCode)
		_, _ = originalWriter.Write(body)
	}
}

func isStrictVolcArkTaskError(statusCode int, body []byte) bool {
	root := gjson.ParseBytes(body)
	if !root.IsObject() || len(root.Map()) != 1 {
		return false
	}
	errorValue := root.Get("error")
	if !errorValue.IsObject() {
		return false
	}
	fields := errorValue.Map()
	if len(fields) < 3 || len(fields) > 4 {
		return false
	}
	if strings.TrimSpace(errorValue.Get("code").String()) == "" ||
		strings.TrimSpace(errorValue.Get("message").String()) == "" ||
		strings.TrimSpace(errorValue.Get("type").String()) != dto.VolcArkTaskErrorType(statusCode) {
		return false
	}
	for field := range fields {
		if field != "code" && field != "message" && field != "param" && field != "type" {
			return false
		}
	}
	return true
}

func normalizeVolcArkTaskMiddlewareError(statusCode int, body []byte) []byte {
	response := dto.VolcArkTaskErrorResponse{Error: dto.NewVolcArkTaskFallbackError(statusCode)}
	if statusCode < http.StatusInternalServerError {
		parsed := gjson.ParseBytes(body)
		message := firstVolcArkTaskMiddlewareField(parsed,
			"error.message", "message", "msg", "error_msg", "errorMessage")
		if message == "" {
			if errorValue := parsed.Get("error"); errorValue.Type == gjson.String {
				message = strings.TrimSpace(errorValue.String())
			}
		}
		if message != "" {
			response.Error.Message = message
		}
		if param := firstVolcArkTaskMiddlewareField(parsed, "error.param", "param", "data.param"); param != "" {
			response.Error.Param = &param
		}
	}
	normalized, err := common.Marshal(response)
	if err != nil {
		return []byte(`{"error":{"code":"InternalServiceError","message":"The service encountered an internal error.","type":"InternalServerError"}}`)
	}
	return normalized
}

func firstVolcArkTaskMiddlewareField(value gjson.Result, paths ...string) string {
	for _, path := range paths {
		if field := strings.TrimSpace(value.Get(path).String()); field != "" {
			return field
		}
	}
	return ""
}
