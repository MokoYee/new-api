package controller

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const videoMaterialLogQueryTimeout = 3 * time.Second

// videoMaterialLogResponse 将链路请求 ID 与日志唯一标识分开，避免内部重传后缀出现在请求 ID 中。
type videoMaterialLogResponse struct {
	*model.VideoMaterialLog
	RequestID string `json:"request_id"`
	LogID     string `json:"log_id"`
}

func newVideoMaterialLogResponse(entry *model.VideoMaterialLog) videoMaterialLogResponse {
	requestID := entry.RequestID
	switch entry.Action {
	case "ReuploadAsset":
		requestID, _, _ = strings.Cut(requestID, ":reupload:")
	case "AssetPollTimeout":
		requestID, _, _ = strings.Cut(requestID, ":poll-timeout:")
	}
	// WARNING: 同一请求可能有多个素材和多次失败，详情定位必须继续使用独立的日志主键。
	return videoMaterialLogResponse{VideoMaterialLog: entry, RequestID: requestID, LogID: entry.RequestID}
}

func GetVideoMaterialLogs(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	query, err := parseVideoMaterialLogQuery(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	query.Offset = pageInfo.GetStartIdx()
	query.Limit = pageInfo.GetPageSize()
	ctx, cancel := context.WithTimeout(c.Request.Context(), videoMaterialLogQueryTimeout)
	defer cancel()
	items, total, err := model.ListVideoMaterialLogs(ctx, query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	responses := make([]videoMaterialLogResponse, 0, len(items))
	for _, item := range items {
		responses = append(responses, newVideoMaterialLogResponse(item))
	}
	pageInfo.SetItems(responses)
	common.ApiSuccess(c, pageInfo)
}

func GetVideoMaterialQPMStats(c *gin.Context) {
	query, err := parseVideoMaterialLogQuery(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), videoMaterialLogQueryTimeout)
	defer cancel()
	stats, err := model.GetVideoMaterialQPMStats(ctx, query)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, stats)
}

func GetVideoMaterialLog(c *gin.Context) {
	requestID := strings.TrimSpace(c.Param("request_id"))
	if requestID == "" || len(requestID) > 128 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid request_id"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), videoMaterialLogQueryTimeout)
	defer cancel()
	entry, err := model.GetVideoMaterialLogByRequestID(ctx, requestID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "material log not found"})
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, newVideoMaterialLogResponse(entry))
}

func parseVideoMaterialLogQuery(c *gin.Context) (model.VideoMaterialLogQuery, error) {
	query := model.VideoMaterialLogQuery{
		RequestID:     strings.TrimSpace(c.Query("request_id")),
		PublicAssetID: strings.TrimSpace(c.Query("public_asset_id")),
		Username:      strings.TrimSpace(c.Query("username")),
		Mode:          strings.TrimSpace(c.Query("mode")),
		Outcome:       strings.TrimSpace(c.Query("outcome")),
	}
	var err error
	if value := strings.TrimSpace(c.Query("p")); value != "" {
		page, parseErr := strconv.Atoi(value)
		if parseErr != nil || page <= 0 {
			return model.VideoMaterialLogQuery{}, errors.New("invalid p")
		}
	}
	if value := strings.TrimSpace(c.Query("page_size")); value != "" {
		pageSize, parseErr := strconv.Atoi(value)
		if parseErr != nil || pageSize <= 0 {
			return model.VideoMaterialLogQuery{}, errors.New("invalid page_size")
		}
	}
	if value := strings.TrimSpace(c.Query("start_timestamp")); value != "" {
		query.StartTimestamp, err = strconv.ParseInt(value, 10, 64)
		if err != nil || query.StartTimestamp < 0 {
			return model.VideoMaterialLogQuery{}, errors.New("invalid start_timestamp")
		}
	}
	if value := strings.TrimSpace(c.Query("end_timestamp")); value != "" {
		query.EndTimestamp, err = strconv.ParseInt(value, 10, 64)
		if err != nil || query.EndTimestamp < 0 {
			return model.VideoMaterialLogQuery{}, errors.New("invalid end_timestamp")
		}
	}
	if query.StartTimestamp > 0 && query.EndTimestamp > 0 && query.StartTimestamp > query.EndTimestamp {
		return model.VideoMaterialLogQuery{}, errors.New("start_timestamp must not exceed end_timestamp")
	}
	if value := strings.TrimSpace(c.Query("channel_id")); value != "" {
		query.ChannelID, err = strconv.Atoi(value)
		if err != nil || query.ChannelID <= 0 {
			return model.VideoMaterialLogQuery{}, errors.New("invalid channel_id")
		}
	}
	if query.RequestID != "" && len(query.RequestID) > 128 {
		return model.VideoMaterialLogQuery{}, errors.New("invalid request_id")
	}
	if query.PublicAssetID != "" && len(query.PublicAssetID) > 128 {
		return model.VideoMaterialLogQuery{}, errors.New("invalid public_asset_id")
	}
	if len([]rune(query.Username)) > 128 {
		return model.VideoMaterialLogQuery{}, errors.New("invalid username")
	}
	if query.Mode != "" && query.Mode != model.VideoMaterialLogModeUnified && query.Mode != model.VideoMaterialLogModeTurboCompatible {
		return model.VideoMaterialLogQuery{}, errors.New("invalid mode")
	}
	if query.Outcome != "" && query.Outcome != model.VideoMaterialLogOutcomeSuccess && query.Outcome != model.VideoMaterialLogOutcomeFailure {
		return model.VideoMaterialLogQuery{}, errors.New("invalid outcome")
	}
	return query, nil
}
