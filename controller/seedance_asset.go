package controller

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const maxSeedanceAssetImages = 10

func SeedanceAssetUploadSync(c *gin.Context) {
	handleSeedanceAssetUpload(c, "sync")
}

func SeedanceAssetUploadAsync(c *gin.Context) {
	handleSeedanceAssetUpload(c, "async")
}

func SeedanceAssetTask(c *gin.Context) {
	taskId := strings.TrimSpace(c.Param("task_id"))
	client, err := service.NewSeedanceAssetClientFromEnv()
	if err != nil {
		seedanceAssetError(c, http.StatusInternalServerError, err.Error())
		return
	}
	upstream, err := client.GetTask(c.Request.Context(), taskId)
	if err != nil {
		seedanceAssetError(c, http.StatusBadGateway, err.Error())
		return
	}
	writeSeedanceAssetResponse(c, "task", upstream)
}

func handleSeedanceAssetUpload(c *gin.Context, mode string) {
	var req dto.SeedanceAssetRequest
	if err := common.UnmarshalBodyReusable(c, &req); err != nil {
		seedanceAssetError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	req.AssetType = strings.TrimSpace(req.AssetType)
	if req.AssetType == "" {
		req.AssetType = "Image"
	}
	if len(req.Images) == 0 {
		seedanceAssetError(c, http.StatusBadRequest, "images is required")
		return
	}
	if len(req.Images) > maxSeedanceAssetImages {
		seedanceAssetError(c, http.StatusBadRequest, fmt.Sprintf("images cannot exceed %d", maxSeedanceAssetImages))
		return
	}
	for _, image := range req.Images {
		if strings.TrimSpace(image) == "" {
			seedanceAssetError(c, http.StatusBadRequest, "images cannot contain empty value")
			return
		}
	}

	client, err := service.NewSeedanceAssetClientFromEnv()
	if err != nil {
		seedanceAssetError(c, http.StatusInternalServerError, err.Error())
		return
	}

	var upstream *service.SeedanceAssetUpstreamResponse
	if mode == "async" {
		upstream, err = client.UploadAsync(c.Request.Context(), req)
	} else {
		upstream, err = client.UploadSync(c.Request.Context(), req)
	}
	if err != nil {
		seedanceAssetError(c, http.StatusBadGateway, err.Error())
		return
	}

	logger.LogInfo(c.Request.Context(), fmt.Sprintf(
		"seedance asset %s user=%d token=%d image_count=%d upstream_status=%d track_id=%s",
		mode,
		c.GetInt("id"),
		c.GetInt("token_id"),
		len(req.Images),
		upstream.HTTPStatus,
		upstream.TrackId,
	))
	writeSeedanceAssetResponse(c, mode, upstream)
}

func writeSeedanceAssetResponse(c *gin.Context, mode string, upstream *service.SeedanceAssetUpstreamResponse) {
	statusCode := upstream.HTTPStatus
	if statusCode == 0 {
		statusCode = http.StatusBadGateway
	}
	if statusCode < 200 || statusCode >= 300 {
		c.Data(statusCode, "application/json; charset=utf-8", upstream.Body)
		return
	}

	resp := dto.SeedanceAssetProxyResponse{
		TrackId:   upstream.TrackId,
		Mode:      mode,
		Code:      service.SeedanceAssetCode(upstream.Body),
		Status:    service.SeedanceAssetStatus(upstream.Body),
		TaskId:    service.SeedanceAssetTaskID(upstream.Body),
		AssetUrls: service.ExtractSeedanceAssetUrls(upstream.Body),
	}
	c.JSON(statusCode, resp)
}

func seedanceAssetError(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{
		"error": gin.H{
			"message": message,
			"type":    "seedance_asset_error",
		},
	})
}
