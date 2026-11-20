package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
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
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

const (
	UnifiedVideoMaterialVersion       = "2024-01-01"
	UnifiedVideoMaterialDefaultRegion = "cn-beijing"
	videoMaterialDefaultPage          = 1
	videoMaterialDefaultSize          = 10
	videoMaterialMaxPageSize          = 100
	videoMaterialMaxFilterItems       = 100
	videoMaterialIdempotencyHeader    = "Idempotency-Key"
	videoMaterialOperationCreateGroup = "CreateAssetGroup"
	videoMaterialOperationCreateAsset = "CreateAsset"
	// 绑定协调失败只允许有限次重新读取和修复，避免异常状态下阻塞请求。
	videoMaterialGroupBindingReconcileAttempts = 2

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
	// AssetRejected 仅表示适配器确认的素材审核拒绝，不改变查询接口的成功传输状态。
	AssetRejected bool
	// PublicAssetID 用于将素材业务错误定位到当前请求字段，只使用平台素材 ID。
	PublicAssetID string
	// AutomaticReupload 表示任务已进入自动补组、重传或续查候选素材的流程。
	// 任务提交失败时由控制器据此补记使用错误日志，避免把普通素材校验错误误标成重传失败。
	AutomaticReupload bool
	arkCode           string
	arkParam          string
	// 仅直接上游失败保留原报文；等待素材等平台状态错误不能借 Cause 透传并覆盖 429。
	upstreamResponseBody []byte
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
	// 状态码映射继续使用内部错误签名，公开响应脱敏不应改变管理员配置的匹配语义。
	errorSignature := strings.TrimSpace(adapterErr.UpstreamCode + " " + adapterErr.UpstreamMessage)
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
	code, message := VideoMaterialPublicErrorText(adapterErr.UpstreamCode, adapterErr.UpstreamMessage, "", "")
	return code != "" && message != ""
}

// UpstreamResponse 返回真实上游失败报文，保留错误详情和上游请求 ID。
// WARNING: 调用方仍使用平台请求 ID 响应头关联日志；真人认证接口不能使用原报文透传。
func (e *UnifiedVideoMaterialError) UpstreamResponse() *VideoMaterialProxyResponse {
	if e == nil || len(e.upstreamResponseBody) == 0 {
		return nil
	}
	body := redactVideoMaterialErrorResponse(e.upstreamResponseBody)
	contentType := "text/plain; charset=utf-8"
	if gjson.ValidBytes(body) {
		contentType = videoMaterialDefaultMediaType
	}
	return &VideoMaterialProxyResponse{StatusCode: e.StatusCode, ContentType: contentType, Body: body}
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
		applyUnifiedVideoMaterialGroupRegions(c.Request.Context(), []*model.VideoAssetGroup{group})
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
	applyUnifiedVideoMaterialAssetRegions(c.Request.Context(), []*model.VideoAsset{asset})
	return &UnifiedVideoAssetRecord{Asset: asset, Group: group}, true, nil
}

type unifiedVideoMaterialChannelCandidate struct {
	channel    *model.Channel
	group      string
	groupOrder int
}

func SelectUnifiedVideoMaterialChannel(c *gin.Context) (*model.Channel, videoMaterialAdapter, *UnifiedVideoMaterialError) {
	channel, adapter, _, materialErr := selectUnifiedVideoMaterialChannel(c, "")
	return channel, adapter, materialErr
}

// SelectUnifiedVideoTaskChannel 沿用分发层按模型选中的渠道，素材准备不能将任务锁回源库。
// 未经过分发层的内部调用复用正常模型路由；重传及修复必须锁定本次目标，禁止二次随机选路。
// allowAssetURLs 仅供已声明素材 URL 转换能力的任务适配器使用，不改变素材库渠道的校验。
func SelectUnifiedVideoTaskChannel(c *gin.Context, modelName string, allowAssetURLs bool) (*model.Channel, string, string, *UnifiedVideoMaterialError) {
	modelName = strings.TrimSpace(modelName)
	specificChannelID, err := unifiedVideoMaterialSpecificChannelID(c)
	if err != nil || modelName == "" {
		return nil, "", "", newUnifiedVideoMaterialError("asset_channel_unavailable", "The specified video channel is unavailable.", http.StatusServiceUnavailable, err)
	}
	channelID := common.GetContextKeyInt(c, constant.ContextKeyChannelId)
	if channelID == 0 {
		if specificChannelID > 0 {
			channelID = specificChannelID
		} else {
			usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
			if usingGroup == "" {
				usingGroup = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
			}
			channel, _, selectErr := CacheGetRandomSatisfiedChannel(&RetryParam{
				Ctx: c, ModelName: modelName, TokenGroup: usingGroup,
				RequestPath: c.Request.URL.Path, Retry: common.GetPointer(0),
			})
			if selectErr != nil || channel == nil {
				return nil, "", "", newUnifiedVideoMaterialError("asset_channel_unavailable", "The video channel for the requested model is temporarily unavailable.", http.StatusServiceUnavailable, selectErr)
			}
			channelID = channel.Id
		}
	}
	if specificChannelID > 0 && channelID != specificChannelID {
		return nil, "", "", newUnifiedVideoMaterialError("asset_channel_unavailable", "The specified video channel is unavailable.", http.StatusServiceUnavailable, nil)
	}
	// 只重新校验选中渠道，避免每次任务扫描所有素材渠道或将失效路由静默切换到其他库。
	channel, err := model.GetChannelById(channelID, true)
	if err != nil || channel == nil || channel.Status != common.ChannelStatusEnabled || channel.ChannelInfo.IsMultiKey {
		return nil, "", "", newUnifiedVideoMaterialError("asset_channel_unavailable", "The selected video channel cannot use the requested assets.", http.StatusServiceUnavailable, err)
	}
	adapter := videoMaterialAdapterForChannel(channel)
	if adapter == nil && !allowAssetURLs {
		return nil, "", "", newUnifiedVideoMaterialError("asset_channel_unavailable", "The selected video channel cannot use the requested assets.", http.StatusServiceUnavailable, nil)
	}
	provider := ""
	if adapter != nil {
		if err := adapter.ValidateChannel(channel); err != nil {
			return nil, "", "", newUnifiedVideoMaterialError("asset_channel_unavailable", "The selected video channel cannot use the requested assets.", http.StatusServiceUnavailable, err)
		}
		if materialErr := validateUnifiedVideoMaterialChannelRegion(c, channel, adapter); materialErr != nil {
			return nil, "", "", materialErr
		}
		provider = adapter.Provider()
	}
	if ok, _ := model.ChannelSatisfiesFilters(channel, modelName, GetChannelConstraints(c).Filters); !ok {
		return nil, "", "", newUnifiedVideoMaterialError("asset_channel_unavailable", "The selected video channel cannot use the requested assets.", http.StatusServiceUnavailable, nil)
	}
	groups := vvdanceAssetCandidateGroups(c)
	if common.GetContextKeyString(c, constant.ContextKeyUsingGroup) == "auto" {
		if autoGroup := common.GetContextKeyString(c, constant.ContextKeyAutoGroup); slices.Contains(groups, autoGroup) {
			groups = []string{autoGroup}
		}
	}
	for _, group := range groups {
		if slices.Contains(channel.GetGroups(), group) && model.IsChannelEnabledForGroupModel(group, modelName, channelID) {
			return channel, provider, group, nil
		}
	}
	return nil, "", "", newUnifiedVideoMaterialError("asset_channel_unavailable", "The selected video channel cannot use the requested assets.", http.StatusServiceUnavailable, nil)
}

func selectUnifiedVideoMaterialChannel(c *gin.Context, requiredProvider string) (*model.Channel, videoMaterialAdapter, string, *UnifiedVideoMaterialError) {
	available, materialErr := selectUnifiedVideoMaterialCandidates(c, "", requiredProvider)
	if materialErr != nil {
		return nil, nil, "", materialErr
	}
	// Auto 分组顺序优先于渠道优先级；同分组按优先级降序、渠道 ID 降序选定唯一默认库。
	candidate := available[0]
	adapter := videoMaterialAdapterForChannel(candidate.channel)
	applyUnifiedVideoMaterialChannelContext(c, candidate.channel, adapter)
	if _, err := resolveVideoMaterialLibrary(candidate.channel, adapter); err != nil {
		selectionErr := newUnifiedVideoMaterialError("asset_channel_unavailable", "The asset channel for the current group is temporarily unavailable.", http.StatusServiceUnavailable, err)
		candidateIDs := []int{candidate.channel.Id}
		logUnifiedVideoMaterialChannelSelectionFailure(c, selectionErr, candidateIDs, candidateIDs)
		return nil, nil, "", selectionErr
	}
	logUnifiedVideoMaterialChannelSelection(c, available, candidate)
	return candidate.channel, adapter, candidate.group, nil
}

// selectUnifiedVideoMaterialCreateCandidates 服务新素材组、无组素材及真人认证会话创建。
// 已绑定的素材组、已有素材引用和任务修复不消费此列表，避免运营切换分组时迁移存量素材。
func selectUnifiedVideoMaterialCreateCandidates(c *gin.Context, requiredProvider string) ([]*unifiedVideoMaterialChannelCandidate, *UnifiedVideoMaterialError) {
	channel, _, group, materialErr := selectUnifiedVideoMaterialChannel(c, requiredProvider)
	if materialErr != nil {
		return nil, materialErr
	}
	// 创建请求只允许向选定库写入；失败不能换库重放，避免未知结果导致重复创建。
	return []*unifiedVideoMaterialChannelCandidate{{channel: channel, group: group}}, nil
}

func selectUnifiedVideoMaterialCandidates(c *gin.Context, modelName, requiredProvider string) ([]*unifiedVideoMaterialChannelCandidate, *UnifiedVideoMaterialError) {
	groups := vvdanceAssetCandidateGroups(c)
	requestRegion := unifiedVideoMaterialRequestRegion(c)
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
	regionMatched := 0
	for _, candidate := range allCandidates {
		channel := candidate.channel
		adapter := videoMaterialAdapterForChannel(channel)
		if requestRegion != "" && unifiedVideoMaterialChannelRegion(channel, adapter) == requestRegion {
			regionMatched++
		}
		if channel.Status != common.ChannelStatusEnabled || channel.ChannelInfo.IsMultiKey || adapter == nil {
			continue
		}
		if err := adapter.ValidateChannel(channel); err != nil {
			continue
		}
		if requestRegion != "" && unifiedVideoMaterialChannelRegion(channel, adapter) != requestRegion {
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
		return available[i].channel.Id > available[j].channel.Id
	})
	var selectionErr *UnifiedVideoMaterialError
	if len(allCandidates) == 0 {
		selectionErr = newUnifiedVideoMaterialError("asset_channel_not_configured", "No asset channel is configured for the current group.", http.StatusServiceUnavailable, nil)
	} else if requestRegion != "" && regionMatched == 0 {
		selectionErr = unifiedVideoMaterialRegionError(requestRegion)
	} else if len(available) == 0 {
		selectionErr = newUnifiedVideoMaterialError(
			"asset_channel_unavailable",
			"The current group has no available asset channel. Please check the channel configuration.",
			http.StatusServiceUnavailable,
			nil,
		)
	}
	if selectionErr != nil {
		candidateIDs := make([]int, 0, len(available))
		for _, candidate := range available {
			if candidate == nil || candidate.channel == nil {
				continue
			}
			candidateIDs = append(candidateIDs, candidate.channel.Id)
		}
		sort.Ints(candidateIDs)
		configuredCandidateIDs := make([]int, 0, len(allCandidates))
		for id := range allCandidates {
			configuredCandidateIDs = append(configuredCandidateIDs, id)
		}
		sort.Ints(configuredCandidateIDs)
		logUnifiedVideoMaterialChannelSelectionFailure(c, selectionErr, candidateIDs, configuredCandidateIDs)
		return nil, selectionErr
	}

	return available, nil
}

func unifiedVideoMaterialRequestRegion(c *gin.Context) string {
	if c == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyVideoMaterialRequestRegion)))
}

func unifiedVideoMaterialChannelRegion(channel *model.Channel, adapter videoMaterialAdapter) string {
	if adapter != nil {
		if provider, ok := adapter.(videoMaterialRoutingRegionProvider); ok {
			if region := strings.ToLower(strings.TrimSpace(provider.MaterialRoutingRegion(channel))); region != "" {
				return region
			}
		}
		if provider, ok := adapter.(videoMaterialRegionProvider); ok {
			if region := strings.ToLower(strings.TrimSpace(provider.MaterialRegion(channel))); region != "" {
				return region
			}
		}
	}
	return UnifiedVideoMaterialDefaultRegion
}

func unifiedVideoMaterialRegionError(region string) *UnifiedVideoMaterialError {
	return &UnifiedVideoMaterialError{
		Code:       "asset_region_unavailable",
		Message:    fmt.Sprintf("The requested material Region %s is not available for the current resource.", region),
		StatusCode: http.StatusBadRequest,
		arkCode:    "InvalidParameter",
	}
}

func validateUnifiedVideoMaterialChannelRegion(c *gin.Context, channel *model.Channel, adapter videoMaterialAdapter) *UnifiedVideoMaterialError {
	requestRegion := unifiedVideoMaterialRequestRegion(c)
	if requestRegion == "" || unifiedVideoMaterialChannelRegion(channel, adapter) == requestRegion {
		return nil
	}
	return unifiedVideoMaterialRegionError(requestRegion)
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

func logUnifiedVideoMaterialChannelSelectionFailure(c *gin.Context, selectionErr *UnifiedVideoMaterialError, candidateIDs, configuredCandidateIDs []int) {
	if c == nil || c.Request == nil || selectionErr == nil {
		return
	}
	message := fmt.Sprintf(
		"unified material channel selection failed code=%s token_id=%d groups=%q candidate_ids=%v",
		selectionErr.Code, c.GetInt("token_id"), vvdanceAssetCandidateGroups(c), candidateIDs,
	)
	if len(configuredCandidateIDs) > 0 && !slices.Equal(candidateIDs, configuredCandidateIDs) {
		message += fmt.Sprintf(" configured_candidate_ids=%v", configuredCandidateIDs)
	}
	logger.LogWarn(c.Request.Context(), message)
}

// logUnifiedVideoMaterialChannelSelection 记录多渠道素材路由的决策快照。
// 素材创建必须先确定唯一物理素材库；保留候选渠道和优先级，便于通过同一请求 ID
// 解释后续 CreateAsset 实际落到哪个渠道，同时不改变既有选路结果。
func logUnifiedVideoMaterialChannelSelection(c *gin.Context, available []*unifiedVideoMaterialChannelCandidate, selected *unifiedVideoMaterialChannelCandidate) {
	if c == nil || c.Request == nil || len(available) <= 1 || selected == nil || selected.channel == nil {
		return
	}
	candidateIDs := make([]int, 0, len(available))
	candidatePriorities := make([]string, 0, len(available))
	for _, candidate := range available {
		if candidate == nil || candidate.channel == nil {
			continue
		}
		candidateIDs = append(candidateIDs, candidate.channel.Id)
		candidatePriorities = append(candidatePriorities, fmt.Sprintf("%d:%d", candidate.channel.Id, candidate.channel.GetPriority()))
	}
	logger.LogInfo(c.Request.Context(), fmt.Sprintf(
		"unified material channel selection resolved token_id=%d groups=%q candidate_ids=%v candidate_priorities=%v selected_channel_id=%d selected_channel_name=%q selected_priority=%d",
		c.GetInt("token_id"), vvdanceAssetCandidateGroups(c), candidateIDs, candidatePriorities,
		selected.channel.Id, selected.channel.Name, selected.channel.GetPriority(),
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
	if _, local := adapter.(videoMaterialLocalGroupProvider); !local {
		if waitErr := waitUnifiedVideoMaterialAssetRefresh(c.Request.Context(), videoMaterialAssetInitialVerifyDelay); waitErr != nil {
			return nil, newUnifiedVideoMaterialError("asset_group_create_failed", "The asset group could not be confirmed. Please try again later.", http.StatusBadGateway, waitErr)
		}
	}
	if _, err := registerPrimaryVideoAssetGroupBinding(c.Request.Context(), channel, adapter, group); err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_group_binding_save_failed", "The asset group binding could not be saved. Please try again later.", err)
	}
	applyUnifiedVideoMaterialGroupRegions(c.Request.Context(), []*model.VideoAssetGroup{group})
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
	applyUnifiedVideoMaterialGroupRegions(c.Request.Context(), groups)
	return groups, total, page, pageSize, nil
}

func GetUnifiedVideoAssetGroup(c *gin.Context, publicGroupID, requestedProjectName string) (*model.VideoAssetGroup, *UnifiedVideoMaterialError) {
	group, groupErr := getLocalUnifiedVideoAssetGroup(c, publicGroupID, requestedProjectName)
	if groupErr != nil {
		return nil, groupErr
	}
	if group.Status == model.VideoAssetGroupStatusDeleting || group.Status == model.VideoAssetGroupStatusDeleted {
		return nil, unifiedVideoMaterialGroupNotFound("The asset group does not exist or is not accessible.")
	}
	if requestRegion := unifiedVideoMaterialRequestRegion(c); requestRegion != "" {
		channel, adapter, bindingErr := loadVideoMaterialChannelBinding(group.ChannelID, group.Provider)
		if bindingErr != nil {
			return nil, newUnifiedVideoMaterialError(
				"asset_channel_binding_unavailable",
				"The channel bound to this material resource is unavailable. Please contact the administrator.",
				http.StatusServiceUnavailable,
				bindingErr,
			)
		}
		if regionErr := validateUnifiedVideoMaterialChannelRegion(c, channel, adapter); regionErr != nil {
			return nil, regionErr
		}
	}
	applyUnifiedVideoMaterialGroupRegions(c.Request.Context(), []*model.VideoAssetGroup{group})
	return group, nil
}

// getLocalUnifiedVideoAssetGroup 只校验本地归属，删除不依赖渠道配置或上游可用性。
func getLocalUnifiedVideoAssetGroup(c *gin.Context, publicGroupID, requestedProjectName string) (*model.VideoAssetGroup, *UnifiedVideoMaterialError) {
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
	selectedGroup := group
	channel, adapter, channelErr := loadBoundUnifiedVideoMaterialChannel(c, group.ChannelID, group.Provider)
	if channelErr != nil {
		selectedGroup, channel, adapter, channelErr = loadOrRebindTurboVideoCompatibleGroupChannel(c, group)
		if channelErr != nil {
			return nil, channelErr
		}
	} else {
		selectedGroup, channel, adapter, channelErr = ensureUnifiedVideoAssetGroupChannel(c, group, channel, adapter)
		if channelErr != nil {
			return nil, channelErr
		}
	}
	if _, supportsUpstreamUpdate := adapter.(videoMaterialGroupUpdater); supportsUpstreamUpdate && strings.TrimSpace(selectedGroup.UpstreamGroupID) != "" {
		updater, ok := adapter.(videoMaterialGroupUpdater)
		if !ok {
			return nil, newUnifiedVideoMaterialError(
				"asset_channel_binding_unavailable",
				"The channel bound to this material resource is unavailable. Please contact the administrator.",
				http.StatusServiceUnavailable,
				fmt.Errorf("bound video material group update capability changed"),
			)
		}
		if adapterErr := updater.UpdateGroup(c.Request.Context(), channel, selectedGroup.UpstreamGroupID, videoMaterialGroupInput{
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
	group, groupErr := getLocalUnifiedVideoAssetGroup(c, publicGroupID, projectName)
	if groupErr != nil {
		if groupErr.StatusCode == http.StatusNotFound {
			return nil
		}
		return groupErr
	}
	if group.Status == model.VideoAssetGroupStatusDeleting {
		return newUnifiedVideoMaterialError("asset_group_delete_in_progress", "The asset group deletion result is still being confirmed.", http.StatusConflict, nil)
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
	deleted, completeErr := model.CompleteVideoAssetGroupDeletion(group.TokenID, group.PublicGroupID)
	if completeErr != nil || !deleted {
		if completeErr == nil {
			completeErr = fmt.Errorf("delete state transition was not applied")
		}
		return unifiedVideoMaterialStorageError("asset_group_state_save_failed", "The asset group state could not be saved. Please try again later.", completeErr)
	}
	// 先提交本地删除，再尽力清理上游，重复请求不会被上游耗时或结果阻塞。
	deleteVideoAssetGroupUpstream(c.Request.Context(), claimedGroup)
	return nil
}

// RequestUnifiedVideoAssetGroupCascadeDeletion 仅供统一 Action 接口受理异步级联删除。
// 专属兼容接口继续调用 DeleteUnifiedVideoAssetGroup，保持原有空组同步删除契约。
func RequestUnifiedVideoAssetGroupCascadeDeletion(c *gin.Context, publicGroupID, projectName string) *UnifiedVideoMaterialError {
	group, groupErr := getLocalUnifiedVideoAssetGroup(c, publicGroupID, projectName)
	if groupErr != nil {
		if groupErr.StatusCode == http.StatusNotFound {
			return nil
		}
		return groupErr
	}
	if group.Status == model.VideoAssetGroupStatusDeleting && group.CascadeDeleteAt > 0 {
		return nil
	}
	if group.Status != model.VideoAssetGroupStatusActive && group.Status != model.VideoAssetGroupStatusFailed && group.Status != model.VideoAssetGroupStatusDeleting {
		return newUnifiedVideoMaterialError("asset_group_not_active", "The asset group cannot be deleted in its current state.", http.StatusConflict, nil)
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
		if channelErr == nil {
			group, channel, adapter, channelErr = ensureUnifiedVideoAssetGroupChannel(c, group, channel, adapter)
		} else if policy.allowCompatibleGroupRebind {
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
	selectedLibrary, err := resolveVideoMaterialLibrary(channel, adapter)
	if err != nil {
		return nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The asset channel is temporarily unavailable.", http.StatusServiceUnavailable, err)
	}
	assetInput := videoMaterialAssetInput{
		Name:      name,
		URL:       sourceURL,
		AssetType: assetType,
	}
	if group != nil {
		assetInput.UpstreamGroupID = group.UpstreamGroupID
	}
	assetInput, fallbackGroupErr := ensureVideoMaterialFallbackAssetGroup(c.Request.Context(), adapter, channel, c.GetInt("token_id"), assetInput)
	if fallbackGroupErr != nil {
		return nil, fallbackGroupErr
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
		MaterialLibraryID:  selectedLibrary.record.ID,
		MaterialLibraryKey: selectedLibrary.key,
		AssetType:          assetType,
		Status:             "pending",
		DisplayName:        name,
		SourceURL:          sourceURL,
	}
	var insertErr error
	for attempt := 0; ; attempt++ {
		if group == nil {
			insertErr = insertVideoAssetWithPublicIDRetry(asset, nil)
			break
		}
		insertErr = insertVideoAssetWithPublicIDRetry(asset, group)
		if !errors.Is(insertErr, model.ErrVideoAssetGroupBindingChanged) ||
			!policy.allowCompatibleGroupRebind || attempt >= videoMaterialGroupBindingReconcileAttempts {
			break
		}

		latestGroup, found, lookupErr := model.GetVideoAssetGroupByTokenAndPublicID(group.TokenID, group.PublicGroupID)
		if lookupErr != nil {
			return nil, unifiedVideoMaterialStorageError("asset_group_get_failed", "The asset group could not be queried. Please try again later.", lookupErr)
		}
		if !found || latestGroup == nil || latestGroup.Status != model.VideoAssetGroupStatusActive || !isTurboVideoCompatibleMaterialProvider(latestGroup.Provider) {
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
		selectedLibrary, err = resolveVideoMaterialLibrary(channel, adapter)
		if err != nil {
			return nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The asset channel is temporarily unavailable.", http.StatusServiceUnavailable, err)
		}
		asset.MaterialLibraryID = selectedLibrary.record.ID
		asset.MaterialLibraryKey = selectedLibrary.key
		// 重绑定后必须同步上游组 ID；否则占位记录虽然指向了新渠道，
		// 后续 CreateAsset 仍会把旧渠道的组 ID 发给新适配器。
		assetInput.UpstreamGroupID = group.UpstreamGroupID
		assetInput, fallbackGroupErr = ensureVideoMaterialFallbackAssetGroup(c.Request.Context(), adapter, channel, c.GetInt("token_id"), assetInput)
		if fallbackGroupErr != nil {
			return nil, fallbackGroupErr
		}
		if validator, ok := adapter.(videoMaterialAssetInputValidator); ok {
			if err := validator.ValidateAssetInput(assetInput); err != nil {
				return nil, invalidUnifiedVideoMaterialRequest(err)
			}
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
			return nil, newUnifiedVideoMaterialError("asset_group_binding_unavailable", "The target asset group binding is temporarily unavailable. Please try again later.", http.StatusServiceUnavailable, insertErr)
		}
		return nil, unifiedVideoMaterialStorageError("asset_create_failed", "The asset could not be created. Please try again later.", insertErr)
	}
	// 上游失败响应通常没有平台素材 ID；先把本地占位 ID放入请求上下文，
	// 让旁路素材日志仍能关联到原始 source_url。该值不参与上游请求。
	common.SetContextKey(c, constant.ContextKeyVideoMaterialPendingAssetID, asset.PublicAssetID)
	creation := &model.VideoAssetCreationAttempt{
		PublicAssetID: asset.PublicAssetID, SourceVideoAssetID: asset.ID, TargetTokenID: asset.TokenID,
		MaterialLibraryID: selectedLibrary.record.ID, ChannelID: channel.Id, Provider: adapter.Provider(),
		Operation: model.VideoAssetCreationOperationCreate, RequestID: requestIDFromContext(c.Request.Context()),
	}
	started, startErr := model.StartVideoAssetCreationAttempt(creation, "", asset.BindingVersion)
	if startErr != nil || !started {
		if startErr == nil {
			startErr = fmt.Errorf("asset creation attempt CAS was not applied")
		}
		return nil, unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", startErr)
	}
	asset.CreationAttemptID = creation.ID
	binding, adapterErr := createVideoMaterialAssetWithRetry(c.Request.Context(), adapter, channel, assetInput, &videoAssetCreationRetry{attempt: creation})
	asset.CreationAttemptID = creation.ID
	if adapterErr != nil {
		hasStructuredUpstreamError := strings.TrimSpace(adapterErr.UpstreamCode) != "" || strings.TrimSpace(adapterErr.UpstreamMessage) != ""
		if adapterErr.OutcomeUnknown {
			stateSaved, stateErr := model.UpdateVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID, model.VideoAssetUpdate{
				Error: common.GetPointer(adapterErr.Error()), ErrorCode: common.GetPointer(adapterErr.UpstreamCode),
				CreationAttemptStatus: model.VideoAssetCreationStatusUnknown,
			})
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
			Status:    common.GetPointer("failed"),
			Error:     common.GetPointer(adapterErr.Error()),
			ErrorCode: common.GetPointer(adapterErr.UpstreamCode),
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
	if groupErr := syncUnifiedVideoMaterialGroupBinding(c.Request.Context(), group, binding); groupErr != nil {
		// 上游素材已经创建成功，先保存素材映射，保证同一幂等键可以恢复成功结果，
		// 再向调用方报告组绑定持久化异常，避免重复调用上游 CreateAsset。
		if applyErr := applyUnifiedVideoMaterialBinding(c.Request.Context(), asset, binding, ""); applyErr != nil {
			return nil, unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", fmt.Errorf("save asset binding after group binding failure: %w", applyErr))
		}
		return nil, unifiedVideoMaterialStorageError("asset_group_state_save_failed", "The asset group state could not be saved. Please try again later.", groupErr)
	}
	if applyErr := applyUnifiedVideoMaterialBinding(c.Request.Context(), asset, binding, ""); applyErr != nil {
		return nil, unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", applyErr)
	}
	if _, err := registerPrimaryVideoAssetBinding(c.Request.Context(), channel, adapter, asset); err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_binding_save_failed", "The asset binding could not be saved. Please try again later.", err)
	}
	applyUnifiedVideoMaterialAssetRegions(c.Request.Context(), []*model.VideoAsset{asset})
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
	applyUnifiedVideoMaterialAssetRegions(c.Request.Context(), assets)
	return records, total, page, pageSize, nil
}

func GetUnifiedVideoAsset(c *gin.Context, publicAssetID, requestedProjectName string) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
	return getUnifiedVideoAsset(c, publicAssetID, requestedProjectName, false, true)
}

// GetUnifiedVideoAssetForUnifiedAPI 按统一 Action 契约查询真实上游状态。
// 上游明确不存在时返回 404，不以本地 stale 快照伪装为成功详情。
func GetUnifiedVideoAssetForUnifiedAPI(c *gin.Context, publicAssetID, requestedProjectName string) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
	return getUnifiedVideoAsset(c, publicAssetID, requestedProjectName, true, true)
}

func getUnifiedVideoAsset(c *gin.Context, publicAssetID, requestedProjectName string, strictUpstreamNotFound, routeByPriority bool) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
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
	// 错误响应没有 Result.Id，提前保留规范化公开 ID 供失败查询日志关联，避免额外读取请求体。
	common.SetContextKey(c, constant.ContextKeyVideoMaterialPendingAssetID, publicAssetID)
	projectName, projectErr := normalizeUnifiedVideoMaterialProjectName(requestedProjectName)
	if projectErr != nil {
		return nil, invalidUnifiedVideoMaterialRequest(projectErr)
	}
	asset, found, err := model.GetVideoAssetByTokenAndPublicID(c.GetInt("token_id"), publicAssetID)
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_get_failed", "The asset could not be queried. Please try again later.", err)
	}
	if !found || asset.ProjectName != projectName || asset.Status == model.VideoAssetStatusDeleting || asset.Status == model.VideoAssetStatusDeleted {
		if !strictUpstreamNotFound {
			return nil, unifiedVideoMaterialNotFound("The asset does not exist or is not accessible.")
		}
		return nil, unifiedVideoMaterialAssetNotFound("The asset does not exist or is not accessible.")
	}
	var group *model.VideoAssetGroup
	if asset.GroupID > 0 {
		group, found, err = model.GetVideoAssetGroupByTokenAndID(asset.TokenID, asset.GroupID)
		if err != nil {
			return nil, unifiedVideoMaterialStorageError("asset_get_failed", "The asset could not be queried. Please try again later.", err)
		}
		if !found || group.ProjectName != projectName || group.Status == model.VideoAssetGroupStatusDeleting || group.Status == model.VideoAssetGroupStatusDeleted {
			if !strictUpstreamNotFound {
				return nil, unifiedVideoMaterialNotFound("The asset does not exist or is not accessible.")
			}
			return nil, unifiedVideoMaterialAssetNotFound("The asset does not exist or is not accessible.")
		}
	}
	applyUnifiedVideoMaterialBindingContext(c, asset.ChannelID, asset.Provider)
	applyUnifiedVideoMaterialAssetRegions(c.Request.Context(), []*model.VideoAsset{asset})

	status := strings.ToLower(strings.TrimSpace(asset.Status))
	if routeByPriority && status != model.VideoAssetStatusRepairing && status != model.VideoAssetStatusRepairUnknown && status != model.VideoAssetStatusRepairFailed {
		return getRoutedUnifiedVideoAsset(c, asset, group)
	}
	if status == model.VideoAssetStatusRepairing && asset.RepairLeaseUntil <= common.GetTimestamp() {
		// 上次查询窗口结束只释放租约，候选 ID 仍保存在主素材中；后续详情必须继续修复，不能永久返回旧快照。
		repaired, repairErr := repairUnifiedVideoAssetForRead(c, asset, group)
		if repairErr != nil {
			if strictUpstreamNotFound && repairErr.Code == "asset_repair_in_progress" {
				var adapterErr *videoMaterialAdapterError
				if errors.As(repairErr.Cause, &adapterErr) && !errors.Is(adapterErr.Cause, context.DeadlineExceeded) && !errors.Is(adapterErr.Cause, context.Canceled) {
					// 上游明确查询失败仍进入 GetAsset 错误日志，不能被处理中响应掩盖。
					return nil, unifiedVideoMaterialUpstreamError("asset_get_failed", "The asset could not be queried. Please try again later.", adapterErr)
				}
				return processingUnifiedVideoAssetRecord(asset, group), nil
			}
			return nil, repairErr
		}
		if repaired != nil {
			return repaired, nil
		}
		return nil, newUnifiedVideoMaterialError("asset_channel_binding_unavailable", "The channel bound to this material resource is unavailable. Please contact the administrator.", http.StatusServiceUnavailable, nil)
	}
	if status == model.VideoAssetStatusRepairing && strictUpstreamNotFound {
		// 写租约只防止重复创建，不能阻断候选的只读查询。
		return readLeasedUnifiedVideoAsset(c, asset, group, nil)
	}
	refreshAllowed := status != model.VideoAssetStatusDeleting && status != model.VideoAssetStatusRepairing && status != model.VideoAssetStatusRepairFailed && status != model.VideoAssetStatusRepairUnknown &&
		!(status == "failed" && asset.ErrorCode == model.VideoAssetErrorPollTimeout)
	if !refreshAllowed || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		if timedOut, timeoutErr := expireUnifiedVideoAssetProcessing(c.Request.Context(), asset); timeoutErr != nil {
			return nil, timeoutErr
		} else if timedOut {
			return &UnifiedVideoAssetRecord{Asset: asset, Group: group}, nil
		}
		if unifiedVideoMaterialRequestRegion(c) != "" {
			if _, _, channelErr := loadBoundUnifiedVideoMaterialChannel(c, asset.ChannelID, asset.Provider); channelErr != nil {
				return nil, channelErr
			}
		}
		return &UnifiedVideoAssetRecord{Asset: asset, Group: group}, nil
	}
	boundChannel, _, bindingErr := loadVideoMaterialChannelBinding(asset.ChannelID, asset.Provider)
	if boundChannel != nil {
		c.Set("channel_name", boundChannel.Name)
		common.SetContextKey(c, constant.ContextKeyChannelStatusCodeMapping, boundChannel.GetStatusCodeMapping())
	}
	// 禁用渠道不能再发起详情查询。先用本地快照迁移到可用渠道，再查询新渠道的素材 ID；
	// Region 由目标渠道校验，不能让已失效的旧渠道配置阻断迁移。
	if bindingErr != nil || boundChannel == nil || boundChannel.Status != common.ChannelStatusEnabled {
		if timedOut, timeoutErr := expireUnifiedVideoAssetProcessing(c.Request.Context(), asset); timeoutErr != nil {
			return nil, timeoutErr
		} else if timedOut {
			return &UnifiedVideoAssetRecord{Asset: asset, Group: group}, nil
		}
		if repaired, repairErr := repairUnifiedVideoAssetForRead(c, asset, group); repairErr == nil && repaired != nil {
			return repaired, nil
		} else if repairErr != nil && strictUpstreamNotFound {
			return nil, repairErr
		}
		channelErr := bindingErr
		if channelErr == nil {
			channelErr = fmt.Errorf("bound material channel is disabled")
		}
		if strictUpstreamNotFound {
			return nil, newUnifiedVideoMaterialError(
				"asset_channel_binding_unavailable",
				"The channel bound to this material resource is unavailable. Please contact the administrator.",
				http.StatusServiceUnavailable,
				channelErr,
			)
		}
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
	if adapterErr != nil || binding == nil || strings.TrimSpace(binding.Status) == "pending" {
		// 优先采纳上游已完成或明确失败的结果；仍在处理或始终无法确认时才按累计时长结束。
		if timedOut, timeoutErr := expireUnifiedVideoAssetProcessing(c.Request.Context(), asset); timeoutErr != nil {
			return nil, timeoutErr
		} else if timedOut {
			return &UnifiedVideoAssetRecord{Asset: asset, Group: group}, nil
		}
	}
	if adapterErr != nil && adapterErr.NotFound && !adapterErr.OutcomeUnknown {
		if repaired, repairErr := repairUnifiedVideoAssetForRead(c, asset, group); repairErr == nil && repaired != nil {
			return repaired, nil
		} else if repairErr != nil && strictUpstreamNotFound {
			return nil, repairErr
		}
		updated, updateErr := model.UpdateVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID, model.VideoAssetUpdate{
			Status:                common.GetPointer("stale"),
			Error:                 common.GetPointer("upstream asset is not available"),
			RequireStatus:         common.GetPointer(asset.Status),
			RequireBindingVersion: common.GetPointer(asset.BindingVersion),
		})
		if updateErr != nil {
			return nil, unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", updateErr)
		}
		if updated {
			asset.Status = "stale"
			asset.Error = "upstream asset is not available"
		} else {
			latest, exists, lookupErr := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
			if lookupErr != nil {
				return nil, unifiedVideoMaterialStorageError("asset_get_failed", "The asset could not be queried. Please try again later.", lookupErr)
			}
			if exists && latest.BindingVersion != asset.BindingVersion && latest.Status == model.VideoAssetStatusCompleted {
				// 旧上游 ID的 NotFound 不能否定并发修复后已确认可用的新绑定。
				return &UnifiedVideoAssetRecord{Asset: latest, Group: group}, nil
			}
		}
		if strictUpstreamNotFound {
			return nil, unifiedVideoMaterialAssetNotFound("The asset does not exist or is not accessible.")
		}
	} else if adapterErr != nil && strings.TrimSpace(adapterErr.UpstreamCode) != "" && strings.TrimSpace(adapterErr.UpstreamMessage) != "" {
		if !strictUpstreamNotFound {
			logger.LogWarn(c.Request.Context(), fmt.Sprintf("refresh unified material failed token_id=%d asset_id=%s err=%v", asset.TokenID, asset.PublicAssetID, adapterErr))
			return &UnifiedVideoAssetRecord{Asset: asset, Group: group}, nil
		}
		return nil, unifiedVideoMaterialUpstreamError("asset_get_failed", "The asset could not be queried. Please try again later.", adapterErr)
	} else if adapterErr != nil {
		if !strictUpstreamNotFound {
			logger.LogWarn(c.Request.Context(), fmt.Sprintf("refresh unified material failed token_id=%d asset_id=%s err=%v", asset.TokenID, asset.PublicAssetID, adapterErr))
			return &UnifiedVideoAssetRecord{Asset: asset, Group: group}, nil
		}
		return nil, unifiedVideoMaterialUpstreamError("asset_get_failed", "The asset could not be queried. Please try again later.", adapterErr)
	} else if binding != nil {
		if applyErr := applyUnifiedVideoMaterialBinding(c.Request.Context(), asset, binding, ""); applyErr != nil {
			if errors.Is(applyErr, gorm.ErrRecordNotFound) {
				return nil, unifiedVideoMaterialAssetNotFound("The asset does not exist or is not accessible.")
			}
			return nil, unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", applyErr)
		}
		if _, snapshotErr := registerPrimaryVideoAssetBinding(c.Request.Context(), channel, adapter, asset); snapshotErr != nil {
			// 已激活结果不能因为可延后的快照补写失败而重新失败。
			logger.LogWarn(c.Request.Context(), fmt.Sprintf("register active material snapshot failed token_id=%d asset_id=%s err=%v", asset.TokenID, asset.PublicAssetID, snapshotErr))
		}
	}
	return &UnifiedVideoAssetRecord{Asset: asset, Group: group}, nil
}

// repairUnifiedVideoAssetForRead 在已登记素材的详情查询失败时尝试自愈。
// 官方公共素材没有本地 VideoAsset 记录，不会进入该流程；只有本地绑定素材才允许重传并替换绑定。
func repairUnifiedVideoAssetForRead(c *gin.Context, asset *model.VideoAsset, group *model.VideoAssetGroup) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
	if c == nil || asset == nil || asset.TokenID <= 0 || strings.TrimSpace(asset.PublicAssetID) == "" ||
		strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil, nil
	}

	targetChannelID := asset.ChannelID
	targetProvider := strings.TrimSpace(asset.Provider)
	if asset.Status == model.VideoAssetStatusRepairing && asset.RepairTargetChannelID > 0 && strings.TrimSpace(asset.RepairTargetProvider) != "" {
		// 已创建的候选属于原修复目标；只要目标仍可用，就继续确认它，避免默认渠道变化导致重复重传。
		targetChannelID = asset.RepairTargetChannelID
		targetProvider = asset.RepairTargetProvider
	}
	boundChannel, boundAdapter, bindingErr := loadVideoMaterialChannelBinding(targetChannelID, targetProvider)
	boundAvailable := bindingErr == nil && boundChannel != nil && boundChannel.Status == common.ChannelStatusEnabled && !boundChannel.ChannelInfo.IsMultiKey && boundAdapter != nil
	if boundAvailable {
		// 续查存量主记录候选同样受当前分组、固定渠道和 Region 约束。
		allowed, routeErr := selectUnifiedVideoMaterialCandidates(c, "", "")
		boundAvailable = false
		if routeErr == nil {
			for _, candidate := range allowed {
				if candidate.channel.Id == targetChannelID {
					boundAvailable = true
					break
				}
			}
		}
	}
	if !boundAvailable {
		// 候选渠道已不可查询时仍检查本轮期限，避免换渠道重置超时并无限重传。
		if timedOut, timeoutErr := expireUnifiedVideoAssetProcessing(c.Request.Context(), asset); timeoutErr != nil {
			return nil, timeoutErr
		} else if timedOut {
			return &UnifiedVideoAssetRecord{Asset: asset, Group: group}, nil
		}
	}
	if boundAvailable && asset.Status == model.VideoAssetStatusRepairing {
		targetChannelID = boundChannel.Id
		targetProvider = boundAdapter.Provider()
	} else {
		// 失效绑定按当前 Token 的分组和优先级重新选路，不能让旧组渠道覆盖选择。
		// 目标组由修复租约内的 selectVideoAssetGroupMaterialBinding 协调。
		targetChannel, targetAdapter, _, selectErr := selectUnifiedVideoMaterialChannel(c, "")
		if selectErr != nil {
			if selectErr.Code == "asset_channel_not_configured" || selectErr.Code == "asset_channel_unavailable" {
				return nil, nil
			}
			return nil, selectErr
		}
		targetChannelID = targetChannel.Id
		targetProvider = targetAdapter.Provider()
	}

	if _, _, channelErr := loadBoundUnifiedVideoMaterialChannel(c, targetChannelID, targetProvider); channelErr != nil {
		return nil, channelErr
	}
	requestID := c.GetString(common.RequestIdKey)
	bindings := map[string]string{asset.PublicAssetID: asset.UpstreamAssetID}
	repaired, repairErr := RepairUnifiedVideoAssets(
		c.Request.Context(), asset.TokenID, targetChannelID, targetProvider,
		bindings, bindings, requestID,
	)
	if repairErr != nil && repairErr.Code != model.VideoAssetErrorPollTimeout {
		return nil, repairErr
	}
	if !repaired && repairErr == nil {
		return nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is being restored. Please retry the query later.", http.StatusTooManyRequests, nil)
	}

	refreshed, found, err := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_get_failed", "The asset could not be queried. Please try again later.", err)
	}
	if !found || refreshed == nil {
		return nil, unifiedVideoMaterialAssetNotFound("The asset does not exist or is not accessible.")
	}
	applyUnifiedVideoMaterialBindingContext(c, refreshed.ChannelID, refreshed.Provider)
	var refreshedGroup *model.VideoAssetGroup
	if refreshed.GroupID > 0 {
		refreshedGroup, _, err = model.GetVideoAssetGroupByTokenAndID(refreshed.TokenID, refreshed.GroupID)
		if err != nil {
			return nil, unifiedVideoMaterialStorageError("asset_get_failed", "The asset could not be queried. Please try again later.", err)
		}
	}
	return &UnifiedVideoAssetRecord{Asset: refreshed, Group: refreshedGroup}, nil
}

func UpdateUnifiedVideoAsset(c *gin.Context, req dto.VolcArkUpdateAssetRequest) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
	if req.Name == nil {
		return nil, invalidUnifiedVideoMaterialRequest(fmt.Errorf("Name is required"))
	}
	name := strings.TrimSpace(*req.Name)
	if err := validateUnifiedVideoMaterialName(name); err != nil {
		return nil, invalidUnifiedVideoMaterialRequest(err)
	}
	// 修复租约期间只允许后台修复流程推进候选绑定。先读取本地状态，避免
	// 严格详情查询进入上游并把旧素材误判为更新失败。
	if publicAssetID, idErr := normalizeUnifiedVideoMaterialID(req.ID, "Id"); idErr == nil {
		asset, found, lookupErr := model.GetVideoAssetByTokenAndPublicID(c.GetInt("token_id"), publicAssetID)
		if lookupErr != nil {
			return nil, unifiedVideoMaterialStorageError("asset_get_failed", "The asset could not be queried. Please try again later.", lookupErr)
		}
		projectName, projectErr := normalizeUnifiedVideoMaterialProjectName(req.ProjectName)
		if projectErr == nil && found && asset.ProjectName == projectName && asset.Status == model.VideoAssetStatusRepairing {
			return nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is being restored and cannot be updated at this time.", http.StatusTooManyRequests, nil)
		}
	}
	record, assetErr := getUnifiedVideoAsset(c, req.ID, req.ProjectName, true, false)
	if assetErr != nil && assetErr.Code == "asset_channel_binding_unavailable" {
		// 停用渠道且没有替代渠道时，仍允许沿用本地快照管理历史素材名称。
		// 这里只兼容绑定不可用，不吞掉上游真实错误、权限错误或修复失败。
		record, assetErr = getUnifiedVideoAsset(c, req.ID, req.ProjectName, false, false)
	}
	if assetErr != nil {
		return nil, assetErr
	}
	if record.Asset.Status == model.VideoAssetStatusRepairing {
		return nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is being restored and cannot be updated at this time.", http.StatusTooManyRequests, nil)
	}
	supportsUpstreamUpdate, capabilityErr := canUpdateVideoMaterialAsset(videoMaterialAdapterForProvider(record.Asset.Provider), record.Asset)
	if capabilityErr != nil {
		return nil, unifiedVideoMaterialStorageError("asset_update_failed", "The asset could not be updated. Please try again later.", capabilityErr)
	}
	if supportsUpstreamUpdate {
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
	publicAssetID, idErr := normalizeUnifiedVideoMaterialID(publicAssetID, "Id")
	if idErr != nil {
		return invalidUnifiedVideoMaterialRequestWithArkCode(idErr, "InvalidParameter.AssetID")
	}
	projectName, projectErr := normalizeUnifiedVideoMaterialProjectName(projectName)
	if projectErr != nil {
		return invalidUnifiedVideoMaterialRequest(projectErr)
	}
	// 删除只读取本地快照，不能先查询上游，否则 NotFound 会错误触发素材重传。
	asset, found, err := model.GetVideoAssetByTokenAndPublicID(c.GetInt("token_id"), publicAssetID)
	if err != nil {
		return unifiedVideoMaterialStorageError("asset_get_failed", "The asset could not be queried. Please try again later.", err)
	}
	if !found || asset.ProjectName != projectName {
		return nil
	}
	applyUnifiedVideoMaterialBindingContext(c, asset.ChannelID, asset.Provider)
	if asset.Status == model.VideoAssetStatusRepairing {
		return newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is being restored and cannot be deleted at this time.", http.StatusTooManyRequests, nil)
	}
	if asset.Status == model.VideoAssetStatusDeleting {
		return newUnifiedVideoMaterialError("asset_delete_in_progress", "The asset deletion result is still being confirmed.", http.StatusConflict, nil)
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
	deleted, deleteErr := model.CompleteVideoAssetDeletion(asset.TokenID, asset.PublicAssetID)
	if deleteErr != nil || !deleted {
		if deleteErr == nil {
			deleteErr = fmt.Errorf("asset delete state transition was not applied")
		}
		return unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", deleteErr)
	}
	// 本地删除成功即为最终结果，上游失败不能恢复素材或影响重复删除。
	deleteVideoAssetUpstreamBindings(c.Request.Context(), claimedAsset)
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
		// 主绑定已经切换但目标 binding 可能尚未补齐，先统一协调一次，
		// 避免后续占位写入因缺少精确 binding 被误判为绑定变化。
		return ensureUnifiedVideoAssetGroupChannel(c, group, channel, adapter)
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

	targetChannel, targetAdapter, _, selectionErr := selectUnifiedVideoMaterialChannel(c, requiredProvider)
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

// ensureUnifiedVideoAssetGroupChannel 为目标物理素材库补齐组快照，不覆盖旧主绑定。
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
	library, err := resolveVideoMaterialLibrary(targetChannel, targetAdapter)
	if err != nil {
		return nil, nil, nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The asset channel is temporarily unavailable.", http.StatusServiceUnavailable, err)
	}
	if binding, found, bindingErr := model.GetVideoAssetGroupMaterialBinding(group.ID, library.key); bindingErr != nil {
		return nil, nil, nil, unifiedVideoMaterialStorageError("asset_group_binding_lookup_failed", "The asset group binding could not be queried. Please try again later.", bindingErr)
	} else if found && binding.Status == model.VideoAssetGroupBindingStatusUnknown {
		return nil, nil, nil, newUnifiedVideoMaterialError("asset_group_create_result_unknown", "The asset group creation result is unknown. Please do not retry immediately.", http.StatusBadGateway, nil)
	}
	selected, bindingErr := selectVideoAssetGroupMaterialBinding(c.Request.Context(), group, targetChannel, targetAdapter, library, c.GetString(common.RequestIdKey))
	if bindingErr != nil {
		return nil, nil, nil, bindingErr
	}
	logger.LogInfo(c.Request.Context(), fmt.Sprintf(
		"video material group binding selected token_id=%d group_id=%s source_channel_id=%d target_channel_id=%d target_provider=%s library_id=%d",
		group.TokenID, group.PublicGroupID, group.ChannelID, targetChannel.Id, targetAdapter.Provider(),
		library.record.ID,
	))
	return selected, targetChannel, targetAdapter, nil
}

// selectVideoAssetGroupMaterialBinding 为创建、更新和修复选择同一目标素材库快照，保留逻辑组原绑定。
func selectVideoAssetGroupMaterialBinding(ctx context.Context, group *model.VideoAssetGroup, channel *model.Channel, adapter videoMaterialAdapter, library *resolvedVideoMaterialLibrary, requestID string) (*model.VideoAssetGroup, *UnifiedVideoMaterialError) {
	upstreamGroupID, bindingErr := ensureTaskVideoAssetGroupBinding(ctx, channel, adapter, group, library, requestID)
	if bindingErr != nil {
		return nil, bindingErr
	}
	selected := *group
	selected.ChannelID = channel.Id
	selected.Provider = adapter.Provider()
	selected.UpstreamGroupID = upstreamGroupID
	selected.SelectedMaterialLibraryID = library.record.ID
	selected.SelectedMaterialLibraryKey = library.key
	return &selected, nil
}

func loadVideoMaterialChannelBinding(channelID int, provider string) (*model.Channel, videoMaterialAdapter, error) {
	if channelID <= 0 || strings.TrimSpace(provider) == "" {
		return nil, nil, fmt.Errorf("video material channel binding is invalid")
	}
	channel, err := model.GetChannelById(channelID, true)
	if err != nil {
		return nil, nil, fmt.Errorf("load video material channel binding: %w", err)
	}
	adapter, err := resolveBoundVideoMaterialAdapter(channel, provider)
	return channel, adapter, err
}

// resolveBoundVideoMaterialAdapter 校验渠道实际使用的适配器与持久化绑定一致。
func resolveBoundVideoMaterialAdapter(channel *model.Channel, provider string) (videoMaterialAdapter, error) {
	if channel == nil {
		return nil, fmt.Errorf("video material channel binding does not exist")
	}
	if channel.ChannelInfo.IsMultiKey {
		return nil, fmt.Errorf("bound video material channel uses an indeterminate credential")
	}
	adapter := videoMaterialAdapterForChannel(channel)
	if adapter == nil || adapter.Provider() != strings.TrimSpace(provider) {
		return nil, fmt.Errorf("bound video material adapter is unavailable")
	}
	if err := adapter.ValidateChannel(channel); err != nil {
		return nil, fmt.Errorf("validate bound video material channel: %w", err)
	}
	return adapter, nil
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
	if regionErr := validateUnifiedVideoMaterialChannelRegion(c, channel, adapter); regionErr != nil {
		return nil, nil, regionErr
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
	if regionErr := validateUnifiedVideoMaterialChannelRegion(c, channel, adapter); regionErr != nil {
		return nil, nil, regionErr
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

func applyUnifiedVideoMaterialBinding(ctx context.Context, asset *model.VideoAsset, binding *videoMaterialAssetBinding, replacementPublicAssetID string) error {
	if asset == nil || binding == nil {
		return fmt.Errorf("asset binding is missing")
	}
	status := strings.TrimSpace(binding.Status)
	if status == "" {
		status = "pending"
	}
	update := model.VideoAssetUpdate{
		UpstreamRecordID:      common.GetPointer(binding.UpstreamRecordID),
		UpstreamAssetID:       common.GetPointer(binding.UpstreamAssetID),
		UpstreamAssetURL:      common.GetPointer(binding.UpstreamAssetURL),
		Status:                common.GetPointer(status),
		RawResponse:           common.GetPointer(binding.RawResponse),
		ErrorCode:             common.GetPointer(binding.ErrorCode),
		Error:                 common.GetPointer(binding.Error),
		NextPollAt:            common.GetPointer(binding.NextPollAt),
		RequireStatus:         common.GetPointer(asset.Status),
		RequireBindingVersion: common.GetPointer(asset.BindingVersion),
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
		if model.NormalizeVideoAssetID(asset.UpstreamAssetID) != "" {
			latest, found, lookupErr := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
			if lookupErr != nil {
				return lookupErr
			}
			if !found {
				return gorm.ErrRecordNotFound
			}
			if latest.BindingVersion != asset.BindingVersion || latest.Status != asset.Status {
				// 详情查询落后于修复或删除时返回最新记录，不能回写旧快照或制造内部 500。
				*asset = *latest
				return nil
			}
		}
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
func syncUnifiedVideoMaterialGroupBinding(ctx context.Context, group *model.VideoAssetGroup, binding *videoMaterialAssetBinding) error {
	if group == nil || binding == nil {
		return nil
	}
	upstreamGroupID := strings.TrimSpace(binding.UpstreamGroupID)
	if upstreamGroupID == "" || upstreamGroupID == strings.TrimSpace(group.UpstreamGroupID) {
		return nil
	}
	if group.SelectedMaterialLibraryID > 0 && strings.TrimSpace(group.SelectedMaterialLibraryKey) != "" {
		updated, err := model.UpdateActiveVideoAssetGroupMaterialBinding(
			group.ID, group.SelectedMaterialLibraryKey, group.UpstreamGroupID, upstreamGroupID,
		)
		if err != nil {
			return err
		}
		if !updated {
			current, found, lookupErr := model.GetVideoAssetGroupMaterialBinding(group.ID, group.SelectedMaterialLibraryKey)
			if lookupErr != nil {
				return lookupErr
			}
			// 上游素材已成功创建；组补登记输给并发操作时保留新素材映射，不覆盖租约或重复上传。
			logger.LogWarn(ctx, fmt.Sprintf("video material group replacement deferred token_id=%d group_id=%s channel_id=%d", group.TokenID, group.PublicGroupID, group.ChannelID))
			if found && current.Status == model.VideoAssetGroupBindingStatusActive && strings.TrimSpace(current.UpstreamGroupID) != "" {
				group.UpstreamGroupID = current.UpstreamGroupID
			}
			return nil
		}
	}
	// WARNING: 条件更新未命中可能是跨渠道投影或并发重建，不能再无条件覆盖主组。
	_, _, err := model.RebindActiveVideoAssetGroup(group.TokenID, group.PublicGroupID,
		model.VideoAssetGroupBinding{ChannelID: group.ChannelID, Provider: group.Provider, UpstreamGroupID: group.UpstreamGroupID},
		model.VideoAssetGroupBinding{ChannelID: group.ChannelID, Provider: group.Provider, UpstreamGroupID: upstreamGroupID})
	if err != nil {
		return err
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
		if err.NotFound && !err.OutcomeUnknown {
			statusCode = http.StatusNotFound
		} else if err.StatusCode >= http.StatusBadRequest && err.StatusCode <= 599 {
			statusCode = err.StatusCode
		}
		// 写入结果是否确定只控制恢复策略，不应遮盖已收到的真实 5xx 错误。
		// 无上游响应时使用公开兜底文案，网络异常原文留在 Cause 和请求关联日志中。
		code, message = VideoMaterialPublicErrorText(err.UpstreamCode, err.UpstreamMessage, code, message)
	}
	materialErr := newUnifiedVideoMaterialError(code, message, statusCode, err)
	if err != nil && err.StatusCode >= http.StatusBadRequest {
		materialErr.upstreamResponseBody = append([]byte(nil), err.ResponseBody...)
	}
	return materialErr
}

func unifiedVideoMaterialCreateUpstreamError(err *videoMaterialAdapterError) *UnifiedVideoMaterialError {
	return unifiedVideoMaterialUpstreamError("asset_create_failed", "The asset could not be created. Check the request parameters and try again.", err)
}
