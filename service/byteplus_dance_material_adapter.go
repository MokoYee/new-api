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
	bytepluspkg "github.com/QuantumNous/new-api/pkg/byteplusdance"
)

const (
	bytePlusMaterialService = "ark"
	bytePlusMaterialVersion = "2024-01-01"
)

type bytePlusDanceVideoMaterialAdapter struct{}

func (bytePlusDanceVideoMaterialAdapter) publicAssetURL(asset *model.VideoAsset) string {
	if asset == nil || strings.TrimSpace(asset.RawResponse) == "" {
		return ""
	}
	var envelope bytePlusMaterialEnvelope
	if common.UnmarshalJsonStr(asset.RawResponse, &envelope) != nil {
		return ""
	}
	var upstreamAsset bytePlusMaterialAsset
	if common.Unmarshal(envelope.Result, &upstreamAsset) != nil {
		return ""
	}
	return strings.TrimSpace(upstreamAsset.URL)
}

type bytePlusMaterialResponse struct {
	RawBody []byte
	Result  json.RawMessage
}

type bytePlusMaterialEnvelope struct {
	ResponseMetadata struct {
		RequestID string `json:"RequestId"`
		Error     *struct {
			Code    string `json:"Code"`
			Message string `json:"Message"`
		} `json:"Error,omitempty"`
	} `json:"ResponseMetadata"`
	Result json.RawMessage `json:"Result"`
}

type bytePlusMaterialIDResult struct {
	ID string `json:"Id"`
}

type bytePlusMaterialAsset struct {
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

type bytePlusCreateGroupRequest struct {
	Name        string `json:"Name"`
	Description string `json:"Description,omitempty"`
	GroupType   string `json:"GroupType"`
	ProjectName string `json:"ProjectName"`
}

type bytePlusUpdateGroupRequest struct {
	ID          string `json:"Id"`
	Name        string `json:"Name"`
	Description string `json:"Description,omitempty"`
	ProjectName string `json:"ProjectName"`
}

type bytePlusCreateAssetRequest struct {
	GroupID     string `json:"GroupId"`
	Name        string `json:"Name,omitempty"`
	URL         string `json:"URL"`
	AssetType   string `json:"AssetType"`
	ProjectName string `json:"ProjectName"`
}

func (bytePlusDanceVideoMaterialAdapter) Provider() string {
	return model.VideoAssetProviderBytePlusDance
}

func (bytePlusDanceVideoMaterialAdapter) ValidateChannel(channel *model.Channel) error {
	if channel == nil || channel.Type != constant.ChannelTypeBytePlusDance || channel.ChannelInfo.IsMultiKey {
		return fmt.Errorf("invalid stateful material channel")
	}
	if _, err := bytepluspkg.ParseCredentials(channel.Key); err != nil {
		return err
	}
	if _, err := bytepluspkg.NormalizeHTTPSOrigin(bytePlusMaterialBaseURL(channel)); err != nil {
		return err
	}
	if _, err := bytepluspkg.NormalizeRegion(bytePlusMaterialRegion(channel)); err != nil {
		return err
	}
	_, err := bytePlusMaterialProjectName(channel)
	return err
}

func (a bytePlusDanceVideoMaterialAdapter) MaterialLibraryIdentity(channel *model.Channel) (string, error) {
	if err := a.ValidateChannel(channel); err != nil {
		return "", err
	}
	credentials, err := bytepluspkg.ParseCredentials(channel.Key)
	if err != nil {
		return "", err
	}
	projectName, err := bytePlusMaterialProjectName(channel)
	if err != nil {
		return "", err
	}
	return materialLibraryIdentity(
		a.Provider(), bytePlusMaterialBaseURL(channel), bytePlusMaterialRegion(channel), projectName,
		credentials.MaterialAccessKey, credentials.MaterialSecretKey,
	)
}

func (a bytePlusDanceVideoMaterialAdapter) CreateGroup(ctx context.Context, channel *model.Channel, input videoMaterialGroupInput) (string, *videoMaterialAdapterError) {
	projectName, err := bytePlusMaterialProjectName(channel)
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	groupType := strings.TrimSpace(input.GroupType)
	if groupType == "" {
		groupType = model.VideoAssetGroupTypeAIGC
	}
	body, err := common.Marshal(bytePlusCreateGroupRequest{
		Name: input.Name, Description: input.Description, GroupType: groupType, ProjectName: projectName,
	})
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, "CreateAssetGroup", body)
	if requestErr != nil {
		return "", requestErr
	}
	var result bytePlusMaterialIDResult
	if err := common.Unmarshal(response.Result, &result); err != nil || strings.TrimSpace(result.ID) == "" {
		if err == nil {
			err = fmt.Errorf("upstream response is missing group id")
		}
		return "", &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	return strings.TrimSpace(result.ID), nil
}

func (a bytePlusDanceVideoMaterialAdapter) UpdateGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string, input videoMaterialGroupInput) *videoMaterialAdapterError {
	if strings.TrimSpace(upstreamGroupID) == "" {
		return nil
	}
	projectName, err := bytePlusMaterialProjectName(channel)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	body, err := common.Marshal(bytePlusUpdateGroupRequest{
		ID: upstreamGroupID, Name: input.Name, Description: input.Description, ProjectName: projectName,
	})
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.do(ctx, channel, "UpdateAssetGroup", body)
	return requestErr
}

func (a bytePlusDanceVideoMaterialAdapter) DeleteGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string) *videoMaterialAdapterError {
	if strings.TrimSpace(upstreamGroupID) == "" {
		return nil
	}
	projectName, err := bytePlusMaterialProjectName(channel)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	body, err := bytePlusMaterialIDBody(upstreamGroupID, projectName)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.do(ctx, channel, "DeleteAssetGroup", body)
	if requestErr != nil && requestErr.NotFound {
		return nil
	}
	return requestErr
}

func (a bytePlusDanceVideoMaterialAdapter) CreateAsset(ctx context.Context, channel *model.Channel, input videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	projectName, err := bytePlusMaterialProjectName(channel)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	upstreamGroupID := strings.TrimSpace(input.UpstreamGroupID)
	fallbackGroupCreated := false
	if upstreamGroupID == "" {
		fallbackGroupID, groupErr := a.CreateGroup(ctx, channel, videoMaterialGroupInput{
			Name:      "material-" + strings.ToLower(common.GetRandomString(12)),
			GroupType: model.VideoAssetGroupTypeAIGC,
		})
		if groupErr != nil {
			return nil, groupErr
		}
		upstreamGroupID = fallbackGroupID
		fallbackGroupCreated = true
	}
	body, err := common.Marshal(bytePlusCreateAssetRequest{
		GroupID:     upstreamGroupID,
		Name:        input.Name,
		URL:         input.URL,
		AssetType:   input.AssetType,
		ProjectName: projectName,
	})
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, "CreateAsset", body)
	if requestErr != nil {
		if fallbackGroupCreated && !requestErr.OutcomeUnknown {
			if cleanupErr := a.DeleteGroup(ctx, channel, upstreamGroupID); cleanupErr != nil {
				logger.LogWarn(ctx, fmt.Sprintf(
					"failed to clean up BytePlus fallback material group channel_id=%d error=%q",
					channel.Id, cleanupErr.Error(),
				))
			}
		}
		return nil, requestErr
	}
	var result bytePlusMaterialIDResult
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
	if fallbackGroupCreated {
		// 未归组素材由内部兜底组承载；保留组 ID，以便删除素材后回收上游孤儿组。
		binding.UpstreamRecordID = upstreamGroupID
	}
	return binding, nil
}

func (a bytePlusDanceVideoMaterialAdapter) RefreshAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil, nil
	}
	projectName, err := bytePlusMaterialProjectName(channel)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	body, err := bytePlusMaterialIDBody(asset.UpstreamAssetID, projectName)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, "GetAsset", body)
	if requestErr != nil {
		return nil, requestErr
	}
	var upstreamAsset bytePlusMaterialAsset
	if err := common.Unmarshal(response.Result, &upstreamAsset); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	assetID := strings.TrimSpace(upstreamAsset.ID)
	if assetID == "" {
		assetID = strings.TrimSpace(asset.UpstreamAssetID)
	}
	status := normalizeBytePlusAssetStatus(upstreamAsset.Status)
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
	return binding, nil
}

func (a bytePlusDanceVideoMaterialAdapter) UpdateAsset(ctx context.Context, channel *model.Channel, upstreamAssetID, name string) *videoMaterialAdapterError {
	if strings.TrimSpace(upstreamAssetID) == "" {
		return nil
	}
	projectName, err := bytePlusMaterialProjectName(channel)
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

func (a bytePlusDanceVideoMaterialAdapter) DeleteAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError {
	if requestErr := a.deleteAssetResource(ctx, channel, asset); requestErr != nil {
		return requestErr
	}
	if asset == nil {
		return nil
	}
	fallbackGroupID := strings.TrimSpace(asset.UpstreamRecordID)
	if fallbackGroupID == "" {
		return nil
	}
	return a.DeleteGroup(ctx, channel, fallbackGroupID)
}

func (a bytePlusDanceVideoMaterialAdapter) deleteAssetResource(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil
	}
	projectName, err := bytePlusMaterialProjectName(channel)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	body, err := bytePlusMaterialIDBody(asset.UpstreamAssetID, projectName)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.do(ctx, channel, "DeleteAsset", body)
	if requestErr != nil && !requestErr.NotFound {
		return requestErr
	}
	return nil
}

func (a bytePlusDanceVideoMaterialAdapter) reclaimAssetCapacity(ctx context.Context, channel *model.Channel) bool {
	if channel == nil {
		return false
	}
	leaseName := fmt.Sprintf("asset-capacity-channel-%d", channel.Id)
	leaseOwner := requestIDFromContext(ctx) + ":" + strings.ToLower(common.GetRandomString(12))
	locked, err := model.AcquireNamedLease(ctx, leaseName, leaseOwner, time.Minute)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("Ark asset capacity lease failed channel_id=%d err=%v", channel.Id, err))
		return false
	}
	if !locked {
		return false
	}
	defer func() {
		if releaseErr := model.ReleaseNamedLease(context.WithoutCancel(ctx), leaseName, leaseOwner); releaseErr != nil {
			logger.LogWarn(ctx, fmt.Sprintf("Ark asset capacity lease release failed channel_id=%d err=%v", channel.Id, releaseErr))
		}
	}()

	asset, found, err := model.FindOldestEvictableVideoAsset(ctx, channel.Id, a.Provider())
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("Ark asset capacity candidate lookup failed channel_id=%d err=%v", channel.Id, err))
		return false
	}
	if !found {
		logger.LogWarn(ctx, fmt.Sprintf("Ark asset capacity cleanup found no safe candidate channel_id=%d", channel.Id))
		return false
	}
	claimed, err := model.ClaimVideoAssetCapacityEviction(asset)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("Ark asset capacity candidate claim failed channel_id=%d asset_id=%d err=%v", channel.Id, asset.ID, err))
		return false
	}
	if !claimed {
		return false
	}

	cleanupCtx := withUnifiedVideoMaterialUpstreamStage(ctx, "CapacityCleanup")
	if deleteErr := a.deleteAssetResource(cleanupCtx, channel, asset); deleteErr != nil {
		logger.LogWarn(ctx, fmt.Sprintf(
			"Ark asset capacity cleanup failed channel_id=%d asset_id=%d err=%v",
			channel.Id, asset.ID, deleteErr,
		))
		if deleteErr.OutcomeUnknown {
			if stateErr := model.RecordVideoAssetDeleteUnknown(asset.TokenID, asset.PublicAssetID, deleteErr.Error()); stateErr != nil {
				logger.LogWarn(ctx, fmt.Sprintf("Ark asset capacity unknown delete state save failed channel_id=%d asset_id=%d err=%v", channel.Id, asset.ID, stateErr))
			}
		} else if _, stateErr := model.RestoreVideoAssetAfterDeleteFailure(asset.TokenID, asset.PublicAssetID, asset.Status, deleteErr.Error()); stateErr != nil {
			logger.LogWarn(ctx, fmt.Sprintf("Ark asset capacity delete rollback failed channel_id=%d asset_id=%d err=%v", channel.Id, asset.ID, stateErr))
		}
		return false
	}
	if fallbackGroupID := strings.TrimSpace(asset.UpstreamRecordID); fallbackGroupID != "" {
		if cleanupErr := a.DeleteGroup(cleanupCtx, channel, fallbackGroupID); cleanupErr != nil {
			// 素材本身已经确认删除，兜底组清理失败不能阻止容量恢复和创建重放。
			logger.LogWarn(ctx, fmt.Sprintf("Ark capacity fallback group cleanup failed channel_id=%d asset_id=%d err=%v", channel.Id, asset.ID, cleanupErr))
		}
	}
	completed, err := model.CompleteVideoAssetCapacityEviction(asset.TokenID, asset.PublicAssetID)
	if err != nil || !completed {
		// 上游资源已经确认删除，标记失败不能重新占回容量；后续查询仍会按不存在进入修复。
		logger.LogWarn(ctx, fmt.Sprintf(
			"Ark evicted asset mapping update failed channel_id=%d asset_id=%d err=%v",
			channel.Id, asset.ID, err,
		))
	}
	return true
}

func (a bytePlusDanceVideoMaterialAdapter) do(ctx context.Context, channel *model.Channel, action string, body []byte) (*bytePlusMaterialResponse, *videoMaterialAdapterError) {
	if err := a.ValidateChannel(channel); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	credentials, err := bytepluspkg.ParseCredentials(channel.Key)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	baseURL := bytePlusMaterialBaseURL(channel)
	target, err := url.Parse(baseURL + "/?Action=" + url.QueryEscape(action) + "&Version=" + url.QueryEscape(bytePlusMaterialVersion))
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	signedHeaders, err := bytepluspkg.SignMaterialRequest(
		http.MethodPost,
		target,
		body,
		credentials,
		bytePlusMaterialRegion(channel),
		bytePlusMaterialService,
		time.Now(),
	)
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
	bytepluspkg.ApplyMaterialHeaders(req, signedHeaders)
	upstreamCall := beginUnifiedVideoMaterialUpstreamCall(ctx, channel, a.Provider(), http.MethodPost, target.String(), body)
	response, err := executeVideoMaterialRequest(client, req)
	if err != nil {
		upstreamCall.finish(ctx, 0, nil, err)
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	upstreamCall.finish(ctx, response.StatusCode, response.Body, nil)
	var envelope bytePlusMaterialEnvelope
	if err := common.Unmarshal(response.Body, &envelope); err != nil {
		return nil, &videoMaterialAdapterError{
			Cause:           fmt.Errorf("decode upstream material response: %w", err),
			StatusCode:      response.StatusCode,
			ResponseBody:    append([]byte(nil), response.Body...),
			OutcomeUnknown:  response.StatusCode >= http.StatusInternalServerError || response.StatusCode < http.StatusBadRequest,
			UpstreamMessage: "",
		}
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices || envelope.ResponseMetadata.Error != nil {
		statusCode := response.StatusCode
		if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
			statusCode = http.StatusBadGateway
		}
		code, message := bytePlusMaterialError(envelope, response.Body)
		return nil, &videoMaterialAdapterError{
			Cause:           fmt.Errorf("upstream material request failed: %s", firstNonEmptyString(message, code, http.StatusText(statusCode))),
			StatusCode:      statusCode,
			ResponseBody:    append([]byte(nil), response.Body...),
			UpstreamCode:    code,
			UpstreamMessage: message,
			OutcomeUnknown:  response.StatusCode >= http.StatusInternalServerError || (response.StatusCode >= http.StatusMultipleChoices && response.StatusCode < http.StatusBadRequest),
			NotFound:        bytePlusMaterialNotFound(response.StatusCode, code, message),
			CapacityExhausted: action == "CreateAsset" && bytePlusMaterialCapacityExhausted(
				response.StatusCode, code,
			),
		}
	}
	return &bytePlusMaterialResponse{RawBody: append([]byte(nil), response.Body...), Result: envelope.Result}, nil
}

func bytePlusMaterialIDBody(id, projectName string) ([]byte, error) {
	projectName, err := bytepluspkg.NormalizeProjectName(projectName)
	if err != nil {
		return nil, err
	}
	return common.Marshal(struct {
		ID          string `json:"Id"`
		ProjectName string `json:"ProjectName"`
	}{ID: strings.TrimSpace(id), ProjectName: projectName})
}

func bytePlusMaterialError(envelope bytePlusMaterialEnvelope, body []byte) (string, string) {
	if envelope.ResponseMetadata.Error != nil {
		return strings.TrimSpace(envelope.ResponseMetadata.Error.Code), strings.TrimSpace(envelope.ResponseMetadata.Error.Message)
	}
	return "", strings.TrimSpace(videoMaterialResponseError(body))
}

func bytePlusMaterialNotFound(statusCode int, code, message string) bool {
	if statusCode == http.StatusNotFound {
		return true
	}
	code = strings.ToLower(strings.TrimSpace(code))
	message = strings.ToLower(strings.TrimSpace(message))
	return (strings.Contains(code, "notfound") || strings.HasPrefix(code, "invalidparameter")) &&
		(strings.Contains(message, "not found") || strings.Contains(message, "does not exist"))
}

func bytePlusMaterialCapacityExhausted(statusCode int, code string) bool {
	if statusCode < http.StatusBadRequest || statusCode >= http.StatusInternalServerError {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "operationdenied.filequotaexceeded", "quotasharedpoolexceeded":
		return true
	default:
		return false
	}
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return "upstream request failed"
}

func normalizeBytePlusAssetStatus(status string) string {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "ACTIVE", "SUCCESS", "SUCCEEDED", "COMPLETED":
		return model.VideoAssetStatusCompleted
	case "FAILED", "FAILURE", "ERROR":
		return "failed"
	default:
		return "pending"
	}
}

func bytePlusMaterialBaseURL(channel *model.Channel) string {
	if channel == nil {
		return ""
	}
	return strings.TrimRight(strings.TrimSpace(channel.GetSetting().AssetBaseURL), "/")
}

func bytePlusMaterialRegion(channel *model.Channel) string {
	if channel != nil {
		if region := strings.TrimSpace(channel.GetSetting().AssetRegion); region != "" {
			return region
		}
	}
	return bytepluspkg.DefaultMaterialRegion
}

func bytePlusMaterialProjectName(channel *model.Channel) (string, error) {
	if channel == nil {
		return "", fmt.Errorf("material project name is required")
	}
	return bytepluspkg.NormalizeProjectName(channel.GetSetting().AssetProjectName)
}
