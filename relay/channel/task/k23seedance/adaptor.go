package k23seedance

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
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	k23pkg "github.com/QuantumNous/new-api/pkg/k23seedance"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type TaskAdaptor struct {
	taskcommon.BaseBilling
	apiKey        string
	baseURL       string
	credentialErr error
}

type mediaURL struct {
	URL string `json:"url"`
}

type contentItem struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *mediaURL `json:"image_url,omitempty"`
	VideoURL *mediaURL `json:"video_url,omitempty"`
	AudioURL *mediaURL `json:"audio_url,omitempty"`
	Role     string    `json:"role,omitempty"`
}

type submitRequest struct {
	Model                 string        `json:"model"`
	Content               []contentItem `json:"content"`
	CallbackURL           *string       `json:"callback_url,omitempty"`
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

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	if info == nil || info.ChannelMeta == nil {
		a.credentialErr = fmt.Errorf("channel metadata is required")
		return
	}
	baseURL, err := k23pkg.NormalizeHTTPSBaseURL(info.ChannelBaseUrl)
	if err != nil {
		a.credentialErr = err
		return
	}
	apiKey, err := k23pkg.NormalizeAPIKey(info.ApiKey)
	if err != nil {
		a.credentialErr = err
		return
	}
	a.baseURL = baseURL
	a.apiKey = apiKey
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
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}
	info.TaskRelayInfo.PollingKey = a.apiKey
	info.Action = constant.TaskActionGenerate
	return nil
}

// PrepareBillingRequest 在模型映射完成后按上游真实模型再次校验产品边界，
// 防止公开模型别名绕过 2.0/2.5 的时长和分辨率限制。
func (a *TaskAdaptor) PrepareBillingRequest(c *gin.Context, info *relaycommon.RelayInfo) error {
	var request submitRequest
	if err := common.UnmarshalBodyReusable(c, &request); err != nil {
		return err
	}
	modelName := request.Model
	if info != nil && strings.TrimSpace(info.UpstreamModelName) != "" {
		modelName = info.UpstreamModelName
	}
	return validateK23ModelRequest(&request, modelName)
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
		default:
			return fmt.Errorf("content[%d].type is invalid", index)
		}
	}
	if request.CallbackURL != nil && strings.TrimSpace(*request.CallbackURL) != "" {
		// 平台没有代理回调，直传客户地址会绕过平台任务鉴权与生命周期管理。
		return fmt.Errorf("callback_url is not supported for this channel")
	}
	if request.ExecutionExpiresAfter != nil &&
		(*request.ExecutionExpiresAfter < 3600 || *request.ExecutionExpiresAfter > 259200) {
		return fmt.Errorf("execution_expires_after must be between 3600 and 259200")
	}
	if request.Priority != nil && (*request.Priority < 0 || *request.Priority > 9) {
		return fmt.Errorf("priority must be between 0 and 9")
	}
	if request.Seed != nil && (*request.Seed < -1 || *request.Seed > 2147483647) {
		return fmt.Errorf("seed must be between -1 and 2147483647")
	}
	if request.SafetyIdentifier != nil &&
		(utf8.RuneCountInString(*request.SafetyIdentifier) > 64 || strings.ContainsAny(*request.SafetyIdentifier, "\r\n")) {
		return fmt.Errorf("safety_identifier must contain at most 64 characters without line breaks")
	}
	if err := validateOptionalValue(request.Resolution, "resolution", "480p", "720p", "1080p", "4k"); err != nil {
		return err
	}
	if err := validateOptionalValue(request.Ratio, "ratio", "16:9", "4:3", "1:1", "3:4", "9:16", "21:9", "adaptive"); err != nil {
		return err
	}
	if err := validateOptionalValue(request.OutputFormat, "output_format", "mp4", "mov"); err != nil {
		return err
	}
	if err := validateOptionalValue(request.BitrateMode, "bitrate_mode", "standard", "high"); err != nil {
		return err
	}
	if err := taskcommon.ValidateOmniReferenceTaskType(request.OmniReferenceTaskType); err != nil {
		return err
	}
	if request.OmniReferenceTaskType != nil {
		taskType := strings.ToLower(strings.TrimSpace(*request.OmniReferenceTaskType))
		if taskType == "edit" || taskType == "extend" {
			hasReferenceVideo := false
			for _, item := range request.Content {
				if strings.EqualFold(strings.TrimSpace(item.Type), "video_url") &&
					strings.EqualFold(strings.TrimSpace(item.Role), "reference_video") {
					hasReferenceVideo = true
					break
				}
			}
			if !hasReferenceVideo {
				return fmt.Errorf("omni_reference_task_type %s requires a reference_video", taskType)
			}
			if request.Ratio == nil || !strings.EqualFold(strings.TrimSpace(*request.Ratio), "adaptive") {
				return fmt.Errorf("ratio must be adaptive for omni_reference_task_type %s", taskType)
			}
			if taskType == "edit" && (request.Duration == nil || *request.Duration != -1) {
				return fmt.Errorf("duration must be -1 for omni_reference_task_type edit")
			}
		}
	}
	if err := validateK23ModelRequest(request, request.Model); err != nil {
		return err
	}
	for index, tool := range request.Tools {
		if strings.TrimSpace(tool.Type) != "web_search" {
			return fmt.Errorf("tools[%d].type must be web_search", index)
		}
	}
	return nil
}

func validateK23ModelRequest(request *submitRequest, model string) error {
	if request == nil {
		return fmt.Errorf("request is required")
	}
	model = strings.ToLower(strings.TrimSpace(model))
	isSeedance20 := strings.Contains(model, "seedance-2-0")
	isLimitedResolutionModel := strings.Contains(model, "seedance-2-5") ||
		strings.Contains(model, "seedance-2-0-mini") ||
		strings.Contains(model, "seedance-2-0-fast")

	maxDuration := min(maxSeedance25DurationSeconds, relaycommon.MaxTaskDurationSeconds)
	if isSeedance20 {
		maxDuration = min(maxSeedance20DurationSeconds, relaycommon.MaxTaskDurationSeconds)
	}
	if request.Duration != nil && *request.Duration != -1 &&
		(*request.Duration < minDurationSeconds || *request.Duration > maxDuration) {
		return fmt.Errorf("duration must be -1 or between %d and %d for this model", minDurationSeconds, maxDuration)
	}
	if request.Resolution != nil {
		resolution := strings.ToLower(strings.TrimSpace(*request.Resolution))
		if isLimitedResolutionModel && resolution != "480p" && resolution != "720p" {
			return fmt.Errorf("resolution must be 480p or 720p for this model")
		}
	}
	if request.OutputFormat != nil && isSeedance20 {
		return fmt.Errorf("output_format is only supported by Seedance 2.5")
	}
	if request.OmniReferenceTaskType != nil && isSeedance20 {
		return fmt.Errorf("omni_reference_task_type is only supported by Seedance 2.5")
	}
	return nil
}

func validateOptionalValue(value *string, field string, allowed ...string) error {
	if value == nil {
		return nil
	}
	normalized := strings.ToLower(strings.TrimSpace(*value))
	for _, candidate := range allowed {
		if normalized == candidate {
			return nil
		}
	}
	return fmt.Errorf("%s is invalid", field)
}

func (a *TaskAdaptor) BuildRequestURL(*relaycommon.RelayInfo) (string, error) {
	if a.credentialErr != nil {
		return "", a.credentialErr
	}
	return a.baseURL + submitPath, nil
}

func (a *TaskAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	req.Header.Set("Content-Type", "application/json")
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
	body, err = sjson.DeleteBytes(body, "callback_url")
	if err != nil {
		return nil, errors.Wrap(err, "remove_callback_url_failed")
	}
	if info.IsModelMapped && strings.TrimSpace(info.UpstreamModelName) != "" {
		body, err = sjson.SetBytes(body, "model", strings.TrimSpace(info.UpstreamModelName))
		if err != nil {
			return nil, errors.Wrap(err, "map_model_failed")
		}
	}
	return bytes.NewReader(body), nil
}

func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, requestBody)
}

func (a *TaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *taskdto.TaskError) {
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, maxTaskResponseSize+1))
	_ = resp.Body.Close()
	if err != nil {
		return "", nil, service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
	}
	if len(responseBody) > maxTaskResponseSize {
		return "", nil, service.TaskErrorWrapper(fmt.Errorf("upstream task response exceeds %d bytes", maxTaskResponseSize), "invalid_response", http.StatusBadGateway)
	}
	if !gjson.ValidBytes(responseBody) || !gjson.ParseBytes(responseBody).IsObject() {
		return "", nil, service.TaskErrorWrapper(fmt.Errorf("invalid upstream task response"), "invalid_response", http.StatusBadGateway)
	}
	upstreamTaskID := strings.TrimSpace(gjson.GetBytes(responseBody, "id").String())
	if upstreamTaskID == "" {
		return "", nil, service.TaskErrorWrapper(fmt.Errorf("task identifier is empty"), "invalid_response", http.StatusBadGateway)
	}
	if info.TaskRelayInfo != nil {
		info.TaskRelayInfo.UpstreamRequestID = firstNonEmptyHeader(resp.Header, "X-Request-Id", "X-Request-ID", "Request-Id")
	}
	publicTaskID := info.PublicTaskID
	if c != nil && c.Request != nil && relayconstant.IsVolcArkVideoTaskCollectionPath(c.Request.URL.Path) {
		publicTaskID = upstreamTaskID
		info.PublicTaskID = upstreamTaskID
	}
	video := dto.NewOpenAIVideo()
	video.ID = publicTaskID
	video.TaskID = publicTaskID
	video.CreatedAt = time.Now().Unix()
	video.Model = info.OriginModelName
	c.JSON(http.StatusOK, video)
	taskData, err := common.Marshal(video)
	if err != nil {
		return "", nil, service.TaskErrorWrapper(err, "marshal_task_response_failed", http.StatusInternalServerError)
	}
	return upstreamTaskID, taskData, nil
}

func (a *TaskAdaptor) FetchTask(baseURL, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID, ok := body["task_id"].(string)
	if !ok || strings.TrimSpace(taskID) == "" {
		return nil, fmt.Errorf("invalid task_id")
	}
	baseURL, err := k23pkg.NormalizeHTTPSBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	key, err = k23pkg.NormalizeAPIKey(key)
	if err != nil {
		return nil, err
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, fmt.Errorf("new proxy HTTP client: %w", err)
	}
	if client == nil {
		client = http.DefaultClient
	}
	target := baseURL + fmt.Sprintf(fetchPath, url.PathEscape(strings.TrimSpace(taskID)))
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := client.Do(req)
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

func (a *TaskAdaptor) ParseTaskResult(body []byte) (*relaycommon.TaskInfo, error) {
	if !gjson.ValidBytes(body) || !gjson.ParseBytes(body).IsObject() {
		return nil, fmt.Errorf("invalid task response body")
	}
	status := normalizeStatus(strings.TrimSpace(gjson.GetBytes(body, "status").String()))
	errorCode := strings.TrimSpace(gjson.GetBytes(body, "error.code").String())
	errorMessage := strings.TrimSpace(gjson.GetBytes(body, "error.message").String())
	if status == "" && (errorCode != "" || errorMessage != "") {
		status = model.TaskStatusFailure
	}
	if status == "" {
		status = model.TaskStatusInProgress
	}
	result := &relaycommon.TaskInfo{Status: status}
	if progress := strings.TrimSpace(gjson.GetBytes(body, "progress").String()); progress != "" {
		if !strings.HasSuffix(progress, "%") {
			if value, parseErr := strconv.Atoi(progress); parseErr == nil {
				progress = fmt.Sprintf("%d%%", value)
			}
		}
		result.Progress = progress
	}
	if status == model.TaskStatusSuccess {
		result.Url = strings.TrimSpace(gjson.GetBytes(body, "content.video_url").String())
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

func (a *TaskAdaptor) MatchesTaskModel(modelName string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(modelName)), "doubao-seedance-")
}

func (a *TaskAdaptor) GetModelList() []string { return ModelList }

func (a *TaskAdaptor) GetChannelName() string { return ChannelName }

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
	case "pending", "queued":
		return model.TaskStatusQueued
	case "processing", "running":
		return model.TaskStatusInProgress
	case "succeeded":
		return model.TaskStatusSuccess
	case "failed", "cancelled", "canceled", "expired":
		return model.TaskStatusFailure
	default:
		return ""
	}
}
