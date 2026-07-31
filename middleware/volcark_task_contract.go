package middleware

import (
	"bytes"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type volcArkTaskResponseWriter struct {
	gin.ResponseWriter
	body   bytes.Buffer
	status int
}

func (writer *volcArkTaskResponseWriter) WriteHeader(statusCode int) {
	if writer.status == 0 {
		writer.status = statusCode
	}
}

func (writer *volcArkTaskResponseWriter) Write(data []byte) (int, error) {
	if writer.status == 0 {
		writer.status = http.StatusOK
	}
	return writer.body.Write(data)
}

func (writer *volcArkTaskResponseWriter) WriteString(data string) (int, error) {
	return writer.Write([]byte(data))
}

func (writer *volcArkTaskResponseWriter) Status() int {
	if writer.status == 0 {
		return http.StatusOK
	}
	return writer.status
}

func (writer *volcArkTaskResponseWriter) Size() int {
	return writer.body.Len()
}

func (writer *volcArkTaskResponseWriter) Written() bool {
	return writer.status != 0 || writer.body.Len() > 0
}

func (writer *volcArkTaskResponseWriter) WriteHeaderNow() {
	if writer.status == 0 {
		writer.status = http.StatusOK
	}
}

func (writer *volcArkTaskResponseWriter) Flush() {
	writer.WriteHeaderNow()
}

// VolcArkTaskContract 保证路由上任意中间件和控制器错误都遵循火山方舟错误信封。
func VolcArkTaskContract() gin.HandlerFunc {
	return func(c *gin.Context) {
		originalWriter := c.Writer
		capture := &volcArkTaskResponseWriter{ResponseWriter: originalWriter}
		c.Writer = capture
		c.Next()
		c.Writer = originalWriter

		statusCode := capture.Status()
		body := capture.body.Bytes()
		if statusCode >= http.StatusBadRequest && !isStrictVolcArkTaskError(body) {
			body = normalizeVolcArkTaskMiddlewareError(statusCode, body)
		}
		originalWriter.Header().Del("Content-Length")
		originalWriter.Header().Set("Content-Type", "application/json; charset=utf-8")
		originalWriter.WriteHeader(statusCode)
		_, _ = originalWriter.Write(body)
	}
}

func isStrictVolcArkTaskError(body []byte) bool {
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
		strings.TrimSpace(errorValue.Get("type").String()) == "" {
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
	response := dto.VolcArkTaskErrorResponse{Error: dto.VolcArkTaskError{
		Code:    "InternalServiceError",
		Message: "The service encountered an internal error.",
		Type:    dto.VolcArkTaskErrorType(statusCode),
	}}
	if statusCode < http.StatusInternalServerError {
		parsed := gjson.ParseBytes(body)
		response.Error.Code = firstVolcArkTaskMiddlewareField(parsed,
			"error.code", "code", "error_code", "errorCode")
		response.Error.Message = firstVolcArkTaskMiddlewareField(parsed,
			"error.message", "message", "msg", "error_msg", "errorMessage")
		if response.Error.Message == "" {
			if errorValue := parsed.Get("error"); errorValue.Type == gjson.String {
				response.Error.Message = strings.TrimSpace(errorValue.String())
			}
		}
		response.Error.Param = firstVolcArkTaskMiddlewareField(parsed, "error.param", "param", "data.param")
		if response.Error.Code == "" {
			response.Error.Code = "InvalidRequest"
		}
		if response.Error.Message == "" {
			response.Error.Message = http.StatusText(statusCode)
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
