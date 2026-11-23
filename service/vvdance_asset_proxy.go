package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	vvdancepkg "github.com/QuantumNous/new-api/pkg/vvdance"
	"github.com/gin-gonic/gin"
)

const (
	vvdanceMaterialService       = "ark"
	vvdanceMaterialVersion       = "2024-01-01"
	vvdanceMaterialDefaultRegion = "cn-beijing"
	vvdanceMaterialProjectName   = model.VideoAssetDefaultProjectName
	vvdanceAssetInitialPollDelay = 15 * time.Second
)

var vvdanceMaterialRegionPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

type vvdanceVideoMaterialAdapter struct{}

type vvdanceMaterialClient struct {
	baseURL     string
	credentials vvdancepkg.Credentials
	region      string
	httpClient  *http.Client
	now         func() time.Time
	channel     *model.Channel
}

type vvdanceMaterialResponse struct {
	RawBody []byte
	Result  json.RawMessage
}

type vvdanceMaterialEnvelope struct {
	ResponseMetadata struct {
		RequestID string `json:"RequestId"`
		Error     *struct {
			Code    string `json:"Code"`
			Message string `json:"Message"`
		} `json:"Error,omitempty"`
	} `json:"ResponseMetadata"`
	Result json.RawMessage `json:"Result"`
}

type vvdanceMaterialIDResult struct {
	ID string `json:"Id"`
}

type vvdanceMaterialAsset struct {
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

type vvdanceMaterialAssetListResult struct {
	Items      []vvdanceMaterialAsset `json:"Items"`
	TotalCount int                    `json:"TotalCount"`
}

type vvdanceCreateGroupRequest struct {
	ProjectName string `json:"ProjectName"`
	Name        string `json:"Name"`
	Description string `json:"Description,omitempty"`
	GroupType   string `json:"GroupType"`
}

type vvdanceUpdateGroupRequest struct {
	ProjectName string `json:"ProjectName"`
	ID          string `json:"Id"`
	Name        string `json:"Name"`
	Description string `json:"Description,omitempty"`
}

type vvdanceCreateAssetRequest struct {
	ProjectName string `json:"ProjectName"`
	GroupID     string `json:"GroupId"`
	URL         string `json:"URL"`
	Name        string `json:"Name,omitempty"`
	AssetType   string `json:"AssetType"`
}

type vvdanceCreateVisualValidationRequest struct {
	CallbackURL string `json:"CallbackURL"`
	ProjectName string `json:"ProjectName,omitempty"`
}

type vvdanceCreateVisualValidationResult struct {
	BytedToken  string `json:"BytedToken"`
	H5Link      string `json:"H5Link"`
	CallbackURL string `json:"CallbackURL"`
	ExpireTime  string `json:"ExpireTime,omitempty"`
}

type vvdanceGetVisualValidationRequest struct {
	BytedToken  string `json:"BytedToken"`
	ProjectName string `json:"ProjectName,omitempty"`
}

type vvdanceGetVisualValidationResult struct {
	Status     string `json:"Status"`
	ResultCode string `json:"ResultCode"`
	GroupID    string `json:"GroupId"`
	BytedToken string `json:"BytedToken"`
}

type vvdanceListAssetsRequest struct {
	ProjectName string `json:"ProjectName"`
	Filter      struct {
		Statuses  []string `json:"Statuses"`
		GroupType string   `json:"GroupType"`
	} `json:"Filter"`
	PageNumber int    `json:"PageNumber"`
	PageSize   int    `json:"PageSize"`
	SortBy     string `json:"SortBy"`
	SortOrder  string `json:"SortOrder"`
}

func (vvdanceVideoMaterialAdapter) Provider() string {
	return model.VideoAssetProviderVVDance
}

func (vvdanceVideoMaterialAdapter) ValidateChannel(channel *model.Channel) error {
	if channel == nil || channel.Type != constant.ChannelTypeVVDance || channel.ChannelInfo.IsMultiKey {
		return fmt.Errorf("invalid stateful material channel")
	}
	_, err := newVVDanceMaterialClient(channel)
	return err
}

func (a vvdanceVideoMaterialAdapter) MaterialLibraryIdentity(channel *model.Channel) (string, error) {
	client, err := newVVDanceMaterialClient(channel)
	if err != nil {
		return "", err
	}
	return materialLibraryIdentity(
		a.Provider(), client.baseURL, client.region, vvdanceMaterialProjectName,
		client.credentials.APIKey, client.credentials.APISecret,
	)
}

func (vvdanceVideoMaterialAdapter) MaterialRegion(channel *model.Channel) string {
	if channel != nil {
		if region := strings.TrimSpace(channel.GetSetting().AssetRegion); region != "" {
			return region
		}
	}
	return vvdanceMaterialDefaultRegion
}

func (a vvdanceVideoMaterialAdapter) ValidateVisualValidation(channel *model.Channel, projectName string) error {
	if err := a.ValidateChannel(channel); err != nil {
		return err
	}
	if strings.TrimSpace(projectName) != vvdanceMaterialProjectName {
		return fmt.Errorf("ProjectName does not match the configured material project")
	}
	return nil
}

func (a vvdanceVideoMaterialAdapter) CreateVisualValidationSession(ctx context.Context, channel *model.Channel, input videoMaterialVisualValidationInput) (*videoMaterialVisualValidationSession, *videoMaterialAdapterError) {
	if err := a.ValidateVisualValidation(channel, input.ProjectName); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusBadRequest}
	}
	body, err := common.Marshal(vvdanceCreateVisualValidationRequest{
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
	var result vvdanceCreateVisualValidationResult
	if err := common.Unmarshal(response.Result, &result); err != nil {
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

func (a vvdanceVideoMaterialAdapter) GetVisualValidationResult(ctx context.Context, channel *model.Channel, bytedToken, projectName string) (string, *videoMaterialAdapterError) {
	if err := a.ValidateVisualValidation(channel, projectName); err != nil {
		return "", &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusBadRequest}
	}
	body, err := common.Marshal(vvdanceGetVisualValidationRequest{
		BytedToken: strings.TrimSpace(bytedToken), ProjectName: projectName,
	})
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, "GetVisualValidateResult", body)
	if requestErr != nil {
		return "", requestErr
	}
	var result vvdanceGetVisualValidationResult
	if err := common.Unmarshal(response.Result, &result); err != nil {
		return "", &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	return strings.TrimSpace(result.GroupID), nil
}

func (vvdanceVideoMaterialAdapter) do(ctx context.Context, channel *model.Channel, action string, body []byte) (*vvdanceMaterialResponse, *videoMaterialAdapterError) {
	client, err := newVVDanceMaterialClient(channel)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	return client.do(ctx, action, body)
}

func (vvdanceVideoMaterialAdapter) publicAssetURL(asset *model.VideoAsset) string {
	if asset == nil || strings.TrimSpace(asset.RawResponse) == "" {
		return ""
	}
	var envelope vvdanceMaterialEnvelope
	if common.UnmarshalJsonStr(asset.RawResponse, &envelope) != nil {
		return ""
	}
	var upstreamAsset vvdanceMaterialAsset
	if common.Unmarshal(envelope.Result, &upstreamAsset) != nil {
		return ""
	}
	return strings.TrimSpace(upstreamAsset.URL)
}

func (a vvdanceVideoMaterialAdapter) CreateGroup(ctx context.Context, channel *model.Channel, input videoMaterialGroupInput) (string, *videoMaterialAdapterError) {
	groupType := strings.TrimSpace(input.GroupType)
	if groupType == "" {
		groupType = model.VideoAssetGroupTypeAIGC
	}
	body, err := common.Marshal(vvdanceCreateGroupRequest{
		ProjectName: vvdanceMaterialProjectName,
		Name:        input.Name,
		Description: input.Description,
		GroupType:   groupType,
	})
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, "CreateAssetGroup", body)
	if requestErr != nil {
		return "", requestErr
	}
	var result vvdanceMaterialIDResult
	if err := common.Unmarshal(response.Result, &result); err != nil || strings.TrimSpace(result.ID) == "" {
		if err == nil {
			err = fmt.Errorf("upstream response is missing group id")
		}
		return "", &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	return strings.TrimSpace(result.ID), nil
}

func (a vvdanceVideoMaterialAdapter) UpdateGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string, input videoMaterialGroupInput) *videoMaterialAdapterError {
	if strings.TrimSpace(upstreamGroupID) == "" {
		return nil
	}
	body, err := common.Marshal(vvdanceUpdateGroupRequest{
		ProjectName: vvdanceMaterialProjectName,
		ID:          strings.TrimSpace(upstreamGroupID),
		Name:        input.Name,
		Description: input.Description,
	})
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.do(ctx, channel, "UpdateAssetGroup", body)
	return requestErr
}

func (a vvdanceVideoMaterialAdapter) DeleteGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string) *videoMaterialAdapterError {
	if strings.TrimSpace(upstreamGroupID) == "" {
		return nil
	}
	body, err := vvdanceMaterialIDBody(upstreamGroupID)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.do(ctx, channel, "DeleteAssetGroup", body)
	if requestErr != nil && requestErr.NotFound {
		return nil
	}
	return requestErr
}

func (a vvdanceVideoMaterialAdapter) CreateAsset(ctx context.Context, channel *model.Channel, input videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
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
	body, err := common.Marshal(vvdanceCreateAssetRequest{
		ProjectName: vvdanceMaterialProjectName,
		GroupID:     upstreamGroupID,
		URL:         input.URL,
		Name:        input.Name,
		AssetType:   input.AssetType,
	})
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, "CreateAsset", body)
	if requestErr != nil {
		if fallbackGroupCreated && !requestErr.OutcomeUnknown {
			if cleanupErr := a.DeleteGroup(ctx, channel, upstreamGroupID); cleanupErr != nil {
				logger.LogWarn(ctx, fmt.Sprintf(
					"failed to clean up VVDance fallback material group channel_id=%d error=%q",
					channel.Id, cleanupErr.Error(),
				))
			}
		}
		return nil, requestErr
	}
	var result vvdanceMaterialIDResult
	if err := common.Unmarshal(response.Result, &result); err != nil || strings.TrimSpace(result.ID) == "" {
		if err == nil {
			err = fmt.Errorf("upstream response is missing asset id")
		}
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	assetID := strings.TrimSpace(result.ID)
	binding := &videoMaterialAssetBinding{
		UpstreamGroupID:  upstreamGroupID,
		UpstreamRecordID: assetID,
		UpstreamAssetID:  assetID,
		UpstreamAssetURL: model.VideoAssetURLPrefix + assetID,
		Status:           "pending",
		RawResponse:      string(response.RawBody),
		NextPollAt:       common.GetTimestamp() + int64(vvdanceAssetInitialPollDelay/time.Second),
	}
	if fallbackGroupCreated {
		// 未归组素材需要保留内部兜底组，删除素材后才能同步回收该组。
		binding.UpstreamRecordID = upstreamGroupID
	}
	return binding, nil
}

func (a vvdanceVideoMaterialAdapter) RefreshAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil, nil
	}
	client, err := newVVDanceMaterialClient(channel)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	return refreshVVDanceMaterialAsset(ctx, client, asset)
}

func (a vvdanceVideoMaterialAdapter) VerifyPublicAsset(ctx context.Context, channel *model.Channel, upstreamAssetID string) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	return a.RefreshAsset(ctx, channel, &model.VideoAsset{UpstreamAssetID: upstreamAssetID})
}

func (a vvdanceVideoMaterialAdapter) UpdateAsset(ctx context.Context, channel *model.Channel, upstreamAssetID, name string) *videoMaterialAdapterError {
	if strings.TrimSpace(upstreamAssetID) == "" {
		return nil
	}
	body, err := common.Marshal(struct {
		ProjectName string `json:"ProjectName"`
		ID          string `json:"Id"`
		Name        string `json:"Name"`
	}{ProjectName: vvdanceMaterialProjectName, ID: strings.TrimSpace(upstreamAssetID), Name: name})
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.do(ctx, channel, "UpdateAsset", body)
	return requestErr
}

func (a vvdanceVideoMaterialAdapter) DeleteAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError {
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
	if requestErr := a.deleteAssetResource(ctx, channel, asset); requestErr != nil {
		return requestErr
	}
	fallbackGroupID := strings.TrimSpace(asset.UpstreamRecordID)
	if fallbackGroupID == "" || fallbackGroupID == strings.TrimSpace(asset.UpstreamAssetID) {
		return nil
	}
	return a.DeleteGroup(ctx, channel, fallbackGroupID)
}

func (a vvdanceVideoMaterialAdapter) deleteAssetResource(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError {
	if asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil
	}
	body, err := vvdanceMaterialIDBody(asset.UpstreamAssetID)
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.do(ctx, channel, "DeleteAsset", body)
	if requestErr != nil && !requestErr.NotFound {
		return requestErr
	}
	return nil
}

func (a vvdanceVideoMaterialAdapter) deleteAssetForCapacity(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError {
	return a.deleteAssetResource(ctx, channel, asset)
}

func (vvdanceVideoMaterialAdapter) reclaimAssetCapacity(ctx context.Context, channel *model.Channel) bool {
	return reclaimVideoMaterialLibraryCapacity(ctx, channel, vvdanceVideoMaterialAdapter{})
}

func newVVDanceMaterialClient(channel *model.Channel) (*vvdanceMaterialClient, error) {
	if channel == nil || channel.Type != constant.ChannelTypeVVDance {
		return nil, fmt.Errorf("invalid asset channel")
	}
	credentials, err := vvdancepkg.ParseCredentials(channel.Key)
	if err != nil {
		return nil, err
	}
	baseURL := strings.TrimRight(strings.TrimSpace(channel.GetBaseURL()), "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.EscapedPath() != "" && parsed.EscapedPath() != "/") {
		return nil, fmt.Errorf("asset channel base URL must be an HTTP(S) origin")
	}
	region := strings.TrimSpace(channel.GetSetting().AssetRegion)
	if region == "" {
		region = vvdanceMaterialDefaultRegion
	}
	if !vvdanceMaterialRegionPattern.MatchString(region) {
		return nil, fmt.Errorf("asset region must contain 1 to 63 lowercase letters, numbers, or hyphens")
	}
	httpClient, err := GetHttpClientWithProxy(channel.GetSetting().Proxy)
	if err != nil {
		return nil, err
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &vvdanceMaterialClient{
		baseURL: baseURL, credentials: credentials, region: region, httpClient: videoMaterialScopedHTTPClient(httpClient, true), now: time.Now, channel: channel,
	}, nil
}

func (c *vvdanceMaterialClient) do(ctx context.Context, action string, body []byte) (*vvdanceMaterialResponse, *videoMaterialAdapterError) {
	target, err := url.Parse(c.baseURL + "/?Action=" + url.QueryEscape(action) + "&Version=" + url.QueryEscape(vvdanceMaterialVersion))
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	signedHeaders, err := vvdancepkg.SignMaterialRequest(
		http.MethodPost, target, body, c.credentials, c.region, vvdanceMaterialService, c.now(),
	)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	req.Header.Set("Accept", "application/json")
	vvdancepkg.ApplyMaterialHeaders(req, signedHeaders)
	loggedBody := VideoVisualValidationLogPayload(action, "material_upstream_request", body)
	upstreamCall := beginUnifiedVideoMaterialUpstreamCall(ctx, c.channel, model.VideoAssetProviderVVDance, http.MethodPost, target.String(), loggedBody)
	response, err := executeVideoMaterialRequest(c.httpClient, req)
	if err != nil {
		upstreamCall.finish(ctx, 0, nil, err)
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	upstreamCall.finish(ctx, response.StatusCode, VideoVisualValidationLogPayload(action, "material_upstream_response", response.Body), nil)

	var envelope vvdanceMaterialEnvelope
	if err := common.Unmarshal(response.Body, &envelope); err != nil {
		return nil, &videoMaterialAdapterError{
			Cause:          fmt.Errorf("decode upstream material response: %w", err),
			StatusCode:     response.StatusCode,
			ResponseBody:   append([]byte(nil), response.Body...),
			OutcomeUnknown: response.StatusCode < http.StatusBadRequest || response.StatusCode >= http.StatusInternalServerError,
		}
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices || envelope.ResponseMetadata.Error != nil {
		statusCode := response.StatusCode
		if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
			statusCode = http.StatusBadGateway
		}
		code, message := vvdanceMaterialError(envelope, response.Body)
		notFound := vvdanceMaterialNotFound(action, response.StatusCode, code)
		outcomeUnknown := response.StatusCode >= http.StatusInternalServerError || (response.StatusCode >= http.StatusMultipleChoices && response.StatusCode < http.StatusBadRequest)
		if notFound && strings.EqualFold(strings.TrimSpace(action), "GetAsset") && strings.EqualFold(strings.TrimSpace(code), "NotFound.asset_id") {
			// Ark 的 GetAsset 对已删除素材可能返回 HTTP 502，但业务码已明确说明素材不存在；
			// 这里必须按确定性缺失处理，才能让统一层淘汰旧绑定并触发重传。
			statusCode = http.StatusNotFound
			outcomeUnknown = false
		}
		return nil, &videoMaterialAdapterError{
			Cause:           fmt.Errorf("upstream material request failed: %s", vvdanceFirstNonEmpty(message, code, http.StatusText(statusCode))),
			StatusCode:      statusCode,
			ResponseBody:    append([]byte(nil), response.Body...),
			UpstreamCode:    code,
			UpstreamMessage: message,
			OutcomeUnknown:  outcomeUnknown,
			NotFound:        notFound,
			SourceURLDownloadFailed: action == "CreateAsset" &&
				isVideoMaterialSourceURLDownloadFailed(code),
			CapacityExhausted: action == "CreateAsset" && vvdanceMaterialCapacityExhausted(response.StatusCode, code, message),
		}
	}
	return &vvdanceMaterialResponse{RawBody: append([]byte(nil), response.Body...), Result: envelope.Result}, nil
}

func deleteOldestVVDanceMaterialAsset(ctx context.Context, client *vvdanceMaterialClient) (string, error) {
	request := vvdanceListAssetsRequest{
		ProjectName: vvdanceMaterialProjectName,
		PageNumber:  1,
		PageSize:    1,
		SortBy:      "CreateTime",
		SortOrder:   "Asc",
	}
	request.Filter.Statuses = []string{"Active"}
	request.Filter.GroupType = model.VideoAssetGroupTypeAIGC
	body, err := common.Marshal(request)
	if err != nil {
		return "", err
	}
	response, requestErr := client.do(ctx, "ListAssets", body)
	if requestErr != nil {
		return "", requestErr
	}
	var result vvdanceMaterialAssetListResult
	if err := common.Unmarshal(response.Result, &result); err != nil {
		return "", fmt.Errorf("decode upstream material list: %w", err)
	}
	if len(result.Items) == 0 || strings.TrimSpace(result.Items[0].ID) == "" {
		return "", fmt.Errorf("upstream material list has no deletable asset")
	}
	assetID := strings.TrimSpace(result.Items[0].ID)
	deleteBody, err := vvdanceMaterialIDBody(assetID)
	if err != nil {
		return "", err
	}
	if _, deleteErr := client.do(ctx, "DeleteAsset", deleteBody); deleteErr != nil && !deleteErr.NotFound {
		return "", deleteErr
	}
	return assetID, nil
}

func refreshVVDanceMaterialAsset(ctx context.Context, client *vvdanceMaterialClient, asset *model.VideoAsset) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	if client == nil || asset == nil || strings.TrimSpace(asset.UpstreamAssetID) == "" {
		return nil, nil
	}
	body, err := vvdanceMaterialIDBody(asset.UpstreamAssetID)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := client.do(ctx, "GetAsset", body)
	if requestErr != nil {
		return nil, requestErr
	}
	var upstreamAsset vvdanceMaterialAsset
	if err := common.Unmarshal(response.Result, &upstreamAsset); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	assetID := strings.TrimSpace(upstreamAsset.ID)
	if assetID == "" {
		assetID = strings.TrimSpace(asset.UpstreamAssetID)
	}
	status := normalizeVVDanceMaterialStatus(upstreamAsset.Status)
	binding := &videoMaterialAssetBinding{
		UpstreamGroupID:  strings.TrimSpace(upstreamAsset.GroupID),
		UpstreamRecordID: asset.UpstreamRecordID,
		UpstreamAssetID:  assetID,
		UpstreamAssetURL: model.VideoAssetURLPrefix + assetID,
		Status:           status,
		RawResponse:      string(response.RawBody),
		ErrorCode:        strings.TrimSpace(upstreamAsset.Error.Code),
		Error:            strings.TrimSpace(upstreamAsset.Error.Message),
	}
	if status == "pending" {
		binding.NextPollAt = common.GetTimestamp() + int64(vvdanceAssetInitialPollDelay/time.Second)
	}
	return binding, nil
}

// CheckVVDanceAssetChannel 使用 Ark 只读列表验证素材 AK/SK，不再依赖旧容量接口。
func CheckVVDanceAssetChannel(ctx context.Context, channel *model.Channel) error {
	client, err := newVVDanceMaterialClient(channel)
	if err != nil {
		return err
	}
	body, err := common.Marshal(struct {
		ProjectName string `json:"ProjectName"`
		PageNumber  int    `json:"PageNumber"`
		PageSize    int    `json:"PageSize"`
	}{ProjectName: vvdanceMaterialProjectName, PageNumber: 1, PageSize: 1})
	if err != nil {
		return err
	}
	_, requestErr := client.do(ctx, "ListAssetGroups", body)
	if requestErr != nil {
		return requestErr
	}
	return nil
}

func vvdanceMaterialIDBody(id string) ([]byte, error) {
	return common.Marshal(struct {
		ProjectName string `json:"ProjectName"`
		ID          string `json:"Id"`
	}{ProjectName: vvdanceMaterialProjectName, ID: strings.TrimSpace(id)})
}

func normalizeVVDanceMaterialStatus(status string) string {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "ACTIVE", "SUCCESS", "SUCCEEDED", "COMPLETED":
		return model.VideoAssetStatusCompleted
	case "FAILED", "FAILURE", "ERROR":
		return "failed"
	default:
		return "pending"
	}
}

func vvdanceMaterialError(envelope vvdanceMaterialEnvelope, body []byte) (string, string) {
	if envelope.ResponseMetadata.Error != nil {
		return strings.TrimSpace(envelope.ResponseMetadata.Error.Code), strings.TrimSpace(envelope.ResponseMetadata.Error.Message)
	}
	return "", strings.TrimSpace(videoMaterialResponseError(body))
}

func vvdanceMaterialNotFound(action string, statusCode int, code string) bool {
	if statusCode == http.StatusNotFound {
		return true
	}
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "LOCAL_ASSET_NOT_FOUND" || code == "LOCAL_ASSET_GROUP_NOT_FOUND" {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(action), "GetAsset") && code == "NOTFOUND.ASSET_ID"
}

func vvdanceMaterialCapacityExhausted(statusCode int, code, message string) bool {
	if statusCode != http.StatusConflict {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(code), "LOCAL_ASSET_LIMIT_REACHED") {
		return true
	}
	message = strings.ToUpper(strings.TrimSpace(message))
	return message == "LOCAL_ASSET_LIMIT_REACHED" || strings.HasPrefix(message, "LOCAL_ASSET_LIMIT_REACHED:")
}

func vvdanceFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return "upstream request failed"
}

func vvdanceAssetCandidateGroups(c *gin.Context) []string {
	usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if usingGroup == "" {
		usingGroup = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	}
	if usingGroup != "auto" {
		if usingGroup == "" {
			return nil
		}
		return []string{usingGroup}
	}
	return GetRequestAutoGroups(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup))
}
