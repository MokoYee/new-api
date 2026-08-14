package controller

import (
	"net/http"
	"net/url"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// RetiredTurboVideoMaterialEndpoint 保留一个发布周期的路由壳，明确告知旧客户端迁移。
// 此处理器不读取请求体、不访问数据库业务记录，也不会调用任何上游渠道。
func RetiredTurboVideoMaterialEndpoint(c *gin.Context) {
	c.JSON(http.StatusGone, gin.H{
		"error": gin.H{
			"type":    "deprecated_endpoint",
			"message": "This endpoint has been retired. Use the unified video material API.",
		},
	})
}

func ProxyVideoMaterialAuthMe(c *gin.Context) {
	proxyVideoMaterial(c, "/api/v1/auth/me")
}

func ProxyVideoMaterialCredentials(c *gin.Context) {
	proxyVideoMaterial(c, "/api/v1/credentials")
}

func ProxyVideoMaterialAvatarSessions(c *gin.Context) {
	proxyVideoMaterial(c, "/api/v1/avatars/sessions")
}

func ProxyVideoMaterialAvatarSessionResult(c *gin.Context) {
	proxyVideoMaterial(c, "/api/v1/avatars/sessions/"+url.PathEscape(c.Param("byted_token"))+"/result")
}

func ProxyVideoMaterialAvatarSessionStatus(c *gin.Context) {
	proxyVideoMaterial(c, "/api/v1/avatars/sessions/"+url.PathEscape(c.Param("byted_token"))+"/status")
}

func ProxyVideoMaterialVolcArk(c *gin.Context) {
	if !common.GetContextKeyBool(c, constant.ContextKeyUnifiedVideoMaterial) {
		videoMaterialProxyError(c, http.StatusUnauthorized, "Ark material authentication is required")
		return
	}
	UnifiedVideoMaterialVolcArk(c)
}

func proxyVideoMaterial(c *gin.Context, upstreamPath string) {
	resp, proxyErr := service.ProxyVideoMaterial(c, upstreamPath)
	if proxyErr != nil {
		videoMaterialProxyError(c, proxyErr.StatusCode, proxyErr.Message)
		return
	}
	c.Data(videoMaterialPublicStatus(resp.StatusCode), resp.ContentType, resp.Body)
}

// videoMaterialPublicStatus 保持辅助代理链路的历史客户端契约：所有成功响应统一为 200，
// 上游原始状态仍由服务层日志记录；错误状态码不做转换。
func videoMaterialPublicStatus(status int) int {
	if status >= http.StatusOK && status < http.StatusMultipleChoices {
		return http.StatusOK
	}
	return status
}

func videoMaterialProxyError(c *gin.Context, status int, message string) {
	if status == 0 {
		status = http.StatusInternalServerError
	}
	c.JSON(status, gin.H{
		"error": gin.H{
			"message": message,
			"type":    "video_material_proxy_error",
		},
	})
}
