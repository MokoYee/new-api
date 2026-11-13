package lumlum

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	seedancebearerpkg "github.com/QuantumNous/new-api/pkg/seedancebearer"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/seedancebearer"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const maxTaskResponseSize = 8 << 20

// TaskAdaptor 将视频任务协议转换为统一 Seedance 协议，不提供素材库能力。
type TaskAdaptor struct {
	taskcommon.BaseBilling
	request   seedancebearer.TaskAdaptor
	baseURL   string
	configErr error
}

var _ channel.TaskAdaptor = (*TaskAdaptor)(nil)
var _ channel.VideoAssetURLResolver = (*TaskAdaptor)(nil)
var _ service.ContextTaskPollingAdaptor = (*TaskAdaptor)(nil)

type upstreamTask struct {
	ID           string                       `json:"id"`
	Status       string                       `json:"status"`
	Type         string                       `json:"type"`
	Output       *dto.VolcArkVideoTaskContent `json:"output"`
	Error        json.RawMessage              `json:"error"`
	ErrorMessage string                       `json:"error_message"`
	OutputFormat string                       `json:"output_format"`
	Billing      struct {
		UsageTokens *int64 `json:"usage_tokens"`
	} `json:"billing"`
}

// taskResult 只保存统一查询和结算所需的字段，私有计价、上游错误和任务 ID 不对外透传。
type taskResult struct {
	Status       string                            `json:"status"`
	OutputFormat string                            `json:"output_format,omitempty"`
	Content      *dto.VolcArkVideoTaskContent      `json:"content,omitempty"`
	Usage        *dto.VolcArkVideoTaskUsage        `json:"usage,omitempty"`
	Error        *dto.VolcArkVideoTaskRuntimeError `json:"error,omitempty"`
}

type mediaURL struct {
	URL string `json:"url"`
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	if info == nil || info.ChannelMeta == nil {
		a.configErr = fmt.Errorf("channel metadata is required")
		return
	}
	a.baseURL, a.configErr = seedancebearerpkg.NormalizeHTTPSBaseURL(info.ChannelBaseUrl)
	a.request.Init(info)
}

// ResolveVideoAssetURL 优先查询原素材渠道的详情，失败或无 HTTPS 地址时使用保存的源地址。
// WARNING：仅接受统一层已完成权限校验的素材，不修改原素材状态或创建目标素材。
func (a *TaskAdaptor) ResolveVideoAssetURL(ctx context.Context, asset *model.VideoAsset) (string, error) {
	if asset == nil {
		return "", fmt.Errorf("asset does not exist or is not accessible")
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("asset URL lookup canceled")
	}
	// 单个只读查询最多等待五秒，避免原素材库故障长期阻断本次视频请求。
	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	mediaURL, queryErr := service.RefreshUnifiedVideoAssetURL(queryCtx, asset)
	if ctx.Err() != nil {
		return "", fmt.Errorf("asset URL lookup canceled")
	}
	if queryErr == nil {
		parsed, err := url.Parse(strings.TrimSpace(mediaURL))
		if err == nil && parsed.Scheme == "https" && parsed.Hostname() != "" && parsed.User == nil {
			return parsed.String(), nil
		}
	}
	parsed, err := url.Parse(strings.TrimSpace(asset.SourceURL))
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		return "", fmt.Errorf("asset has no usable HTTPS media URL")
	}
	// 不记录查询错误原文，避免把源渠道信息或凭证带入视频任务错误。
	logger.LogInfo(ctx, "video asset URL lookup unavailable; using source URL for "+asset.PublicAssetID)
	return parsed.String(), nil
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	if a.configErr != nil {
		return service.TaskErrorWrapperLocal(a.configErr, "invalid_channel_config", http.StatusInternalServerError)
	}
	if taskErr := a.request.ValidateRequestAndSetAction(c, info); taskErr != nil {
		return taskErr
	}
	// WARNING：素材引用须先由统一层完成权限校验并转换；此处只接收公网 HTTPS 媒体。
	var request struct {
		Content []struct {
			Type     string    `json:"type"`
			ImageURL *mediaURL `json:"image_url"`
			VideoURL *mediaURL `json:"video_url"`
			AudioURL *mediaURL `json:"audio_url"`
		} `json:"content"`
	}
	if err := common.UnmarshalBodyReusable(c, &request); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	for _, item := range request.Content {
		if item.Type == "draft_task" {
			return service.TaskErrorWrapperLocal(fmt.Errorf("draft_task is not supported by this video service"), "invalid_request", http.StatusBadRequest)
		}
		for _, media := range []*mediaURL{item.ImageURL, item.VideoURL, item.AudioURL} {
			if media == nil {
				continue
			}
			parsed, err := url.Parse(strings.TrimSpace(media.URL))
			if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
				return service.TaskErrorWrapperLocal(fmt.Errorf("reference media must use an HTTPS URL; asset references are not supported"), "invalid_request", http.StatusBadRequest)
			}
		}
	}
	return nil
}

func (a *TaskAdaptor) PrepareBillingRequest(c *gin.Context, info *relaycommon.RelayInfo) error {
	return a.request.PrepareBillingRequest(c, info)
}

func (a *TaskAdaptor) BuildRequestURL(*relaycommon.RelayInfo) (string, error) {
	if a.configErr != nil {
		return "", a.configErr
	}
	return a.baseURL + "/videos/generations", nil
}

func (a *TaskAdaptor) BuildRequestHeader(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	if info == nil || info.TaskRelayInfo == nil || info.PublicTaskID == "" {
		return fmt.Errorf("public task identifier is required for idempotency")
	}
	if err := a.request.BuildRequestHeader(c, req, info); err != nil {
		return err
	}
	// 用平台任务 ID 隔离不同 Token，并保证同一任务重试不会更换幂等键。
	req.Header.Set("Idempotency-Key", info.PublicTaskID)
	return nil
}

func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	return a.request.BuildRequestBody(c, info)
}

func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (*http.Response, error) {
	resp, err := channel.DoTaskApiRequest(a, c, info, body)
	if err == nil && (resp == nil || resp.Body == nil) {
		return nil, fmt.Errorf("upstream task response is empty")
	}
	if err == nil && resp != nil && resp.StatusCode == http.StatusAccepted {
		// 保留原始响应供传输层延迟记录真实状态；统一任务层以 HTTP 200 表示受理成功。
		normalized := *resp
		normalized.StatusCode, normalized.Status = http.StatusOK, "200 OK"
		return &normalized, nil
	}
	return resp, err
}

// ParseResponse 不提前写入客户端响应，由统一任务层完成持久化和结算后再返回。
func (*TaskAdaptor) ParseResponse(_ *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*channel.TaskSubmitResponse, *dto.TaskError) {
	result, err := readTaskResponse(resp)
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "invalid_response", http.StatusBadGateway)
	}
	if info == nil || info.TaskRelayInfo == nil || info.PublicTaskID == "" {
		return nil, service.TaskErrorWrapper(fmt.Errorf("public task identifier is missing"), "invalid_response", http.StatusBadGateway)
	}
	info.UpstreamRequestID = resp.Header.Get("X-Request-Id")
	video := kitdto.NewOpenAIVideo()
	video.ID, video.TaskID = info.PublicTaskID, info.PublicTaskID
	video.Model, video.CreatedAt = info.OriginModelName, time.Now().Unix()
	data, err := common.Marshal(video)
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "marshal_task_response_failed", http.StatusInternalServerError)
	}
	return &channel.TaskSubmitResponse{UpstreamTaskID: result.ID, TaskData: data, ClientResponse: data}, nil
}

func (a *TaskAdaptor) FetchTask(baseURL, key string, task *model.Task, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), baseURL, key, task, proxy)
}

// FetchTaskWithContext 使用持久化的私有 ID 查询，并在通用轮询层保存响应前归一化结果。
func (*TaskAdaptor) FetchTaskWithContext(ctx context.Context, baseURL, key string, task *model.Task, proxy string) (*http.Response, error) {
	if task == nil || strings.TrimSpace(task.GetUpstreamTaskID()) == "" {
		return nil, fmt.Errorf("task identifier is missing")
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
		return nil, err
	}
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/tasks/"+url.PathEscape(task.GetUpstreamTaskID()), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	result, err := readTaskResponse(resp)
	if err != nil {
		return nil, err
	}
	if result.ID != task.GetUpstreamTaskID() {
		return nil, fmt.Errorf("upstream task identifier does not match the requested task")
	}
	normalized := taskResult{Status: result.Status, OutputFormat: result.OutputFormat}
	switch result.Status {
	case "processing":
		normalized.Status = "running"
	case "succeeded":
		if result.Output == nil || strings.TrimSpace(result.Output.VideoURL) == "" {
			return nil, fmt.Errorf("successful task response is missing output.video_url")
		}
		if result.Billing.UsageTokens == nil || *result.Billing.UsageTokens <= 0 || *result.Billing.UsageTokens > math.MaxInt32 {
			return nil, fmt.Errorf("successful task response is missing valid billing.usage_tokens")
		}
		tokens := int(*result.Billing.UsageTokens)
		normalized.Content = result.Output
		// usage_tokens 是文档定义的生成用量；本站计费仍使用冻结表达式，不使用 charged_cents。
		normalized.Usage = &dto.VolcArkVideoTaskUsage{CompletionTokens: tokens, TotalTokens: tokens}
	case "failed":
		normalized.Error = &dto.VolcArkVideoTaskRuntimeError{}
		// 失败结构未作统一承诺，只提取明确的 code/message，不透传 upstream_error 诊断。
		if err := common.Unmarshal(result.Error, normalized.Error); err != nil {
			normalized.Error = &dto.VolcArkVideoTaskRuntimeError{}
		}
		if normalized.Error.Message == "" {
			normalized.Error.Message = result.ErrorMessage
		}
		if normalized.Error.Message == "" {
			normalized.Error.Message = "Video generation failed."
		}
	}
	body, err := common.Marshal(normalized)
	if err != nil {
		return nil, err
	}
	resp.Body, resp.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	resp.Header.Del("Content-Length")
	return resp, nil
}

// readTaskResponse 同时约束提交、查询响应大小；查询 HTTP 错误不能被当成任务失败退款。
func readTaskResponse(resp *http.Response) (*upstreamTask, error) {
	if resp == nil || resp.Body == nil {
		return nil, fmt.Errorf("upstream task response is empty")
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("upstream task request returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTaskResponseSize+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxTaskResponseSize {
		return nil, fmt.Errorf("upstream task response exceeds %d bytes", maxTaskResponseSize)
	}
	var result upstreamTask
	if err := common.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("invalid upstream task response")
	}
	if strings.TrimSpace(result.ID) == "" || result.Type != "video" {
		return nil, fmt.Errorf("upstream response is missing a video task identifier")
	}
	switch result.Status {
	case "queued", "processing", "succeeded", "failed":
		return &result, nil
	default:
		return nil, fmt.Errorf("upstream task response is missing a recognized status")
	}
}

func (a *TaskAdaptor) ParseTaskResult(_ *model.Task, _ *http.Response, body []byte) (*relaycommon.TaskInfo, error) {
	var result taskResult
	if err := common.Unmarshal(body, &result); err != nil {
		return nil, err
	}
	switch result.Status {
	case "queued", "running", "succeeded", "failed":
		return a.request.ParseTaskResult(body)
	default:
		return nil, fmt.Errorf("task response is missing a recognized status")
	}
}

func (a *TaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	return a.request.ConvertToOpenAIVideo(task)
}

// TaskSubmitOutcomeUnknown 阻止受理结果不明时切换渠道重复生成、重复扣费。
func (*TaskAdaptor) TaskSubmitOutcomeUnknown(err *dto.TaskError) bool {
	if err == nil || err.LocalError {
		return false
	}
	switch err.Code {
	case "do_request_failed", "invalid_response", "read_response_body_failed":
		return true
	case "fail_to_fetch_task":
		return err.StatusCode < 400 || err.StatusCode == 408 || err.StatusCode >= 500
	default:
		return false
	}
}

func (*TaskAdaptor) MatchesTaskModel(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	return strings.HasPrefix(name, "dreamina-seedance-") || strings.HasPrefix(name, "doubao-seedance-")
}
func (*TaskAdaptor) GetModelList() []string { return []string{"dreamina-seedance-2-0-260128-max"} }
func (*TaskAdaptor) GetChannelName() string { return "Lumlum Seedance" }
