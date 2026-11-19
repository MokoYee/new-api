package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	protocoltripo "github.com/QuantumNous/new-api/pkg/tripo"
	"github.com/QuantumNous/new-api/relay"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/samber/lo"
	"github.com/tidwall/gjson"
)

func relayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	switch info.RelayMode {
	case relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits:
		err = relay.ImageHelper(c, info)
	case relayconstant.RelayModeAudioSpeech:
		fallthrough
	case relayconstant.RelayModeAudioTranslation:
		fallthrough
	case relayconstant.RelayModeAudioTranscription:
		err = relay.AudioHelper(c, info)
	case relayconstant.RelayModeRerank:
		err = relay.RerankHelper(c, info)
	case relayconstant.RelayModeEmbeddings:
		err = relay.EmbeddingHelper(c, info)
	case relayconstant.RelayModeResponses, relayconstant.RelayModeResponsesCompact:
		err = relay.ResponsesHelper(c, info)
	case relayconstant.RelayModeAlphaSearch:
		err = relay.AlphaSearchHelper(c, info)
	case relayconstant.RelayModeToolsSearch, relayconstant.RelayModeToolsFetch:
		err = relay.DeepSeekToolsHelper(c, info)
	default:
		err = relay.TextHelper(c, info)
	}
	return err
}

func geminiRelayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	if strings.Contains(c.Request.URL.Path, "embed") {
		err = relay.GeminiEmbeddingHandler(c, info)
	} else {
		err = relay.GeminiHelper(c, info)
	}
	return err
}

func Relay(c *gin.Context, relayFormat types.RelayFormat) {

	requestId := c.GetString(common.RequestIdKey)
	//group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	//originalModel := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)

	var (
		newAPIError *types.NewAPIError
		ws          *websocket.Conn
		relayInfo   *relaycommon.RelayInfo
	)
	service.InitializeGatewayTelemetry(c, relayFormat)
	defer func() {
		if recovered := recover(); recovered != nil {
			service.FinalizeGatewayTelemetryPanic(c, relayInfo)
			panic(recovered)
		}
		if newAPIError != nil {
			service.FinalizeGatewayTelemetryFailure(c, relayInfo, newAPIError)
			return
		}
		service.FinalizeGatewayTelemetrySuccess(c, relayInfo, service.GatewayTelemetryUsage{})
	}()

	if relayFormat == types.RelayFormatOpenAIRealtime {
		var err error
		ws, err = upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			helper.WssError(c, ws, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry()).ToOpenAIError())
			return
		}
		defer ws.Close()
	}

	var ingressRecord []relaycommon.RequestPluginRecord
	// Registered first so that it runs last: the request plugins' report
	// hooks receive the request once the client has the whole response and
	// the request has settled.
	defer func() {
		requestplugin.Report(c, relayFormat, relayInfo, ingressRecord, newAPIError)
	}()

	defer func() {
		if newAPIError != nil {
			logger.LogError(c, fmt.Sprintf("relay error: %s", common.LocalLogPreview(newAPIError.Error())))
			if retrySafetyEnabled() && (requestContextDone(c) || (relayInfo != nil && relayInfo.HasPayloadStarted()) || (c.Writer != nil && c.Writer.Written())) {
				return
			}
			newAPIError.SetMessage(common.MessageWithRequestId(newAPIError.Error(), requestId))
			upstreamURLs := common.UpstreamAddresses(c)
			if relayFormat != types.RelayFormatOpenAIRealtime && c.Writer.Written() &&
				strings.HasPrefix(c.Writer.Header().Get("Content-Type"), "text/event-stream") {
				writeRelayStreamError(c, relayFormat, newAPIError)
				return
			}
			if relayFormat != types.RelayFormatOpenAIRealtime {
				c.Header("Content-Type", "application/json; charset=utf-8")
			}
			switch relayFormat {
			case types.RelayFormatOpenAIRealtime:
				helper.WssError(c, ws, newAPIError.ToOpenAIError(upstreamURLs...))
			case types.RelayFormatClaude:
				c.JSON(newAPIError.StatusCode, gin.H{
					"type":  "error",
					"error": newAPIError.ToClaudeError(upstreamURLs...),
				})
			default:
				c.JSON(newAPIError.StatusCode, gin.H{
					"error": newAPIError.ToOpenAIError(upstreamURLs...),
				})
			}
		}
	}()

	// Ingress takes the request plugin plan and may patch the stored body
	// before it is parsed. A Realtime session runs its instances on its
	// events instead.
	var ingressSteps []relaycommon.RequestPluginStep
	if relayFormat == types.RelayFormatOpenAIRealtime {
		requestplugin.StartRealtime(c)
	} else if ingressSteps, ingressRecord, newAPIError = requestplugin.Ingress(c, relayFormat); newAPIError != nil {
		// The request reached no channel; its error log shows what the
		// plugins did.
		ingress := &relaycommon.RelayInfo{}
		ingress.SetRequestPluginIngress(ingressSteps, ingressRecord)
		service.RecordRelayErrorLog(c, 0, newAPIError, ingress)
		return
	}

	request, err := helper.GetAndValidateRequest(c, relayFormat)
	if err != nil {
		// Map "request body too large" to 413 so clients can handle it correctly
		if common.IsRequestBodyTooLargeError(err) || errors.Is(err, common.ErrRequestBodyTooLarge) {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
		} else {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		return
	}

	relayInfo, err = relaycommon.GenRelayInfo(c, relayFormat, request, ws)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeGenRelayInfoFailed)
		return
	}
	relaycommon.SetRelayInfo(c, relayInfo)
	relayInfo.SetRequestPluginIngress(ingressSteps, ingressRecord)

	needCountToken := constant.CountToken
	var meta *types.TokenCountMeta
	if needCountToken {
		meta = request.GetTokenCountMeta()
	} else {
		meta = fastTokenCountMetaForPricing(request)
	}

	tokens, err := service.EstimateRequestToken(c, meta, relayInfo)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeCountTokenFailed)
		return
	}

	relayInfo.SetEstimatePromptTokens(tokens)

	priceData, err := helper.ModelPriceHelper(c, relayInfo, tokens, meta)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithStatusCode(http.StatusBadRequest))
		return
	}

	// common.SetContextKey(c, constant.ContextKeyTokenCountMeta, meta)

	if priceData.FreeModel {
		logger.LogInfo(c, fmt.Sprintf("模型 %s 免费，跳过预扣费", relayInfo.OriginModelName))
	} else {
		newAPIError = service.PreConsumeBilling(c, priceData.QuotaToPreConsume, relayInfo)
		if newAPIError != nil {
			return
		}
	}

	defer func() {
		recovered := recover()
		resultErr := newAPIError
		if recovered != nil {
			resultErr = types.NewError(fmt.Errorf("relay panic: %v", recovered), types.ErrorCodeBadResponse)
		}
		if relayFormat != types.RelayFormatOpenAIRealtime {
			perfmetrics.RecordRelayResult(c.Request.Context(), relayInfo, resultErr)
		}
		if recovered != nil {
			panic(recovered)
		}
	}()

	generalSettings := operation_setting.GetGeneralSetting()
	if relayFormat == types.RelayFormatClaude && relayInfo.IsStream && generalSettings.PingIntervalEnabled {
		stopKeepAlive := helper.StartStreamKeepAlive(c, time.Duration(generalSettings.PingIntervalSeconds)*time.Second)
		defer stopKeepAlive()
	}

	if newAPIError = relay.PrepareRequestBilling(c, relayInfo); newAPIError != nil {
		return
	}
	defer func() {
		newAPIError = relay.RefundFailedRequestBilling(c, relayInfo, newAPIError)
	}()

	var responseCacheCapture *service.ResponseCacheCapture
	if service.ResponseCacheAvailable() {
		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr == nil {
			body, bytesErr := bodyStorage.Bytes()
			if bytesErr == nil {
				capture, hit, cacheErr := service.BeginResponseCache(c, relayInfo, relayFormat, body)
				if hit {
					if cacheErr != nil {
						logger.LogWarn(c, "response cache replay failed: "+cacheErr.Error())
					}
					return
				} else if cacheErr != nil {
					logger.LogWarn(c, "response cache lookup failed, continuing relay: "+cacheErr.Error())
				} else if capture != nil {
					responseCacheCapture = capture
					service.PrepareResponseCacheFillOnClientAbort(c, responseCacheCapture)
					defer func() {
						if newAPIError != nil {
							service.AbortResponseCache(c, relayInfo, responseCacheCapture)
							return
						}
						if cacheErr := service.FinalizeResponseCache(c, relayInfo, responseCacheCapture); cacheErr != nil {
							logger.LogWarn(c, "response cache write failed: "+cacheErr.Error())
						}
					}()
				}
			}
		}
	}

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: c.Request.URL.Path,
		Retry:       common.GetPointer(0),
	}
	relayInfo.RetryIndex = 0
	relayInfo.LastError = nil
	var pendingChannel *model.Channel
	var pendingFailure *pendingChannelFailure
	retryLimit := effectiveRelayRetryLimit(c, common.RetryTimes)

	for ; retryParam.GetRetry() <= retryLimit; retryParam.IncreaseRetry() {
		relayInfo.RetryIndex = retryParam.GetRetry()
		relayInfo.ResetAttemptState()
		service.ResetUpstreamCacheControlAttempt(c)
		if retrySafetyEnabled() && requestContextDone(c) {
			if pendingFailure != nil {
				pendingFailure.stop(RetryStopClientAborted)
				pendingFailure.record(c, relayInfo)
				pendingFailure = nil
			}
			newAPIError = clientAbortedAPIError(c)
			break
		}
		channel := pendingChannel
		pendingChannel = nil
		if channel == nil {
			var channelErr *types.NewAPIError
			channel, channelErr = getChannel(c, relayInfo, retryParam)
			if channelErr != nil {
				logger.LogError(c, channelErr.Error())
				if relayInfo.LastError != nil && retryParam.GetRetry() > 0 {
					newAPIError = relayInfo.LastError
				} else {
					newAPIError = channelErr
				}
				break
			}
		}
		addUsedChannel(c, channel.Id)
		if billingErr := service.PrepareTieredBillingForSelectedGroup(c, relayInfo); billingErr != nil {
			newAPIError = billingErr
			break
		}

		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			if pendingFailure != nil {
				pendingFailure.stop(RetryStopLocalError)
				pendingFailure.record(c, relayInfo)
				pendingFailure = nil
			}
			// Ensure consistent 413 for oversized bodies even when error occurs later (e.g., retry path)
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
			} else {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)
		if !waitBeforeChannelAttempt(c, retryParam, channel.Id) {
			if pendingFailure != nil {
				pendingFailure.stop(RetryStopClientAborted)
				pendingFailure.record(c, relayInfo)
				pendingFailure = nil
			}
			newAPIError = clientAbortedAPIError(c)
			break
		}
		if retryParam.GetRetry() > 0 && retrySafetyBudgetExceeded(relayInfo, 0) {
			if pendingFailure != nil {
				pendingFailure.stop(RetryStopSafetyBudgetExceeded)
				pendingFailure.record(c, relayInfo)
				pendingFailure = nil
			}
			newAPIError = relayInfo.LastError
			break
		}
		retryParam.RecordAttempt(channel.Id)
		attempt := captureAttemptSnapshot(c, channel, retryParam)
		captureGatewayTelemetryAttempt(c, attempt, nil, RetryDecision{})
		channelFailure := *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan())

		// The request plugins' reply checks read the answer this attempt
		// writes; without a reply instance nothing changes.
		finishReply := requestplugin.Reply(c, relayFormat, relayInfo)
		switch relayFormat {
		case types.RelayFormatOpenAIRealtime:
			newAPIError = relay.WssHelper(c, relayInfo)
		case types.RelayFormatClaude:
			newAPIError = relay.ClaudeHelper(c, relayInfo)
		case types.RelayFormatGemini:
			newAPIError = geminiRelayHandler(c, relayInfo)
		default:
			newAPIError = relayHandler(c, relayInfo)
		}
		finishReply()
		if pendingFailure != nil {
			pendingFailure.record(c, relayInfo)
			pendingFailure = nil
		}
		newAPIError = normalizeRelayResult(c, relayInfo, newAPIError)

		if newAPIError == nil {
			service.MarkRequestPolicySuccess(c, relayInfo.StreamStatus)
			relayInfo.LastError = nil
			return
		}

		newAPIError = service.NormalizeViolationFeeError(newAPIError)
		relayInfo.LastError = newAPIError
		decision := decideRelayRetry(c, relayInfo, newAPIError, retryLimit-retryParam.GetRetry())
		recordFailure := shouldRecordChannelFailure(decision)
		if recordFailure && markChannelPendingAutoDisable(retryParam, channelFailure, newAPIError) {
			scheduleChannelAutoDisable(channelFailure, newAPIError)
		}
		if decision.WillRetry {
			nextChannel, channelErr := getChannel(c, relayInfo, retryParam)
			if channelErr != nil || nextChannel == nil {
				if channelErr != nil {
					logger.LogError(c, channelErr.Error())
				}
				decision.WillRetry = false
				decision.StopReason = RetryStopNoEligibleChannel
			} else if retryWouldExceedSafetyBudget(relayInfo, retryParam, nextChannel.Id) {
				decision.WillRetry = false
				decision.StopReason = RetryStopSafetyBudgetExceeded
			} else {
				pendingChannel = nextChannel
			}
		}
		attempt.Finish(decision, relayInfo)
		attempt.ClientStatusCode = newAPIError.StatusCode
		captureGatewayTelemetryAttempt(c, attempt, newAPIError, decision)

		if recordFailure {
			if decision.WillRetry {
				pendingFailure = &pendingChannelFailure{
					channelError: channelFailure,
					err:          newAPIError,
					attempt:      attempt,
					decision:     decision,
					writeLog:     true,
				}
			} else {
				processChannelError(c, channelFailure, newAPIError, relayInfo, attempt, decision, true)
			}
		}

		if !decision.WillRetry {
			break
		}
	}
	if pendingFailure != nil {
		pendingFailure.stop(RetryStopRetryExhausted)
		pendingFailure.record(c, relayInfo)
	}

	useChannel := c.GetStringSlice("use_channel")
	if retryLogStr := relayRetryLogMessage(useChannel, false); retryLogStr != "" {
		logger.LogInfo(c, retryLogStr)
	}
}

func writeRelayStreamError(c *gin.Context, format types.RelayFormat, apiError *types.NewAPIError) {
	// 心跳提交响应头后，最终错误继续通过同一个流返回。
	status, _ := common.GetContextKeyType[*relaycommon.StreamStatus](c, constant.ContextKeyResponseStreamStatus)
	if status == nil {
		status = relaycommon.NewStreamStatus()
		common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, status)
	}
	status.MarkFailed(string(apiError.GetErrorCode()), string(apiError.GetErrorType()), apiError.StatusCode)
	upstreamURLs := common.UpstreamAddresses(c)
	if format == types.RelayFormatClaude {
		_ = helper.ClaudeData(c, dto.ClaudeResponse{Type: "error", Error: apiError.ToClaudeError(upstreamURLs...)})
		return
	}
	_ = helper.ObjectData(c, gin.H{"error": apiError.ToOpenAIError(upstreamURLs...)})
	helper.Done(c)
}

var upgrader = websocket.Upgrader{
	Subprotocols: []string{"realtime", "responses"}, // WS 握手支持的协议，如果有使用 Sec-WebSocket-Protocol，则必须在此声明对应的 Protocol
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域
	},
}

func addUsedChannel(c *gin.Context, channelId int) {
	useChannel := c.GetStringSlice("use_channel")
	useChannel = append(useChannel, fmt.Sprintf("%d", channelId))
	c.Set("use_channel", useChannel)
}

func relayRetryLogMessage(useChannel []string, videoAssetRepairRetried bool) string {
	if len(useChannel) <= 1 {
		return ""
	}
	if videoAssetRepairRetried {
		return fmt.Sprintf("素材修复后重放：channel=%s attempts=%d", strings.TrimSpace(useChannel[len(useChannel)-1]), len(useChannel))
	}
	return fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
}

type AttemptSnapshot struct {
	AttemptIndex        int
	RetryRound          int
	ChannelID           int
	ChannelName         string
	ChannelType         int
	IsMultiKey          bool
	MultiKeyIndex       int
	ChannelAttemptCount int
	UsedChannels        []string
	PayloadStarted      bool
	IsStream            bool
	Elapsed             time.Duration
	ChannelAffinity     any
	StartedAt           time.Time
	Duration            time.Duration
	UpstreamStatusCode  int
	ClientStatusCode    int
}

type pendingChannelFailure struct {
	channelError types.ChannelError
	err          *types.NewAPIError
	attempt      *AttemptSnapshot
	decision     RetryDecision
	writeLog     bool
	taskError    *taskdto.TaskError
}

func (pending *pendingChannelFailure) stop(reason RetryStopReason) {
	if pending == nil {
		return
	}
	pending.decision.WillRetry = false
	pending.decision.StopReason = reason
}

func (pending *pendingChannelFailure) record(c *gin.Context, info *relaycommon.RelayInfo) {
	if pending == nil {
		return
	}
	logged := processChannelError(c, pending.channelError, pending.err, info, pending.attempt, pending.decision, pending.writeLog)
	if pending.taskError != nil {
		pending.taskError.UsageErrorLogged = logged
	}
}

func captureAttemptSnapshot(c *gin.Context, channel *model.Channel, retryParam *service.RetryParam) *AttemptSnapshot {
	snapshot := &AttemptSnapshot{StartedAt: time.Now()}
	if retryParam != nil {
		snapshot.AttemptIndex = retryParam.AttemptCount - 1
		if snapshot.AttemptIndex < 0 {
			snapshot.AttemptIndex = 0
		}
		snapshot.RetryRound = retryParam.RetryRound
		snapshot.ChannelAttemptCount = retryParam.ChannelAttemptCounts[channel.Id]
	}
	if channel != nil {
		snapshot.ChannelID = channel.Id
		snapshot.ChannelName = channel.Name
		snapshot.ChannelType = channel.Type
		snapshot.IsMultiKey = channel.ChannelInfo.IsMultiKey
	}
	if c != nil {
		snapshot.MultiKeyIndex = common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex)
		snapshot.UsedChannels = append([]string(nil), c.GetStringSlice("use_channel")...)
		affinityOther := model.NewLogOther()
		service.AppendChannelAffinityAdminInfo(c, affinityOther)
		if adminInfo, ok := affinityOther.Snapshot()["admin_info"].(map[string]any); ok {
			snapshot.ChannelAffinity = adminInfo["channel_affinity"]
		}
	}
	return snapshot
}

func (snapshot *AttemptSnapshot) Finish(decision RetryDecision, info *relaycommon.RelayInfo) {
	if snapshot == nil {
		return
	}
	snapshot.Duration = time.Since(snapshot.StartedAt)
	snapshot.UpstreamStatusCode = decision.UpstreamStatusCode
	if info != nil && snapshot.UpstreamStatusCode == 0 {
		snapshot.UpstreamStatusCode = info.GetUpstreamStatusCode()
	}
	if info != nil {
		snapshot.PayloadStarted = info.HasPayloadStarted()
		snapshot.IsStream = info.IsStream
		if !info.StartTime.IsZero() {
			snapshot.Elapsed = time.Since(info.StartTime)
		}
	}
}

func fastTokenCountMetaForPricing(request dto.Request) *types.TokenCountMeta {
	if request == nil {
		return &types.TokenCountMeta{}
	}
	meta := &types.TokenCountMeta{
		TokenType: types.TokenTypeTokenizer,
	}
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		maxCompletionTokens := lo.FromPtrOr(r.MaxCompletionTokens, uint(0))
		maxTokens := lo.FromPtrOr(r.MaxTokens, uint(0))
		if maxCompletionTokens > maxTokens {
			meta.MaxTokens = int(maxCompletionTokens)
		} else {
			meta.MaxTokens = int(maxTokens)
		}
	case *dto.OpenAIResponsesRequest:
		meta.MaxTokens = int(lo.FromPtrOr(r.MaxOutputTokens, uint(0)))
	case *dto.ClaudeRequest:
		meta.MaxTokens = int(lo.FromPtr(r.MaxTokens))
	case *dto.ImageRequest:
		// Pricing for image requests depends on ImagePriceRatio; safe to compute even when CountToken is disabled.
		return r.GetTokenCountMeta()
	default:
		// Best-effort: leave CombineText empty to avoid large allocations.
	}
	return meta
}

func getChannel(c *gin.Context, info *relaycommon.RelayInfo, retryParam *service.RetryParam) (*model.Channel, *types.NewAPIError) {
	if info.ChannelMeta == nil {
		autoBan := c.GetBool("auto_ban")
		autoBanInt := 1
		if !autoBan {
			autoBanInt = 0
		}
		return &model.Channel{
			Id:          c.GetInt("channel_id"),
			Type:        c.GetInt("channel_type"),
			Name:        c.GetString("channel_name"),
			AutoBan:     &autoBanInt,
			ChannelInfo: model.ChannelInfo{IsMultiKey: common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey)},
		}, nil
	}
	channel, selectGroup, err := service.CacheGetRandomSatisfiedChannel(retryParam)
	if err != nil {
		return nil, types.NewError(errors.New(i18n.T(c, i18n.MsgRelayRetryGetChannelFailed, map[string]any{"Group": selectGroup, "Model": info.OriginModelName, "Error": err.Error()})), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if channel == nil {
		return nil, types.NewError(errors.New(i18n.T(c, i18n.MsgRelayRetryNoAvailableChannel, map[string]any{"Group": selectGroup, "Model": info.OriginModelName})), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}

	info.PriceData.GroupRatioInfo = helper.HandleGroupRatio(c, info)

	service.RequestPolicy(c).BeginAttempt(channel, selectGroup)
	newAPIError := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName)
	if newAPIError != nil {
		return nil, newAPIError
	}
	return channel, nil
}

func processChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo, attempt *AttemptSnapshot, decision RetryDecision, writeConsoleLog bool) bool {
	var miniMaxError *taskdto.MiniMaxTaskErrorResponse
	if c.Request != nil && c.Request.URL != nil && c.Request.URL.Path == "/v2/video_generation" {
		if response, valid := taskdto.ParseMiniMaxTaskError(err.StatusCode, []byte(err.Error())); valid {
			miniMaxError = &response
			if response.RequestID != "" {
				c.Set(common.UpstreamRequestIdKey, response.RequestID)
			}
		}
	}
	captureGatewayTelemetryAttempt(c, attempt, err, decision)
	if writeConsoleLog {
		logger.LogError(c, fmt.Sprintf("channel error (channel #%d, upstream status: %d, client status: %d): %s", channelError.ChannelId, decision.UpstreamStatusCode, err.StatusCode, common.LocalLogPreview(err.Error())))
	}
	// 不要使用context获取渠道信息，异步处理时可能会出现渠道信息不一致的情况
	if constant.ErrorLogEnabled && types.IsRecordErrorLog(err) {
		// 保存错误日志到mysql中
		userId := c.GetInt("id")
		tokenName := c.GetString("token_name")
		modelName := c.GetString("original_model")
		tokenId := c.GetInt("token_id")
		userGroup := c.GetString("group")
		channelId := channelError.ChannelId
		other := model.NewLogOther()
		if c.Request != nil && c.Request.URL != nil {
			other.SetPublic("request_path", c.Request.URL.Path)
		}
		other.SetPublic("error_type", err.GetErrorType())
		other.SetPublic("error_code", err.GetErrorCode())
		other.SetPublic("status_code", err.StatusCode)
		other.SetPublic("upstream_status_code", decision.UpstreamStatusCode)
		if relayInfo != nil && len(relayInfo.RequestPluginRecord) > 0 {
			// Error logs use this path directly instead of the normal consume-log
			// builder, so preserve the public request-plugin audit here as well.
			record := append([]relaycommon.RequestPluginRecord(nil), relayInfo.RequestPluginRecord...)
			other.SetPublic("request_plugins", relaycommon.CapRequestPluginRecord(record))
		}
		if miniMaxError != nil {
			other.SetPublic("error_type", miniMaxError.Error.Type)
			other.SetPublic("error_code", miniMaxError.Error.Type)
			other.SetPublic("http_code", miniMaxError.Error.HTTPCode)
		}
		adminInfo := make(map[string]any)
		adminInfo["channel_id"] = channelId
		adminInfo["channel_name"] = channelError.ChannelName
		adminInfo["channel_type"] = channelError.ChannelType
		if attempt != nil {
			adminInfo["use_channel"] = attempt.UsedChannels
		} else {
			adminInfo["use_channel"] = c.GetStringSlice("use_channel")
		}
		if attempt != nil && attempt.IsMultiKey {
			adminInfo["is_multi_key"] = true
			adminInfo["multi_key_index"] = attempt.MultiKeyIndex
		}
		if relayInfo != nil && len(relayInfo.RequestPluginSteps) > 0 {
			// Keep the administrator audit of plugins that rejected this attempt.
			adminInfo["request_plugins"] = relayInfo.RequestPluginSteps
		}
		adminInfo["retry"] = buildRetryAttemptAdminInfo(c, relayInfo, attempt, decision)
		if attempt != nil && attempt.ChannelAffinity != nil {
			adminInfo["channel_affinity"] = attempt.ChannelAffinity
		} else {
			affinityOther := model.NewLogOther()
			service.AppendChannelAffinityAdminInfo(c, affinityOther)
			if affinityInfo, ok := affinityOther.Snapshot()["admin_info"].(map[string]any); ok {
				if value, exists := affinityInfo["channel_affinity"]; exists {
					adminInfo["channel_affinity"] = value
				}
			}
		}
		// 仅当上游原始状态码为 4xx + 开关开启时，记录请求体/请求头/上游响应体到 admin_info
		// （仅管理员可见）。用 GetUpstreamStatusCode 而非 err.StatusCode：后者可能已被
		// ResetStatusCode 按 status_code_mapping 重映射，导致与"上游 4xx"语义错配。
		if constant.ErrorLogDetailEnabled && err != nil &&
			decision.UpstreamStatusCode >= 400 && decision.UpstreamStatusCode < 500 {
			detail := make(map[string]interface{})
			if body, ok := service.ReadRequestBodyForErrorDetail(c); ok {
				detail["request_body"] = body
			}
			if headers := service.SanitizeRequestHeadersForErrorDetail(c); len(headers) > 0 {
				detail["request_headers"] = headers
			}
			if rb := err.GetResponseBody(); rb != "" {
				detail["response_body"] = rb // stash 时已截断
			}
			adminInfo["error_detail"] = detail
		}
		other.MergeAdmin(adminInfo)
		startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
		if startTime.IsZero() {
			startTime = time.Now()
		}
		useTimeSeconds := int(time.Since(startTime).Seconds())
		if attempt != nil {
			// 错误日志代表当前渠道 attempt，不能把后续重试耗时累计到本条记录。
			useTimeSeconds = int(attempt.Duration / time.Second)
		}
		content := err.MaskSensitiveErrorWithStatusCode()
		if c.Request != nil && c.Request.URL != nil &&
			(relayconstant.IsOfficialVideoTaskCollectionPath(c.Request.URL.Path) || relayconstant.IsOfficialVideoTaskDetailPath(c.Request.URL.Path)) {
			// 使用日志的内容对普通用户可见，必须复用公开协议，不能存放供应商原始信封。
			taskErr := &taskdto.TaskError{
				Code: "fail_to_fetch_task", Message: err.Error(), StatusCode: err.StatusCode,
				RequestID: c.GetString(common.RequestIdKey),
			}
			var response any
			if relayconstant.IsVolcArkVideoTaskCollectionPath(c.Request.URL.Path) || relayconstant.IsVolcArkVideoTaskDetailPath(c.Request.URL.Path) {
				_, arkResponse := volcArkTaskErrorResponse(taskErr)
				arkResponse.Error.Message = common.MaskSensitiveInfo(arkResponse.Error.Message)
				other.SetPublic("error_code", arkResponse.Error.Code)
				response = arkResponse
			} else {
				unifiedResponse := normalizeUpstreamTaskError(taskErr, taskErr.RequestID)
				unifiedResponse.Message = common.MaskSensitiveInfo(unifiedResponse.Message)
				other.SetPublic("error_code", unifiedResponse.Code)
				response = unifiedResponse
			}
			encoded, encodeErr := common.Marshal(response)
			if encodeErr != nil {
				logger.LogError(c, "encode public video task error: "+encodeErr.Error())
				content = fmt.Sprintf("status_code=%d, %s", err.StatusCode, taskdto.NewVolcArkTaskFallbackError(err.StatusCode).Message)
			} else {
				content = fmt.Sprintf("status_code=%d, %s", err.StatusCode, string(encoded))
			}
		}
		model.RecordErrorLog(c, userId, channelId, modelName, tokenName, content, tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
		return true
	}
	return false
}

func captureGatewayTelemetryAttempt(c *gin.Context, attempt *AttemptSnapshot, relayErr *types.NewAPIError, decision RetryDecision) {
	if attempt == nil {
		return
	}
	errorCode := ""
	if relayErr != nil {
		errorCode = string(relayErr.GetErrorCode())
	}
	clientAborted := decision.StopReason == RetryStopClientAborted
	service.CaptureGatewayTelemetryAttempt(c, service.GatewayTelemetryAttempt{
		AttemptIndex:        attempt.AttemptIndex,
		RetryRound:          attempt.RetryRound,
		ChannelID:           attempt.ChannelID,
		StartedAt:           attempt.StartedAt.UnixMilli(),
		DurationMs:          attempt.Duration.Milliseconds(),
		ElapsedMs:           attempt.Elapsed.Milliseconds(),
		UpstreamStatusCode:  attempt.UpstreamStatusCode,
		ClientStatusCode:    attempt.ClientStatusCode,
		ErrorCode:           errorCode,
		ErrorCategory:       service.GatewayTelemetryErrorCategory(attempt.UpstreamStatusCode, errorCode, clientAborted),
		RetryEligible:       decision.Eligible,
		WillRetry:           decision.WillRetry,
		RetryStopReason:     string(decision.StopReason),
		PayloadStarted:      attempt.PayloadStarted,
		ClientAborted:       clientAborted,
		ChannelAttemptCount: attempt.ChannelAttemptCount,
	})
}

func markChannelPendingAutoDisable(retryParam *service.RetryParam, channelError types.ChannelError, err *types.NewAPIError) bool {
	if !channelError.AutoBan || !service.ShouldDisableChannel(err) {
		return false
	}
	if retryParam != nil {
		retryParam.ExcludeChannel(channelError.ChannelId)
	}
	return true
}

func scheduleChannelAutoDisable(channelError types.ChannelError, err *types.NewAPIError) {
	// channelError is a snapshot because the request context may already point
	// at the next selected channel when the asynchronous update runs.
	gopool.Go(func() {
		service.DisableChannel(channelError, err.ErrorWithStatusCode())
	})
}

func buildRetryAttemptAdminInfo(c *gin.Context, relayInfo *relaycommon.RelayInfo, attempt *AttemptSnapshot, decision RetryDecision) map[string]interface{} {
	retryInfo := map[string]interface{}{
		"retry_eligible":       decision.Eligible,
		"will_retry":           decision.WillRetry,
		"retry_stop_reason":    string(decision.StopReason),
		"upstream_status_code": decision.UpstreamStatusCode,
		"client_aborted":       decision.StopReason == RetryStopClientAborted,
	}
	if attempt != nil {
		retryInfo["attempt_index"] = attempt.AttemptIndex
		retryInfo["retry_round"] = attempt.RetryRound
		retryInfo["channel_attempt_count"] = attempt.ChannelAttemptCount
		retryInfo["attempt_duration_ms"] = attempt.Duration.Milliseconds()
		retryInfo["client_status_code"] = attempt.ClientStatusCode
		retryInfo["payload_started"] = attempt.PayloadStarted
		if attempt.Elapsed > 0 {
			retryInfo["elapsed_ms"] = attempt.Elapsed.Milliseconds()
		}
	}
	if relayInfo != nil {
		if attempt == nil {
			retryInfo["payload_started"] = relayInfo.HasPayloadStarted()
		}
		if attempt == nil && !relayInfo.StartTime.IsZero() {
			retryInfo["elapsed_ms"] = time.Since(relayInfo.StartTime).Milliseconds()
		}
		if !decision.WillRetry {
			route := []string(nil)
			if attempt != nil && len(attempt.UsedChannels) > 0 {
				route = attempt.UsedChannels
			} else if c != nil {
				route = c.GetStringSlice("use_channel")
			}
			attemptCount := len(route)
			if attemptCount == 0 && attempt != nil {
				attemptCount = attempt.AttemptIndex + 1
			}
			retryCount := attemptCount - 1
			if retryCount < 0 {
				retryCount = 0
			}
			retryInfo["attempt_count"] = attemptCount
			retryInfo["retry_count"] = retryCount
			isStream := relayInfo.IsStream
			payloadStarted := relayInfo.HasPayloadStarted()
			if attempt != nil {
				isStream = attempt.IsStream
				payloadStarted = attempt.PayloadStarted
			}
			if isStream && payloadStarted {
				retryInfo["outcome"] = "stream_interrupted"
			} else if retryCount > 0 {
				retryInfo["outcome"] = "terminal_error_after_retry"
			} else {
				retryInfo["outcome"] = "terminal_error_no_retry"
			}
		}
	}
	return retryInfo
}

func RelayMidjourney(c *gin.Context) {
	policy := service.RequestPolicy(c)
	defer func() {
		if policy.Attempts > 0 && !policy.Successful {
			service.RecordRequestPolicyTermination(c, types.NewErrorWithStatusCode(errors.New("Midjourney submission failed"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway, types.ErrOptionWithSkipRetry()))
		}
	}()
	var relayInfo *relaycommon.RelayInfo
	var reportErr *types.NewAPIError
	// Registered first so that it runs last: the request plugins' report
	// hooks receive a submission once the client has the response.
	defer func() {
		requestplugin.Report(c, types.RelayFormatMjProxy, relayInfo, nil, reportErr)
	}()
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatMjProxy, nil, nil)

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"description": fmt.Sprintf("failed to generate relay info: %s", err.Error()),
			"type":        "upstream_error",
			"code":        4,
		})
		return
	}

	var mjErr *taskdto.MidjourneyResponse
	switch relayInfo.RelayMode {
	case relayconstant.RelayModeMidjourneyNotify:
		mjErr = relay.RelayMidjourneyNotify(c)
	case relayconstant.RelayModeMidjourneyTaskFetch, relayconstant.RelayModeMidjourneyTaskFetchByCondition:
		mjErr = relay.RelayMidjourneyTask(c, relayInfo.RelayMode)
	case relayconstant.RelayModeMidjourneyTaskImageSeed:
		mjErr = relay.RelayMidjourneyTaskImageSeed(c)
	default:
		if reportErr = midjourneyRequestPlugins(c, relayInfo); reportErr != nil {
			code := constant.MjRequestError
			if reportErr.StatusCode >= http.StatusInternalServerError {
				code = constant.MjErrorUnknown
			}
			c.JSON(reportErr.StatusCode, gin.H{
				"description": common.MessageWithRequestId(reportErr.Error(), c.GetString(common.RequestIdKey)),
				"type":        string(reportErr.GetErrorCode()),
				"code":        code,
			})
			return
		}
		if relayInfo.RelayMode == relayconstant.RelayModeSwapFace {
			mjErr = relay.RelaySwapFace(c, relayInfo)
		} else {
			mjErr = relay.RelayMidjourneySubmit(c, relayInfo)
		}
	}
	//err = relayMidjourneySubmit(c, relayMode)
	log.Println(mjErr)
	if mjErr != nil {
		policy.Successful = false
		statusCode := http.StatusBadRequest
		if mjErr.Code == 30 {
			mjErr.Result = i18n.T(c, i18n.MsgRelayGroupSaturated)
			statusCode = http.StatusTooManyRequests
		}
		reportErr = types.NewErrorWithStatusCode(fmt.Errorf("%s %s", mjErr.Description, mjErr.Result), types.ErrorCodeBadResponseStatusCode, statusCode)
		c.JSON(statusCode, gin.H{
			"description": fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result),
			"type":        "upstream_error",
			"code":        mjErr.Code,
		})
		channelId := c.GetInt("channel_id")
		logger.LogError(c, common.LogText("relay error (channel #%d, status code %d): %s", channelId, statusCode, fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result)))
	}
}

// midjourneyRequestPlugins runs the request plugins of a Midjourney
// submission on its client body before the body is read: the request's
// ingress, then the late ingress of its channel. A Midjourney submission
// has one attempt, so the late record stays with the request's. A stop is
// written to the error log.
func midjourneyRequestPlugins(c *gin.Context, relayInfo *relaycommon.RelayInfo) *types.NewAPIError {
	_, steps, record, apiErr := requestplugin.SubmitIngress(c, types.RelayFormatMjProxy, common.GetContextKeyString(c, constant.ContextKeyOriginalModel))
	relayInfo.SetRequestPluginIngress(steps, record)
	channelID := 0
	if apiErr == nil {
		relayInfo.InitChannelMeta(c)
		channelID = relayInfo.ChannelId
		_, apiErr = requestplugin.TaskAttempt(c, relayInfo)
		relayInfo.SetRequestPluginIngress(relayInfo.RequestPluginSteps, relayInfo.RequestPluginRecord)
	}
	if apiErr != nil {
		service.RecordRelayErrorLog(c, channelID, apiErr, relayInfo)
	}
	return apiErr
}

func RelayNotImplemented(c *gin.Context) {
	err := types.OpenAIError{
		Message: "API not implemented",
		Param:   "",
		Code:    "api_not_implemented",
	}
	c.JSON(http.StatusNotImplemented, gin.H{
		"error": err,
	})
}

func RelayNotFound(c *gin.Context) {
	err := types.OpenAIError{
		Message: fmt.Sprintf("Invalid URL (%s %s)", c.Request.Method, c.Request.URL.Path),
		Type:    "invalid_request_error",
		Param:   "",
		Code:    "",
	}
	c.JSON(http.StatusNotFound, gin.H{
		"error": err,
	})
}

func RelayTaskFetch(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		if relayconstant.IsOfficialVideoTaskDetailPath(c.Request.URL.Path) {
			respondTaskError(c, &taskdto.TaskError{
				Code:       "gen_relay_info_failed",
				Message:    err.Error(),
				StatusCode: http.StatusInternalServerError,
				Error:      err,
			})
			return
		}
		c.JSON(http.StatusInternalServerError, &taskdto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}
	if taskErr := relay.RelayTaskFetch(c, relayInfo.RelayMode); taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

func RelayTask(c *gin.Context) {
	c.Set(taskSubmissionContextKey, true)
	if taskPluginRequestUsesNativeLifecycle(c) {
		relayTaskPluginNative(c)
		return
	}
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		taskErr := service.TaskErrorWrapperLocal(err, "gen_relay_info_failed", http.StatusInternalServerError)
		recordTaskSubmissionErrorLog(c, taskErr)
		if relayconstant.IsOfficialVideoTaskCollectionPath(c.Request.URL.Path) {
			respondTaskError(c, taskErr)
			return
		}
		c.JSON(http.StatusInternalServerError, &taskdto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}
	if taskID := c.GetString("task_submission_id"); taskID != "" {
		if relayInfo.TaskRelayInfo == nil {
			relayInfo.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
		}
		relayInfo.PublicTaskID = taskID
	}
	relaycommon.SetRelayInfo(c, relayInfo)

	isOfficialVideoTask := relayconstant.IsOfficialVideoTaskCollectionPath(c.Request.URL.Path)
	isVolcArkVideoTask := relayconstant.IsVolcArkVideoTaskCollectionPath(c.Request.URL.Path)
	var volcArkContext *model.VolcArkTaskContext
	if isOfficialVideoTask {
		// 统一接口与 Ark 接口共用任务快照，保证查询响应能够返回创建时的 draft 值。
		volcArkContext = buildVolcArkTaskContext(c)
	}
	if isVolcArkVideoTask {
		callbackURL, callbackErr := service.NormalizeVideoTaskCallbackURL(volcArkContext.CallbackURL)
		if callbackErr != nil {
			taskErr := service.TaskErrorWrapperLocal(callbackErr, "invalid_callback_url", http.StatusBadRequest)
			logSeedanceTaskRequestSnapshot(c, nil, relayInfo, taskErr)
			respondTaskError(c, taskErr)
			return
		}
		relayInfo.TaskRelayInfo.CallbackURL = callbackURL
	}
	if isOfficialVideoTask {
		if taskErr := resolveVolcArkDraftTaskReferences(c); taskErr != nil {
			logSeedanceTaskRequestSnapshot(c, nil, relayInfo, taskErr)
			respondTaskError(c, taskErr)
			return
		}
	}

	if taskErr := relay.ResolveOriginTask(c, relayInfo); taskErr != nil {
		respondTaskError(c, taskErr)
		return
	}
	if relayInfo.LockedChannel == nil {
		if taskErr := resolveVideoAssetsForTask(c, relayInfo); taskErr != nil {
			logSeedanceTaskRequestSnapshot(c, nil, relayInfo, taskErr)
			respondTaskError(c, taskErr)
			return
		}
	}

	var result *relay.TaskSubmitResult
	var taskErr *taskdto.TaskError
	defer func() {
		if taskErr != nil && relayInfo.Billing != nil {
			relayInfo.Billing.Refund(c)
		}
	}()

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: c.Request.URL.Path,
		Retry:       common.GetPointer(0),
	}
	var pendingChannel *model.Channel
	var pendingFailure *pendingChannelFailure

	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
		relayInfo.ResetAttemptState()
		if retrySafetyEnabled() && requestContextDone(c) {
			if pendingFailure != nil {
				pendingFailure.stop(RetryStopClientAborted)
				pendingFailure.record(c, relayInfo)
				pendingFailure = nil
			}
			taskErr = clientAbortedTaskError(c)
			break
		}
		channel := pendingChannel
		pendingChannel = nil

		if lockedCh, ok := relayInfo.LockedChannel.(*model.Channel); ok && lockedCh != nil {
			channel = lockedCh
			if retryParam.GetRetry() > 0 {
				if setupErr := middleware.SetupContextForSelectedChannel(c, channel, relayInfo.OriginModelName); setupErr != nil {
					taskErr = service.TaskErrorWrapperLocal(setupErr.Err, "setup_locked_channel_failed", http.StatusInternalServerError)
					break
				}
			}
		} else if channel == nil {
			var channelErr *types.NewAPIError
			channel, channelErr = getChannel(c, relayInfo, retryParam)
			if channelErr != nil {
				logger.LogError(c, channelErr.Error())
				taskErr = service.TaskErrorWrapperLocal(channelErr.Err, "get_channel_failed", channelErr.StatusCode)
				break
			}
		}

		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			if pendingFailure != nil {
				pendingFailure.stop(RetryStopLocalError)
				pendingFailure.record(c, relayInfo)
				pendingFailure = nil
			}
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusRequestEntityTooLarge)
			} else {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusBadRequest)
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)
		if !waitBeforeChannelAttempt(c, retryParam, channel.Id) {
			if pendingFailure != nil {
				pendingFailure.stop(RetryStopClientAborted)
				pendingFailure.record(c, relayInfo)
				pendingFailure = nil
			}
			taskErr = clientAbortedTaskError(c)
			break
		}
		if retryParam.GetRetry() > 0 && retrySafetyBudgetExceeded(relayInfo, 0) {
			if pendingFailure != nil {
				pendingFailure.stop(RetryStopSafetyBudgetExceeded)
				pendingFailure.record(c, relayInfo)
				pendingFailure = nil
			}
			break
		}
		addUsedChannel(c, channel.Id)
		retryParam.RecordAttempt(channel.Id)
		attempt := captureAttemptSnapshot(c, channel, retryParam)
		channelFailure := *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey,
			common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan())

		if isOfficialVideoTask {
			suppressTaskProviderResponse(c, func() {
				result, taskErr = relay.RelayTaskSubmit(c, relayInfo)
			})
		} else {
			result, taskErr = relay.RelayTaskSubmit(c, relayInfo)
		}
		if pendingFailure != nil {
			pendingFailure.record(c, relayInfo)
			pendingFailure = nil
		}
		taskErr = normalizeTaskSubmitOutcome(c, result, taskErr)
		if taskErr == nil {
			break
		}
		if !taskErr.LocalError && !taskErr.NoRetry {
			if retry, repairErr := retryVideoAssetMapping(c, relayInfo, taskErr); repairErr != nil {
				taskErr = repairErr
				break
			} else if retry {
				retryParam.ResetRetryNextTry()
				continue
			}
		}
		decision := decideTaskRetry(c, relayInfo, taskErr, common.RetryTimes-retryParam.GetRetry())
		if relayInfo.TaskRelayInfo != nil && relayInfo.TaskRelayInfo.VideoAssetRepairRetried && decision.WillRetry {
			decision.WillRetry = false
			decision.StopReason = RetryStopVideoAssetRepaired
		}
		channelAPIError := types.NewOpenAIError(taskErr.Error, types.ErrorCodeBadResponseStatusCode, taskErr.StatusCode)
		recordFailure := !taskErr.LocalError && shouldRecordChannelFailure(decision)
		if recordFailure && markChannelPendingAutoDisable(retryParam, channelFailure, channelAPIError) {
			scheduleChannelAutoDisable(channelFailure, channelAPIError)
		}
		if decision.WillRetry && relayInfo.LockedChannel == nil {
			nextChannel, channelErr := getChannel(c, relayInfo, retryParam)
			if channelErr != nil || nextChannel == nil {
				if channelErr != nil {
					logger.LogError(c, channelErr.Error())
				}
				decision.WillRetry = false
				decision.StopReason = RetryStopNoEligibleChannel
			} else if retryWouldExceedSafetyBudget(relayInfo, retryParam, nextChannel.Id) {
				decision.WillRetry = false
				decision.StopReason = RetryStopSafetyBudgetExceeded
			} else {
				pendingChannel = nextChannel
			}
		}
		attempt.Finish(decision, relayInfo)
		attempt.ClientStatusCode = taskErr.StatusCode

		if recordFailure {
			if decision.WillRetry {
				pendingFailure = &pendingChannelFailure{
					channelError: channelFailure,
					err:          channelAPIError,
					attempt:      attempt,
					decision:     decision,
					writeLog:     !isOfficialVideoTask || taskErr.Code != "fail_to_fetch_task",
					taskError:    taskErr,
				}
			} else {
				taskErr.UsageErrorLogged = processChannelError(c, channelFailure, channelAPIError, relayInfo, attempt, decision, !isOfficialVideoTask || taskErr.Code != "fail_to_fetch_task")
			}
		}

		if !decision.WillRetry {
			break
		}
	}
	if pendingFailure != nil {
		pendingFailure.stop(RetryStopRetryExhausted)
		pendingFailure.record(c, relayInfo)
	}

	useChannel := c.GetStringSlice("use_channel")
	videoAssetRepairRetried := relayInfo.TaskRelayInfo != nil && relayInfo.TaskRelayInfo.VideoAssetRepairRetried
	if retryLogStr := relayRetryLogMessage(useChannel, videoAssetRepairRetried); retryLogStr != "" {
		logger.LogInfo(c, retryLogStr)
	}

	// ── 成功：先持久化任务，再结算并记录消费 ──
	if taskErr == nil {
		task := model.InitTask(result.Platform, relayInfo)
		if isOfficialVideoTask {
			// 上游已成功受理任务，平台没有本地排队阶段；对外立即进入处理中。
			task.Status = model.TaskStatusInProgress
			task.Progress = taskcommon.ProgressInProgress
		}
		task.PrivateData.UpstreamTaskID = result.UpstreamTaskID
		relayInfo.UpstreamTaskID = result.UpstreamTaskID
		task.PrivateData.BillingSource = relayInfo.BillingSource
		task.PrivateData.SubscriptionId = relayInfo.SubscriptionId
		task.PrivateData.TokenId = relayInfo.TokenId
		task.PrivateData.NodeName = common.NodeName
		task.PrivateData.VolcArkContext = volcArkContext
		if isVolcArkVideoTask && relayInfo.TaskRelayInfo != nil && relayInfo.TaskRelayInfo.CallbackURL != "" {
			task.CallbackURL = relayInfo.TaskRelayInfo.CallbackURL
			task.CallbackPendingStatus = "running"
		}
		billingContext := &model.TaskBillingContext{
			ModelPrice:            relayInfo.PriceData.ModelPrice,
			GroupRatio:            relayInfo.PriceData.GroupRatioInfo.GroupRatio,
			ModelRatio:            relayInfo.PriceData.ModelRatio,
			OtherRatios:           relayInfo.PriceData.OtherRatios(),
			OriginModelName:       relayInfo.OriginModelName,
			PerCallBilling:        relayInfo.TieredBillingSnapshot == nil && (common.StringsContains(constant.TaskPricePatches, relayInfo.OriginModelName) || relayInfo.PriceData.UsePrice),
			TieredBillingSnapshot: relayInfo.TieredBillingSnapshot,
		}
		preConsumedQuota := result.Quota
		if relayInfo.Billing != nil {
			preConsumedQuota = relayInfo.Billing.GetPreConsumedQuota()
		}
		billingContext.PreConsumedQuota = &preConsumedQuota
		if relayInfo.TaskRelayInfo != nil {
			billingContext.BillingUsageType = relayInfo.TaskRelayInfo.BillingUsageType
			billingContext.Resolution = relayInfo.TaskRelayInfo.BillingResolution
			billingContext.Duration = relayInfo.TaskRelayInfo.BillingDuration
			billingContext.InputHasVideo = relayInfo.TaskRelayInfo.BillingInputHasVideo
		}
		task.PrivateData.BillingContext = billingContext
		task.Quota = result.Quota
		task.Data = result.TaskData
		task.Action = relayInfo.Action
		if insertErr := task.Insert(); insertErr != nil {
			common.SysError("insert task error: " + insertErr.Error())
			if isOfficialVideoTask || relayInfo.ChannelType == constant.ChannelTypeTripo {
				taskErr = service.TaskErrorWrapperLocal(
					fmt.Errorf("task state could not be saved"),
					"task_persist_failed",
					http.StatusInternalServerError,
				)
			}
		} else {
			if err := model.UpsertSeedanceTaskLog(task); err != nil {
				common.SysError("insert seedance task log error: " + err.Error())
			}
			logSeedanceTaskRequestSnapshot(c, task, relayInfo, nil)
			logger.LogInfo(c, fmt.Sprintf(
				"task_submit_success channel_id=%d platform=%q public_task_id=%q upstream_task_id=%q",
				task.ChannelId, task.Platform, task.TaskID, task.PrivateData.UpstreamTaskID,
			))
		}
		if taskErr == nil {
			if settleErr := service.SettleBilling(c, relayInfo, result.Quota); settleErr != nil {
				common.SysError("settle task billing error: " + settleErr.Error())
			}
			service.LogTaskConsumption(c, relayInfo)
			service.DispatchTaskCallback(c.Request.Context(), task)
			if isOfficialVideoTask {
				if isVolcArkVideoTask {
					c.JSON(http.StatusOK, taskdto.VolcArkVideoTaskCreatedResponse{ID: task.TaskID})
				} else {
					c.JSON(http.StatusOK, officialVideoTaskCreatedResponse(task))
				}
			} else if response, ok := result.ClientResponse.([]byte); ok && len(response) > 0 {
				// 旧 Go 适配器历史上在 DoResponse 中直接写客户端响应；
				// 兼容桥将其捕获后，在任务落库和结算完成后恢复输出。
				c.Data(http.StatusOK, "application/json; charset=utf-8", response)
			}
		}
	}

	if taskErr != nil {
		logSeedanceTaskRequestSnapshot(c, nil, relayInfo, taskErr)
		taskErr = publicVideoTaskAssetError(taskErr, relayInfo)
		// 客户端断开只影响响应发送，提交失败仍需进入使用日志。
		recordTaskSubmissionErrorLog(c, taskErr)
		if !(retrySafetyEnabled() && requestContextDone(c)) {
			respondTaskError(c, taskErr)
		}
	}
}

func retryVideoAssetMapping(c *gin.Context, info *relaycommon.RelayInfo, taskErr *taskdto.TaskError) (bool, *taskdto.TaskError) {
	if taskErr == nil || info == nil || info.TaskRelayInfo == nil {
		return false, nil
	}
	taskInfo := info.TaskRelayInfo
	if taskInfo.VideoAssetRepairTried || len(taskInfo.VideoAssetRepairOriginalBody) == 0 ||
		len(taskInfo.VideoAssetRepairBindings) == 0 || taskInfo.VideoAssetRepairTargetChannel <= 0 ||
		taskInfo.VideoAssetRepairTargetChannel != info.ChannelId {
		return false, nil
	}
	adaptor := relay.GetTaskAdaptor(relay.GetTaskPlatform(c))
	classifier, ok := adaptor.(relaychannel.VideoAssetErrorClassifier)
	if !ok {
		return false, nil
	}
	adaptor.Init(info)
	missingBindings := classifier.ConfirmedMissingVideoAssetBindings(taskErr, taskInfo.VideoAssetRepairBindings)
	if len(missingBindings) == 0 {
		lookupClassifier, supported := adaptor.(relaychannel.VideoAssetErrorLookupClassifier)
		if supported && lookupClassifier.RequiresVideoAssetLookup(taskErr) {
			// 模糊拒绝只触发一次只读核查；无确认结果时禁止普通重试再次提交同一素材。
			taskInfo.VideoAssetRepairTried = true
			var lookupErr *service.UnifiedVideoMaterialError
			missingBindings, lookupErr = service.ConfirmMissingUnifiedVideoAssetBindingsForTask(
				c.Request.Context(), taskInfo.VideoAssetRepairTargetChannel, taskInfo.VideoAssetRepairTargetProvider,
				taskInfo.VideoAssetRepairBindings, c.GetString(common.RequestIdKey),
			)
			if lookupErr != nil {
				return false, service.TaskErrorWrapperLocal(lookupErr, lookupErr.Code, lookupErr.StatusCode)
			}
		}
	}
	if len(missingBindings) == 0 {
		return false, nil
	}

	// 在任何上游修复写操作前锁定请求级重试次数，避免失败路径再次创建素材。
	taskInfo.VideoAssetRepairTried = true
	// 上游明确拒绝后的修复也共用一次预算，不能让主绑定和目标缓存分别等待 30 秒。
	preparationCtx, cancelPreparation := context.WithTimeout(c.Request.Context(), service.UnifiedVideoAssetPreparationTimeout)
	defer cancelPreparation()
	primaryMissing := make(map[string]string)
	cachedMissing := make(map[string]string)
	for publicAssetID, upstreamAssetID := range missingBindings {
		if taskInfo.VideoAssetRepairCachedBindings[publicAssetID] {
			cachedMissing[publicAssetID] = upstreamAssetID
		} else {
			primaryMissing[publicAssetID] = upstreamAssetID
		}
	}
	repaired := false
	if len(primaryMissing) > 0 {
		primaryRepaired, repairErr := service.RepairUnifiedVideoAssets(
			preparationCtx, c.GetInt("token_id"), taskInfo.VideoAssetRepairTargetChannel,
			taskInfo.VideoAssetRepairTargetProvider, primaryMissing, primaryMissing,
			c.GetString(common.RequestIdKey),
		)
		if repairErr != nil {
			taskErr := service.TaskErrorWrapperLocal(repairErr, repairErr.Code, repairErr.StatusCode)
			taskErr.UsageErrorLogged = recordUnifiedVideoAssetReuploadFailureLog(c, info, nil, repairErr, false)
			return false, taskErr
		}
		repaired = repaired || primaryRepaired
	}
	if len(cachedMissing) > 0 {
		cachedRepaired, repairErr := service.RepairUnifiedVideoAssetBindingsForTask(
			preparationCtx, c.GetInt("id"), c.GetInt("token_id"),
			taskInfo.VideoAssetRepairTargetChannel, cachedMissing, c.GetString(common.RequestIdKey),
		)
		if repairErr != nil {
			taskErr := taskVideoAssetError(c, repairErr)
			taskErr.UsageErrorLogged = recordUnifiedVideoAssetReuploadFailureLog(c, info, nil, repairErr, true)
			return false, taskErr
		}
		repaired = repaired || cachedRepaired
	}
	if !repaired {
		return false, nil
	}
	if err := replaceVideoAssetRequestBody(c, taskInfo.VideoAssetRepairOriginalBody); err != nil {
		return false, service.TaskErrorWrapperLocal(err, "asset_repair_request_restore_failed", http.StatusInternalServerError)
	}
	// 恢复公开请求体后的最终核验仍使用剩余预算，提交视频时恢复原请求上下文。
	requestContext := c.Request.Context()
	c.Request = c.Request.WithContext(preparationCtx)
	resolveErr := resolveVideoAssetsForTask(c, info)
	c.Request = c.Request.WithContext(requestContext)
	if resolveErr != nil {
		return false, resolveErr
	}
	taskInfo.VideoAssetRepairRetried = true
	return true, nil
}

// officialVideoTaskCreatedResponse 返回已经持久化的公开任务 ID。
// 默认使用平台 ID；Ark 兼容入口也统一使用平台生成的 TaskID。
func officialVideoTaskCreatedResponse(task *model.Task) *dto.OpenAIVideo {
	response := dto.NewOpenAIVideo()
	response.Status = dto.VideoStatusInProgress
	if task == nil {
		return response
	}
	response.ID = task.TaskID
	response.TaskID = task.TaskID
	response.Model = task.Properties.OriginModelName
	response.CreatedAt = task.CreatedAt
	if response.CreatedAt == 0 {
		response.CreatedAt = task.SubmitTime
	}
	return response
}

type suppressedTaskResponseWriter struct {
	gin.ResponseWriter
	header http.Header
	status int
	size   int
}

func suppressTaskProviderResponse(c *gin.Context, submit func()) {
	originalWriter := c.Writer
	c.Writer = &suppressedTaskResponseWriter{
		ResponseWriter: originalWriter,
		header:         make(http.Header),
		status:         http.StatusOK,
		size:           -1,
	}
	defer func() {
		c.Writer = originalWriter
	}()
	submit()
}

func (w *suppressedTaskResponseWriter) Header() http.Header {
	return w.header
}

func (w *suppressedTaskResponseWriter) WriteHeader(code int) {
	if code > 0 && !w.Written() {
		w.status = code
	}
}

func (w *suppressedTaskResponseWriter) WriteHeaderNow() {
	if !w.Written() {
		w.size = 0
	}
}

func (w *suppressedTaskResponseWriter) Write(data []byte) (int, error) {
	w.WriteHeaderNow()
	w.size += len(data)
	return len(data), nil
}

func (w *suppressedTaskResponseWriter) WriteString(data string) (int, error) {
	return w.Write([]byte(data))
}

func (w *suppressedTaskResponseWriter) Status() int {
	return w.status
}

func (w *suppressedTaskResponseWriter) Size() int {
	return w.size
}

func (w *suppressedTaskResponseWriter) Written() bool {
	return w.size >= 0
}

func (w *suppressedTaskResponseWriter) Flush() {
	w.WriteHeaderNow()
}

func normalizeTaskSubmitOutcome(c *gin.Context, result *relay.TaskSubmitResult, taskErr *taskdto.TaskError) *taskdto.TaskError {
	if result != nil && taskErr == nil {
		return nil
	}
	if retrySafetyEnabled() && requestContextDone(c) {
		return clientAbortedTaskError(c)
	}
	if classifier, ok := relay.GetTaskAdaptor(relay.GetTaskPlatform(c)).(relaychannel.TaskSubmitOutcomeClassifier); ok &&
		classifier.TaskSubmitOutcomeUnknown(taskErr) {
		taskErr.NoRetry = true
	}
	return taskErr
}

const taskSubmissionContextKey = "task_submission"

// taskSubmissionErrorLogContent 统一普通提交与素材重传的错误摘要，保持状态码和公开响应格式一致。
func taskSubmissionErrorLogContent(c *gin.Context, taskErr *taskdto.TaskError) (content, publicCode string, err error) {
	publicError := *taskErr
	publicError.RequestID = c.GetString(common.RequestIdKey)
	publicError.Data = nil
	// WARNING：使用日志对普通用户可见，内部故障不得携带数据库或供应商诊断信息。
	if taskErr.StatusCode >= http.StatusInternalServerError {
		publicError.Code = "video_task_submit_failed"
		publicError.Message = "The video task could not be submitted. Please try again later."
	} else if materialErr, ok := taskErr.Error.(*service.UnifiedVideoMaterialError); !ok || !materialErr.AssetRejected {
		// 明确审核拒绝已由素材适配器过滤凭证，使用日志保留与客户端相同的公开原因。
		publicError.Message = common.MaskSensitiveInfo(publicError.Message)
	}
	if taskErr.StatusCode == http.StatusTooManyRequests && relayconstant.IsOfficialVideoTaskCollectionPath(c.Request.URL.Path) {
		switch taskErr.Code {
		case "asset_repair_in_progress", "asset_not_ready", "asset_repair_state_changed", "public_asset_verification_in_progress":
			// 与公开响应保持一致，素材等待不能被记录为渠道容量不足。
		default:
			publicError.Message = "No upstream capacity is currently available for this group. Please try again later."
		}
	}
	var response any = &publicError
	publicCode = publicError.Code
	if relayconstant.IsVolcArkVideoTaskCollectionPath(c.Request.URL.Path) {
		_, arkResponse := volcArkTaskErrorResponse(&publicError)
		publicCode = arkResponse.Error.Code
		response = arkResponse
	}
	encoded, err := common.Marshal(response)
	if err != nil {
		return "", "", err
	}
	return fmt.Sprintf("status_code=%d, %s", taskErr.StatusCode, encoded), publicCode, nil
}

// recordTaskSubmissionErrorLog 补记提交阶段尚未记录的失败，覆盖素材前置处理和本地内部错误。
func recordTaskSubmissionErrorLog(c *gin.Context, taskErr *taskdto.TaskError) {
	if !constant.ErrorLogEnabled || model.LOG_DB == nil || taskErr == nil || taskErr.UsageErrorLogged || taskErr.IsGatewayError() {
		return
	}
	content, publicCode, err := taskSubmissionErrorLogContent(c, taskErr)
	if err != nil {
		logger.LogError(c, "encode task submission error log: "+err.Error())
		return
	}
	other := model.NewLogOther()
	other.SetPublic("request_path", c.Request.URL.Path)
	other.SetPublic("error_type", "video_task")
	other.SetPublic("error_code", publicCode)
	other.SetPublic("status_code", taskErr.StatusCode)
	other.MergeAdmin(map[string]any{
		"internal_code": taskErr.Code,
		"local_error":   taskErr.LocalError,
		"channel_id":    c.GetInt("channel_id"),
		"channel_name":  c.GetString("channel_name"),
		"channel_type":  c.GetInt("channel_type"),
		"use_channel":   c.GetStringSlice("use_channel"),
	})
	startedAt := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
	useTimeSeconds := 0
	if !startedAt.IsZero() {
		useTimeSeconds = max(0, int(time.Since(startedAt).Seconds()))
	}
	modelName := c.GetString("original_model")
	if info := relaycommon.GetRelayInfo(c); modelName == "" && info != nil {
		modelName = info.OriginModelName
	}
	model.RecordErrorLog(c, c.GetInt("id"), c.GetInt("channel_id"), modelName,
		c.GetString("token_name"), content, c.GetInt("token_id"),
		useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), c.GetString("group"), other)
	taskErr.UsageErrorLogged = true
}

// respondTaskError 写入公开任务错误响应，并补记提交请求的使用错误日志。
func respondTaskError(c *gin.Context, taskErr *taskdto.TaskError) {
	if taskErr.IsGatewayError() && relayconstant.IsOfficialVideoTaskCollectionPath(c.Request.URL.Path) {
		logger.LogError(c, fmt.Sprintf("task_gateway_error status_code=%d error_code=%q reason=%s", taskErr.StatusCode, taskErr.Code,
			logger.FormatPayloadForLog(common.LocalLogPreview(taskErr.Message))))
		middleware.RespondTaskGatewayError(c, taskErr)
		return
	}
	if c.GetBool(taskSubmissionContextKey) {
		recordTaskSubmissionErrorLog(c, taskErr)
	}
	path := c.Request.URL.Path
	requestID := c.GetString(common.RequestIdKey)
	taskErr.RequestID = requestID
	if protocoltripo.IsGenerationPath(path) {
		// 仅记录稳定错误标识；原始上游错误可能带有凭证或账户信息。
		logger.LogError(c, fmt.Sprintf("tripo_task_error user_id=%d token_id=%d channel_id=%d status_code=%d internal_code=%q local_error=%t", c.GetInt("id"), c.GetInt("token_id"), c.GetInt("channel_id"), taskErr.StatusCode, taskErr.Code, taskErr.LocalError))
		message := "Tripo generation request failed"
		if taskErr.LocalError {
			message = taskErr.Message
		} else if taskErr.Code == "model_price_error" {
			message = "Tripo model generation pricing must be configured in USD"
		}
		c.JSON(taskErr.StatusCode, gin.H{"code": taskErr.StatusCode, "message": message, "request_id": requestID})
		return
	}
	upstreamHTTPError := !taskErr.LocalError && taskErr.Code == "fail_to_fetch_task"
	if path == "/v2/video_generation" && upstreamHTTPError {
		body := taskErr.Message
		if taskErr.Error != nil {
			// Message 可能经过通用脱敏；官方契约从原始错误中读取，避免改写上游请求 ID。
			body = taskErr.Error.Error()
		}
		if response, valid := taskdto.ParseMiniMaxTaskError(taskErr.StatusCode, []byte(body)); valid {
			if response.RequestID != "" {
				c.Set(common.UpstreamRequestIdKey, response.RequestID)
			}
			c.Data(taskErr.StatusCode, "application/json; charset=utf-8", []byte(body))
			return
		}
	}
	upstreamResponseLogged := upstreamHTTPError && relayconstant.IsOfficialVideoTaskCollectionPath(path)
	sanitizeOfficialError := !upstreamHTTPError && taskErr.StatusCode >= http.StatusInternalServerError
	sanitizedCode := ""
	sanitizedMessage := ""
	if sanitizeOfficialError && relayconstant.IsOfficialVideoTaskCollectionPath(path) {
		sanitizedCode = "video_task_submit_failed"
		sanitizedMessage = "The video task could not be submitted. Please try again later."
	} else if sanitizeOfficialError && relayconstant.IsOfficialVideoTaskDetailPath(path) {
		sanitizedCode = "video_task_query_failed"
		sanitizedMessage = "The video task could not be queried. Please try again later."
	}
	if (!taskErr.LocalError || sanitizeOfficialError) && !upstreamResponseLogged {
		logger.LogError(c, fmt.Sprintf(
			"video_task_error user_id=%d token_id=%d channel_id=%d channel_name=%q method=%q path=%q status_code=%d internal_code=%q local_error=%t reason=%s",
			c.GetInt("id"),
			c.GetInt("token_id"),
			c.GetInt("channel_id"),
			c.GetString("channel_name"),
			c.Request.Method,
			path,
			taskErr.StatusCode,
			taskErr.Code,
			taskErr.LocalError,
			logger.FormatPayloadForLog(common.LocalLogPreview(taskErr.Message)),
		))
	}
	if taskErr.StatusCode == http.StatusTooManyRequests && relayconstant.IsOfficialVideoTaskCollectionPath(path) {
		switch taskErr.Code {
		case "asset_repair_in_progress", "asset_not_ready", "asset_repair_state_changed", "public_asset_verification_in_progress":
			// 素材未就绪与上游容量不足是不同原因，保留原错误文案供客户端及使用日志定位。
			c.Header("Retry-After", "3")
		default:
			taskErr.Message = "No upstream capacity is currently available for this group. Please try again later."
		}
	}
	if relayconstant.IsVolcArkVideoTaskCollectionPath(path) || relayconstant.IsVolcArkVideoTaskDetailPath(path) {
		statusCode, response := volcArkTaskErrorResponse(taskErr)
		c.JSON(statusCode, response)
		return
	}

	// 上游 HTTP 错误只提取稳定字段，状态码保持不变，避免渠道切换改变公开错误结构。
	if upstreamHTTPError {
		c.JSON(taskErr.StatusCode, normalizeUpstreamTaskError(taskErr, requestID))
		return
	}

	if sanitizedCode != "" {
		c.JSON(taskErr.StatusCode, &taskdto.TaskError{
			Code:       sanitizedCode,
			Message:    sanitizedMessage,
			Data:       nil,
			RequestID:  requestID,
			StatusCode: taskErr.StatusCode,
		})
		return
	}
	c.JSON(taskErr.StatusCode, taskErr)
}

// normalizeUpstreamTaskError 将不同供应商的错误字段映射到平台固定的 Task 错误协议。
func normalizeUpstreamTaskError(taskErr *taskdto.TaskError, requestID string) *taskdto.TaskError {
	response := &taskdto.TaskError{
		Code:       taskErr.Code,
		Message:    taskErr.Message,
		Data:       nil,
		RequestID:  requestID,
		StatusCode: taskErr.StatusCode,
	}
	upstreamError := gjson.Parse(strings.TrimSpace(taskErr.Message))
	if !upstreamError.IsObject() {
		return response
	}
	mapped := false
	messageMapped := false
	for _, field := range []string{"error.code", "code", "error.type", "error_code", "errorCode", "status_code", "statusCode"} {
		if code := strings.TrimSpace(upstreamError.Get(field).String()); code != "" {
			response.Code = code
			mapped = true
			break
		}
	}
	for _, field := range []string{"error.message", "message", "msg", "error_msg", "errorMessage", "detail", "status_msg", "statusMessage"} {
		if message := strings.TrimSpace(upstreamError.Get(field).String()); message != "" {
			response.Message = message
			mapped = true
			messageMapped = true
			break
		}
	}
	if !messageMapped {
		errorValue := upstreamError.Get("error")
		if errorValue.Type == gjson.String && strings.TrimSpace(errorValue.String()) != "" {
			response.Message = strings.TrimSpace(errorValue.String())
			mapped = true
			messageMapped = true
		}
	}
	if !mapped {
		response.Message = taskdto.NewVolcArkTaskFallbackError(taskErr.StatusCode).Message
		return response
	}
	if !messageMapped {
		response.Message = response.Code
	}
	data := upstreamError.Get("data")
	if !data.Exists() {
		data = upstreamError.Get("error.data")
	}
	if data.Exists() {
		response.Data = json.RawMessage(data.Raw)
	}
	return response
}

var videoTaskIdentifierPattern = regexp.MustCompile(`[a-zA-Z0-9_-]+`)

// publicVideoTaskAssetError 仅在修复与重试结束后转换已知私有绑定，不影响适配器的精确错误分类。
func publicVideoTaskAssetError(taskErr *taskdto.TaskError, info *relaycommon.RelayInfo) *taskdto.TaskError {
	if taskErr == nil || info == nil || info.TaskRelayInfo == nil || len(info.TaskRelayInfo.VideoAssetRepairBindings) == 0 {
		return taskErr
	}
	publicIDs := make(map[string]string, len(info.TaskRelayInfo.VideoAssetRepairBindings))
	for publicID, upstreamID := range info.TaskRelayInfo.VideoAssetRepairBindings {
		if id := model.NormalizeVideoAssetID(upstreamID); id != "" {
			publicIDs[id] = model.NormalizeVideoAssetID(publicID)
		}
	}
	publicError := *taskErr
	// 按完整标识匹配，不能把另一个素材 ID 的前缀或子串错误映射为本次素材。
	publicError.Message = videoTaskIdentifierPattern.ReplaceAllStringFunc(taskErr.Message, func(id string) string {
		if publicID := publicIDs[id]; publicID != "" {
			return publicID
		}
		return id
	})
	return &publicError
}

func decideTaskRetry(c *gin.Context, info *relaycommon.RelayInfo, taskErr *taskdto.TaskError, retryTimes int) RetryDecision {
	// 插件已受理或已经返回流内容时，不得再次提交并产生重复任务。
	if taskErr != nil && taskErr.NoRetry {
		return RetryDecision{StopReason: RetryStopTaskAccepted, UpstreamStatusCode: taskErr.StatusCode}
	}
	if taskErr != nil && info != nil && info.TaskRelayInfo != nil &&
		info.TaskRelayInfo.VideoAssetRepairTried && !info.TaskRelayInfo.VideoAssetRepairRetried {
		return RetryDecision{StopReason: RetryStopVideoAssetUnconfirmed, UpstreamStatusCode: taskErr.StatusCode}
	}
	safetyEnabled, payloadStarted, elapsed, maxElapsed := retryPolicySafetyInput(c, info)
	statusCode := 0
	if info != nil {
		statusCode = info.GetUpstreamStatusCode()
	}
	if statusCode == 0 && taskErr != nil && !taskErr.LocalError {
		statusCode = taskErr.StatusCode
	}
	return decideRetryPolicy(retryPolicyInput{
		HasError:           taskErr != nil,
		IsTask:             true,
		SafetyEnabled:      safetyEnabled,
		ClientAborted:      requestContextDone(c),
		PayloadStarted:     payloadStarted,
		Elapsed:            elapsed,
		MaxElapsed:         maxElapsed,
		AffinityLocked:     c != nil && service.ShouldSkipRetryAfterChannelAffinityFailure(c),
		SpecificChannel:    hasSpecificChannel(c) || channelConstraintsSuppressRetry(c),
		LocalError:         taskErr != nil && taskErr.LocalError,
		HasHTTPResponse:    statusCode >= 100 && statusCode <= 599,
		UpstreamStatusCode: statusCode,
		RemainingRetries:   retryTimes,
	})
}
