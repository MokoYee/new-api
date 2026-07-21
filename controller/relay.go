package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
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
	)

	if relayFormat == types.RelayFormatOpenAIRealtime {
		var err error
		ws, err = upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			helper.WssError(c, ws, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry()).ToOpenAIError())
			return
		}
		defer ws.Close()
	}

	defer func() {
		if newAPIError != nil {
			logger.LogError(c, fmt.Sprintf("relay error: %s", common.LocalLogPreview(newAPIError.Error())))
			newAPIError.SetMessage(common.MessageWithRequestId(newAPIError.Error(), requestId))
			switch relayFormat {
			case types.RelayFormatOpenAIRealtime:
				helper.WssError(c, ws, newAPIError.ToOpenAIError())
			case types.RelayFormatClaude:
				c.JSON(newAPIError.StatusCode, gin.H{
					"type":  "error",
					"error": newAPIError.ToClaudeError(),
				})
			default:
				c.JSON(newAPIError.StatusCode, gin.H{
					"error": newAPIError.ToOpenAIError(),
				})
			}
		}
	}()

	request, err := helper.GetAndValidateRequest(c, relayFormat)
	if err != nil {
		// Map "request body too large" to 413 so clients can handle it correctly
		if common.IsRequestBodyTooLargeError(err) || errors.Is(err, common.ErrRequestBodyTooLarge) {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
		} else {
			newAPIError = types.NewError(err, types.ErrorCodeInvalidRequest)
		}
		return
	}

	relayInfo, err := relaycommon.GenRelayInfo(c, relayFormat, request, ws)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeGenRelayInfoFailed)
		return
	}

	needSensitiveCheck := setting.ShouldCheckPromptSensitive()
	needCountToken := constant.CountToken
	// Avoid building huge CombineText (strings.Join) when token counting and sensitive check are both disabled.
	var meta *types.TokenCountMeta
	if needSensitiveCheck || needCountToken {
		meta = request.GetTokenCountMeta()
	} else {
		meta = fastTokenCountMetaForPricing(request)
	}

	if needSensitiveCheck && meta != nil {
		contains, words := service.CheckSensitiveText(meta.CombineText)
		if contains {
			logger.LogWarn(c, fmt.Sprintf("user sensitive words detected: %s", strings.Join(words, ", ")))
			newAPIError = types.NewError(err, types.ErrorCodeSensitiveWordsDetected)
			return
		}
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
		// Only return quota if downstream failed and quota was actually pre-consumed
		if newAPIError != nil {
			newAPIError = service.NormalizeViolationFeeError(newAPIError)
			if relayInfo.Billing != nil {
				relayInfo.Billing.Refund(c)
			}
			service.ChargeViolationFeeIfNeeded(c, relayInfo, newAPIError)
		}
	}()

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: c.Request.URL.Path,
		Retry:       common.GetPointer(0),
	}
	relayInfo.RetryIndex = 0
	relayInfo.LastError = nil

	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
		relayInfo.RetryIndex = retryParam.GetRetry()
		channel, channelErr := getChannel(c, relayInfo, retryParam)
		if channelErr != nil {
			logger.LogError(c, channelErr.Error())
			newAPIError = channelErr
			break
		}

		addUsedChannel(c, channel.Id)
		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			// Ensure consistent 413 for oversized bodies even when error occurs later (e.g., retry path)
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
			} else {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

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

		if newAPIError == nil {
			relayInfo.LastError = nil
			return
		}

		newAPIError = service.NormalizeViolationFeeError(newAPIError)
		relayInfo.LastError = newAPIError

		processChannelError(c, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()), newAPIError, true)

		if !shouldRetry(c, newAPIError, common.RetryTimes-retryParam.GetRetry()) {
			break
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}
	if newAPIError != nil {
		gopool.Go(func() {
			perfmetrics.RecordRelaySample(relayInfo, false, 0)
		})
	}
}

var upgrader = websocket.Upgrader{
	Subprotocols: []string{"realtime"}, // WS 握手支持的协议，如果有使用 Sec-WebSocket-Protocol，则必须在此声明对应的 Protocol TODO add other protocol
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域
	},
}

func addUsedChannel(c *gin.Context, channelId int) {
	useChannel := c.GetStringSlice("use_channel")
	useChannel = append(useChannel, fmt.Sprintf("%d", channelId))
	c.Set("use_channel", useChannel)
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
			Id:      c.GetInt("channel_id"),
			Type:    c.GetInt("channel_type"),
			Name:    c.GetString("channel_name"),
			AutoBan: &autoBanInt,
		}, nil
	}
	channel, selectGroup, err := service.CacheGetRandomSatisfiedChannel(retryParam)

	info.PriceData.GroupRatioInfo = helper.HandleGroupRatio(c, info)

	if err != nil {
		return nil, types.NewError(fmt.Errorf("获取分组 %s 下模型 %s 的可用渠道失败（retry）: %s", selectGroup, info.OriginModelName, err.Error()), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if channel == nil {
		return nil, types.NewError(fmt.Errorf("分组 %s 下模型 %s 的可用渠道不存在（retry）", selectGroup, info.OriginModelName), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}

	newAPIError := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName)
	if newAPIError != nil {
		return nil, newAPIError
	}
	return channel, nil
}

func shouldRetry(c *gin.Context, openaiErr *types.NewAPIError, retryTimes int) bool {
	if openaiErr == nil {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if types.IsChannelError(openaiErr) {
		return true
	}
	if types.IsSkipRetryError(openaiErr) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	code := openaiErr.StatusCode
	if code >= 200 && code < 300 {
		return false
	}
	if code < 100 || code > 599 {
		return true
	}
	if operation_setting.IsAlwaysSkipRetryCode(openaiErr.GetErrorCode()) {
		return false
	}
	return operation_setting.ShouldRetryByStatusCode(code)
}

func processChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError, writeConsoleLog bool) {
	if writeConsoleLog {
		logger.LogError(c, fmt.Sprintf("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(err.Error())))
	}
	// 不要使用context获取渠道信息，异步处理时可能会出现渠道信息不一致的情况
	// do not use context to get channel info, there may be inconsistent channel info when processing asynchronously
	if service.ShouldDisableChannel(err) && channelError.AutoBan {
		gopool.Go(func() {
			service.DisableChannel(channelError, err.ErrorWithStatusCode())
		})
	}

	if constant.ErrorLogEnabled && types.IsRecordErrorLog(err) {
		// 保存错误日志到mysql中
		userId := c.GetInt("id")
		tokenName := c.GetString("token_name")
		modelName := c.GetString("original_model")
		tokenId := c.GetInt("token_id")
		userGroup := c.GetString("group")
		channelId := c.GetInt("channel_id")
		other := make(map[string]interface{})
		if c.Request != nil && c.Request.URL != nil {
			other["request_path"] = c.Request.URL.Path
		}
		other["error_type"] = err.GetErrorType()
		other["error_code"] = err.GetErrorCode()
		other["status_code"] = err.StatusCode
		other["channel_id"] = channelId
		other["channel_name"] = c.GetString("channel_name")
		other["channel_type"] = c.GetInt("channel_type")
		adminInfo := make(map[string]interface{})
		adminInfo["use_channel"] = c.GetStringSlice("use_channel")
		isMultiKey := common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey)
		if isMultiKey {
			adminInfo["is_multi_key"] = true
			adminInfo["multi_key_index"] = common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex)
		}
		service.AppendChannelAffinityAdminInfo(c, adminInfo)
		// 仅当上游原始状态码为 4xx + 开关开启时，记录请求体/请求头/上游响应体到 admin_info
		// （仅管理员可见）。用 GetUpstreamStatusCode 而非 err.StatusCode：后者可能已被
		// ResetStatusCode 按 status_code_mapping 重映射，导致与"上游 4xx"语义错配。
		if constant.ErrorLogDetailEnabled && err != nil &&
			err.GetUpstreamStatusCode() >= 400 && err.GetUpstreamStatusCode() < 500 {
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
		other["admin_info"] = adminInfo
		startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
		if startTime.IsZero() {
			startTime = time.Now()
		}
		useTimeSeconds := int(time.Since(startTime).Seconds())
		model.RecordErrorLog(c, userId, channelId, modelName, tokenName, err.MaskSensitiveErrorWithStatusCode(), tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
	}

}

func RelayMidjourney(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatMjProxy, nil, nil)

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"description": fmt.Sprintf("failed to generate relay info: %s", err.Error()),
			"type":        "upstream_error",
			"code":        4,
		})
		return
	}

	var mjErr *dto.MidjourneyResponse
	switch relayInfo.RelayMode {
	case relayconstant.RelayModeMidjourneyNotify:
		mjErr = relay.RelayMidjourneyNotify(c)
	case relayconstant.RelayModeMidjourneyTaskFetch, relayconstant.RelayModeMidjourneyTaskFetchByCondition:
		mjErr = relay.RelayMidjourneyTask(c, relayInfo.RelayMode)
	case relayconstant.RelayModeMidjourneyTaskImageSeed:
		mjErr = relay.RelayMidjourneyTaskImageSeed(c)
	case relayconstant.RelayModeSwapFace:
		mjErr = relay.RelaySwapFace(c, relayInfo)
	default:
		mjErr = relay.RelayMidjourneySubmit(c, relayInfo)
	}
	//err = relayMidjourneySubmit(c, relayMode)
	log.Println(mjErr)
	if mjErr != nil {
		statusCode := http.StatusBadRequest
		if mjErr.Code == 30 {
			mjErr.Result = "当前分组负载已饱和，请稍后再试，或升级账户以提升服务质量。"
			statusCode = http.StatusTooManyRequests
		}
		c.JSON(statusCode, gin.H{
			"description": fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result),
			"type":        "upstream_error",
			"code":        mjErr.Code,
		})
		channelId := c.GetInt("channel_id")
		logger.LogError(c, fmt.Sprintf("relay error (channel #%d, status code %d): %s", channelId, statusCode, fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result)))
	}
}

func RelayNotImplemented(c *gin.Context) {
	err := types.OpenAIError{
		Message: "API not implemented",
		Type:    "new_api_error",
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
			respondTaskError(c, &dto.TaskError{
				Code:       "gen_relay_info_failed",
				Message:    err.Error(),
				StatusCode: http.StatusInternalServerError,
				Error:      err,
			})
			return
		}
		c.JSON(http.StatusInternalServerError, &dto.TaskError{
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
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		if relayconstant.IsOfficialVideoTaskCollectionPath(c.Request.URL.Path) {
			respondTaskError(c, &dto.TaskError{
				Code:       "gen_relay_info_failed",
				Message:    err.Error(),
				StatusCode: http.StatusInternalServerError,
				Error:      err,
			})
			return
		}
		c.JSON(http.StatusInternalServerError, &dto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}

	if taskErr := relay.ResolveOriginTask(c, relayInfo); taskErr != nil {
		respondTaskError(c, taskErr)
		return
	}
	if relayInfo.LockedChannel == nil {
		if taskErr := resolveVideoAssetsForTask(c, relayInfo); taskErr != nil {
			respondTaskError(c, taskErr)
			return
		}
	}

	var result *relay.TaskSubmitResult
	var taskErr *dto.TaskError
	isOfficialVideoTask := relayconstant.IsOfficialVideoTaskCollectionPath(c.Request.URL.Path)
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

	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
		var channel *model.Channel

		if lockedCh, ok := relayInfo.LockedChannel.(*model.Channel); ok && lockedCh != nil {
			channel = lockedCh
			if retryParam.GetRetry() > 0 {
				if setupErr := middleware.SetupContextForSelectedChannel(c, channel, relayInfo.OriginModelName); setupErr != nil {
					taskErr = service.TaskErrorWrapperLocal(setupErr.Err, "setup_locked_channel_failed", http.StatusInternalServerError)
					break
				}
			}
		} else {
			var channelErr *types.NewAPIError
			channel, channelErr = getChannel(c, relayInfo, retryParam)
			if channelErr != nil {
				logger.LogError(c, channelErr.Error())
				taskErr = service.TaskErrorWrapperLocal(channelErr.Err, "get_channel_failed", http.StatusInternalServerError)
				break
			}
		}

		addUsedChannel(c, channel.Id)
		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusRequestEntityTooLarge)
			} else {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusBadRequest)
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		if isOfficialVideoTask {
			suppressTaskProviderResponse(c, func() {
				result, taskErr = relay.RelayTaskSubmit(c, relayInfo)
			})
		} else {
			result, taskErr = relay.RelayTaskSubmit(c, relayInfo)
		}
		if taskErr == nil {
			break
		}
		if retry, repairErr := retryUnifiedTurboVideoAsset(c, relayInfo, taskErr); repairErr != nil {
			taskErr = repairErr
			break
		} else if retry {
			retryParam.ResetRetryNextTry()
			continue
		}
		if retryTurboVideoAssetWithSourceURL(c, relayInfo, taskErr) {
			retryParam.ResetRetryNextTry()
			continue
		}

		if !taskErr.LocalError {
			processChannelError(c,
				*types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey,
					common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()),
				types.NewOpenAIError(taskErr.Error, types.ErrorCodeBadResponseStatusCode, taskErr.StatusCode),
				!isOfficialVideoTask || taskErr.Code != "fail_to_fetch_task")
		}
		if relayInfo.TaskRelayInfo != nil && relayInfo.TaskRelayInfo.TurboAssetRepairRetried {
			break
		}

		if !shouldRetryTaskRelay(c, channel.Id, taskErr, common.RetryTimes-retryParam.GetRetry()) {
			break
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}

	// ── 成功：先持久化任务，再结算并记录消费 ──
	if taskErr == nil {
		task := model.InitTask(result.Platform, relayInfo)
		task.PrivateData.UpstreamTaskID = result.UpstreamTaskID
		task.PrivateData.BillingSource = relayInfo.BillingSource
		task.PrivateData.SubscriptionId = relayInfo.SubscriptionId
		task.PrivateData.TokenId = relayInfo.TokenId
		task.PrivateData.NodeName = common.NodeName
		billingContext := &model.TaskBillingContext{
			ModelPrice:      relayInfo.PriceData.ModelPrice,
			GroupRatio:      relayInfo.PriceData.GroupRatioInfo.GroupRatio,
			ModelRatio:      relayInfo.PriceData.ModelRatio,
			OtherRatios:     relayInfo.PriceData.OtherRatios(),
			OriginModelName: relayInfo.OriginModelName,
			PerCallBilling:  common.StringsContains(constant.TaskPricePatches, relayInfo.OriginModelName) || relayInfo.PriceData.UsePrice,
		}
		if relayInfo.TaskRelayInfo != nil {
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
			if isOfficialVideoTask {
				taskErr = service.TaskErrorWrapperLocal(
					fmt.Errorf("video task state could not be saved"),
					"task_persist_failed",
					http.StatusInternalServerError,
				)
			}
		}
		if taskErr == nil {
			if settleErr := service.SettleBilling(c, relayInfo, result.Quota); settleErr != nil {
				common.SysError("settle task billing error: " + settleErr.Error())
			}
			service.LogTaskConsumption(c, relayInfo)
			if isOfficialVideoTask {
				c.JSON(http.StatusOK, officialVideoTaskCreatedResponse(task))
			}
		}
	}

	if taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

type turboVideoTaskErrorEnvelope struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func retryUnifiedTurboVideoAsset(c *gin.Context, info *relaycommon.RelayInfo, taskErr *dto.TaskError) (bool, *dto.TaskError) {
	if taskErr == nil || info == nil || info.TaskRelayInfo == nil || info.ChannelType != constant.ChannelTypeTurboVideo {
		return false, nil
	}
	taskInfo := info.TaskRelayInfo
	if taskInfo.TurboAssetRepairTried || len(taskInfo.TurboAssetRepairOriginalBody) == 0 || len(taskInfo.TurboAssetRepairBindings) == 0 {
		return false, nil
	}
	missingBindings := confirmedTurboVideoAssetNotFoundBindings(taskErr, taskInfo.TurboAssetRepairBindings)
	if len(missingBindings) == 0 {
		return false, nil
	}

	// 在任何上游修复写操作前锁定请求级重试次数，避免失败路径再次创建素材。
	taskInfo.TurboAssetRepairTried = true
	repaired, repairErr := service.RepairUnifiedTurboVideoAssets(
		c.Request.Context(),
		c.GetInt("token_id"),
		info.ChannelId,
		missingBindings,
		c.GetString(common.RequestIdKey),
	)
	if repairErr != nil {
		return false, service.TaskErrorWrapperLocal(repairErr, repairErr.Code, repairErr.StatusCode)
	}
	if !repaired {
		return false, nil
	}
	if err := replaceVideoAssetRequestBody(c, taskInfo.TurboAssetRepairOriginalBody); err != nil {
		return false, service.TaskErrorWrapperLocal(err, "asset_repair_request_restore_failed", http.StatusInternalServerError)
	}
	if resolveErr := resolveVideoAssetsForTask(c, info); resolveErr != nil {
		return false, resolveErr
	}
	taskInfo.TurboAssetRepairRetried = true
	return true, nil
}

func isConfirmedTurboVideoAssetNotFound(taskErr *dto.TaskError, bindings map[string]string) bool {
	return len(confirmedTurboVideoAssetNotFoundBindings(taskErr, bindings)) > 0
}

func confirmedTurboVideoAssetNotFoundBindings(taskErr *dto.TaskError, bindings map[string]string) map[string]string {
	if taskErr == nil || taskErr.StatusCode != http.StatusBadRequest || taskErr.Code != "fail_to_fetch_task" || len(bindings) == 0 {
		return nil
	}
	var envelope turboVideoTaskErrorEnvelope
	if err := common.Unmarshal([]byte(strings.TrimSpace(taskErr.Message)), &envelope); err != nil {
		return nil
	}
	code := strings.ToLower(strings.TrimSpace(envelope.Error.Code))
	message := strings.ToLower(strings.TrimSpace(envelope.Error.Message))
	missingAsset := strings.Contains(message, "specified asset") && strings.Contains(message, "not found")
	invalidSID := strings.Contains(message, "sid[") && strings.Contains(message, "] is invalid")
	if !strings.HasPrefix(code, "invalidparameter") || (!missingAsset && !invalidSID) {
		return nil
	}
	matched := make(map[string]string)
	for publicAssetID, upstreamAssetID := range bindings {
		upstreamAssetID = model.NormalizeVideoAssetID(upstreamAssetID)
		if upstreamAssetID != "" && containsExactTurboVideoAssetID(message, strings.ToLower(upstreamAssetID)) {
			matched[publicAssetID] = upstreamAssetID
		}
	}
	return matched
}

func containsExactTurboVideoAssetID(message, assetID string) bool {
	for offset := 0; offset < len(message); {
		index := strings.Index(message[offset:], assetID)
		if index < 0 {
			return false
		}
		index += offset
		end := index + len(assetID)
		beforeDelimited := index == 0 || !isTurboVideoAssetIDByte(message[index-1])
		afterDelimited := end == len(message) || !isTurboVideoAssetIDByte(message[end])
		if beforeDelimited && afterDelimited {
			return true
		}
		offset = index + 1
	}
	return false
}

func isTurboVideoAssetIDByte(value byte) bool {
	return value >= 'a' && value <= 'z' || value >= '0' && value <= '9' || value == '-' || value == '_'
}

// officialVideoTaskCreatedResponse 保留 TurboVideo 已发布的任务创建响应契约。
// id 与 task_id 均使用平台公开任务 ID，不得回传上游任务标识。
func officialVideoTaskCreatedResponse(task *model.Task) *dto.OpenAIVideo {
	response := dto.NewOpenAIVideo()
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

func retryTurboVideoAssetWithSourceURL(c *gin.Context, info *relaycommon.RelayInfo, taskErr *dto.TaskError) bool {
	if taskErr == nil || info == nil || info.TaskRelayInfo == nil {
		return false
	}
	taskInfo := info.TaskRelayInfo
	if taskInfo.TurboAssetFallbackTried {
		if !taskInfo.TurboAssetFailureLogged {
			taskInfo.TurboAssetFailureLogged = true
			payload, err := common.Marshal(map[string]any{
				"event":            "turbo_asset_source_fallback",
				"request_id":       c.GetString(common.RequestIdKey),
				"token_id":         c.GetInt("token_id"),
				"channel_id":       info.ChannelId,
				"public_asset_ids": taskInfo.TurboAssetPublicIDs,
				"result":           "fallback_failed",
				"status_code":      taskErr.StatusCode,
				"error_code":       taskErr.Code,
			})
			if err != nil {
				logger.LogWarn(c, "turbo_asset_source_fallback fallback_failed")
			} else {
				logger.LogWarn(c, string(payload))
			}
		}
		return false
	}
	if len(taskInfo.TurboAssetFallbackBody) == 0 {
		return false
	}
	message := strings.ToLower(strings.TrimSpace(taskErr.Message))
	if taskErr.StatusCode != http.StatusBadRequest || !strings.Contains(message, "asset") || !strings.Contains(message, "not found") {
		return false
	}
	taskInfo.TurboAssetFallbackTried = true
	if err := replaceVideoAssetRequestBody(c, taskInfo.TurboAssetFallbackBody); err != nil {
		logger.LogWarn(c, "turbo_asset_source_fallback failed to replace request body: "+err.Error())
		return false
	}
	payload, err := common.Marshal(map[string]any{
		"event":            "turbo_asset_source_fallback",
		"request_id":       c.GetString(common.RequestIdKey),
		"token_id":         c.GetInt("token_id"),
		"channel_id":       info.ChannelId,
		"public_asset_ids": taskInfo.TurboAssetPublicIDs,
		"result":           "retrying_with_source_url",
	})
	if err != nil {
		logger.LogWarn(c, "turbo_asset_source_fallback")
		return true
	}
	logger.LogWarn(c, string(payload))
	return true
}

// respondTaskError 统一输出 Task 错误响应。
func respondTaskError(c *gin.Context, taskErr *dto.TaskError) {
	path := c.Request.URL.Path
	requestID := c.GetString(common.RequestIdKey)
	upstreamHTTPError := !taskErr.LocalError && taskErr.Code == "fail_to_fetch_task"
	upstreamResponseLogged := upstreamHTTPError && relayconstant.IsOfficialVideoTaskCollectionPath(path)
	sanitizeOfficialError := !upstreamHTTPError && taskErr.StatusCode >= http.StatusInternalServerError
	sanitizedCode := ""
	sanitizedMessage := ""
	if sanitizeOfficialError && relayconstant.IsOfficialVideoTaskCollectionPath(path) {
		sanitizedCode = "video_task_submit_failed"
		sanitizedMessage = "视频任务提交失败，请稍后重试。"
	} else if sanitizeOfficialError && relayconstant.IsOfficialVideoTaskDetailPath(path) {
		sanitizedCode = "video_task_query_failed"
		sanitizedMessage = "视频任务查询失败，请稍后重试。"
	}
	if (!taskErr.LocalError || sanitizeOfficialError) && !upstreamResponseLogged {
		logger.LogError(c.Request.Context(), fmt.Sprintf(
			"video_task_error request_id=%q method=%q path=%q status_code=%d internal_code=%q local_error=%t user_id=%d token_id=%d channel_id=%d channel_name=%q reason=%s",
			requestID,
			c.Request.Method,
			path,
			taskErr.StatusCode,
			taskErr.Code,
			taskErr.LocalError,
			c.GetInt("id"),
			c.GetInt("token_id"),
			c.GetInt("channel_id"),
			c.GetString("channel_name"),
			logger.FormatPayloadForLog(common.LocalLogPreview(taskErr.Message)),
		))
	}

	// 上游 HTTP 错误只提取稳定字段，状态码保持不变，避免渠道切换改变公开错误结构。
	if upstreamHTTPError {
		c.JSON(taskErr.StatusCode, normalizeUpstreamTaskError(taskErr, requestID))
		return
	}

	if sanitizedCode != "" {
		c.JSON(taskErr.StatusCode, &dto.TaskError{
			Code:       sanitizedCode,
			Message:    sanitizedMessage,
			Data:       nil,
			RequestID:  requestID,
			StatusCode: taskErr.StatusCode,
		})
		return
	}
	if taskErr.StatusCode == http.StatusTooManyRequests {
		taskErr.Message = "当前分组上游负载已饱和，请稍后再试"
	}
	taskErr.RequestID = requestID
	c.JSON(taskErr.StatusCode, taskErr)
}

// normalizeUpstreamTaskError 将不同供应商的错误字段映射到平台固定的 Task 错误协议。
func normalizeUpstreamTaskError(taskErr *dto.TaskError, requestID string) *dto.TaskError {
	response := &dto.TaskError{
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

func shouldRetryTaskRelay(c *gin.Context, channelId int, taskErr *dto.TaskError, retryTimes int) bool {
	if taskErr == nil {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	if taskErr.StatusCode == http.StatusTooManyRequests {
		return true
	}
	if taskErr.StatusCode == 307 {
		return true
	}
	if taskErr.StatusCode/100 == 5 {
		// 超时不重试
		if operation_setting.IsAlwaysSkipRetryStatusCode(taskErr.StatusCode) {
			return false
		}
		return true
	}
	if taskErr.StatusCode == http.StatusBadRequest {
		return false
	}
	if taskErr.StatusCode == 408 {
		// azure处理超时不重试
		return false
	}
	if taskErr.LocalError {
		return false
	}
	if taskErr.StatusCode/100 == 2 {
		return false
	}
	return true
}
