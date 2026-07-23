package controller

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type videoAssetRewrite struct {
	Asset *model.VideoAsset
}

func resolveVideoAssetsForTask(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	if c.Request.Method != http.MethodPost || !strings.HasPrefix(c.Request.Header.Get("Content-Type"), "application/json") {
		return nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "read_request_body_failed", http.StatusBadRequest)
	}
	body, err := storage.Bytes()
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "read_request_body_failed", http.StatusBadRequest)
	}

	var payload any
	if err := common.Unmarshal(body, &payload); err != nil {
		resetVideoAssetRequestBody(c, storage)
		return nil
	}

	officialVideoTask := relayconstant.IsOfficialVideoTaskCollectionPath(c.Request.URL.Path)
	strictAssetMapping := officialVideoTask
	if !strictAssetMapping {
		strictAssetMapping, err = requireVVDanceAssetMapping(c, info.OriginModelName)
		if err != nil {
			return service.TaskErrorWrapperLocal(err, "resolve_video_assets_failed", http.StatusInternalServerError)
		}
	}
	rewrites := make([]videoAssetRewrite, 0)
	if err := rewriteVideoAssetValue(c.GetInt("id"), c.GetInt("token_id"), strictAssetMapping, &payload, &rewrites); err != nil {
		return service.TaskErrorWrapperLocal(err, "resolve_video_assets_failed", http.StatusBadRequest)
	}
	if len(rewrites) == 0 {
		resetVideoAssetRequestBody(c, storage)
		return nil
	}
	repairBindings := make(map[string]string)
	for _, rewrite := range rewrites {
		status := strings.TrimSpace(rewrite.Asset.Status)
		if !strings.EqualFold(status, model.VideoAssetStatusCompleted) {
			if officialVideoTask &&
				(strings.EqualFold(status, model.VideoAssetStatusRepairFailed) || strings.EqualFold(status, model.VideoAssetStatusRepairUnknown)) {
				return service.TaskErrorWrapperLocal(fmt.Errorf("asset must be uploaded again"), "asset_reupload_required", http.StatusConflict)
			}
			if rewrite.Asset.Provider == model.VideoAssetProviderTurboVideo &&
				strings.EqualFold(status, model.VideoAssetStatusStale) {
				continue
			}
			if officialVideoTask &&
				strings.EqualFold(status, model.VideoAssetStatusRepairing) &&
				rewrite.Asset.RepairLeaseUntil <= common.GetTimestamp() {
				repairBindings[rewrite.Asset.PublicAssetID] = rewrite.Asset.UpstreamAssetID
				continue
			}
			return service.TaskErrorWrapperLocal(fmt.Errorf("asset %s is not completed", rewrite.Asset.PublicAssetID), "asset_not_ready", http.StatusConflict)
		}
	}

	sourceChannelID := rewrites[0].Asset.ChannelID
	sourceProvider := rewrites[0].Asset.Provider
	sameSourceBinding := true
	for _, rewrite := range rewrites[1:] {
		if rewrite.Asset.ChannelID != sourceChannelID || rewrite.Asset.Provider != sourceProvider {
			sameSourceBinding = false
			break
		}
	}

	var channel *model.Channel
	provider := sourceProvider
	allowedGroup := ""
	var sourceBindingErr *dto.TaskError
	if sameSourceBinding {
		channel, err = model.GetChannelById(sourceChannelID, true)
		switch {
		case err != nil:
			sourceBindingErr = service.TaskErrorWrapperLocal(err, "asset_channel_not_found", http.StatusConflict)
			channel = nil
		case channel.Status != common.ChannelStatusEnabled:
			sourceBindingErr = service.TaskErrorWrapperLocal(fmt.Errorf("asset channel is currently unavailable"), "asset_channel_unavailable", http.StatusConflict)
			channel = nil
		default:
			providerChanged := (sourceProvider == model.VideoAssetProviderTurboVideo && channel.Type != constant.ChannelTypeTurboVideo) ||
				(sourceProvider == model.VideoAssetProviderVVDance && channel.Type != constant.ChannelTypeVVDance)
			if channel.ChannelInfo.IsMultiKey || providerChanged {
				sourceBindingErr = service.TaskErrorWrapperLocal(fmt.Errorf("asset channel binding has changed; please upload the asset again"), "asset_channel_unavailable", http.StatusConflict)
				channel = nil
			}
		}
		if channel != nil {
			if specificChannel, exists := c.Get(string(constant.ContextKeyTokenSpecificChannelId)); exists && strings.TrimSpace(fmt.Sprint(specificChannel)) != fmt.Sprint(sourceChannelID) {
				sourceBindingErr = service.TaskErrorWrapperLocal(fmt.Errorf("asset is no longer available for the current token; please upload it again"), "asset_channel_forbidden", http.StatusForbidden)
				channel = nil
			}
		}
		if channel != nil {
			allowedGroup = videoAssetAllowedGroup(c, info.OriginModelName, channel.Id)
			if allowedGroup == "" {
				sourceBindingErr = service.TaskErrorWrapperLocal(fmt.Errorf("asset is no longer available for the current group; please upload it again"), "asset_channel_forbidden", http.StatusForbidden)
				channel = nil
			}
		}
	} else {
		sourceBindingErr = service.TaskErrorWrapperLocal(fmt.Errorf("assets belong to different channels"), "assets_channel_mismatch", http.StatusBadRequest)
	}

	if channel == nil {
		if !officialVideoTask {
			return sourceBindingErr
		}
		selectedChannel, selectedProvider, selectedGroup, selectionErr := service.SelectUnifiedVideoTaskChannel(c, info.OriginModelName)
		if selectionErr != nil {
			if sourceBindingErr != nil && selectionErr.Code != "asset_channel_ambiguous" {
				return sourceBindingErr
			}
			return service.TaskErrorWrapperLocal(selectionErr, selectionErr.Code, selectionErr.StatusCode)
		}
		channel = selectedChannel
		provider = selectedProvider
		allowedGroup = selectedGroup
	}
	if !service.TokenCanUseModel(c, info.OriginModelName) {
		return service.TaskErrorWrapperLocal(fmt.Errorf("token is not allowed to use model %s", info.OriginModelName), "model_forbidden", http.StatusForbidden)
	}
	if len(repairBindings) > 0 {
		repaired, repairErr := service.RepairUnifiedVideoAssets(
			c.Request.Context(), c.GetInt("token_id"), channel.Id, provider,
			repairBindings, repairBindings, c.GetString(common.RequestIdKey),
		)
		if repairErr != nil {
			return service.TaskErrorWrapperLocal(repairErr, repairErr.Code, repairErr.StatusCode)
		}
		if !repaired {
			return service.TaskErrorWrapperLocal(fmt.Errorf("asset repair did not complete"), "asset_repair_in_progress", http.StatusConflict)
		}

		var refreshedPayload any
		if err := common.Unmarshal(body, &refreshedPayload); err != nil {
			return service.TaskErrorWrapperLocal(err, "resolve_video_assets_failed", http.StatusBadRequest)
		}
		refreshedRewrites := make([]videoAssetRewrite, 0, len(rewrites))
		if err := rewriteVideoAssetValue(c.GetInt("id"), c.GetInt("token_id"), strictAssetMapping, &refreshedPayload, &refreshedRewrites); err != nil {
			return service.TaskErrorWrapperLocal(err, "resolve_video_assets_failed", http.StatusBadRequest)
		}
		if len(refreshedRewrites) != len(rewrites) {
			return service.TaskErrorWrapperLocal(fmt.Errorf("asset repair mapping changed unexpectedly"), "asset_repair_state_changed", http.StatusConflict)
		}
		for _, rewrite := range refreshedRewrites {
			status := strings.TrimSpace(rewrite.Asset.Status)
			if !strings.EqualFold(status, model.VideoAssetStatusCompleted) && !(rewrite.Asset.Provider == model.VideoAssetProviderTurboVideo && strings.EqualFold(status, model.VideoAssetStatusStale)) {
				return service.TaskErrorWrapperLocal(fmt.Errorf("asset %s is not completed", rewrite.Asset.PublicAssetID), "asset_not_ready", http.StatusConflict)
			}
			_, repairedBinding := repairBindings[rewrite.Asset.PublicAssetID]
			if repairedBinding && (rewrite.Asset.ChannelID != channel.Id || rewrite.Asset.Provider != provider) {
				return service.TaskErrorWrapperLocal(fmt.Errorf("asset binding changed during repair"), "asset_repair_state_changed", http.StatusConflict)
			}
		}
		payload = refreshedPayload
		rewrites = refreshedRewrites
	}

	updated, err := common.Marshal(payload)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "marshal_rewritten_video_asset_body_failed", http.StatusInternalServerError)
	}
	if err := replaceVideoAssetRequestBody(c, updated); err != nil {
		return service.TaskErrorWrapperLocal(err, "replace_request_body_failed", http.StatusInternalServerError)
	}
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}
	repairEnabled := officialVideoTask || provider == model.VideoAssetProviderTurboVideo
	if repairEnabled {
		originalBody, bindings := buildVideoAssetRepairContext(body, rewrites)
		info.TaskRelayInfo.VideoAssetRepairOriginalBody = originalBody
		info.TaskRelayInfo.VideoAssetRepairBindings = bindings
		info.TaskRelayInfo.VideoAssetRepairTargetChannel = channel.Id
		info.TaskRelayInfo.VideoAssetRepairTargetProvider = provider
	} else {
		info.TaskRelayInfo.VideoAssetRepairOriginalBody = nil
		info.TaskRelayInfo.VideoAssetRepairBindings = nil
		info.TaskRelayInfo.VideoAssetRepairTargetChannel = 0
		info.TaskRelayInfo.VideoAssetRepairTargetProvider = ""
	}
	if officialVideoTask {
		info.TaskRelayInfo.TurboAssetFallbackBody = nil
		info.TaskRelayInfo.TurboAssetPublicIDs = nil
	} else {
		fallbackBody, fallbackIDs, err := buildTurboVideoAssetFallbackBody(body, rewrites)
		if err != nil {
			return service.TaskErrorWrapperLocal(err, "build_asset_fallback_failed", http.StatusInternalServerError)
		}
		info.TaskRelayInfo.TurboAssetFallbackBody = fallbackBody
		info.TaskRelayInfo.TurboAssetPublicIDs = fallbackIDs
	}

	return lockUnifiedVideoTaskChannel(c, info, channel, allowedGroup)
}

func lockUnifiedVideoTaskChannel(c *gin.Context, info *relaycommon.RelayInfo, channel *model.Channel, allowedGroup string) *dto.TaskError {
	if channel == nil {
		return service.TaskErrorWrapperLocal(fmt.Errorf("video channel is unavailable"), "video_channel_unavailable", http.StatusConflict)
	}
	if common.GetContextKeyString(c, constant.ContextKeyUsingGroup) == "auto" && allowedGroup != "" {
		common.SetContextKey(c, constant.ContextKeyAutoGroup, allowedGroup)
	}
	if setupErr := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName); setupErr != nil {
		return service.TaskErrorWrapperLocal(setupErr.Err, "setup_asset_channel_failed", http.StatusInternalServerError)
	}
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}
	info.LockedChannel = channel
	info.ChannelMeta = nil
	return nil
}

func buildVideoAssetRepairContext(body []byte, rewrites []videoAssetRewrite) ([]byte, map[string]string) {
	bindings := make(map[string]string)
	replacements := make(map[string]string)
	for _, rewrite := range rewrites {
		asset := rewrite.Asset
		if asset == nil {
			return nil, nil
		}
		publicAssetID := model.NormalizeVideoAssetID(asset.PublicAssetID)
		upstreamAssetID := model.NormalizeVideoAssetID(asset.UpstreamAssetID)
		if publicAssetID == "" || upstreamAssetID == "" {
			return nil, nil
		}
		bindings[publicAssetID] = upstreamAssetID
		publicAssetURL := model.VideoAssetURLPrefix + publicAssetID
		replacements[publicAssetURL] = publicAssetURL
		replacements[model.VideoAssetURLPrefix+upstreamAssetID] = publicAssetURL
	}
	if len(bindings) == 0 {
		return nil, nil
	}
	var payload any
	if err := common.Unmarshal(body, &payload); err != nil {
		return nil, nil
	}
	rewriteTurboVideoAssetFallbackValues(&payload, replacements)
	canonicalBody, err := common.Marshal(payload)
	if err != nil {
		return nil, nil
	}
	return canonicalBody, bindings
}

func buildTurboVideoAssetFallbackBody(body []byte, rewrites []videoAssetRewrite) ([]byte, []string, error) {
	replacements := make(map[string]string)
	publicIDs := make([]string, 0)
	hasSourceFallback := false
	for _, rewrite := range rewrites {
		asset := rewrite.Asset
		if asset == nil {
			continue
		}
		replacement := videoAssetUpstreamURL(asset)
		if replacement == "" {
			continue
		}
		if asset.Provider == model.VideoAssetProviderTurboVideo {
			if sourceURL := firstVideoAssetSourceURL(asset.SourceURL); sourceURL != "" {
				replacement = sourceURL
				hasSourceFallback = true
				publicIDs = append(publicIDs, asset.PublicAssetID)
			}
		}
		replacements[asset.PublicAssetURL()] = replacement
	}
	if !hasSourceFallback {
		return nil, nil, nil
	}
	var payload any
	if err := common.Unmarshal(body, &payload); err != nil {
		return nil, nil, err
	}
	rewriteTurboVideoAssetFallbackValues(&payload, replacements)
	updated, err := common.Marshal(payload)
	if err != nil {
		return nil, nil, err
	}
	return updated, publicIDs, nil
}

func rewriteTurboVideoAssetFallbackValues(value *any, replacements map[string]string) {
	switch typed := (*value).(type) {
	case map[string]any:
		for key, child := range typed {
			if str, ok := child.(string); ok {
				if replacement, found := replacements[strings.TrimSpace(str)]; found {
					typed[key] = replacement
					continue
				}
			}
			childValue := child
			rewriteTurboVideoAssetFallbackValues(&childValue, replacements)
			typed[key] = childValue
		}
	case []any:
		for index, child := range typed {
			if str, ok := child.(string); ok {
				if replacement, found := replacements[strings.TrimSpace(str)]; found {
					typed[index] = replacement
					continue
				}
			}
			childValue := child
			rewriteTurboVideoAssetFallbackValues(&childValue, replacements)
			typed[index] = childValue
		}
	}
}

func firstVideoAssetSourceURL(sourceURLs string) string {
	for _, sourceURL := range strings.Split(sourceURLs, "\n") {
		if sourceURL = strings.TrimSpace(sourceURL); sourceURL != "" {
			return sourceURL
		}
	}
	return ""
}

func rewriteVideoAssetValue(userID, tokenID int, strict bool, value *any, rewrites *[]videoAssetRewrite) error {
	switch typed := (*value).(type) {
	case map[string]any:
		for key, child := range typed {
			if str, ok := child.(string); ok && strings.HasPrefix(strings.TrimSpace(str), model.VideoAssetURLPrefix) {
				asset, found, err := getVideoAssetForToken(userID, tokenID, str, strict)
				if err != nil {
					return err
				}
				if found {
					typed[key] = videoAssetUpstreamURL(asset)
					*rewrites = append(*rewrites, videoAssetRewrite{Asset: asset})
					continue
				}
				if strict {
					return fmt.Errorf("asset does not exist or is not accessible")
				}
			}
			childAny := child
			if err := rewriteVideoAssetValue(userID, tokenID, strict, &childAny, rewrites); err != nil {
				return err
			}
			typed[key] = childAny
		}
	case []any:
		for i, child := range typed {
			if str, ok := child.(string); ok && strings.HasPrefix(strings.TrimSpace(str), model.VideoAssetURLPrefix) {
				asset, found, err := getVideoAssetForToken(userID, tokenID, str, strict)
				if err != nil {
					return err
				}
				if found {
					typed[i] = videoAssetUpstreamURL(asset)
					*rewrites = append(*rewrites, videoAssetRewrite{Asset: asset})
					continue
				}
				if strict {
					return fmt.Errorf("asset does not exist or is not accessible")
				}
			}
			childAny := child
			if err := rewriteVideoAssetValue(userID, tokenID, strict, &childAny, rewrites); err != nil {
				return err
			}
			typed[i] = childAny
		}
	}
	return nil
}

func videoAssetUpstreamURL(asset *model.VideoAsset) string {
	if asset == nil {
		return ""
	}
	if asset.Provider == model.VideoAssetProviderTurboVideo {
		if upstreamAssetID := model.NormalizeVideoAssetID(asset.UpstreamAssetID); upstreamAssetID != "" {
			return model.VideoAssetURLPrefix + upstreamAssetID
		}
	}
	return strings.TrimSpace(asset.UpstreamAssetURL)
}

func getVideoAssetForToken(userID, tokenID int, assetID string, strict bool) (*model.VideoAsset, bool, error) {
	asset, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, assetID)
	if err != nil || found {
		return asset, found, err
	}
	if strict {
		return model.GetUniqueTurboVideoAssetByTokenAndUpstreamID(tokenID, assetID)
	}
	asset, found, err = model.GetVideoAssetByPublicID(userID, assetID)
	if err != nil || !found {
		return asset, found, err
	}
	// TurboVideo、VVDance 都是有状态素材渠道，即使素材未归组也必须以 Token 为权限边界。
	// 仅历史其它适配器保留用户级兼容。
	if asset.GroupID > 0 || asset.Provider == model.VideoAssetProviderTurboVideo || asset.Provider == model.VideoAssetProviderVVDance {
		return nil, false, nil
	}
	return asset, true, nil
}

func requireVVDanceAssetMapping(c *gin.Context, modelName string) (bool, error) {
	groups := []string{common.GetContextKeyString(c, constant.ContextKeyUsingGroup)}
	if groups[0] == "" {
		groups[0] = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	}
	if groups[0] == "auto" {
		groups = service.GetUserAutoGroup(common.GetContextKeyString(c, constant.ContextKeyUserGroup))
	}
	for _, group := range groups {
		required, err := model.HasEnabledChannelTypeForGroupModel(group, modelName, constant.ChannelTypeVVDance)
		if err != nil {
			return false, err
		}
		if required {
			return true, nil
		}
	}
	return false, nil
}

func videoAssetAllowedGroup(c *gin.Context, modelName string, channelID int) string {
	usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if usingGroup == "" {
		usingGroup = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	}
	if usingGroup == "auto" {
		userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
		for _, group := range service.GetUserAutoGroup(userGroup) {
			if model.IsChannelEnabledForGroupModel(group, modelName, channelID) {
				return group
			}
		}
		return ""
	}
	if model.IsChannelEnabledForGroupModel(usingGroup, modelName, channelID) {
		return usingGroup
	}
	return ""
}

func replaceVideoAssetRequestBody(c *gin.Context, body []byte) error {
	storage, err := common.CreateBodyStorage(body)
	if err != nil {
		return err
	}
	var previous common.BodyStorage
	if cached, exists := c.Get(common.KeyBodyStorage); exists {
		previous, _ = cached.(common.BodyStorage)
	}
	c.Set(common.KeyBodyStorage, storage)
	c.Set(common.KeyRequestBody, body)
	resetVideoAssetRequestBody(c, storage)
	c.Request.ContentLength = int64(len(body))
	if previous != nil {
		_ = previous.Close()
	}
	return nil
}

func resetVideoAssetRequestBody(c *gin.Context, storage common.BodyStorage) {
	_, _ = storage.Seek(0, io.SeekStart)
	c.Request.Body = io.NopCloser(storage)
}
