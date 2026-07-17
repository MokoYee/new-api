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

	strictVVDanceAssets, err := requireVVDanceAssetMapping(c, info.OriginModelName)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "resolve_video_assets_failed", http.StatusInternalServerError)
	}
	rewrites := make([]videoAssetRewrite, 0)
	if err := rewriteVideoAssetValue(c.GetInt("id"), c.GetInt("token_id"), strictVVDanceAssets, &payload, &rewrites); err != nil {
		return service.TaskErrorWrapperLocal(err, "resolve_video_assets_failed", http.StatusBadRequest)
	}
	if len(rewrites) == 0 {
		resetVideoAssetRequestBody(c, storage)
		return nil
	}
	for _, rewrite := range rewrites {
		if !strings.EqualFold(strings.TrimSpace(rewrite.Asset.Status), "completed") {
			return service.TaskErrorWrapperLocal(fmt.Errorf("asset %s is not completed", rewrite.Asset.PublicAssetID), "asset_not_ready", http.StatusConflict)
		}
	}

	channelID := rewrites[0].Asset.ChannelID
	for _, rewrite := range rewrites[1:] {
		if rewrite.Asset.ChannelID != channelID {
			return service.TaskErrorWrapperLocal(fmt.Errorf("assets belong to different channels"), "assets_channel_mismatch", http.StatusBadRequest)
		}
	}

	channel, err := model.GetChannelById(channelID, true)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "asset_channel_not_found", http.StatusConflict)
	}
	if channel.Status != common.ChannelStatusEnabled {
		return service.TaskErrorWrapperLocal(fmt.Errorf("asset channel is currently unavailable"), "asset_channel_unavailable", http.StatusConflict)
	}
	allowedGroup := videoAssetAllowedGroup(c, info.OriginModelName, channel.Id)
	if allowedGroup == "" {
		return service.TaskErrorWrapperLocal(fmt.Errorf("asset channel is not available for this token/group"), "asset_channel_forbidden", http.StatusForbidden)
	}
	if !service.TokenCanUseModel(c, info.OriginModelName) {
		return service.TaskErrorWrapperLocal(fmt.Errorf("token is not allowed to use model %s", info.OriginModelName), "model_forbidden", http.StatusForbidden)
	}

	updated, err := common.Marshal(payload)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "marshal_rewritten_video_asset_body_failed", http.StatusInternalServerError)
	}
	if err := replaceVideoAssetRequestBody(c, updated); err != nil {
		return service.TaskErrorWrapperLocal(err, "replace_request_body_failed", http.StatusInternalServerError)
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
					typed[key] = asset.UpstreamAssetURL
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
					typed[i] = asset.UpstreamAssetURL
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

func getVideoAssetForToken(userID, tokenID int, assetID string, strict bool) (*model.VideoAsset, bool, error) {
	asset, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, assetID)
	if err != nil || found {
		return asset, found, err
	}
	if strict {
		return nil, false, nil
	}
	return model.GetVideoAssetByPublicID(userID, assetID)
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
	c.Set(common.KeyBodyStorage, storage)
	c.Set(common.KeyRequestBody, body)
	resetVideoAssetRequestBody(c, storage)
	c.Request.ContentLength = int64(len(body))
	return nil
}

func resetVideoAssetRequestBody(c *gin.Context, storage common.BodyStorage) {
	_, _ = storage.Seek(0, io.SeekStart)
	c.Request.Body = io.NopCloser(storage)
}
