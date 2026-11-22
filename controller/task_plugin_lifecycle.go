package controller

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// taskPluginRequestUsesNativeLifecycle 判断请求是否已被插件动态路由接管。
// 普通统一视频和 Ark 请求不设置这些上下文键，因此继续使用历史生命周期。
func taskPluginRequestUsesNativeLifecycle(c *gin.Context) bool {
	if c == nil {
		return false
	}
	if _, exists := c.Get(pluginruntime.ContextKeyPinnedRoute); exists {
		return true
	}
	value, exists := c.Get(pluginruntime.ContextKeyPinnedEndpoint)
	if !exists {
		return false
	}
	pinned, ok := value.(pluginruntime.PinnedEndpoint)
	return ok && (pinned.Protocol == "openai_video" || pinned.Protocol == "minimax_video") && pinned.Operation.Name == "create"
}

// relayTaskPluginNative 是官方插件原生路由的入口。
// 当前统一视频入口不经过此函数，避免两套路由和素材编排互相覆盖。
func relayTaskPluginNative(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		respondTaskSubmissionError(c, service.TaskErrorWrapperLocal(err, "gen_relay_info_failed", http.StatusInternalServerError))
		return
	}
	if action := c.GetString("task_action"); action != "" {
		relayInfo.Action = action
	}
	if taskErr := relay.ResolveOriginTask(c, relayInfo); taskErr != nil {
		respondTaskSubmissionError(c, taskErr)
		return
	}
	if taskErr := relay.ApplyOriginTaskAffinity(c, relayInfo); taskErr != nil {
		respondTaskSubmissionError(c, taskErr)
		return
	}
	if relayconstant.IsOfficialVideoTaskCollectionPath(c.Request.URL.Path) {
		// 插件原生路由仍需经过统一素材编排。这样 /api/v3 的 Seedance 请求会
		// 复用 asset:// 解析、实时选路、跨渠道懒性重传和历史绑定恢复。
		// resolveVideoAssetsForTask 会替换底层 HTTP body，但插件路由已经在
		// PrepareTaskPluginRoute 阶段完成了一次解码，因此必须刷新插件请求视图，
		// 否则插件仍会把旧的素材引用转换到上游。
		if taskErr := resolveVideoAssetsForTask(c, relayInfo); taskErr != nil {
			respondTaskSubmissionError(c, taskErr)
			return
		}
		// 没有公开素材引用时，解析器只会恢复原始 body，不需要再次运行插件解码。
		// 只有发生素材映射或目标库 URL 转换时才刷新，避免给纯文本任务增加额外
		// 的插件执行和副作用。
		if len(c.GetStringMapString("video_asset_params")) > 0 {
			if taskErr := middleware.RefreshTaskPluginRequest(c); taskErr != nil {
				respondTaskSubmissionError(c, taskErr)
				return
			}
		}
	}
	outcome, taskErr := executeTaskSubmission(c, relayInfo)
	if taskErr != nil {
		respondTaskSubmissionError(c, taskErr)
		return
	}
	presentTaskSubmission(c, outcome)
}

// RelayTaskPluginEndpoint routes claimed protocol requests through the
// generation-pinned plugin bridge. Unclaimed traffic remains on the supplied
// historical handler.
func RelayTaskPluginEndpoint(c *gin.Context, fallback gin.HandlerFunc) {
	pinnedValue, exists := c.Get(pluginruntime.ContextKeyPinnedEndpoint)
	if !exists {
		fallback(c)
		return
	}
	pinned, ok := pinnedValue.(pluginruntime.PinnedEndpoint)
	if !ok || pinned.Plugin == nil || pinned.Generation == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{
			"message": "Task protocol request failed",
			"code":    "task_protocol_error",
		}})
		return
	}
	if pinned.Protocol != "openai_responses" {
		fallback(c)
		return
	}
	serveTaskPluginProtocol(c, pinned, defaultPluginProtocolBridgeDeps())
}

type taskSubmissionOutcome struct {
	Result    *relay.TaskSubmitResult
	Task      *model.Task
	RelayInfo *relaycommon.RelayInfo
}

// taskReportError 将任务提交错误转换为请求插件报告使用的统一错误结构。
// 客户端未收到错误时返回 nil，避免把成功请求记录为失败。
func taskReportError(taskErr *taskdto.TaskError) *types.NewAPIError {
	if taskErr == nil {
		return nil
	}
	err := taskErr.Error
	if err == nil {
		err = errors.New(taskErr.Message)
	}
	return types.NewErrorWithStatusCode(err, types.ErrorCode(taskErr.Code), taskErr.StatusCode)
}

// executeTaskSubmission is used only by the official plugin lifecycle. The
// existing unified-video controller keeps its established submission path.
func executeTaskSubmission(c *gin.Context, relayInfo *relaycommon.RelayInfo) (*taskSubmissionOutcome, *taskdto.TaskError) {
	return executeTaskSubmissionWith(c, relayInfo, relay.RelayTaskSubmit)
}

type taskSubmitAttempt func(*gin.Context, *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *taskdto.TaskError)

func executeTaskSubmissionWith(
	c *gin.Context,
	relayInfo *relaycommon.RelayInfo,
	submit taskSubmitAttempt,
) (*taskSubmissionOutcome, *taskdto.TaskError) {
	diagnostics := newTaskPluginSubmitDiagnostics(c)
	diagnostics.start(relayInfo)
	var result *relay.TaskSubmitResult
	var taskErr *taskdto.TaskError
	durable := false
	stage := "start"
	defer func() {
		if !durable && relayInfo.Billing != nil {
			diagnostics.refund(stage)
			relayInfo.Billing.Refund(c)
		}
	}()

	if requestErr := c.Request.Context().Err(); requestErr != nil {
		diagnostics.cancelled("before_attempt", 0)
		return nil, service.TaskErrorWrapperLocal(requestErr, "request_cancelled", http.StatusRequestTimeout)
	}
	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: c.Request.URL.Path,
		Retry:       common.GetPointer(0),
	}

	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
		stage = "select_channel"
		if requestErr := c.Request.Context().Err(); requestErr != nil {
			diagnostics.cancelled("before_attempt", retryParam.GetRetry()+1)
			taskErr = service.TaskErrorWrapperLocal(requestErr, "request_cancelled", http.StatusRequestTimeout)
			break
		}

		var selected *model.Channel
		if locked, ok := relayInfo.LockedChannel.(*model.Channel); ok && locked != nil {
			selected = locked
			if retryParam.GetRetry() > 0 {
				if setupErr := middleware.SetupContextForSelectedChannel(c, selected, relayInfo.OriginModelName); setupErr != nil {
					taskErr = service.TaskErrorWrapperLocal(setupErr.Err, "setup_locked_channel_failed", http.StatusInternalServerError)
					break
				}
			}
		} else {
			var channelErr *types.NewAPIError
			selected, channelErr = getChannel(c, relayInfo, retryParam)
			if channelErr != nil {
				taskErr = service.TaskErrorWrapperLocal(channelErr.Err, "get_channel_failed", http.StatusInternalServerError)
				break
			}
		}
		diagnostics.attempt(retryParam.GetRetry()+1, selected, relayInfo.LockedChannel != nil)
		addUsedChannel(c, selected.Id)

		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			stage = "read_body"
			status := http.StatusBadRequest
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				status = http.StatusRequestEntityTooLarge
			}
			taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", status)
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		stage = "submit"
		// 每次渠道尝试重新捕获上游 ID，避免失败重试串用上一渠道的请求标识。
		c.Set(common.UpstreamRequestIdKey, "")
		result, taskErr = submit(c, relayInfo)
		// 受理结果不明时复用统一任务判定，避免原生接口重试创建重复任务。
		taskErr = normalizeTaskSubmitOutcome(c, result, taskErr)
		if requestErr := c.Request.Context().Err(); requestErr != nil {
			diagnostics.cancelled("after_submit", retryParam.GetRetry()+1)
			taskErr = service.TaskErrorWrapperLocal(requestErr, "request_cancelled", http.StatusRequestTimeout)
			break
		}
		if taskErr == nil {
			diagnostics.attemptSucceeded(retryParam.GetRetry()+1, result)
			break
		}

		attempt := captureAttemptSnapshot(c, selected, retryParam)
		decision := decideTaskRetry(c, relayInfo, taskErr, common.RetryTimes-retryParam.GetRetry())
		attempt.Finish(decision, relayInfo)
		attempt.ClientStatusCode = taskErr.StatusCode
		if !taskErr.LocalError {
			apiErr := types.NewOpenAIError(taskErr.Error, types.ErrorCodeBadResponseStatusCode, taskErr.StatusCode)
			if taskErr.Code == "fail_to_fetch_task" && constant.ErrorLogEnabled && constant.ErrorLogDetailEnabled &&
				taskErr.StatusCode >= http.StatusBadRequest && taskErr.StatusCode < http.StatusInternalServerError {
				apiErr.SetResponseBody(service.TruncateForErrorDetail([]byte(taskErr.Error.Error())))
			}
			taskErr.UsageErrorLogged = processChannelError(c,
				*types.NewChannelError(selected.Id, selected.Type, selected.Name, selected.ChannelInfo.IsMultiKey,
					common.GetContextKeyString(c, constant.ContextKeyChannelKey), selected.GetAutoBan()),
				apiErr,
				relayInfo, attempt, decision, true)
		}
		diagnostics.attemptFailed(retryParam.GetRetry()+1, selected, taskErr, decision.WillRetry)
		if !decision.WillRetry {
			break
		}
	}

	if taskErr != nil {
		diagnostics.failed(stage, "task_error", taskErr, false)
		return nil, taskErr
	}
	if result == nil {
		taskErr = service.TaskErrorWrapperLocal(errors.New("task submission returned no result"), "task_submit_failed", http.StatusInternalServerError)
		diagnostics.failed("submit", "missing_result", taskErr, false)
		return nil, taskErr
	}
	if requestErr := c.Request.Context().Err(); requestErr != nil {
		diagnostics.cancelled("before_reserve", retryParam.GetRetry()+1)
		return nil, service.TaskErrorWrapperLocal(requestErr, "request_cancelled", http.StatusRequestTimeout)
	}

	if relayInfo.Billing != nil {
		stage = "reserve"
		diagnostics.reserve("reserve_start", result.Quota)
		if reserveErr := relayInfo.Billing.Reserve(result.Quota); reserveErr != nil {
			taskErr = service.TaskErrorWrapperLocal(errors.New("insufficient quota for adjusted task cost"), string(types.ErrorCodeInsufficientUserQuota), http.StatusForbidden)
			diagnostics.failed("reserve", "insufficient_quota", taskErr, false)
			return nil, taskErr
		}
		diagnostics.reserve("reserve_complete", result.Quota)
	}
	if requestErr := c.Request.Context().Err(); requestErr != nil {
		diagnostics.cancelled("before_insert", retryParam.GetRetry()+1)
		return nil, service.TaskErrorWrapperLocal(requestErr, "request_cancelled", http.StatusRequestTimeout)
	}

	stage = "insert"
	task := model.InitTask(result.Platform, relayInfo)
	task.PrivateData.Execution = service.TaskExecutionSnapshotFromContext(c)
	task.PrivateData.UpstreamTaskID = result.UpstreamTaskID
	task.PrivateData.BillingSource = relayInfo.BillingSource
	task.PrivateData.SubscriptionId = relayInfo.SubscriptionId
	task.PrivateData.TokenId = relayInfo.TokenId
	task.PrivateData.NodeName = common.NodeName
	task.PrivateData.BillingContext = &model.TaskBillingContext{
		ModelPrice:            relayInfo.PriceData.ModelPrice,
		GroupRatio:            relayInfo.PriceData.GroupRatioInfo.GroupRatio,
		ModelRatio:            relayInfo.PriceData.ModelRatio,
		OtherRatios:           relayInfo.PriceData.OtherRatios(),
		OriginModelName:       relayInfo.OriginModelName,
		PerCallBilling:        common.StringsContains(constant.TaskPricePatches, relayInfo.OriginModelName) || relayInfo.PriceData.UsePrice,
		TieredBillingSnapshot: relayInfo.TieredBillingSnapshot,
	}
	task.Quota = result.Quota
	task.Data = result.TaskData
	if len(result.PluginState) > 0 {
		task.PrivateData.PluginState = result.PluginState
	}
	task.Action = relayInfo.Action
	if immediate := result.Immediate; immediate != nil {
		task.Status = model.TaskStatus(immediate.Status)
		task.Progress = immediate.Progress
		if immediate.Status == model.TaskStatusSuccess || immediate.Status == model.TaskStatusFailure {
			task.FinishTime = time.Now().Unix()
		}
		if immediate.Status == model.TaskStatusFailure {
			task.FailReason = immediate.Reason
		}
		if immediate.Url != "" {
			task.PrivateData.ResultURL = immediate.Url
		} else if immediate.Status == model.TaskStatusSuccess {
			task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
		}
	}
	diagnostics.insertStart(task)
	if insertErr := task.InsertWithContext(c.Request.Context()); insertErr != nil {
		taskErr = service.TaskErrorWrapperLocal(errors.New("failed to persist task"), "task_insert_failed", http.StatusInternalServerError)
		diagnostics.failed("insert", "database_error", taskErr, false)
		return nil, taskErr
	}
	durable = true
	stage = "settle"
	diagnostics.durable(task)
	upstreamRequestID := c.GetString(common.UpstreamRequestIdKey)
	if upstreamRequestID == "" && relayInfo.TaskRelayInfo != nil {
		upstreamRequestID = relayInfo.TaskRelayInfo.UpstreamRequestID
	}
	logger.LogInfo(c, fmt.Sprintf(
		"task_submit_success channel_id=%d channel_name=%q plugin=%q platform=%q model=%q public_task_id=%q upstream_task_id=%q upstream_request_id=%q",
		task.ChannelId,
		c.GetString("channel_name"),
		c.GetString("expected_task_plugin_key"),
		task.Platform,
		relayInfo.OriginModelName,
		task.TaskID,
		task.PrivateData.UpstreamTaskID,
		upstreamRequestID,
	))
	diagnostics.settleStart(task, result.Quota)

	if settleErr := service.SettleBilling(c, relayInfo, result.Quota); settleErr != nil {
		taskErr = service.TaskErrorWrapperLocal(errors.New("failed to settle task billing"), "task_billing_settlement_failed", http.StatusInternalServerError)
		diagnostics.failed("settle", "billing_error", taskErr, true)
		return nil, taskErr
	}
	service.LogTaskConsumption(c, relayInfo, task)
	diagnostics.complete(task, result.Quota)
	return &taskSubmissionOutcome{Result: result, Task: task, RelayInfo: relayInfo}, nil
}

func presentTaskSubmission(c *gin.Context, outcome *taskSubmissionOutcome) {
	if outcome == nil || outcome.Task == nil || outcome.RelayInfo == nil {
		respondTaskSubmissionError(c, service.TaskErrorWrapperLocal(errors.New("task submission outcome is empty"), "task_submit_failed", http.StatusInternalServerError))
		return
	}
	// 流式提交已经由适配器写入客户端时，任务 presenter 只负责收尾，不能再追加 JSON wrapper。
	if c.Writer.Written() {
		return
	}
	if ratios := outcome.RelayInfo.PriceData.OtherRatios(); ratios != nil {
		if encoded, err := common.Marshal(ratios); err == nil {
			c.Header("X-New-Api-Other-Ratios", string(encoded))
		}
	} else {
		c.Header("X-New-Api-Other-Ratios", "{}")
	}
	if pinnedValue, exists := c.Get(pluginruntime.ContextKeyPinnedRoute); exists {
		if pinned, ok := pinnedValue.(pluginruntime.PinnedRoute); ok && pinned.Plugin != nil && pinned.Route.Render != "" {
			presentationTask := *outcome.Task
			if outcome.Result != nil && len(outcome.Result.PresentationData) > 0 {
				// 临时副本沿用公开 ID 重写与权限边界，不改变已经落库的任务摘要。
				presentationTask.Data = outcome.Result.PresentationData
			}
			view, err := service.BuildTaskPluginView(&presentationTask)
			requestValue, _ := c.Get(pluginruntime.ContextKeyRouteRequest)
			requestContext, _ := requestValue.(pluginruntime.RouteRequestContext)
			if err == nil {
				viewValue, valueErr := taskPluginProtocolJSONValue(view)
				if valueErr == nil {
					if body, callErr := pinned.Plugin.Engine.CallPath(c.Request.Context(), "native", []string{pinned.Route.Render}, requestContext.JSValue(), viewValue); callErr == nil {
						newTaskPluginSubmitDiagnostics(c).present(outcome.Task, "native_presenter")
						if replyErr := middleware.WriteNativeReply(c, http.StatusOK, body); replyErr == nil {
							return
						}
						logger.LogError(c, "task plugin native submit presenter returned an invalid reply")
					}
				}
			}
			logger.LogError(c, "task plugin native submit presenter failed")
		}
	}
	if pinnedValue, exists := c.Get(pluginruntime.ContextKeyPinnedEndpoint); exists {
		if pinned, ok := pinnedValue.(pluginruntime.PinnedEndpoint); ok && pinned.Protocol == "minimax_video" && pinned.Operation.Name == "create" {
			renderMiniMaxVideoTask(c, pinned, outcome.Task, "renderCreated")
			return
		}
		if pinned, ok := pinnedValue.(pluginruntime.PinnedEndpoint); ok && pinned.Protocol == "openai_video" && pinned.Operation.Name == "create" {
			newTaskPluginSubmitDiagnostics(c).present(outcome.Task, "openai_video_create")
			c.JSON(http.StatusOK, outcome.Task.ToOpenAIVideo())
			return
		}
	}
	newTaskPluginSubmitDiagnostics(c).present(outcome.Task, "host_fallback")
	createdAt := outcome.Task.CreatedAt
	if createdAt == 0 {
		createdAt = outcome.Task.SubmitTime
	}
	c.JSON(http.StatusOK, gin.H{
		"id":         outcome.Task.TaskID,
		"task_id":    outcome.Task.TaskID,
		"status":     "queued",
		"model":      outcome.RelayInfo.OriginModelName,
		"created_at": createdAt,
	})
}

func respondTaskSubmissionError(c *gin.Context, taskErr *taskdto.TaskError) {
	newTaskPluginSubmitDiagnostics(c).presentError(taskErr)
	recordTaskSubmissionErrorLog(c, taskErr)
	if middleware.RespondTaskPluginError(c, taskErr) {
		return
	}
	respondTaskError(c, taskErr)
}

// RetrieveMiniMaxVideoTask 按当前用户的任务记录选择插件，不再由客户端指定供应商路径。
func RetrieveMiniMaxVideoTask(c *gin.Context) {
	task, exists, err := model.GetByTaskId(common.GetContextKeyInt(c, constant.ContextKeyUserId), c.Param("task_id"))
	if err != nil {
		logger.LogError(c, "MiniMax video task lookup failed: "+err.Error())
		respondPluginProtocolError(c, http.StatusInternalServerError, "task_lookup_failed", "Task query failed")
		return
	}
	if !exists || task == nil {
		respondPluginProtocolError(c, http.StatusNotFound, "task_not_found", "Task not found")
		return
	}
	plugin, generation, found := resolveTaskPluginForProtocolRetrieve(task.Platform)
	if !found || plugin == nil {
		respondPluginProtocolError(c, http.StatusNotFound, "task_not_found", "Task not found")
		return
	}
	// WARNING：同平台的其他任务不能被投影成 MiniMax H3 原生任务。
	claimed := false
	for _, claim := range plugin.Meta.Protocols {
		if claim.Name == "minimax_video" && (len(claim.Models) == 0 || slices.Contains(claim.Models, task.Properties.UpstreamModelName) || slices.Contains(claim.Models, task.Properties.OriginModelName)) {
			claimed = true
			break
		}
	}
	if !claimed {
		respondPluginProtocolError(c, http.StatusNotFound, "task_not_found", "Task not found")
		return
	}
	c.Header("Cache-Control", "private, no-store")
	pinned := pluginruntime.PinnedEndpoint{Plugin: plugin, Generation: generation, Protocol: "minimax_video", Model: task.Properties.OriginModelName}
	renderMiniMaxVideoTask(c, pinned, task, "render")
}

// renderMiniMaxVideoTask 复用插件的官方报文投影；具体结果地址由插件按任务渠道和上游响应决定。
func renderMiniMaxVideoTask(c *gin.Context, pinned pluginruntime.PinnedEndpoint, task *model.Task, renderer string) {
	view, err := service.BuildTaskPluginView(task)
	if err != nil {
		respondPluginProtocolError(c, http.StatusInternalServerError, "task_protocol_error", "Task response unavailable")
		return
	}
	value, err := taskPluginProtocolJSONValue(view)
	if err != nil {
		respondPluginProtocolError(c, http.StatusInternalServerError, "task_protocol_error", "Task response unavailable")
		return
	}
	request := pluginruntime.ProtocolRequestContext{
		RouteRequestContext: pluginruntime.RouteRequestContext{Path: c.Request.URL.Path, Method: c.Request.Method, Params: map[string]string{"task_id": task.TaskID}, Body: map[string]any{"kind": "none"}},
		Protocol:            pinned.Protocol, Model: pinned.Model,
	}
	ctx := request.JSValue()
	for _, claim := range pinned.Plugin.Meta.Protocols {
		if claim.Name != pinned.Protocol || !claim.Artifacts || renderer != "render" {
			continue
		}
		ctx, err = taskPluginProtocolRendererContext(request, pinned, task, service.BuildTaskArtifactContentURL)
		if err != nil {
			logger.LogError(c, "MiniMax video artifact projection failed: "+err.Error())
			respondPluginProtocolError(c, http.StatusInternalServerError, "task_protocol_error", "Task response unavailable")
			return
		}
		break
	}
	body, err := pinned.Plugin.Engine.CallPath(c.Request.Context(), "protocols", []string{pinned.Protocol, renderer}, ctx, value)
	if err != nil {
		logger.LogError(c, "MiniMax video presenter failed: "+err.Error())
		respondPluginProtocolError(c, http.StatusInternalServerError, "task_protocol_error", "Task response unavailable")
		return
	}
	logger.LogDebug(c, "task_plugin subsystem=protocol event=render_complete plugin=%q protocol=minimax_video public_task_id=%q renderer=%q", pinned.Plugin.Meta.Key, task.TaskID, renderer)
	c.JSON(http.StatusOK, body)
}
