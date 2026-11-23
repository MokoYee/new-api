package service

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/aiping"
	"github.com/QuantumNous/new-api/pkg/seedancebearer"
)

// aipingVideoMaterialAdapter 不继承 Bearer 的公共素材和兜底建组能力。
type aipingVideoMaterialAdapter struct{}

func (aipingVideoMaterialAdapter) Provider() string                 { return model.VideoAssetProviderAIPing }
func (aipingVideoMaterialAdapter) localAssetGroups()                {}
func (aipingVideoMaterialAdapter) refreshPendingAssetOnTaskSubmit() {}

func (aipingVideoMaterialAdapter) ValidateChannel(channel *model.Channel) error {
	if channel == nil || channel.Type != constant.ChannelTypeAIPing || channel.ChannelInfo.IsMultiKey {
		return fmt.Errorf("invalid stateful material channel")
	}
	if _, err := aiping.NormalizeBaseURL(channel.GetBaseURL()); err != nil {
		return err
	}
	if _, err := seedancebearer.NormalizeAPIKey(channel.Key); err != nil {
		return err
	}
	_, err := seedancebearer.NormalizeRegion(channel.GetSetting().AssetRegion)
	return err
}

func (a aipingVideoMaterialAdapter) MaterialLibraryIdentity(channel *model.Channel) (string, error) {
	if err := a.ValidateChannel(channel); err != nil {
		return "", err
	}
	base, err := aiping.NormalizeBaseURL(channel.GetBaseURL())
	if err != nil {
		return "", err
	}
	return materialLibraryIdentity(a.Provider(), base+aiping.AssetPath, aiping.ProjectName, strings.TrimSpace(channel.Key))
}

func (aipingVideoMaterialAdapter) MaterialRoutingRegion(channel *model.Channel) string {
	return (seedanceBearerVideoMaterialAdapter{}).MaterialRoutingRegion(channel)
}

func (aipingVideoMaterialAdapter) publicAssetURL(asset *model.VideoAsset) string {
	return (seedanceBearerVideoMaterialAdapter{}).publicAssetURL(asset)
}

// CreateGroup 普通组只存在于平台；认证组必须由两步认证结果登记。
func (aipingVideoMaterialAdapter) CreateGroup(_ context.Context, _ *model.Channel, input videoMaterialGroupInput) (string, *videoMaterialAdapterError) {
	if input.GroupType != "" && input.GroupType != model.VideoAssetGroupTypeAIGC {
		return "", &videoMaterialAdapterError{Cause: fmt.Errorf("verified asset groups require visual validation"), StatusCode: http.StatusBadRequest}
	}
	return "", nil
}

// DeleteGroup 上游禁用组管理；组内素材由统一层逐一删除。
func (aipingVideoMaterialAdapter) DeleteGroup(context.Context, *model.Channel, string) *videoMaterialAdapterError {
	return nil
}

func (aipingVideoMaterialAdapter) ValidateAssetInput(input videoMaterialAssetInput) error {
	_, err := normalizeUnifiedVideoMaterialAssetType(input.AssetType)
	return err
}

func (a aipingVideoMaterialAdapter) CreateAsset(ctx context.Context, channel *model.Channel, input videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	assetType, err := normalizeUnifiedVideoMaterialAssetType(input.AssetType)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusBadRequest}
	}
	action := "CreateAsset"
	var request any = struct {
		Name        string `json:"Name,omitempty"`
		URL         string `json:"URL"`
		AssetType   string `json:"AssetType"`
		ProjectName string `json:"ProjectName"`
	}{Name: input.Name, URL: input.URL, AssetType: assetType, ProjectName: aiping.ProjectName}
	// AI-Ping 的普通组没有上游 ID；只有两步认证登记的组才携带真实组绑定。
	if groupID := strings.TrimSpace(input.UpstreamGroupID); groupID != "" {
		action = "CreateVisualAsset"
		name := strings.TrimSpace(input.Name)
		if name == "" {
			// 统一接口允许省略名称，但真人素材接口要求非空名称。
			name = "visual-asset"
		}
		request = struct {
			GroupID   string `json:"GroupID"`
			Name      string `json:"Name"`
			URL       string `json:"URL"`
			AssetType string `json:"AssetType"`
		}{GroupID: groupID, Name: name, URL: input.URL, AssetType: assetType}
	}
	body, err := common.Marshal(request)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, adapterErr := a.do(ctx, channel, action, body)
	if adapterErr != nil {
		return nil, adapterErr
	}
	var result seedanceBearerMaterialIDResult
	if err := common.Unmarshal(response.Result, &result); err != nil || strings.TrimSpace(result.ID) == "" {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("upstream response is missing asset id"), OutcomeUnknown: true}
	}
	id := strings.TrimSpace(result.ID)
	return &videoMaterialAssetBinding{
		UpstreamGroupID: input.UpstreamGroupID, UpstreamAssetID: id, UpstreamAssetURL: model.VideoAssetURLPrefix + id,
		Status: "pending", RawResponse: string(response.RawBody), NextPollAt: common.GetTimestamp() + 5,
	}, nil
}

func (a aipingVideoMaterialAdapter) RefreshAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil, nil
	}
	visual, err := aipingVisualAsset(asset)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	action, project := "GetAsset", aiping.ProjectName
	if visual {
		action, project = "GetVisualAsset", ""
	}
	body, err := aipingMaterialIDBody(asset.UpstreamAssetID, project)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, adapterErr := a.do(ctx, channel, action, body)
	if adapterErr != nil {
		return nil, adapterErr
	}
	var result seedanceBearerMaterialAsset
	if err := common.Unmarshal(response.Result, &result); err != nil || result.ID != asset.UpstreamAssetID || strings.TrimSpace(result.Status) == "" {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("invalid upstream asset detail"), OutcomeUnknown: true}
	}
	// 上游的 ProjectName/GroupId 属于内部命名空间，不能覆盖本地隔离与认证组绑定。
	binding := &videoMaterialAssetBinding{
		UpstreamAssetID: result.ID, UpstreamAssetURL: model.VideoAssetURLPrefix + result.ID,
		Status: normalizeSeedanceBearerAssetStatus(result.Status), RawResponse: string(response.RawBody),
		ErrorCode: result.Error.Code, Error: result.Error.Message,
	}
	if binding.Status == "pending" {
		binding.NextPollAt = common.GetTimestamp() + 5
	}
	return binding, nil
}

func (a aipingVideoMaterialAdapter) UpdateAsset(ctx context.Context, channel *model.Channel, id, name string) *videoMaterialAdapterError {
	body, err := common.Marshal(struct {
		ID          string `json:"Id"`
		Name        string `json:"Name"`
		ProjectName string `json:"ProjectName"`
	}{ID: id, Name: name, ProjectName: aiping.ProjectName})
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, adapterErr := a.do(ctx, channel, "UpdateAsset", body)
	return adapterErr
}

// 真人素材没有上游改名协议，沿用统一层的本地名称更新。
func (aipingVideoMaterialAdapter) supportsAssetUpdate(asset *model.VideoAsset) (bool, error) {
	visual, err := aipingVisualAsset(asset)
	return !visual, err
}

// aipingVisualAsset 按创建时持久化的本地组绑定识别素材库。
// 上游 visual 接口也可能返回普通 Action，因此响应元数据不能作为路由依据。
func aipingVisualAsset(asset *model.VideoAsset) (bool, error) {
	if asset == nil {
		return false, fmt.Errorf("asset binding is required")
	}
	if asset.GroupID <= 0 {
		return false, nil
	}
	group, found, err := model.GetVideoAssetGroupByTokenAndID(asset.TokenID, asset.GroupID)
	if err != nil {
		return false, err
	}
	if !found || group == nil {
		return false, fmt.Errorf("asset group binding is unavailable")
	}
	return group.GroupType == model.VideoAssetGroupTypeLivenessFace, nil
}

func (a aipingVideoMaterialAdapter) DeleteAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil
	}
	visual, err := aipingVisualAsset(asset)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	action, project := "DeleteAsset", aiping.ProjectName
	if visual {
		action, project = "DeleteVisualAsset", ""
	}
	body, err := aipingMaterialIDBody(asset.UpstreamAssetID, project)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, adapterErr := a.do(ctx, channel, action, body)
	return adapterErr
}

func aipingMaterialIDBody(id, project string) ([]byte, error) {
	return common.Marshal(struct {
		ID          string `json:"Id"`
		ProjectName string `json:"ProjectName,omitempty"`
	}{ID: strings.TrimSpace(id), ProjectName: project})
}

func (a aipingVideoMaterialAdapter) ValidateVisualValidation(channel *model.Channel, _ string) error {
	return a.ValidateChannel(channel)
}

func (a aipingVideoMaterialAdapter) CreateVisualValidationSession(ctx context.Context, channel *model.Channel, input videoMaterialVisualValidationInput) (*videoMaterialVisualValidationSession, *videoMaterialAdapterError) {
	body, err := common.Marshal(struct {
		CallbackURL string `json:"CallbackURL"`
	}{CallbackURL: input.CallbackURL})
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, adapterErr := a.do(ctx, channel, "CreateVisualValidateSession", body)
	if adapterErr != nil {
		return nil, adapterErr
	}
	var result seedanceBearerCreateVisualValidationResult
	if err := common.Unmarshal(seedanceBearerMaterialResultPayload(response), &result); err != nil || strings.TrimSpace(result.BytedToken) == "" || strings.TrimSpace(result.H5Link) == "" {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("invalid upstream visual validation session"), OutcomeUnknown: true}
	}
	return &videoMaterialVisualValidationSession{BytedToken: result.BytedToken, H5Link: result.H5Link, CallbackURL: result.CallbackURL}, nil
}

func (a aipingVideoMaterialAdapter) GetVisualValidationResult(ctx context.Context, channel *model.Channel, token, _ string) (string, *videoMaterialAdapterError) {
	body, err := common.Marshal(struct {
		BytedToken string `json:"BytedToken"`
	}{BytedToken: token})
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	response, adapterErr := a.do(ctx, channel, "GetVisualValidateResult", body)
	if adapterErr != nil {
		return "", adapterErr
	}
	var result seedanceBearerGetVisualValidationResultResult
	if err := common.Unmarshal(seedanceBearerMaterialResultPayload(response), &result); err != nil {
		return "", &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	return strings.TrimSpace(result.GroupID), nil
}

func (a aipingVideoMaterialAdapter) do(ctx context.Context, channel *model.Channel, action string, body []byte) (*seedanceBearerMaterialResponse, *videoMaterialAdapterError) {
	if err := a.ValidateChannel(channel); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	base, err := aiping.NormalizeBaseURL(channel.GetBaseURL())
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	path := aiping.AssetPath
	switch action {
	case "CreateVisualValidateSession", "GetVisualValidateResult", "CreateVisualAsset", "GetVisualAsset", "DeleteVisualAsset":
		path = aiping.VisualPath
	}
	target := base + path + "?Action=" + url.QueryEscape(action) + "&Version=" + seedanceBearerMaterialVersion
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(channel.Key))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	client, err := GetHttpClientWithProxy(channel.GetSetting().Proxy)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	logCtx := withUnifiedVideoMaterialUpstreamStage(ctx, action)
	call := beginUnifiedVideoMaterialUpstreamCall(logCtx, channel, a.Provider(), http.MethodPost, target, VideoVisualValidationLogPayload(action, "material_upstream_request", body))
	response, err := executeVideoMaterialRequest(videoMaterialScopedHTTPClient(client, true), req)
	if err != nil {
		call.finish(logCtx, 0, nil, err)
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	call.finish(logCtx, response.StatusCode, VideoVisualValidationLogPayload(action, "material_upstream_response", response.Body), nil)
	var envelope struct {
		seedanceBearerMaterialEnvelope
		Code    int    `json:"code"`
		Message string `json:"msg"`
	}
	decodeErr := common.Unmarshal(response.Body, &envelope)
	failed := response.StatusCode < 200 || response.StatusCode >= 300
	if decodeErr != nil || failed || envelope.ResponseMetadata.Error != nil || (envelope.Code != 0 && envelope.Code != 200) {
		code, message := fmt.Sprintf("HTTP_%d", response.StatusCode), envelope.Message
		if envelope.Code != 0 && envelope.Code != 200 {
			code = fmt.Sprintf("HTTP_%d", envelope.Code)
		}
		if envelope.ResponseMetadata.Error != nil {
			code, message = envelope.ResponseMetadata.Error.Code, envelope.ResponseMetadata.Error.Message
		}
		statusCode := response.StatusCode
		if !failed {
			statusCode = http.StatusBadGateway
		}
		if message == "" {
			message = http.StatusText(statusCode)
		}
		// aiping 的真实响应会把素材不存在封装成 HTTP 500。仅详情查询的精确业务码
		// 可以确认旧绑定失效；创建等写操作的 5xx 仍是未知结果，严禁据此重放。
		notFound := decodeErr == nil && (action == "GetAsset" || action == "GetVisualAsset") &&
			envelope.ResponseMetadata.Error != nil && strings.TrimSpace(code) == "NotFound.asset_id" &&
			(response.StatusCode == http.StatusOK || response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusInternalServerError)
		outcomeUnknown := response.StatusCode >= 500 || envelope.Code >= 500 || response.StatusCode >= 300 && response.StatusCode < 400 || decodeErr != nil
		if notFound {
			statusCode, outcomeUnknown = http.StatusNotFound, false
		}
		return nil, &videoMaterialAdapterError{
			Cause: fmt.Errorf("upstream material request failed: %s", message), StatusCode: statusCode,
			UpstreamCode: code, UpstreamMessage: message, ResponseBody: response.Body,
			OutcomeUnknown: outcomeUnknown, NotFound: notFound,
			SourceURLDownloadFailed: (action == "CreateAsset" || action == "CreateVisualAsset") &&
				isVideoMaterialSourceURLDownloadFailed(code),
		}
	}
	return &seedanceBearerMaterialResponse{RawBody: response.Body, Result: envelope.Result}, nil
}
