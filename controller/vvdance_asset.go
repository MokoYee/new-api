package controller

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func CreateVVDanceAsset(c *gin.Context) {
	var req dto.VVDanceAssetCreateRequest
	if err := common.UnmarshalBodyReusable(c, &req); err != nil {
		writeVVDanceAssetError(c, &service.VVDanceAssetError{Code: "invalid_request", Message: "请求体格式无效。", StatusCode: http.StatusBadRequest, Cause: err})
		return
	}
	asset, statusCode, assetErr := service.CreateVVDanceAsset(c, req)
	if assetErr != nil {
		writeVVDanceAssetError(c, assetErr)
		return
	}
	c.JSON(statusCode, gin.H{
		"success": true,
		"data": dto.VVDanceAssetCreateData{
			Asset: vvdanceAssetToDTO(asset),
		},
	})
}

func ListVVDanceAssets(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSizeText := c.Query("pageSize")
	if pageSizeText == "" {
		pageSizeText = c.DefaultQuery("page_size", "20")
	}
	pageSize, _ := strconv.Atoi(pageSizeText)
	assets, total, _, assetErr := service.ListVVDanceAssets(c, page, pageSize, c.Query("q"), c.Query("kind"), c.Query("status"))
	if assetErr != nil {
		writeVVDanceAssetError(c, assetErr)
		return
	}
	items := make([]dto.VVDanceAssetItem, 0, len(assets))
	for _, asset := range assets {
		items = append(items, vvdanceAssetToDTO(asset))
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": dto.VVDanceAssetListData{
			Items:    items,
			Page:     page,
			PageSize: pageSize,
			Total:    total,
		},
	})
}

func DeleteVVDanceAssets(c *gin.Context) {
	var req dto.VVDanceAssetDeleteRequest
	if err := common.UnmarshalBodyReusable(c, &req); err != nil {
		writeVVDanceAssetError(c, &service.VVDanceAssetError{Code: "invalid_request", Message: "请求体格式无效。", StatusCode: http.StatusBadRequest, Cause: err})
		return
	}
	deletedCount, assetErr := service.DeleteVVDanceAssets(c, req.AssetIDs)
	if assetErr != nil {
		writeVVDanceAssetError(c, assetErr)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    dto.VVDanceAssetDeleteData{DeletedCount: deletedCount},
	})
}

func vvdanceAssetToDTO(asset *model.VideoAsset) dto.VVDanceAssetItem {
	item := dto.VVDanceAssetItem{
		ID:            asset.PublicAssetID,
		Name:          asset.DisplayName,
		Kind:          strings.ToLower(asset.AssetType),
		ImageCategory: asset.ImageCategory,
		MimeType:      asset.MimeType,
		Status:        asset.Status,
		CreatedAt:     asset.CreatedAt,
		UpdatedAt:     asset.UpdatedAt,
	}
	if asset.Status == "completed" {
		item.Status = "ready"
		publicID := asset.PublicAssetID
		publicURL := asset.PublicAssetURL()
		item.AssetID = &publicID
		item.AssetURL = &publicURL
	}
	return item
}

func writeVVDanceAssetError(c *gin.Context, assetErr *service.VVDanceAssetError) {
	if assetErr == nil {
		assetErr = &service.VVDanceAssetError{Code: "asset_request_failed", Message: "素材请求失败，请稍后重试。", StatusCode: http.StatusInternalServerError}
	}
	if assetErr.Cause != nil {
		logger.LogWarn(c.Request.Context(), "asset request failed code="+assetErr.Code+" err="+assetErr.Cause.Error())
	}
	messageKey := vvdanceAssetErrorMessageKey(assetErr.Code)
	message := common.TranslateMessage(c, messageKey)
	if message == "" || message == messageKey {
		message = assetErr.Message
	}
	c.JSON(assetErr.StatusCode, gin.H{
		"error": gin.H{
			"code":    assetErr.Code,
			"message": message,
			"type":    "asset_error",
		},
	})
}

func vvdanceAssetErrorMessageKey(code string) string {
	switch code {
	case "asset_channel_not_configured":
		return i18n.MsgAssetChannelNotConfigured
	case "asset_channel_unavailable":
		return i18n.MsgAssetChannelUnavailable
	case "asset_channel_ambiguous":
		return i18n.MsgAssetChannelAmbiguous
	case "asset_create_result_unknown":
		return i18n.MsgAssetCreateResultUnknown
	case "invalid_request":
		return i18n.MsgAssetInvalidRequest
	case "asset_create_failed":
		return i18n.MsgAssetCreateFailed
	case "asset_list_failed":
		return i18n.MsgAssetListFailed
	case "asset_delete_failed":
		return i18n.MsgAssetDeleteFailed
	case "asset_not_found":
		return i18n.MsgAssetNotFound
	case "asset_not_ready":
		return i18n.MsgAssetNotReady
	case "asset_create_save_failed", "asset_delete_save_failed":
		return i18n.MsgAssetStateSaveFailed
	default:
		return i18n.MsgAssetRequestFailed
	}
}
