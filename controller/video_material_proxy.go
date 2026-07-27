package controller

import (
	"net/http"
	"net/url"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func ProxyVideoMaterialGroups(c *gin.Context) {
	proxyVideoMaterial(c, "/api/v1/groups")
}

func ProxyVideoMaterialGroup(c *gin.Context) {
	proxyVideoMaterial(c, "/api/v1/groups/"+url.PathEscape(c.Param("id")))
}

func ProxyVideoMaterialAssets(c *gin.Context) {
	proxyVideoMaterial(c, "/api/v1/assets")
}

func ProxyVideoMaterialAsset(c *gin.Context) {
	proxyVideoMaterial(c, "/api/v1/assets/"+url.PathEscape(c.Param("id")))
}

func ProxyVideoMaterialAssetRecreate(c *gin.Context) {
	proxyVideoMaterial(c, "/api/v1/assets/"+url.PathEscape(c.Param("id"))+"/recreate")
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
	if common.GetContextKeyBool(c, constant.ContextKeyUnifiedVideoMaterial) {
		UnifiedVideoMaterialVolcArk(c)
		return
	}
	resp, proxyErr := service.ProxySignedVideoMaterial(c, c.Request.URL.Path)
	if proxyErr != nil {
		videoMaterialProxyError(c, proxyErr.StatusCode, proxyErr.Message)
		return
	}
	c.Data(videoMaterialPublicStatus(resp.StatusCode), resp.ContentType, resp.Body)
}

func proxyVideoMaterial(c *gin.Context, upstreamPath string) {
	resp, proxyErr := service.ProxyVideoMaterial(c, upstreamPath)
	if proxyErr != nil {
		videoMaterialProxyError(c, proxyErr.StatusCode, proxyErr.Message)
		return
	}
	c.Data(videoMaterialPublicStatus(resp.StatusCode), resp.ContentType, resp.Body)
}

// videoMaterialPublicStatus 保持素材链路的历史客户端契约：所有成功响应统一为 200，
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
