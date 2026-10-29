package service

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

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
			return turboVideoCompatibleJSON(http.StatusOK, turboVideoCompatibleGroupFromModel(group)), nil
		case http.MethodGet:
			page, size, pageErr := turboVideoCompatiblePage(c)
			if pageErr != nil {
				return nil, pageErr
			}
			groups, total, err := model.ListVideoAssetGroups(model.VideoAssetGroupListQuery{
				TokenID: c.GetInt("token_id"), Providers: registeredVideoMaterialProviders(),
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
		if !found || !isTurboVideoCompatibleMaterialProvider(group.Provider) {
			return turboVideoCompatibleJSON(http.StatusOK, struct{}{}), nil
		}
		if deleteErr := deleteTurboVideoCompatibleGroup(c, group); deleteErr != nil {
			return turboVideoCompatibleMaterialError(deleteErr)
		}
		return turboVideoCompatibleJSON(http.StatusOK, struct{}{}), nil
	case http.MethodPut:
		if _, err := validateVideoMaterialRequestObject(body, c.Request.Method, route); err != nil {
			return nil, newVideoMaterialProxyError(http.StatusBadRequest, err.Error())
		}
		var request videoMaterialGroupRequest
		if err := common.Unmarshal(body, &request); err != nil {
			return nil, newVideoMaterialProxyError(http.StatusBadRequest, "invalid request body")
		}
		if request.Name == nil && request.Description == nil {
			return turboVideoCompatibleMaterialError(invalidUnifiedVideoMaterialRequest(fmt.Errorf("Name or Description is required")))
		}
		update := dto.VolcArkUpdateAssetGroupRequest{ID: publicGroupID}
		if request.Name != nil {
			name := strings.TrimSpace(*request.Name)
			if err := validateUnifiedVideoMaterialGroupName(name); err != nil {
				return turboVideoCompatibleMaterialError(invalidUnifiedVideoMaterialRequest(err))
			}
			update.Name = &name
		}
		if request.Description != nil {
			description := strings.TrimSpace(*request.Description)
			if utf8.RuneCountInString(description) > 300 {
				return turboVideoCompatibleMaterialError(invalidUnifiedVideoMaterialRequest(fmt.Errorf("Description cannot exceed 300 characters")))
			}
			update.Description = &description
		}
		group, found, err := model.GetVideoAssetGroupByTokenAndPublicID(c.GetInt("token_id"), publicGroupID)
		if err != nil {
			return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "get material group failed: "+err.Error())
		}
		if !found || !isTurboVideoCompatibleMaterialProvider(group.Provider) {
			return turboVideoCompatibleMaterialError(unifiedVideoMaterialNotFound("素材组不存在或无权访问。"))
		}
		group, _, _, rebindErr := loadOrRebindTurboVideoCompatibleGroupChannel(c, group)
		if rebindErr != nil {
			return turboVideoCompatibleMaterialError(rebindErr)
		}
		update.ID = group.PublicGroupID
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
			// 专有素材接口的存量客户端只接受 200；上游 201 已在适配层完成语义转换。
			return turboVideoCompatibleJSON(http.StatusOK, turboVideoCompatibleAssetFromRecord(record)), nil
		case http.MethodGet:
			page, size, pageErr := turboVideoCompatiblePage(c)
			if pageErr != nil {
				return nil, pageErr
			}
			assets, total, err := model.ListVideoAssetsByTokenAndGroup(model.VideoAssetGroupAssetListQuery{
				TokenID: c.GetInt("token_id"), Providers: registeredVideoMaterialProviders(),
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
		if !found || !isTurboVideoCompatibleMaterialProvider(asset.Provider) {
			return turboVideoCompatibleJSON(http.StatusOK, struct{}{}), nil
		}
		if deleteErr := deleteTurboVideoCompatibleAsset(c, asset); deleteErr != nil {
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
		if !found || !isTurboVideoCompatibleMaterialProvider(asset.Provider) {
			return turboVideoCompatibleMaterialError(unifiedVideoMaterialNotFound("素材不存在或无权访问。"))
		}
		name := strings.TrimSpace(*request.Name)
		updated, updateErr := updateTurboVideoCompatibleAsset(c, asset, name)
		if updateErr != nil {
			return turboVideoCompatibleMaterialError(updateErr)
		}
		return turboVideoCompatibleJSON(http.StatusOK, turboVideoCompatibleAssetFromRecord(updated)), nil
	}
	return nil, newVideoMaterialProxyError(http.StatusMethodNotAllowed, "material method not allowed")
}

func recreateTurboVideoCompatibleAsset(c *gin.Context, publicAssetID string) (*VideoMaterialProxyResponse, *VideoMaterialProxyError) {
	// 显式重传直接读取本地快照，不能先进入详情自愈，否则一次请求会重复创建素材。
	asset, found, err := model.GetVideoAssetByTokenAndPublicID(c.GetInt("token_id"), publicAssetID)
	if err != nil {
		return turboVideoCompatibleMaterialError(unifiedVideoMaterialStorageError("asset_get_failed", "素材查询失败，请稍后重试。", err))
	}
	if !found || !isTurboVideoCompatibleMaterialProvider(asset.Provider) || asset.Status == model.VideoAssetStatusDeleting || asset.Status == model.VideoAssetStatusDeleted {
		return turboVideoCompatibleMaterialError(unifiedVideoMaterialNotFound("素材不存在或无权访问。"))
	}
	var group *model.VideoAssetGroup
	if asset.GroupID > 0 {
		group, found, err = model.GetVideoAssetGroupByTokenAndID(asset.TokenID, asset.GroupID)
		if err != nil {
			return turboVideoCompatibleMaterialError(unifiedVideoMaterialStorageError("asset_group_get_failed", "素材组查询失败，请稍后重试。", err))
		}
		if !found || group.Status == model.VideoAssetGroupStatusDeleting || group.Status == model.VideoAssetGroupStatusDeleted {
			return turboVideoCompatibleMaterialError(unifiedVideoMaterialNotFound("素材不存在或无权访问。"))
		}
	}
	applyUnifiedVideoMaterialBindingContext(c, asset.ChannelID, asset.Provider)
	upstreamAssetID := model.NormalizeVideoAssetID(asset.UpstreamAssetID)
	if upstreamAssetID == "" {
		return turboVideoCompatibleMaterialError(newUnifiedVideoMaterialError("asset_not_ready", "素材尚未完成处理。", http.StatusConflict, nil))
	}
	var channel *model.Channel
	var adapter videoMaterialAdapter
	var materialErr *UnifiedVideoMaterialError
	if group != nil {
		_, channel, adapter, materialErr = loadOrRebindTurboVideoCompatibleGroupChannel(c, group)
	} else {
		channel, adapter, _, materialErr = selectUnifiedVideoMaterialChannel(c, "")
	}
	if materialErr != nil {
		return turboVideoCompatibleMaterialError(materialErr)
	}
	bindings := map[string]string{asset.PublicAssetID: upstreamAssetID}
	repaired, repairErr := RepairUnifiedVideoAssets(
		c.Request.Context(), asset.TokenID, channel.Id, adapter.Provider(),
		bindings, bindings, c.GetString(common.RequestIdKey),
	)
	if repairErr != nil {
		return turboVideoCompatibleMaterialError(repairErr)
	}
	if !repaired {
		return turboVideoCompatibleMaterialError(newUnifiedVideoMaterialError("asset_repair_in_progress", "素材正在恢复，请稍后重试。", http.StatusConflict, nil))
	}
	refreshed, getErr := getTurboVideoCompatibleAsset(c, asset.PublicAssetID)
	if getErr != nil {
		return turboVideoCompatibleMaterialError(getErr)
	}
	return turboVideoCompatibleJSON(http.StatusOK, turboVideoCompatibleAssetFromRecord(refreshed)), nil
}

func updateTurboVideoCompatibleAsset(c *gin.Context, asset *model.VideoAsset, name string) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
	if asset == nil || !isTurboVideoCompatibleMaterialProvider(asset.Provider) {
		return nil, unifiedVideoMaterialNotFound("素材不存在或无权访问。")
	}
	if err := validateUnifiedVideoMaterialName(name); err != nil {
		return nil, invalidUnifiedVideoMaterialRequest(err)
	}
	if asset.Status == model.VideoAssetStatusRepairing {
		return nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "素材正在恢复，暂时无法更新。", http.StatusConflict, nil)
	}

	updateUpstream, capabilityErr := canUpdateVideoMaterialAsset(videoMaterialAdapterForProvider(asset.Provider), asset)
	if capabilityErr != nil {
		return nil, unifiedVideoMaterialStorageError("asset_update_failed", "素材更新失败，请稍后重试。", capabilityErr)
	}
	if updateUpstream {
		channel, adapter, channelErr := loadBoundUnifiedVideoMaterialChannel(c, asset.ChannelID, asset.Provider)
		if channelErr == nil {
			updater, ok := adapter.(videoMaterialAssetUpdater)
			if !ok {
				return nil, unifiedVideoMaterialUpstreamError("asset_update_failed", "素材更新失败，请稍后重试。", &videoMaterialAdapterError{Cause: fmt.Errorf("material adapter update capability changed")})
			}
			if adapterErr := updater.UpdateAsset(c.Request.Context(), channel, asset.UpstreamAssetID, name); adapterErr != nil {
				return nil, unifiedVideoMaterialUpstreamError("asset_update_failed", "素材更新失败，请稍后重试。", adapterErr)
			}
		}
	}
	updated, err := model.UpdateVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID, model.VideoAssetUpdate{
		DisplayName: common.GetPointer(name), RequireStatus: common.GetPointer(asset.Status),
	})
	if err != nil || !updated {
		if err == nil {
			err = fmt.Errorf("asset update was not applied")
		}
		return nil, unifiedVideoMaterialStorageError("asset_state_save_failed", "素材状态保存失败，请联系平台运营。", err)
	}
	asset.DisplayName = name
	var group *model.VideoAssetGroup
	if asset.GroupID > 0 {
		group, _, err = model.GetVideoAssetGroupByTokenAndID(asset.TokenID, asset.GroupID)
		if err != nil {
			return nil, unifiedVideoMaterialStorageError("asset_get_failed", "素材查询失败，请稍后重试。", err)
		}
	}
	return &UnifiedVideoAssetRecord{Asset: asset, Group: group}, nil
}

func deleteTurboVideoCompatibleAsset(c *gin.Context, asset *model.VideoAsset) *UnifiedVideoMaterialError {
	if asset == nil || !isTurboVideoCompatibleMaterialProvider(asset.Provider) {
		return nil
	}
	return DeleteUnifiedVideoAsset(c, asset.PublicAssetID, asset.ProjectName)
}

func deleteTurboVideoCompatibleGroup(c *gin.Context, group *model.VideoAssetGroup) *UnifiedVideoMaterialError {
	if group == nil || !isTurboVideoCompatibleMaterialProvider(group.Provider) {
		return nil
	}
	return DeleteUnifiedVideoAssetGroup(c, group.PublicGroupID, group.ProjectName)
}

func getTurboVideoCompatibleGroup(c *gin.Context, publicGroupID string) (*model.VideoAssetGroup, *UnifiedVideoMaterialError) {
	group, found, err := model.GetVideoAssetGroupByTokenAndPublicID(c.GetInt("token_id"), publicGroupID)
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_group_get_failed", "素材组查询失败，请稍后重试。", err)
	}
	if !found || !isTurboVideoCompatibleMaterialProvider(group.Provider) || group.Status == model.VideoAssetGroupStatusDeleting || group.Status == model.VideoAssetGroupStatusDeleted {
		return nil, unifiedVideoMaterialNotFound("素材组不存在或无权访问。")
	}
	applyUnifiedVideoMaterialBindingContext(c, group.ChannelID, group.Provider)
	return group, nil
}

func getTurboVideoCompatibleAsset(c *gin.Context, publicAssetID string) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
	asset, found, err := model.GetVideoAssetByTokenAndPublicID(c.GetInt("token_id"), publicAssetID)
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_get_failed", "素材查询失败，请稍后重试。", err)
	}
	if !found || !isTurboVideoCompatibleMaterialProvider(asset.Provider) {
		return nil, unifiedVideoMaterialNotFound("素材不存在或无权访问。")
	}
	applyUnifiedVideoMaterialBindingContext(c, asset.ChannelID, asset.Provider)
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
