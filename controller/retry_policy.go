package controller

import (
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

type RetryStopReason string

const (
	RetryStopNone                  RetryStopReason = ""
	RetryStopClientAborted         RetryStopReason = "client_aborted"
	RetryStopPayloadStarted        RetryStopReason = "payload_started"
	RetryStopRealtimeEstablished   RetryStopReason = "realtime_established"
	RetryStopSafetyBudgetExceeded  RetryStopReason = "safety_budget_exceeded"
	RetryStopAffinity              RetryStopReason = "channel_affinity"
	RetryStopSpecificChannel       RetryStopReason = "specific_channel"
	RetryStopRetryExhausted        RetryStopReason = "retry_exhausted"
	RetryStopStatusNotConfigured   RetryStopReason = "status_not_configured"
	RetryStopLocalError            RetryStopReason = "local_error"
	RetryStopNoEligibleChannel     RetryStopReason = "no_eligible_channel"
	RetryStopTaskSubmitAmbiguous   RetryStopReason = "task_submit_ambiguous_not_configured"
	RetryStopVideoAssetRepaired    RetryStopReason = "video_asset_repair_retried"
	RetryStopVideoAssetUnconfirmed RetryStopReason = "video_asset_missing_unconfirmed"
	RetryStopTaskAccepted          RetryStopReason = "task_already_accepted"
)

type RetryDecision struct {
	Eligible           bool
	WillRetry          bool
	StopReason         RetryStopReason
	UpstreamStatusCode int
}

type retryPolicyInput struct {
	HasError            bool
	IsTask              bool
	SafetyEnabled       bool
	ClientAborted       bool
	RealtimeEstablished bool
	PayloadStarted      bool
	Elapsed             time.Duration
	MaxElapsed          time.Duration
	AffinityLocked      bool
	SpecificChannel     bool
	LocalError          bool
	HasHTTPResponse     bool
	UpstreamStatusCode  int
	RemainingRetries    int
}

func decideRetryPolicy(in retryPolicyInput) RetryDecision {
	decision := RetryDecision{UpstreamStatusCode: in.UpstreamStatusCode}
	if !in.HasError {
		return decision
	}
	if in.SafetyEnabled && in.ClientAborted {
		decision.StopReason = RetryStopClientAborted
		return decision
	}
	if in.RealtimeEstablished {
		decision.StopReason = RetryStopRealtimeEstablished
		return decision
	}
	if in.SafetyEnabled && in.PayloadStarted {
		decision.StopReason = RetryStopPayloadStarted
		return decision
	}
	if in.SafetyEnabled && in.MaxElapsed > 0 && in.Elapsed >= in.MaxElapsed {
		decision.StopReason = RetryStopSafetyBudgetExceeded
		return decision
	}
	if in.AffinityLocked {
		decision.StopReason = RetryStopAffinity
		return decision
	}
	if in.SpecificChannel {
		decision.StopReason = RetryStopSpecificChannel
		return decision
	}
	if in.LocalError {
		decision.StopReason = RetryStopLocalError
		return decision
	}

	if in.HasHTTPResponse {
		if in.IsTask {
			decision.Eligible = operation_setting.ShouldRetryTaskByStatusCode(in.UpstreamStatusCode)
		} else {
			decision.Eligible = operation_setting.ShouldRetryByStatusCode(in.UpstreamStatusCode)
		}
		if !decision.Eligible {
			if in.IsTask && isAmbiguousTaskSubmitStatus(in.UpstreamStatusCode) {
				decision.StopReason = RetryStopTaskSubmitAmbiguous
			} else {
				decision.StopReason = RetryStopStatusNotConfigured
			}
			return decision
		}
	} else {
		// Transport/channel failures do not have an HTTP status to match.
		decision.Eligible = true
	}

	if in.RemainingRetries <= 0 {
		decision.StopReason = RetryStopRetryExhausted
		return decision
	}
	decision.WillRetry = true
	return decision
}

func isAmbiguousTaskSubmitStatus(code int) bool {
	return code == 408 || code == 504 || code == 524
}

func requestContextDone(c *gin.Context) bool {
	return c != nil && c.Request != nil && c.Request.Context().Err() != nil
}

func retryPolicySafetyInput(c *gin.Context, info *relaycommon.RelayInfo) (bool, bool, time.Duration, time.Duration) {
	setting := operation_setting.GetRetryPolicySetting()
	elapsed := time.Duration(0)
	if info != nil && !info.StartTime.IsZero() {
		elapsed = time.Since(info.StartTime)
	}
	payloadStarted := info != nil && info.HasPayloadStarted()
	if (info == nil || !info.IsStream) && c != nil && c.Writer != nil && c.Writer.Written() {
		payloadStarted = true
	}
	return setting.SafetyEnabled, payloadStarted, elapsed, time.Duration(setting.MaxElapsedSeconds) * time.Second
}

func decideRelayRetry(c *gin.Context, info *relaycommon.RelayInfo, err *types.NewAPIError, remainingRetries int) RetryDecision {
	safetyEnabled, payloadStarted, elapsed, maxElapsed := retryPolicySafetyInput(c, info)
	statusCode := 0
	if info != nil {
		statusCode = info.GetUpstreamStatusCode()
	}
	// A provider-plugin converter may turn a successful transport response into
	// a protocol error with its own retryable status. In that case RelayInfo
	// still contains the transport's 2xx status, so the converted error status
	// must drive the retry decision.
	if (statusCode < 400 || statusCode > 599) && err != nil {
		statusCode = err.GetUpstreamStatusCode()
		if statusCode < 400 || statusCode > 599 {
			statusCode = err.StatusCode
		}
	}
	hasHTTPResponse := statusCode >= 100 && statusCode <= 599
	localError := !hasHTTPResponse && err != nil && !types.IsChannelError(err) && types.IsSkipRetryError(err)

	return decideRetryPolicy(retryPolicyInput{
		HasError:            err != nil,
		SafetyEnabled:       safetyEnabled,
		ClientAborted:       requestContextDone(c),
		RealtimeEstablished: info != nil && info.RelayFormat == types.RelayFormatOpenAIRealtime,
		PayloadStarted:      payloadStarted,
		Elapsed:             elapsed,
		MaxElapsed:          maxElapsed,
		AffinityLocked:      c != nil && service.ShouldSkipRetryAfterChannelAffinityFailure(c),
		SpecificChannel:     hasSpecificChannel(c) || channelConstraintsSuppressRetry(c),
		LocalError:          localError,
		HasHTTPResponse:     hasHTTPResponse,
		UpstreamStatusCode:  statusCode,
		RemainingRetries:    remainingRetries,
	})
}

func effectiveRelayRetryLimit(c *gin.Context, configuredLimit int) int {
	if configuredLimit <= 1 || c == nil || c.Request == nil || c.Request.URL == nil {
		return configuredLimit
	}

	path := c.Request.URL.Path
	if path == "/v1/images/edits" || strings.HasPrefix(path, "/v1/images/edits/") {
		return 1
	}

	const geminiModelsPrefix = "/v1beta/models/"
	const generateContentSuffix = ":generateContent"
	if !strings.HasPrefix(path, geminiModelsPrefix) || !strings.HasSuffix(path, generateContentSuffix) {
		return configuredLimit
	}
	modelName := strings.TrimSuffix(strings.TrimPrefix(path, geminiModelsPrefix), generateContentSuffix)
	if strings.HasPrefix(modelName, "gemini-") && strings.HasSuffix(modelName, "-image") {
		return 1
	}
	return configuredLimit
}

func hasSpecificChannel(c *gin.Context) bool {
	if c == nil {
		return false
	}
	_, ok := c.Get("specific_channel_id")
	return ok
}

func channelConstraintsSuppressRetry(c *gin.Context) bool {
	return c != nil && service.GetChannelConstraints(c).SuppressesRetry()
}

func retrySafetyEnabled() bool {
	return operation_setting.GetRetryPolicySetting().SafetyEnabled
}

func clientAbortedAPIError(c *gin.Context) *types.NewAPIError {
	err := errors.New("client request aborted")
	if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
		err = c.Request.Context().Err()
	}
	return types.NewErrorWithStatusCode(
		err,
		types.ErrorCode("client_closed_request"),
		499,
		types.ErrOptionWithSkipRetry(),
		types.ErrOptionWithNoRecordErrorLog(),
	)
}

func clientAbortedTaskError(c *gin.Context) *dto.TaskError {
	err := errors.New("client request aborted")
	if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
		err = c.Request.Context().Err()
	}
	return service.TaskErrorWrapperLocal(err, "client_closed_request", 499)
}

func normalizeRelayResult(c *gin.Context, info *relaycommon.RelayInfo, relayErr *types.NewAPIError) *types.NewAPIError {
	if !retrySafetyEnabled() {
		return relayErr
	}
	if requestContextDone(c) {
		return clientAbortedAPIError(c)
	}
	if relayErr != nil || info == nil || info.StreamStatus == nil || info.StreamStatus.IsNormalEnd() {
		return relayErr
	}
	if info.StreamStatus.EndReason == relaycommon.StreamEndReasonClientGone {
		return clientAbortedAPIError(c)
	}

	err := info.StreamStatus.EndError
	if err == nil {
		err = fmt.Errorf("stream ended abnormally: %s", info.StreamStatus.EndReason)
	}
	// The HTTP response may have started with 200, but this failure is a
	// transport interruption, not an HTTP status decision.
	info.SetUpstreamStatusCode(0)
	return types.NewError(err, types.ErrorCode("channel:stream_transport_error"))
}

func shouldRecordChannelFailure(decision RetryDecision) bool {
	return decision.StopReason != RetryStopClientAborted && decision.StopReason != RetryStopLocalError
}

func sameChannelBackoffBase(previousAttempts int) time.Duration {
	switch previousAttempts {
	case 0, 1:
		return 200 * time.Millisecond
	case 2:
		return 500 * time.Millisecond
	case 3:
		return time.Second
	default:
		return 2 * time.Second
	}
}

func retryBackoffUpperBound(retryParam *service.RetryParam, channelID int) time.Duration {
	if retryParam == nil || retryParam.LastChannelID == 0 || retryParam.LastChannelID != channelID {
		return 0
	}
	return time.Duration(float64(sameChannelBackoffBase(retryParam.ChannelAttemptCounts[channelID])) * 1.2)
}

func retrySafetyBudgetExceeded(info *relaycommon.RelayInfo, additionalDelay time.Duration) bool {
	setting := operation_setting.GetRetryPolicySetting()
	if !setting.SafetyEnabled || setting.MaxElapsedSeconds <= 0 || info == nil || info.StartTime.IsZero() {
		return false
	}
	maxElapsed := time.Duration(setting.MaxElapsedSeconds) * time.Second
	return time.Since(info.StartTime)+additionalDelay >= maxElapsed
}

func retryWouldExceedSafetyBudget(info *relaycommon.RelayInfo, retryParam *service.RetryParam, channelID int) bool {
	return retrySafetyBudgetExceeded(info, retryBackoffUpperBound(retryParam, channelID))
}

func waitBeforeChannelAttempt(c *gin.Context, retryParam *service.RetryParam, channelID int) bool {
	if !retrySafetyEnabled() || retryParam == nil || retryParam.LastChannelID == 0 || retryParam.LastChannelID != channelID {
		return true
	}
	base := sameChannelBackoffBase(retryParam.ChannelAttemptCounts[channelID])
	jitter := 0.8 + rand.Float64()*0.4
	timer := time.NewTimer(time.Duration(float64(base) * jitter))
	defer timer.Stop()
	if c == nil || c.Request == nil {
		<-timer.C
		return true
	}
	select {
	case <-timer.C:
		return true
	case <-c.Request.Context().Done():
		return false
	}
}
