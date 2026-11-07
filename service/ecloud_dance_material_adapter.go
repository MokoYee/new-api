package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	ecloudpkg "github.com/QuantumNous/new-api/pkg/eclouddance"
)

const (
	ecloudDanceAssetGroupPath    = "/api/openapi-maas/exp/aicc/v2/asset-group"
	ecloudDanceAssetPath         = "/api/openapi-maas/exp/aicc/v2/asset"
	ecloudDanceFallbackGroupName = "material"
	ecloudDanceFallbackLease     = 30 * time.Second
	ecloudDanceFallbackWait      = 15 * time.Second
	ecloudDanceFallbackPoll      = 100 * time.Millisecond
)

type ecloudDanceVideoMaterialAdapter struct{}

var ecloudDanceSignedQueryParameterPattern = regexp.MustCompile(`(?i)([?&](?:accesskey|signature|signaturenonce)=)[^&#\s]+`)

func (ecloudDanceVideoMaterialAdapter) publicAssetURL(asset *model.VideoAsset) string {
	if asset == nil || strings.TrimSpace(asset.RawResponse) == "" {
		return ""
	}
	var envelope ecloudDanceOpenAPIResponse
	if common.UnmarshalJsonStr(asset.RawResponse, &envelope) != nil {
		return ""
	}
	var upstreamAsset ecloudDanceAsset
	if common.Unmarshal(envelope.Body, &upstreamAsset) != nil {
		return ""
	}
	return strings.TrimSpace(upstreamAsset.AssetURL)
}

type ecloudDanceOpenAPIResponse struct {
	RequestID    string          `json:"requestId"`
	State        string          `json:"state"`
	ErrorCode    string          `json:"errorCode"`
	ErrorMessage string          `json:"errorMessage"`
	Body         json.RawMessage `json:"body"`
}

type ecloudDanceAssetGroup struct {
	GroupID string `json:"groupId"`
}

type ecloudDanceAsset struct {
	AssetID      string `json:"assetId"`
	GroupID      string `json:"groupId"`
	AssetURL     string `json:"assetUrl"`
	Status       string `json:"status"`
	ErrorCode    string `json:"errorCode"`
	ErrorMessage string `json:"errorMessage"`
}

type ecloudDanceCreateGroupRequest struct {
	GroupType   string `json:"groupType"`
	GroupName   string `json:"groupName"`
	Description string `json:"description,omitempty"`
}

type ecloudDanceCreateAssetRequest struct {
	GroupID   string `json:"groupId"`
	AssetName string `json:"assetName"`
	AssetURL  string `json:"assetUrl"`
	AssetType string `json:"assetType"`
}

func (ecloudDanceVideoMaterialAdapter) Provider() string {
	return model.VideoAssetProviderECloudDance
}

// ECloudDance 素材创建是异步的，任务提交前由统一层按需刷新绑定状态。
func (ecloudDanceVideoMaterialAdapter) refreshPendingAssetOnTaskSubmit() {}

func (ecloudDanceVideoMaterialAdapter) ValidateChannel(channel *model.Channel) error {
	if channel == nil || channel.Type != constant.ChannelTypeECloudDance || channel.ChannelInfo.IsMultiKey {
		return fmt.Errorf("invalid stateful material channel")
	}
	if _, err := ecloudpkg.ParseCredentials(channel.Key); err != nil {
		return err
	}
	if _, err := ecloudpkg.NormalizeHTTPSOrigin(ecloudDanceMaterialBaseURL(channel)); err != nil {
		return err
	}
	return ecloudpkg.ValidateMaterialPoolID(ecloudDanceMaterialPoolID(channel))
}

func (a ecloudDanceVideoMaterialAdapter) MaterialLibraryIdentity(channel *model.Channel) (string, error) {
	if err := a.ValidateChannel(channel); err != nil {
		return "", err
	}
	credentials, err := ecloudpkg.ParseCredentials(channel.Key)
	if err != nil {
		return "", err
	}
	return materialLibraryIdentity(
		a.Provider(), ecloudDanceMaterialBaseURL(channel), ecloudDanceMaterialPoolID(channel),
		credentials.MaterialAccessKey, credentials.MaterialSecretKey,
	)
}

// EnsureFallbackAssetGroup 为无公开素材组的素材建立同一 Token、同一物理素材库下
// 可复用的隐藏上游组。统一层会在 CreateAsset 前调用，避免每次重传随机创建孤儿组。
func (a ecloudDanceVideoMaterialAdapter) EnsureFallbackAssetGroup(ctx context.Context, channel *model.Channel, tokenID int) (string, *videoMaterialAdapterError) {
	if ctx == nil {
		ctx = context.Background()
	}
	if tokenID <= 0 {
		return "", &videoMaterialAdapterError{Cause: fmt.Errorf("token identity is required"), StatusCode: http.StatusBadRequest}
	}
	library, err := resolveVideoMaterialLibrary(channel, a)
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	fallback, found, err := model.GetVideoAssetFallbackGroup(tokenID, a.Provider(), library.key)
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	if !found {
		fallback = &model.VideoAssetFallbackGroup{
			TokenID: tokenID, Provider: a.Provider(), LibraryKey: library.key,
			ChannelID: channel.Id, Status: model.VideoAssetFallbackGroupStatusCreating,
		}
		if insertErr := model.InsertVideoAssetFallbackGroup(fallback); insertErr != nil {
			fallback, found, err = model.GetVideoAssetFallbackGroup(tokenID, a.Provider(), library.key)
			if err != nil {
				return "", &videoMaterialAdapterError{Cause: err}
			}
			if !found || fallback == nil {
				return "", &videoMaterialAdapterError{Cause: fmt.Errorf("fallback asset group placeholder insert failed: %w", insertErr), OutcomeUnknown: true}
			}
		}
	}
	if fallback == nil {
		return "", &videoMaterialAdapterError{Cause: fmt.Errorf("fallback asset group mapping is missing"), OutcomeUnknown: true}
	}
	owner := requestIDFromContext(ctx)
	if owner == "" {
		owner = "ecloud-fallback-group"
	}
	owner += ":" + strings.ToLower(common.GetRandomString(12))
	if len(owner) > 128 {
		owner = owner[len(owner)-128:]
	}
	deadline := time.Now().Add(ecloudDanceFallbackWait)
	for {
		if fallback.Status == model.VideoAssetFallbackGroupStatusActive && strings.TrimSpace(fallback.UpstreamGroupID) != "" {
			return strings.TrimSpace(fallback.UpstreamGroupID), nil
		}
		if fallback.Status == model.VideoAssetFallbackGroupStatusUnknown {
			// 创建请求的结果未知时禁止自动改回 failed 再次建组。
			// 上游可能已经创建成功，重放会留下无法回收的孤儿组；只能保留 unknown，等待人工确认或后续显式修复。
			return "", &videoMaterialAdapterError{
				Cause:      fmt.Errorf("previous fallback asset group creation is being confirmed"),
				StatusCode: http.StatusTooManyRequests,
				InProgress: true,
			}
		}
		claimedGroup, claimed, claimErr := model.ClaimVideoAssetFallbackGroupCreation(
			fallback.ID, owner, common.GetTimestamp()+int64(ecloudDanceFallbackLease/time.Second),
		)
		if claimErr != nil {
			return "", &videoMaterialAdapterError{Cause: claimErr}
		}
		if claimed {
			if claimedGroup == nil {
				return "", &videoMaterialAdapterError{Cause: fmt.Errorf("fallback asset group lease is missing"), OutcomeUnknown: true}
			}
			upstreamGroupID, adapterErr := a.CreateGroup(ctx, channel, videoMaterialGroupInput{
				Name: ecloudDanceFallbackGroupName, GroupType: model.VideoAssetGroupTypeAIGC,
			})
			if adapterErr != nil {
				status := model.VideoAssetFallbackGroupStatusFailed
				if adapterErr.OutcomeUnknown {
					status = model.VideoAssetFallbackGroupStatusUnknown
				}
				if _, saveErr := model.FailVideoAssetFallbackGroupCreation(claimedGroup.ID, owner, status, adapterErr.Error()); saveErr != nil {
					return "", &videoMaterialAdapterError{Cause: fmt.Errorf("save fallback asset group failure: %w", saveErr), OutcomeUnknown: true}
				}
				return "", adapterErr
			}
			completed, completeErr := model.CompleteVideoAssetFallbackGroupCreation(claimedGroup.ID, owner, channel.Id, upstreamGroupID)
			if completeErr != nil || !completed {
				if completeErr == nil {
					completeErr = fmt.Errorf("fallback asset group binding was not saved")
				}
				return "", &videoMaterialAdapterError{Cause: completeErr, OutcomeUnknown: true}
			}
			return strings.TrimSpace(upstreamGroupID), nil
		}
		if !time.Now().Before(deadline) {
			return "", &videoMaterialAdapterError{Cause: fmt.Errorf("fallback asset group is still being created"), StatusCode: http.StatusTooManyRequests, InProgress: true}
		}
		timer := time.NewTimer(ecloudDanceFallbackPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", &videoMaterialAdapterError{Cause: ctx.Err(), StatusCode: http.StatusTooManyRequests, InProgress: true}
		case <-timer.C:
		}
		fallback, found, err = model.GetVideoAssetFallbackGroup(tokenID, a.Provider(), library.key)
		if err != nil {
			return "", &videoMaterialAdapterError{Cause: err}
		}
		if !found || fallback == nil {
			return "", &videoMaterialAdapterError{Cause: fmt.Errorf("fallback asset group mapping disappeared"), OutcomeUnknown: true}
		}
	}
}

func (a ecloudDanceVideoMaterialAdapter) CreateGroup(ctx context.Context, channel *model.Channel, input videoMaterialGroupInput) (string, *videoMaterialAdapterError) {
	body, err := common.Marshal(ecloudDanceCreateGroupRequest{
		GroupType: "AIGC", GroupName: input.Name, Description: input.Description,
	})
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, http.MethodPost, ecloudDanceAssetGroupPath, body)
	if requestErr != nil {
		return "", requestErr
	}
	var group ecloudDanceAssetGroup
	if err := common.Unmarshal(response.Body, &group); err != nil || strings.TrimSpace(group.GroupID) == "" {
		if err == nil {
			err = fmt.Errorf("upstream response is missing group id")
		}
		return "", &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	return strings.TrimSpace(group.GroupID), nil
}

func (a ecloudDanceVideoMaterialAdapter) DeleteGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string) *videoMaterialAdapterError {
	if strings.TrimSpace(upstreamGroupID) == "" {
		return nil
	}
	_, requestErr := a.do(ctx, channel, http.MethodDelete, ecloudDanceAssetGroupPath+"/"+url.PathEscape(upstreamGroupID), nil)
	if requestErr != nil && requestErr.NotFound {
		return nil
	}
	return requestErr
}

func (a ecloudDanceVideoMaterialAdapter) CreateAsset(ctx context.Context, channel *model.Channel, input videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	upstreamGroupID := strings.TrimSpace(input.UpstreamGroupID)
	if upstreamGroupID == "" {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("upstream group id is required"), StatusCode: http.StatusBadRequest}
	}
	body, err := common.Marshal(ecloudDanceCreateAssetRequest{
		GroupID: upstreamGroupID, AssetName: input.Name, AssetURL: input.URL, AssetType: input.AssetType,
	})
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, http.MethodPost, ecloudDanceAssetPath, body)
	if requestErr != nil {
		return nil, requestErr
	}
	assetID, createdStatus, createdErrorCode, createdErrorMessage := ecloudDanceCreatedAsset(response.Body)
	if assetID == "" {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("upstream response is missing asset id"), OutcomeUnknown: true}
	}
	status := "pending"
	if createdStatus != "" {
		status = normalizeECloudDanceAssetStatus(createdStatus)
	}
	binding := &videoMaterialAssetBinding{
		UpstreamGroupID:  upstreamGroupID,
		UpstreamAssetID:  assetID,
		UpstreamAssetURL: model.VideoAssetURLPrefix + assetID,
		Status:           status,
		RawResponse:      string(response.RawBody),
		ErrorCode:        createdErrorCode,
		Error:            createdErrorMessage,
	}
	if status == "pending" {
		binding.NextPollAt = common.GetTimestamp() + 5
	}
	if status == "failed" {
		if binding.ErrorCode == "" {
			binding.ErrorCode = "asset_processing_failed"
		}
		if binding.Error == "" {
			binding.Error = "asset processing failed"
		}
	}
	if input.FallbackGroup {
		// 兜底组属于平台内部持久化组，删除素材时不删除该组。
		binding.UpstreamRecordID = upstreamGroupID
	}
	return binding, nil
}

func (ecloudDanceVideoMaterialAdapter) ValidateAssetInput(input videoMaterialAssetInput) error {
	_, err := normalizeUnifiedVideoMaterialAssetType(input.AssetType)
	return err
}

func (a ecloudDanceVideoMaterialAdapter) RefreshAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil, nil
	}
	response, requestErr := a.do(ctx, channel, http.MethodGet, ecloudDanceAssetPath+"/"+url.PathEscape(asset.UpstreamAssetID), nil)
	if requestErr != nil {
		return nil, requestErr
	}
	var upstreamAsset ecloudDanceAsset
	if err := common.Unmarshal(response.Body, &upstreamAsset); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	assetID := strings.TrimSpace(upstreamAsset.AssetID)
	if assetID == "" {
		assetID = strings.TrimSpace(asset.UpstreamAssetID)
	}
	status := normalizeECloudDanceAssetStatus(upstreamAsset.Status)
	binding := &videoMaterialAssetBinding{
		UpstreamRecordID: asset.UpstreamRecordID,
		UpstreamGroupID:  strings.TrimSpace(upstreamAsset.GroupID),
		UpstreamAssetID:  assetID,
		UpstreamAssetURL: model.VideoAssetURLPrefix + assetID,
		Status:           status,
		RawResponse:      string(response.RawBody),
		ErrorCode:        strings.TrimSpace(upstreamAsset.ErrorCode),
		Error:            strings.TrimSpace(upstreamAsset.ErrorMessage),
	}
	if status == "pending" {
		binding.NextPollAt = common.GetTimestamp() + 5
	}
	if status == "failed" {
		if binding.ErrorCode == "" {
			binding.ErrorCode = "asset_processing_failed"
		}
		if binding.Error == "" {
			binding.Error = "asset processing failed"
		}
	}
	return binding, nil
}

func (a ecloudDanceVideoMaterialAdapter) DeleteAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil
	}
	_, requestErr := a.do(ctx, channel, http.MethodDelete, ecloudDanceAssetPath+"/"+url.PathEscape(asset.UpstreamAssetID), nil)
	if requestErr != nil && !requestErr.NotFound {
		return requestErr
	}
	return nil
}

type ecloudDanceMaterialResponse struct {
	RawBody []byte
	Body    json.RawMessage
}

func (a ecloudDanceVideoMaterialAdapter) do(ctx context.Context, channel *model.Channel, method, requestPath string, body []byte) (*ecloudDanceMaterialResponse, *videoMaterialAdapterError) {
	if err := a.ValidateChannel(channel); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	credentials, err := ecloudpkg.ParseCredentials(channel.Key)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("generate material signature nonce: %w", err)}
	}
	baseURL := ecloudDanceMaterialBaseURL(channel)
	signedURL, err := ecloudpkg.SignMaterialURL(method, baseURL, requestPath, credentials.MaterialAccessKey, credentials.MaterialSecretKey, time.Now(), nonce)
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
	client = videoMaterialScopedHTTPClient(client, true)
	req, err := http.NewRequestWithContext(ctx, method, signedURL, bytes.NewReader(body))
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("pool-id", ecloudDanceMaterialPoolID(channel))
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	// 日志只记录无签名目标，避免泄露 AccessKey 与 Signature。
	upstreamCall := beginUnifiedVideoMaterialUpstreamCall(ctx, channel, a.Provider(), method, baseURL+requestPath, body)
	response, err := executeVideoMaterialRequest(client, req)
	if err != nil {
		safeErr := ecloudDanceMaterialTransportError(err)
		upstreamCall.finish(ctx, 0, nil, safeErr)
		return nil, &videoMaterialAdapterError{Cause: safeErr, OutcomeUnknown: true}
	}
	upstreamCall.finish(ctx, response.StatusCode, redactECloudDanceMaterialLogBody(response.Body), nil)
	var envelope ecloudDanceOpenAPIResponse
	if err := common.Unmarshal(response.Body, &envelope); err != nil {
		return nil, &videoMaterialAdapterError{
			Cause: fmt.Errorf("decode upstream material response: %w", err), StatusCode: response.StatusCode,
			ResponseBody: append([]byte(nil), response.Body...), OutcomeUnknown: true,
		}
	}
	state := strings.TrimSpace(envelope.State)
	code := strings.TrimSpace(envelope.ErrorCode)
	message := strings.TrimSpace(envelope.ErrorMessage)
	stateOK := strings.EqualFold(state, "OK")
	// 2xx 的空响应或没有错误字段的非 OK 状态不能证明上游拒绝了写入；
	// 这类结果必须按未知结果处理，禁止统一层自动重放 CreateAsset。
	confirmedBusinessError := code != "" || message != ""
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices || !stateOK {
		statusCode := response.StatusCode
		if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
			statusCode = http.StatusBadGateway
		}
		return nil, &videoMaterialAdapterError{
			Cause:           fmt.Errorf("upstream material request failed: %s", ecloudDanceMaterialErrorMessage(envelope)),
			StatusCode:      statusCode,
			ResponseBody:    append([]byte(nil), response.Body...),
			UpstreamCode:    code,
			UpstreamMessage: message,
			OutcomeUnknown:  response.StatusCode >= http.StatusInternalServerError || (response.StatusCode >= http.StatusMultipleChoices && response.StatusCode < http.StatusBadRequest) || !confirmedBusinessError,
			NotFound:        response.StatusCode == http.StatusNotFound,
			SourceURLDownloadFailed: method == http.MethodPost && requestPath == ecloudDanceAssetPath &&
				isVideoMaterialSourceURLDownloadFailed(code),
		}
	}
	return &ecloudDanceMaterialResponse{RawBody: append([]byte(nil), response.Body...), Body: envelope.Body}, nil
}

// ecloudDanceMaterialTransportError 去掉 url.Error 中可能携带签名查询参数的完整 URL。
// 素材 AccessKey、Signature 等认证信息不能进入错误日志或客户端兜底文案。
func ecloudDanceMaterialTransportError(err error) error {
	if err == nil {
		return nil
	}
	var requestErr *url.Error
	if errors.As(err, &requestErr) {
		if requestErr.Err != nil {
			return fmt.Errorf("%s: %s", requestErr.Op, redactVideoMaterialCredentials(requestErr.Err.Error()))
		}
		return fmt.Errorf("%s: upstream material request failed", requestErr.Op)
	}
	return fmt.Errorf("%s", redactVideoMaterialCredentials(err.Error()))
}

func redactECloudDanceMaterialLogBody(body []byte) []byte {
	redacted := redactVideoMaterialErrorResponse(body)
	return ecloudDanceSignedQueryParameterPattern.ReplaceAll(redacted, []byte(`${1}***`))
}

func ecloudDanceCreatedAsset(body json.RawMessage) (string, string, string, string) {
	var assetID string
	if common.Unmarshal(body, &assetID) == nil && strings.TrimSpace(assetID) != "" {
		return strings.TrimSpace(assetID), "", "", ""
	}
	var asset ecloudDanceAsset
	if common.Unmarshal(body, &asset) == nil {
		return strings.TrimSpace(asset.AssetID), strings.TrimSpace(asset.Status),
			strings.TrimSpace(asset.ErrorCode), strings.TrimSpace(asset.ErrorMessage)
	}
	return "", "", "", ""
}

func ecloudDanceMaterialErrorMessage(response ecloudDanceOpenAPIResponse) string {
	code := strings.TrimSpace(response.ErrorCode)
	message := strings.TrimSpace(response.ErrorMessage)
	if code == "" {
		return message
	}
	if message == "" || message == code {
		return code
	}
	return code + ": " + message
}

func normalizeECloudDanceAssetStatus(status string) string {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "ACTIVE", "SUCCESS", "SUCCEEDED", "COMPLETED":
		return model.VideoAssetStatusCompleted
	case "FAILED", "FAILURE", "ERROR":
		return "failed"
	default:
		return "pending"
	}
}

func ecloudDanceMaterialBaseURL(channel *model.Channel) string {
	if channel != nil {
		if value := strings.TrimRight(strings.TrimSpace(channel.GetSetting().AssetBaseURL), "/"); value != "" {
			return value
		}
	}
	return ""
}

func ecloudDanceMaterialPoolID(channel *model.Channel) string {
	if channel != nil {
		if value := strings.TrimSpace(channel.GetSetting().AssetPoolID); value != "" {
			return value
		}
	}
	return ""
}
