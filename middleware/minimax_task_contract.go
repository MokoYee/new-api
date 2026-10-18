package middleware

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// MiniMaxTaskContract 覆盖鉴权、限流及控制器错误，保留上游官方信封与请求 ID。
func MiniMaxTaskContract() gin.HandlerFunc {
	return func(c *gin.Context) {
		originalWriter := c.Writer
		capture := &taskContractResponseWriter{ResponseWriter: originalWriter}
		c.Writer = capture
		// 异常退出时恢复真实响应器，交给全局异常处理器兜底。
		defer func() { c.Writer = originalWriter }()
		c.Next()
		c.Writer = originalWriter

		statusCode := capture.Status()
		body := capture.body.Bytes()
		var normalized *dto.MiniMaxTaskErrorResponse
		if statusCode >= http.StatusBadRequest {
			response, official := dto.ParseMiniMaxTaskError(statusCode, body)
			if !official {
				parsed := gjson.ParseBytes(body)
				if parsed.Get("code").String() == string(types.ErrorCodeInsufficientUserQuota) ||
					parsed.Get("error.code").String() == string(types.ErrorCodeInsufficientUserQuota) {
					statusCode = http.StatusPaymentRequired
				}
				message := ""
				for _, path := range []string{"error.message", "message", "msg"} {
					if field := parsed.Get(path); field.Type == gjson.String && strings.TrimSpace(field.String()) != "" {
						message = field.String()
						break
					}
				}
				response = dto.NewMiniMaxTaskErrorResponse(statusCode, message, c.GetString(common.RequestIdKey))
				normalized = &response
			}
			// 此边界日志也覆盖尚未选中渠道的拒绝请求；使用日志仍遵循错误日志开关。
			logger.LogWarn(c, "minimax_task_error method=%q path=%q status_code=%d error_type=%q http_code=%q upstream_request_id=%q channel_id=%d",
				c.Request.Method, c.Request.URL.Path, statusCode, response.Error.Type, response.Error.HTTPCode,
				c.GetString(common.UpstreamRequestIdKey), c.GetInt("channel_id"))
		}
		originalWriter.Header().Del("Content-Length")
		if statusCode == http.StatusNoContent {
			originalWriter.Header().Del("Content-Type")
			originalWriter.WriteHeader(statusCode)
			return
		}
		if normalized != nil {
			originalWriter.Header().Set("Content-Type", "application/json; charset=utf-8")
			c.JSON(statusCode, normalized)
			return
		}
		c.Data(statusCode, "application/json; charset=utf-8", body)
	}
}
