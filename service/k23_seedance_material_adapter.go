package service

import (
	"bytes"
	"context"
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
	k23pkg "github.com/QuantumNous/new-api/pkg/k23seedance"
)

const (
	k23MaterialVersion            = "2024-01-01"
	k23FallbackAssetGroupName     = "material"
	k23FallbackGroupLeaseDuration = 30 * time.Second
	k23FallbackGroupWaitTimeout   = 15 * time.Second
	k23FallbackGroupPollInterval  = 100 * time.Millisecond
)

type k23SeedanceVideoMaterialAdapter struct{}

type k23MaterialResponse struct {
	RawBody []byte
	Result  json.RawMessage
}

type k23MaterialEnvelope struct {
	ResponseMetadata struct {
		RequestID string `json:"RequestId"`
		Error     *struct {
			Code    string `json:"Code"`
			Message string `json:"Message"`
		} `json:"Error,omitempty"`
	} `json:"ResponseMetadata"`
	Result json.RawMessage `json:"Result"`
}

type k23MaterialIDResult struct {
	ID string `json:"Id"`
}

type k23MaterialAsset struct {
	ID          string `json:"Id"`
	GroupID     string `json:"GroupId"`
	Name        string `json:"Name"`
	URL         string `json:"URL"`
	AssetType   string `json:"AssetType"`
	Status      string `json:"Status"`
	ProjectName string `json:"ProjectName"`
	Error       struct {
		Code    string `json:"Code"`
		Message string `json:"Message"`
	} `json:"Error"`
}

type k23CreateGroupRequest struct {
	Name        string `json:"Name"`
	Description string `json:"Description,omitempty"`
	GroupType   string `json:"GroupType"`
	ProjectName string `json:"ProjectName"`
}

type k23UpdateGroupRequest struct {
	ID          string `json:"Id"`
	Name        string `json:"Name"`
	Description string `json:"Description,omitempty"`
	ProjectName string `json:"ProjectName"`
}

type k23CreateAssetRequest struct {
	GroupID     string `json:"GroupId"`
	Name        string `json:"Name,omitempty"`
	URL         string `json:"URL"`
	AssetType   string `json:"AssetType"`
	ProjectName string `json:"ProjectName"`
}

type k23CreateVisualValidationRequest struct {
	CallbackURL string `json:"CallbackURL"`
	ProjectName string `json:"ProjectName"`
}

type k23CreateVisualValidationResult struct {
	BytedToken  string `json:"BytedToken"`
	H5Link      string `json:"H5Link"`
	CallbackURL string `json:"CallbackURL"`
}

type k23GetVisualValidationResultRequest struct {
	BytedToken  string `json:"BytedToken"`
	ProjectName string `json:"ProjectName"`
}

type k23GetVisualValidationResultResult struct {
	GroupID string `json:"GroupId"`
}

func (k23SeedanceVideoMaterialAdapter) Provider() string {
	return model.VideoAssetProviderK23Seedance
}

func (k23SeedanceVideoMaterialAdapter) publicAssetURL(asset *model.VideoAsset) string {
	if asset == nil || strings.TrimSpace(asset.RawResponse) == "" {
		return ""
	}
	var envelope k23MaterialEnvelope
	if common.UnmarshalJsonStr(asset.RawResponse, &envelope) != nil {
		return ""
	}
	var upstreamAsset k23MaterialAsset
	if common.Unmarshal(envelope.Result, &upstreamAsset) != nil {
		return ""
	}
	return strings.TrimSpace(upstreamAsset.URL)
}

// K23 创建素材后会经历异步处理，提交任务前需刷新 pending 状态。
func (k23SeedanceVideoMaterialAdapter) refreshPendingAssetOnTaskSubmit() {}

// EnsureFallbackAssetGroup 为 K23 无组素材获取同一 Token、同一物理素材库下
// 可复用的隐藏上游素材组。组名固定，避免随机后缀命中上游内容安全关键词。
func (a k23SeedanceVideoMaterialAdapter) EnsureFallbackAssetGroup(ctx context.Context, channel *model.Channel, tokenID int) (string, *videoMaterialAdapterError) {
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
	libraryKey := library.key
	fallback, found, err := model.GetVideoAssetFallbackGroup(tokenID, a.Provider(), libraryKey)
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	if !found {
		fallback = &model.VideoAssetFallbackGroup{
			TokenID:    tokenID,
			Provider:   a.Provider(),
			LibraryKey: libraryKey,
			ChannelID:  channel.Id,
			Status:     model.VideoAssetFallbackGroupStatusCreating,
		}
		if insertErr := model.InsertVideoAssetFallbackGroup(fallback); insertErr != nil {
			// 唯一作用域冲突表示其它节点刚插入了同一个占位，重新读取即可。
			fallback, found, err = model.GetVideoAssetFallbackGroup(tokenID, a.Provider(), libraryKey)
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
		owner = "fallback-group"
	}
	owner += ":" + strings.ToLower(common.GetRandomString(12))
	if len(owner) > 128 {
		owner = owner[len(owner)-128:]
	}
	deadline := time.Now().Add(k23FallbackGroupWaitTimeout)
	for {
		if fallback.Status == model.VideoAssetFallbackGroupStatusActive && strings.TrimSpace(fallback.UpstreamGroupID) != "" {
			return strings.TrimSpace(fallback.UpstreamGroupID), nil
		}
		if fallback.Status == model.VideoAssetFallbackGroupStatusUnknown {
			return "", &videoMaterialAdapterError{
				Cause:           fmt.Errorf("fallback asset group creation result is unknown"),
				StatusCode:      http.StatusBadGateway,
				UpstreamMessage: strings.TrimSpace(fallback.Error),
				OutcomeUnknown:  true,
			}
		}
		claimedGroup, claimed, claimErr := model.ClaimVideoAssetFallbackGroupCreation(
			fallback.ID, owner, common.GetTimestamp()+int64(k23FallbackGroupLeaseDuration/time.Second),
		)
		if claimErr != nil {
			return "", &videoMaterialAdapterError{Cause: claimErr}
		} else if claimed {
			if claimedGroup == nil {
				return "", &videoMaterialAdapterError{Cause: fmt.Errorf("fallback asset group lease is missing"), OutcomeUnknown: true}
			}
			upstreamGroupID, adapterErr := a.CreateGroup(ctx, channel, videoMaterialGroupInput{
				Name:      k23FallbackAssetGroupName,
				GroupType: model.VideoAssetGroupTypeAIGC,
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
			return "", &videoMaterialAdapterError{
				Cause:      fmt.Errorf("fallback asset group is still being created"),
				StatusCode: http.StatusConflict,
			}
		}
		timer := time.NewTimer(k23FallbackGroupPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", &videoMaterialAdapterError{Cause: ctx.Err(), StatusCode: http.StatusConflict}
		case <-timer.C:
		}
		fallback, found, err = model.GetVideoAssetFallbackGroup(tokenID, a.Provider(), libraryKey)
		if err != nil {
			return "", &videoMaterialAdapterError{Cause: err}
		}
		if !found || fallback == nil {
			return "", &videoMaterialAdapterError{Cause: fmt.Errorf("fallback asset group mapping disappeared"), OutcomeUnknown: true}
		}
	}
}

func (k23SeedanceVideoMaterialAdapter) ValidateChannel(channel *model.Channel) error {
	if channel == nil || channel.Type != constant.ChannelTypeK23Seedance || channel.ChannelInfo.IsMultiKey {
		return fmt.Errorf("invalid stateful material channel")
	}
	if _, err := k23pkg.NormalizeAPIKey(channel.Key); err != nil {
		return err
	}
	if _, err := k23pkg.NormalizeHTTPSBaseURL(channel.GetBaseURL()); err != nil {
		return err
	}
	if _, err := k23pkg.NormalizeRegion(channel.GetSetting().AssetRegion); err != nil {
		return err
	}
	_, err := k23MaterialProjectName(channel)
	return err
}

// MaterialRoutingRegion 仅供统一层 Region 路由和响应元数据回退使用。
// K23 上游素材接口使用 Bearer 认证，不会收到该 Region 字段，也不会参与 K23 上游请求。
func (k23SeedanceVideoMaterialAdapter) MaterialRoutingRegion(channel *model.Channel) string {
	if channel == nil {
		return k23pkg.DefaultMaterialRegion
	}
	region, err := k23pkg.NormalizeRegion(channel.GetSetting().AssetRegion)
	if err != nil {
		return ""
	}
	return region
}

func (a k23SeedanceVideoMaterialAdapter) MaterialLibraryIdentity(channel *model.Channel) (string, error) {
	if err := a.ValidateChannel(channel); err != nil {
		return "", err
	}
	baseURL, err := k23pkg.NormalizeHTTPSBaseURL(channel.GetBaseURL())
	if err != nil {
		return "", err
	}
	apiKey, err := k23pkg.NormalizeAPIKey(channel.Key)
	if err != nil {
		return "", err
	}
	projectName, err := k23MaterialProjectName(channel)
	if err != nil {
		return "", err
	}
	return materialLibraryIdentity(a.Provider(), baseURL, projectName, apiKey)
}

func (a k23SeedanceVideoMaterialAdapter) ValidateVisualValidation(channel *model.Channel, projectName string) error {
	if err := a.ValidateChannel(channel); err != nil {
		return err
	}
	configuredProject, err := k23MaterialProjectName(channel)
	if err != nil {
		return err
	}
	if configuredProject != strings.TrimSpace(projectName) {
		return fmt.Errorf("ProjectName does not match the configured material project")
	}
	return nil
}

func (a k23SeedanceVideoMaterialAdapter) CreateVisualValidationSession(ctx context.Context, channel *model.Channel, input videoMaterialVisualValidationInput) (*videoMaterialVisualValidationSession, *videoMaterialAdapterError) {
	if err := a.ValidateVisualValidation(channel, input.ProjectName); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusBadRequest}
	}
	body, err := common.Marshal(k23CreateVisualValidationRequest{
		CallbackURL: input.CallbackURL,
		ProjectName: input.ProjectName,
	})
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, "CreateVisualValidateSession", body)
	if requestErr != nil {
		return nil, requestErr
	}
	var result k23CreateVisualValidationResult
	if err := common.Unmarshal(k23MaterialResultPayload(response), &result); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	result.BytedToken = strings.TrimSpace(result.BytedToken)
	result.H5Link = strings.TrimSpace(result.H5Link)
	result.CallbackURL = strings.TrimSpace(result.CallbackURL)
	if result.BytedToken == "" || result.H5Link == "" {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("upstream response is missing visual validation session data"), OutcomeUnknown: true}
	}
	return &videoMaterialVisualValidationSession{
		BytedToken: result.BytedToken, H5Link: result.H5Link, CallbackURL: result.CallbackURL,
	}, nil
}

func (a k23SeedanceVideoMaterialAdapter) GetVisualValidationResult(ctx context.Context, channel *model.Channel, bytedToken, projectName string) (string, *videoMaterialAdapterError) {
	if err := a.ValidateVisualValidation(channel, projectName); err != nil {
		return "", &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusBadRequest}
	}
	body, err := common.Marshal(k23GetVisualValidationResultRequest{
		BytedToken: strings.TrimSpace(bytedToken), ProjectName: projectName,
	})
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, "GetVisualValidateResult", body)
	if requestErr != nil {
		return "", requestErr
	}
	var result k23GetVisualValidationResultResult
	if err := common.Unmarshal(k23MaterialResultPayload(response), &result); err != nil {
		return "", &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	// K23 可能在认证回调成功后先返回空 GroupId，表示结果尚未完成落组。
	// 这是上游的 HTTP 200 业务响应，不应被升级成网关错误；统一层会原样返回空 GroupId，供客户端继续查询。
	return strings.TrimSpace(result.GroupID), nil
}

func k23MaterialResultPayload(response *k23MaterialResponse) []byte {
	if response == nil {
		return nil
	}
	if len(response.Result) > 0 && string(response.Result) != "null" {
		return response.Result
	}
	return response.RawBody
}

func (a k23SeedanceVideoMaterialAdapter) CreateGroup(ctx context.Context, channel *model.Channel, input videoMaterialGroupInput) (string, *videoMaterialAdapterError) {
	projectName, err := k23MaterialProjectName(channel)
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	groupType := strings.TrimSpace(input.GroupType)
	if groupType == "" {
		groupType = model.VideoAssetGroupTypeAIGC
	}
	body, err := common.Marshal(k23CreateGroupRequest{
		Name: input.Name, Description: input.Description, GroupType: groupType, ProjectName: projectName,
	})
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, "CreateAssetGroup", body)
	if requestErr != nil {
		return "", requestErr
	}
	var result k23MaterialIDResult
	if err := common.Unmarshal(response.Result, &result); err != nil || strings.TrimSpace(result.ID) == "" {
		if err == nil {
			err = fmt.Errorf("upstream response is missing group id")
		}
		return "", &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	return strings.TrimSpace(result.ID), nil
}

func (a k23SeedanceVideoMaterialAdapter) UpdateGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string, input videoMaterialGroupInput) *videoMaterialAdapterError {
	upstreamGroupID = strings.TrimSpace(upstreamGroupID)
	if upstreamGroupID == "" {
		return nil
	}
	projectName, err := k23MaterialProjectName(channel)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	body, err := common.Marshal(k23UpdateGroupRequest{
		ID: upstreamGroupID, Name: input.Name, Description: input.Description, ProjectName: projectName,
	})
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.do(ctx, channel, "UpdateAssetGroup", body)
	return requestErr
}

func (a k23SeedanceVideoMaterialAdapter) DeleteGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string) *videoMaterialAdapterError {
	upstreamGroupID = strings.TrimSpace(upstreamGroupID)
	if upstreamGroupID == "" {
		return nil
	}
	projectName, err := k23MaterialProjectName(channel)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	body, err := k23MaterialIDBody(upstreamGroupID, projectName)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.do(ctx, channel, "DeleteAssetGroup", body)
	if requestErr != nil && requestErr.NotFound {
		return nil
	}
	return requestErr
}

func (a k23SeedanceVideoMaterialAdapter) CreateAsset(ctx context.Context, channel *model.Channel, input videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	if err := a.ValidateAssetInput(input); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	assetType, err := normalizeUnifiedVideoMaterialAssetType(input.AssetType)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	projectName, err := k23MaterialProjectName(channel)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	upstreamGroupID := strings.TrimSpace(input.UpstreamGroupID)
	if upstreamGroupID == "" {
		return nil, &videoMaterialAdapterError{
			Cause:      fmt.Errorf("upstream material group binding is required"),
			StatusCode: http.StatusBadRequest,
		}
	}
	body, err := common.Marshal(k23CreateAssetRequest{
		GroupID: upstreamGroupID, Name: input.Name, URL: input.URL, AssetType: assetType, ProjectName: projectName,
	})
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, "CreateAsset", body)
	if requestErr != nil {
		return nil, requestErr
	}
	var result k23MaterialIDResult
	if err := common.Unmarshal(response.Result, &result); err != nil || strings.TrimSpace(result.ID) == "" {
		if err == nil {
			err = fmt.Errorf("upstream response is missing asset id")
		}
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	assetID := strings.TrimSpace(result.ID)
	binding := &videoMaterialAssetBinding{
		UpstreamGroupID:  upstreamGroupID,
		UpstreamAssetID:  assetID,
		UpstreamAssetURL: model.VideoAssetURLPrefix + assetID,
		Status:           "pending",
		RawResponse:      string(response.RawBody),
		NextPollAt:       common.GetTimestamp() + 5,
	}
	if input.FallbackGroup {
		binding.UpstreamRecordID = upstreamGroupID
	}
	return binding, nil
}

func (k23SeedanceVideoMaterialAdapter) ValidateAssetInput(input videoMaterialAssetInput) error {
	_, err := normalizeUnifiedVideoMaterialAssetType(input.AssetType)
	return err
}

func (a k23SeedanceVideoMaterialAdapter) RefreshAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil, nil
	}
	projectName, err := k23MaterialProjectName(channel)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	body, err := k23MaterialIDBody(asset.UpstreamAssetID, projectName)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, "GetAsset", body)
	if requestErr != nil {
		return nil, requestErr
	}
	var upstreamAsset k23MaterialAsset
	if err := common.Unmarshal(response.Result, &upstreamAsset); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	assetID := strings.TrimSpace(upstreamAsset.ID)
	if assetID == "" {
		assetID = strings.TrimSpace(asset.UpstreamAssetID)
	}
	status := normalizeK23AssetStatus(upstreamAsset.Status)
	binding := &videoMaterialAssetBinding{
		UpstreamRecordID: asset.UpstreamRecordID,
		UpstreamGroupID:  strings.TrimSpace(upstreamAsset.GroupID),
		UpstreamAssetID:  assetID,
		UpstreamAssetURL: model.VideoAssetURLPrefix + assetID,
		Status:           status,
		RawResponse:      string(response.RawBody),
		ErrorCode:        strings.TrimSpace(upstreamAsset.Error.Code),
		Error:            strings.TrimSpace(upstreamAsset.Error.Message),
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

func (a k23SeedanceVideoMaterialAdapter) VerifyPublicAsset(ctx context.Context, channel *model.Channel, upstreamAssetID string) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	return a.RefreshAsset(ctx, channel, &model.VideoAsset{UpstreamAssetID: upstreamAssetID})
}

func (a k23SeedanceVideoMaterialAdapter) UpdateAsset(ctx context.Context, channel *model.Channel, upstreamAssetID, name string) *videoMaterialAdapterError {
	upstreamAssetID = strings.TrimSpace(upstreamAssetID)
	if upstreamAssetID == "" {
		return nil
	}
	projectName, err := k23MaterialProjectName(channel)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	body, err := common.Marshal(struct {
		ID          string `json:"Id"`
		Name        string `json:"Name"`
		ProjectName string `json:"ProjectName"`
	}{ID: upstreamAssetID, Name: name, ProjectName: projectName})
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.do(ctx, channel, "UpdateAsset", body)
	return requestErr
}

func (a k23SeedanceVideoMaterialAdapter) DeleteAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil
	}
	projectName, err := k23MaterialProjectName(channel)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	body, err := k23MaterialIDBody(asset.UpstreamAssetID, projectName)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.do(ctx, channel, "DeleteAsset", body)
	if requestErr != nil && !requestErr.NotFound {
		return requestErr
	}
	fallbackGroupID := strings.TrimSpace(asset.UpstreamRecordID)
	if fallbackGroupID == "" {
		return nil
	}
	internal, lookupErr := model.IsVideoAssetFallbackGroup(asset.TokenID, a.Provider(), fallbackGroupID)
	if lookupErr != nil {
		logger.LogWarn(ctx, fmt.Sprintf("skip K23 fallback group cleanup because mapping lookup failed channel_id=%d error=%q", channel.Id, lookupErr.Error()))
		return nil
	}
	if internal {
		return nil
	}
	otherAssets, lookupErr := model.HasOtherVideoAssetsUsingUpstreamRecordID(asset.TokenID, a.Provider(), fallbackGroupID, asset.ID)
	if lookupErr != nil || otherAssets {
		if lookupErr != nil {
			logger.LogWarn(ctx, fmt.Sprintf("skip K23 fallback group cleanup because asset reference lookup failed channel_id=%d error=%q", channel.Id, lookupErr.Error()))
		}
		return nil
	}
	return a.DeleteGroup(ctx, channel, fallbackGroupID)
}

func (a k23SeedanceVideoMaterialAdapter) do(ctx context.Context, channel *model.Channel, action string, body []byte) (*k23MaterialResponse, *videoMaterialAdapterError) {
	if err := a.ValidateChannel(channel); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	baseURL, err := k23pkg.NormalizeHTTPSBaseURL(channel.GetBaseURL())
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	apiKey, err := k23pkg.NormalizeAPIKey(channel.Key)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	target, err := url.Parse(baseURL + "/assets/?Action=" + url.QueryEscape(action) + "&Version=" + url.QueryEscape(k23MaterialVersion))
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	logCtx := ctx
	if _, ok := ctx.Value(unifiedVideoMaterialLogContextKey{}).(*unifiedVideoMaterialLogState); ok {
		logCtx = withUnifiedVideoMaterialUpstreamStage(ctx, action)
	}
	upstreamCall := beginUnifiedVideoMaterialUpstreamCall(logCtx, channel, a.Provider(), http.MethodPost, target.String(), RedactVideoVisualValidationPayload(action, body))
	response, err := executeVideoMaterialRequest(client, req)
	if err != nil {
		upstreamCall.finish(logCtx, 0, nil, err)
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	upstreamCall.finish(logCtx, response.StatusCode, RedactVideoVisualValidationPayload(action, response.Body), nil)

	var envelope k23MaterialEnvelope
	decodeErr := common.Unmarshal(response.Body, &envelope)
	httpFailed := response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices
	if decodeErr != nil || httpFailed || envelope.ResponseMetadata.Error != nil {
		statusCode := response.StatusCode
		if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
			statusCode = http.StatusBadGateway
		}
		code := ""
		message := ""
		if envelope.ResponseMetadata.Error != nil {
			code = strings.TrimSpace(envelope.ResponseMetadata.Error.Code)
			message = strings.TrimSpace(envelope.ResponseMetadata.Error.Message)
		}
		if code == "" && httpFailed {
			code = fmt.Sprintf("HTTP_%d", response.StatusCode)
		}
		if message == "" {
			message = http.StatusText(statusCode)
		}
		outcomeUnknown := response.StatusCode >= http.StatusInternalServerError ||
			(response.StatusCode >= http.StatusMultipleChoices && response.StatusCode < http.StatusBadRequest) ||
			(!httpFailed && decodeErr != nil)
		cause := fmt.Errorf("upstream material request failed: %s", firstNonEmptyString(message, code, http.StatusText(statusCode)))
		if decodeErr != nil && !httpFailed {
			cause = fmt.Errorf("decode upstream material response: %w", decodeErr)
		}
		return nil, &videoMaterialAdapterError{
			Cause:           cause,
			StatusCode:      statusCode,
			ResponseBody:    append([]byte(nil), response.Body...),
			UpstreamCode:    code,
			UpstreamMessage: message,
			OutcomeUnknown:  outcomeUnknown,
			NotFound:        response.StatusCode == http.StatusNotFound,
		}
	}
	return &k23MaterialResponse{RawBody: append([]byte(nil), response.Body...), Result: envelope.Result}, nil
}

func k23MaterialIDBody(id, projectName string) ([]byte, error) {
	projectName, err := k23pkg.NormalizeProjectName(projectName)
	if err != nil {
		return nil, err
	}
	return common.Marshal(struct {
		ID          string `json:"Id"`
		ProjectName string `json:"ProjectName"`
	}{ID: strings.TrimSpace(id), ProjectName: projectName})
}

func k23MaterialProjectName(channel *model.Channel) (string, error) {
	if channel == nil {
		return "", fmt.Errorf("material project name is required")
	}
	return k23pkg.NormalizeProjectName(channel.GetSetting().AssetProjectName)
}

func normalizeK23AssetStatus(status string) string {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "ACTIVE", "SUCCESS", "SUCCEEDED", "COMPLETED":
		return model.VideoAssetStatusCompleted
	case "FAILED", "FAILURE", "ERROR", "REJECTED":
		return "failed"
	default:
		return "pending"
	}
}
