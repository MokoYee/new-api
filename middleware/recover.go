package middleware

import (
	"fmt"
	"net/http"
	"runtime/debug"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service/tokenaudit"
	"github.com/gin-gonic/gin"
)

// RelayPanicRecover 为全局异常保留内部诊断，客户端只收到通用错误和请求 ID。
func RelayPanicRecover() gin.HandlerFunc {
	// 关闭 Gin 的请求转储，避免异常日志额外记录请求头；保留其断连检测。
	recovery := gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, err any) {
		logger.LogError(c, fmt.Sprintf("panic detected: %v\n%s", err, debug.Stack()))
		if c.Writer.Written() {
			if call := tokenaudit.CurrentCall(c); call != nil {
				call.MarkResponseIncomplete()
			}
		}
		c.Abort()
		// 状态码或流内容已经发送时不能重写，也不能追加第二段 JSON。
		if c.Writer.Written() || (c.Request != nil && c.Request.Context().Err() != nil) {
			return
		}
		c.Header("Content-Length", "")
		c.Header("Content-Type", "application/json; charset=utf-8")
		requestID := c.GetString(common.RequestIdKey)
		message := common.MessageWithRequestId("The service encountered an internal error.", requestID)
		path := ""
		if c.Request != nil && c.Request.URL != nil {
			path = c.Request.URL.Path
		}
		if relayconstant.IsVolcArkVideoTaskCollectionPath(path) || relayconstant.IsVolcArkVideoTaskDetailPath(path) {
			apiError := dto.NewVolcArkTaskFallbackError(http.StatusInternalServerError)
			apiError.Message = message
			c.JSON(http.StatusInternalServerError, dto.VolcArkTaskErrorResponse{Error: apiError})
			return
		}
		if strings.TrimSuffix(path, "/") == "/v1/messages" {
			c.JSON(http.StatusInternalServerError, gin.H{
				"type": "error", "error": gin.H{"type": "api_error", "message": message},
			})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": gin.H{"message": message, "type": "new_api_panic"},
		})
	})
	return func(c *gin.Context) {
		recovery(c)
		if call := tokenaudit.CurrentCall(c); call != nil {
			call.Finish()
		}
	}
}

// PanicRecover is the server-wide panic recovery. Gin logs the panic stack
// through common.ErrorLogWriter so it reaches the current log file.
func PanicRecover() gin.HandlerFunc {
	return gin.CustomRecoveryWithWriter(common.ErrorLogWriter, func(c *gin.Context, err any) {
		common.SysLog(common.LogText("panic detected: %v", err))
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": gin.H{
				"message": fmt.Sprintf("Panic detected, error: %v. Please submit a issue here: https://github.com/Calcium-Ion/new-api", err),
				"type":    "new_api_panic",
			},
		})
	})
}
