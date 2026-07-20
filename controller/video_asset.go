package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func CreateVideoAsset(c *gin.Context) {
	var req dto.VideoAssetCreateRequest
	if err := common.UnmarshalBodyReusable(c, &req); err != nil {
		videoAssetError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	asset, err := service.CreateVideoAsset(c, req)
	if err != nil {
		videoAssetError(c, http.StatusBadRequest, err.Error())
		return
	}
	c.JSON(http.StatusOK, videoAssetToResponse(asset, false))
}

func GetVideoAsset(c *gin.Context) {
	assetID := c.Param("asset_id")
	asset, ok, err := getVideoAssetForToken(c.GetInt("id"), c.GetInt("token_id"), assetID, false)
	if err != nil {
		videoAssetError(c, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		videoAssetError(c, http.StatusNotFound, "asset not found")
		return
	}
	c.JSON(http.StatusOK, videoAssetToResponse(asset, false))
}

func videoAssetToResponse(asset *model.VideoAsset, includeInternal bool) dto.VideoAssetResponse {
	resp := dto.VideoAssetResponse{
		ID:        asset.PublicAssetID,
		URL:       asset.PublicAssetURL(),
		Status:    asset.Status,
		AssetType: asset.AssetType,
		Model:     asset.Model,
		Error:     asset.Error,
		CreatedAt: asset.CreatedAt,
		UpdatedAt: asset.UpdatedAt,
	}
	if includeInternal {
		resp.ChannelID = asset.ChannelID
		resp.Provider = asset.Provider
		resp.UpstreamURL = asset.UpstreamAssetURL
	}
	return resp
}

func videoAssetError(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{
		"error": gin.H{
			"message": message,
			"type":    "video_asset_error",
		},
	})
}
