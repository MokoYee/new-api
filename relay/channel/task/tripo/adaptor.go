package tripo

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	protocol "github.com/QuantumNous/new-api/pkg/tripo"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// TaskAdaptor 仅实现 Tripo v3 的传输和协议转换，任务持久化、预扣、结算及退款由宿主负责。
// 官方 SDK 的生成接口同样是 Bearer JSON HTTP，本实现不引入或内嵌 SDK。
type TaskAdaptor struct {
	taskcommon.BaseBilling
	baseURL string
	apiKey  string
	path    string
	request Request
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	a.baseURL = strings.TrimRight(info.ChannelBaseUrl, "/")
	a.apiKey = info.ApiKey
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *taskdto.TaskError {
	a.path = c.Request.URL.Path
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	body, err := storage.Bytes()
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	a.request = Request{}
	if err = common.DecodeJsonStrict(bytes.NewReader(body), &a.request); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	if info.UpstreamModelName != "" {
		a.request.Model = info.UpstreamModelName
	}
	if a.path == protocol.ImageToSplatPath && a.request.Model == "" {
		a.request.Model = protocol.SplatModel
	}
	if err = a.request.validate(a.path); err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	base, parseErr := url.Parse(a.baseURL)
	if parseErr != nil || !onlineURL(a.baseURL) || base.RawQuery != "" || base.ForceQuery || a.apiKey == "" {
		return service.TaskErrorWrapperLocal(fmt.Errorf("Tripo channel URL and API key are required"), "invalid_channel_config", http.StatusBadRequest)
	}
	info.Action = strings.ReplaceAll(strings.TrimPrefix(a.path, "/v3/generation/"), "-", "_")
	// 多密钥渠道必须保留实际受理任务的密钥，避免轮询被轮换到另一个上游账户。
	info.PollingKey = a.apiKey
	return nil
}

func (a *TaskAdaptor) ExtractUsageFacts(_ *gin.Context, info *relaycommon.RelayInfo) map[string]any {
	return a.request.billingFacts(a.path, info.Action)
}

func (a *TaskAdaptor) BuildRequestURL(_ *relaycommon.RelayInfo) (string, error) {
	return a.baseURL + a.path, nil
}
func (a *TaskAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return nil
}
func (a *TaskAdaptor) BuildRequestBody(_ *gin.Context, _ *relaycommon.RelayInfo) (io.Reader, error) {
	request := a.request
	if a.path == protocol.ImageToSplatPath {
		request.Model = ""
	}
	body, err := common.Marshal(request)
	return bytes.NewReader(body), err
}
func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, body)
}

// Response 使用显式 code 指针，缺失 code 不能被当作默认值 0 的成功响应。
type Response struct {
	Code *int     `json:"code"`
	Data TaskData `json:"data"`
}

type TaskData struct {
	TaskID       string  `json:"task_id"`
	Type         string  `json:"type,omitempty"`
	Status       string  `json:"status,omitempty"`
	Progress     int     `json:"progress"`
	Output       *Output `json:"output,omitempty"`
	CreatedAt    string  `json:"created_at,omitempty"`
	CompletedAt  string  `json:"completed_at,omitempty"`
	ErrorCode    *int    `json:"error_code,omitempty"`
	ErrorMessage string  `json:"error_message,omitempty"`
}

type Output struct {
	ModelURL          string `json:"model_url,omitempty"`
	RenderedImageURL  string `json:"rendered_image_url,omitempty"`
	GeneratedImageURL string `json:"generated_image_url,omitempty"`
}

func (a *TaskAdaptor) ParseResponse(_ *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*channel.TaskSubmitResponse, *taskdto.TaskError) {
	if resp == nil || resp.Body == nil {
		return nil, service.TaskErrorWrapper(fmt.Errorf("empty Tripo submission response"), "tripo_submit_unknown", http.StatusBadGateway)
	}
	var response Response
	if err := common.DecodeJson(resp.Body, &response); err != nil || response.Code == nil {
		return nil, service.TaskErrorWrapper(fmt.Errorf("invalid Tripo submission response"), "tripo_submit_unknown", http.StatusBadGateway)
	}
	if *response.Code != 0 {
		return nil, service.TaskErrorWrapper(fmt.Errorf("Tripo rejected generation (code %d)", *response.Code), "tripo_rejected", http.StatusBadRequest)
	}
	if strings.TrimSpace(response.Data.TaskID) == "" {
		return nil, service.TaskErrorWrapper(fmt.Errorf("Tripo response missing task_id"), "tripo_submit_unknown", http.StatusBadGateway)
	}
	// 仅持久化公开安全的初始快照，上游 ID 由统一控制器保存到 PrivateData。
	data, err := common.Marshal(struct {
		Code int      `json:"code"`
		Data TaskData `json:"data"`
	}{Data: TaskData{TaskID: info.PublicTaskID, Type: info.Action, Status: "queued"}})
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "tripo_submit_unknown", http.StatusBadGateway)
	}
	client, err := common.Marshal(struct {
		Code int `json:"code"`
		Data struct {
			TaskID string `json:"task_id"`
		} `json:"data"`
	}{Data: struct {
		TaskID string `json:"task_id"`
	}{info.PublicTaskID}})
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "tripo_submit_unknown", http.StatusBadGateway)
	}
	return &channel.TaskSubmitResponse{UpstreamTaskID: response.Data.TaskID, TaskData: data, ClientResponse: client}, nil
}

// TaskSubmitOutcomeUnknown 阻止在受理状态不明时跨渠道/密钥重放生成请求。
func (*TaskAdaptor) TaskSubmitOutcomeUnknown(err *taskdto.TaskError) bool {
	if err == nil {
		return false
	}
	return err.Code == "do_request_failed" || err.Code == "tripo_submit_unknown" || (err.Code == "fail_to_fetch_task" && (err.StatusCode >= 500 || err.StatusCode < 400 || err.StatusCode == 408))
}

func (*TaskAdaptor) GetModelList() []string { return protocol.Models() }
func (*TaskAdaptor) GetChannelName() string { return "tripo" }

func (*TaskAdaptor) FetchTask(baseURL, key string, task *model.Task, proxy string) (*http.Response, error) {
	if task == nil || task.GetUpstreamTaskID() == "" {
		return nil, fmt.Errorf("missing task binding")
	}
	req, err := http.NewRequest(http.MethodGet, strings.TrimRight(baseURL, "/")+"/v3/tasks/"+url.PathEscape(task.GetUpstreamTaskID()), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, err
	}
	// 查询复用代理及连接池，但不允许重定向携带凭证进入第三方主机。
	bounded := *client
	bounded.Timeout = 30 * time.Second
	bounded.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	return bounded.Do(req)
}

func (*TaskAdaptor) ParseTaskResult(task *model.Task, resp *http.Response, body []byte) (*relaycommon.TaskInfo, error) {
	if task == nil || resp == nil || resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Tripo query failed")
	}
	var response Response
	if err := common.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("invalid Tripo task response: %w", err)
	}
	if response.Code == nil || *response.Code != 0 || response.Data.TaskID != task.GetUpstreamTaskID() {
		return nil, fmt.Errorf("Tripo query rejected or task binding mismatch")
	}
	data := response.Data
	result := &relaycommon.TaskInfo{TaskID: task.TaskID, Progress: strconv.Itoa(min(100, max(0, data.Progress))) + "%"}
	switch data.Status {
	case "queued":
		result.Status = model.TaskStatusQueued
	case "running":
		result.Status = model.TaskStatusInProgress
	case "success":
		if data.Output == nil || !onlineURL(data.Output.ModelURL) {
			return nil, fmt.Errorf("successful Tripo task missing model URL")
		}
		result.Status = model.TaskStatusSuccess
		result.Progress = "100%"
		result.Url = data.Output.ModelURL
		// 成功交付一个模型，按创建时冻结的平台美元报价结算。
		result.UsageFacts = map[string]any{"generation_count": float64(1)}
	case "failed", "banned", "expired", "cancelled":
		result.Status = model.TaskStatusFailure
		result.Progress = "100%"
		result.Reason = "Tripo generation " + data.Status
	default:
		return nil, fmt.Errorf("unrecognized Tripo task status")
	}
	return result, nil
}

// PublicTaskResponse 从安全字段重建原生响应，不返回 input、上游 ID、凭证或原始错误。
func PublicTaskResponse(task *model.Task) ([]byte, error) {
	if task == nil {
		return nil, fmt.Errorf("missing Tripo task")
	}
	var stored Response
	if len(task.Data) > 0 {
		if err := common.Unmarshal(task.Data, &stored); err != nil {
			return nil, fmt.Errorf("invalid stored Tripo task: %w", err)
		}
	}
	data := stored.Data
	// 本地排队和超时失败也需要满足公开协议的时间字段，原始诊断不向客户端透出。
	if data.CreatedAt == "" && task.SubmitTime > 0 {
		data.CreatedAt = time.Unix(task.SubmitTime, 0).UTC().Format(time.RFC3339)
	}
	if data.CompletedAt == "" && task.FinishTime > 0 {
		data.CompletedAt = time.Unix(task.FinishTime, 0).UTC().Format(time.RFC3339)
	}
	data.ErrorMessage = ""
	data.Progress = min(100, max(0, data.Progress))
	if data.Output != nil {
		output := *data.Output
		data.Output = &output
		if !onlineURL(output.ModelURL) {
			data.Output.ModelURL = ""
		}
		if !onlineURL(output.RenderedImageURL) {
			data.Output.RenderedImageURL = ""
		}
		if !onlineURL(output.GeneratedImageURL) {
			data.Output.GeneratedImageURL = ""
		}
	}
	data.TaskID = task.TaskID
	data.Type = task.Action
	switch task.Status {
	case model.TaskStatusSuccess:
		data.Status = "success"
		data.Progress = 100
	case model.TaskStatusFailure:
		if data.Status != "banned" && data.Status != "expired" && data.Status != "cancelled" {
			data.Status = "failed"
		}
		data.Progress = 100
		data.Output = nil
		data.ErrorMessage = "Tripo generation " + data.Status
	case model.TaskStatusInProgress:
		data.Status = "running"
	default:
		data.Status = "queued"
	}
	if task.Status != model.TaskStatusFailure {
		data.ErrorCode = nil
	}
	if task.Status != model.TaskStatusSuccess {
		data.Output = nil
	}
	code := 0
	return common.Marshal(Response{Code: &code, Data: data})
}

var _ channel.TaskAdaptor = (*TaskAdaptor)(nil)
var _ channel.TaskUsageFactsProvider = (*TaskAdaptor)(nil)
var _ channel.TaskSubmitOutcomeClassifier = (*TaskAdaptor)(nil)
var _ channel.TaskUsageBillingContract = (*TaskAdaptor)(nil)

func (*TaskAdaptor) TaskUsageSchema() map[string]jsplugin.UsageFieldSchema {
	return protocol.UsageSchema()
}
