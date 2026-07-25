package service

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

type turboVideoCompatibleErrorBody struct {
	Error turboVideoCompatibleError `json:"error"`
}

type turboVideoCompatibleError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type turboVideoCompatibleGroup struct {
	ID          string `json:"id"`
	GroupID     string `json:"group_id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Status      string `json:"status"`
}

type turboVideoCompatibleGroupList struct {
	Items []turboVideoCompatibleGroup `json:"items"`
	Total int64                       `json:"total"`
	Page  int                         `json:"page"`
	Size  int                         `json:"size"`
}

type turboVideoCompatibleAssetError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type turboVideoCompatibleAsset struct {
	ID        string                          `json:"id"`
	AssetID   string                          `json:"asset_id"`
	AssetURL  string                          `json:"asset_url"`
	Name      string                          `json:"name"`
	GroupID   string                          `json:"group_id"`
	AssetType string                          `json:"asset_type,omitempty"`
	Status    string                          `json:"status"`
	Error     *turboVideoCompatibleAssetError `json:"error"`
}

type turboVideoCompatibleAssetListItem struct {
	AssetID string                    `json:"asset_id"`
	Data    turboVideoCompatibleAsset `json:"data"`
}

type turboVideoCompatibleAssetList struct {
	Items []turboVideoCompatibleAssetListItem `json:"items"`
	Total int64                               `json:"total"`
	Page  int                                 `json:"page"`
	Size  int                                 `json:"size"`
}

func proxyTurboVideoMaterialCompatibility(c *gin.Context, route videoMaterialRoute, body []byte) (*VideoMaterialProxyResponse, *VideoMaterialProxyError) {
	if !isVideoMaterialMethodAllowed(c.Request.Method, route) {
		return nil, newVideoMaterialProxyError(http.StatusMethodNotAllowed, "material method not allowed")
	}
	if err := validateVideoMaterialQuery(c.Request.Method, route, c.Request.URL.Query()); err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadRequest, err.Error())
	}
	if len(body) > 0 && (c.Request.Method == http.MethodPost || c.Request.Method == http.MethodPut) {
		mediaType := strings.ToLower(strings.TrimSpace(strings.Split(c.GetHeader("Content-Type"), ";")[0]))
		if mediaType != "application/json" {
			return nil, newVideoMaterialProxyError(http.StatusUnsupportedMediaType, "content type must be application/json")
		}
	}
	if c.GetInt("token_id") <= 0 {
		return nil, newVideoMaterialProxyError(http.StatusUnauthorized, "token identity is required")
	}

	if route.Recreate {
		if len(body) > 0 {
			if _, err := validateVideoMaterialRequestObject(body, c.Request.Method, route); err != nil {
				return nil, newVideoMaterialProxyError(http.StatusBadRequest, err.Error())
			}
		}
		return recreateTurboVideoCompatibleAsset(c, videoMaterialResourceID(c.Request.URL.Path))
	}

	switch route.Resource {
	case videoMaterialResourceGroup:
		return proxyTurboVideoCompatibleGroup(c, route, body)
	case videoMaterialResourceAsset:
		return proxyTurboVideoCompatibleAsset(c, route, body)
	default:
		return nil, newVideoMaterialProxyError(http.StatusNotFound, "material route not found")
	}
}

func proxyTurboVideoCompatibleGroup(c *gin.Context, route videoMaterialRoute, body []byte) (*VideoMaterialProxyResponse, *VideoMaterialProxyError) {
	if route.Collection {
		switch c.Request.Method {
		case http.MethodPost:
			if _, err := validateVideoMaterialRequestObject(body, c.Request.Method, route); err != nil {
				return nil, newVideoMaterialProxyError(http.StatusBadRequest, err.Error())
			}
			var request videoMaterialGroupRequest
			if err := common.Unmarshal(body, &request); err != nil {
				return nil, newVideoMaterialProxyError(http.StatusBadRequest, "invalid request body")
			}
			name := videoMaterialGroupDefaultName
			if request.Name != nil && strings.TrimSpace(*request.Name) != "" {
				name = strings.TrimSpace(*request.Name)
			}
			description := ""
			if request.Description != nil {
				description = strings.TrimSpace(*request.Description)
			}
			group, materialErr := CreateTurboVideoCompatibleAssetGroup(c, dto.VolcArkCreateAssetGroupRequest{
				Name: name, Description: description,
			})
			if materialErr != nil {
				return turboVideoCompatibleMaterialError(materialErr)
			}
			return turboVideoCompatibleJSON(http.StatusCreated, turboVideoCompatibleGroupFromModel(group)), nil
		case http.MethodGet:
			page, size, pageErr := turboVideoCompatiblePage(c)
			if pageErr != nil {
				return nil, pageErr
			}
			groups, total, err := model.ListVideoAssetGroups(model.VideoAssetGroupListQuery{
				TokenID: c.GetInt("token_id"), Provider: model.VideoAssetProviderTurboVideo,
				Status: model.VideoAssetGroupStatusActive, Offset: (page - 1) * size, Limit: size,
			})
			if err != nil {
				return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "list material groups failed: "+err.Error())
			}
			items := make([]turboVideoCompatibleGroup, 0, len(groups))
			for _, group := range groups {
				items = append(items, turboVideoCompatibleGroupFromModel(group))
			}
			return turboVideoCompatibleJSON(http.StatusOK, turboVideoCompatibleGroupList{Items: items, Total: total, Page: page, Size: size}), nil
		}
	}

	publicGroupID := videoMaterialResourceID(c.Request.URL.Path)
	switch c.Request.Method {
	case http.MethodGet:
		group, materialErr := getTurboVideoCompatibleGroup(c, publicGroupID)
		if materialErr != nil {
			return turboVideoCompatibleMaterialError(materialErr)
		}
		return turboVideoCompatibleJSON(http.StatusOK, turboVideoCompatibleGroupFromModel(group)), nil
	case http.MethodDelete:
		group, found, err := model.GetVideoAssetGroupByTokenAndPublicID(c.GetInt("token_id"), publicGroupID)
		if err != nil {
			return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "get material group failed: "+err.Error())
		}
		if !found || group.Provider != model.VideoAssetProviderTurboVideo {
			return turboVideoCompatibleJSON(http.StatusOK, struct{}{}), nil
		}
		if deleteErr := DeleteUnifiedVideoAssetGroup(c, group.PublicGroupID, ""); deleteErr != nil {
			return turboVideoCompatibleMaterialError(deleteErr)
		}
		return turboVideoCompatibleJSON(http.StatusOK, struct{}{}), nil
	case http.MethodPut:
		if _, err := validateVideoMaterialRequestObject(body, c.Request.Method, route); err != nil {
			return nil, newVideoMaterialProxyError(http.StatusBadRequest, err.Error())
		}
		group, found, err := model.GetVideoAssetGroupByTokenAndPublicID(c.GetInt("token_id"), publicGroupID)
		if err != nil {
			return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "get material group failed: "+err.Error())
		}
		if !found || group.Provider != model.VideoAssetProviderTurboVideo {
			return turboVideoCompatibleMaterialError(unifiedVideoMaterialNotFound("素材组不存在或无权访问。"))
		}
		var request videoMaterialGroupRequest
		if err := common.Unmarshal(body, &request); err != nil {
			return nil, newVideoMaterialProxyError(http.StatusBadRequest, "invalid request body")
		}
		update := dto.VolcArkUpdateAssetGroupRequest{ID: group.PublicGroupID}
		if request.Name != nil {
			name := ""
			name = strings.TrimSpace(*request.Name)
			update.Name = &name
		}
		if request.Description != nil {
			description := strings.TrimSpace(*request.Description)
			update.Description = &description
		}
		updated, updateErr := UpdateUnifiedVideoAssetGroup(c, update)
		if updateErr != nil {
			return turboVideoCompatibleMaterialError(updateErr)
		}
		return turboVideoCompatibleJSON(http.StatusOK, turboVideoCompatibleGroupFromModel(updated)), nil
	}
	return nil, newVideoMaterialProxyError(http.StatusMethodNotAllowed, "material method not allowed")
}

func proxyTurboVideoCompatibleAsset(c *gin.Context, route videoMaterialRoute, body []byte) (*VideoMaterialProxyResponse, *VideoMaterialProxyError) {
	if route.Collection {
		switch c.Request.Method {
		case http.MethodPost:
			if _, err := validateVideoMaterialRequestObject(body, c.Request.Method, route); err != nil {
				return nil, newVideoMaterialProxyError(http.StatusBadRequest, err.Error())
			}
			var request videoMaterialAssetCreateRequest
			if err := common.Unmarshal(body, &request); err != nil {
				return nil, newVideoMaterialProxyError(http.StatusBadRequest, "invalid request body")
			}
			assetRequest := dto.VolcArkCreateAssetRequest{}
			if request.GroupID != nil {
				assetRequest.GroupID = strings.TrimSpace(*request.GroupID)
			}
			if request.Name != nil {
				assetRequest.Name = strings.TrimSpace(*request.Name)
			}
			if request.URL != nil {
				assetRequest.URL = strings.TrimSpace(*request.URL)
			}
			if request.AssetType != nil {
				assetRequest.AssetType = strings.TrimSpace(*request.AssetType)
			}
			record, materialErr := CreateTurboVideoCompatibleAsset(c, assetRequest)
			if materialErr != nil {
				return turboVideoCompatibleMaterialError(materialErr)
			}
			return turboVideoCompatibleJSON(http.StatusCreated, turboVideoCompatibleAssetFromRecord(record)), nil
		case http.MethodGet:
			page, size, pageErr := turboVideoCompatiblePage(c)
			if pageErr != nil {
				return nil, pageErr
			}
			assets, total, err := model.ListVideoAssetsByTokenAndGroup(model.VideoAssetGroupAssetListQuery{
				TokenID: c.GetInt("token_id"), Provider: model.VideoAssetProviderTurboVideo,
				Offset: (page - 1) * size, Limit: size,
			})
			if err != nil {
				return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "list materials failed: "+err.Error())
			}
			groupIDs := make([]int, 0, len(assets))
			seenGroupIDs := make(map[int]struct{}, len(assets))
			for _, asset := range assets {
				if asset.GroupID <= 0 {
					continue
				}
				if _, exists := seenGroupIDs[asset.GroupID]; exists {
					continue
				}
				seenGroupIDs[asset.GroupID] = struct{}{}
				groupIDs = append(groupIDs, asset.GroupID)
			}
			groups, err := model.GetVideoAssetGroupsByTokenAndIDs(c.GetInt("token_id"), groupIDs)
			if err != nil {
				return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "list material groups failed: "+err.Error())
			}
			groupsByID := make(map[int]*model.VideoAssetGroup, len(groups))
			for _, group := range groups {
				groupsByID[group.ID] = group
			}
			items := make([]turboVideoCompatibleAssetListItem, 0, len(assets))
			for _, asset := range assets {
				compatible := turboVideoCompatibleAssetFromRecord(&UnifiedVideoAssetRecord{Asset: asset, Group: groupsByID[asset.GroupID]})
				items = append(items, turboVideoCompatibleAssetListItem{AssetID: asset.PublicAssetID, Data: compatible})
			}
			return turboVideoCompatibleJSON(http.StatusOK, turboVideoCompatibleAssetList{Items: items, Total: total, Page: page, Size: size}), nil
		}
	}

	publicAssetID := videoMaterialResourceID(c.Request.URL.Path)
	switch c.Request.Method {
	case http.MethodGet:
		record, materialErr := getTurboVideoCompatibleAsset(c, publicAssetID)
		if materialErr != nil {
			return turboVideoCompatibleMaterialError(materialErr)
		}
		return turboVideoCompatibleJSON(http.StatusOK, turboVideoCompatibleAssetFromRecord(record)), nil
	case http.MethodDelete:
		asset, found, err := model.GetVideoAssetByTokenAndPublicID(c.GetInt("token_id"), publicAssetID)
		if err != nil {
			return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "get material failed: "+err.Error())
		}
		if !found || asset.Provider != model.VideoAssetProviderTurboVideo {
			return turboVideoCompatibleJSON(http.StatusOK, struct{}{}), nil
		}
		if deleteErr := DeleteUnifiedVideoAsset(c, asset.PublicAssetID, ""); deleteErr != nil {
			return turboVideoCompatibleMaterialError(deleteErr)
		}
		return turboVideoCompatibleJSON(http.StatusOK, struct{}{}), nil
	case http.MethodPut:
		if _, err := validateVideoMaterialRequestObject(body, c.Request.Method, route); err != nil {
			return nil, newVideoMaterialProxyError(http.StatusBadRequest, err.Error())
		}
		var request videoMaterialAssetUpdateRequest
		if err := common.Unmarshal(body, &request); err != nil || request.Name == nil {
			return nil, newVideoMaterialProxyError(http.StatusBadRequest, "name is required")
		}
		asset, found, err := model.GetVideoAssetByTokenAndPublicID(c.GetInt("token_id"), publicAssetID)
		if err != nil {
			return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "get material failed: "+err.Error())
		}
		if !found || asset.Provider != model.VideoAssetProviderTurboVideo {
			return turboVideoCompatibleMaterialError(unifiedVideoMaterialNotFound("素材不存在或无权访问。"))
		}
		name := strings.TrimSpace(*request.Name)
		updated, updateErr := UpdateUnifiedVideoAsset(c, dto.VolcArkUpdateAssetRequest{ID: asset.PublicAssetID, Name: &name})
		if updateErr != nil {
			return turboVideoCompatibleMaterialError(updateErr)
		}
		return turboVideoCompatibleJSON(http.StatusOK, turboVideoCompatibleAssetFromRecord(updated)), nil
	}
	return nil, newVideoMaterialProxyError(http.StatusMethodNotAllowed, "material method not allowed")
}

func recreateTurboVideoCompatibleAsset(c *gin.Context, publicAssetID string) (*VideoMaterialProxyResponse, *VideoMaterialProxyError) {
	record, materialErr := getTurboVideoCompatibleAsset(c, publicAssetID)
	if materialErr != nil {
		return turboVideoCompatibleMaterialError(materialErr)
	}
	upstreamAssetID := model.NormalizeVideoAssetID(record.Asset.UpstreamAssetID)
	if upstreamAssetID == "" {
		return turboVideoCompatibleMaterialError(newUnifiedVideoMaterialError("asset_not_ready", "素材尚未完成处理。", http.StatusConflict, nil))
	}
	bindings := map[string]string{record.Asset.PublicAssetID: upstreamAssetID}
	repaired, repairErr := RepairUnifiedVideoAssets(
		c.Request.Context(), record.Asset.TokenID, record.Asset.ChannelID, record.Asset.Provider,
		bindings, bindings, c.GetString(common.RequestIdKey),
	)
	if repairErr != nil {
		return turboVideoCompatibleMaterialError(repairErr)
	}
	if !repaired {
		return turboVideoCompatibleMaterialError(newUnifiedVideoMaterialError("asset_repair_in_progress", "素材正在恢复，请稍后重试。", http.StatusConflict, nil))
	}
	refreshed, getErr := getTurboVideoCompatibleAsset(c, record.Asset.PublicAssetID)
	if getErr != nil {
		return turboVideoCompatibleMaterialError(getErr)
	}
	return turboVideoCompatibleJSON(http.StatusOK, turboVideoCompatibleAssetFromRecord(refreshed)), nil
}

func getTurboVideoCompatibleGroup(c *gin.Context, publicGroupID string) (*model.VideoAssetGroup, *UnifiedVideoMaterialError) {
	group, found, err := model.GetVideoAssetGroupByTokenAndPublicID(c.GetInt("token_id"), publicGroupID)
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_group_get_failed", "素材组查询失败，请稍后重试。", err)
	}
	if !found || group.Provider != model.VideoAssetProviderTurboVideo {
		return nil, unifiedVideoMaterialNotFound("素材组不存在或无权访问。")
	}
	return group, nil
}

func getTurboVideoCompatibleAsset(c *gin.Context, publicAssetID string) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
	asset, found, err := model.GetVideoAssetByTokenAndPublicID(c.GetInt("token_id"), publicAssetID)
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_get_failed", "素材查询失败，请稍后重试。", err)
	}
	if !found || asset.Provider != model.VideoAssetProviderTurboVideo {
		return nil, unifiedVideoMaterialNotFound("素材不存在或无权访问。")
	}
	return GetUnifiedVideoAsset(c, asset.PublicAssetID, asset.ProjectName)
}

func turboVideoCompatibleGroupFromModel(group *model.VideoAssetGroup) turboVideoCompatibleGroup {
	if group == nil {
		return turboVideoCompatibleGroup{}
	}
	return turboVideoCompatibleGroup{
		ID: group.PublicGroupID, GroupID: group.PublicGroupID, Name: group.Name,
		Description: group.Description, Status: turboVideoCompatibleStatus(group.Status),
	}
}

func turboVideoCompatibleAssetFromRecord(record *UnifiedVideoAssetRecord) turboVideoCompatibleAsset {
	if record == nil || record.Asset == nil {
		return turboVideoCompatibleAsset{}
	}
	asset := record.Asset
	result := turboVideoCompatibleAsset{
		ID: asset.PublicAssetID, AssetID: asset.PublicAssetID, AssetURL: asset.PublicAssetURL(),
		Name: asset.DisplayName, AssetType: asset.AssetType, Status: turboVideoCompatibleStatus(asset.Status),
	}
	if record.Group != nil {
		result.GroupID = record.Group.PublicGroupID
	}
	if strings.EqualFold(result.Status, "Failed") && strings.TrimSpace(asset.Error) != "" {
		result.Error = &turboVideoCompatibleAssetError{Code: "asset_processing_failed", Message: asset.Error}
	}
	return result
}

func turboVideoCompatibleStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case model.VideoAssetStatusCompleted, model.VideoAssetGroupStatusActive:
		return "Active"
	case "failed", model.VideoAssetStatusRepairFailed, model.VideoAssetStatusRepairUnknown, model.VideoAssetStatusStale:
		return "Failed"
	case model.VideoAssetStatusDeleting, model.VideoAssetStatusDeleted:
		return "Deleted"
	default:
		return "Processing"
	}
}

func turboVideoCompatiblePage(c *gin.Context) (int, int, *VideoMaterialProxyError) {
	page := 1
	size := 20
	var err error
	if value := strings.TrimSpace(c.Query("page")); value != "" {
		page, err = strconv.Atoi(value)
		if err != nil || page < 1 {
			return 0, 0, newVideoMaterialProxyError(http.StatusBadRequest, "page must be a positive integer")
		}
	}
	if value := strings.TrimSpace(c.Query("size")); value != "" {
		size, err = strconv.Atoi(value)
		if err != nil || size < 1 || size > videoMaterialAssetListMaxSize {
			return 0, 0, newVideoMaterialProxyError(http.StatusBadRequest, fmt.Sprintf("size must be between 1 and %d", videoMaterialAssetListMaxSize))
		}
	}
	return page, size, nil
}

func turboVideoCompatibleMaterialError(materialErr *UnifiedVideoMaterialError) (*VideoMaterialProxyResponse, *VideoMaterialProxyError) {
	if materialErr == nil {
		return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "material request failed")
	}
	response := turboVideoCompatibleJSON(materialErr.StatusCode, turboVideoCompatibleErrorBody{
		Error: turboVideoCompatibleError{Code: materialErr.Code, Message: materialErr.Message},
	})
	return response, nil
}

func turboVideoCompatibleJSON(statusCode int, payload any) *VideoMaterialProxyResponse {
	if statusCode == 0 {
		statusCode = http.StatusInternalServerError
	}
	body, err := common.Marshal(payload)
	if err != nil {
		return &VideoMaterialProxyResponse{
			StatusCode: http.StatusInternalServerError, ContentType: videoMaterialDefaultMediaType,
			Body: []byte(`{"error":{"code":"internal_error","message":"marshal material response failed"}}`),
		}
	}
	return &VideoMaterialProxyResponse{StatusCode: statusCode, ContentType: videoMaterialDefaultMediaType, Body: body}
}

func turboVideoMaterialCompatibilityAction(method string, route videoMaterialRoute) string {
	prefix := "Asset"
	if route.Resource == videoMaterialResourceGroup {
		prefix = "AssetGroup"
	}
	if route.Recreate {
		return "RecreateAsset"
	}
	if route.Collection {
		if method == http.MethodPost {
			return "Create" + prefix
		}
		return "List" + prefix + "s"
	}
	switch method {
	case http.MethodPut:
		return "Update" + prefix
	case http.MethodDelete:
		return "Delete" + prefix
	default:
		return "Get" + prefix
	}
}
