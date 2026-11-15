package service

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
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
	FallbackGroup   bool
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
	ErrorCode        string
	Error            string
	NextPollAt       int64
}

type videoMaterialAdapterError struct {
	Cause           error
	StatusCode      int
	ResponseBody    []byte
	UpstreamCode    string
	UpstreamMessage string
	OutcomeUnknown  bool
	NotFound        bool
	// QueryRetriesExhausted 表示只读查询已耗尽网络重试次数或共享超时预算，外层不能再叠加重试。
	QueryRetriesExhausted bool
	// InProgress 表示内部依赖仍在创建，尚未执行本次上游写入。
	InProgress bool
	// SourceURLDownloadFailed 仅表示上游明确拒绝并确认无法下载 CreateAsset 的源 URL。
	// 统一层可据此查询源素材详情拿到新 URL；其它错误禁止触发重传。
	SourceURLDownloadFailed bool
	// RetryableCreate 仅在上游明确拒绝创建且错误属于瞬时下载失败时设置。
	// CreateAsset 不是天然幂等操作，结果未知的网络错误严禁设置该标记。
	RetryableCreate bool
	// CapacityExhausted 只允许由适配器按真实上游样本中的结构化错误分类。
	// 未确认结构化错误码时必须保持 false，禁止按模糊文案触发素材淘汰。
	CapacityExhausted bool
}

// 只遮盖明确赋值的认证凭证；源 URL、资源 ID 和认证错误说明都是客户排查所需的信息。
const videoMaterialCredentialNamePattern = `(?:api[_ .-]?key|secret(?:[_ .-]?access)?[_ .-]?key|access[_ .-]?key(?:[_ .-]?id)?|authorization|byted[_ .-]?token|access[_ .-]?token|refresh[_ .-]?token|password)`

var videoMaterialCredentialValuePattern = regexp.MustCompile(`(?i)(\b` + videoMaterialCredentialNamePattern + `["']?\s*[:=]\s*["']?)[^\s"',}\]]+`)
var videoMaterialBearerValuePattern = regexp.MustCompile(`(?i)(\bbearer\s+)[^\s"',}\]]+`)
var videoMaterialCredentialJSONFieldPattern = regexp.MustCompile(`(?i)("` + videoMaterialCredentialNamePattern + `"\s*:\s*)"(?:\\.|[^"\\])*"`)
var videoMaterialJSONStringPattern = regexp.MustCompile(`"(?:\\.|[^"\\])*"`)

// redactVideoMaterialCredentials 仅替换凭证值，不因诊断文本含 URL 或敏感字段名丢弃整条错误。
func redactVideoMaterialCredentials(value string) string {
	value = videoMaterialBearerValuePattern.ReplaceAllString(value, "${1}***")
	return videoMaterialCredentialValuePattern.ReplaceAllString(value, "${1}***")
}

// redactVideoMaterialErrorResponse 只改动包含凭证的 JSON 字符串，保留其它字段、数值和原始格式。
func redactVideoMaterialErrorResponse(body []byte) []byte {
	if !gjson.ValidBytes(body) {
		return []byte(redactVideoMaterialCredentials(string(body)))
	}
	value := videoMaterialCredentialJSONFieldPattern.ReplaceAllString(string(body), `${1}"***"`)
	value = videoMaterialJSONStringPattern.ReplaceAllStringFunc(value, func(raw string) string {
		var text string
		if common.UnmarshalJsonStr(raw, &text) != nil {
			return raw
		}
		redacted := redactVideoMaterialCredentials(text)
		if redacted == text {
			return raw
		}
		encoded, err := common.Marshal(redacted)
		if err != nil {
			// 字符串编码失败时只遮盖当前字符串，不能因此泄漏凭证。
			return `"***"`
		}
		return string(encoded)
	})
	return []byte(value)
}

// VideoMaterialPublicErrorText 保留完整上游业务码和原因，缺少结构化字段时才使用平台兜底文案。
func VideoMaterialPublicErrorText(code, message, fallbackCode, fallbackMessage string) (string, string) {
	if strings.TrimSpace(code) == "" || strings.TrimSpace(message) == "" {
		return fallbackCode, fallbackMessage
	}
	return redactVideoMaterialCredentials(code), redactVideoMaterialCredentials(message)
}

// isVideoMaterialSourceURLDownloadFailed 只识别已确认的结构化错误码，
// 禁止根据模糊错误文案触发源素材兜底重传。
func isVideoMaterialSourceURLDownloadFailed(code string) bool {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "invalidparameter.downloadfailed", "source_download_failed":
		return true
	default:
		return false
	}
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
	MaterialLibraryIdentity(channel *model.Channel) (string, error)
	CreateGroup(ctx context.Context, channel *model.Channel, input videoMaterialGroupInput) (string, *videoMaterialAdapterError)
	DeleteGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string) *videoMaterialAdapterError
	CreateAsset(ctx context.Context, channel *model.Channel, input videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError)
	RefreshAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) (*videoMaterialAssetBinding, *videoMaterialAdapterError)
	DeleteAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError
}

// videoMaterialRegionProvider 返回渠道明确配置的素材 Region。
// 未实现该能力的适配器保持未知，等待真实上游响应惰性补齐。
type videoMaterialRegionProvider interface {
	MaterialRegion(channel *model.Channel) string
}

// videoMaterialRoutingRegionProvider 提供仅用于统一层渠道路由的 Region。
// 这类 Region 不代表上游响应快照，适配器也不应因此向上游请求追加字段。
type videoMaterialRoutingRegionProvider interface {
	MaterialRoutingRegion(channel *model.Channel) string
}

func materialLibraryIdentity(provider string, parts ...string) (string, error) {
	provider = strings.TrimSpace(provider)
	if provider == "" || len(parts) == 0 {
		return "", fmt.Errorf("material library identity is incomplete")
	}
	canonical := provider
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return "", fmt.Errorf("material library identity is incomplete")
		}
		canonical += "\x00" + part
	}
	return fmt.Sprintf("%x", common.Sha256Raw([]byte(canonical))), nil
}

// 上游并非都支持素材名称更新。统一层只对实现该能力的适配器发起远端更新，
// 其余渠道继续保持平台本地更新语义。
type videoMaterialGroupUpdater interface {
	UpdateGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string, input videoMaterialGroupInput) *videoMaterialAdapterError
}

// videoMaterialLocalGroupProvider 表示普通素材组由平台管理，不能伪造上游组 ID。
// 真人认证组仍使用认证结果给出的真实上游绑定。
type videoMaterialLocalGroupProvider interface {
	localAssetGroups()
}

type videoMaterialAssetUpdater interface {
	UpdateAsset(ctx context.Context, channel *model.Channel, upstreamAssetID, name string) *videoMaterialAdapterError
}

// videoMaterialAssetUpdatePolicy 允许适配器按素材类型决定是否支持上游改名。
// 不支持时继续更新平台名称，不构造上游未提供的操作。
type videoMaterialAssetUpdatePolicy interface {
	supportsAssetUpdate(asset *model.VideoAsset) (bool, error)
}

func canUpdateVideoMaterialAsset(adapter videoMaterialAdapter, asset *model.VideoAsset) (bool, error) {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return false, nil
	}
	if _, supported := adapter.(videoMaterialAssetUpdater); !supported {
		return false, nil
	}
	if policy, ok := adapter.(videoMaterialAssetUpdatePolicy); ok {
		return policy.supportsAssetUpdate(asset)
	}
	return true, nil
}

// videoMaterialAssetInputValidator 用于收紧特定上游的素材能力边界。
// 统一协议可以接收多种素材类型，但上游不支持的类型必须在创建本地记录前拒绝。
type videoMaterialAssetInputValidator interface {
	ValidateAssetInput(input videoMaterialAssetInput) error
}

// videoMaterialCapacityReclaimer 是上游容量回收的可选协议能力。
// 是否清理、是否重放以及重放次数由统一层控制，适配器只执行上游协议操作。
type videoMaterialCapacityReclaimer interface {
	reclaimAssetCapacity(ctx context.Context, channel *model.Channel) bool
}

type videoMaterialCapacityAssetDeleter interface {
	deleteAssetForCapacity(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError
}

// videoMaterialTaskSubmitRefresher 标记需要在任务提交前按需确认 pending 状态的适配器。
// 统一层只消费能力，不识别具体 Provider，避免新增渠道时修改公共任务编排。
type videoMaterialTaskSubmitRefresher interface {
	refreshPendingAssetOnTaskSubmit()
}

// videoMaterialPublicAssetVerifier 验证目标素材库是否可以读取一个未登记的
// 官方公共素材 ID。只有实现该能力的适配器才能接收公共素材透传。
type videoMaterialPublicAssetVerifier interface {
	VerifyPublicAsset(ctx context.Context, channel *model.Channel, upstreamAssetID string) (*videoMaterialAssetBinding, *videoMaterialAdapterError)
}

// videoMaterialFallbackGroupProvider 为上游要求 GroupId 的适配器提供可复用的
// 内部兜底组。统一编排负责调用，适配器负责其上游协议与素材库身份。
type videoMaterialFallbackGroupProvider interface {
	EnsureFallbackAssetGroup(ctx context.Context, channel *model.Channel, tokenID int) (string, *videoMaterialAdapterError)
}

func ensureVideoMaterialFallbackAssetGroup(ctx context.Context, adapter videoMaterialAdapter, channel *model.Channel, tokenID int, input videoMaterialAssetInput) (videoMaterialAssetInput, *UnifiedVideoMaterialError) {
	if strings.TrimSpace(input.UpstreamGroupID) != "" {
		return input, nil
	}
	provider, ok := adapter.(videoMaterialFallbackGroupProvider)
	if !ok {
		return input, nil
	}
	groupID, adapterErr := provider.EnsureFallbackAssetGroup(ctx, channel, tokenID)
	if adapterErr != nil {
		if adapterErr.InProgress {
			// 内部兜底组仍在创建时，沿用素材准备中的状态；不伪造一次上游失败。
			return input, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset group is still being confirmed. Please retry later.", http.StatusTooManyRequests, nil)
		}
		return input, unifiedVideoMaterialUpstreamError("asset_group_create_failed", "The asset group could not be created. Please try again later.", adapterErr)
	}
	if strings.TrimSpace(groupID) == "" {
		return input, newUnifiedVideoMaterialError("asset_group_create_failed", "The asset group could not be created. Please try again later.", http.StatusBadGateway, fmt.Errorf("fallback asset group ID is empty"))
	}
	input.UpstreamGroupID = strings.TrimSpace(groupID)
	input.FallbackGroup = true
	return input, nil
}

// videoMaterialAssetPublicURLResolver 从适配器私有响应中提取官方素材访问地址。
// 返回值仍会经过统一层 HTTP(S) 校验，禁止借此暴露上游素材 ID。
type videoMaterialAssetPublicURLResolver interface {
	publicAssetURL(asset *model.VideoAsset) string
}

type videoMaterialVisualValidationInput struct {
	CallbackURL string
	ProjectName string
}

type videoMaterialVisualValidationSession struct {
	BytedToken  string
	H5Link      string
	CallbackURL string
}

// videoMaterialVisualValidator 是真人素材认证的可选适配器能力。
// 不实现该接口的素材渠道必须由统一层返回明确的不支持错误。
type videoMaterialVisualValidator interface {
	ValidateVisualValidation(channel *model.Channel, projectName string) error
	CreateVisualValidationSession(ctx context.Context, channel *model.Channel, input videoMaterialVisualValidationInput) (*videoMaterialVisualValidationSession, *videoMaterialAdapterError)
	GetVisualValidationResult(ctx context.Context, channel *model.Channel, bytedToken, projectName string) (string, *videoMaterialAdapterError)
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
	{ChannelType: constant.ChannelTypeSeedanceBearer, Factory: func() videoMaterialAdapter { return seedanceBearerVideoMaterialAdapter{} }},
	{ChannelType: constant.ChannelTypeAIPing, Factory: func() videoMaterialAdapter { return aipingVideoMaterialAdapter{} }},
	{ChannelType: constant.ChannelTypeDXSeedance, Factory: newDXSeedanceVideoMaterialAdapter},
	{ChannelType: constant.ChannelTypeSophnet, Factory: newSophnetVideoMaterialAdapter},
	{ChannelType: constant.ChannelTypeMLSVNEX, Factory: func() videoMaterialAdapter { return mlsvnexVideoMaterialAdapter{} }},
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

// videoAssetCreationRetry 将已确认拒绝后的重放与创建历史关联，不改变适配器能力判断。
type videoAssetCreationRetry struct {
	attempt        *model.VideoAssetCreationAttempt
	owner          string
	bindingVersion int64
	replayed       bool
}

func (r *videoAssetCreationRetry) restart(adapterErr *videoMaterialAdapterError) *videoMaterialAdapterError {
	if adapterErr == nil {
		return nil
	}
	// 所有明确拒绝的恢复路径共享一次重放预算，避免下载兜底和限流重试叠加。
	if adapterErr.OutcomeUnknown || (r != nil && r.replayed) {
		return adapterErr
	}
	if r == nil || r.attempt == nil {
		return &videoMaterialAdapterError{Cause: fmt.Errorf("asset creation replay state is missing"), OutcomeUnknown: true}
	}
	r.attempt.ErrorCode, r.attempt.Error = adapterErr.UpstreamCode, adapterErr.Error()
	started, err := model.StartVideoAssetCreationAttempt(r.attempt, r.owner, r.bindingVersion)
	if err == nil && started {
		r.replayed = true
		return nil
	}
	if err == nil {
		err = fmt.Errorf("asset creation replay CAS was not applied")
	}
	return &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
}

// createVideoMaterialAssetWithRetry 对适配器明确标记的瞬时创建失败重放一次。
// 首次请求已被上游确定拒绝，因此不会在结果未知时制造重复素材。
func createVideoMaterialAssetWithRetry(ctx context.Context, adapter videoMaterialAdapter, channel *model.Channel, input videoMaterialAssetInput, retries ...*videoAssetCreationRetry) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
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
	if len(retries) > 0 {
		if restartErr := retries[0].restart(adapterErr); restartErr != nil {
			return nil, restartErr
		}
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

func (a turboVideoMaterialAdapter) MaterialLibraryIdentity(channel *model.Channel) (string, error) {
	if err := a.ValidateChannel(channel); err != nil {
		return "", err
	}
	key, err := videoMaterialChannelKey(channel)
	if err != nil {
		return "", err
	}
	return materialLibraryIdentity(a.Provider(), videoMaterialBaseURL(channel), key)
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
		requestErr.SourceURLDownloadFailed = isVideoMaterialSourceURLDownloadFailed(requestErr.UpstreamCode)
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
	message := strings.ToLower(joinVideoMaterialUpstreamError(err.UpstreamCode, err.UpstreamMessage))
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
	errorCode, errorMessage := videoMaterialResponseErrorParts(response.Body)
	return &videoMaterialAssetBinding{
		UpstreamAssetID:  upstreamAssetID,
		UpstreamAssetURL: model.VideoAssetURLPrefix + upstreamAssetID,
		Status:           normalizeTurboVideoAssetStatus(videoMaterialResponseStatus(response.Body)),
		RawResponse:      string(response.Body),
		ErrorCode:        errorCode,
		Error:            errorMessage,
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
		upstreamCode, upstreamMessage := videoMaterialResponseErrorParts(response.Body)
		return nil, &videoMaterialAdapterError{
			Cause:           fmt.Errorf("upstream HTTP %d", response.StatusCode),
			StatusCode:      response.StatusCode,
			ResponseBody:    append([]byte(nil), response.Body...),
			UpstreamCode:    upstreamCode,
			UpstreamMessage: upstreamMessage,
			OutcomeUnknown:  response.StatusCode >= http.StatusInternalServerError,
			NotFound:        response.StatusCode == http.StatusNotFound,
		}
	}
	return response, nil
}

func joinVideoMaterialUpstreamError(code, message string) string {
	code = strings.TrimSpace(code)
	message = strings.TrimSpace(message)
	if code == "" {
		return message
	}
	if message == "" || message == code {
		return code
	}
	return code + ": " + message
}
