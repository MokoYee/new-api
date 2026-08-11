package controller

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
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
		if materialErr := service.RequestUnifiedVideoAssetGroupCascadeDeletion(c, req.ID, req.ProjectName); materialErr != nil {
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
	validJSON := false
	if err != nil && storage != nil {
		if _, seekErr := storage.Seek(0, io.SeekStart); seekErr == nil {
			var value any
			if syntaxErr := common.DecodeJson(storage, &value); syntaxErr == nil {
				var trailing any
				validJSON = errors.Is(common.DecodeJson(storage, &trailing), io.EOF)
			}
		}
	}
	if storage != nil {
		if _, seekErr := storage.Seek(0, io.SeekStart); seekErr == nil {
			c.Request.Body = io.NopCloser(storage)
		} else if err == nil {
			err = seekErr
		}
	}
	if err != nil {
		message := "The request body is not valid JSON."
		if validJSON {
			message = "The request contains invalid or unsupported parameters."
		}
		writeUnifiedVideoMaterialError(c, action, version, &service.UnifiedVideoMaterialError{
			Code: "invalid_request", Message: message, StatusCode: http.StatusBadRequest, Cause: err,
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
		materialErr = &service.UnifiedVideoMaterialError{Code: "internal_error", Message: "The asset request failed. Please try again later.", StatusCode: http.StatusInternalServerError}
	}
	if internalCause := materialErr.InternalCause(); internalCause != nil {
		logger.LogWarn(c, fmt.Sprintf(
			"material_internal_error token_id=%d action=%q code=%q error=%q",
			c.GetInt("token_id"), action, materialErr.Code, internalCause,
		))
	}
	metadata := unifiedVideoMaterialMetadata(c, action, version)
	publicCode := materialErr.Code
	if publicCode == "invalid_request" {
		publicCode = "InvalidParameter"
	}
	metadata.Error = &dto.VolcArkResponseError{Code: publicCode, Message: materialErr.Message}
	statusCode := materialErr.ClientStatusCode(common.GetContextKeyString(c, constant.ContextKeyChannelStatusCodeMapping))
	writeUnifiedVideoMaterialJSON(c, action, version, statusCode, dto.VolcArkErrorResponse{ResponseMetadata: metadata})
}

func writeUnifiedVideoMaterialJSON(c *gin.Context, action, version string, statusCode int, payload any) {
	body, err := common.Marshal(payload)
	if err != nil {
		logger.LogWarn(c, "unified video material response marshal failed: "+err.Error())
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
	requestPath := ""
	method := ""
	if c.Request != nil {
		method = c.Request.Method
		if c.Request.URL != nil {
			requestPath = c.Request.URL.Path
		}
	}
	idempotencyFields := unifiedVideoMaterialIdempotencyRequestLogFields(c, action)
	logger.LogInfo(c, fmt.Sprintf(
		"material_client_request mode=%q action=%q version=%q user_id=%d token_id=%d method=%q path=%q%s body=%s",
		"unified", action, version, c.GetInt("id"), c.GetInt("token_id"), method, requestPath,
		idempotencyFields,
		logger.FormatPayloadForLog(unifiedVideoMaterialRequestBody(c)),
	))
}

func unifiedVideoMaterialIdempotencyRequestLogFields(c *gin.Context, action string) string {
	if action != videoMaterialActionCreateGroup && action != videoMaterialActionCreateAsset {
		return ""
	}
	values := c.Request.Header.Values("Idempotency-Key")
	present := len(values) > 0
	digest := ""
	if len(values) == 1 {
		key := strings.TrimSpace(values[0])
		if key != "" {
			sum := sha256.Sum256([]byte(key))
			digest = fmt.Sprintf("%x", sum)
		}
	}
	return fmt.Sprintf(" idempotency_key_present=%t idempotency_key_sha256=%q", present, digest)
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
	idempotencyFields := ""
	if info, found := common.GetContextKeyType[service.UnifiedVideoMaterialIdempotencyLogInfo](c, constant.ContextKeyVideoMaterialIdempotencyLogInfo); found {
		idempotencyFields = fmt.Sprintf(
			" idempotency_result=%q existing_public_asset_id=%q existing_public_group_id=%q existing_status=%q existing_created_at=%d",
			info.Result,
			info.ExistingPublicAssetID,
			info.ExistingPublicGroupID,
			info.ExistingStatus,
			info.ExistingCreatedAt,
		)
	}
	message := fmt.Sprintf(
		"material_client_response mode=%q action=%q version=%q duration_ms=%d user_id=%d token_id=%d channel_id=%d channel_name=%q status_code=%d%s body=%s",
		"unified",
		action,
		version,
		time.Since(startedTime).Milliseconds(),
		c.GetInt("id"),
		c.GetInt("token_id"),
		c.GetInt("channel_id"),
		c.GetString("channel_name"),
		statusCode,
		idempotencyFields,
		logger.FormatPayloadForLog(truncateUnifiedVideoMaterialLogValue(string(responseBody), unifiedVideoMaterialLogBodyLimit)),
	)
	if statusCode >= http.StatusBadRequest {
		logger.LogWarn(c, message)
		return
	}
	logger.LogInfo(c, message)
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
		processingError.Message = unifiedVideoMaterialAssetErrorMessage(record.Asset, "The asset is unavailable. Please upload it again.")
	case model.VideoAssetStatusRepairFailed:
		processingError.Code = "asset_reupload_required"
		processingError.Message = unifiedVideoMaterialAssetErrorMessage(record.Asset, "The asset could not be restored. Please upload it again.")
	case model.VideoAssetStatusRepairUnknown:
		processingError.Code = "asset_reupload_required"
		processingError.Message = unifiedVideoMaterialAssetErrorMessage(record.Asset, "The asset restoration result is unknown. Please upload it again.")
	case "failed":
		processingError.Code = strings.TrimSpace(record.Asset.ErrorCode)
		if processingError.Code == "" {
			processingError.Code = "asset_processing_failed"
		}
		processingError.Message = unifiedVideoMaterialAssetErrorMessage(record.Asset, "The asset could not be processed. Please upload it again.")
	}
	return dto.VolcArkAssetItem{
		ID:          record.Asset.PublicAssetID,
		Name:        record.Asset.DisplayName,
		URL:         service.UnifiedVideoMaterialAssetPublicURL(record.Asset),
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
