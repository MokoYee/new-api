package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/MoeForge/moego/ojson"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/samber/lo"
	"github.com/tidwall/gjson"
)

// TaskPollingAdaptor 定义轮询所需的最小适配器接口，避免 service -> relay 的循环依赖
type TaskPollingAdaptor interface {
	Init(info *relaycommon.RelayInfo)
	FetchTask(baseURL string, key string, task *model.Task, proxy string) (*http.Response, error)
	ParseTaskResult(task *model.Task, resp *http.Response, body []byte) (*relaycommon.TaskInfo, error)
	// AdjustBillingOnComplete 在任务到达终态（成功/失败）时由轮询循环调用。
	// 返回正数触发差额结算（补扣/退还），返回 0 保持预扣费金额不变。
	AdjustBillingOnComplete(task *model.Task, taskResult *relaycommon.TaskInfo) int
}

// ContextTaskPollingAdaptor 是可选扩展，用于让适配器在轮询租约或查询超时
// 时取消正在进行的上游请求；未实现的历史适配器继续兼容旧接口。
type ContextTaskPollingAdaptor interface {
	TaskPollingAdaptor
	FetchTaskWithContext(ctx context.Context, baseURL string, key string, task *model.Task, proxy string) (*http.Response, error)
}

// BatchTaskPollingAdaptor is an optional plugin polling capability. Legacy Go
// video adapters continue to use the per-task polling methods above.
type BatchTaskPollingAdaptor interface {
	TaskPollingAdaptor
	FetchMode() string
	FetchBatchTasks(baseURL, key string, tasks []*model.Task, proxy string) (*http.Response, error)
	ParseBatchResult(tasks []*model.Task, resp *http.Response, body []byte) (map[string]*BatchTaskResult, error)
}

type BatchTaskResult struct {
	TaskInfo   relaycommon.TaskInfo
	Action     string
	SubmitTime int64
	StartTime  int64
	FinishTime int64
	Data       any
}

const (
	pollClassOtherClient  = "other_client"
	pollClassNotFound     = "not_found"
	pollClassAuth         = "auth"
	pollClassTransient    = "transient"
	pollClassUnrecognized = "unrecognized"
	pollClassHookError    = "hook_error"
	pollClassTransport    = "transport_error"
)

// LegacyBatchTaskPollingAdaptor is kept for the original Suno batch endpoint.
// It is implemented only by the compatibility bridge and does not alter the
// per-task polling contract used by video adapters.
type LegacyBatchTaskPollingAdaptor interface {
	FetchBatchTask(baseURL, key string, upstreamTaskIDs []string, proxy string) (*http.Response, error)
}

// taskAwarePollingResultParser 允许适配器依据任务创建时冻结的模型信息解析上游结果。
// 仅协议版本之间存在不同结果边界时实现，其他适配器继续使用 ParseTaskResult。
type taskAwarePollingResultParser interface {
	ParseTaskResultForTask(body []byte, task *model.Task) (*relaycommon.TaskInfo, error)
}

// GetTaskAdaptorFunc 由 main 包注入，用于获取指定平台的任务适配器。
// 打破 service -> relay -> relay/channel -> service 的循环依赖。
var GetTaskAdaptorFunc func(platform constant.TaskPlatform) TaskPollingAdaptor

// ReportTaskFunc 保留请求插件的终态回调契约。
var ReportTaskFunc func(task *model.Task)

func reportFinalTask(task *model.Task) {
	if task == nil || ReportTaskFunc == nil || task.PrivateData.RequestPlugins == nil {
		return
	}
	ReportTaskFunc(task)
}

func reportFailedTasks(tasks []*model.Task, reason string) {
	now := time.Now().Unix()
	for _, task := range tasks {
		if task == nil || task.PrivateData.RequestPlugins == nil {
			continue
		}
		task.Status, task.Progress, task.FailReason = model.TaskStatusFailure, "100%", reason
		if task.FinishTime == 0 {
			task.FinishTime = now
		}
		reportFinalTask(task)
	}
}

// TaskCallbackPayloadBuilder 将内部任务转换为 Ark 公共回调报文。
// 由 main 注入 relay 层实现，避免 service 与 relay 形成循环依赖。
type TaskCallbackPayloadBuilder func(task *model.Task) (status string, payload []byte, err error)

// BuildTaskCallbackPayloadFunc 在服务启动时由 main 注入。
var BuildTaskCallbackPayloadFunc TaskCallbackPayloadBuilder

const taskCallbackTimeout = 5 * time.Second

// DispatchTaskCallback 异步投递一个任务当前状态的 Ark 回调。
// 任务状态已经由调用方持久化后才应调用本函数；投递失败最多重试三次，
// 不阻塞客户端请求或主轮询循环。
func DispatchTaskCallback(ctx context.Context, task *model.Task) {
	if task == nil || task.ID <= 0 || strings.TrimSpace(task.CallbackURL) == "" || BuildTaskCallbackPayloadFunc == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	callbackContext := context.WithoutCancel(ctx)
	taskSnapshot := *task
	taskSnapshot.Data = append([]byte(nil), task.Data...)
	gopool.Go(func() {
		deliverTaskCallback(callbackContext, &taskSnapshot)
	})
}

func deliverTaskCallback(ctx context.Context, task *model.Task) {
	status, payload, err := BuildTaskCallbackPayloadFunc(task)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("task callback payload build failed task_id=%q error=%q", task.TaskID, err.Error()))
		return
	}
	status = strings.TrimSpace(status)
	if status == "" || len(payload) == 0 {
		logger.LogWarn(ctx, fmt.Sprintf("task callback payload invalid task_id=%q status=%q", task.TaskID, status))
		return
	}

	attempt, claimed, err := model.StartTaskCallbackAttempt(task.ID, status, time.Now().Unix())
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("task callback claim failed task_id=%q status=%q error=%q", task.TaskID, status, err.Error()))
		return
	}
	for claimed {
		deliverErr := postTaskCallback(attempt.CallbackURL, payload)
		if completeErr := model.CompleteTaskCallbackAttempt(task.ID, status, attempt.Attempt, deliverErr == nil); completeErr != nil {
			logger.LogWarn(ctx, fmt.Sprintf("task callback state update failed task_id=%q status=%q attempt=%d error=%q", task.TaskID, status, attempt.Attempt, completeErr.Error()))
		}
		if deliverErr == nil {
			logger.LogInfo(ctx, fmt.Sprintf("task callback delivered task_id=%q status=%q attempt=%d target=%q", task.TaskID, status, attempt.Attempt, strings.TrimSpace(attempt.CallbackURL)))
			return
		}
		logger.LogWarn(ctx, fmt.Sprintf("task callback delivery failed task_id=%q status=%q attempt=%d error=%q", task.TaskID, status, attempt.Attempt, deliverErr.Error()))
		if attempt.Attempt >= model.TaskCallbackMaxAttempts {
			return
		}
		attempt, claimed, err = model.RetryTaskCallbackAttempt(task.ID, status, time.Now().Unix())
		if err != nil {
			logger.LogWarn(ctx, fmt.Sprintf("task callback retry claim failed task_id=%q status=%q error=%q", task.TaskID, status, err.Error()))
			return
		}
	}
}

func postTaskCallback(callbackURL string, payload []byte) error {
	normalizedURL, err := NormalizeVideoTaskCallbackURL(callbackURL)
	if err != nil {
		return fmt.Errorf("invalid callback target: %w", err)
	}
	requestContext, cancel := context.WithTimeout(context.Background(), taskCallbackTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(requestContext, http.MethodPost, normalizedURL, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("create callback request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	client := GetSSRFProtectedHTTPClient()
	if client == nil {
		return fmt.Errorf("callback HTTP client is unavailable")
	}
	response, err := client.Do(req)
	if err != nil {
		return err
	}
	if response == nil {
		return fmt.Errorf("callback returned an empty response")
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("callback returned HTTP %d", response.StatusCode)
	}
	return nil
}

func retryPendingTaskCallbacks(ctx context.Context) {
	for _, task := range model.GetPendingTaskCallbacks(time.Now().Unix(), 100) {
		DispatchTaskCallback(ctx, task)
	}
}

// sweepTimedOutTasks 在主轮询之前独立清理超时任务。
// 每次最多处理 100 条，剩余的下个周期继续处理。
// 使用 per-task CAS (UpdateWithStatus) 防止覆盖被正常轮询已推进的任务。
func sweepTimedOutTasks(ctx context.Context) {
	if constant.TaskTimeoutMinutes <= 0 {
		return
	}
	cutoff := time.Now().Unix() - int64(constant.TaskTimeoutMinutes)*60
	tasks := model.GetTimedOutUnfinishedTasks(cutoff, 100)
	if len(tasks) == 0 {
		return
	}

	reason := "Task timed out"
	legacyReason := "Task timed out (a task left by the old system is not refunded; contact the administrator)"
	now := time.Now().Unix()
	timedOutCount := 0

	for _, task := range tasks {
		isLegacy := task.SubmitTime > 0 && task.SubmitTime < model.TaskRefundLegacyCutoff

		oldStatus := task.Status
		task.Status = model.TaskStatusFailure
		task.Progress = "100%"
		task.FinishTime = now
		if isLegacy {
			task.FailReason = legacyReason
			// 旧系统任务明确不退款，随终态 CAS 一并清掉 quota，
			// 避免留下可再次退款的计费状态。
			task.Quota = 0
		} else {
			task.FailReason = reason
		}

		won, err := task.UpdateWithStatus(oldStatus)
		if err != nil {
			logger.LogError(ctx, common.LogText("sweepTimedOutTasks CAS update error for task %s: %v", task.TaskID, err))
			continue
		}
		if !won {
			logger.LogInfo(ctx, common.LogText("sweepTimedOutTasks: task %s already transitioned, skip", task.TaskID))
			continue
		}
		timedOutCount++
		if !isLegacy && (task.Quota != 0 || taskNeedsBillingSettlement(task)) {
			RefundTaskQuota(ctx, task, reason)
		} else if err := model.UpsertSeedanceTaskLog(task); err != nil {
			logger.LogWarn(ctx, fmt.Sprintf("upsert Seedance task log after timeout for %s failed: %v", task.TaskID, err))
		}
		reportFinalTask(task)
		DispatchTaskCallback(ctx, task)
	}

	if timedOutCount > 0 {
		logger.LogInfo(ctx, common.LogText("sweepTimedOutTasks: timed out %d tasks", timedOutCount))
	}
}

// TaskPollSummary is the result recorded on an async_task_poll system task row,
// summarizing one polling pass.
type TaskPollSummary struct {
	UnfinishedTasks  int `json:"unfinished_tasks"`
	PlatformsScanned int `json:"platforms_scanned"`
	NullTasksFailed  int `json:"null_tasks_failed"`
}

// RunTaskPollingOnce performs one async-task (Suno/video) polling pass
// synchronously. It honors ctx cancellation (the system-task runner cancels it
// when the lease is lost) and, when report is non-nil, reports progress as
// (processedPlatforms, totalPlatforms). It returns immediately if the task
// adaptor factory has not been wired yet, to avoid a nil call during startup.
func RunTaskPollingOnce(ctx context.Context, report func(processed, total int)) TaskPollSummary {
	summary := TaskPollSummary{}
	if GetTaskAdaptorFunc == nil {
		return summary
	}
	if ctx == nil {
		ctx = context.Background()
	}

	common.SysLog(common.LogText("task progress polling started"))
	sweepTimedOutTasks(ctx)
	retryPendingTaskCallbacks(ctx)
	allTasks := model.GetAllUnFinishSyncTasks(constant.TaskQueryLimit)
	summary.UnfinishedTasks = len(allTasks)
	platformTask := make(map[constant.TaskPlatform][]*model.Task)
	for _, t := range allTasks {
		platformTask[t.Platform] = append(platformTask[t.Platform], t)
	}

	totalPlatforms := len(platformTask)
	// 进度回调只由当前 goroutine 调用，避免并行平台破坏其节流状态。
	completed := make(chan struct{}, totalPlatforms)
	startedPlatforms := 0
	if report != nil {
		report(0, totalPlatforms)
	}
	for platform, tasks := range platformTask {
		if ctx.Err() != nil {
			break
		}
		if len(tasks) == 0 {
			continue
		}
		summary.PlatformsScanned++
		startedPlatforms++
		taskChannelM := make(map[int][]string)
		taskM := make(map[string]*model.Task)
		nullTaskIds := make([]int64, 0)
		var nullTasks []*model.Task
		for _, task := range tasks {
			upstreamID := task.GetUpstreamTaskID()
			if upstreamID == "" {
				// 统计失败的未完成任务
				nullTaskIds = append(nullTaskIds, task.ID)
				nullTasks = append(nullTasks, task)
				continue
			}
			taskM[upstreamID] = task
			taskChannelM[task.ChannelId] = append(taskChannelM[task.ChannelId], upstreamID)
		}
		if len(nullTaskIds) > 0 {
			summary.NullTasksFailed += len(nullTaskIds)
			err := model.TaskBulkUpdateByID(nullTaskIds, map[string]any{
				"status":   "FAILURE",
				"progress": "100%",
			})
			if err != nil {
				logger.LogError(ctx, common.LogText("Fix null task_id task error: %v", err))
			} else {
				logger.LogInfo(ctx, common.LogText("Fix null task_id task success: %v", nullTaskIds))
				reportFailedTasks(nullTasks, "")
			}
		}
		if len(taskChannelM) == 0 {
			completed <- struct{}{}
			continue
		}

		// 平台内已有任务并发；平台之间也要隔离，防止单个上游拖住其它平台。
		gopool.Go(func() {
			defer func() { completed <- struct{}{} }()
			DispatchPlatformUpdate(ctx, platform, taskChannelM, taskM)
		})
	}
	for processed := 0; processed < startedPlatforms; processed++ {
		<-completed
		if report != nil && ctx.Err() == nil {
			report(processed+1, totalPlatforms)
		}
	}
	common.SysLog(common.LogText("task progress polling finished"))
	return summary
}

// DispatchPlatformUpdate 按平台分发轮询更新
func DispatchPlatformUpdate(ctx context.Context, platform constant.TaskPlatform, taskChannelM map[int][]string, taskM map[string]*model.Task) {
	if ctx == nil {
		ctx = context.Background()
	}
	switch platform {
	case constant.TaskPlatformMidjourney:
		// MJ 轮询由其自身处理，这里预留入口
	case constant.TaskPlatformSuno:
		_ = UpdateSunoTasks(ctx, taskChannelM, taskM)
	default:
		adaptor := GetTaskAdaptorFunc(platform)
		if batchAdaptor, ok := adaptor.(BatchTaskPollingAdaptor); ok && batchAdaptor.FetchMode() == "batch" {
			if err := UpdateBatchTasks(ctx, batchAdaptor, taskChannelM, taskM); err != nil {
				common.SysLog(fmt.Sprintf("UpdateBatchTasks fail: %s", err))
			}
			return
		}
		if err := UpdateVideoTasks(ctx, platform, taskChannelM, taskM); err != nil {
			common.SysLog(fmt.Sprintf("UpdateVideoTasks fail: %s", err))
		}
	}
}

// UpdateBatchTasks 仅服务显式声明 batch fetchMode 的 JS 插件任务。
// 历史 Suno 继续使用 UpdateSunoTasks，避免改变其响应解析和退款契约。
func UpdateBatchTasks(ctx context.Context, adaptor BatchTaskPollingAdaptor, taskChannelM map[int][]string, taskM map[string]*model.Task) error {
	for channelID, taskIDs := range taskChannelM {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := updateBatchTasks(ctx, adaptor, channelID, taskIDs, taskM); err != nil {
			logger.LogError(ctx, fmt.Sprintf("Channel #%d failed to update batch tasks: %s", channelID, err.Error()))
		}
	}
	return nil
}

func updateBatchTasks(ctx context.Context, adaptor BatchTaskPollingAdaptor, channelID int, taskIDs []string, taskM map[string]*model.Task) error {
	if len(taskIDs) == 0 {
		return nil
	}
	channelModel, err := model.CacheGetChannel(channelID)
	if err != nil {
		return fmt.Errorf("load batch task channel: %w", err)
	}
	baseURL := channelModel.GetBaseURL()
	if baseURL == "" {
		baseURL = constant.GetChannelBaseURL(channelModel.Type)
	}
	tasks := make([]*model.Task, 0, len(taskIDs))
	for _, upstreamID := range taskIDs {
		if task := taskM[upstreamID]; task != nil {
			tasks = append(tasks, task)
		}
	}
	if len(tasks) == 0 {
		return nil
	}
	// 批量请求必须携带创建任务时使用的渠道上下文。插件依赖渠道类型判断
	// New API 与供应商上游的鉴权方式，也依赖渠道 ID 读取凭据和插件配置。
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType:     channelModel.Type,
		ChannelId:       channelModel.Id,
		ChannelBaseUrl:  baseURL,
		ChannelSetting:  channelModel.GetSetting(),
		HeadersOverride: channelModel.GetHeaderOverride(),
	}}
	info.ApiKey = channelModel.Key
	adaptor.Init(info)

	// 一个批量查询只能使用一个账号凭据。不同账号混在同一批次时，
	// 上游会把另一账号的任务误判为不存在，进而触发错误失败和退款。
	accounts := make([]string, 0)
	batches := make(map[string][]*model.Task)
	for _, task := range tasks {
		account := task.PrivateData.CredentialAccount
		if _, exists := batches[account]; !exists {
			accounts = append(accounts, account)
		}
		batches[account] = append(batches[account], task)
	}

	var batchErrors []error
	for _, account := range accounts {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := pollPluginTaskBatch(ctx, adaptor, baseURL, channelModel.Key, channelModel.GetSetting().Proxy, batches[account], taskM); err != nil {
			batchErrors = append(batchErrors, err)
		}
	}
	return errors.Join(batchErrors...)
}

func pollPluginTaskBatch(ctx context.Context, adaptor BatchTaskPollingAdaptor, baseURL, key, proxy string, tasks []*model.Task, taskM map[string]*model.Task) error {
	resp, err := adaptor.FetchBatchTasks(baseURL, key, tasks, proxy)
	if err != nil {
		return recordPluginPollFailureForTasks(ctx, adaptor, tasks, pollClassTransport, 0, err.Error())
	}
	if resp == nil || resp.Body == nil {
		return recordPluginPollFailureForTasks(ctx, adaptor, tasks, pollClassTransport, 0, "empty upstream response")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return recordPluginPollFailureForTasks(ctx, adaptor, tasks, pollClassTransport, resp.StatusCode, err.Error())
	}
	switch classifyPluginPollHTTP(resp.StatusCode) {
	case pollClassNotFound:
		return failPluginTasksFromPoll(ctx, adaptor, tasks, "Upstream task not found")
	case pollClassAuth:
		return recordPluginPollFailureForTasks(ctx, adaptor, tasks, pollClassAuth, resp.StatusCode, "")
	case pollClassTransient:
		return recordPluginPollFailureForTasks(ctx, adaptor, tasks, pollClassTransient, resp.StatusCode, "")
	}
	results, err := adaptor.ParseBatchResult(tasks, resp, body)
	if err != nil {
		return recordPluginPollFailureForTasks(ctx, adaptor, tasks, pollClassHookError, resp.StatusCode, err.Error())
	}
	for upstreamID, result := range results {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		task := taskM[upstreamID]
		if task == nil || result == nil {
			continue
		}
		if err := applyPluginBatchResult(ctx, adaptor, task, result, resp.StatusCode); err != nil {
			logger.LogError(ctx, fmt.Sprintf("Update batch task %s failed: %s", task.TaskID, err.Error()))
		}
	}
	return nil
}

func applyPluginBatchResult(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, result *BatchTaskResult, statusCode int) error {
	snapshot := task.Snapshot()
	parsedStatus := model.TaskStatus(result.TaskInfo.Status)
	if !knownPluginPollStatus(parsedStatus) ||
		(classifyPluginPollHTTP(statusCode) == pollClassOtherClient && isPluginPollNonTerminal(parsedStatus)) {
		return recordPluginPollFailure(ctx, adaptor, task, snapshot.Status, pollClassUnrecognized, statusCode, result.TaskInfo.Reason)
	}
	if len(result.TaskInfo.PluginState) > 0 {
		task.PrivateData.PluginState = append([]byte(nil), result.TaskInfo.PluginState...)
	}
	if isPluginPollNonTerminal(parsedStatus) {
		task.PrivateData.PollFailures = 0
	}
	task.Status = parsedStatus
	if result.Action != "" {
		task.Action = result.Action
	}
	if result.SubmitTime != 0 {
		task.SubmitTime = result.SubmitTime
	}
	if result.StartTime != 0 {
		task.StartTime = result.StartTime
	}
	if result.FinishTime != 0 {
		task.FinishTime = result.FinishTime
	}
	if result.TaskInfo.Progress != "" {
		task.Progress = result.TaskInfo.Progress
	}
	if result.Data != nil {
		task.SetData(result.Data)
	}
	if result.TaskInfo.Url != "" {
		task.PrivateData.ResultURL = result.TaskInfo.Url
	}
	now := time.Now().Unix()
	switch parsedStatus {
	case model.TaskStatusSuccess:
		task.Progress = taskcommon.ProgressComplete
		if task.FinishTime == 0 {
			task.FinishTime = now
		}
		if task.PrivateData.ResultURL == "" {
			task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
		}
	case model.TaskStatusFailure:
		task.Progress = taskcommon.ProgressComplete
		task.FailReason = result.TaskInfo.Reason
		if task.FinishTime == 0 {
			task.FinishTime = now
		}
	case model.TaskStatusInProgress:
		if task.StartTime == 0 {
			task.StartTime = now
		}
	}
	if snapshot.Equal(task.Snapshot()) {
		return nil
	}
	won, err := task.UpdateWithStatus(snapshot.Status)
	if err != nil || !won {
		return err
	}
	if parsedStatus == model.TaskStatusSuccess {
		settleTaskBillingOnComplete(ctx, adaptor, task, &result.TaskInfo)
	}
	if parsedStatus == model.TaskStatusFailure && (task.Quota != 0 || taskNeedsBillingSettlement(task)) {
		RefundTaskQuota(ctx, task, task.FailReason)
	}
	reportFinalTask(task)
	DispatchTaskCallback(ctx, task)
	return nil
}

// UpdateSunoTasks 按渠道更新所有 Suno 任务
func UpdateSunoTasks(ctx context.Context, taskChannelM map[int][]string, taskM map[string]*model.Task) error {
	for channelId, taskIds := range taskChannelM {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := updateSunoTasks(ctx, channelId, taskIds, taskM)
		if err != nil {
			logger.LogError(ctx, common.LogText("channel #%d failed to update async tasks: %s", channelId, err.Error()))
		}
	}
	return nil
}

func updateSunoTasks(ctx context.Context, channelId int, taskIds []string, taskM map[string]*model.Task) error {
	logger.LogInfo(ctx, fmt.Sprintf("渠道 #%d 未完成的任务有: %d", channelId, len(taskIds)))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(taskIds) == 0 {
		return nil
	}
	ch, err := model.CacheGetChannel(channelId)
	if err != nil {
		common.SysLog(common.LogText("CacheGetChannel: %v", err))
		// Collect DB primary key IDs for bulk update (taskIds are upstream IDs, not task_id column values)
		var failedIDs []int64
		for _, upstreamID := range taskIds {
			if t, ok := taskM[upstreamID]; ok {
				failedIDs = append(failedIDs, t.ID)
			}
		}
		err = model.TaskBulkUpdateByID(failedIDs, map[string]any{
			"fail_reason": "Failed to get the channel information. Please contact the administrator",
			"status":      "FAILURE",
			"progress":    "100%",
		})
		if err != nil {
			common.SysLog(common.LogText("UpdateSunoTask error: %v", err))
		} else {
			reportFailedTasks(bulkFailedTasks(taskIds, taskM), "Failed to get the channel information. Please contact the administrator")
		}
		return err
	}
	adaptor := GetTaskAdaptorFunc(constant.TaskPlatformSuno)
	if adaptor == nil {
		return errors.New("adaptor not found")
	}
	proxy := ch.GetSetting().Proxy
	batchAdaptor, ok := adaptor.(LegacyBatchTaskPollingAdaptor)
	if !ok {
		return errors.New("suno batch adaptor not found")
	}
	resp, err := batchAdaptor.FetchBatchTask(*ch.BaseURL, ch.Key, taskIds, proxy)
	if err != nil {
		common.SysLog(fmt.Sprintf("Get Task Do req error: %v", err))
		return err
	}
	if resp.StatusCode != http.StatusOK {
		logger.LogError(ctx, fmt.Sprintf("Get Task status code: %d", resp.StatusCode))
		return fmt.Errorf("Get Task status code: %d", resp.StatusCode)
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		common.SysLog(fmt.Sprintf("Get Suno Task parse body error: %v", err))
		return err
	}
	var responseItems taskdto.TaskResponse[[]taskdto.SunoDataResponse]
	err = common.Unmarshal(responseBody, &responseItems)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("Get Suno Task parse body error2: %v, body: %s", err, string(responseBody)))
		return err
	}
	if !responseItems.IsSuccess() {
		common.SysLog(fmt.Sprintf("渠道 #%d 未完成的任务有: %d, 成功获取到任务数: %s", channelId, len(taskIds), string(responseBody)))
		return err
	}

	for _, responseItem := range responseItems.Data {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		task := taskM[responseItem.TaskID]
		if task == nil {
			logger.LogWarn(ctx, fmt.Sprintf("Suno task response ignored: unknown task_id=%s", responseItem.TaskID))
			continue
		}
		if !taskNeedsUpdate(task, responseItem) {
			continue
		}

		prevStatus := task.Status
		task.Status = lo.If(model.TaskStatus(responseItem.Status) != "", model.TaskStatus(responseItem.Status)).Else(task.Status)
		task.FailReason = lo.If(responseItem.FailReason != "", responseItem.FailReason).Else(task.FailReason)
		task.SubmitTime = lo.If(responseItem.SubmitTime != 0, responseItem.SubmitTime).Else(task.SubmitTime)
		task.StartTime = lo.If(responseItem.StartTime != 0, responseItem.StartTime).Else(task.StartTime)
		task.FinishTime = lo.If(responseItem.FinishTime != 0, responseItem.FinishTime).Else(task.FinishTime)
		isFailure := responseItem.FailReason != "" || task.Status == model.TaskStatusFailure
		if isFailure {
			logger.LogInfo(ctx, task.TaskID+" 构建失败，"+task.FailReason)
			task.Status = model.TaskStatusFailure
			task.Progress = "100%"
		}
		if responseItem.Status == model.TaskStatusSuccess {
			task.Progress = "100%"
		}
		task.Data = responseItem.Data

		// 持久化走 CAS，防止重叠轮询/sweep/多实例/持久化失败重试导致重复退款或覆盖终态。
		won, err := task.UpdateWithStatus(prevStatus)
		if err != nil {
			logger.LogError(ctx, fmt.Sprintf("UpdateSunoTask task %s error: %v", task.TaskID, err))
		} else if !won {
			logger.LogWarn(ctx, fmt.Sprintf("Task %s CAS lost or no-op update, skip billing", task.TaskID))
		} else if isFailure && prevStatus != model.TaskStatusFailure && task.Quota != 0 {
			RefundTaskQuota(ctx, task, task.FailReason)
		}
	}
	return nil
}

// taskNeedsUpdate 检查 Suno 任务是否需要更新
func taskNeedsUpdate(oldTask *model.Task, newTask taskdto.SunoDataResponse) bool {
	if oldTask.SubmitTime != newTask.SubmitTime {
		return true
	}
	if oldTask.StartTime != newTask.StartTime {
		return true
	}
	if oldTask.FinishTime != newTask.FinishTime {
		return true
	}
	if string(oldTask.Status) != newTask.Status {
		return true
	}
	if oldTask.FailReason != newTask.FailReason {
		return true
	}

	if (oldTask.Status == model.TaskStatusFailure || oldTask.Status == model.TaskStatusSuccess) && oldTask.Progress != "100%" {
		return true
	}

	oldData, _ := common.Marshal(oldTask.Data)
	newData, _ := common.Marshal(newTask.Data)

	sort.Slice(oldData, func(i, j int) bool {
		return oldData[i] < oldData[j]
	})
	sort.Slice(newData, func(i, j int) bool {
		return newData[i] < newData[j]
	})

	if string(oldData) != string(newData) {
		return true
	}
	return false
}

// UpdateVideoTasks 按渠道更新所有视频任务
func UpdateVideoTasks(ctx context.Context, platform constant.TaskPlatform, taskChannelM map[int][]string, taskM map[string]*model.Task) error {
	channelIDs := make([]int, 0, len(taskChannelM))
	for channelID := range taskChannelM {
		channelIDs = append(channelIDs, channelID)
	}
	sort.Ints(channelIDs)

	var wg sync.WaitGroup
	for _, channelId := range channelIDs {
		taskIds := taskChannelM[channelId]
		if len(taskIds) == 0 {
			continue
		}
		taskIds = append([]string(nil), taskIds...)

		wg.Add(1)
		gopool.Go(func() {
			defer wg.Done()
			if err := updateVideoTasks(ctx, platform, channelId, taskIds, taskM); err != nil {
				logger.LogError(ctx, common.LogText("Channel #%d failed to update video async tasks: %s", channelId, err.Error()))
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

func updateVideoTasks(ctx context.Context, platform constant.TaskPlatform, channelId int, taskIds []string, taskM map[string]*model.Task) error {
	logger.LogInfo(ctx, common.LogText("Channel #%d pending video tasks: %d", channelId, len(taskIds)))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(taskIds) == 0 {
		return nil
	}
	cacheGetChannel, err := model.CacheGetChannel(channelId)
	if err != nil {
		// Collect DB primary key IDs for bulk update (taskIds are upstream IDs, not task_id column values)
		var failedIDs []int64
		for _, upstreamID := range taskIds {
			if t, ok := taskM[upstreamID]; ok {
				failedIDs = append(failedIDs, t.ID)
			}
		}
		errUpdate := model.TaskBulkUpdateByID(failedIDs, map[string]any{
			"fail_reason": "Failed to get the channel information. Please contact the administrator",
			"status":      "FAILURE",
			"progress":    "100%",
		})
		if errUpdate != nil {
			common.SysLog(common.LogText("UpdateVideoTask error: %v", errUpdate))
		} else {
			reportFailedTasks(bulkFailedTasks(taskIds, taskM), "Failed to get the channel information. Please contact the administrator")
		}
		return fmt.Errorf("CacheGetChannel failed: %w", err)
	}
	if GetTaskAdaptorFunc == nil {
		return fmt.Errorf("video adaptor not found")
	}

	// 查询接口没有素材上传那样的 QPS 限制。同一渠道的任务并发查询，
	// 每个任务使用独立适配器实例，避免适配器内部的渠道凭证或解析状态互相覆盖。
	var wg sync.WaitGroup
	for _, taskId := range taskIds {
		taskID := taskId
		wg.Add(1)
		gopool.Go(func() {
			defer wg.Done()
			if ctx.Err() != nil {
				return
			}
			taskAdaptor := GetTaskAdaptorFunc(platform)
			if taskAdaptor == nil {
				logger.LogError(ctx, fmt.Sprintf("Video adaptor not found for task %s", taskID))
				return
			}
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
				ChannelBaseUrl: cacheGetChannel.GetBaseURL(),
			}}
			info.ApiKey = cacheGetChannel.Key
			taskAdaptor.Init(info)
			if err := updateVideoSingleTask(ctx, taskAdaptor, cacheGetChannel, taskID, taskM); err != nil {
				logger.LogError(ctx, fmt.Sprintf("Failed to update video task %s: %s", taskID, err.Error()))
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

func updateVideoSingleTask(ctx context.Context, adaptor TaskPollingAdaptor, ch *model.Channel, taskId string, taskM map[string]*model.Task) (returnErr error) {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	baseURL := constant.ChannelBaseURLs[ch.Type]
	if ch.GetBaseURL() != "" {
		baseURL = ch.GetBaseURL()
	}
	channelSetting := ch.GetSetting()
	proxy := channelSetting.Proxy

	task := taskM[taskId]
	if task == nil {
		logger.LogError(ctx, common.LogText("Task %s not found in taskM", taskId))
		return fmt.Errorf("task %s not found", taskId)
	}
	previousSnapshot := task.Snapshot()
	pollTrace := newVideoTaskPollTrace(ctx, ch, task, previousSnapshot.Status)
	ctx = pollTrace.ctx
	defer func() {
		pollTrace.finish(returnErr)
	}()
	key := ch.Key

	privateData := task.PrivateData
	if privateData.Key != "" {
		key = privateData.Key
	}
	fetchBody := map[string]any{
		"task_id": task.GetUpstreamTaskID(),
		"action":  task.Action,
	}
	if task.Properties.OriginModelName != "" {
		fetchBody["model"] = task.Properties.OriginModelName
	}
	fetchBodyJSON := []byte("{}")
	if serializedBody, marshalErr := common.Marshal(fetchBody); marshalErr != nil {
		logger.LogWarn(ctx, fmt.Sprintf("Failed to serialize polling request log for task %s: %s", taskId, marshalErr.Error()))
	} else {
		fetchBodyJSON = serializedBody
	}
	pollTrace.logRequest(fetchBodyJSON)

	upstreamStartedAt := time.Now()
	var resp *http.Response
	var err error
	if contextAdaptor, ok := adaptor.(ContextTaskPollingAdaptor); ok {
		queryCtx, cancel := context.WithTimeout(ctx, taskPollingRequestTimeout())
		defer cancel()
		resp, err = contextAdaptor.FetchTaskWithContext(queryCtx, baseURL, key, task, proxy)
	} else {
		resp, err = adaptor.FetchTask(baseURL, key, task, proxy)
	}
	method, target := videoTaskPollRequestMetadata(resp, baseURL)
	pollTrace.logUpstreamRequest(method, target, fetchBodyJSON)
	if err != nil {
		pollTrace.logUpstreamResponse(method, target, upstreamStartedAt, 0, nil, err)
		if isPluginTask(task) {
			return recordPluginPollFailure(ctx, adaptor, task, previousSnapshot.Status, pollClassTransport, 0, err.Error())
		}
		return fmt.Errorf("fetchTask failed for task %s: %w", taskId, err)
	}
	if resp == nil {
		err = fmt.Errorf("upstream task query returned nil response")
		pollTrace.logUpstreamResponse(method, target, upstreamStartedAt, 0, nil, err)
		if isPluginTask(task) {
			return recordPluginPollFailure(ctx, adaptor, task, previousSnapshot.Status, pollClassTransport, 0, err.Error())
		}
		return fmt.Errorf("fetchTask failed for task %s: %w", taskId, err)
	}
	pollTrace.upstreamStatusCode = resp.StatusCode
	if resp.Body == nil {
		err = fmt.Errorf("upstream task query returned nil response body")
		pollTrace.logUpstreamResponse(method, target, upstreamStartedAt, resp.StatusCode, nil, err)
		if isPluginTask(task) {
			return recordPluginPollFailure(ctx, adaptor, task, previousSnapshot.Status, pollClassTransport, resp.StatusCode, err.Error())
		}
		return fmt.Errorf("readAll failed for task %s: %w", taskId, err)
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(resp.Body)
	redactedResponseBody := redactVideoResponseBody(responseBody)
	pollTrace.logUpstreamResponse(method, target, upstreamStartedAt, resp.StatusCode, redactedResponseBody, err)
	if err != nil {
		if isPluginTask(task) {
			return recordPluginPollFailure(ctx, adaptor, task, previousSnapshot.Status, pollClassTransport, resp.StatusCode, err.Error())
		}
		return fmt.Errorf("readAll failed for task %s: %w", taskId, err)
	}

	snap := previousSnapshot
	if isPluginTask(task) {
		switch classifyPluginPollHTTP(resp.StatusCode) {
		case pollClassNotFound:
			return failPluginTaskFromPoll(ctx, adaptor, task, snap.Status, fmt.Sprintf("upstream task not found (HTTP %d)", resp.StatusCode))
		case pollClassAuth:
			return recordPluginPollFailure(ctx, adaptor, task, snap.Status, pollClassAuth, resp.StatusCode, "")
		case pollClassTransient:
			return recordPluginPollFailure(ctx, adaptor, task, snap.Status, pollClassTransient, resp.StatusCode, "")
		}
	}

	taskResult := &relaycommon.TaskInfo{}
	// try parse as New API response format
	var responseItems taskdto.TaskResponse[model.Task]
	if err = common.Unmarshal(responseBody, &responseItems); err == nil && responseItems.IsSuccess() {
		logger.LogDebug(ctx, "updateVideoSingleTask parsed as new api response format: %+v", responseItems)
		t := responseItems.Data
		taskResult.TaskID = t.TaskID
		taskResult.Status = string(t.Status)
		taskResult.Url = t.GetResultURL()
		if resultURL := extractVideoTaskResultURL(responseBody, task.TaskID); resultURL != "" {
			taskResult.Url = resultURL
		}
		taskResult.Progress = t.Progress
		taskResult.Reason = t.FailReason
		taskResult.CompletionTokens, taskResult.TotalTokens = relaycommon.ExtractTaskUsageTokens(t.Data)
		task.Data = t.Data
	} else {
		if taskAwareParser, ok := adaptor.(taskAwarePollingResultParser); ok {
			taskResult, err = taskAwareParser.ParseTaskResultForTask(responseBody, task)
		} else {
			taskResult, err = adaptor.ParseTaskResult(task, resp, responseBody)
		}
		if err != nil {
			if isPluginTask(task) {
				return recordPluginPollFailure(ctx, adaptor, task, snap.Status, pollClassHookError, resp.StatusCode, err.Error())
			}
			return fmt.Errorf("parseTaskResult failed for task %s: %w", taskId, err)
		}
	}
	if len(taskResult.PluginState) > 0 {
		task.PrivateData.PluginState = append([]byte(nil), taskResult.PluginState...)
	}
	if taskResult.Status == "" {
		if isPluginTask(task) {
			return recordPluginPollFailure(ctx, adaptor, task, snap.Status, pollClassUnrecognized, resp.StatusCode, "empty task status")
		}
		errorResult := &dto.GeneralErrorResponse{}
		if err = common.Unmarshal(responseBody, &errorResult); err == nil {
			openaiError := errorResult.TryToOpenAIError()
			if openaiError != nil {
				if openaiError.Code == "429" {
					// 429 通常是临时限流，保留任务状态等待下一轮轮询。
					return nil
				}
				taskResult = relaycommon.FailTaskInfo("upstream returned error")
			} else {
				taskResult = relaycommon.FailTaskInfo("upstream returned unrecognized message")
			}
		}
	}
	if isPluginTask(task) {
		parsedStatus := model.TaskStatus(taskResult.Status)
		if !knownPluginPollStatus(parsedStatus) ||
			(classifyPluginPollHTTP(resp.StatusCode) == pollClassOtherClient && isPluginPollNonTerminal(parsedStatus)) {
			return recordPluginPollFailure(ctx, adaptor, task, snap.Status, pollClassUnrecognized, resp.StatusCode, taskResult.Reason)
		}
		if isPluginPollNonTerminal(parsedStatus) {
			task.PrivateData.PollFailures = 0
		}
	}

	task.Data = redactedResponseBody

	if (ch.Type == constant.ChannelTypeTurboVideo || ch.Type == constant.ChannelTypeBytePlusDance) &&
		taskResult.Status == model.TaskStatusSuccess &&
		strings.TrimSpace(channelSetting.VideoCDNBaseURL) != "" &&
		strings.TrimSpace(taskResult.Url) != "" {
		originalResultURL := taskResult.Url
		rewrittenURL, rewriteErr := rewriteVideoResultURL(originalResultURL, channelSetting.VideoCDNBaseURL)
		if rewriteErr != nil {
			logger.LogWarn(ctx, fmt.Sprintf("Task %s kept original video result URL: %v", taskId, rewriteErr))
		} else {
			rewrittenBody, bodyRewriteErr := rewriteVideoResponseURLs(responseBody, originalResultURL, channelSetting.VideoCDNBaseURL)
			if bodyRewriteErr != nil {
				logger.LogWarn(ctx, fmt.Sprintf("Task %s kept original video response data: %v", taskId, bodyRewriteErr))
			} else {
				taskResult.Url = rewrittenURL
				responseBody = rewrittenBody
				task.Data = redactVideoResponseBody(responseBody)
			}
		}
	}

	now := time.Now().Unix()
	shouldRefund := false
	shouldSettle := false
	quota := task.Quota

	task.Status = model.TaskStatus(taskResult.Status)
	switch taskResult.Status {
	case model.TaskStatusSubmitted:
		task.Progress = taskcommon.ProgressSubmitted
	case model.TaskStatusQueued:
		task.Progress = taskcommon.ProgressQueued
	case model.TaskStatusInProgress:
		task.Progress = taskcommon.ProgressInProgress
		if task.StartTime == 0 {
			task.StartTime = now
		}
	case model.TaskStatusSuccess:
		task.Progress = taskcommon.ProgressComplete
		if task.FinishTime == 0 {
			task.FinishTime = now
		}
		if strings.HasPrefix(taskResult.Url, "data:") {
			// data: URI (e.g. Vertex base64 encoded video) — keep in Data, not in ResultURL
			task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
		} else if taskResult.Url != "" {
			// Direct upstream URL (e.g. Kling, Ali, Doubao, etc.)
			task.PrivateData.ResultURL = taskResult.Url
		} else {
			// No URL from adaptor — construct proxy URL using public task ID
			task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
		}
		shouldSettle = true
	case model.TaskStatusFailure:
		task.Status = model.TaskStatusFailure
		task.Progress = taskcommon.ProgressComplete
		if task.FinishTime == 0 {
			task.FinishTime = now
		}
		task.FailReason = taskResult.Reason
		taskResult.Progress = taskcommon.ProgressComplete
		if quota != 0 {
			shouldRefund = true
		}
	default:
		return fmt.Errorf("unknown task status %s for task %s", taskResult.Status, task.TaskID)
	}
	if taskResult.Progress != "" {
		task.Progress = taskResult.Progress
	}

	isDone := task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure
	if isDone && snap.Status != task.Status {
		won, err := task.UpdateWithStatus(snap.Status)
		if err != nil {
			logger.LogError(ctx, fmt.Sprintf("UpdateWithStatus failed for task %s: %s", task.TaskID, err.Error()))
			shouldRefund = false
			shouldSettle = false
		} else if !won {
			logger.LogWarn(ctx, fmt.Sprintf("Task %s CAS lost or no-op update, skip billing", task.TaskID))
			shouldRefund = false
			shouldSettle = false
		} else {
			pollTrace.persisted = true
			if err := model.UpsertSeedanceTaskLog(task); err != nil {
				logger.LogWarn(ctx, fmt.Sprintf("upsert Seedance task log failed for %s: %v", task.TaskID, err))
			}
		}
	} else if !snap.Equal(task.Snapshot()) {
		won, err := task.UpdateWithStatus(snap.Status)
		if err != nil {
			logger.LogError(ctx, fmt.Sprintf("Failed to update task %s: %s", task.TaskID, err.Error()))
		} else if won {
			pollTrace.persisted = true
			if err := model.UpsertSeedanceTaskLog(task); err != nil {
				logger.LogWarn(ctx, fmt.Sprintf("upsert Seedance task log failed for %s: %v", task.TaskID, err))
			}
		}
	} else {
		// No changes, skip update
		logger.LogDebug(ctx, "No update needed for task %s", task.TaskID)
	}
	if shouldSettle {
		settleTaskBillingOnComplete(ctx, adaptor, task, taskResult)
	}
	if shouldRefund || (pollTrace.persisted && taskNeedsBillingSettlement(task) && task.Status == model.TaskStatusFailure && task.Quota == 0) {
		RefundTaskQuota(ctx, task, task.FailReason)
	}
	if pollTrace.persisted {
		reportFinalTask(task)
		DispatchTaskCallback(ctx, task)
	}

	return nil
}

type videoTaskPollTrace struct {
	ctx                context.Context
	channel            *model.Channel
	task               *model.Task
	provider           string
	previousStatus     model.TaskStatus
	startedAt          time.Time
	upstreamStatusCode int
	persisted          bool
}

func newVideoTaskPollTrace(parent context.Context, channel *model.Channel, task *model.Task, previousStatus model.TaskStatus) *videoTaskPollTrace {
	originRequestID := strings.TrimSpace(task.GetRequestID())
	traceID := originRequestID
	if traceID == "" {
		traceID = strings.TrimSpace(task.TaskID)
	}
	if traceID != "" {
		parent = context.WithValue(parent, common.RequestIdKey, traceID)
	}
	return &videoTaskPollTrace{
		ctx:            parent,
		channel:        channel,
		task:           task,
		provider:       constant.GetChannelTypeName(channel.Type),
		previousStatus: previousStatus,
		startedAt:      time.Now(),
	}
}

func (trace *videoTaskPollTrace) correlationFields() string {
	return fmt.Sprintf(
		"public_task_id=%q upstream_task_id=%q channel_id=%d channel_name=%q provider=%q platform=%q",
		trace.task.TaskID,
		trace.task.GetUpstreamTaskID(),
		trace.channel.Id,
		trace.channel.Name,
		trace.provider,
		trace.task.Platform,
	)
}

func (trace *videoTaskPollTrace) logRequest(requestBody []byte) {
	logger.LogInfo(trace.ctx, fmt.Sprintf(
		"video_task_poll_request %s previous_status=%q body=%s",
		trace.correlationFields(),
		trace.previousStatus,
		logger.FormatPayloadForLog(string(requestBody)),
	))
}

func videoTaskPollRequestMetadata(response *http.Response, fallbackTarget string) (string, string) {
	method := "UNKNOWN"
	target := strings.TrimSpace(fallbackTarget)
	if response != nil && response.Request != nil {
		if value := strings.TrimSpace(response.Request.Method); value != "" {
			method = value
		}
		if response.Request.URL != nil {
			target = response.Request.URL.String()
		}
	}
	return method, relaycommon.SanitizeURLForLog(target)
}

func (trace *videoTaskPollTrace) logUpstreamRequest(method, target string, requestBody []byte) {
	logger.LogInfo(trace.ctx, fmt.Sprintf(
		"video_upstream_request stage=%q attempt=1 %s method=%q target=%q body=%s",
		"poll",
		trace.correlationFields(),
		method,
		target,
		logger.FormatPayloadForLog(string(requestBody)),
	))
}

func (trace *videoTaskPollTrace) logUpstreamResponse(method, target string, startedAt time.Time, statusCode int, responseBody []byte, responseErr error) {
	message := fmt.Sprintf(
		"video_upstream_response stage=%q attempt=1 duration_ms=%d %s method=%q target=%q status_code=%d body=%s",
		"poll",
		time.Since(startedAt).Milliseconds(),
		trace.correlationFields(),
		method,
		target,
		statusCode,
		logger.FormatPayloadForLog(unifiedVideoUpstreamBodyPreview(responseBody)),
	)
	if responseErr != nil {
		message += fmt.Sprintf(" error=%q", responseErr.Error())
	}
	if statusCode >= http.StatusBadRequest || responseErr != nil {
		logger.LogWarn(trace.ctx, message)
		return
	}
	logger.LogInfo(trace.ctx, message)
}

// finish 记录轮询解析和持久化结果，即使状态未变或 CAS 竞争失败也保留完整诊断链路。
func (trace *videoTaskPollTrace) finish(pollErr error) {
	message := fmt.Sprintf(
		"video_task_poll_response duration_ms=%d %s previous_status=%q status=%q progress=%q status_changed=%t persisted=%t status_code=%d",
		time.Since(trace.startedAt).Milliseconds(),
		trace.correlationFields(),
		trace.previousStatus,
		trace.task.Status,
		trace.task.Progress,
		trace.previousStatus != trace.task.Status,
		trace.persisted,
		trace.upstreamStatusCode,
	)
	if pollErr != nil {
		message += fmt.Sprintf(" error=%q", pollErr.Error())
	}
	if pollErr != nil || trace.task.Status == model.TaskStatusFailure || trace.upstreamStatusCode >= http.StatusBadRequest {
		logger.LogWarn(trace.ctx, message)
		return
	}
	logger.LogInfo(trace.ctx, message)
}

func redactVideoResponseBody(body []byte) []byte {
	// Only the redacted members change; the rest keeps the upstream bytes.
	if !ojson.ValidBytes(body) || !ojson.GetBytesNoCopy(body, "@this").IsObject() {
		return body
	}
	doc := ojson.NewDoc(body)
	if resp := ojson.GetBytesNoCopy(body, "response"); resp.IsObject() {
		_ = doc.Delete("response.bytesBase64Encoded")
		if video := resp.Get("video"); video.Type == ojson.String {
			_ = doc.Set("response.video", truncateBase64(video.Str))
		}
		if videos := resp.Get("videos"); videos.IsArray() {
			for i, video := range videos.Array() {
				if video.IsObject() {
					_ = doc.Delete(fmt.Sprintf("response.videos.%d.bytesBase64Encoded", i))
				}
			}
		}
	}
	if steps := ojson.GetBytesNoCopy(body, "steps"); steps.IsArray() {
		for i, step := range steps.Array() {
			parts := step.Get("content")
			if !parts.IsArray() {
				continue
			}
			for j, part := range parts.Array() {
				if part.Get("type").String() == "video" {
					_ = doc.Delete(fmt.Sprintf("steps.%d.content.%d.data", i, j))
				}
			}
		}
	}
	return doc.Bytes()
}

func truncateBase64(s string) string {
	const maxKeep = 256
	if len(s) <= maxKeep {
		return s
	}
	return s[:maxKeep] + "..."
}

func rewriteVideoResponseURLs(body []byte, sourceVideoURL string, cdnBaseURL string) ([]byte, error) {
	parsedCDNBaseURL, err := dto.ParseVideoCDNBaseURL(cdnBaseURL)
	if err != nil {
		return body, err
	}
	if parsedCDNBaseURL == nil {
		return body, nil
	}
	parsedSourceURL, err := parseVideoResultURL(sourceVideoURL)
	if err != nil {
		return body, err
	}

	rewritten, changed, err := rewriteVideoJSONValue(
		json.RawMessage(body),
		strings.TrimSpace(sourceVideoURL),
		parsedSourceURL.Host,
		parsedCDNBaseURL,
		false,
	)
	if err != nil || !changed {
		return body, err
	}
	return rewritten, nil
}

func rewriteVideoJSONValue(
	raw json.RawMessage,
	sourceVideoURL string,
	sourceHost string,
	cdnBaseURL *url.URL,
	rewriteString bool,
) (json.RawMessage, bool, error) {
	switch common.GetJsonType(raw) {
	case "object":
		var value map[string]json.RawMessage
		if err := common.Unmarshal(raw, &value); err != nil {
			return raw, false, err
		}
		changed := false
		for key, item := range value {
			rewriteChildString := isVideoResultURLField(key)
			if key == "url" {
				var candidate string
				rewriteChildString = rewriteString ||
					(common.Unmarshal(item, &candidate) == nil && strings.TrimSpace(candidate) == sourceVideoURL)
			}
			rewritten, itemChanged, err := rewriteVideoJSONValue(
				item,
				sourceVideoURL,
				sourceHost,
				cdnBaseURL,
				rewriteChildString,
			)
			if err != nil {
				return raw, false, err
			}
			if itemChanged {
				value[key] = rewritten
				changed = true
			}
		}
		if !changed {
			return raw, false, nil
		}
		rewritten, err := common.Marshal(value)
		return rewritten, err == nil, err
	case "array":
		var value []json.RawMessage
		if err := common.Unmarshal(raw, &value); err != nil {
			return raw, false, err
		}
		changed := false
		for index, item := range value {
			rewritten, itemChanged, err := rewriteVideoJSONValue(
				item,
				sourceVideoURL,
				sourceHost,
				cdnBaseURL,
				rewriteString,
			)
			if err != nil {
				return raw, false, err
			}
			if itemChanged {
				value[index] = rewritten
				changed = true
			}
		}
		if !changed {
			return raw, false, nil
		}
		rewritten, err := common.Marshal(value)
		return rewritten, err == nil, err
	case "string":
		if !rewriteString {
			return raw, false, nil
		}
		var value string
		if err := common.Unmarshal(raw, &value); err != nil {
			return raw, false, err
		}
		rewritten, changed := rewriteVideoResultURLWithBase(value, sourceHost, cdnBaseURL)
		if !changed {
			return raw, false, nil
		}
		encoded, err := common.Marshal(rewritten)
		return encoded, err == nil, err
	default:
		return raw, false, nil
	}
}

func isVideoResultURLField(key string) bool {
	switch key {
	case "result_url", "resultUrl", "video_url", "videoUrl", "output_url", "outputUrl", "outputs":
		return true
	default:
		return false
	}
}

func rewriteVideoResultURL(value string, cdnBaseURL string) (string, error) {
	parsedCDNBaseURL, err := dto.ParseVideoCDNBaseURL(cdnBaseURL)
	if err != nil || parsedCDNBaseURL == nil {
		return value, err
	}
	parsedSourceURL, err := parseVideoResultURL(value)
	if err != nil {
		return value, err
	}
	rewritten, _ := rewriteVideoResultURLWithBase(value, parsedSourceURL.Host, parsedCDNBaseURL)
	return rewritten, nil
}

func parseVideoResultURL(value string) (*url.URL, error) {
	parsedURL, err := url.Parse(strings.TrimSpace(value))
	if err != nil ||
		parsedURL.User != nil ||
		parsedURL.Hostname() == "" ||
		(!strings.EqualFold(parsedURL.Scheme, "http") && !strings.EqualFold(parsedURL.Scheme, "https")) {
		return nil, fmt.Errorf("video result URL must be an absolute HTTP(S) URL")
	}
	return parsedURL, nil
}

func rewriteVideoResultURLWithBase(value string, sourceHost string, cdnBaseURL *url.URL) (string, bool) {
	parsedURL, err := url.Parse(strings.TrimSpace(value))
	if err != nil ||
		parsedURL.User != nil ||
		!strings.EqualFold(parsedURL.Host, sourceHost) ||
		(!strings.EqualFold(parsedURL.Scheme, "http") && !strings.EqualFold(parsedURL.Scheme, "https")) {
		return value, false
	}
	parsedURL.Scheme = cdnBaseURL.Scheme
	parsedURL.Host = cdnBaseURL.Host
	return parsedURL.String(), true
}

func extractVideoTaskResultURL(body []byte, taskID string) string {
	paths := []string{
		"data.data.content.video_url",
		"data.data.content.videoUrl",
		"data.data.result_url",
		"data.data.resultUrl",
		"data.data.url",
		"data.data.video_url",
		"data.data.videoUrl",
		"data.content.video_url",
		"data.content.videoUrl",
		"data.result_url",
		"data.resultUrl",
		"data.url",
		"data.video_url",
		"data.videoUrl",
		"result_url",
		"resultUrl",
		"url",
		"video_url",
		"videoUrl",
	}
	for _, path := range paths {
		value := strings.TrimSpace(gjson.GetBytes(body, path).String())
		if value == "" || isVideoTaskProxyURL(value, taskID) {
			continue
		}
		return value
	}
	return ""
}

func isVideoTaskProxyURL(value string, taskID string) bool {
	if strings.TrimSpace(value) == "" || strings.TrimSpace(taskID) == "" {
		return false
	}
	return strings.Contains(value, "/v1/videos/"+taskID+"/content")
}

func isPluginTask(task *model.Task) bool {
	return task != nil && task.PrivateData.Execution != nil &&
		task.PrivateData.Execution.TaskPlugin != nil &&
		strings.TrimSpace(task.PrivateData.Execution.TaskPlugin.Key) != ""
}

func classifyPluginPollHTTP(statusCode int) string {
	switch {
	case statusCode >= 200 && statusCode < 300:
		return ""
	case statusCode == http.StatusNotFound || statusCode == http.StatusGone:
		return pollClassNotFound
	case statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden:
		return pollClassAuth
	case statusCode == http.StatusTooManyRequests || statusCode >= http.StatusInternalServerError:
		return pollClassTransient
	case statusCode >= http.StatusBadRequest:
		return pollClassOtherClient
	default:
		return pollClassTransient
	}
}

func knownPluginPollStatus(status model.TaskStatus) bool {
	switch status {
	case model.TaskStatusNotStart, model.TaskStatusSubmitted, model.TaskStatusQueued,
		model.TaskStatusInProgress, model.TaskStatusSuccess, model.TaskStatusFailure:
		return true
	default:
		return false
	}
}

func isPluginPollNonTerminal(status model.TaskStatus) bool {
	switch status {
	case model.TaskStatusNotStart, model.TaskStatusSubmitted, model.TaskStatusQueued, model.TaskStatusInProgress:
		return true
	default:
		return false
	}
}

func pluginPollFailureReason(class string, statusCode int, detail string) string {
	reason := "poll failed: " + class
	if statusCode > 0 {
		reason = fmt.Sprintf("poll failed: %s (HTTP %d)", class, statusCode)
	}
	if strings.TrimSpace(detail) != "" {
		reason += ": " + strings.TrimSpace(detail)
	}
	return reason
}

func recordPluginPollFailure(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, fromStatus model.TaskStatus, class string, statusCode int, detail string) error {
	if task == nil {
		return nil
	}
	task.PrivateData.PollFailures++
	if class == pollClassUnrecognized || class == pollClassHookError {
		logger.LogWarn(ctx, fmt.Sprintf("task %s plugin poll %s (failures=%d, http=%d): %s", task.TaskID, class, task.PrivateData.PollFailures, statusCode, detail))
	}
	if constant.TaskPollMaxFailures > 0 && task.PrivateData.PollFailures >= constant.TaskPollMaxFailures {
		return failPluginTaskFromPoll(ctx, adaptor, task, fromStatus, pluginPollFailureReason(class, statusCode, detail))
	}
	_, err := task.UpdateWithStatus(fromStatus)
	return err
}

func recordPluginPollFailureForTasks(ctx context.Context, adaptor TaskPollingAdaptor, tasks []*model.Task, class string, statusCode int, detail string) error {
	var firstErr error
	for _, task := range tasks {
		if err := recordPluginPollFailure(ctx, adaptor, task, task.Status, class, statusCode, detail); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func failPluginTaskFromPoll(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, fromStatus model.TaskStatus, reason string) error {
	if task == nil {
		return nil
	}
	task.Status = model.TaskStatusFailure
	task.Progress = taskcommon.ProgressComplete
	task.FailReason = reason
	if task.FinishTime == 0 {
		task.FinishTime = time.Now().Unix()
	}
	won, err := task.UpdateWithStatus(fromStatus)
	if err != nil || !won {
		return err
	}
	if task.Quota != 0 || taskNeedsBillingSettlement(task) {
		RefundTaskQuota(ctx, task, reason)
	} else if err := model.UpsertSeedanceTaskLog(task); err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("upsert Seedance task log after plugin poll failure for %s failed: %v", task.TaskID, err))
	}
	reportFinalTask(task)
	DispatchTaskCallback(ctx, task)
	return nil
}

func failPluginTasksFromPoll(ctx context.Context, adaptor TaskPollingAdaptor, tasks []*model.Task, reason string) error {
	var firstErr error
	for _, task := range tasks {
		if err := failPluginTaskFromPoll(ctx, adaptor, task, task.Status, reason); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// bulkFailedTasks returns tasks corresponding to upstream identifiers so bulk
// polling failures can still trigger request-plugin final callbacks.
func bulkFailedTasks(upstreamIDs []string, tasks map[string]*model.Task) []*model.Task {
	failed := make([]*model.Task, 0, len(upstreamIDs))
	for _, upstreamID := range upstreamIDs {
		if task := tasks[upstreamID]; task != nil {
			failed = append(failed, task)
		}
	}
	return failed
}

// settleTaskBillingOnComplete 任务完成时的统一计费调整。
// 优先级：1. 冻结的视频表达式 + 上游实际用量 → 统一重算
//
//  2. adaptor.AdjustBillingOnComplete 返回正数 → 使用 adaptor 计算的额度
//  3. 上游返回 token 用量 → 按历史渠道计费口径重算
//  4. 都不满足 → 保持预扣额度不变
func settleTaskBillingOnComplete(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, taskResult *relaycommon.TaskInfo) {
	if task == nil || taskResult == nil {
		return
	}
	// 任务快照声明用量表达式时，原生适配器和 JS 适配器使用同一结算链路；不能落入
	// Seedance/Ark 的视频时长或 completion token 兼容分支。
	if task.PrivateData.BillingContext != nil {
		if snapshot := task.PrivateData.BillingContext.TieredBillingSnapshot; snapshot != nil && snapshot.TaskUsageBilling {
			settleTaskUsageFacts(ctx, task, taskResult)
			return
		}
		if snapshot := task.PrivateData.BillingContext.TieredSnapshot; snapshot != nil && snapshot.TaskUsageBilling {
			settleTaskUsageFacts(ctx, task, taskResult)
			return
		}
	}
	if bc := task.PrivateData.BillingContext; bc != nil && bc.TieredBillingSnapshot != nil {
		if bc.BillingUsageType == relaycommon.TaskBillingUsageTypeVideoDuration &&
			taskResult.BillingDuration > 0 && strings.TrimSpace(taskResult.BillingResolution) != "" {
			RecalculateTaskQuotaByVideoUsage(ctx, task, taskResult)
			return
		}
		billingTokens := taskResult.CompletionTokens
		if billingTokens <= 0 {
			billingTokens = taskResult.TotalTokens
		}
		if billingTokens > 0 {
			RecalculateTaskQuotaByTokens(ctx, task, billingTokens)
		} else {
			logger.LogWarn(ctx, fmt.Sprintf("任务 %s 表达式计费缺少上游可结算用量，保留预扣额度", task.TaskID))
		}
		return
	}
	// 0. 按次计费的任务不做差额结算
	if bc := task.PrivateData.BillingContext; bc != nil && bc.PerCallBilling {
		logger.LogInfo(ctx, fmt.Sprintf("任务 %s 按次计费，跳过差额结算", task.TaskID))
		if taskNeedsBillingSettlement(task) {
			persistTaskBillingSettlement(ctx, task)
		}
		return
	}
	// 1. 优先让 adaptor 决定最终额度
	if actualQuota := adaptor.AdjustBillingOnComplete(task, taskResult); actualQuota > 0 {
		RecalculateTaskQuota(ctx, task, actualQuota, "adaptor计费调整")
		return
	}
	// 2. 回退到 token 重算。部分 Seedance 上游的结算契约只使用 completion_tokens。
	billingTokens := taskBillingTokenCount(task, taskResult)
	if billingTokens > 0 {
		RecalculateTaskQuotaByTokens(ctx, task, billingTokens)
		return
	}
	// 3. 原计费策略不需要差额调整，确认保留已扣额度。
	if taskNeedsBillingSettlement(task) {
		persistTaskBillingSettlement(ctx, task)
	}
}

func taskBillingTokenCount(task *model.Task, taskResult *relaycommon.TaskInfo) int {
	if task == nil || taskResult == nil {
		return 0
	}
	if task.Platform == constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeVVDance)) ||
		task.Platform == constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSeedanceBearer)) ||
		task.Platform == constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeAIPing)) ||
		task.Platform == constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeDXSeedance)) ||
		task.Platform == constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSophnet)) ||
		task.Platform == constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeMLSVNEX)) {
		return taskResult.CompletionTokens
	}
	return taskResult.TotalTokens
}
