package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/relay/channel/ali"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// RelayAliASR 提供 DashScope 原生协议入口；模型在握手后的 run-task 中确定。
func RelayAliASR(c *gin.Context) {
	// 仅接受 TokenAuth 的显式凭证，沿用默认同源检查，不以浏览器会话 Cookie 授权。
	upgrade := websocket.Upgrader{HandshakeTimeout: 10 * time.Second}
	client, err := upgrade.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(c.Request.Context())
	frames, stopped := ali.ReadASRFrames(ctx, client)
	defer func() { cancel(); _ = client.Close(); <-stopped }()
	seen := make(map[string]struct{})
	idle := time.NewTimer(10 * time.Second)
	defer idle.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-idle.C:
			return
		case frame, ok := <-frames:
			if !ok || frame.Err != nil {
				return
			}
			request, parseErr := ali.ParseASRRequest(frame.Data)
			if frame.Type != websocket.TextMessage || parseErr != nil {
				writeAliASRError(client, "", "InvalidParameter", "Invalid ASR run-task request.")
				return
			}
			if _, duplicate := seen[request.Header.TaskID]; duplicate || len(seen) >= 1024 {
				writeAliASRError(client, request.Header.TaskID, "InvalidParameter", "Use a new task_id and reconnect when the session limit is reached.")
				return
			}
			seen[request.Header.TaskID] = struct{}{}
			idle.Stop()
			if !relayAliASRTask(c, ctx, client, frames, request, frame.Data) {
				return
			}
			idle.Reset(60 * time.Second)
		}
	}
}

func relayAliASRTask(c *gin.Context, ctx context.Context, client *websocket.Conn, frames <-chan ali.ASRFrame, request *ali.ASRRequest, data []byte) bool {
	// 每个任务独立快照，额度、分组、模型限制在复用连接时也重新检查。
	taskCtx := c.Copy()
	// 订阅预扣按请求 ID 幂等；同一 WebSocket 中的不同任务必须使用不同计费 ID。
	requestID := common.NewRequestId()
	taskCtx.Set(common.RequestIdKey, requestID)
	taskCtx.Set(common.UpstreamRequestIdKey, request.Header.TaskID)
	ctx = context.WithValue(ctx, common.RequestIdKey, requestID)
	startedAt := time.Now()
	var result ali.ASRResult
	var channelID int
	endReason := "access_denied"
	// 每个已解析的任务只输出一次摘要，包含开始前拒绝和上游失败，不记录音频或文字正文。
	defer func() {
		logger.LogInfo(taskCtx, fmt.Sprintf("ali_asr_task_summary connection_request_id=%q task_id=%q user_id=%d token_id=%d channel_id=%d model=%q end_reason=%q duration_seconds=%d usage_reported=%t final_sentences=%d final_characters=%d elapsed_ms=%d upstream_error_code=%q",
			c.GetString(common.RequestIdKey), request.Header.TaskID, taskCtx.GetInt("id"), taskCtx.GetInt("token_id"), channelID, request.Payload.Model,
			endReason, result.Duration, result.UsageReported, result.FinalSentences, result.FinalCharacters, time.Since(startedAt).Milliseconds(), result.UpstreamErrorCode))
	}()
	token, authErr := middleware.RefreshTokenAuth(taskCtx)
	if authErr != nil {
		writeAliASRError(client, request.Header.TaskID, "AccessDenied", "The API key is not available for this request.")
		return false
	}
	if token.ExpiredTime > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, time.Unix(token.ExpiredTime+1, 0))
		defer cancel()
	}
	taskCtx.Request = taskCtx.Request.WithContext(ctx)
	logger.LogInfo(taskCtx, fmt.Sprintf("ali_asr_task connection_request_id=%q task_id=%q", c.GetString(common.RequestIdKey), request.Header.TaskID))
	modelName := request.Payload.Model
	if !service.TokenCanUseModel(taskCtx, modelName) {
		writeAliASRError(client, request.Header.TaskID, "AccessDenied", "The API key is not allowed to use this model.")
		return false
	}
	recordSuccess, limitErr := middleware.BeginModelTaskRateLimit(taskCtx)
	if limitErr != nil {
		endReason = "rate_limit_error"
		if errors.Is(limitErr, middleware.ErrModelTaskRateLimited) {
			endReason = "rate_limited"
			writeAliASRError(client, request.Header.TaskID, "Throttling", "The model request rate limit has been reached.")
		} else {
			logger.LogWarn(taskCtx, "ali_asr_rate_limit_failed error=%q", limitErr.Error())
			writeAliASRError(client, request.Header.TaskID, "InternalError", "The ASR rate limit could not be checked.")
		}
		return false
	}
	common.SetContextKey(taskCtx, constant.ContextKeyRequestStartTime, time.Now())
	var selected *model.Channel
	var err error
	if pin, found, _ := service.GetChannelConstraints(taskCtx).ResolvedPin(); found {
		if !model.IsAdmin(token.UserId) {
			writeAliASRError(client, request.Header.TaskID, "AccessDenied", "Specifying a channel requires administrator access.")
			return false
		}
		selected, err = model.CacheGetChannel(pin.ChannelId)
	} else {
		selected, _, err = service.CacheGetRandomSatisfiedChannel(&service.RetryParam{
			Ctx: taskCtx, TokenGroup: common.GetContextKeyString(taskCtx, constant.ContextKeyUsingGroup),
			ModelName: modelName, RequestPath: ali.ASRPath, Retry: common.GetPointer(0),
		})
	}
	if err != nil || selected == nil || selected.Status != common.ChannelStatusEnabled || selected.Type != constant.ChannelTypeAli {
		endReason = "channel_unavailable"
		writeAliASRError(client, request.Header.TaskID, "ModelNotSupported", "No available Ali ASR channel for this model.")
		return false
	}
	channelID = selected.Id
	if apiErr := middleware.SetupContextForSelectedChannel(taskCtx, selected, modelName); apiErr != nil {
		endReason = "channel_unavailable"
		writeAliASRError(client, request.Header.TaskID, "InternalError", "The ASR channel is unavailable.")
		return false
	}
	info := relaycommon.GenRelayInfoWs(taskCtx, client)
	info.InitChannelMeta(taskCtx)
	info.IsStream = true
	// WebSocket 握手没有业务请求体，表达式参数应来自当前任务的原始报文。
	info.BillingRequestInput = &billingexpr.RequestInput{Body: data}
	if err = helper.ModelMappedHelper(taskCtx, info, nil); err != nil || info.UpstreamModelName != ali.ASRStreamingModel {
		endReason = "model_not_supported"
		writeAliASRError(client, request.Header.TaskID, "ModelNotSupported", "The selected model does not support this ASR protocol.")
		return false
	}
	price, err := helper.ModelPriceHelper(taskCtx, info, 1000, &types.TokenCountMeta{MaxTokens: 1})
	if err != nil {
		endReason = "pricing_error"
		writeAliASRError(client, request.Header.TaskID, "ModelPriceNotConfigured", "ASR model pricing is not configured correctly.")
		return false
	}
	if !price.FreeModel {
		if apiErr := service.PreConsumeBilling(taskCtx, price.QuotaToPreConsume, info); apiErr != nil {
			endReason = "quota_reservation_failed"
			writeAliASRError(client, request.Header.TaskID, "QuotaExhausted", "Insufficient quota for ASR.")
			return false
		}
	}
	refundReservation := true
	defer func() {
		if refundReservation && info.Billing != nil {
			info.Billing.Refund(taskCtx)
		}
	}()
	if err = service.ReserveASRDuration(taskCtx, info, 0); err != nil {
		endReason = "quota_reservation_failed"
		writeAliASRError(client, request.Header.TaskID, "QuotaExhausted", "Insufficient quota for ASR.")
		return false
	}
	adapter := &ali.Adaptor{}
	headers, err := adapter.ASRHeaders(taskCtx, info)
	if err != nil {
		endReason = "channel_configuration_error"
		writeAliASRError(client, request.Header.TaskID, "InternalError", "ASR channel headers are invalid.")
		return false
	}
	endReason = "stream_error"
	result = adapter.RelayASRTask(ctx, info, request, data, client, frames, headers, func(seconds int64) error {
		return service.ReserveASRDuration(taskCtx, info, seconds)
	})
	switch {
	case result.ClientGone:
		endReason = "client_disconnected"
	case result.QuotaExhausted:
		endReason = "quota_reservation_failed"
	case errors.Is(result.Err, context.DeadlineExceeded) && token.ExpiredTime > 0 && time.Now().Unix() > token.ExpiredTime:
		endReason = "token_expired"
	case result.Failed:
		endReason = "upstream_failed"
	case result.Finished:
		endReason = "completed"
	}
	if result.Finished || result.Duration > 0 {
		usage, usageErr := service.ASRDurationUsage(result.Duration)
		if usageErr == nil {
			// 已知用量交给统一结算；结算存储故障不能再当作未使用而全额退回预扣。
			refundReservation = false
			service.PostTextConsumeQuota(taskCtx, info, usage, []*common.Message{
				common.NewMessage(fmt.Sprintf("ASR audio duration: %d seconds; metering: 1000 units/minute; task_id: %s", result.Duration, request.Header.TaskID)),
			})
		}
	}
	if result.Err != nil {
		logger.LogWarn(ctx, "ali_asr_failed task_id=%q channel_id=%d duration_seconds=%d client_gone=%t error=%q", request.Header.TaskID, selected.Id, result.Duration, result.ClientGone, result.Err.Error())
		if !result.ClientGone {
			if errors.Is(result.Err, context.DeadlineExceeded) && token.ExpiredTime > 0 && time.Now().Unix() > token.ExpiredTime {
				writeAliASRError(client, request.Header.TaskID, "AccessDenied", "The API key has expired.")
			} else if result.QuotaExhausted {
				writeAliASRError(client, request.Header.TaskID, "QuotaExhausted", "Unable to reserve quota for continued ASR.")
			} else {
				writeAliASRError(client, request.Header.TaskID, "InternalError", "The ASR stream could not be completed.")
			}
		}
		return false
	}
	if result.Finished && !result.Failed && recordSuccess != nil {
		recordSuccess()
	}
	return result.Finished && !result.Failed
}

func writeAliASRError(conn *websocket.Conn, taskID, code, message string) {
	var response struct {
		Header struct {
			Event        string `json:"event"`
			TaskID       string `json:"task_id"`
			ErrorCode    string `json:"error_code"`
			ErrorMessage string `json:"error_message"`
		} `json:"header"`
		Payload struct{} `json:"payload"`
	}
	response.Header.Event = "task-failed"
	response.Header.TaskID = taskID
	response.Header.ErrorCode = code
	response.Header.ErrorMessage = message
	body, err := common.Marshal(response)
	if err == nil {
		_ = ali.WriteASRFrame(conn, websocket.TextMessage, body)
	}
}
