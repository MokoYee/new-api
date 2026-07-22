package controller

import (
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const (
	videoMaterialActionCreateGroup   = "CreateAssetGroup"
	videoMaterialActionListGroups    = "ListAssetGroups"
	videoMaterialActionGetGroup      = "GetAssetGroup"
	videoMaterialActionUpdateGroup   = "UpdateAssetGroup"
	videoMaterialActionDeleteGroup   = "DeleteAssetGroup"
	videoMaterialActionCreateAsset   = "CreateAsset"
	videoMaterialActionListAssets    = "ListAssets"
	videoMaterialActionGetAsset      = "GetAsset"
	videoMaterialActionUpdateAsset   = "UpdateAsset"
	videoMaterialActionDeleteAsset   = "DeleteAsset"
	unifiedVideoMaterialLogBodyLimit = 16 * 1024
	unifiedVideoMaterialStartedAtKey = "unified_video_material_started_at"
)

var unifiedVideoMaterialActions = map[string]struct{}{
	videoMaterialActionCreateGroup: {},
	videoMaterialActionListGroups:  {},
	videoMaterialActionGetGroup:    {},
	videoMaterialActionUpdateGroup: {},
	videoMaterialActionDeleteGroup: {},
	videoMaterialActionCreateAsset: {},
	videoMaterialActionListAssets:  {},
	videoMaterialActionGetAsset:    {},
	videoMaterialActionUpdateAsset: {},
	videoMaterialActionDeleteAsset: {},
}

func UnifiedVideoMaterialVolcArk(c *gin.Context) {
	c.Set(unifiedVideoMaterialStartedAtKey, time.Now())
	action, version, requestErr := validateUnifiedVideoMaterialAction(c)
	logUnifiedVideoMaterialRequest(c, action, version)
	if requestErr != nil {
		writeUnifiedVideoMaterialError(c, action, version, requestErr)
		return
	}
	c.Request = c.Request.WithContext(service.WithUnifiedVideoMaterialUpstreamLogging(c.Request.Context(), action))
	switch action {
	case videoMaterialActionCreateGroup:
		var req dto.VolcArkCreateAssetGroupRequest
		if !decodeUnifiedVideoMaterialRequest(c, action, version, &req) {
			return
		}
		group, materialErr := service.CreateUnifiedVideoAssetGroup(c, req)
		if materialErr != nil {
			writeUnifiedVideoMaterialError(c, action, version, materialErr)
			return
		}
		writeUnifiedVideoMaterialResult(c, action, version, dto.VolcArkIDResult{ID: group.PublicGroupID})
	case videoMaterialActionListGroups:
		var req dto.VolcArkListAssetGroupsRequest
		if !decodeUnifiedVideoMaterialRequest(c, action, version, &req) {
			return
		}
		groups, total, page, pageSize, materialErr := service.ListUnifiedVideoAssetGroups(c, req)
		if materialErr != nil {
			writeUnifiedVideoMaterialError(c, action, version, materialErr)
			return
		}
		items := make([]dto.VolcArkAssetGroupItem, 0, len(groups))
		for _, group := range groups {
			item := unifiedVideoMaterialGroupToDTO(group)
			item.Title = group.Name
			items = append(items, item)
		}
		writeUnifiedVideoMaterialResult(c, action, version, dto.VolcArkListAssetGroupsResult{
			Items: items, TotalCount: total, PageNumber: page, PageSize: pageSize,
		})
	case videoMaterialActionGetGroup:
		var req dto.VolcArkGetAssetGroupRequest
		if !decodeUnifiedVideoMaterialRequest(c, action, version, &req) {
			return
		}
		group, materialErr := service.GetUnifiedVideoAssetGroup(c, req.ID, req.ProjectName)
		if materialErr != nil {
			writeUnifiedVideoMaterialError(c, action, version, materialErr)
			return
		}
		writeUnifiedVideoMaterialResult(c, action, version, unifiedVideoMaterialGroupToDTO(group))
	case videoMaterialActionUpdateGroup:
		var req dto.VolcArkUpdateAssetGroupRequest
		if !decodeUnifiedVideoMaterialRequest(c, action, version, &req) {
			return
		}
		group, materialErr := service.UpdateUnifiedVideoAssetGroup(c, req)
		if materialErr != nil {
			writeUnifiedVideoMaterialError(c, action, version, materialErr)
			return
		}
		writeUnifiedVideoMaterialResult(c, action, version, dto.VolcArkIDResult{ID: group.PublicGroupID})
	case videoMaterialActionDeleteGroup:
		var req dto.VolcArkDeleteAssetGroupRequest
		if !decodeUnifiedVideoMaterialRequest(c, action, version, &req) {
			return
		}
		if materialErr := service.DeleteUnifiedVideoAssetGroup(c, req.ID, req.ProjectName); materialErr != nil {
			writeUnifiedVideoMaterialError(c, action, version, materialErr)
			return
		}
		writeUnifiedVideoMaterialResult(c, action, version, dto.VolcArkEmptyResult{})
	case videoMaterialActionCreateAsset:
		var req dto.VolcArkCreateAssetRequest
		if !decodeUnifiedVideoMaterialRequest(c, action, version, &req) {
			return
		}
		record, materialErr := service.CreateUnifiedVideoAsset(c, req)
		if materialErr != nil {
			writeUnifiedVideoMaterialError(c, action, version, materialErr)
			return
		}
		writeUnifiedVideoMaterialResult(c, action, version, dto.VolcArkIDResult{ID: record.Asset.PublicAssetID})
	case videoMaterialActionListAssets:
		var req dto.VolcArkListAssetsRequest
		if !decodeUnifiedVideoMaterialRequest(c, action, version, &req) {
			return
		}
		records, total, page, pageSize, materialErr := service.ListUnifiedVideoAssets(c, req)
		if materialErr != nil {
			writeUnifiedVideoMaterialError(c, action, version, materialErr)
			return
		}
		items := make([]dto.VolcArkAssetItem, 0, len(records))
		for i := range records {
			items = append(items, unifiedVideoMaterialAssetToDTO(records[i]))
		}
		writeUnifiedVideoMaterialResult(c, action, version, dto.VolcArkListAssetsResult{
			Items: items, TotalCount: total, PageNumber: page, PageSize: pageSize,
		})
	case videoMaterialActionGetAsset:
		var req dto.VolcArkGetAssetRequest
		if !decodeUnifiedVideoMaterialRequest(c, action, version, &req) {
			return
		}
		record, materialErr := service.GetUnifiedVideoAsset(c, req.ID, req.ProjectName)
		if materialErr != nil {
			writeUnifiedVideoMaterialError(c, action, version, materialErr)
			return
		}
		writeUnifiedVideoMaterialResult(c, action, version, unifiedVideoMaterialAssetToDTO(*record))
	case videoMaterialActionUpdateAsset:
		var req dto.VolcArkUpdateAssetRequest
		if !decodeUnifiedVideoMaterialRequest(c, action, version, &req) {
			return
		}
		record, materialErr := service.UpdateUnifiedVideoAsset(c, req)
		if materialErr != nil {
			writeUnifiedVideoMaterialError(c, action, version, materialErr)
			return
		}
		writeUnifiedVideoMaterialResult(c, action, version, dto.VolcArkIDResult{ID: record.Asset.PublicAssetID})
	case videoMaterialActionDeleteAsset:
		var req dto.VolcArkDeleteAssetRequest
		if !decodeUnifiedVideoMaterialRequest(c, action, version, &req) {
			return
		}
		if materialErr := service.DeleteUnifiedVideoAsset(c, req.ID, req.ProjectName); materialErr != nil {
			writeUnifiedVideoMaterialError(c, action, version, materialErr)
			return
		}
		writeUnifiedVideoMaterialResult(c, action, version, dto.VolcArkEmptyResult{})
	}
}

func validateUnifiedVideoMaterialAction(c *gin.Context) (string, string, *service.UnifiedVideoMaterialError) {
	mediaType, _, mediaTypeErr := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if mediaTypeErr != nil || !strings.EqualFold(mediaType, "application/json") {
		return strings.TrimSpace(c.Query("Action")), strings.TrimSpace(c.Query("Version")), &service.UnifiedVideoMaterialError{
			Code: "invalid_request", Message: "Content-Type must be application/json.", StatusCode: http.StatusUnsupportedMediaType,
		}
	}
	query := c.Request.URL.Query()
	for name, values := range query {
		if (name != "Action" && name != "Version") || len(values) != 1 {
			return strings.TrimSpace(c.Query("Action")), strings.TrimSpace(c.Query("Version")), &service.UnifiedVideoMaterialError{
				Code: "invalid_request", Message: "Only Action and Version query parameters are supported.", StatusCode: http.StatusBadRequest,
			}
		}
	}
	action := strings.TrimSpace(c.Query("Action"))
	version := strings.TrimSpace(c.Query("Version"))
	if _, ok := unifiedVideoMaterialActions[action]; !ok {
		return action, version, &service.UnifiedVideoMaterialError{Code: "invalid_action", Message: "The requested Action is not supported.", StatusCode: http.StatusBadRequest}
	}
	if version != service.UnifiedVideoMaterialVersion {
		return action, version, &service.UnifiedVideoMaterialError{Code: "invalid_version", Message: "Version must be 2024-01-01.", StatusCode: http.StatusBadRequest}
	}
	return action, version, nil
}

func decodeUnifiedVideoMaterialRequest(c *gin.Context, action, version string, target any) bool {
	storage, err := common.GetBodyStorage(c)
	if err == nil {
		_, err = storage.Seek(0, io.SeekStart)
	}
	if err == nil {
		err = common.DecodeJsonStrict(storage, target)
	}
	if storage != nil {
		if _, seekErr := storage.Seek(0, io.SeekStart); seekErr == nil {
			c.Request.Body = io.NopCloser(storage)
		} else if err == nil {
			err = seekErr
		}
	}
	if err != nil {
		writeUnifiedVideoMaterialError(c, action, version, &service.UnifiedVideoMaterialError{
			Code: "invalid_request", Message: "The request body is not valid JSON.", StatusCode: http.StatusBadRequest, Cause: err,
		})
		return false
	}
	return true
}

func writeUnifiedVideoMaterialResult[T any](c *gin.Context, action, version string, result T) {
	writeUnifiedVideoMaterialJSON(c, action, version, http.StatusOK, dto.VolcArkResponse[T]{
		ResponseMetadata: unifiedVideoMaterialMetadata(c, action, version),
		Result:           result,
	})
}

func writeUnifiedVideoMaterialError(c *gin.Context, action, version string, materialErr *service.UnifiedVideoMaterialError) {
	if materialErr == nil {
		materialErr = &service.UnifiedVideoMaterialError{Code: "internal_error", Message: "素材请求失败，请稍后重试。", StatusCode: http.StatusInternalServerError}
	}
	if materialErr.Cause != nil {
		logger.LogWarn(c.Request.Context(), fmt.Sprintf(
			"unified video material request failed trace_id=%s token_id=%d action=%s code=%s err=%v",
			c.GetString(common.RequestIdKey), c.GetInt("token_id"), action, materialErr.Code, materialErr.Cause,
		))
	}
	metadata := unifiedVideoMaterialMetadata(c, action, version)
	metadata.Error = &dto.VolcArkResponseError{Code: materialErr.Code, Message: materialErr.Message}
	statusCode := materialErr.StatusCode
	if statusCode == 0 {
		statusCode = http.StatusInternalServerError
	}
	writeUnifiedVideoMaterialJSON(c, action, version, statusCode, dto.VolcArkErrorResponse{ResponseMetadata: metadata})
}

func writeUnifiedVideoMaterialJSON(c *gin.Context, action, version string, statusCode int, payload any) {
	body, err := common.Marshal(payload)
	if err != nil {
		logger.LogWarn(c.Request.Context(), "unified video material response marshal failed: "+err.Error())
		c.JSON(statusCode, payload)
		return
	}
	c.Data(statusCode, "application/json; charset=utf-8", body)
	logUnifiedVideoMaterialResponse(c, action, version, statusCode, body)
}

func logUnifiedVideoMaterialRequest(c *gin.Context, action, version string) {
	if version == "" {
		version = service.UnifiedVideoMaterialVersion
	}
	requestURI := ""
	requestPath := ""
	method := ""
	if c.Request != nil {
		method = c.Request.Method
		if c.Request.URL != nil {
			requestPath = c.Request.URL.Path
			requestURI = c.Request.URL.RequestURI()
		}
	}
	requestID := c.GetString(common.RequestIdKey)
	logger.LogInfo(c.Request.Context(), fmt.Sprintf(
		"video_material_proxy_context request_id=%q mode=%q method=%q path=%q uri=%q action=%q version=%q user_id=%d token_id=%d",
		requestID, "unified", method, requestPath, requestURI, action, version, c.GetInt("id"), c.GetInt("token_id"),
	))
	logger.LogInfo(c.Request.Context(), fmt.Sprintf(
		"video_material_proxy_request request_id=%q body=%s",
		requestID, logger.FormatPayloadForLog(unifiedVideoMaterialRequestBody(c)),
	))
}

func logUnifiedVideoMaterialResponse(c *gin.Context, action, version string, statusCode int, responseBody []byte) {
	startedAt, ok := c.Get(unifiedVideoMaterialStartedAtKey)
	startedTime, validStartedAt := startedAt.(time.Time)
	if !ok || !validStartedAt {
		startedTime = time.Now()
	}
	if version == "" {
		version = service.UnifiedVideoMaterialVersion
	}
	message := fmt.Sprintf(
		"video_material_proxy_response request_id=%q mode=%q action=%q version=%q status_code=%d duration_ms=%d user_id=%d token_id=%d channel_id=%d channel_name=%q body=%s",
		c.GetString(common.RequestIdKey),
		"unified",
		action,
		version,
		statusCode,
		time.Since(startedTime).Milliseconds(),
		c.GetInt("id"),
		c.GetInt("token_id"),
		c.GetInt("channel_id"),
		c.GetString("channel_name"),
		logger.FormatPayloadForLog(truncateUnifiedVideoMaterialLogValue(string(responseBody), unifiedVideoMaterialLogBodyLimit)),
	)
	if statusCode >= http.StatusBadRequest {
		logger.LogWarn(c.Request.Context(), message)
		return
	}
	logger.LogInfo(c.Request.Context(), message)
}

func unifiedVideoMaterialRequestBody(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		return ""
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return ""
	}
	if _, err = storage.Seek(0, io.SeekStart); err != nil {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(storage, unifiedVideoMaterialLogBodyLimit+1))
	_, _ = storage.Seek(0, io.SeekStart)
	if err != nil {
		return ""
	}
	if storage.Size() <= unifiedVideoMaterialLogBodyLimit {
		return string(body)
	}
	return fmt.Sprintf("%s... [truncated, original_length=%d, limit=%d]", body[:unifiedVideoMaterialLogBodyLimit], storage.Size(), unifiedVideoMaterialLogBodyLimit)
}

func truncateUnifiedVideoMaterialLogValue(value string, limit int) string {
	value = strings.TrimSpace(value)
	if limit <= 0 {
		return value
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	const marker = "...<truncated>..."
	keep := (limit - len([]rune(marker))) / 2
	if keep <= 0 {
		return string(runes[:limit])
	}
	return string(runes[:keep]) + marker + string(runes[len(runes)-keep:])
}

func unifiedVideoMaterialMetadata(c *gin.Context, action, version string) dto.VolcArkResponseMetadata {
	requestID := c.GetString(common.RequestIdKey)
	if requestID == "" {
		requestID = common.NewRequestId()
	}
	if version == "" {
		version = service.UnifiedVideoMaterialVersion
	}
	return dto.VolcArkResponseMetadata{
		RequestID: requestID,
		Action:    action,
		Version:   version,
		Service:   "ark",
		Region:    "cn-beijing",
	}
}

func unifiedVideoMaterialGroupToDTO(group *model.VideoAssetGroup) dto.VolcArkAssetGroupItem {
	if group == nil {
		return dto.VolcArkAssetGroupItem{}
	}
	return dto.VolcArkAssetGroupItem{
		ID:          group.PublicGroupID,
		Name:        group.Name,
		Description: group.Description,
		GroupType:   group.GroupType,
		ProjectName: group.ProjectName,
		CreateTime:  unifiedVideoMaterialTimestamp(group.CreatedAt),
		UpdateTime:  unifiedVideoMaterialTimestamp(group.UpdatedAt),
	}
}

func unifiedVideoMaterialAssetToDTO(record service.UnifiedVideoAssetRecord) dto.VolcArkAssetItem {
	if record.Asset == nil {
		return dto.VolcArkAssetItem{}
	}
	groupID := ""
	projectName := record.Asset.ProjectName
	if record.Group != nil {
		groupID = record.Group.PublicGroupID
		projectName = record.Group.ProjectName
	}
	processingError := dto.VolcArkAssetProcessingError{}
	switch strings.ToLower(strings.TrimSpace(record.Asset.Status)) {
	case "stale":
		processingError.Code = "asset_unavailable"
		processingError.Message = unifiedVideoMaterialAssetErrorMessage(record.Asset, "素材不可用，请重新上传。")
	case model.VideoAssetStatusRepairFailed:
		processingError.Code = "asset_reupload_required"
		processingError.Message = unifiedVideoMaterialAssetErrorMessage(record.Asset, "素材恢复失败，请重新上传。")
	case model.VideoAssetStatusRepairUnknown:
		processingError.Code = "asset_reupload_required"
		processingError.Message = unifiedVideoMaterialAssetErrorMessage(record.Asset, "素材恢复结果未知，请重新上传。")
	case "failed":
		processingError.Code = "asset_processing_failed"
		processingError.Message = unifiedVideoMaterialAssetErrorMessage(record.Asset, "素材处理失败，请重新上传。")
	}
	return dto.VolcArkAssetItem{
		ID:          record.Asset.PublicAssetID,
		Name:        record.Asset.DisplayName,
		URL:         record.Asset.PublicAssetURL(),
		AssetType:   record.Asset.AssetType,
		GroupID:     groupID,
		Status:      unifiedVideoMaterialStatus(record.Asset.Status),
		Moderation:  dto.VolcArkAssetModeration{Strategy: "Default"},
		Error:       processingError,
		CreateTime:  unifiedVideoMaterialTimestamp(record.Asset.CreatedAt),
		UpdateTime:  unifiedVideoMaterialTimestamp(record.Asset.UpdatedAt),
		ProjectName: projectName,
	}
}

func unifiedVideoMaterialAssetErrorMessage(asset *model.VideoAsset, fallback string) string {
	if asset != nil {
		if message := strings.TrimSpace(asset.Error); message != "" {
			return message
		}
	}
	return fallback
}

func unifiedVideoMaterialStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "active", "ready":
		return "Active"
	case "failed", "stale", model.VideoAssetStatusRepairFailed, model.VideoAssetStatusRepairUnknown, "deleted":
		return "Failed"
	default:
		return "Processing"
	}
}

func unifiedVideoMaterialTimestamp(timestamp int64) string {
	if timestamp <= 0 {
		return ""
	}
	return time.Unix(timestamp, 0).UTC().Format(time.RFC3339)
}
