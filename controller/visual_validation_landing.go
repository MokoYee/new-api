package controller

import (
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// VisualValidationLanding 返回本地真人认证落地页。
// access_token 仅用于查询服务端映射，真实上游 H5Link 不出现在 URL 中。
func VisualValidationLanding(c *gin.Context) {
	html, _, err := service.RenderVisualValidationLanding(c.Query("access_token"))
	if err != nil {
		c.String(http.StatusNotFound, "visual validation landing page is unavailable")
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.Header("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'")
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(html))
}

func ListVisualValidationWhitelistUsers(c *gin.Context) {
	users, err := model.ListVisualValidationWhitelistUserViews()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, users)
}

func AddVisualValidationWhitelistUser(c *gin.Context) {
	var req struct {
		UserID int `json:"user_id"`
	}
	if err := common.DecodeJson(c.Request.Body, &req); err != nil || req.UserID <= 0 {
		common.ApiErrorMsg(c, "invalid user_id")
		return
	}
	if err := model.AddVisualValidationWhitelistUser(req.UserID); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

func RemoveVisualValidationWhitelistUser(c *gin.Context) {
	userID, err := strconv.Atoi(c.Param("user_id"))
	if err != nil || userID <= 0 {
		common.ApiErrorMsg(c, "invalid user_id")
		return
	}
	if err := model.RemoveVisualValidationWhitelistUser(userID); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}
