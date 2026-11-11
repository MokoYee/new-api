package mlsvnex

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	mlsvnexpkg "github.com/QuantumNous/new-api/pkg/mlsvnex"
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

// TaskAdaptor 直接实现原生任务接口，复用无客户端响应写入的请求转换和结果解析。
type TaskAdaptor struct {
	taskcommon.BaseBilling
	request   seedancebearer.TaskAdaptor
	profile   mlsvnexpkg.Profile
	configErr error
}

var _ channel.TaskAdaptor = (*TaskAdaptor)(nil)
var _ service.ContextTaskPollingAdaptor = (*TaskAdaptor)(nil)

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	if info == nil || info.ChannelMeta == nil {
		a.configErr = fmt.Errorf("channel metadata is required")
		return
	}
	a.profile, a.configErr = mlsvnexpkg.ResolveProfile(info.ChannelBaseUrl)
	a.request.Init(info)
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	if a.configErr != nil {
		return service.TaskErrorWrapperLocal(a.configErr, "invalid_channel_config", http.StatusInternalServerError)
	}
	if taskErr := a.request.ValidateRequestAndSetAction(c, info); taskErr != nil {
		return taskErr
	}
	if err := a.validateParameters(c); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	return nil
}

// PrepareBillingRequest 在预扣费之前核对版本上限，防止把 2.5 时长发到 2.0 渠道。
func (a *TaskAdaptor) PrepareBillingRequest(c *gin.Context, info *relaycommon.RelayInfo) error {
	if a.configErr != nil {
		return a.configErr
	}
	if err := a.request.PrepareBillingRequest(c, info); err != nil {
		return err
	}
	if info.UpstreamModelName != a.profile.Model {
		return fmt.Errorf("mapped model does not match the configured service; configure the channel model mapping")
	}
	return a.validateParameters(c)
}

func (a *TaskAdaptor) validateParameters(c *gin.Context) error {
	var request struct {
		Duration              *int    `json:"duration"`
		Resolution            *string `json:"resolution"`
		OutputFormat          *string `json:"output_format"`
		BitrateMode           *string `json:"bitrate_mode"`
		OmniReferenceTaskType *string `json:"omni_reference_task_type"`
	}
	if err := common.UnmarshalBodyReusable(c, &request); err != nil {
		return err
	}
	maxDuration := 15
	if a.profile.Is25 {
		maxDuration = 30
	}
	if request.Duration != nil && *request.Duration != -1 && (*request.Duration < 4 || *request.Duration > maxDuration) {
		return fmt.Errorf("duration must be -1 or between 4 and %d", maxDuration)
	}
	if request.Resolution != nil && *request.Resolution != "480p" && *request.Resolution != "720p" && *request.Resolution != "1080p" {
		return fmt.Errorf("resolution must be 480p, 720p, or 1080p")
	}
	if request.OutputFormat != nil {
		if !a.profile.Is25 || (*request.OutputFormat != "mp4" && *request.OutputFormat != "mov") {
			return fmt.Errorf("output_format requires Seedance 2.5 and must be mp4 or mov")
		}
	}
	if request.OmniReferenceTaskType != nil {
		if !a.profile.Is25 {
			return fmt.Errorf("omni_reference_task_type requires Seedance 2.5")
		}
		switch *request.OmniReferenceTaskType {
		case "auto", "reference", "edit", "extend":
		default:
			return fmt.Errorf("invalid omni_reference_task_type")
		}
	}
	// WARNING：两份文档均未声明 bitrate_mode，不能宣称支持并静默丢弃该参数。
	if request.BitrateMode != nil {
		return fmt.Errorf("bitrate_mode is not documented for this service")
	}
	return nil
}

func (a *TaskAdaptor) BuildRequestURL(*relaycommon.RelayInfo) (string, error) {
	if a.configErr != nil {
		return "", a.configErr
	}
	return a.profile.BaseURL + a.profile.SubmitPath, nil
}

func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, body)
}

func (a *TaskAdaptor) BuildRequestHeader(c *gin.Context, request *http.Request, info *relaycommon.RelayInfo) error {
	return a.request.BuildRequestHeader(c, request, info)
}

func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	return a.request.BuildRequestBody(c, info)
}

// ParseResponse 只构造平台任务响应，持久化完成后由统一任务层写入客户端。
func (*TaskAdaptor) ParseResponse(_ *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*channel.TaskSubmitResponse, *dto.TaskError) {
	if resp == nil || resp.Body == nil {
		return nil, service.TaskErrorWrapper(fmt.Errorf("upstream task response is empty"), "invalid_response", http.StatusBadGateway)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxTaskResponseSize+1))
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusBadGateway)
	}
	if len(body) > maxTaskResponseSize {
		return nil, service.TaskErrorWrapper(fmt.Errorf("upstream task response exceeds %d bytes", maxTaskResponseSize), "invalid_response", http.StatusBadGateway)
	}
	var result struct {
		ID string `json:"id"`
	}
	if common.Unmarshal(body, &result) != nil || strings.TrimSpace(result.ID) == "" {
		return nil, service.TaskErrorWrapper(fmt.Errorf("upstream task response is missing a valid id"), "invalid_response", http.StatusBadGateway)
	}
	if info.TaskRelayInfo != nil {
		for _, name := range []string{"X-Oneapi-Request-Id", "X-Request-Id", "Request-Id"} {
			if requestID := strings.TrimSpace(resp.Header.Get(name)); requestID != "" {
				info.UpstreamRequestID = requestID
				break
			}
		}
	}
	video := kitdto.NewOpenAIVideo()
	video.ID, video.TaskID = info.PublicTaskID, info.PublicTaskID
	video.Model = info.OriginModelName
	video.CreatedAt = time.Now().Unix()
	taskData, err := common.Marshal(video)
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "marshal_task_response_failed", http.StatusInternalServerError)
	}
	return &channel.TaskSubmitResponse{UpstreamTaskID: strings.TrimSpace(result.ID), TaskData: taskData, ClientResponse: taskData}, nil
}

func (a *TaskAdaptor) FetchTask(baseURL, key string, task *model.Task, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), baseURL, key, task, proxy)
}

// FetchTaskWithContext 直接按持久化渠道地址选路径，不依赖提交实例或当前模型映射。
func (*TaskAdaptor) FetchTaskWithContext(ctx context.Context, baseURL, key string, task *model.Task, proxy string) (*http.Response, error) {
	if task == nil || strings.TrimSpace(task.GetUpstreamTaskID()) == "" {
		return nil, fmt.Errorf("task identifier is missing")
	}
	profile, err := mlsvnexpkg.ResolveProfile(baseURL)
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
	target := profile.BaseURL + profile.FetchPath + "/" + url.PathEscape(strings.TrimSpace(task.GetUpstreamTaskID()))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	response, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		// WARNING：查询异常尚不能证明任务终态，不能据此退款或重新提交付费任务。
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxTaskResponseSize))
		_ = response.Body.Close()
		return nil, fmt.Errorf("upstream task query returned HTTP %d", response.StatusCode)
	}
	return response, nil
}

func (a *TaskAdaptor) ParseTaskResult(_ *model.Task, _ *http.Response, body []byte) (*relaycommon.TaskInfo, error) {
	var result struct {
		Status string `json:"status"`
	}
	if err := common.Unmarshal(body, &result); err != nil {
		return nil, err
	}
	switch result.Status {
	case "queued", "running", "succeeded", "failed", "cancelled", "expired":
		return a.request.ParseTaskResult(body)
	default:
		return nil, fmt.Errorf("upstream task response is missing a recognized status")
	}
}

func (a *TaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	return a.request.ConvertToOpenAIVideo(task)
}

// TaskSubmitOutcomeUnknown 禁止网络异常、残缺成功体和 5xx 触发重复付费提交。
func (*TaskAdaptor) TaskSubmitOutcomeUnknown(taskErr *dto.TaskError) bool {
	if taskErr == nil || taskErr.LocalError {
		return false
	}
	switch taskErr.Code {
	case "do_request_failed", "invalid_response", "read_response_body_failed":
		return true
	case "fail_to_fetch_task":
		return taskErr.StatusCode < 400 || taskErr.StatusCode == 408 || taskErr.StatusCode >= 500
	default:
		return false
	}
}

func (*TaskAdaptor) MatchesTaskModel(name string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), "doubao-seedance-")
}
func (*TaskAdaptor) GetModelList() []string {
	return []string{"doubao-seedance-2-0", "doubao-seedance-2-5"}
}
func (*TaskAdaptor) GetChannelName() string { return "MLSLabs Seedance" }
