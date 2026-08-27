package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
)

const (
	UnifiedVideoMaterialVersion       = "2024-01-01"
	videoMaterialDefaultPage          = 1
	videoMaterialDefaultSize          = 10
	videoMaterialMaxPageSize          = 100
	videoMaterialMaxFilterItems       = 100
	videoMaterialIdempotencyHeader    = "Idempotency-Key"
	videoMaterialOperationCreateGroup = "CreateAssetGroup"
	videoMaterialOperationCreateAsset = "CreateAsset"

	videoMaterialIdempotencyResultConflict   = "conflict"
	videoMaterialIdempotencyResultFailed     = "failed"
	videoMaterialIdempotencyResultInProgress = "in_progress"
	videoMaterialIdempotencyResultInvalid    = "invalid"
	videoMaterialIdempotencyResultReplayed   = "replayed"
)

type UnifiedVideoMaterialError struct {
	Code       string
	Message    string
	StatusCode int
	Cause      error
	arkCode    string
}

func (e *UnifiedVideoMaterialError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// ClientStatusCode 仅对真实上游错误应用渠道状态码映射，避免内部故障被误分类。
func (e *UnifiedVideoMaterialError) ClientStatusCode(statusCodeMapping string) int {
	if e == nil {
		return http.StatusInternalServerError
	}
	statusCode := e.StatusCode
	if statusCode == 0 {
		statusCode = http.StatusInternalServerError
	}
	var adapterErr *videoMaterialAdapterError
	if !errors.As(e.Cause, &adapterErr) {
		return statusCode
	}
	errorSignature := strings.TrimSpace(e.Code + " " + e.Message)
	return mappedStatusCode(statusCode, errorSignature, statusCodeMapping)
}

// InternalCause 仅返回需要额外记录的平台内部根因。
// 客户输入错误已在客户端响应日志中体现；适配器错误已由 material_upstream_response 记录。
func (e *UnifiedVideoMaterialError) InternalCause() error {
	if e == nil || e.Cause == nil || e.Code == "invalid_request" || e.Code == "missing_parameter" {
		return nil
	}
	var adapterErr *videoMaterialAdapterError
	if errors.As(e.Cause, &adapterErr) {
		return nil
	}
	return e.Cause
}

// ArkErrorCode 返回统一 Ark Action 协议已确认的公开错误码提示。
// Service 内部错误码保持稳定，避免复用该 Service 的旧兼容接口被 Ark 契约反向污染。
func (e *UnifiedVideoMaterialError) ArkErrorCode() string {
	if e == nil {
		return ""
	}
	return e.arkCode
}

// IsUpstreamError 标识错误是否来自素材适配器的真实上游响应或调用结果。
func (e *UnifiedVideoMaterialError) IsUpstreamError() bool {
	if e == nil {
		return false
	}
	var adapterErr *videoMaterialAdapterError
	return errors.As(e.Cause, &adapterErr)
}

// HasStructuredUpstreamError 仅在上游同时给出公开 Code 和 Message 时返回 true。
// 缺少任一字段时不能把平台兜底码伪装成上游契约。
func (e *UnifiedVideoMaterialError) HasStructuredUpstreamError() bool {
	if e == nil {
		return false
	}
	var adapterErr *videoMaterialAdapterError
	if !errors.As(e.Cause, &adapterErr) || adapterErr == nil {
		return false
	}
	return strings.TrimSpace(adapterErr.UpstreamCode) != "" && strings.TrimSpace(adapterErr.UpstreamMessage) != ""
}

type UnifiedVideoAssetRecord struct {
	Asset *model.VideoAsset
	Group *model.VideoAssetGroup
}

// UnifiedVideoMaterialIdempotencyLogInfo 只保存幂等命中的公开资源信息，供请求关联日志定位历史请求。
type UnifiedVideoMaterialIdempotencyLogInfo struct {
	Result                string
	ExistingPublicAssetID string
	ExistingPublicGroupID string
	ExistingStatus        string
	ExistingCreatedAt     int64
}

type unifiedVideoAssetCreatePolicy struct {
	requiredProvider           string
	allowCompatibleGroupRebind bool
	allowGroupProviderSwitch   bool
	requirePositiveUserQuota   bool
	enforceUserCreateRateLimit bool
	preserveUpstreamError      bool
}

func unifiedVideoMaterialIdempotency(c *gin.Context, operation string, payload any) (*string, string, *UnifiedVideoMaterialError) {
	values := c.Request.Header.Values(videoMaterialIdempotencyHeader)
	if len(values) == 0 {
		return nil, "", nil
	}
	if len(values) != 1 {
		return nil, "", invalidUnifiedVideoMaterialRequest(fmt.Errorf("Idempotency-Key must be provided exactly once"))
	}
	key := strings.TrimSpace(values[0])
	if key == "" || len(key) > model.VideoMaterialIdempotencyKeyMaxLength || strings.IndexFunc(key, unicode.IsControl) >= 0 {
		return nil, "", invalidUnifiedVideoMaterialRequest(fmt.Errorf("Idempotency-Key must contain 1 to %d non-control characters", model.VideoMaterialIdempotencyKeyMaxLength))
	}
	normalizedPayload, err := common.Marshal(payload)
	if err != nil {
		return nil, "", unifiedVideoMaterialStorageError("idempotency_fingerprint_failed", "The idempotent request could not be processed. Please try again later.", err)
	}
	fingerprintInput := make([]byte, 0, len(operation)+1+len(normalizedPayload))
	fingerprintInput = append(fingerprintInput, operation...)
	fingerprintInput = append(fingerprintInput, 0)
	fingerprintInput = append(fingerprintInput, normalizedPayload...)
	digest := sha256.Sum256(fingerprintInput)
	return &key, hex.EncodeToString(digest[:]), nil
}

func recordUnifiedVideoMaterialIdempotencyResult(
	c *gin.Context,
	result string,
	asset *model.VideoAsset,
	group *model.VideoAssetGroup,
) {
	info := UnifiedVideoMaterialIdempotencyLogInfo{Result: result}
	if asset != nil {
		info.ExistingPublicAssetID = asset.PublicAssetID
		info.ExistingStatus = strings.ToLower(strings.TrimSpace(asset.Status))
		info.ExistingCreatedAt = asset.CreatedAt
		if asset.DeletedAt != 0 {
			info.ExistingStatus = model.VideoAssetStatusDeleted
		}
		if group != nil && asset.GroupID == group.ID {
			info.ExistingPublicGroupID = group.PublicGroupID
		}
	} else if group != nil {
		info.ExistingPublicGroupID = group.PublicGroupID
		info.ExistingStatus = strings.ToLower(strings.TrimSpace(group.Status))
		info.ExistingCreatedAt = group.CreatedAt
		if group.DeletedAt != 0 {
			info.ExistingStatus = model.VideoAssetGroupStatusDeleted
		}
	}
	common.SetContextKey(c, constant.ContextKeyVideoMaterialIdempotencyLogInfo, info)
}

func replayUnifiedVideoAssetGroup(c *gin.Context, tokenID int, idempotencyKey *string, fingerprint string) (*model.VideoAssetGroup, bool, *UnifiedVideoMaterialError) {
	if idempotencyKey == nil {
		return nil, false, nil
	}
	group, found, err := model.GetVideoAssetGroupByTokenAndIdempotencyKey(tokenID, *idempotencyKey)
	if err != nil {
		return nil, false, unifiedVideoMaterialStorageError("asset_group_idempotency_lookup_failed", "The asset group idempotency state could not be queried. Please try again later.", err)
	}
	if !found {
		return nil, false, nil
	}
	if group.RequestFingerprint != fingerprint {
		recordUnifiedVideoMaterialIdempotencyResult(c, videoMaterialIdempotencyResultConflict, nil, group)
		return nil, true, newUnifiedVideoMaterialError("idempotency_key_conflict", "Idempotency-Key has already been used with different request parameters.", http.StatusConflict, nil)
	}
	if group.Status == model.VideoAssetGroupStatusActive && group.DeletedAt == 0 {
		recordUnifiedVideoMaterialIdempotencyResult(c, videoMaterialIdempotencyResultReplayed, nil, group)
		return group, true, nil
	}
	if group.Status == model.VideoAssetGroupStatusCreating && group.DeletedAt == 0 {
		recordUnifiedVideoMaterialIdempotencyResult(c, videoMaterialIdempotencyResultInProgress, nil, group)
		return nil, true, newUnifiedVideoMaterialError("idempotency_request_in_progress", "The idempotent request is still being processed.", http.StatusConflict, nil)
	}
	recordUnifiedVideoMaterialIdempotencyResult(c, videoMaterialIdempotencyResultFailed, nil, group)
	return nil, true, newUnifiedVideoMaterialError("idempotency_request_failed", "The previous idempotent request did not complete successfully. Use a new Idempotency-Key.", http.StatusConflict, nil)
}

func replayUnifiedVideoAsset(c *gin.Context, tokenID int, idempotencyKey *string, fingerprint string, group *model.VideoAssetGroup) (*UnifiedVideoAssetRecord, bool, *UnifiedVideoMaterialError) {
	if idempotencyKey == nil {
		return nil, false, nil
	}
	asset, found, err := model.GetVideoAssetByTokenAndIdempotencyKey(tokenID, *idempotencyKey)
	if err != nil {
		return nil, false, unifiedVideoMaterialStorageError("asset_idempotency_lookup_failed", "The asset idempotency state could not be queried. Please try again later.", err)
	}
	if !found {
		return nil, false, nil
	}
	if asset.RequestFingerprint != fingerprint {
		recordUnifiedVideoMaterialIdempotencyResult(c, videoMaterialIdempotencyResultConflict, asset, group)
		return nil, true, newUnifiedVideoMaterialError("idempotency_key_conflict", "Idempotency-Key has already been used with different request parameters.", http.StatusConflict, nil)
	}
	expectedGroupID := 0
	if group != nil {
		expectedGroupID = group.ID
	}
	if asset.GroupID != expectedGroupID {
		recordUnifiedVideoMaterialIdempotencyResult(c, videoMaterialIdempotencyResultInvalid, asset, nil)
		return nil, true, unifiedVideoMaterialStorageError("asset_idempotency_state_invalid", "The asset idempotency state is invalid. Please try again later.", fmt.Errorf("idempotent asset group binding mismatch"))
	}
	status := strings.ToLower(strings.TrimSpace(asset.Status))
	if asset.DeletedAt != 0 || status == "failed" || status == model.VideoAssetStatusRepairFailed || status == model.VideoAssetStatusRepairUnknown || status == model.VideoAssetStatusDeleting || status == model.VideoAssetStatusDeleted {
		recordUnifiedVideoMaterialIdempotencyResult(c, videoMaterialIdempotencyResultFailed, asset, group)
		return nil, true, newUnifiedVideoMaterialError("idempotency_request_failed", "The previous idempotent request did not complete successfully. Use a new Idempotency-Key.", http.StatusConflict, nil)
	}
	if status == model.VideoAssetStatusRepairing {
		recordUnifiedVideoMaterialIdempotencyResult(c, videoMaterialIdempotencyResultInProgress, asset, group)
		return nil, true, newUnifiedVideoMaterialError("idempotency_request_in_progress", "The idempotent request is still being processed.", http.StatusConflict, nil)
	}
	if strings.TrimSpace(asset.UpstreamRecordID) == "" && strings.TrimSpace(asset.UpstreamAssetID) == "" {
		recordUnifiedVideoMaterialIdempotencyResult(c, videoMaterialIdempotencyResultInProgress, asset, group)
		return nil, true, newUnifiedVideoMaterialError("idempotency_request_in_progress", "The idempotent request is still being processed.", http.StatusConflict, nil)
	}
	recordUnifiedVideoMaterialIdempotencyResult(c, videoMaterialIdempotencyResultReplayed, asset, group)
	return &UnifiedVideoAssetRecord{Asset: asset, Group: group}, true, nil
}

type unifiedVideoMaterialChannelCandidate struct {
	channel    *model.Channel
	group      string
	groupOrder int
}

func SelectUnifiedVideoMaterialChannel(c *gin.Context) (*model.Channel, videoMaterialAdapter, *UnifiedVideoMaterialError) {
	channel, adapter, _, materialErr := selectUnifiedVideoMaterialChannel(c, "", "")
	return channel, adapter, materialErr
}

// SelectUnifiedVideoTaskChannel 在现有分组配置中为跨渠道素材恢复选择唯一目标。
// 只有目标渠道同时支持请求模型时才参与候选，多个可用候选仍然拒绝，防止分组调整
// 与任务提交阶段的自动重传共同触发素材静默迁移。
func SelectUnifiedVideoTaskChannel(c *gin.Context, modelName string) (*model.Channel, string, string, *UnifiedVideoMaterialError) {
	channel, adapter, group, materialErr := selectUnifiedVideoMaterialChannel(c, strings.TrimSpace(modelName), "")
	if materialErr != nil || channel == nil || adapter == nil {
		return nil, "", "", materialErr
	}
	return channel, adapter.Provider(), group, nil
}

func selectUnifiedVideoMaterialChannel(c *gin.Context, modelName, requiredProvider string) (*model.Channel, videoMaterialAdapter, string, *UnifiedVideoMaterialError) {
	available, materialErr := selectUnifiedVideoMaterialCandidates(c, modelName, requiredProvider)
	if materialErr != nil {
		return nil, nil, "", materialErr
	}
	if len(available) > 1 {
		ids := make([]int, 0, len(available))
		for _, candidate := range available {
			ids = append(ids, candidate.channel.Id)
		}
		selectionErr := newUnifiedVideoMaterialError("asset_channel_ambiguous", "Multiple asset channels are available for the current group, so the target asset library cannot be determined.", http.StatusConflict, nil)
		logUnifiedVideoMaterialChannelSelectionFailure(c, selectionErr, ids)
		return nil, nil, "", selectionErr
	}
	candidate := available[0]
	adapter := videoMaterialAdapterForChannel(candidate.channel)
	applyUnifiedVideoMaterialChannelContext(c, candidate.channel, adapter)
	return candidate.channel, adapter, candidate.group, nil
}

// selectUnifiedVideoMaterialCreateCandidates 只服务新素材组和无组素材创建。
// 已绑定的素材组、已有素材引用和任务修复不消费此列表，避免运营切换分组时迁移存量素材。
func selectUnifiedVideoMaterialCreateCandidates(c *gin.Context, requiredProvider string) ([]*unifiedVideoMaterialChannelCandidate, *UnifiedVideoMaterialError) {
	available, materialErr := selectUnifiedVideoMaterialCandidates(c, "", requiredProvider)
	if materialErr != nil {
		return nil, materialErr
	}
	// Auto 分组必须保持用户配置顺序；只检查首个有可用渠道的分组。
	// 否则后续分组的高优先级渠道可能被提升到前面，绕过用户的分组顺序。
	activeGroupOrder := available[0].groupOrder
	activeGroupEnd := len(available)
	for index, candidate := range available {
		if candidate.groupOrder != activeGroupOrder {
			activeGroupEnd = index
			break
		}
	}
	available = available[:activeGroupEnd]

	identities := make(map[string]struct{}, len(available))
	for _, candidate := range available {
		adapter := videoMaterialAdapterForChannel(candidate.channel)
		identity, err := adapter.MaterialLibraryIdentity(candidate.channel)
		if err != nil {
			selectionErr := newUnifiedVideoMaterialError(
				"asset_channel_unavailable",
				"The asset channel for the current group is temporarily unavailable.",
				http.StatusServiceUnavailable,
				err,
			)
			logUnifiedVideoMaterialChannelSelectionFailure(c, selectionErr, []int{candidate.channel.Id})
			return nil, selectionErr
		}
		identities[identity] = struct{}{}
	}
	if len(identities) > 1 {
		ids := make([]int, 0, len(available))
		for _, candidate := range available {
			ids = append(ids, candidate.channel.Id)
		}
		selectionErr := newUnifiedVideoMaterialError(
			"asset_channel_ambiguous",
			"Multiple asset channels are available for the current group, so the target asset library cannot be determined.",
			http.StatusConflict,
			nil,
		)
		logUnifiedVideoMaterialChannelSelectionFailure(c, selectionErr, ids)
		return nil, selectionErr
	}

	// 同一物理素材库只写一次，按既有的优先级和渠道 ID 顺序持久化首选渠道。
	return available[:1], nil
}

func selectUnifiedVideoMaterialCandidates(c *gin.Context, modelName, requiredProvider string) ([]*unifiedVideoMaterialChannelCandidate, *UnifiedVideoMaterialError) {
	groups := vvdanceAssetCandidateGroups(c)
	specificChannelID, err := unifiedVideoMaterialSpecificChannelID(c)
	if err != nil {
		return nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The specified asset channel is unavailable.", http.StatusServiceUnavailable, err)
	}
	allCandidates := make(map[int]*unifiedVideoMaterialChannelCandidate)
	for groupOrder, group := range groups {
		for _, registration := range videoMaterialAdapterRegistry {
			if registration.Factory == nil {
				continue
			}
			adapter := registration.Factory()
			if adapter == nil || (requiredProvider != "" && adapter.Provider() != requiredProvider) {
				continue
			}
			channels, err := model.GetChannelsByTypeAndGroup(registration.ChannelType, group)
			if err != nil {
				return nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The asset channel for the current group is temporarily unavailable.", http.StatusServiceUnavailable, err)
			}
			for _, channel := range channels {
				if specificChannelID > 0 && channel.Id != specificChannelID {
					continue
				}
				if modelName != "" && !model.IsChannelEnabledForGroupModel(group, modelName, channel.Id) {
					continue
				}
				if existing, exists := allCandidates[channel.Id]; !exists || groupOrder < existing.groupOrder {
					allCandidates[channel.Id] = &unifiedVideoMaterialChannelCandidate{channel: channel, group: group, groupOrder: groupOrder}
				}
			}
		}
	}

	available := make([]*unifiedVideoMaterialChannelCandidate, 0, len(allCandidates))
	for _, candidate := range allCandidates {
		channel := candidate.channel
		adapter := videoMaterialAdapterForChannel(channel)
		if channel.Status != common.ChannelStatusEnabled || channel.ChannelInfo.IsMultiKey || adapter == nil {
			continue
		}
		if err := adapter.ValidateChannel(channel); err != nil {
			continue
		}
		available = append(available, candidate)
	}
	sort.SliceStable(available, func(i, j int) bool {
		if available[i].groupOrder != available[j].groupOrder {
			return available[i].groupOrder < available[j].groupOrder
		}
		leftPriority := available[i].channel.GetPriority()
		rightPriority := available[j].channel.GetPriority()
		if leftPriority != rightPriority {
			return leftPriority > rightPriority
		}
		return available[i].channel.Id < available[j].channel.Id
	})
	var selectionErr *UnifiedVideoMaterialError
	if len(allCandidates) == 0 {
		selectionErr = newUnifiedVideoMaterialError("asset_channel_not_configured", "No asset channel is configured for the current group.", http.StatusServiceUnavailable, nil)
	} else if len(available) == 0 {
		selectionErr = newUnifiedVideoMaterialError("asset_channel_unavailable", "The asset channel for the current group is temporarily unavailable.", http.StatusServiceUnavailable, nil)
	}
	if selectionErr != nil {
		ids := make([]int, 0, len(allCandidates))
		for id := range allCandidates {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		logUnifiedVideoMaterialChannelSelectionFailure(c, selectionErr, ids)
		return nil, selectionErr
	}

	sort.SliceStable(available, func(i, j int) bool {
		if available[i].groupOrder != available[j].groupOrder {
			return available[i].groupOrder < available[j].groupOrder
		}
		if available[i].channel.GetPriority() != available[j].channel.GetPriority() {
			return available[i].channel.GetPriority() > available[j].channel.GetPriority()
		}
		return available[i].channel.Id < available[j].channel.Id
	})
	return available, nil
}

func applyUnifiedVideoMaterialChannelContext(c *gin.Context, channel *model.Channel, adapter videoMaterialAdapter) {
	if c == nil || channel == nil || adapter == nil {
		return
	}
	c.Set("channel_id", channel.Id)
	c.Set("channel_name", channel.Name)
	c.Set("video_material_provider", adapter.Provider())
	common.SetContextKey(c, constant.ContextKeyChannelStatusCodeMapping, channel.GetStatusCodeMapping())
}

// applyUnifiedVideoMaterialBindingContext 先写入资源持久化的渠道绑定。
// 即使渠道已被删除或配置失效，素材操作日志仍能保留原渠道 ID 和 Provider 供管理员排查。
func applyUnifiedVideoMaterialBindingContext(c *gin.Context, channelID int, provider string) {
	if c == nil {
		return
	}
	if channelID > 0 {
		c.Set("channel_id", channelID)
	}
	if provider = strings.TrimSpace(provider); provider != "" {
		c.Set("video_material_provider", provider)
	}
}

func logUnifiedVideoMaterialChannelSelectionFailure(c *gin.Context, selectionErr *UnifiedVideoMaterialError, ids []int) {
	if c == nil || c.Request == nil || selectionErr == nil {
		return
	}
	logger.LogWarn(c.Request.Context(), fmt.Sprintf(
		"unified material channel selection failed code=%s trace_id=%s token_id=%d groups=%q candidate_ids=%v",
		selectionErr.Code, c.GetString(common.RequestIdKey), c.GetInt("token_id"), vvdanceAssetCandidateGroups(c), ids,
	))
}

func unifiedVideoMaterialSpecificChannelID(c *gin.Context) (int, error) {
	value, exists := c.Get(string(constant.ContextKeyTokenSpecificChannelId))
	if !exists || value == nil {
		return 0, nil
	}
	switch typed := value.(type) {
	case int:
		if typed > 0 {
			return typed, nil
		}
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(typed))
		if err == nil && parsed > 0 {
			return parsed, nil
		}
	}
	return 0, fmt.Errorf("specific channel id is invalid")
}

func CreateUnifiedVideoAssetGroup(c *gin.Context, req dto.VolcArkCreateAssetGroupRequest) (*model.VideoAssetGroup, *UnifiedVideoMaterialError) {
	return createUnifiedVideoAssetGroup(c, req, "")
}

// CreateTurboVideoCompatibleAssetGroup 为 Turbo 兼容门面复用统一素材组生命周期，
// 对外协议保持不变，内部使用当前分组唯一可用的统一素材渠道。
func CreateTurboVideoCompatibleAssetGroup(c *gin.Context, req dto.VolcArkCreateAssetGroupRequest) (*model.VideoAssetGroup, *UnifiedVideoMaterialError) {
	return createUnifiedVideoAssetGroup(c, req, "")
}

func createUnifiedVideoAssetGroup(c *gin.Context, req dto.VolcArkCreateAssetGroupRequest, requiredProvider string) (*model.VideoAssetGroup, *UnifiedVideoMaterialError) {
	name := strings.TrimSpace(req.Name)
	description := strings.TrimSpace(req.Description)
	groupType, err := normalizeUnifiedVideoMaterialGroupType(req.GroupType, "GroupType")
	if err != nil {
		return nil, invalidUnifiedVideoMaterialRequest(err)
	}
	projectName, err := normalizeUnifiedVideoMaterialProjectName(req.ProjectName)
	if err != nil {
		return nil, invalidUnifiedVideoMaterialRequest(err)
	}
	if err := validateUnifiedVideoMaterialGroupName(name); err != nil {
		return nil, invalidUnifiedVideoMaterialRequest(err)
	}
	if utf8.RuneCountInString(description) > 300 {
		return nil, invalidUnifiedVideoMaterialRequest(fmt.Errorf("Description cannot exceed 300 characters"))
	}
	idempotencyKey, requestFingerprint, idempotencyErr := unifiedVideoMaterialIdempotency(c, videoMaterialOperationCreateGroup, dto.VolcArkCreateAssetGroupRequest{
		Name: name, Description: description, GroupType: groupType, ProjectName: projectName,
	})
	if idempotencyErr != nil {
		return nil, idempotencyErr
	}
	if existing, replayed, replayErr := replayUnifiedVideoAssetGroup(c, c.GetInt("token_id"), idempotencyKey, requestFingerprint); replayed {
		return existing, replayErr
	}

	candidates, selectionErr := selectUnifiedVideoMaterialCreateCandidates(c, requiredProvider)
	if selectionErr != nil {
		return nil, selectionErr
	}
	selected := candidates[0]
	channel := selected.channel
	adapter := videoMaterialAdapterForChannel(channel)
	applyUnifiedVideoMaterialChannelContext(c, channel, adapter)
	group := &model.VideoAssetGroup{
		PublicGroupID:      model.NewVideoAssetGroupID(),
		UserID:             c.GetInt("id"),
		TokenID:            c.GetInt("token_id"),
		IdempotencyKey:     idempotencyKey,
		RequestFingerprint: requestFingerprint,
		ChannelID:          channel.Id,
		Provider:           adapter.Provider(),
		Name:               name,
		Description:        description,
		GroupType:          groupType,
		ProjectName:        projectName,
		Status:             model.VideoAssetGroupStatusCreating,
	}
	if err := model.InsertVideoAssetGroup(group); err != nil {
		if existing, replayed, replayErr := replayUnifiedVideoAssetGroup(c, group.TokenID, idempotencyKey, requestFingerprint); replayed {
			return existing, replayErr
		}
		return nil, newUnifiedVideoMaterialError("asset_group_create_failed", "The asset group could not be created. Please try again later.", http.StatusInternalServerError, err)
	}

	upstreamGroupID, adapterErr := adapter.CreateGroup(c.Request.Context(), channel, videoMaterialGroupInput{
		Name: name, Description: description, GroupType: groupType,
	})
	if adapterErr != nil {
		status := model.VideoAssetGroupStatusFailed
		if adapterErr.OutcomeUnknown {
			status = model.VideoAssetGroupStatusCreating
		}
		stateSaved, stateErr := model.UpdateVideoAssetGroup(group.TokenID, group.PublicGroupID, model.VideoAssetGroupUpdate{
			Status: common.GetPointer(status),
			Error:  common.GetPointer(adapterErr.Error()),
		})
		if stateErr != nil || !stateSaved {
			if stateErr == nil {
				stateErr = fmt.Errorf("asset group failure state was not saved")
			}
			return nil, unifiedVideoMaterialStorageError("asset_group_state_save_failed", "The asset group state could not be saved. Please try again later.", fmt.Errorf("save state after upstream create failure: %w", stateErr))
		}
		code := "asset_group_create_failed"
		message := "The asset group could not be created. Please try again later."
		if adapterErr.OutcomeUnknown {
			code = "asset_group_create_result_unknown"
			message = "The asset group creation result is unknown. Please do not retry immediately."
		}
		return nil, unifiedVideoMaterialUpstreamError(code, message, adapterErr)
	}
	groupUpdate := model.VideoAssetGroupUpdate{
		UpstreamGroupID: common.GetPointer(upstreamGroupID),
		Status:          common.GetPointer(model.VideoAssetGroupStatusActive),
		Error:           common.GetPointer(""),
		RequireStatus:   common.GetPointer(model.VideoAssetGroupStatusCreating),
	}
	if useUpstreamVideoMaterialPublicIDsForArk(c, adapter) {
		groupUpdate.PublicGroupID = common.GetPointer(strings.TrimSpace(upstreamGroupID))
	}
	updated, err := model.UpdateVideoAssetGroup(group.TokenID, group.PublicGroupID, groupUpdate)
	if err != nil || !updated {
		if err == nil {
			err = fmt.Errorf("asset group create state transition was not applied")
		}
		return nil, newUnifiedVideoMaterialError("asset_group_state_save_failed", "The asset group state could not be saved. Please try again later.", http.StatusInternalServerError, err)
	}
	group.UpstreamGroupID = upstreamGroupID
	if groupUpdate.PublicGroupID != nil {
		group.PublicGroupID = *groupUpdate.PublicGroupID
	}
	group.Status = model.VideoAssetGroupStatusActive
	group.Error = ""
	return group, nil
}

func ListUnifiedVideoAssetGroups(c *gin.Context, req dto.VolcArkListAssetGroupsRequest) ([]*model.VideoAssetGroup, int64, int, int, *UnifiedVideoMaterialError) {
	page, pageSize, err := normalizeUnifiedVideoMaterialPage(req.PageNumber, req.PageSize)
	if err != nil {
		return nil, 0, 0, 0, invalidUnifiedVideoMaterialRequest(err)
	}
	if err := validateUnifiedVideoMaterialSort(req.SortBy, req.SortOrder, false); err != nil {
		return nil, 0, 0, 0, invalidUnifiedVideoMaterialRequest(err)
	}
	if name := strings.TrimSpace(req.Filter.Name); name != "" {
		if err := validateUnifiedVideoMaterialGroupName(name); err != nil {
			return nil, 0, 0, 0, invalidUnifiedVideoMaterialRequest(err)
		}
	}
	projectName, err := normalizeUnifiedVideoMaterialProjectName(req.ProjectName)
	if err != nil {
		return nil, 0, 0, 0, invalidUnifiedVideoMaterialRequest(err)
	}
	ids, err := normalizeUnifiedVideoMaterialIDs(req.Filter.GroupIDs, "Filter.GroupIds")
	if err != nil {
		return nil, 0, 0, 0, invalidUnifiedVideoMaterialRequest(err)
	}
	if len(ids) > 0 {
		_, owned, lookupErr := model.ListVideoAssetGroups(model.VideoAssetGroupListQuery{
			TokenID: c.GetInt("token_id"), PublicGroupIDs: ids, ProjectName: projectName,
			Status: model.VideoAssetGroupStatusActive, Limit: len(ids),
		})
		if lookupErr != nil {
			return nil, 0, 0, 0, unifiedVideoMaterialStorageError("asset_group_list_failed", "The asset group list could not be queried. Please try again later.", lookupErr)
		}
		if owned != int64(len(ids)) {
			return nil, 0, 0, 0, unifiedVideoMaterialGroupNotFound("One or more asset groups do not exist or are not accessible.")
		}
	}
	groupType, err := normalizeUnifiedVideoMaterialGroupFilterType(req.Filter.GroupType, "Filter.GroupType")
	if err != nil {
		return nil, 0, 0, 0, invalidUnifiedVideoMaterialRequest(err)
	}
	groups, total, queryErr := model.ListVideoAssetGroups(model.VideoAssetGroupListQuery{
		TokenID:        c.GetInt("token_id"),
		PublicGroupIDs: ids,
		ProjectName:    projectName,
		Name:           req.Filter.Name,
		GroupType:      groupType,
		Status:         model.VideoAssetGroupStatusActive,
		SortBy:         req.SortBy,
		SortOrder:      req.SortOrder,
		Offset:         (page - 1) * pageSize,
		Limit:          pageSize,
	})
	if queryErr != nil {
		return nil, 0, 0, 0, unifiedVideoMaterialStorageError("asset_group_list_failed", "The asset group list could not be queried. Please try again later.", queryErr)
	}
	return groups, total, page, pageSize, nil
}

func GetUnifiedVideoAssetGroup(c *gin.Context, publicGroupID, requestedProjectName string) (*model.VideoAssetGroup, *UnifiedVideoMaterialError) {
	if strings.TrimSpace(publicGroupID) == "" {
		return nil, missingUnifiedVideoMaterialParameter(fmt.Errorf("Id is required"))
	}
	publicGroupID, idErr := normalizeUnifiedVideoMaterialID(publicGroupID, "Id")
	if idErr != nil {
		return nil, invalidUnifiedVideoMaterialRequest(idErr)
	}
	projectName, projectErr := normalizeUnifiedVideoMaterialProjectName(requestedProjectName)
	if projectErr != nil {
		return nil, invalidUnifiedVideoMaterialRequest(projectErr)
	}
	group, found, err := model.GetVideoAssetGroupByTokenAndPublicID(c.GetInt("token_id"), publicGroupID)
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_group_get_failed", "The asset group could not be queried. Please try again later.", err)
	}
	if !found || group.ProjectName != projectName {
		return nil, unifiedVideoMaterialGroupNotFound("The asset group does not exist or is not accessible.")
	}
	applyUnifiedVideoMaterialBindingContext(c, group.ChannelID, group.Provider)
	return group, nil
}

func UpdateUnifiedVideoAssetGroup(c *gin.Context, req dto.VolcArkUpdateAssetGroupRequest) (*model.VideoAssetGroup, *UnifiedVideoMaterialError) {
	if req.Name == nil && req.Description == nil {
		return nil, invalidUnifiedVideoMaterialRequest(fmt.Errorf("Name or Description is required"))
	}
	group, groupErr := GetUnifiedVideoAssetGroup(c, req.ID, req.ProjectName)
	if groupErr != nil {
		return nil, groupErr
	}
	if group.Status != model.VideoAssetGroupStatusActive {
		return nil, newUnifiedVideoMaterialError("asset_group_not_active", "The asset group cannot be updated in its current state.", http.StatusConflict, nil)
	}
	name := group.Name
	description := group.Description
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
		if err := validateUnifiedVideoMaterialGroupName(name); err != nil {
			return nil, invalidUnifiedVideoMaterialRequest(err)
		}
	}
	if req.Description != nil {
		description = strings.TrimSpace(*req.Description)
		if utf8.RuneCountInString(description) > 300 {
			return nil, invalidUnifiedVideoMaterialRequest(fmt.Errorf("Description cannot exceed 300 characters"))
		}
	}
	if _, supportsUpstreamUpdate := videoMaterialAdapterForProvider(group.Provider).(videoMaterialGroupUpdater); supportsUpstreamUpdate && strings.TrimSpace(group.UpstreamGroupID) != "" {
		channel, adapter, channelErr := loadBoundUnifiedVideoMaterialChannel(c, group.ChannelID, group.Provider)
		if channelErr != nil {
			return nil, channelErr
		}
		updater, ok := adapter.(videoMaterialGroupUpdater)
		if !ok {
			return nil, newUnifiedVideoMaterialError(
				"asset_channel_binding_unavailable",
				"The channel bound to this material resource is unavailable. Please contact the administrator.",
				http.StatusServiceUnavailable,
				fmt.Errorf("bound video material group update capability changed"),
			)
		}
		if adapterErr := updater.UpdateGroup(c.Request.Context(), channel, group.UpstreamGroupID, videoMaterialGroupInput{
			Name: name, Description: description, GroupType: group.GroupType,
		}); adapterErr != nil {
			return nil, unifiedVideoMaterialUpstreamError("asset_group_update_failed", "The asset group could not be updated. Please try again later.", adapterErr)
		}
	}
	updated, err := model.UpdateVideoAssetGroup(group.TokenID, group.PublicGroupID, model.VideoAssetGroupUpdate{
		Name:          common.GetPointer(name),
		Description:   common.GetPointer(description),
		RequireStatus: common.GetPointer(model.VideoAssetGroupStatusActive),
	})
	if err != nil || !updated {
		if err == nil {
			err = fmt.Errorf("asset group update was not applied")
		}
		return nil, unifiedVideoMaterialStorageError("asset_group_state_save_failed", "The asset group state could not be saved. Please try again later.", err)
	}
	group.Name = name
	group.Description = description
	return group, nil
}

func DeleteUnifiedVideoAssetGroup(c *gin.Context, publicGroupID, projectName string) *UnifiedVideoMaterialError {
	group, groupErr := GetUnifiedVideoAssetGroup(c, publicGroupID, projectName)
	if groupErr != nil {
		if groupErr.StatusCode == http.StatusNotFound {
			return nil
		}
		return groupErr
	}
	if group.Status == model.VideoAssetGroupStatusDeleting {
		return newUnifiedVideoMaterialError("asset_group_delete_in_progress", "The asset group deletion result is still being confirmed.", http.StatusConflict, nil)
	}

	var channel *model.Channel
	var adapter videoMaterialAdapter
	if strings.TrimSpace(group.UpstreamGroupID) != "" {
		var channelErr *UnifiedVideoMaterialError
		channel, adapter, channelErr = loadBoundUnifiedVideoMaterialChannel(c, group.ChannelID, group.Provider)
		if channelErr != nil {
			return channelErr
		}
	}
	claimedGroup, claimed, claimErr := model.ClaimVideoAssetGroupDeletion(group.TokenID, group.PublicGroupID)
	if errors.Is(claimErr, model.ErrVideoAssetGroupNotEmpty) {
		return newUnifiedVideoMaterialError("asset_group_not_empty", "The asset group still contains assets. Delete the assets before deleting the group.", http.StatusConflict, claimErr)
	}
	if claimErr != nil {
		return unifiedVideoMaterialStorageError("asset_group_delete_failed", "The asset group could not be deleted. Please try again later.", claimErr)
	}
	if !claimed {
		if claimedGroup != nil && claimedGroup.Status == model.VideoAssetGroupStatusDeleting {
			return newUnifiedVideoMaterialError("asset_group_delete_in_progress", "The asset group deletion result is still being confirmed.", http.StatusConflict, nil)
		}
		return newUnifiedVideoMaterialError("asset_group_not_active", "The asset group cannot be deleted in its current state.", http.StatusConflict, nil)
	}
	if adapter != nil {
		if adapterErr := adapter.DeleteGroup(c.Request.Context(), channel, claimedGroup.UpstreamGroupID); adapterErr != nil {
			if adapterErr.OutcomeUnknown {
				if stateErr := model.RecordVideoAssetGroupDeleteUnknown(group.TokenID, group.PublicGroupID, adapterErr.Error()); stateErr != nil {
					return unifiedVideoMaterialStorageError("asset_group_state_save_failed", "The asset group state could not be saved. Please try again later.", fmt.Errorf("record unknown upstream delete result: %w", stateErr))
				}
				return unifiedVideoMaterialUpstreamError("asset_group_delete_result_unknown", "The asset group deletion result is unknown. Please do not create assets in this group.", adapterErr)
			}
			restored, stateErr := model.RestoreVideoAssetGroupAfterDeleteFailure(group.TokenID, group.PublicGroupID, claimedGroup.Status, adapterErr.Error())
			if stateErr != nil || !restored {
				if stateErr == nil {
					stateErr = fmt.Errorf("asset group delete state was not restored")
				}
				return unifiedVideoMaterialStorageError("asset_group_state_save_failed", "The asset group state could not be saved. Please try again later.", fmt.Errorf("restore state after upstream delete failure: %w", stateErr))
			}
			return unifiedVideoMaterialUpstreamError("asset_group_delete_failed", "The asset group could not be deleted. Please try again later.", adapterErr)
		}
	}
	deleted, completeErr := model.CompleteVideoAssetGroupDeletion(group.TokenID, group.PublicGroupID)
	if completeErr != nil || !deleted {
		if completeErr == nil {
			completeErr = fmt.Errorf("delete state transition was not applied")
		}
		return unifiedVideoMaterialStorageError("asset_group_state_save_failed", "The asset group state could not be saved. Please try again later.", completeErr)
	}
	return nil
}

// RequestUnifiedVideoAssetGroupCascadeDeletion 仅供统一 Action 接口受理异步级联删除。
// 专属兼容接口继续调用 DeleteUnifiedVideoAssetGroup，保持原有空组同步删除契约。
func RequestUnifiedVideoAssetGroupCascadeDeletion(c *gin.Context, publicGroupID, projectName string) *UnifiedVideoMaterialError {
	group, groupErr := GetUnifiedVideoAssetGroup(c, publicGroupID, projectName)
	if groupErr != nil {
		if groupErr.StatusCode == http.StatusNotFound {
			return nil
		}
		return groupErr
	}
	if group.Status == model.VideoAssetGroupStatusDeleting && group.CascadeDeleteAt > 0 {
		return nil
	}
	if group.Status != model.VideoAssetGroupStatusActive {
		return newUnifiedVideoMaterialError("asset_group_not_active", "The asset group cannot be deleted in its current state.", http.StatusConflict, nil)
	}
	if strings.TrimSpace(group.UpstreamGroupID) != "" {
		if _, _, channelErr := loadBoundUnifiedVideoMaterialChannel(c, group.ChannelID, group.Provider); channelErr != nil {
			return channelErr
		}
	}
	claimedGroup, claimed, err := model.ClaimVideoAssetGroupCascadeDeletion(
		group.TokenID,
		group.PublicGroupID,
		c.GetString(common.RequestIdKey),
	)
	if err != nil {
		return unifiedVideoMaterialStorageError("asset_group_delete_failed", "The asset group could not be deleted. Please try again later.", err)
	}
	if claimed {
		return nil
	}
	if claimedGroup == nil {
		return nil
	}
	if claimedGroup.Status == model.VideoAssetGroupStatusDeleting && claimedGroup.CascadeDeleteAt > 0 {
		return nil
	}
	return newUnifiedVideoMaterialError("asset_group_not_active", "The asset group cannot be deleted in its current state.", http.StatusConflict, nil)
}

func CreateUnifiedVideoAsset(c *gin.Context, req dto.VolcArkCreateAssetRequest) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
	return createUnifiedVideoAsset(c, req, unifiedVideoAssetCreatePolicy{
		requirePositiveUserQuota:   true,
		enforceUserCreateRateLimit: true,
		preserveUpstreamError:      true,
		allowCompatibleGroupRebind: true,
		allowGroupProviderSwitch:   true,
	})
}

// CreateTurboVideoCompatibleAsset 为 Turbo 兼容门面复用统一素材生命周期，
// 对外协议保持不变；旧素材组退出当前路由后，允许惰性换绑到唯一可用渠道。
func CreateTurboVideoCompatibleAsset(c *gin.Context, req dto.VolcArkCreateAssetRequest) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
	return createUnifiedVideoAsset(c, req, unifiedVideoAssetCreatePolicy{
		allowCompatibleGroupRebind: true,
		allowGroupProviderSwitch:   true,
	})
}

func createUnifiedVideoAsset(c *gin.Context, req dto.VolcArkCreateAssetRequest, policy unifiedVideoAssetCreatePolicy) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
	var group *model.VideoAssetGroup
	projectName, projectErr := normalizeUnifiedVideoMaterialProjectName(req.ProjectName)
	if projectErr != nil {
		return nil, invalidUnifiedVideoMaterialRequest(projectErr)
	}
	if groupID := strings.TrimSpace(req.GroupID); groupID != "" {
		var groupErr *UnifiedVideoMaterialError
		group, groupErr = GetUnifiedVideoAssetGroup(c, groupID, projectName)
		if groupErr != nil {
			return nil, groupErr
		}
		if group.Status != model.VideoAssetGroupStatusActive {
			return nil, newUnifiedVideoMaterialError("asset_group_not_active", "Assets cannot be created in the asset group's current state.", http.StatusConflict, nil)
		}
		if policy.allowCompatibleGroupRebind && !isTurboVideoCompatibleMaterialProvider(group.Provider) {
			return nil, unifiedVideoMaterialGroupNotFound("The asset group does not exist or is not accessible.")
		}
		projectName = group.ProjectName
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = videoMaterialAssetDefaultName
	}
	if err := validateUnifiedVideoMaterialName(name); err != nil {
		return nil, invalidUnifiedVideoMaterialRequest(err)
	}
	assetType, err := normalizeUnifiedVideoMaterialAssetType(req.AssetType)
	if err != nil {
		return nil, invalidUnifiedVideoMaterialRequest(err)
	}
	sourceURL, err := validateUnifiedVideoMaterialURL(req.URL)
	if err != nil {
		return nil, invalidUnifiedVideoMaterialRequest(err)
	}
	publicGroupID := ""
	if group != nil {
		publicGroupID = group.PublicGroupID
	}
	idempotencyKey, requestFingerprint, idempotencyErr := unifiedVideoMaterialIdempotency(c, videoMaterialOperationCreateAsset, dto.VolcArkCreateAssetRequest{
		GroupID: publicGroupID, Name: name, URL: sourceURL, AssetType: assetType, ProjectName: projectName,
	})
	if idempotencyErr != nil {
		return nil, idempotencyErr
	}
	if existing, replayed, replayErr := replayUnifiedVideoAsset(c, c.GetInt("token_id"), idempotencyKey, requestFingerprint, group); replayed {
		return existing, replayErr
	}
	if policy.requirePositiveUserQuota && common.GetContextKeyInt(c, constant.ContextKeyUserQuota) <= 0 {
		return nil, newUnifiedVideoMaterialError(
			"insufficient_user_quota",
			"The user account balance is insufficient.",
			http.StatusForbidden,
			nil,
		)
	}
	if policy.enforceUserCreateRateLimit {
		if rateLimitErr := checkUnifiedVideoMaterialCreateRateLimit(c); rateLimitErr != nil {
			return nil, rateLimitErr
		}
	}
	var channel *model.Channel
	var adapter videoMaterialAdapter
	var channelErr *UnifiedVideoMaterialError
	if group == nil {
		createCandidates, selectionErr := selectUnifiedVideoMaterialCreateCandidates(c, policy.requiredProvider)
		channelErr = selectionErr
		if channelErr == nil {
			channel = createCandidates[0].channel
			adapter = videoMaterialAdapterForChannel(channel)
			applyUnifiedVideoMaterialChannelContext(c, channel, adapter)
		}
	} else {
		if policy.requiredProvider != "" && group.Provider != policy.requiredProvider {
			return nil, unifiedVideoMaterialGroupNotFound("The asset group does not exist or is not accessible.")
		}
		channel, adapter, channelErr = loadUnifiedVideoMaterialChannel(c, group.ChannelID, group.Provider, true)
		if channelErr != nil && policy.allowCompatibleGroupRebind {
			if policy.allowGroupProviderSwitch {
				group, channel, adapter, channelErr = loadOrRebindTurboVideoCompatibleGroupChannel(c, group)
			} else {
				group, channel, adapter, channelErr = loadOrRebindUnifiedVideoAssetGroupChannel(c, group)
			}
		}
	}
	if channelErr != nil {
		return nil, channelErr
	}
	assetInput := videoMaterialAssetInput{
		Name:      name,
		URL:       sourceURL,
		AssetType: assetType,
	}
	if group != nil {
		assetInput.UpstreamGroupID = group.UpstreamGroupID
	}
	if validator, ok := adapter.(videoMaterialAssetInputValidator); ok {
		if err := validator.ValidateAssetInput(assetInput); err != nil {
			return nil, invalidUnifiedVideoMaterialRequest(err)
		}
	}
	groupID := 0
	if group != nil {
		groupID = group.ID
	}
	asset := &model.VideoAsset{
		UserID:             c.GetInt("id"),
		TokenID:            c.GetInt("token_id"),
		IdempotencyKey:     idempotencyKey,
		RequestFingerprint: requestFingerprint,
		GroupID:            groupID,
		ProjectName:        projectName,
		ChannelID:          channel.Id,
		Provider:           adapter.Provider(),
		AssetType:          assetType,
		Status:             "pending",
		DisplayName:        name,
		SourceURL:          sourceURL,
	}
	var insertErr error
	if group == nil {
		insertErr = insertVideoAssetWithPublicIDRetry(asset, nil)
	} else {
		insertErr = insertVideoAssetWithPublicIDRetry(asset, group)
		if errors.Is(insertErr, model.ErrVideoAssetGroupBindingChanged) && policy.allowCompatibleGroupRebind {
			latestGroup, found, lookupErr := model.GetVideoAssetGroupByTokenAndPublicID(group.TokenID, group.PublicGroupID)
			if lookupErr != nil {
				return nil, unifiedVideoMaterialStorageError("asset_group_get_failed", "The asset group could not be queried. Please try again later.", lookupErr)
			}
			if !found || latestGroup.Status != model.VideoAssetGroupStatusActive || !isTurboVideoCompatibleMaterialProvider(latestGroup.Provider) {
				return nil, newUnifiedVideoMaterialError("asset_group_not_active", "Assets cannot be created in the asset group's current state.", http.StatusConflict, insertErr)
			}
			if policy.allowGroupProviderSwitch {
				group, channel, adapter, channelErr = loadOrRebindTurboVideoCompatibleGroupChannel(c, latestGroup)
			} else {
				group, channel, adapter, channelErr = loadOrRebindUnifiedVideoAssetGroupChannel(c, latestGroup)
			}
			if channelErr != nil {
				return nil, channelErr
			}
			asset.ChannelID = channel.Id
			asset.Provider = adapter.Provider()
			insertErr = insertVideoAssetWithPublicIDRetry(asset, group)
		}
	}
	if insertErr != nil {
		if existing, replayed, replayErr := replayUnifiedVideoAsset(c, asset.TokenID, idempotencyKey, requestFingerprint, group); replayed {
			return existing, replayErr
		}
		if errors.Is(insertErr, model.ErrVideoAssetGroupNotActive) {
			return nil, newUnifiedVideoMaterialError("asset_group_not_active", "Assets cannot be created in the asset group's current state.", http.StatusConflict, insertErr)
		}
		if errors.Is(insertErr, model.ErrVideoAssetGroupBindingChanged) {
			return nil, newUnifiedVideoMaterialError("asset_group_binding_changed", "The asset group binding has changed. Please try again.", http.StatusConflict, insertErr)
		}
		return nil, unifiedVideoMaterialStorageError("asset_create_failed", "The asset could not be created. Please try again later.", insertErr)
	}
	binding, adapterErr := createVideoMaterialAssetWithRetry(c.Request.Context(), adapter, channel, assetInput)
	if adapterErr != nil {
		hasStructuredUpstreamError := strings.TrimSpace(adapterErr.UpstreamCode) != "" || strings.TrimSpace(adapterErr.UpstreamMessage) != ""
		if adapterErr.OutcomeUnknown {
			stateSaved, stateErr := model.UpdateVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID, model.VideoAssetUpdate{Error: common.GetPointer(adapterErr.Error())})
			if stateErr != nil || !stateSaved {
				if stateErr == nil {
					stateErr = fmt.Errorf("asset unknown create state was not saved")
				}
				return nil, unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", fmt.Errorf("save state after unknown upstream create result: %w", stateErr))
			}
			if policy.preserveUpstreamError && hasStructuredUpstreamError {
				return nil, unifiedVideoMaterialCreateUpstreamError(adapterErr)
			}
			return nil, unifiedVideoMaterialUpstreamError("asset_create_result_unknown", "The asset creation result is unknown. Please do not retry immediately.", adapterErr)
		}
		stateSaved, stateErr := model.UpdateVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID, model.VideoAssetUpdate{
			Status: common.GetPointer("failed"),
			Error:  common.GetPointer(adapterErr.Error()),
		})
		if stateErr != nil || !stateSaved {
			if stateErr == nil {
				stateErr = fmt.Errorf("asset failure state was not saved")
			}
			return nil, unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", fmt.Errorf("save state after upstream create failure: %w", stateErr))
		}
		deleted, deleteErr := model.MarkVideoAssetDeleted(asset.TokenID, asset.PublicAssetID)
		if deleteErr != nil || !deleted {
			if deleteErr == nil {
				deleteErr = fmt.Errorf("failed asset placeholder was not deleted")
			}
			return nil, unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", fmt.Errorf("delete placeholder after upstream create failure: %w", deleteErr))
		}
		if policy.preserveUpstreamError && hasStructuredUpstreamError {
			return nil, unifiedVideoMaterialCreateUpstreamError(adapterErr)
		}
		return nil, unifiedVideoMaterialUpstreamError("asset_create_failed", "The asset could not be created. Check the request parameters and try again.", adapterErr)
	}
	if groupErr := syncUnifiedVideoMaterialGroupBinding(group, binding); groupErr != nil {
		// 上游素材已经创建成功，先保存素材映射，保证同一幂等键可以恢复成功结果，
		// 再向调用方报告组绑定持久化异常，避免重复调用上游 CreateAsset。
		if applyErr := applyUnifiedVideoMaterialBinding(c.Request.Context(), asset, binding, arkUpstreamVideoMaterialAssetID(c, adapter, binding)); applyErr != nil {
			return nil, unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", fmt.Errorf("save asset binding after group binding failure: %w", applyErr))
		}
		return nil, unifiedVideoMaterialStorageError("asset_group_state_save_failed", "The asset group state could not be saved. Please try again later.", groupErr)
	}
	if applyErr := applyUnifiedVideoMaterialBinding(c.Request.Context(), asset, binding, arkUpstreamVideoMaterialAssetID(c, adapter, binding)); applyErr != nil {
		return nil, unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", applyErr)
	}
	return &UnifiedVideoAssetRecord{Asset: asset, Group: group}, nil
}

func ListUnifiedVideoAssets(c *gin.Context, req dto.VolcArkListAssetsRequest) ([]UnifiedVideoAssetRecord, int64, int, int, *UnifiedVideoMaterialError) {
	page, pageSize, err := normalizeUnifiedVideoMaterialPage(req.PageNumber, req.PageSize)
	if err != nil {
		return nil, 0, 0, 0, invalidUnifiedVideoMaterialRequest(err)
	}
	if err := validateUnifiedVideoMaterialSort(req.SortBy, req.SortOrder, true); err != nil {
		return nil, 0, 0, 0, invalidUnifiedVideoMaterialRequest(err)
	}
	if name := strings.TrimSpace(req.Filter.Name); name != "" {
		if err := validateUnifiedVideoMaterialName(name); err != nil {
			return nil, 0, 0, 0, invalidUnifiedVideoMaterialRequest(err)
		}
	}
	projectName, err := normalizeUnifiedVideoMaterialProjectName(req.ProjectName)
	if err != nil {
		return nil, 0, 0, 0, invalidUnifiedVideoMaterialRequest(err)
	}
	publicGroupIDs, err := normalizeUnifiedVideoMaterialIDs(req.Filter.GroupIDs, "Filter.GroupIds")
	if err != nil {
		return nil, 0, 0, 0, invalidUnifiedVideoMaterialRequest(err)
	}
	groupType, err := normalizeUnifiedVideoMaterialGroupFilterType(req.Filter.GroupType, "Filter.GroupType")
	if err != nil {
		return nil, 0, 0, 0, invalidUnifiedVideoMaterialRequest(err)
	}
	groupIDs := make([]int, 0, len(publicGroupIDs))
	if len(publicGroupIDs) > 0 {
		groups, groupCount, lookupErr := model.ListVideoAssetGroups(model.VideoAssetGroupListQuery{
			TokenID:        c.GetInt("token_id"),
			PublicGroupIDs: publicGroupIDs,
			ProjectName:    projectName,
			GroupType:      groupType,
			Status:         model.VideoAssetGroupStatusActive,
			Limit:          len(publicGroupIDs),
		})
		if lookupErr != nil {
			return nil, 0, 0, 0, unifiedVideoMaterialStorageError("asset_list_failed", "The asset list could not be queried. Please try again later.", lookupErr)
		}
		if groupCount != int64(len(publicGroupIDs)) {
			return nil, 0, 0, 0, unifiedVideoMaterialGroupNotFound("One or more asset groups do not exist or are not accessible.")
		}
		for _, group := range groups {
			groupIDs = append(groupIDs, group.ID)
		}
	}
	statuses, err := normalizeUnifiedVideoMaterialStatuses(req.Filter.Statuses)
	if err != nil {
		return nil, 0, 0, 0, invalidUnifiedVideoMaterialRequest(err)
	}
	assets, total, queryErr := model.ListVideoAssetsByTokenAndGroup(model.VideoAssetGroupAssetListQuery{
		TokenID:     c.GetInt("token_id"),
		GroupIDs:    groupIDs,
		ProjectName: projectName,
		Name:        req.Filter.Name,
		GroupType:   groupType,
		Statuses:    statuses,
		SortBy:      req.SortBy,
		SortOrder:   req.SortOrder,
		Offset:      (page - 1) * pageSize,
		Limit:       pageSize,
	})
	if queryErr != nil {
		return nil, 0, 0, 0, unifiedVideoMaterialStorageError("asset_list_failed", "The asset list could not be queried. Please try again later.", queryErr)
	}
	pageGroupIDs := make([]int, 0, len(assets))
	seenGroupIDs := make(map[int]struct{}, len(assets))
	for _, asset := range assets {
		if asset.GroupID <= 0 {
			continue
		}
		if _, exists := seenGroupIDs[asset.GroupID]; exists {
			continue
		}
		seenGroupIDs[asset.GroupID] = struct{}{}
		pageGroupIDs = append(pageGroupIDs, asset.GroupID)
	}
	pageGroups, lookupErr := model.GetVideoAssetGroupsByTokenAndIDs(c.GetInt("token_id"), pageGroupIDs)
	if lookupErr != nil {
		return nil, 0, 0, 0, unifiedVideoMaterialStorageError("asset_list_failed", "The asset list could not be queried. Please try again later.", lookupErr)
	}
	groupsByID := make(map[int]*model.VideoAssetGroup, len(pageGroups))
	for _, group := range pageGroups {
		if group.ProjectName == projectName && strings.EqualFold(group.GroupType, groupType) {
			groupsByID[group.ID] = group
		}
	}
	records := make([]UnifiedVideoAssetRecord, 0, len(assets))
	for _, asset := range assets {
		group := groupsByID[asset.GroupID]
		if asset.GroupID > 0 && group == nil {
			return nil, 0, 0, 0, unifiedVideoMaterialStorageError("asset_list_failed", "The asset list could not be queried. Please try again later.", fmt.Errorf("asset group mapping is missing"))
		}
		records = append(records, UnifiedVideoAssetRecord{Asset: asset, Group: group})
	}
	return records, total, page, pageSize, nil
}

func GetUnifiedVideoAsset(c *gin.Context, publicAssetID, requestedProjectName string) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
	return getUnifiedVideoAsset(c, publicAssetID, requestedProjectName, false)
}

// GetUnifiedVideoAssetForUnifiedAPI 按统一 Action 契约查询真实上游状态。
// 上游明确不存在时返回 404，不以本地 stale 快照伪装为成功详情。
func GetUnifiedVideoAssetForUnifiedAPI(c *gin.Context, publicAssetID, requestedProjectName string) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
	return getUnifiedVideoAsset(c, publicAssetID, requestedProjectName, true)
}

func getUnifiedVideoAsset(c *gin.Context, publicAssetID, requestedProjectName string, strictUpstreamNotFound bool) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
	if strings.TrimSpace(publicAssetID) == "" {
		if !strictUpstreamNotFound {
			return nil, invalidUnifiedVideoMaterialRequest(fmt.Errorf("Id is required"))
		}
		return nil, invalidUnifiedVideoMaterialRequestWithArkCode(
			fmt.Errorf("Id is required"),
			"MissingParameter.AssetID",
		)
	}
	publicAssetID, idErr := normalizeUnifiedVideoMaterialID(publicAssetID, "Id")
	if idErr != nil {
		if !strictUpstreamNotFound {
			return nil, invalidUnifiedVideoMaterialRequest(idErr)
		}
		return nil, invalidUnifiedVideoMaterialRequestWithArkCode(idErr, "InvalidParameter.AssetID")
	}
	projectName, projectErr := normalizeUnifiedVideoMaterialProjectName(requestedProjectName)
	if projectErr != nil {
		return nil, invalidUnifiedVideoMaterialRequest(projectErr)
	}
	asset, found, err := model.GetVideoAssetByTokenAndPublicID(c.GetInt("token_id"), publicAssetID)
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_get_failed", "The asset could not be queried. Please try again later.", err)
	}
	if !found || asset.ProjectName != projectName {
		if !strictUpstreamNotFound {
			return nil, unifiedVideoMaterialNotFound("The asset does not exist or is not accessible.")
		}
		return nil, unifiedVideoMaterialAssetNotFound("The asset does not exist or is not accessible.")
	}
	applyUnifiedVideoMaterialBindingContext(c, asset.ChannelID, asset.Provider)
	var group *model.VideoAssetGroup
	if asset.GroupID > 0 {
		group, found, err = model.GetVideoAssetGroupByTokenAndID(asset.TokenID, asset.GroupID)
		if err != nil {
			return nil, unifiedVideoMaterialStorageError("asset_get_failed", "The asset could not be queried. Please try again later.", err)
		}
		if !found || group.ProjectName != projectName {
			if !strictUpstreamNotFound {
				return nil, unifiedVideoMaterialNotFound("The asset does not exist or is not accessible.")
			}
			return nil, unifiedVideoMaterialAssetNotFound("The asset does not exist or is not accessible.")
		}
	}

	status := strings.ToLower(strings.TrimSpace(asset.Status))
	refreshAllowed := status != model.VideoAssetStatusDeleting && status != model.VideoAssetStatusRepairing && status != model.VideoAssetStatusRepairFailed && status != model.VideoAssetStatusRepairUnknown
	if !refreshAllowed || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return &UnifiedVideoAssetRecord{Asset: asset, Group: group}, nil
	}
	channel, adapter, channelErr := loadBoundUnifiedVideoMaterialChannel(c, asset.ChannelID, asset.Provider)
	if channelErr != nil {
		if strictUpstreamNotFound {
			return nil, channelErr
		}
		return &UnifiedVideoAssetRecord{Asset: asset, Group: group}, nil
	}
	binding, adapterErr := adapter.RefreshAsset(c.Request.Context(), channel, asset)
	if adapterErr != nil && adapterErr.NotFound {
		updated, updateErr := model.UpdateVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID, model.VideoAssetUpdate{
			Status:        common.GetPointer("stale"),
			Error:         common.GetPointer("upstream asset is not available"),
			RequireStatus: common.GetPointer(asset.Status),
		})
		if updateErr != nil {
			return nil, unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", updateErr)
		}
		if updated {
			asset.Status = "stale"
			asset.Error = "upstream asset is not available"
		}
		if strictUpstreamNotFound {
			return nil, unifiedVideoMaterialAssetNotFound("The asset does not exist or is not accessible.")
		}
	} else if adapterErr != nil && strings.TrimSpace(adapterErr.UpstreamCode) != "" && strings.TrimSpace(adapterErr.UpstreamMessage) != "" {
		if !strictUpstreamNotFound {
			logger.LogWarn(c.Request.Context(), fmt.Sprintf("refresh unified material failed trace_id=%s token_id=%d asset_id=%s err=%v", c.GetString(common.RequestIdKey), asset.TokenID, asset.PublicAssetID, adapterErr))
			return &UnifiedVideoAssetRecord{Asset: asset, Group: group}, nil
		}
		return nil, unifiedVideoMaterialUpstreamError("asset_get_failed", "The asset could not be queried. Please try again later.", adapterErr)
	} else if adapterErr != nil {
		if !strictUpstreamNotFound {
			logger.LogWarn(c.Request.Context(), fmt.Sprintf("refresh unified material failed trace_id=%s token_id=%d asset_id=%s err=%v", c.GetString(common.RequestIdKey), asset.TokenID, asset.PublicAssetID, adapterErr))
			return &UnifiedVideoAssetRecord{Asset: asset, Group: group}, nil
		}
		return nil, unifiedVideoMaterialUpstreamError("asset_get_failed", "The asset could not be queried. Please try again later.", adapterErr)
	} else if binding != nil {
		if applyErr := applyUnifiedVideoMaterialBinding(c.Request.Context(), asset, binding, ""); applyErr != nil {
			return nil, unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", applyErr)
		}
	}
	return &UnifiedVideoAssetRecord{Asset: asset, Group: group}, nil
}

func UpdateUnifiedVideoAsset(c *gin.Context, req dto.VolcArkUpdateAssetRequest) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
	if req.Name == nil {
		return nil, invalidUnifiedVideoMaterialRequest(fmt.Errorf("Name is required"))
	}
	name := strings.TrimSpace(*req.Name)
	if err := validateUnifiedVideoMaterialName(name); err != nil {
		return nil, invalidUnifiedVideoMaterialRequest(err)
	}
	record, assetErr := GetUnifiedVideoAssetForUnifiedAPI(c, req.ID, req.ProjectName)
	if assetErr != nil {
		return nil, assetErr
	}
	if record.Asset.Status == model.VideoAssetStatusRepairing {
		return nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is being restored and cannot be updated at this time.", http.StatusConflict, nil)
	}
	if _, supportsUpstreamUpdate := videoMaterialAdapterForProvider(record.Asset.Provider).(videoMaterialAssetUpdater); supportsUpstreamUpdate && strings.TrimSpace(record.Asset.UpstreamAssetID) != "" {
		channel, adapter, channelErr := loadBoundUnifiedVideoMaterialChannel(c, record.Asset.ChannelID, record.Asset.Provider)
		if channelErr != nil {
			return nil, channelErr
		}
		updater, ok := adapter.(videoMaterialAssetUpdater)
		if !ok {
			return nil, newUnifiedVideoMaterialError(
				"asset_channel_binding_unavailable",
				"The channel bound to this material resource is unavailable. Please contact the administrator.",
				http.StatusServiceUnavailable,
				fmt.Errorf("bound video material asset update capability changed"),
			)
		}
		if adapterErr := updater.UpdateAsset(c.Request.Context(), channel, record.Asset.UpstreamAssetID, name); adapterErr != nil {
			return nil, unifiedVideoMaterialUpstreamError("asset_update_failed", "The asset could not be updated. Please try again later.", adapterErr)
		}
	}
	updated, err := model.UpdateVideoAssetByTokenAndPublicID(record.Asset.TokenID, record.Asset.PublicAssetID, model.VideoAssetUpdate{
		DisplayName:   common.GetPointer(name),
		RequireStatus: common.GetPointer(record.Asset.Status),
	})
	if err != nil || !updated {
		if err == nil {
			err = fmt.Errorf("asset update was not applied")
		}
		return nil, unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", err)
	}
	record.Asset.DisplayName = name
	return record, nil
}

func DeleteUnifiedVideoAsset(c *gin.Context, publicAssetID, projectName string) *UnifiedVideoMaterialError {
	if strings.TrimSpace(publicAssetID) == "" {
		return invalidUnifiedVideoMaterialRequestWithArkCode(
			fmt.Errorf("Id is required"),
			"MissingParameter.AssetID",
		)
	}
	record, assetErr := GetUnifiedVideoAssetForUnifiedAPI(c, publicAssetID, projectName)
	if assetErr != nil {
		if assetErr.StatusCode == http.StatusNotFound {
			return nil
		}
		return assetErr
	}
	asset := record.Asset
	if asset.Status == model.VideoAssetStatusRepairing {
		return newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is being restored and cannot be deleted at this time.", http.StatusConflict, nil)
	}
	if asset.Status == model.VideoAssetStatusDeleting {
		return newUnifiedVideoMaterialError("asset_delete_in_progress", "The asset deletion result is still being confirmed.", http.StatusConflict, nil)
	}

	var channel *model.Channel
	var adapter videoMaterialAdapter
	if strings.TrimSpace(asset.UpstreamAssetID) != "" {
		var channelErr *UnifiedVideoMaterialError
		channel, adapter, channelErr = loadBoundUnifiedVideoMaterialChannel(c, asset.ChannelID, asset.Provider)
		if channelErr != nil {
			return channelErr
		}
	}
	claimedAsset, claimed, claimErr := model.ClaimVideoAssetDeletion(asset.TokenID, asset.PublicAssetID)
	if errors.Is(claimErr, model.ErrVideoAssetNotReady) {
		return newUnifiedVideoMaterialError("asset_not_ready", "The asset is still being processed and cannot be deleted at this time.", http.StatusConflict, claimErr)
	}
	if claimErr != nil {
		return unifiedVideoMaterialStorageError("asset_delete_failed", "The asset could not be deleted. Please try again later.", claimErr)
	}
	if !claimed {
		if claimedAsset != nil && claimedAsset.Status == model.VideoAssetStatusDeleting {
			return newUnifiedVideoMaterialError("asset_delete_in_progress", "The asset deletion result is still being confirmed.", http.StatusConflict, nil)
		}
		return nil
	}
	if adapter != nil {
		if adapterErr := adapter.DeleteAsset(c.Request.Context(), channel, claimedAsset); adapterErr != nil {
			if adapterErr.OutcomeUnknown {
				if stateErr := model.RecordVideoAssetDeleteUnknown(asset.TokenID, asset.PublicAssetID, adapterErr.Error()); stateErr != nil {
					return unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", fmt.Errorf("record unknown upstream delete result: %w", stateErr))
				}
				return unifiedVideoMaterialUpstreamError("asset_delete_result_unknown", "The asset deletion result is unknown. Please do not upload it again.", adapterErr)
			}
			restored, stateErr := model.RestoreVideoAssetAfterDeleteFailure(asset.TokenID, asset.PublicAssetID, claimedAsset.Status, adapterErr.Error())
			if stateErr != nil || !restored {
				if stateErr == nil {
					stateErr = fmt.Errorf("asset delete state was not restored")
				}
				return unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", fmt.Errorf("restore state after upstream delete failure: %w", stateErr))
			}
			return unifiedVideoMaterialUpstreamError("asset_delete_failed", "The asset could not be deleted. Please try again later.", adapterErr)
		}
	}
	deleted, deleteErr := model.CompleteVideoAssetDeletion(asset.TokenID, asset.PublicAssetID)
	if deleteErr != nil || !deleted {
		if deleteErr == nil {
			deleteErr = fmt.Errorf("asset delete state transition was not applied")
		}
		return unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", deleteErr)
	}
	return nil
}

func isTurboVideoCompatibleMaterialProvider(provider string) bool {
	return IsUnifiedVideoMaterialProvider(provider)
}

// loadOrRebindTurboVideoCompatibleGroupChannel 保持私有 Turbo group_id 不变，
// 仅在原绑定已退出当前 Token 路由时切换到唯一可用的统一素材渠道。
func loadOrRebindTurboVideoCompatibleGroupChannel(c *gin.Context, group *model.VideoAssetGroup) (*model.VideoAssetGroup, *model.Channel, videoMaterialAdapter, *UnifiedVideoMaterialError) {
	return loadOrRebindVideoAssetGroupChannel(c, group, "")
}

func loadOrRebindUnifiedVideoAssetGroupChannel(c *gin.Context, group *model.VideoAssetGroup) (*model.VideoAssetGroup, *model.Channel, videoMaterialAdapter, *UnifiedVideoMaterialError) {
	requiredProvider := ""
	if group != nil {
		requiredProvider = group.Provider
	}
	return loadOrRebindVideoAssetGroupChannel(c, group, requiredProvider)
}

func loadOrRebindVideoAssetGroupChannel(c *gin.Context, group *model.VideoAssetGroup, requiredProvider string) (*model.VideoAssetGroup, *model.Channel, videoMaterialAdapter, *UnifiedVideoMaterialError) {
	if group == nil || group.TokenID != c.GetInt("token_id") || !isTurboVideoCompatibleMaterialProvider(group.Provider) {
		return nil, nil, nil, unifiedVideoMaterialGroupNotFound("The asset group does not exist or is not accessible.")
	}
	if group.Status != model.VideoAssetGroupStatusActive {
		return nil, nil, nil, newUnifiedVideoMaterialError("asset_group_not_active", "Assets cannot be created in the asset group's current state.", http.StatusConflict, nil)
	}
	if channel, adapter, channelErr := loadUnifiedVideoMaterialChannel(c, group.ChannelID, group.Provider, true); channelErr == nil {
		return group, channel, adapter, nil
	}
	boundChannel, boundLookupErr := model.GetChannelById(group.ChannelID, true)
	if boundLookupErr == nil && boundChannel != nil && boundChannel.Status == common.ChannelStatusEnabled && !boundChannel.ChannelInfo.IsMultiKey {
		// 显式固定渠道代表调用方的强约束，不能因素材组路由变化而静默改绑。
		specificChannelID, specificChannelErr := unifiedVideoMaterialSpecificChannelID(c)
		if specificChannelErr != nil || (specificChannelID > 0 && specificChannelID != group.ChannelID) {
			return nil, nil, nil, newUnifiedVideoMaterialError(
				"asset_channel_unavailable",
				"The channel bound to the asset group has changed. Please create the asset group and assets again.",
				http.StatusConflict,
				specificChannelErr,
			)
		}
	}

	targetChannel, targetAdapter, _, selectionErr := selectUnifiedVideoMaterialChannel(c, "", requiredProvider)
	if selectionErr != nil {
		if boundLookupErr == nil && boundChannel != nil && boundChannel.Status == common.ChannelStatusEnabled && !boundChannel.ChannelInfo.IsMultiKey {
			return nil, nil, nil, newUnifiedVideoMaterialError(
				"asset_channel_unavailable",
				"The channel bound to the asset group has changed. Please create the asset group and assets again.",
				http.StatusConflict,
				nil,
			)
		}
		return nil, nil, nil, selectionErr
	}
	return ensureUnifiedVideoAssetGroupChannel(c, group, targetChannel, targetAdapter)
}

// ensureUnifiedVideoAssetGroupChannel 将素材组的上游绑定切换到已经选定的目标渠道。
// 上游组创建在事务外执行，本地换绑使用旧绑定 CAS；竞争失败时只清理本次未被采用的上游组。
func ensureUnifiedVideoAssetGroupChannel(c *gin.Context, group *model.VideoAssetGroup, targetChannel *model.Channel, targetAdapter videoMaterialAdapter) (*model.VideoAssetGroup, *model.Channel, videoMaterialAdapter, *UnifiedVideoMaterialError) {
	if c == nil || group == nil || targetChannel == nil || targetAdapter == nil || group.TokenID != c.GetInt("token_id") {
		return nil, nil, nil, unifiedVideoMaterialGroupNotFound("The asset group does not exist or is not accessible.")
	}
	if group.Status != model.VideoAssetGroupStatusActive {
		return nil, nil, nil, newUnifiedVideoMaterialError("asset_group_not_active", "Assets cannot be created in the asset group's current state.", http.StatusConflict, nil)
	}
	if targetChannel.Status != common.ChannelStatusEnabled || targetChannel.ChannelInfo.IsMultiKey || targetAdapter.ValidateChannel(targetChannel) != nil {
		return nil, nil, nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The asset channel is temporarily unavailable.", http.StatusServiceUnavailable, nil)
	}
	if targetChannel.Id == group.ChannelID && targetAdapter.Provider() == group.Provider {
		return group, targetChannel, targetAdapter, nil
	}

	upstreamGroupID := strings.TrimSpace(group.UpstreamGroupID)
	sameLibrary := false
	if boundChannel, lookupErr := model.GetChannelById(group.ChannelID, true); lookupErr == nil && boundChannel != nil {
		boundAdapter := videoMaterialAdapterForChannel(boundChannel)
		if boundAdapter != nil && boundAdapter.Provider() == group.Provider && targetAdapter.Provider() == group.Provider {
			boundIdentity, boundIdentityErr := boundAdapter.MaterialLibraryIdentity(boundChannel)
			targetIdentity, targetIdentityErr := targetAdapter.MaterialLibraryIdentity(targetChannel)
			sameLibrary = boundIdentityErr == nil && targetIdentityErr == nil && boundIdentity == targetIdentity
		}
	}
	if !sameLibrary {
		var adapterErr *videoMaterialAdapterError
		upstreamGroupID, adapterErr = targetAdapter.CreateGroup(c.Request.Context(), targetChannel, videoMaterialGroupInput{
			Name: group.Name, Description: group.Description, GroupType: group.GroupType,
		})
		if adapterErr != nil {
			return nil, nil, nil, unifiedVideoMaterialUpstreamError("asset_group_rebind_failed", "The asset group channel could not be switched. Please try again later.", adapterErr)
		}
	}
	replacement := model.VideoAssetGroupBinding{
		ChannelID: targetChannel.Id, Provider: targetAdapter.Provider(), UpstreamGroupID: upstreamGroupID,
	}
	current, rebound, err := model.RebindActiveVideoAssetGroup(group.TokenID, group.PublicGroupID, model.VideoAssetGroupBinding{
		ChannelID: group.ChannelID, Provider: group.Provider, UpstreamGroupID: group.UpstreamGroupID,
	}, replacement)
	if err != nil {
		persisted, found, lookupErr := model.GetVideoAssetGroupByTokenAndPublicID(group.TokenID, group.PublicGroupID)
		if lookupErr == nil && (!found || persisted.ChannelID != replacement.ChannelID ||
			persisted.Provider != replacement.Provider ||
			strings.TrimSpace(persisted.UpstreamGroupID) != strings.TrimSpace(replacement.UpstreamGroupID)) {
			discardUnboundVideoMaterialGroup(c, targetChannel, targetAdapter, upstreamGroupID)
		}
		if lookupErr != nil {
			logger.LogWarn(c.Request.Context(), fmt.Sprintf(
				"confirm video material group binding after rebind failure failed trace_id=%s token_id=%d group_id=%s err=%v",
				c.GetString(common.RequestIdKey), group.TokenID, group.PublicGroupID, lookupErr,
			))
		}
		return nil, nil, nil, unifiedVideoMaterialStorageError("asset_group_state_save_failed", "The asset group state could not be saved. Please try again later.", err)
	}
	if current == nil {
		discardUnboundVideoMaterialGroup(c, targetChannel, targetAdapter, upstreamGroupID)
		return nil, nil, nil, unifiedVideoMaterialGroupNotFound("The asset group does not exist or is not accessible.")
	}
	if current.Status != model.VideoAssetGroupStatusActive || current.ChannelID != replacement.ChannelID || current.Provider != replacement.Provider {
		discardUnboundVideoMaterialGroup(c, targetChannel, targetAdapter, upstreamGroupID)
		return nil, nil, nil, newUnifiedVideoMaterialError("asset_group_binding_changed", "The asset group binding has changed. Please try again.", http.StatusConflict, nil)
	}
	if !rebound && strings.TrimSpace(upstreamGroupID) != "" && strings.TrimSpace(current.UpstreamGroupID) != strings.TrimSpace(upstreamGroupID) {
		discardUnboundVideoMaterialGroup(c, targetChannel, targetAdapter, upstreamGroupID)
	}
	logger.LogInfo(c.Request.Context(), fmt.Sprintf(
		"video material group rebound trace_id=%s token_id=%d group_id=%s source_channel_id=%d target_channel_id=%d target_provider=%s",
		c.GetString(common.RequestIdKey), group.TokenID, group.PublicGroupID, group.ChannelID, targetChannel.Id, targetAdapter.Provider(),
	))
	return current, targetChannel, targetAdapter, nil
}

// MigrateUnifiedVideoAssetsToChannel 将同一 Token 下、绑定旧渠道的素材迁移到目标渠道。
// 迁移保留平台公开素材 ID，仅替换本地上游绑定；素材组先完成受控换绑，再使用现有修复 CAS 逐个重传。
func MigrateUnifiedVideoAssetsToChannel(ctx context.Context, c *gin.Context, targetChannelID int, targetProvider string, sources []*model.VideoAsset, requestID string) (bool, *UnifiedVideoMaterialError) {
	if c == nil || targetChannelID <= 0 || strings.TrimSpace(targetProvider) == "" || len(sources) == 0 || len(sources) > maxUnifiedVideoAssetRepairsPerTask {
		return false, invalidUnifiedVideoMaterialRequest(fmt.Errorf("invalid video asset migration request"))
	}
	tokenID := c.GetInt("token_id")
	targetChannel, err := model.GetChannelById(targetChannelID, true)
	if err != nil || targetChannel == nil || targetChannel.Status != common.ChannelStatusEnabled || targetChannel.ChannelInfo.IsMultiKey {
		return false, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, err)
	}
	targetAdapter := videoMaterialAdapterForChannel(targetChannel)
	if targetAdapter == nil || targetAdapter.Provider() != strings.TrimSpace(targetProvider) {
		return false, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, nil)
	}

	migrationSources := make([]*model.VideoAsset, 0, len(sources))
	for _, source := range sources {
		if source == nil || source.TokenID != tokenID || !IsUnifiedVideoMaterialProvider(source.Provider) {
			return false, newUnifiedVideoMaterialError("asset_not_found", "The asset does not exist or is not accessible.", http.StatusNotFound, nil)
		}
		if source.ChannelID == targetChannelID && source.Provider == targetAdapter.Provider() {
			continue
		}
		if sameUnifiedVideoMaterialLibrary(source, targetChannel, targetAdapter) {
			// 同一物理素材库共享上游命名空间，保留原绑定即可，避免无意义重传。
			continue
		}
		migrationSources = append(migrationSources, source)
	}
	if len(migrationSources) == 0 {
		return false, nil
	}

	expectedBindings := make(map[string]string, len(migrationSources))
	groupTargets := make(map[int]*model.VideoAssetGroup)
	for _, source := range migrationSources {
		publicAssetID := model.NormalizeVideoAssetID(source.PublicAssetID)
		upstreamAssetID := model.NormalizeVideoAssetID(source.UpstreamAssetID)
		if publicAssetID == "" || upstreamAssetID == "" {
			return false, newUnifiedVideoMaterialError("asset_reupload_required", "The source asset binding is unavailable. Please upload the asset again.", http.StatusConflict, nil)
		}
		if source.Status == model.VideoAssetStatusDeleting || source.Status == model.VideoAssetStatusDeleted || source.Status == "pending" {
			return false, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is not ready to be migrated. Please retry the video task later.", http.StatusConflict, nil)
		}
		expectedBindings[publicAssetID] = upstreamAssetID
		if source.GroupID > 0 && (source.ChannelID != targetChannelID || source.Provider != targetAdapter.Provider()) {
			if _, exists := groupTargets[source.GroupID]; exists {
				continue
			}
			group, found, groupErr := model.GetVideoAssetGroupByTokenAndID(tokenID, source.GroupID)
			if groupErr != nil {
				return false, unifiedVideoMaterialStorageError("asset_group_get_failed", "The asset group could not be queried. Please try again later.", groupErr)
			}
			if !found || group == nil {
				return false, unifiedVideoMaterialNotFound("The asset group does not exist or is not accessible.")
			}
			migratedGroup, _, _, rebindErr := ensureUnifiedVideoAssetGroupChannel(c, group, targetChannel, targetAdapter)
			if rebindErr != nil {
				return false, rebindErr
			}
			groupTargets[source.GroupID] = migratedGroup
		}
	}

	migrated, repairErr := RepairUnifiedVideoAssets(ctx, tokenID, targetChannelID, targetAdapter.Provider(), expectedBindings, expectedBindings, requestID)
	if repairErr != nil {
		return false, repairErr
	}
	return migrated, nil
}

func sameUnifiedVideoMaterialLibrary(asset *model.VideoAsset, targetChannel *model.Channel, targetAdapter videoMaterialAdapter) bool {
	if asset == nil || targetChannel == nil || targetAdapter == nil {
		return false
	}
	sourceChannel, err := model.GetChannelById(asset.ChannelID, true)
	if err != nil || sourceChannel == nil {
		return false
	}
	sourceAdapter := videoMaterialAdapterForChannel(sourceChannel)
	if sourceAdapter == nil || sourceAdapter.Provider() != strings.TrimSpace(asset.Provider) ||
		targetAdapter.Provider() != strings.TrimSpace(asset.Provider) {
		return false
	}
	sourceIdentity, sourceErr := sourceAdapter.MaterialLibraryIdentity(sourceChannel)
	targetIdentity, targetErr := targetAdapter.MaterialLibraryIdentity(targetChannel)
	return sourceErr == nil && targetErr == nil && sourceIdentity == targetIdentity
}

func discardUnboundVideoMaterialGroup(c *gin.Context, channel *model.Channel, adapter videoMaterialAdapter, upstreamGroupID string) {
	// 这里只回收本次在目标渠道创建、但未被本地绑定采用的新素材组；
	// 运营切换后留下的旧渠道素材组不在此清理。
	if strings.TrimSpace(upstreamGroupID) == "" || channel == nil || adapter == nil {
		return
	}
	if adapterErr := adapter.DeleteGroup(c.Request.Context(), channel, upstreamGroupID); adapterErr != nil {
		logger.LogWarn(c.Request.Context(), fmt.Sprintf(
			"discard unbound video material group failed trace_id=%s token_id=%d channel_id=%d provider=%s err=%v",
			c.GetString(common.RequestIdKey), c.GetInt("token_id"), channel.Id, adapter.Provider(), adapterErr,
		))
	}
}

func loadVideoMaterialChannelBinding(channelID int, provider string) (*model.Channel, videoMaterialAdapter, error) {
	provider = strings.TrimSpace(provider)
	if channelID <= 0 || provider == "" {
		return nil, nil, fmt.Errorf("video material channel binding is invalid")
	}
	channel, err := model.GetChannelById(channelID, true)
	if err != nil {
		return nil, nil, fmt.Errorf("load video material channel binding: %w", err)
	}
	if channel == nil {
		return nil, nil, fmt.Errorf("video material channel binding does not exist")
	}
	if channel.ChannelInfo.IsMultiKey {
		return channel, nil, fmt.Errorf("bound video material channel uses an indeterminate credential")
	}
	adapter := videoMaterialAdapterForChannel(channel)
	if adapter == nil || adapter.Provider() != provider {
		return channel, nil, fmt.Errorf("bound video material adapter is unavailable")
	}
	if err := adapter.ValidateChannel(channel); err != nil {
		return channel, nil, fmt.Errorf("validate bound video material channel: %w", err)
	}
	return channel, adapter, nil
}

func loadBoundUnifiedVideoMaterialChannel(c *gin.Context, channelID int, provider string) (*model.Channel, videoMaterialAdapter, *UnifiedVideoMaterialError) {
	applyUnifiedVideoMaterialBindingContext(c, channelID, provider)
	channel, adapter, err := loadVideoMaterialChannelBinding(channelID, provider)
	if channel != nil && c != nil {
		c.Set("channel_name", channel.Name)
		common.SetContextKey(c, constant.ContextKeyChannelStatusCodeMapping, channel.GetStatusCodeMapping())
	}
	if err != nil {
		return nil, nil, newUnifiedVideoMaterialError(
			"asset_channel_binding_unavailable",
			"The channel bound to this material resource is unavailable. Please contact the administrator.",
			http.StatusServiceUnavailable,
			err,
		)
	}
	applyUnifiedVideoMaterialChannelContext(c, channel, adapter)
	return channel, adapter, nil
}

func loadUnifiedVideoMaterialChannel(c *gin.Context, channelID int, provider string, requireCurrentGroup bool) (*model.Channel, videoMaterialAdapter, *UnifiedVideoMaterialError) {
	applyUnifiedVideoMaterialBindingContext(c, channelID, provider)
	channel, adapter, err := loadVideoMaterialChannelBinding(channelID, provider)
	if err != nil || channel == nil || channel.Status != common.ChannelStatusEnabled {
		return nil, nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The asset channel is temporarily unavailable.", http.StatusServiceUnavailable, err)
	}
	if requireCurrentGroup {
		specificChannelID, specificChannelErr := unifiedVideoMaterialSpecificChannelID(c)
		specificChannelChanged := specificChannelErr != nil || (specificChannelID > 0 && specificChannelID != channel.Id)
		if specificChannelChanged || !unifiedVideoMaterialChannelInCurrentGroup(c, channel) {
			return nil, nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The channel bound to the asset group has changed. Please create the asset group and assets again.", http.StatusConflict, specificChannelErr)
		}
	}
	applyUnifiedVideoMaterialChannelContext(c, channel, adapter)
	return channel, adapter, nil
}

func unifiedVideoMaterialChannelInCurrentGroup(c *gin.Context, channel *model.Channel) bool {
	if channel == nil {
		return false
	}
	groups := make(map[string]struct{})
	for _, group := range vvdanceAssetCandidateGroups(c) {
		groups[group] = struct{}{}
	}
	for _, group := range channel.GetGroups() {
		if _, ok := groups[strings.TrimSpace(group)]; ok {
			return true
		}
	}
	return false
}

func arkUpstreamVideoMaterialAssetID(c *gin.Context, adapter videoMaterialAdapter, binding *videoMaterialAssetBinding) string {
	if !useUpstreamVideoMaterialPublicIDsForArk(c, adapter) || binding == nil {
		return ""
	}
	return model.NormalizeVideoAssetID(binding.UpstreamAssetID)
}

func applyUnifiedVideoMaterialBinding(ctx context.Context, asset *model.VideoAsset, binding *videoMaterialAssetBinding, replacementPublicAssetID string) error {
	if asset == nil || binding == nil {
		return fmt.Errorf("asset binding is missing")
	}
	status := strings.TrimSpace(binding.Status)
	if status == "" {
		status = "pending"
	}
	update := model.VideoAssetUpdate{
		UpstreamRecordID: common.GetPointer(binding.UpstreamRecordID),
		UpstreamAssetID:  common.GetPointer(binding.UpstreamAssetID),
		UpstreamAssetURL: common.GetPointer(binding.UpstreamAssetURL),
		Status:           common.GetPointer(status),
		RawResponse:      common.GetPointer(binding.RawResponse),
		ErrorCode:        common.GetPointer(binding.ErrorCode),
		Error:            common.GetPointer(binding.Error),
		NextPollAt:       common.GetPointer(binding.NextPollAt),
		RequireStatus:    common.GetPointer(asset.Status),
	}
	replacementPublicAssetID = model.NormalizeVideoAssetID(replacementPublicAssetID)
	if replacementPublicAssetID != "" && replacementPublicAssetID != asset.PublicAssetID {
		update.PublicAssetID = common.GetPointer(replacementPublicAssetID)
	}
	updated, err := model.UpdateVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID, update)
	if err != nil {
		return err
	}
	if !updated {
		return fmt.Errorf("asset binding update was not applied")
	}
	if replacementPublicAssetID != "" {
		asset.PublicAssetID = replacementPublicAssetID
	}
	asset.UpstreamRecordID = binding.UpstreamRecordID
	asset.UpstreamAssetID = binding.UpstreamAssetID
	asset.UpstreamAssetURL = binding.UpstreamAssetURL
	asset.Status = status
	asset.RawResponse = binding.RawResponse
	asset.ErrorCode = binding.ErrorCode
	asset.Error = binding.Error
	asset.NextPollAt = binding.NextPollAt
	if strings.EqualFold(status, "failed") {
		markVideoMaterialCreateFailure(ctx, asset.TokenID, asset.PublicAssetID, binding.ErrorCode, binding.Error)
	}
	return nil
}

func markVideoMaterialCreateFailure(ctx context.Context, tokenID int, publicAssetID, errorCode, errorMessage string) {
	if strings.TrimSpace(errorCode) == "" {
		errorCode = "asset_processing_failed"
	}
	requestID := requestIDFromContext(ctx)
	gopool.Go(func() {
		logCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if requestID != "" {
			logCtx = context.WithValue(logCtx, common.RequestIdKey, requestID)
		}
		if _, err := model.MarkVideoMaterialAssetCreateFailed(logCtx, tokenID, publicAssetID, errorCode, errorMessage); err != nil {
			logger.LogWarn(logCtx, fmt.Sprintf("update material create lifecycle log failed public_asset_id=%s err=%v", publicAssetID, err))
		}
	})
}

// syncUnifiedVideoMaterialGroupBinding 保存适配器自动创建或重建后的上游组 ID。
// 无归组素材没有平台组记录，继续保持 GroupID=0，兜底组仅作为上游实现细节存在。
func syncUnifiedVideoMaterialGroupBinding(group *model.VideoAssetGroup, binding *videoMaterialAssetBinding) error {
	if group == nil || binding == nil {
		return nil
	}
	upstreamGroupID := strings.TrimSpace(binding.UpstreamGroupID)
	if upstreamGroupID == "" || upstreamGroupID == strings.TrimSpace(group.UpstreamGroupID) {
		return nil
	}
	updated, err := model.UpdateVideoAssetGroup(group.TokenID, group.PublicGroupID, model.VideoAssetGroupUpdate{
		UpstreamGroupID: common.GetPointer(upstreamGroupID),
		RequireStatus:   common.GetPointer(model.VideoAssetGroupStatusActive),
	})
	if err != nil {
		return err
	}
	if !updated {
		return fmt.Errorf("replacement upstream group binding was not applied")
	}
	group.UpstreamGroupID = upstreamGroupID
	return nil
}

func normalizeUnifiedVideoMaterialPage(pageNumber, pageSize *int) (int, int, error) {
	page := videoMaterialDefaultPage
	size := videoMaterialDefaultSize
	if pageNumber != nil {
		page = *pageNumber
	}
	if pageSize != nil {
		size = *pageSize
	}
	if page < 1 {
		return 0, 0, fmt.Errorf("PageNumber must be greater than zero")
	}
	if size < 1 || size > videoMaterialMaxPageSize {
		return 0, 0, fmt.Errorf("PageSize must be between 1 and %d", videoMaterialMaxPageSize)
	}
	return page, size, nil
}

func validateUnifiedVideoMaterialSort(sortBy, sortOrder string, allowGroupID bool) error {
	sortBy = strings.TrimSpace(sortBy)
	validSortBy := sortBy == "" || strings.EqualFold(sortBy, "CreateTime") || strings.EqualFold(sortBy, "UpdateTime")
	if allowGroupID && strings.EqualFold(sortBy, "GroupId") {
		validSortBy = true
	}
	if !validSortBy {
		if allowGroupID {
			return fmt.Errorf("SortBy must be CreateTime, UpdateTime, or GroupId")
		}
		return fmt.Errorf("SortBy must be CreateTime or UpdateTime")
	}
	sortOrder = strings.TrimSpace(sortOrder)
	if sortOrder != "" && !strings.EqualFold(sortOrder, "Asc") && !strings.EqualFold(sortOrder, "Desc") {
		return fmt.Errorf("SortOrder must be Asc or Desc")
	}
	return nil
}

func normalizeUnifiedVideoMaterialIDs(values []string, field string) ([]string, error) {
	if len(values) > videoMaterialMaxFilterItems {
		return nil, fmt.Errorf("%s cannot contain more than %d items", field, videoMaterialMaxFilterItems)
	}
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, rawValue := range values {
		value, err := normalizeUnifiedVideoMaterialID(rawValue, field)
		if err != nil {
			return nil, err
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result, nil
}

func normalizeUnifiedVideoMaterialID(value, field string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("%s is required", field)
	}
	if utf8.RuneCountInString(value) > 128 {
		return "", fmt.Errorf("%s contains an invalid id", field)
	}
	return value, nil
}

func normalizeUnifiedVideoMaterialStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func normalizeUnifiedVideoMaterialAssetType(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "image":
		return "Image", nil
	case "video":
		return "Video", nil
	case "audio":
		return "Audio", nil
	default:
		return "", fmt.Errorf("AssetType must be Image, Video, or Audio")
	}
}

func normalizeUnifiedVideoMaterialStatuses(values []string) ([]string, error) {
	if len(values) > videoMaterialMaxFilterItems {
		return nil, fmt.Errorf("Filter.Statuses cannot contain more than %d items", videoMaterialMaxFilterItems)
	}
	result := make([]string, 0, len(values)+1)
	seen := make(map[string]struct{})
	for _, value := range normalizeUnifiedVideoMaterialStrings(values) {
		var statuses []string
		switch strings.ToLower(value) {
		case "processing":
			statuses = []string{"pending", model.VideoAssetStatusRepairing}
		case "active":
			statuses = []string{"completed"}
		case "failed":
			statuses = []string{"failed", model.VideoAssetStatusStale, model.VideoAssetStatusRepairFailed, model.VideoAssetStatusRepairUnknown}
		default:
			return nil, fmt.Errorf("Filter.Statuses contains an invalid status")
		}
		for _, status := range statuses {
			if _, exists := seen[status]; exists {
				continue
			}
			seen[status] = struct{}{}
			result = append(result, status)
		}
	}
	return result, nil
}

func validateUnifiedVideoMaterialName(value string) error {
	count := utf8.RuneCountInString(strings.TrimSpace(value))
	if count == 0 {
		return fmt.Errorf("Name is required")
	}
	if count > 64 {
		return fmt.Errorf("Name cannot exceed 64 characters")
	}
	return nil
}

func validateUnifiedVideoMaterialGroupName(value string) error {
	count := utf8.RuneCountInString(strings.TrimSpace(value))
	if count == 0 {
		return fmt.Errorf("Name is required")
	}
	if count > 64 {
		return fmt.Errorf("Name cannot exceed 64 characters")
	}
	return nil
}

func normalizeUnifiedVideoMaterialGroupType(value, field string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return model.VideoAssetGroupTypeAIGC, nil
	}
	if !strings.EqualFold(value, model.VideoAssetGroupTypeAIGC) {
		return "", fmt.Errorf("%s must be AIGC", field)
	}
	return model.VideoAssetGroupTypeAIGC, nil
}

func normalizeUnifiedVideoMaterialGroupFilterType(value, field string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, model.VideoAssetGroupTypeAIGC) {
		return model.VideoAssetGroupTypeAIGC, nil
	}
	if strings.EqualFold(value, model.VideoAssetGroupTypeLivenessFace) {
		return model.VideoAssetGroupTypeLivenessFace, nil
	}
	return "", fmt.Errorf("%s must be AIGC or LivenessFace", field)
}

func normalizeUnifiedVideoMaterialProjectName(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		value = model.VideoAssetDefaultProjectName
	}
	count := utf8.RuneCountInString(value)
	if count > 255 {
		return "", fmt.Errorf("ProjectName must contain between 1 and 255 characters")
	}
	return value, nil
}

func validateUnifiedVideoMaterialURL(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 8192 {
		return "", fmt.Errorf("URL is required and cannot exceed 8192 bytes")
	}
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", fmt.Errorf("URL must be an absolute HTTP or HTTPS URL")
	}
	return value, nil
}

func newUnifiedVideoMaterialError(code, message string, statusCode int, cause error) *UnifiedVideoMaterialError {
	return &UnifiedVideoMaterialError{Code: code, Message: message, StatusCode: statusCode, Cause: cause}
}

func invalidUnifiedVideoMaterialRequest(err error) *UnifiedVideoMaterialError {
	return newUnifiedVideoMaterialError("invalid_request", err.Error(), http.StatusBadRequest, err)
}

func missingUnifiedVideoMaterialParameter(err error) *UnifiedVideoMaterialError {
	return newUnifiedVideoMaterialError("missing_parameter", err.Error(), http.StatusBadRequest, err)
}

func invalidUnifiedVideoMaterialRequestWithArkCode(err error, arkCode string) *UnifiedVideoMaterialError {
	materialErr := invalidUnifiedVideoMaterialRequest(err)
	materialErr.arkCode = strings.TrimSpace(arkCode)
	return materialErr
}

func unifiedVideoMaterialNotFound(message string) *UnifiedVideoMaterialError {
	return newUnifiedVideoMaterialError("asset_not_found", message, http.StatusNotFound, nil)
}

func unifiedVideoMaterialAssetNotFound(message string) *UnifiedVideoMaterialError {
	materialErr := unifiedVideoMaterialNotFound(message)
	materialErr.arkCode = "NotFound.asset_id"
	return materialErr
}

func unifiedVideoMaterialGroupNotFound(message string) *UnifiedVideoMaterialError {
	materialErr := unifiedVideoMaterialNotFound(message)
	materialErr.arkCode = "ResourceNotFound"
	return materialErr
}

func unifiedVideoMaterialStorageError(code, message string, err error) *UnifiedVideoMaterialError {
	return newUnifiedVideoMaterialError(code, message, http.StatusInternalServerError, err)
}

func unifiedVideoMaterialUpstreamError(code, message string, err *videoMaterialAdapterError) *UnifiedVideoMaterialError {
	statusCode := http.StatusBadGateway
	if err != nil {
		if err.StatusCode >= http.StatusBadRequest && err.StatusCode <= 599 {
			statusCode = err.StatusCode
		} else if err.NotFound {
			statusCode = http.StatusNotFound
		}
		if upstreamCode := strings.TrimSpace(err.UpstreamCode); upstreamCode != "" {
			code = upstreamCode
		}
		if upstreamMessage := strings.TrimSpace(err.UpstreamMessage); upstreamMessage != "" {
			message = upstreamMessage
		}
	}
	return newUnifiedVideoMaterialError(code, message, statusCode, err)
}

func unifiedVideoMaterialCreateUpstreamError(err *videoMaterialAdapterError) *UnifiedVideoMaterialError {
	code := "asset_create_failed"
	message := "The asset could not be created. Check the request parameters and try again."
	statusCode := http.StatusBadGateway
	if err != nil {
		if err.StatusCode >= http.StatusBadRequest && err.StatusCode <= 599 {
			statusCode = err.StatusCode
		} else if err.NotFound {
			statusCode = http.StatusNotFound
		}
		if upstreamCode := strings.TrimSpace(err.UpstreamCode); upstreamCode != "" {
			code = upstreamCode
		}
		if upstreamMessage := strings.TrimSpace(err.UpstreamMessage); upstreamMessage != "" {
			message = upstreamMessage
		}
	}
	return newUnifiedVideoMaterialError(code, message, statusCode, err)
}
