package byteplusdance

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
	bytepluspkg "github.com/QuantumNous/new-api/pkg/byteplusdance"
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
	credentialErr error
}

type submitRequest struct {
	Model   string `json:"model"`
	Content []struct {
		Type string `json:"type"`
	} `json:"content"`
	Duration              *int    `json:"duration,omitempty"`
	OmniReferenceTaskType *string `json:"omni_reference_task_type,omitempty"`
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	if info == nil || info.ChannelMeta == nil {
		a.credentialErr = fmt.Errorf("channel metadata is required")
		return
	}
	a.baseURL = strings.TrimRight(strings.TrimSpace(info.ChannelBaseUrl), "/")
	credentials, err := bytepluspkg.ParseCredentials(info.ApiKey)
	if err != nil {
		// 轮询任务只保存视频 API Key，不能把素材 AK/SK 写入任务记录。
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
	if strings.TrimSpace(request.Model) == "" {
		return service.TaskErrorWrapperLocal(fmt.Errorf("model is required"), "invalid_request", http.StatusBadRequest)
	}
	if len(request.Content) == 0 {
		return service.TaskErrorWrapperLocal(fmt.Errorf("content is required"), "invalid_request", http.StatusBadRequest)
	}
	if request.Duration != nil && (*request.Duration < -1 || *request.Duration > relaycommon.MaxTaskDurationSeconds) {
		return service.TaskErrorWrapperLocal(
			fmt.Errorf("duration must be between -1 and %d", relaycommon.MaxTaskDurationSeconds),
			"invalid_duration",
			http.StatusBadRequest,
		)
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

func (a *TaskAdaptor) BuildRequestURL(*relaycommon.RelayInfo) (string, error) {
	baseURL, err := bytepluspkg.NormalizeHTTPSBaseURL(a.baseURL)
	if err != nil {
		return "", err
	}
	return baseURL + submitPath, nil
}

func (a *TaskAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.videoAPIKey)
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
	upstreamModel := strings.TrimSpace(info.UpstreamModelName)
	if info.IsModelMapped && upstreamModel != "" {
		body, err = sjson.SetBytes(body, "model", upstreamModel)
		if err != nil {
			return nil, errors.Wrap(err, "map_model_failed")
		}
	} else {
		upstreamModel = strings.TrimSpace(gjson.GetBytes(body, "model").String())
	}
	if !strings.HasPrefix(strings.ToLower(upstreamModel), "ep-") {
		return nil, fmt.Errorf("channel model mapping must resolve to an ep- endpoint ID")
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
	upstreamTaskID := strings.TrimSpace(gjson.GetBytes(responseBody, "id").String())
	if upstreamTaskID == "" {
		return "", nil, service.TaskErrorWrapper(fmt.Errorf("task_id is empty"), "invalid_response", http.StatusBadGateway)
	}
	if info.TaskRelayInfo != nil {
		info.TaskRelayInfo.UpstreamRequestID = firstNonEmptyHeader(resp.Header, "X-Request-Id", "X-Request-ID", "Request-Id")
	}
	video := dto.NewOpenAIVideo()
	video.ID = info.PublicTaskID
	video.TaskID = info.PublicTaskID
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

// FetchTaskWithContext 将轮询取消传递至上游查询，覆盖响应头等待和响应体读取。
func (a *TaskAdaptor) FetchTaskWithContext(ctx context.Context, baseURL, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID, ok := body["task_id"].(string)
	if !ok || strings.TrimSpace(taskID) == "" {
		return nil, fmt.Errorf("invalid task_id")
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if _, err := bytepluspkg.NormalizeHTTPSBaseURL(baseURL); err != nil {
		return nil, err
	}
	client, err := service.GetTaskPollingHTTPClientWithProxy(proxy)
	if err != nil {
		return nil, fmt.Errorf("new proxy HTTP client: %w", err)
	}
	if client == nil {
		client = http.DefaultClient
	}
	target := baseURL + fmt.Sprintf(fetchPath, url.PathEscape(taskID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(key))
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
		if !gjson.ValidBytes(responseBody) {
			responseBody, err = common.Marshal(map[string]any{
				"status": "failed",
				"error":  map[string]string{"code": fmt.Sprintf("HTTP_%d", resp.StatusCode), "message": "upstream task query failed"},
			})
		} else {
			responseBody, err = sjson.SetBytes(responseBody, "status", "failed")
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
	case "running", "processing":
		return model.TaskStatusInProgress
	case "succeeded":
		return model.TaskStatusSuccess
	case "failed", "cancelled", "canceled", "expired":
		return model.TaskStatusFailure
	default:
		return ""
	}
}
