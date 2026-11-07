package eclouddance

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	ecloudpkg "github.com/QuantumNous/new-api/pkg/eclouddance"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type TaskAdaptor struct {
	taskcommon.BaseBilling
	videoAPIKey   string
	baseURL       string
	proxy         string
	credentialErr error
}

type submitRequest struct {
	Model                 string        `json:"model"`
	Content               []contentItem `json:"content"`
	Duration              *int          `json:"duration,omitempty"`
	Resolution            *string       `json:"resolution,omitempty"`
	Ratio                 *string       `json:"ratio,omitempty"`
	Seed                  *int64        `json:"seed,omitempty"`
	OmniReferenceTaskType *string       `json:"omni_reference_task_type,omitempty"`
	OutputFormat          *string       `json:"output_format,omitempty"`
	ExecutionExpiresAfter *int          `json:"execution_expires_after,omitempty"`
	Priority              *int          `json:"priority,omitempty"`
	SafetyIdentifier      *string       `json:"safety_identifier,omitempty"`
	BitrateMode           *string       `json:"bitrate_mode,omitempty"`
	Tools                 []struct {
		Type string `json:"type"`
	} `json:"tools,omitempty"`
}

type mediaURL struct {
	URL string `json:"url"`
}

type draftTaskReference struct {
	ID string `json:"id"`
}

type contentItem struct {
	Type      string              `json:"type"`
	Text      string              `json:"text,omitempty"`
	ImageURL  *mediaURL           `json:"image_url,omitempty"`
	VideoURL  *mediaURL           `json:"video_url,omitempty"`
	AudioURL  *mediaURL           `json:"audio_url,omitempty"`
	DraftTask *draftTaskReference `json:"draft_task,omitempty"`
	Role      string              `json:"role,omitempty"`
}

type mappingRequest struct {
	Model string `json:"model"`
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	if info == nil || info.ChannelMeta == nil {
		a.credentialErr = fmt.Errorf("channel metadata is required")
		return
	}
	baseURL, err := ecloudpkg.NormalizeHTTPSBaseURL(info.ChannelBaseUrl)
	if err != nil {
		a.credentialErr = err
		return
	}
	a.baseURL = baseURL
	a.proxy = strings.TrimSpace(info.ChannelSetting.Proxy)
	credentials, err := ecloudpkg.ParseCredentials(info.ApiKey)
	if err != nil {
		// 轮询只持久化视频 API Key，不持久化素材 AK/SK。
		if strings.TrimSpace(info.ApiKey) != "" && !strings.Contains(info.ApiKey, "|") {
			a.videoAPIKey = strings.TrimSpace(info.ApiKey)
			return
		}
		a.credentialErr = err
		return
	}
	a.videoAPIKey = credentials.VideoAPIKey
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *taskdto.TaskError {
	if a.credentialErr != nil {
		return service.TaskErrorWrapperLocal(a.credentialErr, "invalid_channel_credentials", http.StatusInternalServerError)
	}
	var request submitRequest
	if err := common.UnmarshalBodyReusable(c, &request); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	if err := validateSubmitRequest(&request); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	if err := taskcommon.ValidateOmniReferenceTaskType(request.OmniReferenceTaskType); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_omni_reference_task_type", http.StatusBadRequest)
	}
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}
	info.TaskRelayInfo.PollingKey = a.videoAPIKey
	info.Action = constant.TaskActionGenerate
	return nil
}

func (a *TaskAdaptor) PrepareBillingRequest(c *gin.Context, _ *relaycommon.RelayInfo) error {
	var request submitRequest
	if err := common.UnmarshalBodyReusable(c, &request); err != nil {
		return err
	}
	return validateDurationForBilling(request.Duration)
}

func validateSubmitRequest(request *submitRequest) error {
	if request == nil {
		return fmt.Errorf("request is required")
	}
	if strings.TrimSpace(request.Model) == "" {
		return fmt.Errorf("model is required")
	}
	if len(request.Content) == 0 {
		return fmt.Errorf("content is required")
	}
	for index, item := range request.Content {
		switch strings.TrimSpace(item.Type) {
		case "text":
			if strings.TrimSpace(item.Text) == "" {
				return fmt.Errorf("content[%d].text is required", index)
			}
		case "image_url":
			if item.ImageURL == nil || strings.TrimSpace(item.ImageURL.URL) == "" {
				return fmt.Errorf("content[%d].image_url.url is required", index)
			}
		case "video_url":
			if item.VideoURL == nil || strings.TrimSpace(item.VideoURL.URL) == "" {
				return fmt.Errorf("content[%d].video_url.url is required", index)
			}
		case "audio_url":
			if item.AudioURL == nil || strings.TrimSpace(item.AudioURL.URL) == "" {
				return fmt.Errorf("content[%d].audio_url.url is required", index)
			}
		case "draft_task":
			if item.DraftTask == nil || strings.TrimSpace(item.DraftTask.ID) == "" {
				return fmt.Errorf("content[%d].draft_task.id is required", index)
			}
		default:
			return fmt.Errorf("content[%d].type is invalid", index)
		}
	}
	if err := validateDurationForBilling(request.Duration); err != nil {
		return err
	}
	return nil
}

func validateDurationForBilling(duration *int) error {
	if duration == nil || *duration == -1 {
		return nil
	}
	if *duration < 1 || *duration > relaycommon.MaxTaskDurationSeconds {
		return fmt.Errorf("duration must be -1 or between 1 and %d", relaycommon.MaxTaskDurationSeconds)
	}
	return nil
}

func (a *TaskAdaptor) BuildRequestURL(*relaycommon.RelayInfo) (string, error) {
	if _, err := ecloudpkg.NormalizeHTTPSBaseURL(a.baseURL); err != nil {
		return "", err
	}
	return a.baseURL + submitPath, nil
}

func (a *TaskAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.videoAPIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("service-version", "v1")
	return nil
}

func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, errors.Wrap(err, "get_request_body_failed")
	}
	body, err := storage.Bytes()
	if err != nil {
		return nil, errors.Wrap(err, "read_request_body_failed")
	}
	if info.IsModelMapped && strings.TrimSpace(info.UpstreamModelName) != "" {
		body, err = sjson.SetBytes(body, "model", info.UpstreamModelName)
		if err != nil {
			return nil, errors.Wrap(err, "map_model_failed")
		}
	}
	return bytes.NewReader(body), nil
}

func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	plaintext, err := io.ReadAll(io.LimitReader(requestBody, maxTaskRequestSize+1))
	if err != nil {
		return nil, err
	}
	if len(plaintext) > maxTaskRequestSize {
		return nil, fmt.Errorf("upstream task request exceeds %d bytes", maxTaskRequestSize)
	}
	modelName := strings.TrimSpace(gjson.GetBytes(plaintext, "model").String())
	if modelName == "" {
		return nil, fmt.Errorf("model is required")
	}
	target, err := a.BuildRequestURL(info)
	if err != nil {
		return nil, err
	}
	client, err := service.GetHttpClientWithProxy(a.proxy)
	if err != nil {
		return nil, err
	}
	if client == nil {
		client = http.DefaultClient
	}
	if !strings.HasPrefix(strings.ToLower(modelName), "ep-") {
		endpoint, mappingResp, mappingErr := a.resolveModel(c, info, client, modelName)
		if mappingErr != nil || mappingResp != nil {
			return mappingResp, mappingErr
		}
		plaintext, err = sjson.SetBytes(plaintext, "model", endpoint)
		if err != nil {
			return nil, fmt.Errorf("apply upstream model endpoint: %w", err)
		}
	}
	upstreamCall := channel.BeginTaskUpstreamCall(c, info, a.GetChannelName(), "submit", http.MethodPost, target, plaintext)
	secureClient := &ecloudpkg.SecureClient{BaseURL: a.baseURL, APIKey: a.videoAPIKey, HTTPClient: client}
	resp, err := secureClient.Do(c.Request.Context(), http.MethodPost, target, plaintext)
	if err != nil {
		upstreamCall.Finish(c, 0, nil, err)
		return nil, err
	}
	info.SetUpstreamStatusCode(resp.StatusCode)
	responseBody, err := readAndRestoreResponse(resp)
	upstreamCall.Finish(c, resp.StatusCode, responseBody, err)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (a *TaskAdaptor) resolveModel(c *gin.Context, info *relaycommon.RelayInfo, client *http.Client, modelName string) (string, *http.Response, error) {
	body, err := common.Marshal(mappingRequest{Model: modelName})
	if err != nil {
		return "", nil, err
	}
	target := a.baseURL + mappingPath
	upstreamCall := channel.BeginTaskUpstreamCall(c, info, a.GetChannelName(), "model_mapping", http.MethodPost, target, body)
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		upstreamCall.Finish(c, 0, nil, err)
		return "", nil, err
	}
	_ = a.BuildRequestHeader(c, req, info)
	mappingClient := *client
	mappingClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return fmt.Errorf("redirects are not allowed for model mapping requests")
	}
	resp, err := mappingClient.Do(req)
	if err != nil {
		upstreamCall.Finish(c, 0, nil, err)
		return "", nil, err
	}
	info.SetUpstreamStatusCode(resp.StatusCode)
	responseBody, readErr := readAndRestoreResponse(resp)
	upstreamCall.Finish(c, resp.StatusCode, responseBody, readErr)
	if readErr != nil {
		_ = resp.Body.Close()
		return "", nil, readErr
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return "", resp, nil
	}
	endpoint := strings.TrimSpace(gjson.GetBytes(responseBody, "endpoint").String())
	if endpoint == "" {
		_ = resp.Body.Close()
		return "", nil, fmt.Errorf("model mapping response is missing endpoint")
	}
	_ = resp.Body.Close()
	return endpoint, nil, nil
}

// ParseResponse 只解析上游提交结果，不直接写客户端响应。
// 统一任务层会在任务状态、计费和持久化完成后，根据入口协议生成最终响应。
func (a *TaskAdaptor) ParseResponse(_ *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*channel.TaskSubmitResponse, *taskdto.TaskError) {
	if resp == nil || resp.Body == nil {
		return nil, service.TaskErrorWrapperLocal(fmt.Errorf("upstream task response is empty"), "invalid_response", http.StatusBadGateway)
	}
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, maxTaskResponseSize+1))
	_ = resp.Body.Close()
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
	}
	if len(responseBody) > maxTaskResponseSize {
		return nil, service.TaskErrorWrapper(fmt.Errorf("upstream task response exceeds %d bytes", maxTaskResponseSize), "invalid_response", http.StatusBadGateway)
	}
	if !gjson.ValidBytes(responseBody) || !gjson.ParseBytes(responseBody).IsObject() {
		return nil, service.TaskErrorWrapper(fmt.Errorf("invalid upstream task response"), "invalid_response", http.StatusBadGateway)
	}
	upstreamTaskID := firstString(responseBody, "id", "task_id", "data.id", "data.task_id")
	if upstreamTaskID == "" {
		return nil, service.TaskErrorWrapper(fmt.Errorf("task_id is empty"), "invalid_response", http.StatusBadGateway)
	}
	if info.TaskRelayInfo != nil {
		info.TaskRelayInfo.UpstreamRequestID = firstNonEmptyHeader(resp.Header, "X-Oneapi-Request-Id", "X-Request-Id", "Request-Id")
	}
	video := dto.NewOpenAIVideo()
	video.ID = info.PublicTaskID
	video.TaskID = info.PublicTaskID
	video.CreatedAt = time.Now().Unix()
	video.Model = info.OriginModelName
	taskData, err := common.Marshal(video)
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "marshal_task_response_failed", http.StatusInternalServerError)
	}
	return &channel.TaskSubmitResponse{
		UpstreamTaskID: upstreamTaskID,
		TaskData:       taskData,
		ClientResponse: taskData,
	}, nil
}

func (a *TaskAdaptor) ConfirmedMissingVideoAssetBindings(taskErr *taskdto.TaskError, bindings map[string]string) map[string]string {
	return confirmedMissingVideoAssetBindings(taskErr, bindings)
}

// TaskSubmitOutcomeUnknown 阻止加密请求发生网络错误、残缺响应或服务端错误时重放创建任务。
// 这些结果无法证明上游没有受理，自动重试可能造成重复视频任务和重复扣费。
func (*TaskAdaptor) TaskSubmitOutcomeUnknown(taskErr *taskdto.TaskError) bool {
	if taskErr == nil || taskErr.LocalError {
		return false
	}
	switch taskErr.Code {
	case "do_request_failed", "invalid_response", "read_response_body_failed", "marshal_task_response_failed":
		return true
	case "fail_to_fetch_task":
		return (taskErr.StatusCode >= http.StatusOK && taskErr.StatusCode < http.StatusMultipleChoices) ||
			taskErr.StatusCode == http.StatusNotFound || taskErr.StatusCode == http.StatusRequestTimeout ||
			taskErr.StatusCode >= http.StatusInternalServerError ||
			(taskErr.StatusCode >= http.StatusMultipleChoices && taskErr.StatusCode < http.StatusBadRequest)
	default:
		return false
	}
}

func (a *TaskAdaptor) FetchTask(baseURL, key string, task *model.Task, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), baseURL, key, task, proxy)
}

// FetchTaskWithContext 让轮询超时能够取消加密认证和上游查询请求。
func (a *TaskAdaptor) FetchTaskWithContext(ctx context.Context, baseURL, key string, task *model.Task, proxy string) (*http.Response, error) {
	if task == nil {
		return nil, fmt.Errorf("task is missing")
	}
	taskID := strings.TrimSpace(task.GetUpstreamTaskID())
	if taskID == "" {
		return nil, fmt.Errorf("invalid task_id")
	}
	baseURL, err := ecloudpkg.NormalizeHTTPSBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, fmt.Errorf("video API key is required")
	}
	client, err := service.GetTaskPollingHTTPClientWithProxy(proxy)
	if err != nil {
		return nil, fmt.Errorf("new proxy HTTP client: %w", err)
	}
	if client == nil {
		client = http.DefaultClient
	}
	target := baseURL + fmt.Sprintf(fetchPath, url.PathEscape(taskID))
	secureClient := &ecloudpkg.SecureClient{BaseURL: baseURL, APIKey: key, HTTPClient: client}
	resp, err := secureClient.Do(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	if (resp.StatusCode >= http.StatusMultipleChoices && resp.StatusCode < http.StatusBadRequest) ||
		resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= http.StatusInternalServerError {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return nil, fmt.Errorf("upstream task query returned retryable HTTP %d", resp.StatusCode)
	}
	if resp.StatusCode >= http.StatusBadRequest {
		responseBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxTaskResponseSize+1))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if len(responseBody) > maxTaskResponseSize {
			return nil, fmt.Errorf("upstream task response exceeds %d bytes", maxTaskResponseSize)
		}
		if gjson.ValidBytes(responseBody) && gjson.ParseBytes(responseBody).IsObject() {
			responseBody, err = sjson.SetBytes(responseBody, "status", "failed")
		} else {
			responseBody, err = common.Marshal(map[string]any{
				"status": "failed",
				"error":  map[string]string{"code": "HTTP_" + strconv.Itoa(resp.StatusCode), "message": "upstream task query failed"},
			})
		}
		if err != nil {
			return nil, fmt.Errorf("normalize upstream task error response: %w", err)
		}
		resp.Body = io.NopCloser(bytes.NewReader(responseBody))
		resp.ContentLength = int64(len(responseBody))
	}
	return resp, nil
}

func (a *TaskAdaptor) ParseTaskResult(_ *model.Task, _ *http.Response, body []byte) (*relaycommon.TaskInfo, error) {
	if !gjson.ValidBytes(body) || !gjson.ParseBytes(body).IsObject() {
		return nil, fmt.Errorf("invalid task response body")
	}
	status := normalizeStatus(firstString(body, "status", "data.status"))
	errorCode := firstString(body, "error.code", "data.error.code", "code")
	errorMessage := firstString(body, "error.message", "data.error.message", "message")
	if status == "" && (errorCode != "" || errorMessage != "") {
		status = model.TaskStatusFailure
	}
	if status == "" {
		status = model.TaskStatusInProgress
	}
	result := &relaycommon.TaskInfo{Status: status}
	if progress := firstString(body, "progress", "data.progress"); progress != "" {
		if !strings.HasSuffix(progress, "%") {
			if value, err := strconv.Atoi(progress); err == nil {
				progress = fmt.Sprintf("%d%%", value)
			}
		}
		result.Progress = progress
	}
	if status == model.TaskStatusSuccess {
		result.Url = firstString(body, "content.video_url", "data.content.video_url")
		if result.Url == "" {
			return nil, fmt.Errorf("successful task response is missing content.video_url")
		}
		result.CompletionTokens, result.TotalTokens = relaycommon.ExtractTaskUsageTokens(body)
		if result.CompletionTokens <= 0 {
			return nil, fmt.Errorf("successful task response is missing usage.completion_tokens")
		}
	}
	if status == model.TaskStatusFailure {
		result.Reason = errorMessage
		if errorCode != "" {
			if result.Reason == "" {
				result.Reason = errorCode
			} else {
				result.Reason = errorCode + ": " + result.Reason
			}
		}
		if result.Reason == "" {
			result.Reason = "task failed"
		}
	}
	return result, nil
}

func (a *TaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	video := dto.NewOpenAIVideo()
	video.ID = task.TaskID
	video.TaskID = task.TaskID
	video.Status = task.Status.ToVideoStatus()
	video.SetProgressStr(task.Progress)
	video.CreatedAt = task.CreatedAt
	video.CompletedAt = task.UpdatedAt
	video.Model = task.Properties.OriginModelName
	video.SetMetadata("url", task.GetResultURL())
	if task.Status == model.TaskStatusFailure && strings.TrimSpace(task.FailReason) != "" {
		video.Error = &dto.OpenAIVideoError{Message: task.FailReason}
	}
	return common.Marshal(video)
}

func (a *TaskAdaptor) GetModelList() []string { return ModelList }

func (*TaskAdaptor) MatchesTaskModel(modelName string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(modelName)), "doubao-seedance-")
}

func (a *TaskAdaptor) GetChannelName() string { return ChannelName }

func readAndRestoreResponse(resp *http.Response) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, fmt.Errorf("upstream response body is empty")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTaskResponseSize+1))
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	if len(body) > maxTaskResponseSize {
		return nil, fmt.Errorf("upstream task response exceeds %d bytes", maxTaskResponseSize)
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	return body, nil
}

func firstString(body []byte, paths ...string) string {
	for _, path := range paths {
		value := strings.TrimSpace(gjson.GetBytes(body, path).String())
		if value != "" {
			return value
		}
	}
	return ""
}

func firstNonEmptyHeader(header http.Header, names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(header.Get(name)); value != "" {
			return value
		}
	}
	return ""
}

func normalizeStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "pending", "queued", "submitted", "created":
		return model.TaskStatusQueued
	case "running", "processing", "in_progress", "in-progress":
		return model.TaskStatusInProgress
	case "succeeded", "success", "completed":
		return model.TaskStatusSuccess
	case "failed", "cancelled", "canceled", "expired":
		return model.TaskStatusFailure
	default:
		return ""
	}
}

var _ channel.TaskAdaptor = (*TaskAdaptor)(nil)
