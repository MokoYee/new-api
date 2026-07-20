package middleware

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
)

// VideoMaterialAuthDispatch 对共享的 /api/v3 根路径执行不可回退的鉴权分流。
// Bearer 认证失败后直接终止；只有明确的 HMAC-SHA256 才能进入存量签名代理。
func VideoMaterialAuthDispatch() gin.HandlerFunc {
	return func(c *gin.Context) {
		values := c.Request.Header.Values("Authorization")
		if len(values) != 1 {
			abortInvalidVideoMaterialAuthorization(c)
			return
		}
		authorization := strings.TrimSpace(values[0])
		fields := strings.Fields(authorization)
		if len(fields) < 2 {
			abortInvalidVideoMaterialAuthorization(c)
			return
		}
		switch {
		case strings.EqualFold(fields[0], "Bearer"):
			if len(fields) != 2 || strings.ContainsAny(fields[1], ",\r\n") {
				abortInvalidVideoMaterialAuthorization(c)
				return
			}
			common.SetContextKey(c, constant.ContextKeyUnifiedVideoMaterial, true)
			TokenAuth()(c)
		case strings.EqualFold(fields[0], "HMAC-SHA256"):
			common.SetContextKey(c, constant.ContextKeyUnifiedVideoMaterial, false)
			c.Next()
		default:
			abortInvalidVideoMaterialAuthorization(c)
		}
	}
}

func abortInvalidVideoMaterialAuthorization(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
		"error": gin.H{
			"message": "invalid authorization scheme",
			"type":    "authentication_error",
		},
	})
}
