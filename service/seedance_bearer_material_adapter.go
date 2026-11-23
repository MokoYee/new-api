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
	seedancebearerpkg "github.com/QuantumNous/new-api/pkg/seedancebearer"
)

const (
	seedanceBearerMaterialVersion            = "2024-01-01"
	seedanceBearerFallbackAssetGroupName     = "material"
	seedanceBearerFallbackGroupLeaseDuration = 30 * time.Second
	seedanceBearerFallbackGroupWaitTimeout   = 15 * time.Second
	seedanceBearerFallbackGroupPollInterval  = 100 * time.Millisecond
)

type seedanceBearerVideoMaterialAdapter struct {
	channelType             int
	provider                string
	materialPath            string
	omitProjectNameOnDelete bool
}

type seedanceBearerMaterialResponse struct {
	RawBody []byte
	Result  json.RawMessage
}

type seedanceBearerMaterialEnvelope struct {
	ResponseMetadata struct {
		RequestID string `json:"RequestId"`
		Error     *struct {
			Code    string `json:"Code"`
			Message string `json:"Message"`
		} `json:"Error,omitempty"`
	} `json:"ResponseMetadata"`
	Result json.RawMessage `json:"Result"`
}

type seedanceBearerMaterialIDResult struct {
	ID string `json:"Id"`
}

type seedanceBearerMaterialAsset struct {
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

type seedanceBearerCreateGroupRequest struct {
	Name        string `json:"Name"`
	Description string `json:"Description,omitempty"`
	GroupType   string `json:"GroupType"`
	ProjectName string `json:"ProjectName"`
}

type seedanceBearerUpdateGroupRequest struct {
	ID          string `json:"Id"`
	Name        string `json:"Name"`
	Description string `json:"Description,omitempty"`
	ProjectName string `json:"ProjectName"`
}

type seedanceBearerCreateAssetRequest struct {
	GroupID     string `json:"GroupId"`
	Name        string `json:"Name,omitempty"`
	URL         string `json:"URL"`
	AssetType   string `json:"AssetType"`
	ProjectName string `json:"ProjectName"`
}

type seedanceBearerCreateVisualValidationRequest struct {
	CallbackURL string `json:"CallbackURL"`
	ProjectName string `json:"ProjectName"`
}

type seedanceBearerCreateVisualValidationResult struct {
	BytedToken  string `json:"BytedToken"`
	H5Link      string `json:"H5Link"`
	CallbackURL string `json:"CallbackURL"`
}

type seedanceBearerGetVisualValidationResultRequest struct {
	BytedToken  string `json:"BytedToken"`
	ProjectName string `json:"ProjectName"`
}

type seedanceBearerGetVisualValidationResultResult struct {
	GroupID string `json:"GroupId"`
}

func (a seedanceBearerVideoMaterialAdapter) Provider() string {
	if a.provider != "" {
		return a.provider
	}
	return model.VideoAssetProviderSeedanceBearer
}

func (seedanceBearerVideoMaterialAdapter) publicAssetURL(asset *model.VideoAsset) string {
	if asset == nil || strings.TrimSpace(asset.RawResponse) == "" {
		return ""
	}
	var envelope seedanceBearerMaterialEnvelope
	if common.UnmarshalJsonStr(asset.RawResponse, &envelope) != nil {
		return ""
	}
	var upstreamAsset seedanceBearerMaterialAsset
	if common.Unmarshal(envelope.Result, &upstreamAsset) != nil {
		return ""
	}
	return strings.TrimSpace(upstreamAsset.URL)
}

// Bearer Seedance 创建素材后会经历异步处理，提交任务前需刷新 pending 状态。
func (seedanceBearerVideoMaterialAdapter) refreshPendingAssetOnTaskSubmit() {}

// EnsureFallbackAssetGroup 为 Bearer Seedance 无组素材获取同一 Token、同一物理素材库下
// 可复用的隐藏上游素材组。组名固定，避免随机后缀命中上游内容安全关键词。
func (a seedanceBearerVideoMaterialAdapter) EnsureFallbackAssetGroup(ctx context.Context, channel *model.Channel, tokenID int) (string, *videoMaterialAdapterError) {
	return a.ensureFallbackAssetGroup(ctx, channel, tokenID, a)
}

// ensureFallbackAssetGroup 保持隐藏组与实际适配器的素材库身份一致，防止跨渠道复用。
func (a seedanceBearerVideoMaterialAdapter) ensureFallbackAssetGroup(ctx context.Context, channel *model.Channel, tokenID int, adapter videoMaterialAdapter) (string, *videoMaterialAdapterError) {
	if ctx == nil {
		ctx = context.Background()
	}
	if tokenID <= 0 {
		return "", &videoMaterialAdapterError{Cause: fmt.Errorf("token identity is required"), StatusCode: http.StatusBadRequest}
	}
	library, err := resolveVideoMaterialLibrary(channel, adapter)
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
	deadline := time.Now().Add(seedanceBearerFallbackGroupWaitTimeout)
	for {
		if fallback.Status == model.VideoAssetFallbackGroupStatusActive && strings.TrimSpace(fallback.UpstreamGroupID) != "" {
			return strings.TrimSpace(fallback.UpstreamGroupID), nil
		}
		if fallback.Status == model.VideoAssetFallbackGroupStatusUnknown {
			if _, recoverErr := model.RecoverUnknownVideoAssetFallbackGroup(fallback); recoverErr != nil {
				return "", &videoMaterialAdapterError{Cause: recoverErr}
			}
			fallback, found, err = model.GetVideoAssetFallbackGroup(tokenID, a.Provider(), libraryKey)
			if err != nil || !found || fallback == nil {
				return "", &videoMaterialAdapterError{Cause: fmt.Errorf("fallback asset group recovery lookup failed: %v", err)}
			}
			if fallback.Status == model.VideoAssetFallbackGroupStatusUnknown {
				return "", &videoMaterialAdapterError{Cause: fmt.Errorf("previous fallback asset group creation is being confirmed"), StatusCode: http.StatusTooManyRequests, InProgress: true}
			}
			continue
		}
		claimedGroup, claimed, claimErr := model.ClaimVideoAssetFallbackGroupCreation(
			fallback.ID, owner, common.GetTimestamp()+int64(seedanceBearerFallbackGroupLeaseDuration/time.Second),
		)
		if claimErr != nil {
			return "", &videoMaterialAdapterError{Cause: claimErr}
		} else if claimed {
			if claimedGroup == nil {
				return "", &videoMaterialAdapterError{Cause: fmt.Errorf("fallback asset group lease is missing"), OutcomeUnknown: true}
			}
			upstreamGroupID, adapterErr := adapter.CreateGroup(ctx, channel, videoMaterialGroupInput{
				Name:      seedanceBearerFallbackAssetGroupName,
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
				StatusCode: http.StatusTooManyRequests,
				InProgress: true,
			}
		}
		timer := time.NewTimer(seedanceBearerFallbackGroupPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", &videoMaterialAdapterError{Cause: ctx.Err(), StatusCode: http.StatusTooManyRequests, InProgress: true}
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

func (a seedanceBearerVideoMaterialAdapter) ValidateChannel(channel *model.Channel) error {
	channelType := a.channelType
	if channelType == 0 {
		channelType = constant.ChannelTypeSeedanceBearer
	}
	if channel == nil || channel.Type != channelType || channel.ChannelInfo.IsMultiKey {
		return fmt.Errorf("invalid stateful material channel")
	}
	if _, err := seedancebearerpkg.NormalizeAPIKey(channel.Key); err != nil {
		return err
	}
	if _, err := seedancebearerpkg.NormalizeHTTPSBaseURL(channel.GetBaseURL()); err != nil {
		return err
	}
	if materialBaseURL := strings.TrimSpace(channel.GetSetting().AssetBaseURL); materialBaseURL != "" {
		if _, err := seedancebearerpkg.NormalizeHTTPSBaseURL(materialBaseURL); err != nil {
			return err
		}
	}
	if _, err := seedancebearerpkg.NormalizeRegion(channel.GetSetting().AssetRegion); err != nil {
		return err
	}
	_, err := seedanceBearerMaterialProjectName(channel)
	return err
}

// MaterialRoutingRegion 仅供统一层 Region 路由和响应元数据回退使用。
// Bearer Seedance 上游素材接口使用 Bearer 认证，不会收到该 Region 字段，也不会参与上游请求。
func (seedanceBearerVideoMaterialAdapter) MaterialRoutingRegion(channel *model.Channel) string {
	if channel == nil {
		return seedancebearerpkg.DefaultMaterialRegion
	}
	region, err := seedancebearerpkg.NormalizeRegion(channel.GetSetting().AssetRegion)
	if err != nil {
		return ""
	}
	return region
}

func (a seedanceBearerVideoMaterialAdapter) MaterialLibraryIdentity(channel *model.Channel) (string, error) {
	if err := a.ValidateChannel(channel); err != nil {
		return "", err
	}
	// 素材请求地址允许与视频地址分离；该地址也必须参与素材库身份计算，
	// 避免两个相同凭证但素材命名空间不同的渠道错误复用上游素材 ID。
	baseURL, err := seedanceBearerMaterialBaseURL(channel)
	if err != nil {
		return "", err
	}
	apiKey, err := seedancebearerpkg.NormalizeAPIKey(channel.Key)
	if err != nil {
		return "", err
	}
	projectName, err := seedanceBearerMaterialProjectName(channel)
	if err != nil {
		return "", err
	}
	// DX 的素材路径属于上游命名空间，必须参与素材库身份计算；旧渠道保持原身份。
	if a.materialPath != "" {
		baseURL += a.materialPath
	}
	return materialLibraryIdentity(a.Provider(), baseURL, projectName, apiKey)
}

func (a seedanceBearerVideoMaterialAdapter) ValidateVisualValidation(channel *model.Channel, projectName string) error {
	if err := a.ValidateChannel(channel); err != nil {
		return err
	}
	configuredProject, err := seedanceBearerMaterialProjectName(channel)
	if err != nil {
		return err
	}
	if configuredProject != strings.TrimSpace(projectName) {
		return fmt.Errorf("ProjectName does not match the configured material project")
	}
	return nil
}

func (a seedanceBearerVideoMaterialAdapter) CreateVisualValidationSession(ctx context.Context, channel *model.Channel, input videoMaterialVisualValidationInput) (*videoMaterialVisualValidationSession, *videoMaterialAdapterError) {
	if err := a.ValidateVisualValidation(channel, input.ProjectName); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusBadRequest}
	}
	body, err := common.Marshal(seedanceBearerCreateVisualValidationRequest{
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
	var result seedanceBearerCreateVisualValidationResult
	if err := common.Unmarshal(seedanceBearerMaterialResultPayload(response), &result); err != nil {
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

func (a seedanceBearerVideoMaterialAdapter) GetVisualValidationResult(ctx context.Context, channel *model.Channel, bytedToken, projectName string) (string, *videoMaterialAdapterError) {
	if err := a.ValidateVisualValidation(channel, projectName); err != nil {
		return "", &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusBadRequest}
	}
	body, err := common.Marshal(seedanceBearerGetVisualValidationResultRequest{
		BytedToken: strings.TrimSpace(bytedToken), ProjectName: projectName,
	})
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, "GetVisualValidateResult", body)
	if requestErr != nil {
		return "", requestErr
	}
	var result seedanceBearerGetVisualValidationResultResult
	if err := common.Unmarshal(seedanceBearerMaterialResultPayload(response), &result); err != nil {
		return "", &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	// 上游可能在认证回调成功后先返回空 GroupId，表示结果尚未完成落组。
	// 这是上游的 HTTP 200 业务响应，不应被升级成网关错误；统一层会原样返回空 GroupId，供客户端继续查询。
	return strings.TrimSpace(result.GroupID), nil
}

func seedanceBearerMaterialResultPayload(response *seedanceBearerMaterialResponse) []byte {
	if response == nil {
		return nil
	}
	if len(response.Result) > 0 && string(response.Result) != "null" {
		return response.Result
	}
	return response.RawBody
}

func (a seedanceBearerVideoMaterialAdapter) CreateGroup(ctx context.Context, channel *model.Channel, input videoMaterialGroupInput) (string, *videoMaterialAdapterError) {
	projectName, err := seedanceBearerMaterialProjectName(channel)
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	groupType := strings.TrimSpace(input.GroupType)
	if groupType == "" {
		groupType = model.VideoAssetGroupTypeAIGC
	}
	body, err := common.Marshal(seedanceBearerCreateGroupRequest{
		Name: input.Name, Description: input.Description, GroupType: groupType, ProjectName: projectName,
	})
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, "CreateAssetGroup", body)
	if requestErr != nil {
		return "", requestErr
	}
	var result seedanceBearerMaterialIDResult
	if err := common.Unmarshal(response.Result, &result); err != nil || strings.TrimSpace(result.ID) == "" {
		if err == nil {
			err = fmt.Errorf("upstream response is missing group id")
		}
		return "", &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	return strings.TrimSpace(result.ID), nil
}

func (a seedanceBearerVideoMaterialAdapter) UpdateGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string, input videoMaterialGroupInput) *videoMaterialAdapterError {
	upstreamGroupID = strings.TrimSpace(upstreamGroupID)
	if upstreamGroupID == "" {
		return nil
	}
	projectName, err := seedanceBearerMaterialProjectName(channel)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	body, err := common.Marshal(seedanceBearerUpdateGroupRequest{
		ID: upstreamGroupID, Name: input.Name, Description: input.Description, ProjectName: projectName,
	})
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.do(ctx, channel, "UpdateAssetGroup", body)
	return requestErr
}

func (a seedanceBearerVideoMaterialAdapter) DeleteGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string) *videoMaterialAdapterError {
	upstreamGroupID = strings.TrimSpace(upstreamGroupID)
	if upstreamGroupID == "" {
		return nil
	}
	projectName, err := seedanceBearerMaterialProjectName(channel)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	body, err := seedanceBearerMaterialIDBody(upstreamGroupID, projectName)
	if a.omitProjectNameOnDelete {
		body, err = common.Marshal(struct {
			ID string `json:"Id"`
		}{ID: upstreamGroupID})
	}
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.do(ctx, channel, "DeleteAssetGroup", body)
	if requestErr != nil && requestErr.NotFound {
		return nil
	}
	return requestErr
}

func (a seedanceBearerVideoMaterialAdapter) CreateAsset(ctx context.Context, channel *model.Channel, input videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	if err := a.ValidateAssetInput(input); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	assetType, err := normalizeUnifiedVideoMaterialAssetType(input.AssetType)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	projectName, err := seedanceBearerMaterialProjectName(channel)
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
	body, err := common.Marshal(seedanceBearerCreateAssetRequest{
		GroupID: upstreamGroupID, Name: input.Name, URL: input.URL, AssetType: assetType, ProjectName: projectName,
	})
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, "CreateAsset", body)
	if requestErr != nil {
		return nil, requestErr
	}
	var result seedanceBearerMaterialIDResult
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

func (seedanceBearerVideoMaterialAdapter) ValidateAssetInput(input videoMaterialAssetInput) error {
	_, err := normalizeUnifiedVideoMaterialAssetType(input.AssetType)
	return err
}

func (a seedanceBearerVideoMaterialAdapter) RefreshAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil, nil
	}
	projectName, err := seedanceBearerMaterialProjectName(channel)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	body, err := seedanceBearerMaterialIDBody(asset.UpstreamAssetID, projectName)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, "GetAsset", body)
	if requestErr != nil {
		return nil, requestErr
	}
	var upstreamAsset seedanceBearerMaterialAsset
	if err := common.Unmarshal(response.Result, &upstreamAsset); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	assetID := strings.TrimSpace(upstreamAsset.ID)
	if assetID == "" {
		assetID = strings.TrimSpace(asset.UpstreamAssetID)
	}
	status := normalizeSeedanceBearerAssetStatus(upstreamAsset.Status)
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

func (a seedanceBearerVideoMaterialAdapter) VerifyPublicAsset(ctx context.Context, channel *model.Channel, upstreamAssetID string) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	return a.RefreshAsset(ctx, channel, &model.VideoAsset{UpstreamAssetID: upstreamAssetID})
}

func (a seedanceBearerVideoMaterialAdapter) UpdateAsset(ctx context.Context, channel *model.Channel, upstreamAssetID, name string) *videoMaterialAdapterError {
	upstreamAssetID = strings.TrimSpace(upstreamAssetID)
	if upstreamAssetID == "" {
		return nil
	}
	projectName, err := seedanceBearerMaterialProjectName(channel)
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

func (a seedanceBearerVideoMaterialAdapter) DeleteAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil
	}
	projectName, err := seedanceBearerMaterialProjectName(channel)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	body, err := seedanceBearerMaterialIDBody(asset.UpstreamAssetID, projectName)
	if a.omitProjectNameOnDelete {
		body, err = common.Marshal(struct {
			ID string `json:"Id"`
		}{ID: strings.TrimSpace(asset.UpstreamAssetID)})
	}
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
		logger.LogWarn(ctx, fmt.Sprintf("skip Seedance Bearer fallback group cleanup because mapping lookup failed channel_id=%d error=%q", channel.Id, lookupErr.Error()))
		return nil
	}
	if internal {
		return nil
	}
	otherAssets, lookupErr := model.HasOtherVideoAssetsUsingUpstreamRecordID(asset.TokenID, a.Provider(), fallbackGroupID, asset.ID)
	if lookupErr != nil || otherAssets {
		if lookupErr != nil {
			logger.LogWarn(ctx, fmt.Sprintf("skip Seedance Bearer fallback group cleanup because asset reference lookup failed channel_id=%d error=%q", channel.Id, lookupErr.Error()))
		}
		return nil
	}
	return a.DeleteGroup(ctx, channel, fallbackGroupID)
}

func (a seedanceBearerVideoMaterialAdapter) do(ctx context.Context, channel *model.Channel, action string, body []byte) (*seedanceBearerMaterialResponse, *videoMaterialAdapterError) {
	if err := a.ValidateChannel(channel); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	baseURL, err := seedanceBearerMaterialBaseURL(channel)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	apiKey, err := seedancebearerpkg.NormalizeAPIKey(channel.Key)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	materialPath := a.materialPath
	if materialPath == "" {
		materialPath = "/"
	}
	target, err := url.Parse(baseURL + materialPath + "?Action=" + url.QueryEscape(action) + "&Version=" + url.QueryEscape(seedanceBearerMaterialVersion))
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
	upstreamCall := beginUnifiedVideoMaterialUpstreamCall(logCtx, channel, a.Provider(), http.MethodPost, target.String(), VideoVisualValidationLogPayload(action, "material_upstream_request", body))
	response, err := executeVideoMaterialRequest(client, req)
	if err != nil {
		upstreamCall.finish(logCtx, 0, nil, err)
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	upstreamCall.finish(logCtx, response.StatusCode, VideoVisualValidationLogPayload(action, "material_upstream_response", response.Body), nil)

	var envelope seedanceBearerMaterialEnvelope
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
			SourceURLDownloadFailed: action == "CreateAsset" &&
				isVideoMaterialSourceURLDownloadFailed(code),
		}
	}
	return &seedanceBearerMaterialResponse{RawBody: append([]byte(nil), response.Body...), Result: envelope.Result}, nil
}

func seedanceBearerMaterialIDBody(id, projectName string) ([]byte, error) {
	projectName, err := seedancebearerpkg.NormalizeProjectName(projectName)
	if err != nil {
		return nil, err
	}
	return common.Marshal(struct {
		ID          string `json:"Id"`
		ProjectName string `json:"ProjectName"`
	}{ID: strings.TrimSpace(id), ProjectName: projectName})
}

func seedanceBearerMaterialProjectName(channel *model.Channel) (string, error) {
	if channel == nil {
		return "", fmt.Errorf("material project name is required")
	}
	return seedancebearerpkg.NormalizeProjectName(channel.GetSetting().AssetProjectName)
}

func seedanceBearerMaterialBaseURL(channel *model.Channel) (string, error) {
	if channel == nil {
		return "", fmt.Errorf("material base URL is required")
	}
	baseURL := strings.TrimSpace(channel.GetSetting().AssetBaseURL)
	if baseURL == "" {
		baseURL = channel.GetBaseURL()
	}
	return seedancebearerpkg.NormalizeHTTPSBaseURL(baseURL)
}

func normalizeSeedanceBearerAssetStatus(status string) string {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "ACTIVE", "SUCCESS", "SUCCEEDED", "COMPLETED":
		return model.VideoAssetStatusCompleted
	case "FAILED", "FAILURE", "ERROR", "REJECTED":
		return "failed"
	default:
		return "pending"
	}
}
