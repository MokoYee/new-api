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
	// CapacityExhausted 预留给经过真实上游样本验证的容量错误分类。
	// 未确认结构化错误码前必须保持 false，禁止按模糊文案触发素材淘汰。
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
	UpdateGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string, input videoMaterialGroupInput) *videoMaterialAdapterError
	DeleteGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string) *videoMaterialAdapterError
	CreateAsset(ctx context.Context, channel *model.Channel, input videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError)
	RefreshAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) (*videoMaterialAssetBinding, *videoMaterialAdapterError)
	UpdateAsset(ctx context.Context, channel *model.Channel, upstreamAssetID, name string) *videoMaterialAdapterError
	DeleteAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError
}

// createVideoMaterialAssetWithRetry 对适配器明确标记的瞬时创建失败重放一次。
// 首次请求已被上游确定拒绝，因此不会在结果未知时制造重复素材。
func createVideoMaterialAssetWithRetry(ctx context.Context, adapter videoMaterialAdapter, channel *model.Channel, input videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	binding, adapterErr := adapter.CreateAsset(ctx, channel, input)
	if adapterErr == nil || adapterErr.OutcomeUnknown || !adapterErr.RetryableCreate {
		return binding, adapterErr
	}
	channelID := 0
	if channel != nil {
		channelID = channel.Id
	}
	logger.LogWarn(ctx, fmt.Sprintf(
		"retrying video material asset create after transient upstream download failure channel_id=%d provider=%q status_code=%d",
		channelID, adapter.Provider(), adapterErr.StatusCode,
	))
	return adapter.CreateAsset(ctx, channel, input)
}

func videoMaterialAdapterForChannel(channel *model.Channel) videoMaterialAdapter {
	if channel == nil {
		return nil
	}
	switch channel.Type {
	case constant.ChannelTypeTurboVideo:
		return turboVideoMaterialAdapter{}
	case constant.ChannelTypeVVDance:
		return vvdanceVideoMaterialAdapter{}
	default:
		return nil
	}
}

type turboVideoMaterialAdapter struct{}

func (turboVideoMaterialAdapter) Provider() string {
	return model.VideoAssetProviderTurboVideo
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
			Name: "material-" + strings.ToLower(common.GetRandomString(12)),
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

func (vvdanceVideoMaterialAdapter) UpdateGroup(context.Context, *model.Channel, string, videoMaterialGroupInput) *videoMaterialAdapterError {
	return nil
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
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return nil, &videoMaterialAdapterError{
			Cause:           fmt.Errorf("upstream HTTP %d", statusCode),
			StatusCode:      statusCode,
			ResponseBody:    append([]byte(nil), responseBody...),
			UpstreamMessage: normalizedVideoMaterialUpstreamMessage(responseBody),
			OutcomeUnknown:  statusCode >= http.StatusInternalServerError,
			NotFound:        statusCode == http.StatusNotFound,
		}
	}
	if !vvdanceResponseSucceeded(responseBody) {
		return nil, &videoMaterialAdapterError{
			Cause:           fmt.Errorf("upstream rejected asset create"),
			StatusCode:      statusCode,
			ResponseBody:    append([]byte(nil), responseBody...),
			UpstreamMessage: normalizedVideoMaterialUpstreamMessage(responseBody),
		}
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

func (vvdanceVideoMaterialAdapter) UpdateAsset(context.Context, *model.Channel, string, string) *videoMaterialAdapterError {
	return nil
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
