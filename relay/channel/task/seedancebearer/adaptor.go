package seedancebearer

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
	seedancebearerpkg "github.com/QuantumNous/new-api/pkg/seedancebearer"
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
	apiKey        string
	baseURL       string
	taskPath      string
	credentialErr error
}

// NewTaskAdaptor 供协议相同、路径不同的内部适配器复用任务转换；空路径保持原有接口。
func NewTaskAdaptor(taskPath string) *TaskAdaptor {
	return &TaskAdaptor{taskPath: taskPath}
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

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	if info == nil || info.ChannelMeta == nil {
		a.credentialErr = fmt.Errorf("channel metadata is required")
		return
	}
	baseURL, err := seedancebearerpkg.NormalizeHTTPSBaseURL(info.ChannelBaseUrl)
	if err != nil {
		a.credentialErr = err
		return
	}
	apiKey, err := seedancebearerpkg.NormalizeAPIKey(info.ApiKey)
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

// PrepareBillingRequest 在模型映射完成后校验计费所需的时长边界。
// Bearer Seedance 的模型能力、枚举值和生命周期参数由上游校验，适配器不再维护版本白名单。
func (a *TaskAdaptor) PrepareBillingRequest(c *gin.Context, info *relaycommon.RelayInfo) error {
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
	if *duration < 1 || *duration > maxDurationSeconds {
		return fmt.Errorf("duration must be -1 or between 1 and %d", maxDurationSeconds)
	}
	return nil
}

func (a *TaskAdaptor) BuildRequestURL(*relaycommon.RelayInfo) (string, error) {
	if a.credentialErr != nil {
		return "", a.credentialErr
	}
	if a.taskPath != "" {
		return a.baseURL + a.taskPath, nil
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

func (a *TaskAdaptor) ConfirmedMissingVideoAssetBindings(taskErr *taskdto.TaskError, bindings map[string]string) map[string]string {
	return confirmedMissingVideoAssetBindings(taskErr, bindings)
}

func (a *TaskAdaptor) FetchTask(baseURL, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), baseURL, key, body, proxy)
}

// FetchTaskWithContext 让轮询租约及查询超时可以取消卡住的上游状态请求，
// 同时覆盖等待响应头和读取响应体阶段。
func (a *TaskAdaptor) FetchTaskWithContext(ctx context.Context, baseURL, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID, ok := body["task_id"].(string)
	if !ok || strings.TrimSpace(taskID) == "" {
		return nil, fmt.Errorf("invalid task_id")
	}
	baseURL, err := seedancebearerpkg.NormalizeHTTPSBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	key, err = seedancebearerpkg.NormalizeAPIKey(key)
	if err != nil {
		return nil, err
	}
	client, err := service.GetTaskPollingHTTPClientWithProxy(proxy)
	if err != nil {
		return nil, fmt.Errorf("new proxy HTTP client: %w", err)
	}
	if client == nil {
		client = http.DefaultClient
	}
	target := baseURL + fmt.Sprintf(fetchPath, url.PathEscape(strings.TrimSpace(taskID)))
	if a.taskPath != "" {
		target = baseURL + strings.TrimRight(a.taskPath, "/") + "/" + url.PathEscape(strings.TrimSpace(taskID))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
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
