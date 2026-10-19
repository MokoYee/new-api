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

// MiniMaxTaskContract 转换业务响应并保留上游官方信封；网关中间件应先于此边界执行。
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
				// 预扣与结算检查位于业务控制器内，仍须优先保留本站余额、令牌额度和定价错误。
				switch code := parsed.Get("code").String(); types.ErrorCode(code) {
				case types.ErrorCodeInsufficientUserQuota, types.ErrorCodePreConsumeTokenQuotaFailed, types.ErrorCodeModelPriceError:
					logger.LogWarn(c, "minimax_gateway_error method=%q path=%q status_code=%d error_code=%q channel_id=%d",
						c.Request.Method, c.Request.URL.Path, statusCode, code, c.GetInt("channel_id"))
					originalWriter.Header().Del("Content-Length")
					c.Data(statusCode, "application/json; charset=utf-8", body)
					return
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
			// 业务错误保留独立请求关联，客户端最终响应继续由外层视频日志记录。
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
