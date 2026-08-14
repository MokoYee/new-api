package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	hcatompkg "github.com/QuantumNous/new-api/pkg/hcatom"
	"github.com/tidwall/gjson"
)

const hcAtomAssetPollDelay = 5 * time.Second

type hcAtomVideoMaterialAdapter struct{}

type hcAtomMaterialResponse struct {
	RawBody []byte
	Data    json.RawMessage
}

type hcAtomMaterialEnvelope struct {
	Message string          `json:"msg"`
	Data    json.RawMessage `json:"data"`
}

type hcAtomMaterialGroup struct {
	GroupID string `json:"groupId"`
}

type hcAtomMaterialAsset struct {
	ID        string `json:"id"`
	GroupID   string `json:"groupId"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	AssetType string `json:"assetType"`
	Status    string `json:"status"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Error     *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type hcAtomCreateGroupRequest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type hcAtomCreateAssetRequest struct {
	URL       string `json:"url"`
	Name      string `json:"name,omitempty"`
	AssetType string `json:"assetType,omitempty"`
}

func (hcAtomVideoMaterialAdapter) Provider() string {
	return model.VideoAssetProviderHCAtom
}

// HC Atom 创建素材后可能先返回 Processing，提交任务前需真实查询一次状态。
func (hcAtomVideoMaterialAdapter) refreshPendingAssetOnTaskSubmit() {}

func (hcAtomVideoMaterialAdapter) publicAssetURL(asset *model.VideoAsset) string {
	if asset == nil || strings.TrimSpace(asset.RawResponse) == "" {
		return ""
	}
	var envelope hcAtomMaterialEnvelope
	if common.UnmarshalJsonStr(asset.RawResponse, &envelope) != nil {
		return ""
	}
	var upstreamAsset hcAtomMaterialAsset
	if common.Unmarshal(envelope.Data, &upstreamAsset) != nil {
		return ""
	}
	return strings.TrimSpace(upstreamAsset.URL)
}

func (hcAtomVideoMaterialAdapter) ValidateChannel(channel *model.Channel) error {
	if channel == nil || channel.Type != constant.ChannelTypeHCAtom || channel.ChannelInfo.IsMultiKey {
		return fmt.Errorf("invalid stateful material channel")
	}
	if _, err := hcatompkg.NormalizeAPIKey(channel.Key); err != nil {
		return err
	}
	_, err := hcatompkg.NormalizeHTTPSOrigin(channel.GetBaseURL())
	return err
}

func (a hcAtomVideoMaterialAdapter) MaterialLibraryIdentity(channel *model.Channel) (string, error) {
	if err := a.ValidateChannel(channel); err != nil {
		return "", err
	}
	apiKey, err := hcatompkg.NormalizeAPIKey(channel.Key)
	if err != nil {
		return "", err
	}
	baseURL, err := hcatompkg.NormalizeHTTPSOrigin(channel.GetBaseURL())
	if err != nil {
		return "", err
	}
	return materialLibraryIdentity(a.Provider(), baseURL, apiKey)
}

func (a hcAtomVideoMaterialAdapter) CreateGroup(ctx context.Context, channel *model.Channel, input videoMaterialGroupInput) (string, *videoMaterialAdapterError) {
	body, err := common.Marshal(hcAtomCreateGroupRequest{Name: input.Name, Description: input.Description})
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, http.MethodPost, "/v3/asset-groups", "", body, true)
	if requestErr != nil {
		return "", requestErr
	}
	var group hcAtomMaterialGroup
	if err := common.Unmarshal(response.Data, &group); err != nil || strings.TrimSpace(group.GroupID) == "" {
		if err == nil {
			err = fmt.Errorf("upstream response is missing group id")
		}
		return "", &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	return strings.TrimSpace(group.GroupID), nil
}

func (a hcAtomVideoMaterialAdapter) DeleteGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string) *videoMaterialAdapterError {
	upstreamGroupID = strings.TrimSpace(upstreamGroupID)
	if upstreamGroupID == "" {
		return nil
	}
	_, requestErr := a.do(
		ctx,
		channel,
		http.MethodDelete,
		"/v3/asset-groups/"+url.PathEscape(upstreamGroupID),
		"",
		nil,
		true,
	)
	if requestErr != nil && requestErr.NotFound {
		return nil
	}
	return requestErr
}

func (a hcAtomVideoMaterialAdapter) CreateAsset(ctx context.Context, channel *model.Channel, input videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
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
	body, err := common.Marshal(hcAtomCreateAssetRequest{
		URL: input.URL, Name: input.Name, AssetType: input.AssetType,
	})
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, http.MethodPost, "/v3/assets", upstreamGroupID, body, true)
	if requestErr != nil {
		if fallbackGroupCreated && !requestErr.OutcomeUnknown {
			if cleanupErr := a.DeleteGroup(ctx, channel, upstreamGroupID); cleanupErr != nil {
				logger.LogWarn(ctx, fmt.Sprintf(
					"failed to clean up HC Atom fallback material group channel_id=%d error=%q",
					channel.Id, cleanupErr.Error(),
				))
			}
		}
		return nil, requestErr
	}
	return hcAtomAssetBinding(response, upstreamGroupID, "")
}

func (a hcAtomVideoMaterialAdapter) RefreshAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil, nil
	}
	upstreamGroupID := strings.TrimSpace(asset.UpstreamRecordID)
	if upstreamGroupID == "" && asset.GroupID > 0 {
		group, found, err := model.GetVideoAssetGroupByTokenAndID(asset.TokenID, asset.GroupID)
		if err != nil {
			return nil, &videoMaterialAdapterError{Cause: err}
		}
		if found && group != nil {
			upstreamGroupID = strings.TrimSpace(group.UpstreamGroupID)
		}
	}
	if upstreamGroupID == "" {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("upstream material group binding is missing")}
	}
	body, err := common.Marshal(struct {
		AssetID string `json:"assetId"`
	}{AssetID: strings.TrimSpace(asset.UpstreamAssetID)})
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, http.MethodPost, "/v3/assets/detail", upstreamGroupID, body, true)
	if requestErr != nil {
		return nil, requestErr
	}
	return hcAtomAssetBinding(response, upstreamGroupID, asset.UpstreamAssetID)
}

func (a hcAtomVideoMaterialAdapter) UpdateAsset(ctx context.Context, channel *model.Channel, upstreamAssetID, name string) *videoMaterialAdapterError {
	upstreamAssetID = strings.TrimSpace(upstreamAssetID)
	if upstreamAssetID == "" {
		return nil
	}
	body, err := common.Marshal(struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}{ID: upstreamAssetID, Name: name})
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.do(ctx, channel, http.MethodPost, "/virtual/assets/update", "", body, false)
	return requestErr
}

func (a hcAtomVideoMaterialAdapter) DeleteAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil
	}
	upstreamGroupID := strings.TrimSpace(asset.UpstreamRecordID)
	if upstreamGroupID == "" && asset.GroupID > 0 {
		group, found, err := model.GetVideoAssetGroupByTokenAndID(asset.TokenID, asset.GroupID)
		if err != nil {
			return &videoMaterialAdapterError{Cause: err}
		}
		if found && group != nil {
			upstreamGroupID = strings.TrimSpace(group.UpstreamGroupID)
		}
	}
	if upstreamGroupID == "" {
		return &videoMaterialAdapterError{Cause: fmt.Errorf("upstream material group binding is missing")}
	}
	body, err := common.Marshal(struct {
		AssetID string `json:"assetId"`
	}{AssetID: strings.TrimSpace(asset.UpstreamAssetID)})
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.do(ctx, channel, http.MethodPost, "/virtual/assets/delete", upstreamGroupID, body, true)
	if requestErr != nil && !requestErr.NotFound {
		return requestErr
	}
	if asset.GroupID > 0 {
		return nil
	}
	return a.DeleteGroup(ctx, channel, upstreamGroupID)
}

func (a hcAtomVideoMaterialAdapter) do(
	ctx context.Context,
	channel *model.Channel,
	method string,
	path string,
	upstreamGroupID string,
	body []byte,
	requireEnvelope bool,
) (*hcAtomMaterialResponse, *videoMaterialAdapterError) {
	if err := a.ValidateChannel(channel); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	baseURL, err := hcatompkg.NormalizeHTTPSOrigin(channel.GetBaseURL())
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	apiKey, err := hcatompkg.NormalizeAPIKey(channel.Key)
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
	target := baseURL + path
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if strings.TrimSpace(upstreamGroupID) != "" {
		req.Header.Set("group_id", strings.TrimSpace(upstreamGroupID))
	}
	upstreamCall := beginUnifiedVideoMaterialUpstreamCall(ctx, channel, a.Provider(), method, target, body)
	response, err := executeVideoMaterialRequest(client, req)
	if err != nil {
		upstreamCall.finish(ctx, 0, nil, err)
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	upstreamCall.finish(ctx, response.StatusCode, response.Body, nil)

	var envelope hcAtomMaterialEnvelope
	decodeErr := common.Unmarshal(response.Body, &envelope)
	codeResult := gjson.GetBytes(response.Body, "code")
	upstreamCode := strings.TrimSpace(codeResult.String())
	upstreamMessage := strings.TrimSpace(envelope.Message)
	if upstreamMessage == "" {
		upstreamMessage = strings.TrimSpace(gjson.GetBytes(response.Body, "message").String())
	}
	httpFailed := response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices
	businessFailed := codeResult.Exists() && upstreamCode != "200"
	malformedEnvelope := requireEnvelope && (!codeResult.Exists() || decodeErr != nil)
	if httpFailed || businessFailed || malformedEnvelope || (!requireEnvelope && decodeErr != nil) {
		statusCode := response.StatusCode
		if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
			statusCode = http.StatusBadRequest
		}
		if upstreamCode == "" && httpFailed {
			upstreamCode = "HTTP_" + strconv.Itoa(response.StatusCode)
		}
		if upstreamMessage == "" {
			upstreamMessage = http.StatusText(statusCode)
		}
		outcomeUnknown := response.StatusCode >= http.StatusInternalServerError ||
			(response.StatusCode >= http.StatusMultipleChoices && response.StatusCode < http.StatusBadRequest) ||
			(!httpFailed && !businessFailed)
		return nil, &videoMaterialAdapterError{
			Cause:           fmt.Errorf("upstream material request failed: %s", upstreamMessage),
			StatusCode:      statusCode,
			ResponseBody:    append([]byte(nil), response.Body...),
			UpstreamCode:    upstreamCode,
			UpstreamMessage: upstreamMessage,
			OutcomeUnknown:  outcomeUnknown,
			NotFound:        response.StatusCode == http.StatusNotFound || upstreamCode == strconv.Itoa(http.StatusNotFound),
		}
	}
	return &hcAtomMaterialResponse{RawBody: append([]byte(nil), response.Body...), Data: envelope.Data}, nil
}

func hcAtomAssetBinding(response *hcAtomMaterialResponse, upstreamGroupID, fallbackAssetID string) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	if response == nil {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("upstream material response is missing"), OutcomeUnknown: true}
	}
	var upstreamAsset hcAtomMaterialAsset
	if err := common.Unmarshal(response.Data, &upstreamAsset); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	assetID := strings.TrimSpace(upstreamAsset.ID)
	if assetID == "" {
		assetID = strings.TrimSpace(fallbackAssetID)
	}
	if assetID == "" {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("upstream response is missing asset id"), OutcomeUnknown: true}
	}
	if groupID := strings.TrimSpace(upstreamAsset.GroupID); groupID != "" {
		upstreamGroupID = groupID
	}
	status := normalizeHCAtomAssetStatus(upstreamAsset.Status)
	errorCode := strings.TrimSpace(upstreamAsset.Code)
	errorMessage := strings.TrimSpace(upstreamAsset.Message)
	if upstreamAsset.Error != nil {
		if value := strings.TrimSpace(upstreamAsset.Error.Code); value != "" {
			errorCode = value
		}
		if value := strings.TrimSpace(upstreamAsset.Error.Message); value != "" {
			errorMessage = value
		}
	}
	binding := &videoMaterialAssetBinding{
		UpstreamGroupID:  strings.TrimSpace(upstreamGroupID),
		UpstreamRecordID: strings.TrimSpace(upstreamGroupID),
		UpstreamAssetID:  assetID,
		UpstreamAssetURL: model.VideoAssetURLPrefix + assetID,
		Status:           status,
		RawResponse:      string(response.RawBody),
		ErrorCode:        errorCode,
		Error:            errorMessage,
	}
	if status == "pending" {
		binding.NextPollAt = common.GetTimestamp() + int64(hcAtomAssetPollDelay/time.Second)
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

func normalizeHCAtomAssetStatus(status string) string {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "ACTIVE", "SUCCESS", "SUCCEEDED", "COMPLETED":
		return model.VideoAssetStatusCompleted
	case "FAILED", "FAILURE", "ERROR":
		return "failed"
	default:
		return "pending"
	}
}
