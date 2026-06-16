package genericvideo

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	taskcommon "github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type TaskAdaptor struct {
	taskcommon.BaseBilling
	ChannelType int
	apiKey      string
	baseURL     string
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	a.ChannelType = info.ChannelType
	a.baseURL = strings.TrimRight(info.ChannelBaseUrl, "/")
	a.apiKey = info.ApiKey
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	return relaycommon.ValidateBasicTaskRequest(c, info, constant.TaskActionGenerate)
}

func (a *TaskAdaptor) EstimateBilling(c *gin.Context, _ *relaycommon.RelayInfo) map[string]float64 {
	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return nil
	}
	seconds := resolveDurationSeconds(req)
	if seconds <= 0 {
		return nil
	}
	return map[string]float64{"seconds": float64(seconds)}
}

func (a *TaskAdaptor) BuildRequestURL(_ *relaycommon.RelayInfo) (string, error) {
	if a.baseURL == "" {
		return "", fmt.Errorf("base_url is required")
	}
	return a.baseURL + submitPath, nil
}

func (a *TaskAdaptor) BuildRequestHeader(c *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	contentType := c.GetHeader("Content-Type")
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/json"
	}
	req.Header.Set("Content-Type", contentType)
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
	if info.IsModelMapped && info.UpstreamModelName != "" && strings.HasPrefix(c.GetHeader("Content-Type"), "application/json") {
		if updated, err := sjson.SetBytes(body, "model", info.UpstreamModelName); err == nil {
			body = updated
		}
	}
	return bytes.NewReader(body), nil
}

func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, requestBody)
}

func (a *TaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", nil, service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
	}
	_ = resp.Body.Close()

	upstreamTaskID := extractString(responseBody, "id", "task_id", "taskId", "generation_id", "data.id", "data.task_id", "data.taskId", "data.generation_id")
	if upstreamTaskID == "" {
		return "", nil, service.TaskErrorWrapper(fmt.Errorf("task_id is empty"), "invalid_response", http.StatusInternalServerError)
	}

	ov := dto.NewOpenAIVideo()
	ov.ID = info.PublicTaskID
	ov.TaskID = info.PublicTaskID
	ov.CreatedAt = time.Now().Unix()
	ov.Model = info.OriginModelName
	c.JSON(http.StatusOK, ov)

	return upstreamTaskID, responseBody, nil
}

func (a *TaskAdaptor) FetchTask(baseUrl, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID, ok := body["task_id"].(string)
	if !ok || strings.TrimSpace(taskID) == "" {
		return nil, fmt.Errorf("invalid task_id")
	}
	baseUrl = strings.TrimRight(baseUrl, "/")
	if baseUrl == "" {
		return nil, fmt.Errorf("base_url is required")
	}
	uri := baseUrl + fmt.Sprintf(fetchPath, taskID)
	req, err := http.NewRequest(http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)

	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}
	if client == nil {
		client = http.DefaultClient
	}
	return client.Do(req)
}

func (a *TaskAdaptor) ParseTaskResult(respBody []byte) (*relaycommon.TaskInfo, error) {
	status := normalizeStatus(extractString(respBody, "status", "state", "task_status", "taskStatus", "data.status", "data.state", "data.task_status", "data.taskStatus"))
	info := &relaycommon.TaskInfo{
		Code:   0,
		Status: status,
	}
	if info.Status == "" {
		info.Status = model.TaskStatusInProgress
	}
	if progress := extractProgress(respBody); progress != "" {
		info.Progress = progress
	}
	if info.Status == model.TaskStatusSuccess {
		info.Url = extractString(respBody,
			"result_url",
			"resultUrl",
			"url",
			"video_url",
			"videoUrl",
			"output_url",
			"outputUrl",
			"data.result_url",
			"data.resultUrl",
			"data.url",
			"data.video_url",
			"data.videoUrl",
			"data.output_url",
			"data.outputUrl",
			"data.content.video_url",
			"data.content.videoUrl",
			"content.video_url",
			"content.videoUrl",
		)
	}
	if info.Status == model.TaskStatusFailure {
		info.Reason = extractString(respBody,
			"error.message",
			"error",
			"message",
			"fail_reason",
			"failReason",
			"data.error.message",
			"data.error",
			"data.message",
			"data.fail_reason",
			"data.failReason",
		)
		if info.Reason == "" {
			info.Reason = "task failed"
		}
	}
	return info, nil
}

func (a *TaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	openAIVideo := dto.NewOpenAIVideo()
	openAIVideo.ID = task.TaskID
	openAIVideo.TaskID = task.TaskID
	openAIVideo.Status = task.Status.ToVideoStatus()
	openAIVideo.SetProgressStr(task.Progress)
	openAIVideo.CreatedAt = task.CreatedAt
	openAIVideo.CompletedAt = task.UpdatedAt
	openAIVideo.Model = task.Properties.OriginModelName
	openAIVideo.SetMetadata("url", task.GetResultURL())
	return common.Marshal(openAIVideo)
}

func (a *TaskAdaptor) GetModelList() []string {
	return ModelList
}

func (a *TaskAdaptor) GetChannelName() string {
	return ChannelName
}

func resolveDurationSeconds(req relaycommon.TaskSubmitReq) int {
	if duration := intFromMetadata(req.Metadata, "duration"); duration > 0 {
		return duration
	}
	if req.Duration > 0 {
		return req.Duration
	}
	if seconds, err := strconv.Atoi(strings.TrimSpace(req.Seconds)); err == nil && seconds > 0 {
		return seconds
	}
	return 0
}

func intFromMetadata(metadata map[string]interface{}, key string) int {
	if metadata == nil {
		return 0
	}
	switch v := metadata[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case string:
		i, _ := strconv.Atoi(strings.TrimSpace(v))
		return i
	default:
		return 0
	}
}

func extractString(body []byte, paths ...string) string {
	for _, path := range paths {
		result := gjson.GetBytes(body, path)
		if !result.Exists() {
			continue
		}
		value := strings.TrimSpace(result.String())
		if value != "" {
			return value
		}
	}
	return ""
}

func extractProgress(body []byte) string {
	raw := extractString(body, "progress", "data.progress")
	if raw == "" {
		return ""
	}
	raw = strings.TrimSpace(raw)
	if strings.HasSuffix(raw, "%") {
		return raw
	}
	if n, err := strconv.Atoi(raw); err == nil {
		return fmt.Sprintf("%d%%", n)
	}
	return raw
}

func normalizeStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "submitted", "created":
		return model.TaskStatusSubmitted
	case "queued", "queueing", "pending", "not_start", "not-start":
		return model.TaskStatusQueued
	case "in_progress", "in-progress", "processing", "running", "generating":
		return model.TaskStatusInProgress
	case "success", "succeeded", "completed", "complete", "done":
		return model.TaskStatusSuccess
	case "failure", "failed", "error", "cancelled", "canceled", "rejected":
		return model.TaskStatusFailure
	default:
		return ""
	}
}
