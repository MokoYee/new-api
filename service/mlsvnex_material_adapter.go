package service

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	mlsvnexpkg "github.com/QuantumNous/new-api/pkg/mlsvnex"
	"github.com/QuantumNous/new-api/pkg/seedancebearer"
)

// mlsvnexVideoMaterialAdapter 只负责私有路径及报文，状态、隔离和补传沿用统一层。
// 不嵌入其它素材适配器，避免自动声明文档未提供的真人认证或容量清理能力。
type mlsvnexVideoMaterialAdapter struct{}

type mlsvnexMaterialRequest struct {
	ID          string `json:"Id,omitempty"`
	Name        string `json:"Name,omitempty"`
	Description string `json:"Description,omitempty"`
	GroupType   string `json:"GroupType,omitempty"`
	GroupID     string `json:"GroupId,omitempty"`
	URL         string `json:"URL,omitempty"`
	AssetType   string `json:"AssetType,omitempty"`
}

func (mlsvnexVideoMaterialAdapter) Provider() string { return model.VideoAssetProviderMLSVNEX }

func (mlsvnexVideoMaterialAdapter) ValidateChannel(channel *model.Channel) error {
	if channel == nil || channel.Type != constant.ChannelTypeMLSVNEX || channel.ChannelInfo.IsMultiKey {
		return fmt.Errorf("invalid stateful material channel")
	}
	if _, err := seedancebearer.NormalizeAPIKey(channel.Key); err != nil {
		return err
	}
	_, err := mlsvnexpkg.ResolveProfile(channel.GetBaseURL())
	return err
}

func (a mlsvnexVideoMaterialAdapter) MaterialLibraryIdentity(channel *model.Channel) (string, error) {
	if err := a.ValidateChannel(channel); err != nil {
		return "", err
	}
	profile, err := mlsvnexpkg.ResolveProfile(channel.GetBaseURL())
	if err != nil {
		return "", err
	}
	key, err := seedancebearer.NormalizeAPIKey(channel.Key)
	if err != nil {
		return "", err
	}
	return materialLibraryIdentity(a.Provider(), strconv.Itoa(channel.Id), profile.BaseURL, key)
}

func (mlsvnexVideoMaterialAdapter) refreshPendingAssetOnTaskSubmit() {}
func (mlsvnexVideoMaterialAdapter) publicAssetURL(asset *model.VideoAsset) string {
	return (seedanceBearerVideoMaterialAdapter{}).publicAssetURL(asset)
}
func (a mlsvnexVideoMaterialAdapter) EnsureFallbackAssetGroup(ctx context.Context, channel *model.Channel, tokenID int) (string, *videoMaterialAdapterError) {
	return (seedanceBearerVideoMaterialAdapter{provider: a.Provider()}).ensureFallbackAssetGroup(ctx, channel, tokenID, a)
}

func (a mlsvnexVideoMaterialAdapter) CreateGroup(ctx context.Context, channel *model.Channel, input videoMaterialGroupInput) (string, *videoMaterialAdapterError) {
	if input.GroupType != "" && input.GroupType != model.VideoAssetGroupTypeAIGC {
		return "", &videoMaterialAdapterError{Cause: fmt.Errorf("only AIGC asset groups are supported"), StatusCode: http.StatusBadRequest}
	}
	response, requestErr := a.do(ctx, channel, "CreateAssetGroup", mlsvnexMaterialRequest{Name: input.Name, Description: input.Description, GroupType: model.VideoAssetGroupTypeAIGC})
	if requestErr != nil {
		return "", requestErr
	}
	var result seedanceBearerMaterialIDResult
	if common.Unmarshal(response.Result, &result) != nil || strings.TrimSpace(result.ID) == "" {
		return "", &videoMaterialAdapterError{Cause: fmt.Errorf("upstream response is missing group id"), OutcomeUnknown: true}
	}
	return strings.TrimSpace(result.ID), nil
}

func (a mlsvnexVideoMaterialAdapter) UpdateGroup(ctx context.Context, channel *model.Channel, id string, input videoMaterialGroupInput) *videoMaterialAdapterError {
	profile, err := mlsvnexpkg.ResolveProfile(channel.GetBaseURL())
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	// 2.0 未提供组更新端点，保留统一层本地名称更新，不构造不存在的远端操作。
	if !profile.Is25 {
		return nil
	}
	_, requestErr := a.do(ctx, channel, "UpdateAssetGroup", mlsvnexMaterialRequest{ID: id, Name: input.Name, Description: input.Description})
	return requestErr
}

func (a mlsvnexVideoMaterialAdapter) DeleteGroup(ctx context.Context, channel *model.Channel, id string) *videoMaterialAdapterError {
	_, requestErr := a.do(ctx, channel, "DeleteAssetGroup", mlsvnexMaterialRequest{ID: id})
	return requestErr
}

func (mlsvnexVideoMaterialAdapter) ValidateAssetInput(input videoMaterialAssetInput) error {
	_, err := normalizeUnifiedVideoMaterialAssetType(input.AssetType)
	return err
}

func (a mlsvnexVideoMaterialAdapter) CreateAsset(ctx context.Context, channel *model.Channel, input videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	assetType, err := normalizeUnifiedVideoMaterialAssetType(input.AssetType)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusBadRequest}
	}
	profile, err := mlsvnexpkg.ResolveProfile(channel.GetBaseURL())
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	if profile.Is25 && strings.TrimSpace(input.UpstreamGroupID) == "" {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("upstream material group binding is required"), StatusCode: http.StatusBadRequest}
	}
	response, requestErr := a.do(ctx, channel, "CreateAsset", mlsvnexMaterialRequest{GroupID: input.UpstreamGroupID, Name: input.Name, URL: input.URL, AssetType: assetType})
	if requestErr != nil {
		return nil, requestErr
	}
	var result seedanceBearerMaterialIDResult
	if common.Unmarshal(response.Result, &result) != nil || strings.TrimSpace(result.ID) == "" {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("upstream response is missing asset id"), OutcomeUnknown: true}
	}
	return &videoMaterialAssetBinding{
		UpstreamGroupID:  input.UpstreamGroupID,
		UpstreamAssetID:  strings.TrimSpace(result.ID),
		UpstreamAssetURL: model.VideoAssetURLPrefix + strings.TrimSpace(result.ID),
		Status:           "pending",
		NextPollAt:       common.GetTimestamp() + 1,
		RawResponse:      string(response.RawBody),
	}, nil
}

func (a mlsvnexVideoMaterialAdapter) RefreshAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("asset binding is required")}
	}
	response, requestErr := a.do(ctx, channel, "GetAsset", mlsvnexMaterialRequest{ID: asset.UpstreamAssetID})
	if requestErr != nil {
		return nil, requestErr
	}
	var detail seedanceBearerMaterialAsset
	if common.Unmarshal(response.Result, &detail) != nil || detail.ID != asset.UpstreamAssetID {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("invalid upstream asset detail"), OutcomeUnknown: true}
	}
	status := "pending"
	switch detail.Status {
	case "Active":
		status = model.VideoAssetStatusCompleted
	case "Failed":
		status = "failed"
	case "Processing":
	default:
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("unrecognized upstream asset status"), OutcomeUnknown: true}
	}
	// 详情 URL 只取真实响应；缺失时保留内部引用，禁止用上传源地址冒充素材详情。
	assetURL := normalizeVideoMaterialPublicURL(detail.URL)
	if assetURL == "" {
		assetURL = model.VideoAssetURLPrefix + detail.ID
	}
	binding := &videoMaterialAssetBinding{
		UpstreamGroupID:  detail.GroupID,
		UpstreamAssetID:  detail.ID,
		UpstreamAssetURL: assetURL,
		Status:           status,
		RawResponse:      string(response.RawBody),
		ErrorCode:        detail.Error.Code,
		Error:            detail.Error.Message,
	}
	if status == "pending" {
		binding.NextPollAt = common.GetTimestamp() + 1
	}
	return binding, nil
}

func (a mlsvnexVideoMaterialAdapter) VerifyPublicAsset(ctx context.Context, channel *model.Channel, id string) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	return a.RefreshAsset(ctx, channel, &model.VideoAsset{UpstreamAssetID: id})
}

func (a mlsvnexVideoMaterialAdapter) UpdateAsset(ctx context.Context, channel *model.Channel, id, name string) *videoMaterialAdapterError {
	_, requestErr := a.do(ctx, channel, "UpdateAsset", mlsvnexMaterialRequest{ID: id, Name: name})
	return requestErr
}

func (a mlsvnexVideoMaterialAdapter) DeleteAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil
	}
	// 共享兜底组不能随单个素材删除，所有删除仍由统一层控制生命周期。
	_, requestErr := a.do(ctx, channel, "DeleteAsset", mlsvnexMaterialRequest{ID: asset.UpstreamAssetID})
	return requestErr
}

func (a mlsvnexVideoMaterialAdapter) do(ctx context.Context, channel *model.Channel, action string, input mlsvnexMaterialRequest) (*seedanceBearerMaterialResponse, *videoMaterialAdapterError) {
	if err := a.ValidateChannel(channel); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	profile, err := mlsvnexpkg.ResolveProfile(channel.GetBaseURL())
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	path, err := profile.MaterialPath(action)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusBadRequest}
	}
	body, err := common.Marshal(input)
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, profile.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(channel.Key))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	logCtx := ctx
	if ctx != nil {
		if _, ok := ctx.Value(unifiedVideoMaterialLogContextKey{}).(*unifiedVideoMaterialLogState); ok {
			logCtx = withUnifiedVideoMaterialUpstreamStage(ctx, action)
		}
	}
	call := beginUnifiedVideoMaterialUpstreamCall(logCtx, channel, a.Provider(), http.MethodPost, req.URL.String(), body)
	response, err := executeVideoMaterialRequest(client, req)
	if err != nil {
		call.finish(logCtx, 0, nil, err)
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	call.finish(logCtx, response.StatusCode, response.Body, nil)
	var envelope struct {
		seedanceBearerMaterialEnvelope
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	decodeErr := common.Unmarshal(response.Body, &envelope)
	failed := response.StatusCode < 200 || response.StatusCode >= 300
	if decodeErr != nil || failed || envelope.ResponseMetadata.Error != nil || envelope.Error != nil {
		statusCode := response.StatusCode
		if !failed {
			statusCode = http.StatusBadGateway
		}
		code, message := "", ""
		if envelope.ResponseMetadata.Error != nil {
			code, message = envelope.ResponseMetadata.Error.Code, envelope.ResponseMetadata.Error.Message
		}
		if envelope.Error != nil {
			code, message = envelope.Error.Code, envelope.Error.Message
		}
		if message == "" {
			message = "The material request failed."
		}
		// WARNING：本资源尚无素材丢失的真实样本，404 不能直接启用重传或删除恢复。
		unknown := response.StatusCode < 400 || response.StatusCode == 408 || response.StatusCode >= 500
		return nil, &videoMaterialAdapterError{
			Cause:           fmt.Errorf("upstream material request failed"),
			StatusCode:      statusCode,
			UpstreamCode:    code,
			UpstreamMessage: message,
			ResponseBody:    append([]byte(nil), response.Body...),
			OutcomeUnknown:  unknown,
			SourceURLDownloadFailed: action == "CreateAsset" && !unknown &&
				isVideoMaterialSourceURLDownloadFailed(code),
		}
	}
	if common.GetJsonType(envelope.Result) != "object" {
		// 残缺成功体不能证明写入是否完成，交由统一层保留结果未知状态。
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("upstream material response is missing Result"), OutcomeUnknown: true}
	}
	return &seedanceBearerMaterialResponse{RawBody: append([]byte(nil), response.Body...), Result: envelope.Result}, nil
}
