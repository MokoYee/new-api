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
	"github.com/QuantumNous/new-api/model"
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
	UpstreamRecordID string
	UpstreamAssetID  string
	UpstreamAssetURL string
	Status           string
	RawResponse      string
	Error            string
	NextPollAt       int64
}

type videoMaterialAdapterError struct {
	Cause          error
	OutcomeUnknown bool
	NotFound       bool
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
	body, err := common.Marshal(videoMaterialAssetCreateRequest{
		GroupID:   common.GetPointer(input.UpstreamGroupID),
		AssetType: common.GetPointer(input.AssetType),
		URL:       common.GetPointer(input.URL),
		Name:      common.GetPointer(input.Name),
	})
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, http.MethodPost, "/api/v1/assets", body)
	if requestErr != nil {
		return nil, requestErr
	}
	assetID := videoMaterialResponseAssetID(response.Body)
	if assetID == "" {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("upstream response is missing asset id"), OutcomeUnknown: true}
	}
	return &videoMaterialAssetBinding{
		UpstreamAssetID:  assetID,
		UpstreamAssetURL: model.VideoAssetURLPrefix + assetID,
		Status:           normalizeTurboVideoAssetStatus(videoMaterialResponseStatus(response.Body)),
		RawResponse:      string(response.Body),
		Error:            videoMaterialResponseError(response.Body),
	}, nil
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
	req, err := http.NewRequestWithContext(ctx, method, videoMaterialBaseURL(channel)+requestPath, bytes.NewReader(body))
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := executeVideoMaterialRequest(client, req)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, &videoMaterialAdapterError{
			Cause:          fmt.Errorf("upstream HTTP %d", response.StatusCode),
			OutcomeUnknown: response.StatusCode >= http.StatusInternalServerError,
			NotFound:       response.StatusCode == http.StatusNotFound,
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
			Cause:          fmt.Errorf("upstream HTTP %d", statusCode),
			OutcomeUnknown: statusCode >= http.StatusInternalServerError,
			NotFound:       statusCode == http.StatusNotFound,
		}
	}
	if !vvdanceResponseSucceeded(responseBody) {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("upstream rejected asset create")}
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
		if errors.As(err, &deleteErr) {
			outcomeUnknown = deleteErr.outcomeUnknown
		}
		return &videoMaterialAdapterError{Cause: err, OutcomeUnknown: outcomeUnknown}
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
