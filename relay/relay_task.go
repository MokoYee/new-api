package relay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	kittypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type TaskSubmitResult struct {
	UpstreamTaskID   string
	TaskData         []byte
	ClientResponse   any
	Platform         constant.TaskPlatform
	Quota            int
	Immediate        *relaycommon.TaskInfo
	PluginState      []byte
	PresentationData []byte
	//PerCallPrice   types.PriceData
}

var upstreamVideoAssetIDPattern = regexp.MustCompile(`(?i)\b(?:asset|material|dla)-[a-z0-9][a-z0-9._-]*\b`)
var taskFailureURLPattern = regexp.MustCompile(`(?i)\b(?:https?|wss?)://[^\s"<>{}]+`)

// ResolveOriginTask 处理基于已有任务的提交（remix / continuation）：
// 查找原始任务、从中提取模型名称、将渠道锁定到原始任务的渠道
// （通过 info.LockedChannel，重试时复用同一渠道并轮换 key），
// 以及提取 OtherRatios（时长、分辨率）。
// 该函数在控制器的重试循环之前调用一次，其结果通过 info 字段和上下文持久化。
func ResolveOriginTask(c *gin.Context, info *relaycommon.RelayInfo) *taskdto.TaskError {
	// 检测 remix action
	path := c.Request.URL.Path
	if strings.Contains(path, "/v1/videos/") && strings.HasSuffix(path, "/remix") {
		info.Action = constant.TaskActionRemix
	}

	// 提取 remix 任务的 video_id
	if info.Action == constant.TaskActionRemix {
		videoID := c.Param("video_id")
		if strings.TrimSpace(videoID) == "" {
			return service.TaskErrorWrapperLocal(fmt.Errorf("video_id is required"), "invalid_request", http.StatusBadRequest)
		}
		info.OriginTaskID = videoID
	}

	if info.OriginTaskID == "" {
		return nil
	}

	// 查找原始任务
	originTask, exist, err := model.GetByTaskId(info.UserId, info.OriginTaskID)
	if err != nil {
		return service.TaskErrorWrapper(err, "get_origin_task_failed", http.StatusInternalServerError, common.UpstreamAddresses(c)...)
	}
	if !exist {
		return service.TaskErrorWrapperLocal(errors.New("task_origin_not_exist"), "task_not_exist", http.StatusBadRequest)
	}

	// 从原始任务推导模型名称
	if info.OriginModelName == "" {
		if originTask.Properties.OriginModelName != "" {
			info.OriginModelName = originTask.Properties.OriginModelName
		} else if originTask.Properties.UpstreamModelName != "" {
			info.OriginModelName = originTask.Properties.UpstreamModelName
		} else {
			var taskData map[string]any
			_ = common.Unmarshal(originTask.Data, &taskData)
			if m, ok := taskData["model"].(string); ok && m != "" {
				info.OriginModelName = m
			}
		}
	}

	// 锁定到原始任务的渠道（重试时复用同一渠道，轮换 key）
	ch, err := model.GetChannelById(originTask.ChannelId, true)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "channel_not_found", http.StatusBadRequest)
	}
	if ch.Status != common.ChannelStatusEnabled {
		return service.TaskErrorWrapperLocal(errors.New("the channel of the origin task is disabled"), "task_channel_disable", http.StatusBadRequest)
	}
	info.LockedChannel = ch

	if originTask.ChannelId != info.ChannelId {
		key, _, newAPIError := ch.GetNextEnabledKey()
		if newAPIError != nil {
			return service.TaskErrorWrapper(newAPIError, "channel_no_available_key", newAPIError.StatusCode, common.UpstreamAddresses(c)...)
		}
		common.SetContextKey(c, constant.ContextKeyChannelKey, key)
		common.SetContextKey(c, constant.ContextKeyChannelType, ch.Type)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, ch.GetBaseURL())
		common.SetContextKey(c, constant.ContextKeyChannelId, originTask.ChannelId)

		info.ChannelBaseUrl = ch.GetBaseURL()
		info.ChannelId = originTask.ChannelId
		info.ChannelType = ch.Type
		info.ApiKey = key
	}

	// 提取 remix 参数（时长、分辨率 → OtherRatios）
	if info.Action == constant.TaskActionRemix {
		if originTask.PrivateData.BillingContext != nil {
			// 新的 remix 逻辑：直接从原始任务的 BillingContext 中提取 OtherRatios（如果存在）
			for s, f := range originTask.PrivateData.BillingContext.OtherRatios {
				info.PriceData.AddOtherRatio(s, f)
			}
		} else {
			// 旧的 remix 逻辑：直接从 task data 解析 seconds 和 size（如果存在）
			var taskData map[string]any
			_ = common.Unmarshal(originTask.Data, &taskData)
			secondsStr, _ := taskData["seconds"].(string)
			seconds, _ := strconv.Atoi(secondsStr)
			if seconds <= 0 {
				seconds = 4
			}
			// 历史任务数据可能包含未经校验的时长，作为计费乘数前必须钳制
			if seconds > relaycommon.MaxTaskDurationSeconds {
				seconds = relaycommon.MaxTaskDurationSeconds
			}
			sizeStr, _ := taskData["size"].(string)
			info.PriceData.AddOtherRatio("seconds", float64(seconds))
			info.PriceData.AddOtherRatio("size", 1)
			if sizeStr == "1792x1024" || sizeStr == "1024x1792" {
				info.PriceData.AddOtherRatio("size", 1.666667)
			}
		}
	}

	return nil
}

// ApplyChannelPin copies plugin-declared origin-task facts from the prepare
// context onto RelayInfo and, when the resolved pin retries on the same
// channel, writes LockedChannel. ResolveOriginTask is unchanged.
func ApplyChannelPin(c *gin.Context, info *relaycommon.RelayInfo) *taskdto.TaskError {
	if info == nil {
		return nil
	}
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}
	if tasks, ok := common.GetContextKeyType[[]*model.Task](c, constant.ContextKeyOriginTasks); ok {
		refs := make([]relaycommon.OriginTaskRef, 0, len(tasks))
		for _, task := range tasks {
			if task == nil {
				continue
			}
			refs = append(refs, relaycommon.OriginTaskRef{
				TaskID:         task.TaskID,
				UpstreamTaskID: task.GetUpstreamTaskID(),
				Action:         task.Action,
				Status:         string(task.Status),
				Data:           append([]byte(nil), task.Data...),
			})
		}
		info.OriginTasks = refs
	}
	pin, found, _ := service.GetChannelConstraints(c).ResolvedPin()
	if !found || pin.RetryMode != taskdto.PinRetrySameChannel {
		return nil
	}
	ch, err := model.CacheGetChannel(pin.ChannelId)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "origin_task_channel_disabled", http.StatusBadRequest)
	}
	if ch.Status != common.ChannelStatusEnabled {
		return service.TaskErrorWrapperLocal(errors.New("the channel of the origin task is disabled"), "origin_task_channel_disabled", http.StatusBadRequest)
	}
	info.LockedChannel = ch
	return nil
}

// ApplyOriginTaskAffinity is the compatibility name for ApplyChannelPin.
func ApplyOriginTaskAffinity(c *gin.Context, info *relaycommon.RelayInfo) *taskdto.TaskError {
	return ApplyChannelPin(c, info)
}

// RelayTaskSubmit 完成 task 提交的全部流程（每次尝试调用一次）：
// 刷新渠道元数据 → 确定 platform/adaptor → 验证请求 →
// 估算计费(EstimateBilling) → 计算价格 → 预扣费（重试时补足差额）→
// 构建/发送/解析上游请求 → 提交后计费调整(AdjustBillingOnSubmit)。
// 控制器负责 defer Refund 和成功后 Settle。
func RelayTaskSubmit(c *gin.Context, info *relaycommon.RelayInfo) (*TaskSubmitResult, *taskdto.TaskError) {
	info.InitChannelMeta(c)

	// The attempt's late request plugins see the client body before it is
	// validated and priced; a changed body is decoded again.
	if changed, apiErr := requestplugin.TaskAttempt(c, info); apiErr != nil {
		return nil, requestplugin.TaskError(apiErr)
	} else if changed {
		if taskErr := middleware.RefreshTaskPluginRequest(c); taskErr != nil {
			return nil, taskErr
		}
	}

	// 1. 确定 platform → 创建适配器 → 验证请求
	platform := constant.TaskPlatform(c.GetString("platform"))
	if platform == "" {
		platform = GetTaskPlatform(c)
	}
	platform, adaptor := getTaskAdaptorForRequest(c, platform)
	if adaptor == nil {
		code, message := TaskPlatformUnavailableError(platform)
		return nil, service.TaskErrorWrapperLocal(errors.New(message), code, http.StatusBadRequest)
	}
	// buildSubmitRequest runs during validation and the unreleased plugin
	// contract exposes this host-generated id to that hook.
	if info.PublicTaskID == "" {
		if relayconstant.IsVolcArkVideoTaskCollectionPath(c.Request.URL.Path) {
			info.PublicTaskID = model.GenerateVolcArkTaskID()
		} else {
			info.PublicTaskID = model.GenerateTaskID()
		}
	}
	adaptor.Init(info)
	// Plugin submit hooks run during ValidateRequestAndSetAction and cache the
	// upstream body. OriginModelName is already seeded on that line (protocol
	// resolved_task_model, legacy submit, or GenRelayInfo original_model), so
	// map before validation. The empty-name CoverTaskActionToModelName
	// synthesis happens after validate and cannot move; skip the late block
	// when early mapping ran so a chain is never applied twice.
	mappedBeforeValidate := info.OriginModelName != ""
	if mappedBeforeValidate {
		info.UpstreamModelName = info.OriginModelName
		if err := helper.ModelMappedHelper(c, info, nil); err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "model_mapping_failed", http.StatusBadRequest)
		}
	}
	if taskErr := adaptor.ValidateRequestAndSetAction(c, info); taskErr != nil {
		return nil, taskErr
	}

	// 2. 确定模型名称
	modelName := info.OriginModelName
	if modelName == "" {
		modelName = service.CoverTaskActionToModelName(platform, info.Action)
	}

	// 2.5 应用渠道的模型映射（与同步任务对齐）。已在验证前完成时禁止
	// 再次映射，否则链式映射可能把上游模型继续改写。
	if !mappedBeforeValidate {
		info.OriginModelName = modelName
		info.UpstreamModelName = modelName
		if err := helper.ModelMappedHelper(c, info, nil); err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "model_mapping_failed", http.StatusBadRequest)
		}
	}
	if info.TaskRelayInfo != nil {
		// RelayInfo 会跨渠道重试复用，适配器专属的终态结算语义必须由本次尝试重新声明。
		info.TaskRelayInfo.BillingUsageType = ""
	}
	if err := helper.PrepareVideoTaskBillingRequest(c, info); err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "invalid_billing_request", http.StatusBadRequest)
	}
	if preparer, ok := adaptor.(channel.TaskBillingRequestPreparer); ok {
		if err := preparer.PrepareBillingRequest(c, info); err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "invalid_billing_request", http.StatusBadRequest)
		}
	}

	// 3. 预生成公开 task ID（仅首次）
	if info.PublicTaskID == "" {
		if relayconstant.IsVolcArkVideoTaskCollectionPath(c.Request.URL.Path) {
			info.PublicTaskID = model.GenerateVolcArkTaskID()
		} else {
			info.PublicTaskID = model.GenerateTaskID()
		}
	}

	// 4. 价格计算：表达式模式会在这里冻结模型价格与规范化视频计费上下文。
	info.OriginModelName = modelName
	preconfiguredRatios := info.PriceData.OtherRatios()
	priceData, err := taskPriceDataPerCall(c, info, adaptor, modelName)
	if err != nil {
		return nil, service.TaskErrorWrapperGateway(err, string(kittypes.ErrorCodeModelPriceError), http.StatusBadRequest)
	}
	info.PriceData = priceData

	// 5. 表达式是新任务的唯一价格来源；其它任务继续保留适配器已有的倍率语义。
	if info.TieredBillingSnapshot == nil {
		for key, ratio := range preconfiguredRatios {
			info.PriceData.AddOtherRatio(key, ratio)
		}
		var estimatedRatios map[string]float64
		if validated, ok := adaptor.(channel.TaskValidatedBillingProvider); ok {
			estimatedRatios, err = validated.EstimateBillingValidated(c, info)
			if err != nil {
				return nil, service.TaskErrorWrapperLocal(err, "plugin_usage_invalid", http.StatusBadRequest)
			}
		} else {
			estimatedRatios = adaptor.EstimateBilling(c, info)
		}
		if len(estimatedRatios) > 0 {
			for key, ratio := range estimatedRatios {
				info.PriceData.AddOtherRatio(key, ratio)
			}
		}
	}

	// 6. 将 OtherRatios 应用到基础额度（饱和转换，防止溢出成负数）
	if info.TieredBillingSnapshot == nil && !common.StringsContains(constant.TaskPricePatches, modelName) {
		quotaWithRatios := info.PriceData.ApplyOtherRatiosToFloat(float64(info.PriceData.Quota))
		quota, clamp := common.QuotaFromFloatChecked(quotaWithRatios)
		info.PriceData.Quota = quota
		noteTaskQuotaClamp(info, clamp)
	}

	// 7. 首次创建预扣会话；重试切换分组或渠道后，在调用上游前补足预扣。
	if info.Billing == nil && !info.PriceData.FreeModel {
		info.ForcePreConsume = true
		if apiErr := service.PreConsumeBilling(c, info.PriceData.Quota, info); apiErr != nil {
			return nil, service.TaskErrorFromAPIError(apiErr)
		}
	} else if info.Billing != nil && !info.PriceData.FreeModel {
		if info.QuotaClamp != nil {
			return nil, service.TaskErrorWrapperGateway(info.QuotaClamp, string(kittypes.ErrorCodeModelPriceError), http.StatusBadRequest)
		}
		if reserveErr := info.Billing.Reserve(info.PriceData.Quota); reserveErr != nil {
			return nil, service.TaskErrorWrapperGateway(errors.New("insufficient quota for adjusted task cost"), string(kittypes.ErrorCodeInsufficientUserQuota), http.StatusForbidden)
		}
	}

	// 8. 构建请求体
	requestBody, err := adaptor.BuildRequestBody(c, info)
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "build_request_failed", http.StatusInternalServerError, common.UpstreamAddresses(c)...)
	}
	// The egress request plugins check the body the attempt sends; the
	// reservation of a stopped attempt is refunded.
	requestBody, apiErr := requestplugin.TaskEgress(c, info, requestBody)
	if apiErr != nil {
		return nil, requestplugin.TaskError(apiErr)
	}
	if relayconstant.IsVolcArkVideoTaskCollectionPath(c.Request.URL.Path) {
		requestBody, err = stripVolcArkCallbackURL(requestBody)
		if err != nil {
			return nil, service.TaskErrorWrapper(err, "build_request_failed", http.StatusInternalServerError)
		}
	}

	// 9. 发送请求
	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "do_request_failed", http.StatusInternalServerError, common.UpstreamAddresses(c)...)
	}
	if resp == nil || resp.Body == nil {
		return nil, service.TaskErrorWrapperLocal(errors.New("upstream returned an empty response"), "fail_to_fetch_task", http.StatusBadGateway)
	}
	defer resp.Body.Close()
	// Any 2xx is a successful submission: task APIs commonly answer 201 Created
	// or 202 Accepted, and parseSubmitResponse receives the exact status code.
	if resp.StatusCode/100 != 2 {
		responseBody, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return nil, service.TaskErrorWrapper(fmt.Errorf("%s", string(responseBody)), "fail_to_fetch_task", resp.StatusCode)
	}

	// 10. Parse only. The controller presents the response after the durable
	// task barrier and billing settlement.
	parsed, taskErr := adaptor.ParseResponse(c, resp, info)
	if taskErr != nil {
		return nil, taskErr
	}
	if parsed == nil {
		return nil, service.TaskErrorWrapperLocal(errors.New("task adaptor returned an empty response"), "plugin_submit_response_invalid", http.StatusBadGateway)
	}

	// 11. 提交后计费调整：让适配器根据上游实际返回调整 OtherRatios
	finalQuota := info.PriceData.Quota
	if parsed.Immediate != nil && parsed.Immediate.Status == model.TaskStatusFailure {
		finalQuota = 0
	} else if snap := info.TieredBillingSnapshot; snap != nil {
		if snap.TaskUsageBilling && parsed.Immediate != nil && parsed.Immediate.Status == model.TaskStatusSuccess && len(parsed.Immediate.UsageFacts) > 0 {
			settlement, facts, err := service.EvaluateTaskCompletionUsage(snap, parsed.Immediate.UsageFacts)
			if err != nil {
				logger.LogWarn(c, common.LogText("task immediate usage settlement failed; retaining reserved quota: %v", err))
			} else {
				finalQuota = settlement.ActualQuotaAfterGroup
				snap.UsageFacts = facts
				snap.EstimatedTier = settlement.MatchedTier
				noteTaskQuotaClamp(info, settlement.Clamp)
			}
		}
	} else {
		if adjustedRatios := adaptor.AdjustBillingOnSubmit(info, parsed.TaskData); len(adjustedRatios) > 0 {
			if adjustedQuota, ok := recalcQuotaFromRatios(info, adjustedRatios); ok {
				// 基于调整后的 ratios 重新计算 quota
				finalQuota = adjustedQuota
				info.PriceData.ReplaceOtherRatios(adjustedRatios)
				info.PriceData.Quota = finalQuota
			}
		}
	}
	info.PriceData.Quota = finalQuota
	otherRatios := info.PriceData.OtherRatios()
	if otherRatios == nil {
		otherRatios = map[string]float64{}
	}
	if ratiosJSON, marshalErr := common.Marshal(otherRatios); marshalErr == nil {
		c.Header("X-New-Api-Other-Ratios", string(ratiosJSON))
	}

	return &TaskSubmitResult{
		UpstreamTaskID:   parsed.UpstreamTaskID,
		TaskData:         parsed.TaskData,
		ClientResponse:   parsed.ClientResponse,
		Platform:         platform,
		Quota:            finalQuota,
		Immediate:        parsed.Immediate,
		PluginState:      parsed.PluginState,
		PresentationData: parsed.PresentationData,
	}, nil
}

// taskPriceDataPerCall 保留任务表达式计费的模型别名语义：客户端模型优先，
// 客户端模型未配置表达式时才回退到映射后的上游模型。快照始终记录客户端模型，
// 这样结算和用量展示不会把内部上游模型泄露为客户端模型。
func taskPriceDataPerCall(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.TaskAdaptor, modelName string) (types.PriceData, error) {
	// 旧版 Go 适配器已经在 helper 中使用统一视频计费上下文（param/duration/
	// resolution 等）。这里只补官方 JS 插件的 usage facts 计费，避免把本地
	// Seedance/Ali/Wan 的请求表达式误当成插件 facts 重新计算。
	if _, legacy := adaptor.(*legacyTaskAdaptorBridge); legacy {
		return helper.ModelPriceHelperPerCall(c, info)
	}
	// 内置统一视频适配器通过 PrepareBillingRequest 复用平台的视频计费上下文，
	// 不应被当成 JS 插件去解析 usage facts；价格和冻结快照仍由共享计费层负责。
	if _, standardVideo := adaptor.(channel.TaskBillingRequestPreparer); standardVideo {
		return helper.ModelPriceHelperPerCall(c, info)
	}
	pluginKey := c.GetString("task_plugin_key")
	pinnedValue, _ := c.Get(jsplugin.ContextKeyPinnedPlugin)
	pinned, _ := pinnedValue.(jsplugin.PinnedPlugin)
	if pinned.Plugin != nil {
		pluginKey = pinned.Plugin.Meta.Key
	}
	expr, _, exists := billing_setting.ResolveTaskBillingExpr(pluginKey, modelName, info.UpstreamModelName)
	useTiered := exists || billing_setting.GetBillingMode(modelName) == billing_setting.BillingModeTieredExpr
	contract, nativeUsage := adaptor.(channel.TaskUsageBillingContract)
	if nativeUsage {
		// 明确拒绝后的重试优先使用首次冻结价格，管理员删除或修改配置也不能改价。
		if snapshot := info.TieredBillingSnapshot; snapshot != nil && snapshot.TaskUsageBilling {
			expr, exists, useTiered = snapshot.ExprString, true, true
		}
		if !exists || !billing_setting.TaskExprCompatible(expr, contract.TaskUsageSchema()) {
			return types.PriceData{}, fmt.Errorf("task model %s usage pricing is not configured", modelName)
		}
	}
	if !useTiered {
		return helper.ModelPriceHelperPerCall(c, info)
	}
	if billingexpr.UsesFixedPricing(expr) {
		return types.PriceData{}, fmt.Errorf("fixed pricing is not supported for task usage expressions")
	}
	// 与官方一致，仅同名模型跨插件时强制检查各插件的用量契约。
	// 单插件的存量表达式仍可使用未声明但实际返回的扩展用量字段。
	if pinned.Plugin != nil && pinned.Generation != nil && (pinned.Generation.SharedModel(modelName) || pinned.Generation.SharedModel(info.UpstreamModelName)) {
		schema, _ := pinned.Plugin.Meta.UsageForModels(info.UpstreamModelName, modelName, info.OriginModelName)
		if !billing_setting.TaskExprCompatible(expr, schema) {
			return types.PriceData{}, fmt.Errorf("task model %s pricing is not configured for plugin %s", modelName, pluginKey)
		}
	}

	var err error
	provider, supported := adaptor.(channel.TaskUsageFactsProvider)
	if !exists || !supported {
		return types.PriceData{}, fmt.Errorf("task model %s has no usage expression or meter", modelName)
	}
	var facts map[string]any
	if validatedProvider, ok := adaptor.(channel.TaskValidatedUsageFactsProvider); ok {
		facts, err = validatedProvider.ExtractUsageFactsValidated(c, info)
		if err != nil {
			return types.PriceData{}, fmt.Errorf("plugin usage facts invalid: %w", err)
		}
	} else {
		facts = provider.ExtractUsageFacts(c, info)
	}
	cost, trace, err := billingexpr.RunExprWithRequest(expr, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: facts})
	if err != nil {
		return types.PriceData{}, err
	}
	if cost < 0 {
		return types.PriceData{}, errors.New("negative task expression result")
	}
	groupRatioInfo := helper.HandleGroupRatio(c, info)
	quota, clamp := common.QuotaRoundChecked(cost * common.QuotaPerUnit * groupRatioInfo.GroupRatio)
	noteTaskQuotaClamp(info, clamp)
	info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{
		BillingMode:               billing_setting.BillingModeTieredExpr,
		ModelName:                 modelName,
		ExprString:                expr,
		ExprHash:                  billingexpr.ExprHashString(expr),
		GroupRatio:                groupRatioInfo.GroupRatio,
		EstimatedQuotaBeforeGroup: cost * common.QuotaPerUnit,
		EstimatedQuotaAfterGroup:  quota,
		EstimatedTier:             trace.MatchedTier,
		QuotaPerUnit:              common.QuotaPerUnit,
		ExprVersion:               billingexpr.ExprVersion(expr),
		TaskUsageBilling:          true,
		UsageFacts:                facts,
	}
	return types.PriceData{Quota: quota, QuotaToPreConsume: quota, FreeModel: quota == 0, GroupRatioInfo: groupRatioInfo}, nil
}

// stripVolcArkCallbackURL 在统一任务层移除 Ark 客户端回调字段。
// callback_url 只由平台异步回调使用，不能进入任何上游适配器请求，避免上游
// 绕过平台直接访问客户地址，也避免第三方回调暴露平台内部任务映射。
func stripVolcArkCallbackURL(body io.Reader) (io.Reader, error) {
	if body == nil {
		return nil, nil
	}
	payload, err := io.ReadAll(body)
	if err != nil {
		return nil, fmt.Errorf("read Ark task request body: %w", err)
	}
	if len(payload) == 0 {
		return bytes.NewReader(payload), nil
	}
	stripped, err := sjson.DeleteBytes(payload, "callback_url")
	if err != nil {
		return nil, fmt.Errorf("strip Ark callback_url: %w", err)
	}
	return bytes.NewReader(stripped), nil
}

// recalcQuotaFromRatios 根据 adjustedRatios 重新计算 quota。
// 公式: baseQuota × ∏(ratio) — 其中 baseQuota 是不含 OtherRatios 的基础额度。
func recalcQuotaFromRatios(info *relaycommon.RelayInfo, ratios map[string]float64) (int, bool) {
	// 从 PriceData 获取不含 OtherRatios 的基础价格
	baseQuota := info.PriceData.RemoveOtherRatiosFromFloat(float64(info.PriceData.Quota))
	priceData := info.PriceData
	if !priceData.ReplaceOtherRatios(ratios) {
		return 0, false
	}
	// 应用新的 ratios
	result := priceData.ApplyOtherRatiosToFloat(baseQuota)
	quota, clamp := common.QuotaFromFloatChecked(result)
	noteTaskQuotaClamp(info, clamp)
	return quota, true
}

// noteTaskQuotaClamp records the first quota saturation event onto the task's
// RelayInfo so LogTaskConsumption can surface it on the submit log's
// admin_info. First non-nil clamp wins.
func noteTaskQuotaClamp(info *relaycommon.RelayInfo, clamp *common.QuotaClamp) {
	if clamp == nil || info == nil {
		return
	}
	if info.QuotaClamp == nil {
		info.QuotaClamp = clamp
	}
}

var fetchRespBuilders = map[int]func(c *gin.Context) (respBody []byte, taskResp *taskdto.TaskError){
	relayconstant.RelayModeSunoFetchByID:  sunoFetchByIDRespBodyBuilder,
	relayconstant.RelayModeSunoFetch:      sunoFetchRespBodyBuilder,
	relayconstant.RelayModeVideoFetchByID: videoFetchByIDRespBodyBuilder,
}

func RelayTaskFetch(c *gin.Context, relayMode int) (taskResp *taskdto.TaskError) {
	respBuilder, ok := fetchRespBuilders[relayMode]
	if !ok {
		taskResp = service.TaskErrorWrapperLocal(errors.New("invalid_relay_mode"), "invalid_relay_mode", http.StatusBadRequest)
	}

	respBody, taskErr := respBuilder(c)
	if taskErr != nil {
		return taskErr
	}
	if len(respBody) == 0 {
		respBody = []byte("{\"code\":\"success\",\"data\":null}")
	}

	c.Writer.Header().Set("Content-Type", "application/json")
	_, err := io.Copy(c.Writer, bytes.NewBuffer(respBody))
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "copy_response_body_failed", http.StatusInternalServerError)
		return
	}
	return
}

func sunoFetchRespBodyBuilder(c *gin.Context) (respBody []byte, taskResp *taskdto.TaskError) {
	userId := c.GetInt("id")
	var condition = struct {
		IDs    []any  `json:"ids"`
		Action string `json:"action"`
	}{}
	err := c.BindJSON(&condition)
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "invalid_request", http.StatusBadRequest)
		return
	}
	var tasks []any
	if len(condition.IDs) > 0 {
		taskModels, err := model.GetByTaskIds(userId, condition.IDs)
		if err != nil {
			taskResp = service.TaskErrorWrapper(err, "get_tasks_failed", http.StatusInternalServerError)
			return
		}
		for _, task := range taskModels {
			tasks = append(tasks, TaskModel2Dto(task))
		}
	} else {
		tasks = make([]any, 0)
	}
	respBody, err = common.Marshal(taskdto.TaskResponse[[]any]{
		Code: "success",
		Data: tasks,
	})
	return
}

func sunoFetchByIDRespBodyBuilder(c *gin.Context) (respBody []byte, taskResp *taskdto.TaskError) {
	taskId := c.Param("id")
	userId := c.GetInt("id")

	originTask, exist, err := model.GetByTaskId(userId, taskId)
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "get_task_failed", http.StatusInternalServerError)
		return
	}
	if !exist || !originTask.ResultRetrievable() {
		taskResp = service.TaskErrorWrapperLocal(errors.New("task_not_exist"), "task_not_exist", http.StatusBadRequest)
		return
	}

	respBody, err = common.Marshal(taskdto.TaskResponse[any]{
		Code: "success",
		Data: TaskModel2Dto(originTask),
	})
	return
}

func videoFetchByIDRespBodyBuilder(c *gin.Context) (respBody []byte, taskResp *taskdto.TaskError) {
	taskId := c.Param("task_id")
	if taskId == "" {
		taskId = c.GetString("task_id")
	}
	userId := c.GetInt("id")

	var originTask *model.Task
	var exist bool
	var err error
	if relayconstant.IsVolcArkVideoTaskDetailPath(c.Request.URL.Path) {
		originTask, exist, err = service.FindVisibleVolcArkTask(userId, c.GetInt("token_id"), taskId, time.Now())
	} else {
		originTask, exist, err = model.GetByTaskId(userId, taskId)
	}
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "get_task_failed", http.StatusInternalServerError)
		return
	}
	if !exist {
		if relayconstant.IsVolcArkVideoTaskDetailPath(c.Request.URL.Path) {
			taskResp = taskdto.NewVolcArkTaskNotFound(taskId)
			return
		}
		taskResp = service.TaskErrorWrapperLocal(errors.New("task_not_exist"), "task_not_exist", http.StatusBadRequest)
		return
	}

	isOpenAIVideoAPI := strings.HasPrefix(c.Request.RequestURI, "/v1/videos/")
	isLegacyVideoGenerationAPI := strings.HasPrefix(c.Request.URL.Path, "/v1/video/generations/")

	if isLegacyVideoGenerationAPI {
		respBody, err = common.Marshal(TaskModel2LegacyVideoGenerationTask(originTask))
		if err != nil {
			taskResp = service.TaskErrorWrapper(err, "marshal_response_failed", http.StatusInternalServerError)
		}
		return
	}

	if relayconstant.IsOfficialVideoTaskDetailPath(c.Request.URL.Path) {
		// 统一 Seedance 门面以 Token 为租户边界；同一用户的其他 Token 不能读取该任务。
		if originTask.PrivateData.TokenId <= 0 || originTask.PrivateData.TokenId != c.GetInt("token_id") {
			taskResp = service.TaskErrorWrapperLocal(errors.New("task_not_exist"), "task_not_exist", http.StatusBadRequest)
			return
		}
		if relayconstant.IsVolcArkVideoTaskDetailPath(c.Request.URL.Path) {
			response := TaskModel2VolcArkVideoTask(originTask)
			response.APITaskBilling = authorizedVideoTaskBilling(c, originTask)
			respBody, err = common.Marshal(response)
			if err != nil {
				taskResp = service.TaskErrorWrapper(err, "marshal_response_failed", http.StatusInternalServerError)
			}
			return
		}
		response := TaskModel2VideoGenerationTask(originTask)
		response.APITaskBilling = authorizedVideoTaskBilling(c, originTask)
		applySettledVideoDurationUsage(c, originTask, response)
		respBody, err = common.Marshal(response)
		if err != nil {
			taskResp = service.TaskErrorWrapper(err, "marshal_response_failed", http.StatusInternalServerError)
		}
		return
	}

	// Gemini/Vertex 支持实时查询：用户 fetch 时直接从上游拉取最新状态
	if realtimeResp := tryRealtimeFetch(originTask, isOpenAIVideoAPI); len(realtimeResp) > 0 {
		respBody = realtimeResp
		return
	}

	// OpenAI Video API 格式: 走各 adaptor 的 ConvertToOpenAIVideo
	if isOpenAIVideoAPI {
		adaptor := GetTaskAdaptor(originTask.Platform)
		if adaptor == nil {
			taskResp = service.TaskErrorWrapperLocal(fmt.Errorf("invalid channel id: %d", originTask.ChannelId), "invalid_channel_id", http.StatusBadRequest)
			return
		}
		if converter, ok := adaptor.(channel.OpenAIVideoConverter); ok {
			openAIVideoData, err := converter.ConvertToOpenAIVideo(originTask)
			if err != nil {
				taskResp = service.TaskErrorWrapper(err, "convert_to_openai_video_failed", http.StatusInternalServerError)
				return
			}
			respBody = openAIVideoData
			return
		}
		taskResp = service.TaskErrorWrapperLocal(fmt.Errorf("not_implemented:%s", originTask.Platform), "not_implemented", http.StatusNotImplemented)
		return
	}

	// 通用 TaskDto 格式
	respBody, err = common.Marshal(taskdto.TaskResponse[any]{
		Code: "success",
		Data: TaskModel2Dto(originTask),
	})
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "marshal_response_failed", http.StatusInternalServerError)
	}
	return
}

// tryRealtimeFetch 尝试从上游实时拉取 Gemini/Vertex 任务状态。
// 仅当渠道类型为 Gemini 或 Vertex 时触发；其他渠道或出错时返回 nil。
// 当非 OpenAI Video API 时，还会构建自定义格式的响应体。
func tryRealtimeFetch(task *model.Task, isOpenAIVideoAPI bool) []byte {
	channelModel, err := model.GetChannelById(task.ChannelId, true)
	if err != nil {
		return nil
	}
	if channelModel.Type != constant.ChannelTypeVertexAi && channelModel.Type != constant.ChannelTypeGemini {
		return nil
	}

	baseURL := constant.GetChannelBaseURL(channelModel.Type)
	if channelModel.GetBaseURL() != "" {
		baseURL = channelModel.GetBaseURL()
	}
	proxy := channelModel.GetSetting().Proxy
	adaptor := GetTaskAdaptor(constant.TaskPlatform(strconv.Itoa(channelModel.Type)))
	if adaptor == nil {
		return nil
	}
	pollKey := strings.TrimSpace(task.PrivateData.Key)
	if pollKey == "" {
		pollKey = channelModel.Key
	}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType:     channelModel.Type,
		ChannelId:       channelModel.Id,
		ChannelBaseUrl:  baseURL,
		ApiKey:          pollKey,
		ChannelSetting:  channelModel.GetSetting(),
		HeadersOverride: channelModel.GetHeaderOverride(),
	}})

	resp, err := adaptor.FetchTask(baseURL, pollKey, task, proxy)
	if err != nil || resp == nil {
		return nil
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil
	}

	ti, err := adaptor.ParseTaskResult(task, resp, body)
	if err != nil || ti == nil {
		return nil
	}

	snap := task.Snapshot()
	status := model.TaskStatus(ti.Status)
	finished := status == model.TaskStatusSuccess || status == model.TaskStatusFailure
	if finished && snap.Status != model.TaskStatusSuccess && snap.Status != model.TaskStatusFailure {
		// Finishing a task settles or refunds it. Let the poller record the
		// final status, as it does for every other task, so that happens once.
		upstreamID := task.GetUpstreamTaskID()
		_ = service.UpdateVideoTasks(context.Background(), task.Platform,
			map[int][]string{task.ChannelId: {upstreamID}}, map[string]*model.Task{upstreamID: task})
	} else {
		// 将上游最新状态更新到 task
		if ti.Status != "" {
			task.Status = status
		}
		if ti.Progress != "" {
			task.Progress = ti.Progress
		}
		if strings.HasPrefix(ti.Url, "data:") {
			// data: URI — kept in Data, not ResultURL
		} else if ti.Url != "" {
			task.PrivateData.ResultURL = ti.Url
		} else if task.Status == model.TaskStatusSuccess {
			// No URL from adaptor — construct proxy URL using public task ID
			task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
		}

		if !snap.Equal(task.Snapshot()) {
			_, _ = task.UpdateWithStatus(snap.Status)
		}
	}

	// OpenAI Video API 由调用者的 ConvertToOpenAIVideo 分支处理
	if isOpenAIVideoAPI {
		return nil
	}

	// 非 OpenAI Video API: 构建自定义格式响应
	format := detectVideoFormat(body)
	out := map[string]any{
		"error":    nil,
		"format":   format,
		"metadata": nil,
		"status":   mapTaskStatusToSimple(task.Status),
		"task_id":  task.TaskID,
		"url":      task.GetResultURL(),
	}
	respBody, _ := common.Marshal(taskdto.TaskResponse[any]{
		Code: "success",
		Data: out,
	})
	return respBody
}

// detectVideoFormat 从 Gemini/Vertex 原始响应中探测视频格式
func detectVideoFormat(rawBody []byte) string {
	var raw map[string]any
	if err := common.Unmarshal(rawBody, &raw); err != nil {
		return "mp4"
	}
	respObj, ok := raw["response"].(map[string]any)
	if !ok {
		return "mp4"
	}
	vids, ok := respObj["videos"].([]any)
	if !ok || len(vids) == 0 {
		return "mp4"
	}
	v0, ok := vids[0].(map[string]any)
	if !ok {
		return "mp4"
	}
	mt, ok := v0["mimeType"].(string)
	if !ok || mt == "" || strings.Contains(mt, "mp4") {
		return "mp4"
	}
	return mt
}

// mapTaskStatusToSimple 将内部 TaskStatus 映射为简化状态字符串
func mapTaskStatusToSimple(status model.TaskStatus) string {
	switch status {
	case model.TaskStatusSuccess:
		return "succeeded"
	case model.TaskStatusFailure:
		return "failed"
	case model.TaskStatusQueued, model.TaskStatusSubmitted:
		return "queued"
	default:
		return "processing"
	}
}

func TaskModel2Dto(task *model.Task) *taskdto.TaskDto {
	duration := 0
	if task.PrivateData.BillingContext != nil {
		duration = task.PrivateData.BillingContext.Duration
	} else if task.PrivateData.VolcArkContext != nil {
		duration = task.PrivateData.VolcArkContext.Duration
	}
	modelName := strings.TrimSpace(task.Properties.OriginModelName)
	if modelName == "" && task.PrivateData.BillingContext != nil {
		modelName = strings.TrimSpace(task.PrivateData.BillingContext.OriginModelName)
	}
	return &taskdto.TaskDto{
		ID:         task.ID,
		CreatedAt:  task.CreatedAt,
		UpdatedAt:  task.UpdatedAt,
		TaskID:     task.TaskID,
		Platform:   string(task.Platform),
		Model:      modelName,
		UserId:     task.UserId,
		Group:      task.Group,
		ChannelId:  task.ChannelId,
		Quota:      task.Quota,
		Action:     constant.NormalizeTaskAction(task.Action),
		Status:     string(task.Status),
		FailReason: task.FailReason,
		ResultURL:  task.GetResultURL(),
		SubmitTime: task.SubmitTime,
		StartTime:  task.StartTime,
		FinishTime: task.FinishTime,
		Duration:   duration,
		Progress:   task.Progress,
		Properties: task.Properties,
		Username:   task.Username,
		Data:       task.Data,
	}
}

// TaskModel2LegacyVideoGenerationTask 为 /v1/video/generations/:task_id
// 构造公开兼容响应。顶层遵循已发布文档，data 仅保留存量客户端常用字段。
func TaskModel2LegacyVideoGenerationTask(task *model.Task) *dto.LegacyVideoGenerationTaskResponse {
	response := &dto.LegacyVideoGenerationTaskResponse{
		Object:  "video",
		Status:  dto.VideoStatusUnknown,
		Code:    taskdto.TaskSuccessCode,
		Message: "",
	}
	if task == nil {
		return response
	}

	createdAt := task.CreatedAt
	if createdAt == 0 {
		createdAt = task.SubmitTime
	}
	modelName := strings.TrimSpace(task.Properties.OriginModelName)
	if modelName == "" && task.PrivateData.BillingContext != nil {
		modelName = strings.TrimSpace(task.PrivateData.BillingContext.OriginModelName)
	}

	progressVideo := dto.NewOpenAIVideo()
	progressVideo.SetProgressStr(task.Progress)
	response.ID = task.TaskID
	response.TaskID = task.TaskID
	response.Model = modelName
	response.Status = task.Status.ToVideoStatus()
	response.Progress = progressVideo.Progress
	response.CreatedAt = createdAt
	response.Data = dto.LegacyVideoGenerationTaskData{
		TaskID:     task.TaskID,
		CreatedAt:  createdAt,
		UpdatedAt:  task.UpdatedAt,
		Status:     string(task.Status),
		Progress:   task.Progress,
		FailReason: strings.TrimSpace(task.FailReason),
		SubmitTime: task.SubmitTime,
		StartTime:  task.StartTime,
		FinishTime: task.FinishTime,
	}
	if task.Status == model.TaskStatusSuccess {
		resultURL := strings.TrimSpace(task.GetResultURL())
		if resultURL != "" {
			response.Metadata = &dto.LegacyVideoGenerationMetadata{URL: resultURL}
			response.Data.ResultURL = resultURL
		}
	}
	if task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure {
		response.CompletedAt = task.FinishTime
		if response.CompletedAt == 0 {
			response.CompletedAt = task.UpdatedAt
		}
	}
	if task.Status == model.TaskStatusFailure {
		failureMessage := strings.TrimSpace(task.FailReason)
		if failureMessage == "" {
			failureMessage = "The video generation task failed."
		}
		response.Error = &dto.OpenAIVideoError{Code: "task_failed", Message: failureMessage}
		response.Data.FailReason = failureMessage
	}
	return response
}

// applySettledVideoDurationUsage 仅为授权且已结算的按秒任务补充实际用量。
// WARNING: 只解析本地上游快照，不请求上游，也不以请求时长冒充实际用量。
func applySettledVideoDurationUsage(c *gin.Context, task *model.Task, response *taskdto.VideoGenerationTaskResponse) {
	if response.APITaskBilling == nil || task.Status != model.TaskStatusSuccess || task.PrivateData.BillingContext == nil ||
		task.PrivateData.BillingContext.BillingUsageType != relaycommon.TaskBillingUsageTypeVideoDuration {
		return
	}
	parser, ok := GetTaskAdaptor(task.Platform).(interface {
		ParseTaskResultForTask([]byte, *model.Task) (*relaycommon.TaskInfo, error)
	})
	if !ok {
		return
	}
	usage, err := parser.ParseTaskResultForTask(task.Data, task)
	if err != nil {
		logger.LogWarn(c, fmt.Sprintf("解析任务 %s 的已结算用量失败: %v", task.TaskID, err))
		return
	}
	if usage == nil || usage.Status != model.TaskStatusSuccess || usage.BillingDuration <= 0 || math.IsNaN(usage.BillingDuration) ||
		math.IsInf(usage.BillingDuration, 0) || usage.BillingDuration > relaycommon.MaxTaskDurationSeconds || strings.TrimSpace(usage.BillingResolution) == "" {
		return
	}
	if response.Usage == nil {
		response.Usage = &taskdto.VideoGenerationTaskUsage{}
	}
	response.Usage.Seconds = &usage.BillingDuration
	response.Usage.Resolution = usage.BillingResolution
	response.Usage.InputVideoSeconds = usage.BillingInputVideoDuration
	response.Usage.OutputVideoSeconds = usage.BillingOutputVideoDuration
}

// TaskModel2VideoGenerationTask 将内部任务转换为统一视频任务公开契约。
func TaskModel2VideoGenerationTask(task *model.Task) *taskdto.VideoGenerationTaskResponse {
	createdAt := task.CreatedAt
	if createdAt == 0 {
		createdAt = task.SubmitTime
	}
	updatedAt := task.UpdatedAt
	if updatedAt == 0 {
		updatedAt = createdAt
	}
	modelName := task.Properties.OriginModelName
	if modelName == "" {
		modelName = task.Properties.UpstreamModelName
	}

	response := &taskdto.VideoGenerationTaskResponse{
		ID:        task.TaskID,
		Model:     modelName,
		Status:    videoGenerationTaskStatus(task.Status),
		CreatedAt: createdAt,
		UpdatedAt: updatedAt,
	}
	// 上游查询值优先；未返回时沿用创建请求快照，显式 false 也必须保留。
	if draft, ok := firstVolcArkTaskDataBool(task.Data, "draft"); ok {
		response.Draft = draft
	} else if context := task.PrivateData.VolcArkContext; context != nil {
		response.Draft = context.Draft
	}
	if task.Status == model.TaskStatusSuccess {
		videoURL := strings.TrimSpace(task.GetResultURL())
		if videoURL == "" {
			videoURL = firstTaskDataString(task.Data,
				"content.video_url",
				"data.content.video_url",
				"data.data.content.video_url",
			)
		}
		lastFrameURL := firstTaskDataString(task.Data,
			"content.last_frame_url",
			"data.content.last_frame_url",
			"data.data.content.last_frame_url",
		)
		if videoURL != "" {
			response.Content = &taskdto.VideoGenerationTaskContent{VideoURL: videoURL, LastFrameURL: lastFrameURL}
		} else if lastFrameURL != "" {
			response.Content = &taskdto.VideoGenerationTaskContent{LastFrameURL: lastFrameURL}
		}
		completionTokens, totalTokens := relaycommon.ExtractTaskUsageTokens(task.Data)
		if completionTokens > 0 || totalTokens > 0 {
			response.Usage = &taskdto.VideoGenerationTaskUsage{
				VideoGenerationTaskTokenUsage: &taskdto.VideoGenerationTaskTokenUsage{
					CompletionTokens: completionTokens,
					TotalTokens:      totalTokens,
				},
			}
		}
	}
	if task.Status == model.TaskStatusFailure {
		response.Error = publicVideoGenerationTaskError(task)
	}
	return response
}

func publicVideoGenerationTaskError(task *model.Task) *taskdto.VideoGenerationTaskError {
	const fallbackMessage = "The video generation task failed."

	reason := SanitizeTaskFailureReason(task)
	if reason == "" {
		return &taskdto.VideoGenerationTaskError{Code: "task_failed", Message: fallbackMessage}
	}

	code := "task_failed"
	message := reason
	if candidate, detail, found := strings.Cut(reason, ":"); found {
		candidate = strings.TrimSpace(candidate)
		detail = strings.TrimSpace(detail)
		if isVideoTaskErrorCode(candidate) && detail != "" {
			code = candidate
			message = detail
		}
	}
	if message == "" {
		message = fallbackMessage
	}
	return &taskdto.VideoGenerationTaskError{Code: code, Message: message}
}

// SanitizeTaskFailureReason 保留客户可理解的错误语义，同时移除内部路由标识和敏感地址。
func SanitizeTaskFailureReason(task *model.Task) string {
	if task == nil {
		return ""
	}
	reason := strings.TrimSpace(task.FailReason)
	if reason == "" {
		return ""
	}

	// 内部任务日志保留完整 FailReason；对外响应仅移除会暴露路由实现的上游标识。
	privateValues := []struct {
		private string
		public  string
	}{
		{private: task.PrivateData.UpstreamTaskID, public: task.TaskID},
		{private: task.Properties.UpstreamModelName, public: task.Properties.OriginModelName},
	}
	for _, value := range privateValues {
		privateValue := strings.TrimSpace(value.private)
		if privateValue == "" || privateValue == strings.TrimSpace(value.public) {
			continue
		}
		reason = strings.ReplaceAll(reason, privateValue, "[redacted]")
	}
	if task.ChannelId > 0 {
		channelID := strconv.Itoa(task.ChannelId)
		for _, prefix := range []string{"channel ID: ", "channel_id=", "渠道ID：", "渠道 ID："} {
			reason = strings.ReplaceAll(reason, prefix+channelID, prefix+"[redacted]")
		}
	}
	reason = upstreamVideoAssetIDPattern.ReplaceAllString(reason, "[redacted]")
	// 任务公开接口不应泄露上游域名、路径或查询参数。完整的 URL 仍保留在
	// 内部 FailReason 中，便于管理员排查上游故障。
	reason = taskFailureURLPattern.ReplaceAllStringFunc(reason, func(match string) string {
		trimmed := strings.TrimRight(match, ".,;:!?')")
		return "[redacted]" + match[len(trimmed):]
	})
	if candidate, detail, found := strings.Cut(reason, ":"); found {
		candidate = strings.TrimSpace(candidate)
		detail = strings.TrimSpace(detail)
		if isVideoTaskErrorCode(candidate) && detail != "" {
			detail = strings.TrimSpace(common.MaskSensitiveInfo(detail))
			if detail == "" {
				return candidate
			}
			return candidate + ": " + detail
		}
	}
	return strings.TrimSpace(common.MaskSensitiveInfo(reason))
}

func isVideoTaskErrorCode(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for index, char := range value {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') {
			continue
		}
		if index > 0 && ((char >= '0' && char <= '9') || char == '_' || char == '-' || char == '.') {
			continue
		}
		return false
	}
	return true
}

func videoGenerationTaskStatus(status model.TaskStatus) string {
	switch status {
	case model.TaskStatusSuccess:
		return "succeeded"
	case model.TaskStatusFailure:
		return "failed"
	default:
		// 官方统一视频入口没有平台侧排队队列；NOT_START、SUBMITTED、
		// QUEUED 以及上游暂时返回的未知处理中状态，统一表示为已受理处理中。
		return "running"
	}
}

func firstTaskDataString(data []byte, paths ...string) string {
	for _, path := range paths {
		value := gjson.GetBytes(data, path)
		if !value.Exists() || (value.Type != gjson.String && value.Type != gjson.Number) {
			continue
		}
		if text := strings.TrimSpace(value.String()); text != "" {
			return text
		}
	}
	return ""
}
