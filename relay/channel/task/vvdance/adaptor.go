package vvdance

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
	vvdancepkg "github.com/QuantumNous/new-api/pkg/vvdance"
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
	credentialErr error
	request       submitRequest
}

type submitContent struct {
	Type string `json:"type"`
}

type submitRequest struct {
	Model                 string          `json:"model"`
	Content               []submitContent `json:"content"`
	Resolution            string          `json:"resolution,omitempty"`
	Duration              *int            `json:"duration,omitempty"`
	OmniReferenceTaskType *string         `json:"omni_reference_task_type,omitempty"`
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	a.baseURL = strings.TrimRight(strings.TrimSpace(info.ChannelBaseUrl), "/")
	credentials, err := vvdancepkg.ParseCredentials(info.ApiKey)
	if err != nil {
		a.credentialErr = err
		return
	}
	a.apiKey = credentials.APIKey
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *taskdto.TaskError {
	if a.credentialErr != nil {
		return service.TaskErrorWrapperLocal(a.credentialErr, "invalid_channel_credentials", http.StatusInternalServerError)
	}
	var req submitRequest
	if err := common.UnmarshalBodyReusable(c, &req); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	if strings.TrimSpace(req.Model) == "" {
		return service.TaskErrorWrapperLocal(fmt.Errorf("model is required"), "invalid_request", http.StatusBadRequest)
	}
	if len(req.Content) == 0 {
		return service.TaskErrorWrapperLocal(fmt.Errorf("content is required"), "invalid_request", http.StatusBadRequest)
	}
	if req.Duration != nil && (*req.Duration < -1 || *req.Duration > relaycommon.MaxTaskDurationSeconds) {
		return service.TaskErrorWrapperLocal(
			fmt.Errorf("duration must be between -1 and %d", relaycommon.MaxTaskDurationSeconds),
			"invalid_duration",
			http.StatusBadRequest,
		)
	}
	if err := taskcommon.ValidateOmniReferenceTaskType(req.OmniReferenceTaskType); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_omni_reference_task_type", http.StatusBadRequest)
	}
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}
	info.TaskRelayInfo.PollingKey = a.apiKey
	info.Action = constant.TaskActionGenerate
	a.request = req
	return nil
}

func (a *TaskAdaptor) BuildRequestURL(*relaycommon.RelayInfo) (string, error) {
	if a.baseURL == "" {
		return "", fmt.Errorf("base_url is required")
	}
	return a.baseURL + submitPath, nil
}

func (a *TaskAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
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
	if info.IsModelMapped && info.UpstreamModelName != "" {
		body, err = sjson.SetBytes(body, "model", info.UpstreamModelName)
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
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", nil, service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
	}
	_ = resp.Body.Close()

	upstreamTaskID := firstString(responseBody, "id", "data.id", "task_id", "data.task_id")
	if upstreamTaskID == "" {
		return "", nil, service.TaskErrorWrapper(fmt.Errorf("task identifier is empty"), "invalid_response", http.StatusBadGateway)
	}
	video := dto.NewOpenAIVideo()
	video.ID = info.PublicTaskID
	video.TaskID = info.PublicTaskID
	video.CreatedAt = time.Now().Unix()
	video.Model = info.OriginModelName
	c.JSON(http.StatusOK, video)
	return upstreamTaskID, responseBody, nil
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
	if baseURL == "" {
		return nil, fmt.Errorf("base_url is required")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+fmt.Sprintf(fetchPath, url.PathEscape(taskID)), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	client, err := service.GetTaskPollingHTTPClientWithProxy(proxy)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if (resp.StatusCode >= http.StatusMultipleChoices && resp.StatusCode < http.StatusBadRequest) ||
		resp.StatusCode == http.StatusRequestTimeout ||
		resp.StatusCode == http.StatusTooManyRequests ||
		resp.StatusCode >= http.StatusInternalServerError {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return nil, fmt.Errorf("upstream task query returned retryable HTTP %d", resp.StatusCode)
	}
	if resp.StatusCode >= http.StatusBadRequest {
		responseBody, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read upstream task error response: %w", readErr)
		}
		if gjson.ValidBytes(responseBody) && gjson.ParseBytes(responseBody).IsObject() {
			responseBody, err = sjson.SetBytes(responseBody, "status", "failed")
		} else {
			responseBody, err = common.Marshal(map[string]any{
				"status": "failed",
				"error": map[string]string{
					"code":    fmt.Sprintf("HTTP_%d", resp.StatusCode),
					"message": "upstream task query failed",
				},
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
	status := normalizeStatus(firstString(body, "status", "data.status"))
	errorCode := firstString(body, "error.code", "data.error.code", "code", "data.code")
	errorMessage := firstString(body, "error.message", "data.error.message", "message", "data.message")
	if status == "" && (errorMessage != "" || (errorCode != "" && !strings.EqualFold(errorCode, "success"))) {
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
		result.Url = firstString(body, "content.video_url", "data.content.video_url", "data.data.content.video_url")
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
			if result.Reason != "" {
				result.Reason = errorCode + ": " + result.Reason
			} else {
				result.Reason = errorCode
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
	return common.Marshal(video)
}

func (a *TaskAdaptor) GetModelList() []string { return ModelList }

func (a *TaskAdaptor) GetChannelName() string { return ChannelName }

func firstString(body []byte, paths ...string) string {
	for _, path := range paths {
		value := strings.TrimSpace(gjson.GetBytes(body, path).String())
		if value != "" {
			return value
		}
	}
	return ""
}

func normalizeStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "queued":
		return model.TaskStatusQueued
	case "pending", "submitted", "created", "running", "processing", "in_progress", "in-progress":
		return model.TaskStatusInProgress
	case "succeeded", "success", "completed":
		return model.TaskStatusSuccess
	case "failed", "cancelled", "canceled", "expired":
		return model.TaskStatusFailure
	default:
		return ""
	}
}
