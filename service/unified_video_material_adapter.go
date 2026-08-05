package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/tidwall/gjson"
)

type videoMaterialGroupInput struct {
	Name        string
	Description string
	GroupType   string
}

type videoMaterialAssetInput struct {
	UpstreamGroupID string
	Name            string
	URL             string
	AssetType       string
}

type videoMaterialAssetBinding struct {
	UpstreamGroupID  string
	UpstreamRecordID string
	UpstreamAssetID  string
	UpstreamAssetURL string
	Status           string
	RawResponse      string
	Error            string
	NextPollAt       int64
}

type videoMaterialAdapterError struct {
	Cause           error
	StatusCode      int
	ResponseBody    []byte
	UpstreamMessage string
	OutcomeUnknown  bool
	NotFound        bool
	// RetryableCreate 仅在上游明确拒绝创建且错误属于瞬时下载失败时设置。
	// CreateAsset 不是天然幂等操作，结果未知的网络错误严禁设置该标记。
	RetryableCreate bool
	// CapacityExhausted 只允许由适配器按真实上游样本中的结构化错误分类。
	// 未确认结构化错误码时必须保持 false，禁止按模糊文案触发素材淘汰。
	CapacityExhausted bool
}

// normalizedVideoMaterialUpstreamMessage 只提取可公开的上游错误码和文案，
// 不返回原始响应，避免把供应商内部 ID 或其它私有字段带到统一协议。
func normalizedVideoMaterialUpstreamMessage(body []byte) string {
	message := strings.TrimSpace(videoMaterialResponseError(body))
	code := ""
	for _, path := range []string{"error.code", "code", "data.error.code", "data.code"} {
		value := gjson.GetBytes(body, path)
		if value.Exists() && value.Type == gjson.String {
			code = strings.TrimSpace(value.String())
			if code != "" {
				break
			}
		}
	}
	if code == "" {
		return message
	}
	if message == "" || message == code {
		return code
	}
	return code + ": " + message
}

func (e *videoMaterialAdapterError) Error() string {
	if e == nil || e.Cause == nil {
		return "video material upstream request failed"
	}
	return e.Cause.Error()
}

type videoMaterialAdapter interface {
	Provider() string
	ValidateChannel(channel *model.Channel) error
	CreateGroup(ctx context.Context, channel *model.Channel, input videoMaterialGroupInput) (string, *videoMaterialAdapterError)
	DeleteGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string) *videoMaterialAdapterError
	CreateAsset(ctx context.Context, channel *model.Channel, input videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError)
	RefreshAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) (*videoMaterialAssetBinding, *videoMaterialAdapterError)
	DeleteAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError
}

// 上游并非都支持素材名称更新。统一层只对实现该能力的适配器发起远端更新，
// 其余渠道继续保持平台本地更新语义。
type videoMaterialGroupUpdater interface {
	UpdateGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string, input videoMaterialGroupInput) *videoMaterialAdapterError
}

type videoMaterialAssetUpdater interface {
	UpdateAsset(ctx context.Context, channel *model.Channel, upstreamAssetID, name string) *videoMaterialAdapterError
}

// videoMaterialCapacityReclaimer 是上游容量回收的可选协议能力。
// 是否清理、是否重放以及重放次数由统一层控制，适配器只执行上游协议操作。
type videoMaterialCapacityReclaimer interface {
	reclaimAssetCapacity(ctx context.Context, channel *model.Channel) bool
}

// videoMaterialTaskSubmitRefresher 标记需要在任务提交前按需确认 pending 状态的适配器。
// 统一层只消费能力，不识别具体 Provider，避免新增渠道时修改公共任务编排。
type videoMaterialTaskSubmitRefresher interface {
	refreshPendingAssetOnTaskSubmit()
}

// videoMaterialAssetPublicURLResolver 从适配器私有响应中提取官方素材访问地址。
// 返回值仍会经过统一层 HTTP(S) 校验，禁止借此暴露上游素材 ID。
type videoMaterialAssetPublicURLResolver interface {
	publicAssetURL(asset *model.VideoAsset) string
}

type videoMaterialAdapterRegistration struct {
	ChannelType int
	Factory     func() videoMaterialAdapter
}

// videoMaterialAdapterRegistry 是统一素材层唯一的渠道注册入口。
// 新渠道实现适配器后只需在此注册，渠道选择与适配器查找会自动复用统一编排。
var videoMaterialAdapterRegistry = []videoMaterialAdapterRegistration{
	{ChannelType: constant.ChannelTypeTurboVideo, Factory: func() videoMaterialAdapter { return turboVideoMaterialAdapter{} }},
	{ChannelType: constant.ChannelTypeVVDance, Factory: func() videoMaterialAdapter { return vvdanceVideoMaterialAdapter{} }},
	{ChannelType: constant.ChannelTypeECloudDance, Factory: func() videoMaterialAdapter { return ecloudDanceVideoMaterialAdapter{} }},
	{ChannelType: constant.ChannelTypeBytePlusDance, Factory: func() videoMaterialAdapter { return bytePlusDanceVideoMaterialAdapter{} }},
}

// IsUnifiedVideoMaterialProvider 判断素材记录是否属于已注册的统一素材适配器。
func IsUnifiedVideoMaterialProvider(provider string) bool {
	return videoMaterialAdapterForProvider(provider) != nil
}

// UnifiedVideoMaterialProviderForChannel 返回渠道当前注册的素材 Provider。
func UnifiedVideoMaterialProviderForChannel(channel *model.Channel) (string, bool) {
	adapter := videoMaterialAdapterForChannel(channel)
	if adapter == nil {
		return "", false
	}
	provider := strings.TrimSpace(adapter.Provider())
	return provider, provider != ""
}

// UnifiedVideoMaterialAssetPublicURL 返回官方素材详情中的可访问 URL。
// 仅允许适配器确认得到的 HTTP(S) 地址；缺失或非法时继续返回平台素材 ID，
// 避免把 asset://<upstream-id> 或客户上传源地址暴露给调用方。
func UnifiedVideoMaterialAssetPublicURL(asset *model.VideoAsset) string {
	if asset == nil {
		return ""
	}
	if publicURL := normalizeVideoMaterialPublicURL(asset.UpstreamAssetURL); publicURL != "" {
		return publicURL
	}
	adapter := videoMaterialAdapterForProvider(asset.Provider)
	resolver, ok := adapter.(videoMaterialAssetPublicURLResolver)
	if !ok {
		return asset.PublicAssetURL()
	}
	if publicURL := normalizeVideoMaterialPublicURL(resolver.publicAssetURL(asset)); publicURL != "" {
		return publicURL
	}
	return asset.PublicAssetURL()
}

func normalizeVideoMaterialPublicURL(value string) string {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.User != nil || parsed.Hostname() == "" ||
		(!strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https")) {
		return ""
	}
	return parsed.String()
}

func registeredVideoMaterialProviders() []string {
	providers := make([]string, 0, len(videoMaterialAdapterRegistry))
	seen := make(map[string]struct{}, len(videoMaterialAdapterRegistry))
	for _, registration := range videoMaterialAdapterRegistry {
		if registration.Factory == nil {
			continue
		}
		adapter := registration.Factory()
		if adapter == nil {
			continue
		}
		provider := strings.TrimSpace(adapter.Provider())
		if provider == "" {
			continue
		}
		if _, exists := seen[provider]; exists {
			continue
		}
		seen[provider] = struct{}{}
		providers = append(providers, provider)
	}
	return providers
}

// createVideoMaterialAssetWithRetry 对适配器明确标记的瞬时创建失败重放一次。
// 首次请求已被上游确定拒绝，因此不会在结果未知时制造重复素材。
func createVideoMaterialAssetWithRetry(ctx context.Context, adapter videoMaterialAdapter, channel *model.Channel, input videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	binding, adapterErr := adapter.CreateAsset(ctx, channel, input)
	if adapterErr == nil || adapterErr.OutcomeUnknown {
		return binding, adapterErr
	}
	replay := false
	if adapterErr.RetryableCreate {
		channelID := 0
		if channel != nil {
			channelID = channel.Id
		}
		logger.LogWarn(ctx, fmt.Sprintf(
			"retrying video material asset create after transient upstream download failure channel_id=%d provider=%q status_code=%d",
			channelID, adapter.Provider(), adapterErr.StatusCode,
		))
		replay = true
	} else if adapterErr.CapacityExhausted {
		reclaimer, ok := adapter.(videoMaterialCapacityReclaimer)
		replay = ok && reclaimer.reclaimAssetCapacity(ctx, channel)
	}
	if !replay {
		return binding, adapterErr
	}
	return adapter.CreateAsset(withUnifiedVideoMaterialReplayLogging(ctx), channel, input)
}

func videoMaterialAdapterForChannel(channel *model.Channel) videoMaterialAdapter {
	if channel == nil {
		return nil
	}
	for _, registration := range videoMaterialAdapterRegistry {
		if registration.ChannelType == channel.Type && registration.Factory != nil {
			return registration.Factory()
		}
	}
	return nil
}

func videoMaterialAdapterForProvider(provider string) videoMaterialAdapter {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return nil
	}
	for _, registration := range videoMaterialAdapterRegistry {
		if registration.Factory == nil {
			continue
		}
		adapter := registration.Factory()
		if adapter != nil && adapter.Provider() == provider {
			return adapter
		}
	}
	return nil
}

type turboVideoMaterialAdapter struct{}

func (turboVideoMaterialAdapter) Provider() string {
	return model.VideoAssetProviderTurboVideo
}

func (turboVideoMaterialAdapter) refreshPendingAssetOnTaskSubmit() {}

func (turboVideoMaterialAdapter) publicAssetURL(asset *model.VideoAsset) string {
	if asset == nil {
		return ""
	}
	return videoMaterialResponseAssetURL([]byte(asset.RawResponse))
}

func (turboVideoMaterialAdapter) ValidateChannel(channel *model.Channel) error {
	if channel == nil || channel.Type != constant.ChannelTypeTurboVideo || channel.ChannelInfo.IsMultiKey {
		return fmt.Errorf("invalid stateful material channel")
	}
	if _, err := videoMaterialChannelKey(channel); err != nil {
		return err
	}
	if videoMaterialBaseURL(channel) == "" {
		return fmt.Errorf("material base URL is empty")
	}
	return nil
}

func (a turboVideoMaterialAdapter) CreateGroup(ctx context.Context, channel *model.Channel, input videoMaterialGroupInput) (string, *videoMaterialAdapterError) {
	body, err := common.Marshal(videoMaterialGroupRequest{
		Name:        common.GetPointer(input.Name),
		Description: common.GetPointer(input.Description),
	})
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, http.MethodPost, "/api/v1/groups", body)
	if requestErr != nil {
		return "", requestErr
	}
	groupID := videoMaterialResponseAssetID(response.Body)
	if groupID == "" {
		return "", &videoMaterialAdapterError{Cause: fmt.Errorf("upstream response is missing group id"), OutcomeUnknown: true}
	}
	return groupID, nil
}

func (a turboVideoMaterialAdapter) UpdateGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string, input videoMaterialGroupInput) *videoMaterialAdapterError {
	if strings.TrimSpace(upstreamGroupID) == "" {
		return nil
	}
	body, err := common.Marshal(videoMaterialGroupRequest{
		Name:        common.GetPointer(input.Name),
		Description: common.GetPointer(input.Description),
	})
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.do(ctx, channel, http.MethodPut, "/api/v1/groups/"+url.PathEscape(upstreamGroupID), body)
	return requestErr
}

func (a turboVideoMaterialAdapter) DeleteGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string) *videoMaterialAdapterError {
	if strings.TrimSpace(upstreamGroupID) == "" {
		return nil
	}
	_, requestErr := a.do(ctx, channel, http.MethodDelete, "/api/v1/groups/"+url.PathEscape(upstreamGroupID), nil)
	if requestErr != nil && requestErr.NotFound {
		return nil
	}
	return requestErr
}

func (a turboVideoMaterialAdapter) CreateAsset(ctx context.Context, channel *model.Channel, input videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	resolvedGroupID := strings.TrimSpace(input.UpstreamGroupID)
	var upstreamGroupID *string
	if resolvedGroupID != "" {
		upstreamGroupID = common.GetPointer(resolvedGroupID)
	}
	body, err := common.Marshal(videoMaterialAssetCreateRequest{
		GroupID:   upstreamGroupID,
		AssetType: common.GetPointer(input.AssetType),
		URL:       common.GetPointer(input.URL),
		Name:      common.GetPointer(input.Name),
	})
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, http.MethodPost, "/api/v1/assets", body)
	if requestErr != nil && isTurboVideoMissingGroupError(requestErr, resolvedGroupID, input.URL) {
		// 新旧 Turbo 素材库对 group_id 的要求不同。只有上游明确报告缺组时才创建内部兜底组，
		// 避免把普通的 URL 或素材参数错误误判为组失效并产生无意义的上游资源。
		fallbackGroupID, groupErr := a.CreateGroup(ctx, channel, videoMaterialGroupInput{
			Name:      "material-" + strings.ToLower(common.GetRandomString(12)),
			GroupType: model.VideoAssetGroupTypeAIGC,
		})
		if groupErr != nil {
			return nil, groupErr
		}
		resolvedGroupID = fallbackGroupID
		body, err = common.Marshal(videoMaterialAssetCreateRequest{
			GroupID:   common.GetPointer(resolvedGroupID),
			AssetType: common.GetPointer(input.AssetType),
			URL:       common.GetPointer(input.URL),
			Name:      common.GetPointer(input.Name),
		})
		if err != nil {
			return nil, &videoMaterialAdapterError{Cause: err}
		}
		logger.LogWarn(ctx, fmt.Sprintf("turbo material group unavailable, retrying asset create with replacement group channel_id=%d", channel.Id))
		response, requestErr = a.do(ctx, channel, http.MethodPost, "/api/v1/assets", body)
	}
	if requestErr != nil {
		requestErr.RetryableCreate = isTurboVideoRetryableAssetCreateError(requestErr)
		return nil, requestErr
	}
	assetID := videoMaterialResponseAssetID(response.Body)
	if assetID == "" {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("upstream response is missing asset id"), OutcomeUnknown: true}
	}
	return &videoMaterialAssetBinding{
		UpstreamGroupID:  resolvedGroupID,
		UpstreamAssetID:  assetID,
		UpstreamAssetURL: model.VideoAssetURLPrefix + assetID,
		Status:           normalizeTurboVideoAssetStatus(videoMaterialResponseStatus(response.Body)),
		RawResponse:      string(response.Body),
		Error:            videoMaterialResponseError(response.Body),
	}, nil
}

func isTurboVideoRetryableAssetCreateError(err *videoMaterialAdapterError) bool {
	if err == nil || err.OutcomeUnknown || err.StatusCode != http.StatusBadRequest {
		return false
	}
	message := strings.ToLower(strings.TrimSpace(err.UpstreamMessage))
	if !strings.Contains(message, "invalidparameter.downloadfailed") {
		return false
	}
	return strings.Contains(message, "timeout") || strings.Contains(message, "timed out")
}

func isTurboVideoMissingGroupError(err *videoMaterialAdapterError, upstreamGroupID, sourceURL string) bool {
	if err == nil || len(err.ResponseBody) == 0 {
		return false
	}
	// 已知新素材库会把缺少 group_id 和 URL 合并为同一错误。只有调用方已经提供合法 URL 时，
	// 才能把该错误归因于缺组，防止掩盖客户自己的 URL 参数问题。
	message := strings.ToLower(strings.TrimSpace(videoMaterialResponseError(err.ResponseBody)))
	if strings.TrimSpace(sourceURL) == "" {
		return false
	}
	if (err.StatusCode == http.StatusBadRequest || err.StatusCode == http.StatusUnprocessableEntity) &&
		strings.Contains(message, "group_id and url are required") {
		return true
	}
	if strings.TrimSpace(upstreamGroupID) == "" {
		return false
	}
	if err.StatusCode == http.StatusForbidden {
		return strings.Contains(message, "group not owned") && strings.Contains(message, "ownership: not found")
	}
	if err.StatusCode == http.StatusNotFound && message == "material resource not found" {
		return true
	}
	return (err.StatusCode == http.StatusBadRequest || err.StatusCode == http.StatusForbidden ||
		err.StatusCode == http.StatusNotFound || err.StatusCode == http.StatusUnprocessableEntity) &&
		strings.Contains(message, "group") &&
		(strings.Contains(message, "not found") || strings.Contains(message, "does not exist") || strings.Contains(message, "not owned"))
}

func (a turboVideoMaterialAdapter) RefreshAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil, nil
	}
	response, requestErr := a.do(ctx, channel, http.MethodGet, "/api/v1/assets/"+url.PathEscape(asset.UpstreamAssetID), nil)
	if requestErr != nil {
		return nil, requestErr
	}
	upstreamAssetID := videoMaterialResponseAssetID(response.Body)
	if upstreamAssetID == "" {
		upstreamAssetID = asset.UpstreamAssetID
	}
	return &videoMaterialAssetBinding{
		UpstreamAssetID:  upstreamAssetID,
		UpstreamAssetURL: model.VideoAssetURLPrefix + upstreamAssetID,
		Status:           normalizeTurboVideoAssetStatus(videoMaterialResponseStatus(response.Body)),
		RawResponse:      string(response.Body),
		Error:            videoMaterialResponseError(response.Body),
	}, nil
}

func (a turboVideoMaterialAdapter) UpdateAsset(ctx context.Context, channel *model.Channel, upstreamAssetID, name string) *videoMaterialAdapterError {
	if strings.TrimSpace(upstreamAssetID) == "" {
		return nil
	}
	body, err := common.Marshal(videoMaterialAssetUpdateRequest{Name: common.GetPointer(name)})
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.do(ctx, channel, http.MethodPut, "/api/v1/assets/"+url.PathEscape(upstreamAssetID), body)
	return requestErr
}

func (a turboVideoMaterialAdapter) DeleteAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil
	}
	_, requestErr := a.do(ctx, channel, http.MethodDelete, "/api/v1/assets/"+url.PathEscape(asset.UpstreamAssetID), nil)
	if requestErr != nil && requestErr.NotFound {
		return nil
	}
	return requestErr
}

func (a turboVideoMaterialAdapter) do(ctx context.Context, channel *model.Channel, method, requestPath string, body []byte) (*VideoMaterialProxyResponse, *videoMaterialAdapterError) {
	if err := a.ValidateChannel(channel); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	key, err := videoMaterialChannelKey(channel)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	client, err := GetHttpClientWithProxy(strings.TrimSpace(channel.GetSetting().Proxy))
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	if client == nil {
		client = http.DefaultClient
	}
	target := videoMaterialBaseURL(channel) + requestPath
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	upstreamCall := beginUnifiedVideoMaterialUpstreamCall(ctx, channel, a.Provider(), method, target, body)
	response, err := executeVideoMaterialRequest(client, req)
	if err != nil {
		upstreamCall.finish(ctx, 0, nil, err)
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	upstreamCall.finish(ctx, response.StatusCode, response.Body, nil)
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, &videoMaterialAdapterError{
			Cause:           fmt.Errorf("upstream HTTP %d", response.StatusCode),
			StatusCode:      response.StatusCode,
			ResponseBody:    append([]byte(nil), response.Body...),
			UpstreamMessage: normalizedVideoMaterialUpstreamMessage(response.Body),
			OutcomeUnknown:  response.StatusCode >= http.StatusInternalServerError,
			NotFound:        response.StatusCode == http.StatusNotFound,
		}
	}
	return response, nil
}

type vvdanceVideoMaterialAdapter struct{}

const vvdanceAssetCapacityCleanupLeaseTTL = time.Minute

func (vvdanceVideoMaterialAdapter) Provider() string {
	return model.VideoAssetProviderVVDance
}

func (vvdanceVideoMaterialAdapter) ValidateChannel(channel *model.Channel) error {
	if channel == nil || channel.Type != constant.ChannelTypeVVDance || channel.ChannelInfo.IsMultiKey {
		return fmt.Errorf("invalid stateful material channel")
	}
	_, err := newVVDanceAssetClient(channel)
	return err
}

func (vvdanceVideoMaterialAdapter) CreateGroup(context.Context, *model.Channel, videoMaterialGroupInput) (string, *videoMaterialAdapterError) {
	return "", nil
}

func (vvdanceVideoMaterialAdapter) DeleteGroup(context.Context, *model.Channel, string) *videoMaterialAdapterError {
	return nil
}

func (a vvdanceVideoMaterialAdapter) CreateAsset(ctx context.Context, channel *model.Channel, input videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	client, err := newVVDanceAssetClient(channel)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	req := dto.VVDanceAssetCreateRequest{
		Kind: strings.ToLower(input.AssetType),
		Name: input.Name,
		URL:  input.URL,
	}
	body, err := common.Marshal(req)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	statusCode, responseBody, err := client.do(ctx, http.MethodPost, vvdanceAssetPath, nil, body)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	requestErr := vvdanceAssetCreateResponseError(statusCode, responseBody)
	if requestErr != nil {
		return nil, requestErr
	}
	upstreamAsset, err := parseVVDanceCreateResponse(responseBody)
	if err != nil || (upstreamAsset.ID == "" && upstreamAsset.AssetID == "") {
		if err == nil {
			err = fmt.Errorf("upstream response is missing asset identity")
		}
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	binding := vvdanceAssetBinding(upstreamAsset, responseBody)
	if binding.Status == "pending" {
		binding.NextPollAt = common.GetTimestamp() + int64(vvdanceAssetInitialPollDelay/time.Second)
	}
	return binding, nil
}

func (vvdanceVideoMaterialAdapter) reclaimAssetCapacity(ctx context.Context, channel *model.Channel) bool {
	if channel == nil {
		return false
	}
	client, err := newVVDanceAssetClient(channel)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("vvdance asset capacity client initialization failed channel_id=%d err=%v", channel.Id, err))
		return false
	}
	leaseName := fmt.Sprintf("asset-capacity-channel-%d", channel.Id)
	leaseOwner := requestIDFromContext(ctx) + ":" + strings.ToLower(common.GetRandomString(12))
	locked, err := model.AcquireNamedLease(ctx, leaseName, leaseOwner, vvdanceAssetCapacityCleanupLeaseTTL)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("vvdance asset capacity lease failed channel_id=%d err=%v", channel.Id, err))
		return false
	}
	if !locked {
		return false
	}
	defer func() {
		if releaseErr := model.ReleaseNamedLease(context.WithoutCancel(ctx), leaseName, leaseOwner); releaseErr != nil {
			logger.LogWarn(ctx, fmt.Sprintf("vvdance asset capacity lease release failed channel_id=%d err=%v", channel.Id, releaseErr))
		}
	}()

	cleanupCtx := withUnifiedVideoMaterialUpstreamStage(ctx, "CapacityCleanup")
	deletedAssetID, err := deleteLastVVDanceUpstreamAsset(cleanupCtx, client)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("vvdance asset capacity cleanup failed channel_id=%d err=%v", channel.Id, err))
		return false
	}
	if err := model.MarkVVDanceAssetMappingsStale(channel.Id, deletedAssetID); err != nil {
		// 上游容量已经释放，不能因本地审计状态更新失败阻断当前素材创建；
		// 旧素材后续仍会通过“上游素材不存在”路径触发按需修复。
		logger.LogWarn(ctx, fmt.Sprintf("vvdance evicted asset mapping update failed channel_id=%d err=%v", channel.Id, err))
	}
	return true
}

func vvdanceAssetCreateResponseError(statusCode int, responseBody []byte) *videoMaterialAdapterError {
	if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices && vvdanceResponseSucceeded(responseBody) {
		return nil
	}
	cause := fmt.Errorf("upstream rejected asset create")
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		cause = fmt.Errorf("upstream HTTP %d", statusCode)
	}
	return &videoMaterialAdapterError{
		Cause:             cause,
		StatusCode:        statusCode,
		ResponseBody:      append([]byte(nil), responseBody...),
		UpstreamMessage:   normalizedVVDanceAssetUpstreamMessage(responseBody),
		OutcomeUnknown:    statusCode >= http.StatusInternalServerError,
		NotFound:          statusCode == http.StatusNotFound,
		CapacityExhausted: isVVDanceAssetCapacityExhausted(statusCode, responseBody),
	}
}

func normalizedVVDanceAssetUpstreamMessage(body []byte) string {
	if message := normalizedVideoMaterialUpstreamMessage(body); message != "" {
		return message
	}
	code := strings.TrimSpace(gjson.GetBytes(body, "ResponseMetadata.Error.Code").String())
	message := strings.TrimSpace(gjson.GetBytes(body, "ResponseMetadata.Error.Message").String())
	if code == "" {
		return message
	}
	if message == "" || message == code {
		return code
	}
	return code + ": " + message
}

func isVVDanceAssetCapacityExhausted(statusCode int, body []byte) bool {
	if statusCode != http.StatusConflict {
		return false
	}
	for _, path := range []string{"error.code", "code", "data.error.code", "data.code", "ResponseMetadata.Error.Code"} {
		if strings.EqualFold(strings.TrimSpace(gjson.GetBytes(body, path).String()), "LOCAL_ASSET_LIMIT_REACHED") {
			return true
		}
	}
	for _, path := range []string{"error.message", "message", "data.error.message", "data.message", "ResponseMetadata.Error.Message"} {
		message := strings.TrimSpace(gjson.GetBytes(body, path).String())
		if strings.EqualFold(message, "LOCAL_ASSET_LIMIT_REACHED") || strings.HasPrefix(strings.ToUpper(message), "LOCAL_ASSET_LIMIT_REACHED:") {
			return true
		}
	}
	return false
}

func (a vvdanceVideoMaterialAdapter) RefreshAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	if asset == nil || asset.Status != "pending" || strings.TrimSpace(asset.UpstreamRecordID) == "" {
		return nil, nil
	}
	client, err := newVVDanceAssetClient(channel)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	upstreamAsset, raw, err := client.findByRecordID(ctx, asset.UpstreamRecordID, asset.DisplayName)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	if upstreamAsset == nil {
		return nil, nil
	}
	return vvdanceAssetBinding(*upstreamAsset, raw), nil
}

func (vvdanceVideoMaterialAdapter) DeleteAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil
	}
	count, err := model.CountActiveVVDanceAssetMappings(channel.Id, asset.UpstreamAssetID)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	if count > 1 {
		return nil
	}
	client, err := newVVDanceAssetClient(channel)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	if err := deleteVVDanceUpstreamAssets(ctx, client, []string{asset.UpstreamAssetID}); err != nil {
		var deleteErr *vvdanceAssetDeleteError
		outcomeUnknown := true
		statusCode := 0
		var responseBody []byte
		if errors.As(err, &deleteErr) {
			outcomeUnknown = deleteErr.outcomeUnknown
			statusCode = deleteErr.statusCode
			responseBody = append([]byte(nil), deleteErr.responseBody...)
		}
		return &videoMaterialAdapterError{
			Cause:           err,
			StatusCode:      statusCode,
			ResponseBody:    responseBody,
			UpstreamMessage: normalizedVideoMaterialUpstreamMessage(responseBody),
			OutcomeUnknown:  outcomeUnknown,
		}
	}
	return nil
}

func vvdanceAssetBinding(asset vvdanceUpstreamAsset, raw []byte) *videoMaterialAssetBinding {
	status := normalizeVVDanceAssetStatus(asset.Status)
	recordID := asset.ID
	if recordID == "" {
		recordID = asset.AssetID
	}
	binding := &videoMaterialAssetBinding{
		UpstreamRecordID: recordID,
		Status:           status,
		RawResponse:      string(raw),
		Error:            asset.errorMessage(),
	}
	if asset.AssetID != "" && status != "failed" {
		binding.Status = "completed"
		binding.UpstreamAssetID = asset.AssetID
		binding.UpstreamAssetURL = asset.AssetURL
		if binding.UpstreamAssetURL == "" {
			binding.UpstreamAssetURL = model.VideoAssetURLPrefix + asset.AssetID
		}
	}
	return binding
}
