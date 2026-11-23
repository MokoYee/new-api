package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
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
	// 查询失败最多补试三次；退避也计入同一轮查询的超时预算。
	bytePlusMaterialQueryRetries    = 3
	bytePlusMaterialQueryRetryDelay = 100 * time.Millisecond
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

type bytePlusCreateVisualValidationRequest struct {
	CallbackURL string `json:"CallbackURL"`
	ProjectName string `json:"ProjectName"`
}

type bytePlusCreateVisualValidationResult struct {
	BytedToken  string `json:"BytedToken"`
	H5Link      string `json:"H5Link"`
	CallbackURL string `json:"CallbackURL"`
}

type bytePlusGetVisualValidationRequest struct {
	BytedToken  string `json:"BytedToken"`
	ProjectName string `json:"ProjectName"`
}

type bytePlusGetVisualValidationResult struct {
	GroupID string `json:"GroupId"`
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

func (bytePlusDanceVideoMaterialAdapter) MaterialRegion(channel *model.Channel) string {
	return bytePlusMaterialRegion(channel)
}

func (a bytePlusDanceVideoMaterialAdapter) ValidateVisualValidation(channel *model.Channel, _ string) error {
	// 客户端项目只用于本站隔离，签名请求必须使用渠道配置的上游项目。
	return a.ValidateChannel(channel)
}

func (a bytePlusDanceVideoMaterialAdapter) CreateVisualValidationSession(ctx context.Context, channel *model.Channel, input videoMaterialVisualValidationInput) (*videoMaterialVisualValidationSession, *videoMaterialAdapterError) {
	if err := a.ValidateVisualValidation(channel, input.ProjectName); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusBadRequest}
	}
	projectName, err := bytePlusMaterialProjectName(channel)
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusBadRequest}
	}
	body, err := common.Marshal(bytePlusCreateVisualValidationRequest{
		CallbackURL: input.CallbackURL, ProjectName: projectName,
	})
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, "CreateVisualValidateSession", body)
	if requestErr != nil {
		return nil, requestErr
	}
	var result bytePlusCreateVisualValidationResult
	if err := common.Unmarshal(response.Result, &result); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	result.BytedToken = strings.TrimSpace(result.BytedToken)
	result.H5Link = strings.TrimSpace(result.H5Link)
	if result.BytedToken == "" || result.H5Link == "" {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("upstream response is missing visual validation session data"), OutcomeUnknown: true}
	}
	return &videoMaterialVisualValidationSession{
		BytedToken: result.BytedToken, H5Link: result.H5Link,
		CallbackURL: strings.TrimSpace(result.CallbackURL),
	}, nil
}

func (a bytePlusDanceVideoMaterialAdapter) GetVisualValidationResult(ctx context.Context, channel *model.Channel, bytedToken, projectName string) (string, *videoMaterialAdapterError) {
	if err := a.ValidateVisualValidation(channel, projectName); err != nil {
		return "", &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusBadRequest}
	}
	projectName, err := bytePlusMaterialProjectName(channel)
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusBadRequest}
	}
	body, err := common.Marshal(bytePlusGetVisualValidationRequest{
		BytedToken: strings.TrimSpace(bytedToken), ProjectName: projectName,
	})
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.do(ctx, channel, "GetVisualValidateResult", body)
	if requestErr != nil {
		return "", requestErr
	}
	var result bytePlusGetVisualValidationResult
	if err := common.Unmarshal(response.Result, &result); err != nil {
		return "", &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	return strings.TrimSpace(result.GroupID), nil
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
	response, requestErr := a.getAssetWithRetry(ctx, channel, body)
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

// getAssetWithRetry 只补偿只读查询的瞬时网络故障，不重放素材创建等写入。
// WARNING: 所有尝试共享父请求、查询配置与 HTTP 客户端中最早的截止时间。
func (a bytePlusDanceVideoMaterialAdapter) getAssetWithRetry(ctx context.Context, channel *model.Channel, body []byte) (*bytePlusMaterialResponse, *videoMaterialAdapterError) {
	if err := a.ValidateChannel(channel); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	client, err := GetHttpClientWithProxy(strings.TrimSpace(channel.GetSetting().Proxy))
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	if client == nil {
		client = http.DefaultClient
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := taskPollingRequestTimeout()
	if client.Timeout > 0 {
		timeout = min(timeout, client.Timeout)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true, QueryRetriesExhausted: true}
		}
		response, queryErr := a.do(ctx, channel, "GetAsset", body)
		if queryErr == nil || !bytePlusMaterialRetryableQueryError(queryErr) {
			return response, queryErr
		}
		if attempt == bytePlusMaterialQueryRetries {
			queryErr.QueryRetriesExhausted = true
			return nil, queryErr
		}
		if err := waitUnifiedVideoMaterialAssetRefresh(ctx, bytePlusMaterialQueryRetryDelay<<attempt); err != nil {
			return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true, QueryRetriesExhausted: true}
		}
	}
}

// bytePlusMaterialRetryableQueryError 保留真实 HTTP 业务响应，仅识别可恢复的传输错误。
func bytePlusMaterialRetryableQueryError(err *videoMaterialAdapterError) bool {
	if err == nil || err.StatusCode != 0 || !err.OutcomeUnknown || errors.Is(err.Cause, context.Canceled) {
		return false
	}
	if errors.Is(err.Cause, io.EOF) || errors.Is(err.Cause, io.ErrUnexpectedEOF) ||
		errors.Is(err.Cause, syscall.ECONNRESET) || errors.Is(err.Cause, syscall.ECONNABORTED) ||
		errors.Is(err.Cause, syscall.EPIPE) || errors.Is(err.Cause, syscall.ECONNREFUSED) {
		return true
	}
	var networkErr net.Error
	return errors.As(err.Cause, &networkErr) && networkErr.Timeout()
}

func (a bytePlusDanceVideoMaterialAdapter) VerifyPublicAsset(ctx context.Context, channel *model.Channel, upstreamAssetID string) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	return a.RefreshAsset(ctx, channel, &model.VideoAsset{UpstreamAssetID: upstreamAssetID})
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

func (a bytePlusDanceVideoMaterialAdapter) deleteAssetForCapacity(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError {
	return a.deleteAssetResource(ctx, channel, asset)
}

func (a bytePlusDanceVideoMaterialAdapter) reclaimAssetCapacity(ctx context.Context, channel *model.Channel) bool {
	return reclaimVideoMaterialLibraryCapacity(ctx, channel, a)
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
	logCtx := ctx
	if _, ok := ctx.Value(unifiedVideoMaterialLogContextKey{}).(*unifiedVideoMaterialLogState); ok && IsVideoVisualValidationAction(action) {
		logCtx = withUnifiedVideoMaterialUpstreamStage(ctx, action)
	}
	upstreamCall := beginUnifiedVideoMaterialUpstreamCall(logCtx, channel, a.Provider(), http.MethodPost, target.String(), VideoVisualValidationLogPayload(action, "material_upstream_request", body))
	if action == "CreateAsset" {
		// 仅为素材创建的 EOF/502 排障补充连接诊断，不改变其它 Action 的调用行为。
		req = upstreamCall.traceRequest(req)
	}
	response, err := executeVideoMaterialRequest(client, req)
	if err != nil {
		upstreamCall.finish(logCtx, 0, nil, err)
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	loggedResponseBody := response.Body
	if IsVideoVisualValidationAction(action) {
		loggedResponseBody = VideoVisualValidationLogPayload(action, "material_upstream_response", response.Body)
	}
	var envelope bytePlusMaterialEnvelope
	if err := common.Unmarshal(response.Body, &envelope); err != nil {
		upstreamCall.finish(logCtx, response.StatusCode, loggedResponseBody, nil)
		return nil, &videoMaterialAdapterError{
			Cause:           fmt.Errorf("decode upstream material response: %w", err),
			StatusCode:      response.StatusCode,
			ResponseBody:    append([]byte(nil), loggedResponseBody...),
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
		responseBody := response.Body
		cause := fmt.Errorf("upstream material request failed: %s", firstNonEmptyString(message, code, http.StatusText(statusCode)))
		if IsVideoVisualValidationAction(action) {
			// 真人认证错误沿用日志事件对应的报文，避免丢失 token 关联字段。
			responseBody = loggedResponseBody
			cause = fmt.Errorf("upstream visual validation request failed")
			code, message = "", ""
		}
		upstreamCall.finish(logCtx, response.StatusCode, loggedResponseBody, nil)
		return nil, &videoMaterialAdapterError{
			Cause:           cause,
			StatusCode:      statusCode,
			ResponseBody:    append([]byte(nil), responseBody...),
			UpstreamCode:    code,
			UpstreamMessage: message,
			OutcomeUnknown:  response.StatusCode >= http.StatusInternalServerError || (response.StatusCode >= http.StatusMultipleChoices && response.StatusCode < http.StatusBadRequest),
			NotFound:        bytePlusMaterialNotFound(response.StatusCode, code, message),
			SourceURLDownloadFailed: action == "CreateAsset" &&
				isVideoMaterialSourceURLDownloadFailed(code),
			CapacityExhausted: action == "CreateAsset" && bytePlusMaterialCapacityExhausted(
				response.StatusCode, code,
			),
		}
	}
	upstreamCall.finish(logCtx, response.StatusCode, loggedResponseBody, nil)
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
