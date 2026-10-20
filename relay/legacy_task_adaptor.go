package relay

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"

	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// legacyTaskAdaptorBridge 将旧版 Go 任务适配器接入官方 rc.36 的只解析契约。
// 兼容逻辑集中在这里，避免在每个渠道适配器中同时维护两套方法签名。
type legacyTaskAdaptorBridge struct {
	legacy relaychannel.LegacyTaskAdaptor
}

type legacyContextTaskAdaptor interface {
	FetchTaskWithContext(ctx context.Context, baseURL, key string, body map[string]any, proxy string) (*http.Response, error)
}

func newLegacyTaskAdaptorBridge(legacy relaychannel.LegacyTaskAdaptor) relaychannel.TaskAdaptor {
	if legacy == nil {
		return nil
	}
	return &legacyTaskAdaptorBridge{legacy: legacy}
}

func (a *legacyTaskAdaptorBridge) Init(info *relaycommon.RelayInfo) {
	a.legacy.Init(info)
}

func (a *legacyTaskAdaptorBridge) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *taskdto.TaskError {
	return a.legacy.ValidateRequestAndSetAction(c, info)
}

func (a *legacyTaskAdaptorBridge) EstimateBilling(c *gin.Context, info *relaycommon.RelayInfo) map[string]float64 {
	return a.legacy.EstimateBilling(c, info)
}

func (a *legacyTaskAdaptorBridge) AdjustBillingOnSubmit(info *relaycommon.RelayInfo, taskData []byte) map[string]float64 {
	return a.legacy.AdjustBillingOnSubmit(info, taskData)
}

func (a *legacyTaskAdaptorBridge) AdjustBillingOnComplete(task *model.Task, taskResult *relaycommon.TaskInfo) int {
	return a.legacy.AdjustBillingOnComplete(task, taskResult)
}

func (a *legacyTaskAdaptorBridge) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	return a.legacy.BuildRequestURL(info)
}

func (a *legacyTaskAdaptorBridge) BuildRequestHeader(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	return a.legacy.BuildRequestHeader(c, req, info)
}

func (a *legacyTaskAdaptorBridge) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	return a.legacy.BuildRequestBody(c, info)
}

func (a *legacyTaskAdaptorBridge) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return a.legacy.DoRequest(c, info, requestBody)
}

// ParseResponse 捕获旧适配器的响应写入，延后到任务持久化完成后再由控制器输出。
func (a *legacyTaskAdaptorBridge) ParseResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*relaychannel.TaskSubmitResponse, *taskdto.TaskError) {
	if c == nil || resp == nil {
		return nil, service.TaskErrorWrapperLocal(errors.New("legacy task response context is missing"), "invalid_response", http.StatusBadGateway)
	}
	captured := &legacyTaskResponseWriter{
		header: http.Header{},
		status: http.StatusOK,
		size:   -1,
	}
	clone := *c
	clone.Writer = captured
	taskID, taskData, taskErr := a.legacy.DoResponse(&clone, resp, info)
	if taskErr != nil {
		return nil, taskErr
	}
	if taskID == "" {
		return nil, service.TaskErrorWrapperLocal(errors.New("task identifier is empty"), "invalid_response", http.StatusBadGateway)
	}
	clientResponse := captured.body.Bytes()
	if len(clientResponse) == 0 {
		clientResponse = nil
	}
	return &relaychannel.TaskSubmitResponse{
		UpstreamTaskID: taskID,
		TaskData:       taskData,
		ClientResponse: append([]byte(nil), clientResponse...),
	}, nil
}

func (a *legacyTaskAdaptorBridge) GetModelList() []string {
	return a.legacy.GetModelList()
}

func (a *legacyTaskAdaptorBridge) GetChannelName() string {
	return a.legacy.GetChannelName()
}

func (a *legacyTaskAdaptorBridge) FetchTask(baseURL, key string, task *model.Task, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), baseURL, key, task, proxy)
}

func (a *legacyTaskAdaptorBridge) FetchTaskWithContext(ctx context.Context, baseURL, key string, task *model.Task, proxy string) (*http.Response, error) {
	if task == nil {
		return nil, errors.New("task is missing")
	}
	body := map[string]any{
		"task_id": task.GetUpstreamTaskID(),
		"action":  task.Action,
	}
	if task.Properties.OriginModelName != "" {
		body["model"] = task.Properties.OriginModelName
	}
	if contextAdaptor, ok := a.legacy.(legacyContextTaskAdaptor); ok {
		return contextAdaptor.FetchTaskWithContext(ctx, baseURL, key, body, proxy)
	}
	return a.legacy.FetchTask(baseURL, key, body, proxy)
}

func (a *legacyTaskAdaptorBridge) FetchBatchTask(baseURL, key string, upstreamTaskIDs []string, proxy string) (*http.Response, error) {
	return a.legacy.FetchTask(baseURL, key, map[string]any{"ids": upstreamTaskIDs}, proxy)
}

func (a *legacyTaskAdaptorBridge) ParseTaskResult(task *model.Task, _ *http.Response, respBody []byte) (*relaycommon.TaskInfo, error) {
	return a.legacy.ParseTaskResult(respBody)
}

func (a *legacyTaskAdaptorBridge) ParseTaskResultForTask(respBody []byte, task *model.Task) (*relaycommon.TaskInfo, error) {
	if parser, ok := a.legacy.(interface {
		ParseTaskResultForTask([]byte, *model.Task) (*relaycommon.TaskInfo, error)
	}); ok {
		return parser.ParseTaskResultForTask(respBody, task)
	}
	return a.legacy.ParseTaskResult(respBody)
}

// 以下是定制适配器已有的可选能力转发。桥始终实现这些方法，但没有对应能力时
// 返回空结果，统一编排仍按原来的默认语义处理。
func (a *legacyTaskAdaptorBridge) PrepareBillingRequest(c *gin.Context, info *relaycommon.RelayInfo) error {
	if preparer, ok := a.legacy.(relaychannel.TaskBillingRequestPreparer); ok {
		return preparer.PrepareBillingRequest(c, info)
	}
	return nil
}

func (a *legacyTaskAdaptorBridge) MatchesTaskModel(modelName string) bool {
	if matcher, ok := a.legacy.(relaychannel.TaskModelMatcher); ok {
		return matcher.MatchesTaskModel(modelName)
	}
	return false
}

func (a *legacyTaskAdaptorBridge) ConfirmedMissingVideoAssetBindings(taskErr *taskdto.TaskError, bindings map[string]string) map[string]string {
	if classifier, ok := a.legacy.(relaychannel.VideoAssetErrorClassifier); ok {
		return classifier.ConfirmedMissingVideoAssetBindings(taskErr, bindings)
	}
	return nil
}

func (a *legacyTaskAdaptorBridge) RequiresVideoAssetLookup(taskErr *taskdto.TaskError) bool {
	if classifier, ok := a.legacy.(relaychannel.VideoAssetErrorLookupClassifier); ok {
		return classifier.RequiresVideoAssetLookup(taskErr)
	}
	return false
}

func (a *legacyTaskAdaptorBridge) TaskSubmitOutcomeUnknown(taskErr *taskdto.TaskError) bool {
	if classifier, ok := a.legacy.(relaychannel.TaskSubmitOutcomeClassifier); ok {
		return classifier.TaskSubmitOutcomeUnknown(taskErr)
	}
	return false
}

func (a *legacyTaskAdaptorBridge) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	if converter, ok := a.legacy.(relaychannel.OpenAIVideoConverter); ok {
		return converter.ConvertToOpenAIVideo(task)
	}
	return nil, errors.New("legacy adaptor does not support OpenAI video conversion")
}

func (a *legacyTaskAdaptorBridge) ExtractUsageFacts(c *gin.Context, info *relaycommon.RelayInfo) map[string]any {
	if provider, ok := a.legacy.(relaychannel.TaskUsageFactsProvider); ok {
		return provider.ExtractUsageFacts(c, info)
	}
	return nil
}

func (a *legacyTaskAdaptorBridge) EstimateBillingValidated(c *gin.Context, info *relaycommon.RelayInfo) (map[string]float64, error) {
	if provider, ok := a.legacy.(relaychannel.TaskValidatedBillingProvider); ok {
		return provider.EstimateBillingValidated(c, info)
	}
	return a.EstimateBilling(c, info), nil
}

func (a *legacyTaskAdaptorBridge) ExtractUsageFactsValidated(c *gin.Context, info *relaycommon.RelayInfo) (map[string]any, error) {
	if provider, ok := a.legacy.(relaychannel.TaskValidatedUsageFactsProvider); ok {
		return provider.ExtractUsageFactsValidated(c, info)
	}
	return a.ExtractUsageFacts(c, info), nil
}

type legacyTaskResponseWriter struct {
	header http.Header
	status int
	size   int
	body   bytes.Buffer
}

func (w *legacyTaskResponseWriter) Header() http.Header { return w.header }

func (w *legacyTaskResponseWriter) WriteHeader(code int) {
	if code > 0 && !w.Written() {
		w.status = code
	}
}

func (w *legacyTaskResponseWriter) WriteHeaderNow() {
	if !w.Written() {
		w.size = 0
	}
}

func (w *legacyTaskResponseWriter) Write(data []byte) (int, error) {
	w.WriteHeaderNow()
	n, err := w.body.Write(data)
	w.size += n
	return n, err
}

func (w *legacyTaskResponseWriter) WriteString(data string) (int, error) {
	return w.Write([]byte(data))
}

func (w *legacyTaskResponseWriter) Status() int         { return w.status }
func (w *legacyTaskResponseWriter) Size() int           { return w.size }
func (w *legacyTaskResponseWriter) Written() bool       { return w.size >= 0 }
func (w *legacyTaskResponseWriter) Flush()              { w.WriteHeaderNow() }
func (w *legacyTaskResponseWriter) Pusher() http.Pusher { return nil }

func (w *legacyTaskResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, errors.New("legacy task response does not support hijacking")
}

func (w *legacyTaskResponseWriter) CloseNotify() <-chan bool {
	return make(chan bool)
}

var _ relaychannel.TaskAdaptor = (*legacyTaskAdaptorBridge)(nil)
var _ relaychannel.TaskRequestAdaptor = (*legacyTaskAdaptorBridge)(nil)
var _ service.TaskPollingAdaptor = (*legacyTaskAdaptorBridge)(nil)
