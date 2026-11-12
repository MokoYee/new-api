package middleware

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// VideoMaterialAccess 在素材鉴权后检查用户限制，覆盖该用户所有令牌与 AK/SK。
// 每次读取数据库中的限制，避免旧鉴权缓存让已禁用的用户继续访问素材库。
func VideoMaterialAccess() gin.HandlerFunc {
	return func(c *gin.Context) {
		disabled, err := model.GetUserVideoMaterialDisabled(c.GetInt("id"))
		if err == nil && !disabled {
			c.Next()
			return
		}
		status, code, errorType, message := http.StatusForbidden, "AccessDenied", "permission_error", "Material library access is disabled for this user."
		if err != nil {
			logger.LogError(c, "failed to read material library access: "+err.Error())
			status, code, errorType, message = http.StatusServiceUnavailable, "InternalError", "api_error", "Material library access could not be checked. Please try again later."
		}
		if strings.HasPrefix(c.Request.URL.Path, "/api/v3") {
			abortArkMaterialAuth(c, newArkMaterialAuthError(status, code, message))
			return
		}
		c.AbortWithStatusJSON(status, gin.H{
			"error": gin.H{"code": code, "type": errorType, "message": message},
		})
	}
}
