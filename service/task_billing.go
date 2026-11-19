package service

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// LogTaskConsumption 记录任务消费日志和统计信息（仅记录，不涉及实际扣费）。
// 实际扣费已由 BillingSession（PreConsumeBilling + SettleBilling）完成。
func LogTaskConsumption(c *gin.Context, info *relaycommon.RelayInfo, tasks ...*model.Task) {
	var task *model.Task
	if len(tasks) > 0 {
		task = tasks[0]
	}
	tokenName := c.GetString("token_name")
	logContent := []*common.Message{common.NewMessage("Action {{action}}", map[string]any{"action": info.Action})}
	// 支持任务仅按次计费
	if common.StringsContains(constant.TaskPricePatches, info.OriginModelName) {
		logContent = append(logContent, common.NewMessage("Billed per request"))
	} else {
		var contents []string
		if otherRatios := info.PriceData.OtherRatios(); len(otherRatios) > 0 {
			for key, ra := range otherRatios {
				if 1.0 != ra {
					contents = append(contents, fmt.Sprintf("%s: %.2f", key, ra))
				}
			}
		}
		if snap := info.TieredBillingSnapshot; snap != nil {
			for key, value := range snap.UsageFacts {
				contents = append(contents, fmt.Sprintf("%s: %v", key, value))
			}
		}
		if len(contents) > 0 {
			logContent = append(logContent, common.NewMessage("Billing parameters: {{params}}", map[string]any{"params": strings.Join(contents, ", ")}))
		}
	}
	other := model.NewLogOther()
	other.SetPublic("is_task", true)
	if info.PublicTaskID != "" {
		other.SetPublic("task_id", info.PublicTaskID)
	}
	other.SetPublic("request_path", c.Request.URL.Path)
	if taskDeliveredInline(c, task) {
		other.SetPublic("task_sync", true)
	}
	other.SetPublic("model_price", info.PriceData.ModelPrice)
	if info.PriceData.ModelRatio > 0 {
		other.SetPublic("model_ratio", info.PriceData.ModelRatio)
	}
	other.SetPublic("group_ratio", info.PriceData.GroupRatioInfo.GroupRatio)
	if info.PriceData.GroupRatioInfo.HasSpecialRatio {
		other.SetPublic("user_group_ratio", info.PriceData.GroupRatioInfo.GroupSpecialRatio)
	}
	if info.IsModelMapped {
		other.SetPublic("is_model_mapped", true)
		other.SetPublic("upstream_model_name", info.UpstreamModelName)
	}
	if snapshot := info.TieredBillingSnapshot; snapshot != nil {
		InjectTieredBillingInfo(other, info, &billingexpr.TieredResult{MatchedTier: snapshot.EstimatedTier})
		if len(snapshot.UsageFacts) > 0 {
			other.SetPublic("usage_facts", snapshot.UsageFacts)
		}
		if info.TaskRelayInfo != nil && info.TaskRelayInfo.BillingUsageType == relaycommon.TaskBillingUsageTypeVideoDuration {
			if details := formatVideoTaskBillingDetails(
				info.TaskRelayInfo.BillingResolution,
				info.TaskRelayInfo.BillingDuration,
				info.TaskRelayInfo.BillingInputHasVideo,
			); details != "" {
				logContent = append(logContent, common.NewMessage(details))
			}
			if matchedTier := strings.TrimSpace(snapshot.EstimatedTier); matchedTier != "" {
				logContent = append(logContent, common.NewMessage(fmt.Sprintf("计费档位 %s", matchedTier)))
			}
		}
	}
	if upstreamRequestID := strings.TrimSpace(info.UpstreamRequestID); upstreamRequestID != "" {
		c.Set(common.UpstreamRequestIdKey, upstreamRequestID)
	}
	adminInfo := map[string]interface{}{
		"use_channel": c.GetStringSlice("use_channel"),
	}
	AppendRetrySuccessAdminInfo(c, info, adminInfo)
	AppendResponseCacheAdminInfo(c, adminInfo)
	AppendUpstreamCacheControlAdminInfo(c, adminInfo)
	for key, value := range adminInfo {
		other.SetAdmin(key, value)
	}
	appendTaskLogInfo(task, other)
	attachQuotaSaturation(c, info, other)
	if len(info.RequestPluginSteps) > 0 {
		other.SetAdmin("request_plugins", info.RequestPluginSteps)
	}
	appendRequestPluginRecord(info, other)
	model.RecordConsumeLog(c, info.UserId, model.RecordConsumeLogParams{
		ChannelId: info.ChannelId,
		ModelName: info.OriginModelName,
		TokenName: tokenName,
		Quota:     info.PriceData.Quota,
		Content:   logContent,
		TokenId:   info.TokenId,
		Group:     info.UsingGroup,
		Other:     other,
	})
	model.UpdateUserUsedQuotaAndRequestCount(info.UserId, info.PriceData.Quota)
	model.UpdateChannelUsedQuota(info.ChannelId, info.PriceData.Quota)
}

// ---------------------------------------------------------------------------
// 异步任务计费辅助函数
// ---------------------------------------------------------------------------

// resolveTokenKey 通过 TokenId 运行时获取令牌 Key（用于 Redis 缓存操作）。
// 如果令牌已被删除或查询失败，返回空字符串。
func resolveTokenKey(ctx context.Context, tokenId int, taskID string) string {
	token, err := model.GetTokenById(tokenId)
	if err != nil {
		logger.LogWarn(ctx, common.LogText("failed to get token key (tokenId=%d, task=%s): %s", tokenId, taskID, err.Error()))
		return ""
	}
	return token.Key
}

// taskIsSubscription 判断任务是否通过订阅计费。
func taskIsSubscription(task *model.Task) bool {
	return task.PrivateData.BillingSource == BillingSourceSubscription && task.PrivateData.SubscriptionId > 0
}

// taskAdjustFunding 调整任务的资金来源（钱包或订阅），delta > 0 表示扣费，delta < 0 表示退还。
func taskAdjustFunding(task *model.Task, delta int) error {
	if taskIsSubscription(task) {
		return model.PostConsumeUserSubscriptionDelta(task.PrivateData.SubscriptionId, int64(delta))
	}
	if delta > 0 {
		return model.DecreaseUserQuota(task.UserId, delta, false)
	}
	return model.IncreaseUserQuota(task.UserId, -delta, false)
}

// taskAdjustTokenQuota 调整任务的令牌额度，delta > 0 表示扣费，delta < 0 表示退还。
// 需要通过 resolveTokenKey 运行时获取 key（不从 PrivateData 中读取）。
func taskAdjustTokenQuota(ctx context.Context, task *model.Task, delta int) {
	if task.PrivateData.TokenId <= 0 || delta == 0 {
		return
	}
	tokenKey := resolveTokenKey(ctx, task.PrivateData.TokenId, task.TaskID)
	if tokenKey == "" {
		return
	}
	var err error
	if delta > 0 {
		err = model.DecreaseTokenQuota(task.PrivateData.TokenId, tokenKey, delta)
	} else {
		err = model.IncreaseTokenQuota(task.PrivateData.TokenId, tokenKey, -delta)
	}
	if err != nil {
		logger.LogWarn(ctx, common.LogText("failed to adjust token quota (delta=%d, task=%s): %s", delta, task.TaskID, err.Error()))
	}
}

// taskBillingOther 从 task 的 BillingContext 构建日志 Other 字段。
func taskBillingOther(task *model.Task) *model.LogOther {
	other := model.NewLogOther()
	// 前端列表按 is_task 选择任务档位渲染分支,缺失会把差额/退款日志误判成普通 relay 动态计费
	other.SetPublic("is_task", true)
	if bc := task.PrivateData.BillingContext; bc != nil {
		other.SetPublic("model_price", bc.ModelPrice)
		if bc.ModelRatio > 0 {
			other.SetPublic("model_ratio", bc.ModelRatio)
		}
		other.SetPublic("group_ratio", bc.GroupRatio)
		if priceData := taskBillingContextPriceData(bc); priceData != nil {
			for k, v := range priceData.OtherRatios() {
				if !other.SetPublic(k, v) {
					common.SysError(common.LogText("task billing other ratio key rejected: %s", k))
				}
			}
		}
		if snap := bc.TieredSnapshot; snap != nil {
			other.SetPublic("billing_mode", "tiered_expr")
			other.SetPublic("expr_b64", base64.StdEncoding.EncodeToString([]byte(snap.ExprString)))
			other.SetPublic("matched_tier", snap.EstimatedTier)
			if len(snap.UsageFacts) > 0 {
				other.SetPublic("usage_facts", snap.UsageFacts)
			}
			setTaskImageCount(other, snap.UsageFacts["image_count"])
		} else if priceData := taskBillingContextPriceData(bc); priceData != nil {
			setTaskImageCount(other, priceData.OtherRatios()["image_count"])
		}
		if snapshot := bc.TieredBillingSnapshot; snapshot != nil {
			other.SetPublic("billing_mode", snapshot.BillingMode)
			other.SetPublic("expr_b64", base64.StdEncoding.EncodeToString([]byte(snapshot.ExprString)))
			other.SetPublic("matched_tier", snapshot.EstimatedTier)
			if len(snapshot.UsageFacts) > 0 {
				other.SetPublic("usage_facts", snapshot.UsageFacts)
			}
		}
	}
	props := task.Properties
	if props.UpstreamModelName != "" && props.UpstreamModelName != props.OriginModelName {
		other.SetPublic("is_model_mapped", true)
		other.SetPublic("upstream_model_name", props.UpstreamModelName)
	}
	appendTaskLogInfo(task, other)
	return other
}

// setTaskImageCount publishes the billed image quantity of an image task as
// other.image_count, the same field the HTTP image relay writes, so the log
// detail shows one "billable image count" regardless of the serving path. The
// value is a host-validated count fact (at most dto.MaxImageN), never a quota.
func setTaskImageCount(other *model.LogOther, value any) {
	count, ok := value.(float64)
	if !ok || count < 0 || count > float64(dto.MaxImageN) {
		return
	}
	other.SetPublic("image_count", common.QuotaRound(count))
}

// taskDeliveredInline reports whether the submitting HTTP request itself
// returns the task deliverable: the upstream completed immediately, or the
// request came through the synchronous OpenAI Images protocol, where the host
// waits for an asynchronous upstream task before answering. The usage log
// presents such requests as synchronous instead of as asynchronous jobs.
func taskDeliveredInline(c *gin.Context, task *model.Task) bool {
	if task != nil && (task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure) {
		return true
	}
	pinnedValue, exists := c.Get(jsplugin.ContextKeyPinnedEndpoint)
	if !exists {
		return false
	}
	pinned, ok := pinnedValue.(jsplugin.PinnedEndpoint)
	return ok && pinned.Protocol == jsplugin.ProtocolOpenAIImage
}

func appendTaskLogInfo(task *model.Task, other *model.LogOther) {
	if task == nil || other == nil {
		return
	}
	if task.TaskID != "" {
		other.SetPublic("task_id", task.TaskID)
	}
	if task.PrivateData.ResultDiscarded {
		// The result was delivered inline and the upstream snapshot was not
		// persisted, so no artifact can be retrieved for this task.
		other.SetPublic("result_discarded", true)
	}
	if task.PrivateData.Execution != nil {
		AppendTaskPluginAuditInfo(other, task.PrivateData.Execution.TaskPlugin)
	}
	if task.PrivateData.UpstreamTaskID == "" && task.PrivateData.NodeName == "" {
		return
	}
	if task.PrivateData.UpstreamTaskID != "" {
		other.SetRoot("upstream_task_id", task.PrivateData.UpstreamTaskID)
	}
	if task.PrivateData.NodeName != "" {
		other.SetRoot("node_name", task.PrivateData.NodeName)
	}
}

func taskBillingContextPriceData(bc *model.TaskBillingContext) *types.PriceData {
	if bc == nil || len(bc.OtherRatios) == 0 {
		return nil
	}
	priceData := &types.PriceData{}
	if !priceData.ReplaceOtherRatios(bc.OtherRatios) {
		return nil
	}
	return priceData
}

// taskModelName 从 BillingContext 或 Properties 中获取模型名称。
func taskModelName(task *model.Task) string {
	if bc := task.PrivateData.BillingContext; bc != nil && bc.OriginModelName != "" {
		return bc.OriginModelName
	}
	return task.Properties.OriginModelName
}

type taskRefundStatsAdjustment struct {
	userAdjusted    bool
	channelAdjusted bool
}

// adjustTaskRefundStats 回冲任务提交时累计到用户和渠道的用量统计。
// 新退款在主库事务内同时回冲；分维度标记用于兼容历史上可能只成功一侧的数据。
func adjustTaskRefundStats(ctx context.Context, task *model.Task, refundQuota int) taskRefundStatsAdjustment {
	result := taskRefundStatsAdjustment{channelAdjusted: task.ChannelId <= 0}
	if refundQuota <= 0 {
		return result
	}

	if err := model.RefundTaskUsedQuota(task.UserId, task.ChannelId, refundQuota); err != nil {
		logger.LogError(ctx, fmt.Sprintf("回冲任务累计用量失败 task %s: %s", task.TaskID, err.Error()))
		return result
	}
	result.userAdjusted = true
	result.channelAdjusted = true
	return result
}

func attachTaskRefundStatsAdjustment(other *model.LogOther, adjustment taskRefundStatsAdjustment) {
	if other == nil {
		return
	}
	if adjustment.userAdjusted {
		other.SetAdmin(model.TaskRefundUserStatsAdjustedKey, true)
	}
	if adjustment.channelAdjusted {
		other.SetAdmin(model.TaskRefundChannelStatsAdjustedKey, true)
	}
}

// taskNeedsBillingSettlement 覆盖 Ark 与按实际时长计费的视频任务，不依赖供应商名称。
func taskNeedsBillingSettlement(task *model.Task) bool {
	return task.PrivateData.VolcArkContext != nil ||
		(task.PrivateData.BillingContext != nil && task.PrivateData.BillingContext.BillingUsageType == relaycommon.TaskBillingUsageTypeVideoDuration)
}

// persistTaskBillingSettlement 仅发布已经确认的结算；失败时不创建最终金额凭据。
func persistTaskBillingSettlement(ctx context.Context, task *model.Task) bool {
	if !taskNeedsBillingSettlement(task) || (task.Status != model.TaskStatusSuccess && task.Status != model.TaskStatusFailure) {
		if err := task.UpdateQuota(); err != nil {
			logger.LogError(ctx, fmt.Sprintf("回写任务额度失败 task %s: %v", task.TaskID, err))
			return false
		}
		return true
	}
	if common.QuotaPerUnit <= 0 || math.IsNaN(common.QuotaPerUnit) || math.IsInf(common.QuotaPerUnit, 0) || task.Quota < 0 {
		logger.LogError(ctx, fmt.Sprintf("任务 %s 结算换算比例或额度无效", task.TaskID))
		return false
	}
	if err := task.UpdateSettledQuota(common.QuotaPerUnit); err != nil {
		logger.LogError(ctx, fmt.Sprintf("发布最终任务扣费失败 task %s: %v", task.TaskID, err))
		return false
	}
	return true
}

// RefundTaskQuota 统一的任务失败退款逻辑。
// 当异步任务失败时，退还资金与令牌额度，并回减用户和渠道用量。
// 返回资金来源是否已成功退还；失败时保留 quota，供显式重试或人工对账。
func RefundTaskQuota(ctx context.Context, task *model.Task, reason string) bool {
	quota := task.Quota
	if quota == 0 {
		if taskNeedsBillingSettlement(task) && !persistTaskBillingSettlement(ctx, task) {
			return false
		}
		if err := model.UpsertSeedanceTaskLog(task); err != nil {
			logger.LogWarn(ctx, fmt.Sprintf("upsert Seedance task log after zero-quota refund for %s failed: %v", task.TaskID, err))
		}
		return true
	}

	// 1. 退还资金来源（钱包或订阅）
	if err := taskAdjustFunding(task, -quota); err != nil {
		logger.LogWarn(ctx, common.LogText("failed to refund the funding source, task %s: %s", task.TaskID, err.Error()))
		return false
	}

	// 2. 退还令牌额度
	taskAdjustTokenQuota(ctx, task, -quota)

	// 3. 回冲提交时记录的用户与渠道累计用量
	statsAdjustment := adjustTaskRefundStats(ctx, task, quota)

	// 4. 记录日志
	other := taskBillingOther(task)
	other.SetPublic("task_id", task.TaskID)
	other.SetPublic("reason", reason)
	attachTaskRefundStatsAdjustment(other, statsAdjustment)
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId:    task.UserId,
		LogType:   model.LogTypeRefund,
		Content:   nil,
		RequestId: task.GetRequestID(),
		ChannelId: task.ChannelId,
		ModelName: taskModelName(task),
		Quota:     quota,
		TokenId:   task.PrivateData.TokenId,
		Group:     task.Group,
		Other:     other,
	})

	// 5. 资金退款完成后再清除持久化标记。
	// 回写失败必须显式告警，避免漏掉潜在的重复退款风险。
	task.Quota = 0
	if !persistTaskBillingSettlement(ctx, task) && taskNeedsBillingSettlement(task) {
		return false
	}
	if err := model.UpsertSeedanceTaskLog(task); err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("upsert Seedance task log after refund for %s failed: %v", task.TaskID, err))
	}
	return true
}

// RecalculateTaskQuota 通用的异步差额结算。
// actualQuota 是任务完成后的实际应扣额度，与预扣额度 (task.Quota) 做差额结算。
// reason 写入日志内容（例如按 token 重算或 adaptor 调整）。
// clamps 可选：若计算 actualQuota 时发生额度饱和，将其记入日志 admin_info（仅管理员可见）。
func RecalculateTaskQuota(ctx context.Context, task *model.Task, actualQuota int, reason any, clamps ...*common.QuotaClamp) {
	recalculateTaskQuota(ctx, task, actualQuota, reason, "", false, clamps...)
}

// recalculateTaskQuota 为表达式结算保留实际命中档位，并允许零费用档位退回全部预扣。
// 非表达式调用继续通过 RecalculateTaskQuota 保持原有的零值保护语义。
func recalculateTaskQuota(ctx context.Context, task *model.Task, actualQuota int, reason any, matchedTier string, allowZero bool, clamps ...*common.QuotaClamp) {
	reasonText := taskBillingReasonText(reason)
	if actualQuota < 0 || (!allowZero && actualQuota == 0) {
		return
	}
	preConsumedQuota := task.Quota
	quotaDelta := actualQuota - preConsumedQuota

	if quotaDelta == 0 {
		if taskNeedsBillingSettlement(task) && !persistTaskBillingSettlement(ctx, task) {
			return
		}
		if err := model.UpsertSeedanceTaskLogSettlement(task, matchedTier); err != nil {
			logger.LogWarn(ctx, fmt.Sprintf("upsert Seedance task log after unchanged settlement for %s failed: %v", task.TaskID, err))
		}
		logger.LogInfo(ctx, fmt.Sprintf("任务 %s 预扣费准确（%s，%s）",
			task.TaskID, logger.LogQuota(actualQuota), reasonText))
		return
	}

	logger.LogInfo(ctx, common.LogText("task %s settles the difference: delta=%s (actual %s, pre-consumed %s, %s)",
		task.TaskID,
		logger.LogQuota(quotaDelta),
		logger.LogQuota(actualQuota),
		logger.LogQuota(preConsumedQuota),
		reasonText,
	))

	// 调整资金来源
	if err := taskAdjustFunding(task, quotaDelta); err != nil {
		logger.LogError(ctx, common.LogText("failed to adjust funding for the difference, task %s: %s", task.TaskID, err.Error()))
		return
	}

	// 调整令牌额度
	taskAdjustTokenQuota(ctx, task, quotaDelta)

	task.Quota = actualQuota
	persistTaskBillingSettlement(ctx, task)
	if err := model.UpsertSeedanceTaskLogSettlement(task, matchedTier); err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("upsert Seedance task log after settlement failed for %s: %v", task.TaskID, err))
	}

	var logType int
	var logQuota int
	statsAdjustment := taskRefundStatsAdjustment{}
	if quotaDelta > 0 {
		logType = model.LogTypeConsume
		logQuota = quotaDelta
		// 提交阶段已经累计过一次请求；补扣只调整最终用量，不增加请求数。
		model.UpdateUserUsedQuota(task.UserId, quotaDelta)
		model.UpdateChannelUsedQuota(task.ChannelId, quotaDelta)
	} else {
		logType = model.LogTypeRefund
		logQuota = -quotaDelta
		statsAdjustment = adjustTaskRefundStats(ctx, task, logQuota)
	}
	other := taskBillingOther(task)
	if matchedTier != "" {
		other.SetPublic("matched_tier", matchedTier)
	}
	other.SetPublic("task_id", task.TaskID)
	other.SetPublic("pre_consumed_quota", preConsumedQuota)
	other.SetPublic("actual_quota", actualQuota)
	attachTaskRefundStatsAdjustment(other, statsAdjustment)
	for _, clamp := range clamps {
		attachQuotaSaturationToOther(other, clamp)
	}
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId:    task.UserId,
		LogType:   logType,
		Content:   []*common.Message{common.NewMessage(reasonText)},
		RequestId: task.GetRequestID(),
		ChannelId: task.ChannelId,
		ModelName: taskModelName(task),
		Quota:     logQuota,
		TokenId:   task.PrivateData.TokenId,
		Group:     task.Group,
		Other:     other,
		NodeName:  task.PrivateData.NodeName,
	})
}

func taskBillingReasonText(reason any) string {
	switch value := reason.(type) {
	case string:
		return value
	case *common.Message:
		if value == nil {
			return ""
		}
		return value.Error()
	case error:
		return value.Error()
	default:
		return fmt.Sprint(value)
	}
}

// RecalculateTaskQuotaByTokens 根据实际上游计费 token 重新计费（异步差额结算）。
// 视频表达式优先使用 completion_tokens，历史渠道仍按原口径传入 total_tokens，
// 与预扣费的差额进行补扣或退还。支持钱包和订阅计费来源。
func RecalculateTaskQuotaByTokens(ctx context.Context, task *model.Task, billingTokens int) {
	if billingTokens <= 0 {
		return
	}

	billingContext := task.PrivateData.BillingContext
	if billingContext != nil && billingContext.TieredBillingSnapshot != nil {
		requestInput := relaycommon.VideoTaskBillingInput{
			Resolution:    billingContext.Resolution,
			Duration:      float64(billingContext.Duration),
			InputHasVideo: billingContext.InputHasVideo != nil && *billingContext.InputHasVideo,
		}
		recalculateTaskQuotaByTieredExpression(
			ctx,
			task,
			billingexpr.TokenParams{C: float64(billingTokens)},
			requestInput,
			fmt.Sprintf("表达式重算：tokens=%d", billingTokens),
		)
		return
	}

	modelName := taskModelName(task)

	modelRatio := 0.0
	finalGroupRatio := 0.0
	if billingContext != nil {
		// 异步任务必须使用提交时快照，避免生成期间修改价格或分组倍率导致结算漂移。
		modelRatio = billingContext.ModelRatio
		finalGroupRatio = billingContext.GroupRatio
	} else {
		var hasRatioSetting bool
		modelRatio, hasRatioSetting, _ = ratio_setting.GetModelRatio(modelName)
		if !hasRatioSetting {
			return
		}
		group := task.Group
		userGroup := ""
		if group == "" {
			user, err := model.GetUserById(task.UserId, false)
			if err == nil {
				group = user.Group
				userGroup = user.Group
			}
		}
		if group == "" {
			return
		}
		if userGroup == "" {
			if user, err := model.GetUserById(task.UserId, false); err == nil {
				userGroup = user.Group
			}
		}
		if specialRatio, ok := ratio_setting.GetGroupGroupRatio(userGroup, group); ok {
			finalGroupRatio = specialRatio
		} else {
			finalGroupRatio = ratio_setting.GetGroupRatio(group)
		}
	}
	if modelRatio <= 0 || finalGroupRatio <= 0 {
		// 旧计费策略保留零扣费时，也要确认结算，避免授权查询永久等待。
		if taskNeedsBillingSettlement(task) && task.Quota == 0 {
			persistTaskBillingSettlement(ctx, task)
		}
		return
	}

	// 计算 OtherRatios 乘积（视频折扣、时长等）
	otherMultiplier := 1.0
	if priceData := taskBillingContextPriceData(task.PrivateData.BillingContext); priceData != nil {
		otherMultiplier = priceData.OtherRatioMultiplier()
	}

	// 计算实际应扣费额度: totalTokens * modelRatio * groupRatio * otherMultiplier（饱和转换，防止溢出成负数）
	actualQuota, clamp := common.QuotaFromFloatChecked(float64(billingTokens) * modelRatio * finalGroupRatio * otherMultiplier)

	reason := fmt.Sprintf("token重算：tokens=%d, modelRatio=%.2f, groupRatio=%.2f, otherMultiplier=%.4f", billingTokens, modelRatio, finalGroupRatio, otherMultiplier)
	if details := videoTaskBillingDetails(task.PrivateData.BillingContext); details != "" {
		reason += "\n" + details
	}
	RecalculateTaskQuota(ctx, task, actualQuota, reason, clamp)
}

// RecalculateTaskQuotaByVideoUsage 使用上游确认的实际时长和分辨率执行冻结表达式结算。
// 无效用量会保留预扣额度，禁止用不可信的上游乘数补扣用户余额。
func RecalculateTaskQuotaByVideoUsage(ctx context.Context, task *model.Task, usage *relaycommon.TaskInfo) {
	if task == nil || usage == nil || usage.BillingDuration <= 0 || math.IsNaN(usage.BillingDuration) || math.IsInf(usage.BillingDuration, 0) || usage.BillingDuration > relaycommon.MaxTaskDurationSeconds {
		return
	}
	billingContext := task.PrivateData.BillingContext
	if billingContext == nil ||
		billingContext.TieredBillingSnapshot == nil ||
		billingContext.BillingUsageType != relaycommon.TaskBillingUsageTypeVideoDuration {
		return
	}
	resolution := strings.ToLower(strings.TrimSpace(usage.BillingResolution))
	if resolution == "" {
		return
	}
	duration := usage.BillingDuration
	reasonPrefix := fmt.Sprintf("表达式重算：duration=%gs, resolution=%s", duration, resolution)
	if details := actualVideoUsageDetails(usage, billingContext.InputHasVideo); details != "" {
		reasonPrefix += "，上游实际用量：" + details
	}

	recalculateTaskQuotaByTieredExpression(
		ctx,
		task,
		billingexpr.TokenParams{},
		relaycommon.VideoTaskBillingInput{
			Resolution:    resolution,
			Duration:      duration,
			InputHasVideo: billingContext.InputHasVideo != nil && *billingContext.InputHasVideo,
		},
		reasonPrefix,
	)
}

// actualVideoUsageDetails 仅用于结算日志展示；计费乘数始终使用上游的总时长。
func actualVideoUsageDetails(usage *relaycommon.TaskInfo, inputHasVideo *bool) string {
	if usage == nil || usage.BillingDuration <= 0 {
		return ""
	}
	parts := make([]string, 0, 3)
	if inputHasVideo != nil && *inputHasVideo && usage.BillingInputVideoDuration != nil {
		parts = append(parts, fmt.Sprintf("输入视频 %gs", *usage.BillingInputVideoDuration))
	}
	if usage.BillingOutputVideoDuration != nil {
		parts = append(parts, fmt.Sprintf("输出视频 %gs", *usage.BillingOutputVideoDuration))
	}
	parts = append(parts, fmt.Sprintf("总时长 %gs", usage.BillingDuration))
	return fmt.Sprintf("分辨率 %s，%s", strings.ToLower(strings.TrimSpace(usage.BillingResolution)), strings.Join(parts, "，"))
}

func recalculateTaskQuotaByTieredExpression(
	ctx context.Context,
	task *model.Task,
	params billingexpr.TokenParams,
	requestInput relaycommon.VideoTaskBillingInput,
	reasonPrefix string,
) {
	billingContext := task.PrivateData.BillingContext
	requestBody, err := common.Marshal(requestInput)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("任务 %s 构建表达式计费上下文失败: %s", task.TaskID, err.Error()))
		return
	}
	result, err := billingexpr.ComputeTieredQuotaWithRequest(
		billingContext.TieredBillingSnapshot,
		params,
		billingexpr.RequestInput{Body: requestBody},
	)
	if err != nil {
		// 结算失败时保留原预扣，不允许改用当前运营价格或旧倍率静默重算。
		logger.LogError(ctx, fmt.Sprintf("任务 %s 表达式计费结算失败: %s", task.TaskID, err.Error()))
		return
	}
	reason := fmt.Sprintf(
		"%s, tier=%s, groupRatio=%.2f",
		reasonPrefix,
		result.MatchedTier,
		billingContext.TieredBillingSnapshot.GroupRatio,
	)
	if details := videoTaskBillingDetails(billingContext); details != "" {
		reason += "\n" + details
	}
	recalculateTaskQuota(ctx, task, result.ActualQuotaAfterGroup, reason, result.MatchedTier, true, result.Clamp)
}

func videoTaskBillingDetails(billingContext *model.TaskBillingContext) string {
	if billingContext == nil {
		return ""
	}
	return formatVideoTaskBillingDetails(billingContext.Resolution, billingContext.Duration, billingContext.InputHasVideo)
}

func formatVideoTaskBillingDetails(resolution string, durationSeconds int, inputHasVideo *bool) string {
	if resolution == "" && durationSeconds == 0 && inputHasVideo == nil {
		return ""
	}
	if resolution == "" {
		resolution = "未指定"
	}
	duration := "未指定"
	if durationSeconds == -1 {
		duration = "智能时长"
	} else if durationSeconds > 0 {
		duration = fmt.Sprintf("%ds", durationSeconds)
	}
	videoInput := "视频输入未记录"
	if inputHasVideo != nil {
		if *inputHasVideo {
			videoInput = "输入包含视频"
		} else {
			videoInput = "输入不包含视频"
		}
	}
	return fmt.Sprintf("分辨率 %s，%s，时长 %s", resolution, videoInput, duration)
}

// EvaluateTaskCompletionUsage evaluates actual facts against the frozen task
// expression. It neither mutates the snapshot nor moves funds: synchronous
// submission and polling have different persistence and settlement barriers.
func EvaluateTaskCompletionUsage(snap *billingexpr.BillingSnapshot, facts map[string]any) (billingexpr.TieredResult, map[string]any, error) {
	if snap == nil {
		return billingexpr.TieredResult{}, nil, fmt.Errorf("task billing snapshot is missing")
	}
	usage := make(map[string]any, len(snap.UsageFacts)+len(facts))
	maps.Copy(usage, snap.UsageFacts)
	maps.Copy(usage, facts)
	result, err := billingexpr.ComputeTieredQuotaWithRequest(snap, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: usage})
	if err == nil && (result.ActualQuotaBeforeGroup < 0 || math.IsNaN(result.ActualQuotaBeforeGroup)) {
		err = fmt.Errorf("task completion expression produced an invalid cost")
	}
	if err == nil && result.ActualQuotaAfterGroup == 0 && !billingexpr.IsExplicitZeroCostTier(snap.ExprString, result.MatchedTier) {
		err = fmt.Errorf("task completion usage produced zero quota without an explicit free tier")
	}
	return result, usage, err
}

// settleTaskUsageFacts 使用插件终态返回的结构化用量结算任务。
// 结算只替换本次日志所需的用量快照，冻结的价格表达式和原始预扣快照保持不变。
func settleTaskUsageFacts(ctx context.Context, task *model.Task, taskResult *relaycommon.TaskInfo) {
	if task == nil || taskResult == nil || task.Status == model.TaskStatusFailure {
		return
	}
	billingContext := task.PrivateData.BillingContext
	if billingContext == nil {
		return
	}
	snapshot := billingContext.TieredBillingSnapshot
	legacySnapshot := false
	if snapshot == nil {
		snapshot = billingContext.TieredSnapshot
		legacySnapshot = snapshot != nil
	}
	if snapshot == nil || !snapshot.TaskUsageBilling {
		return
	}

	result, usageFacts, err := EvaluateTaskCompletionUsage(snapshot, taskResult.UsageFacts)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("任务 %s 插件用量表达式结算失败，保留预扣额度: %v", task.TaskID, err))
		return
	}
	if result.Clamp != nil {
		logger.LogWarn(ctx, fmt.Sprintf("任务 %s 插件用量表达式结算额度发生饱和: %+v", task.TaskID, result.Clamp))
	}
	// 零费用已由共用求值入口校验，提交即完成和异步轮询执行同一保护规则。
	allowZero := result.ActualQuotaAfterGroup == 0

	settlementSnapshot := *snapshot
	settlementSnapshot.UsageFacts = usageFacts
	settlementSnapshot.EstimatedTier = result.MatchedTier
	originalSnapshot := billingContext.TieredBillingSnapshot
	originalLegacySnapshot := billingContext.TieredSnapshot
	if legacySnapshot {
		billingContext.TieredSnapshot = &settlementSnapshot
	} else {
		billingContext.TieredBillingSnapshot = &settlementSnapshot
	}
	if originalSnapshot != nil && originalLegacySnapshot != nil {
		billingContext.TieredSnapshot = &settlementSnapshot
	}
	defer func() {
		billingContext.TieredBillingSnapshot = originalSnapshot
		billingContext.TieredSnapshot = originalLegacySnapshot
	}()

	reason := fmt.Sprintf("任务用量表达式结算，tier=%s", result.MatchedTier)
	recalculateTaskQuota(ctx, task, result.ActualQuotaAfterGroup, reason, result.MatchedTier, allowZero, result.Clamp)
}
