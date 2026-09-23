package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	ecloudpkg "github.com/QuantumNous/new-api/pkg/eclouddance"
)

const (
	ecloudDanceAssetGroupPath = "/api/openapi-maas/exp/aicc/v2/asset-group"
	ecloudDanceAssetPath      = "/api/openapi-maas/exp/aicc/v2/asset"
)

type ecloudDanceVideoMaterialAdapter struct{}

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
	fallbackGroupCreated := false
	if upstreamGroupID == "" {
		fallbackGroupID, groupErr := a.CreateGroup(ctx, channel, videoMaterialGroupInput{
			Name: "material-" + strings.ToLower(common.GetRandomString(12)),
		})
		if groupErr != nil {
			return nil, groupErr
		}
		upstreamGroupID = fallbackGroupID
		fallbackGroupCreated = true
	}
	body, err := common.Marshal(ecloudDanceCreateAssetRequest{
		GroupID: upstreamGroupID, AssetName: input.Name, AssetURL: input.URL, AssetType: input.AssetType,
	})
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, http.MethodPost, ecloudDanceAssetPath, body)
	if requestErr != nil {
		if fallbackGroupCreated && !requestErr.OutcomeUnknown {
			if cleanupErr := a.DeleteGroup(ctx, channel, upstreamGroupID); cleanupErr != nil {
				logger.LogWarn(ctx, fmt.Sprintf(
					"failed to clean up ECloudDance fallback material group channel_id=%d error=%q",
					channel.Id, cleanupErr.Error(),
				))
			}
		}
		return nil, requestErr
	}
	assetID := ecloudDanceCreatedAssetID(response.Body)
	if assetID == "" {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("upstream response is missing asset id"), OutcomeUnknown: true}
	}
	binding := &videoMaterialAssetBinding{
		UpstreamGroupID:  upstreamGroupID,
		UpstreamAssetID:  assetID,
		UpstreamAssetURL: model.VideoAssetURLPrefix + assetID,
		Status:           "pending",
		RawResponse:      string(response.RawBody),
		NextPollAt:       common.GetTimestamp() + 5,
	}
	if fallbackGroupCreated {
		// 未归组素材需要内部兜底组；记录其 ID，删除素材时同步清理，避免上游孤儿组累积。
		binding.UpstreamRecordID = upstreamGroupID
	}
	return binding, nil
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
	fallbackGroupID := strings.TrimSpace(asset.UpstreamRecordID)
	if fallbackGroupID == "" {
		return nil
	}
	return a.DeleteGroup(ctx, channel, fallbackGroupID)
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
		upstreamCall.finish(ctx, 0, nil, err)
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	upstreamCall.finish(ctx, response.StatusCode, response.Body, nil)
	var envelope ecloudDanceOpenAPIResponse
	if err := common.Unmarshal(response.Body, &envelope); err != nil {
		return nil, &videoMaterialAdapterError{
			Cause: fmt.Errorf("decode upstream material response: %w", err), StatusCode: response.StatusCode,
			ResponseBody: append([]byte(nil), response.Body...), OutcomeUnknown: response.StatusCode >= http.StatusInternalServerError || response.StatusCode < http.StatusBadRequest,
		}
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices || !strings.EqualFold(strings.TrimSpace(envelope.State), "OK") {
		statusCode := response.StatusCode
		if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
			statusCode = http.StatusBadGateway
		}
		code := strings.TrimSpace(envelope.ErrorCode)
		message := strings.TrimSpace(envelope.ErrorMessage)
		return nil, &videoMaterialAdapterError{
			Cause:           fmt.Errorf("upstream material request failed: %s", ecloudDanceMaterialErrorMessage(envelope)),
			StatusCode:      statusCode,
			ResponseBody:    append([]byte(nil), response.Body...),
			UpstreamCode:    code,
			UpstreamMessage: message,
			OutcomeUnknown:  response.StatusCode >= http.StatusInternalServerError,
			NotFound:        response.StatusCode == http.StatusNotFound,
			SourceURLDownloadFailed: method == http.MethodPost && requestPath == ecloudDanceAssetPath &&
				isVideoMaterialSourceURLDownloadFailed(code),
		}
	}
	return &ecloudDanceMaterialResponse{RawBody: append([]byte(nil), response.Body...), Body: envelope.Body}, nil
}

func ecloudDanceCreatedAssetID(body json.RawMessage) string {
	var assetID string
	if common.Unmarshal(body, &assetID) == nil && strings.TrimSpace(assetID) != "" {
		return strings.TrimSpace(assetID)
	}
	var asset ecloudDanceAsset
	if common.Unmarshal(body, &asset) == nil {
		return strings.TrimSpace(asset.AssetID)
	}
	return ""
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
