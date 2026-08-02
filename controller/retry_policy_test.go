package controller

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestDecideRetryPolicySafetyPrecedesErrorEligibility(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*retryPolicyInput)
		reason RetryStopReason
	}{
		{"client aborted", func(in *retryPolicyInput) { in.ClientAborted = true }, RetryStopClientAborted},
		{"realtime established", func(in *retryPolicyInput) { in.RealtimeEstablished = true }, RetryStopRealtimeEstablished},
		{"payload started", func(in *retryPolicyInput) { in.PayloadStarted = true }, RetryStopPayloadStarted},
		{"elapsed budget", func(in *retryPolicyInput) { in.Elapsed = 5 * time.Minute }, RetryStopSafetyBudgetExceeded},
		{"affinity", func(in *retryPolicyInput) { in.AffinityLocked = true }, RetryStopAffinity},
		{"specific channel", func(in *retryPolicyInput) { in.SpecificChannel = true }, RetryStopSpecificChannel},
		{"local error", func(in *retryPolicyInput) { in.LocalError = true }, RetryStopLocalError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := retryPolicyInput{
				HasError:         true,
				SafetyEnabled:    true,
				MaxElapsed:       5 * time.Minute,
				HasHTTPResponse:  false,
				RemainingRetries: 2,
			}
			tt.mutate(&in)
			decision := decideRetryPolicy(in)
			require.False(t, decision.WillRetry)
			require.Equal(t, tt.reason, decision.StopReason)
		})
	}
}

func TestDecideRetryPolicyUsesIndependentConfiguredStatusLists(t *testing.T) {
	origRelay := operation_setting.AutomaticRetryStatusCodeRanges
	origTask := operation_setting.AutomaticTaskRetryStatusCodeRanges
	t.Cleanup(func() {
		operation_setting.AutomaticRetryStatusCodeRanges = origRelay
		operation_setting.AutomaticTaskRetryStatusCodeRanges = origTask
	})
	operation_setting.AutomaticRetryStatusCodeRanges = []operation_setting.StatusCodeRange{{Start: 413, End: 413}}
	operation_setting.AutomaticTaskRetryStatusCodeRanges = []operation_setting.StatusCodeRange{{Start: 524, End: 524}}

	relayDecision := decideRetryPolicy(retryPolicyInput{
		HasError: true, HasHTTPResponse: true, UpstreamStatusCode: 413, RemainingRetries: 1,
	})
	require.True(t, relayDecision.Eligible)
	require.True(t, relayDecision.WillRetry)

	taskDecision := decideRetryPolicy(retryPolicyInput{
		HasError: true, IsTask: true, HasHTTPResponse: true, UpstreamStatusCode: 524, RemainingRetries: 1,
	})
	require.True(t, taskDecision.Eligible)
	require.True(t, taskDecision.WillRetry)

	notConfigured := decideRetryPolicy(retryPolicyInput{
		HasError: true, HasHTTPResponse: true, UpstreamStatusCode: 524, RemainingRetries: 1,
	})
	require.False(t, notConfigured.Eligible)
	require.Equal(t, RetryStopStatusNotConfigured, notConfigured.StopReason)
}

func TestDecideRetryPolicyDoesNotHideConfigured2xxOrBadResponseBody(t *testing.T) {
	orig := operation_setting.AutomaticRetryStatusCodeRanges
	t.Cleanup(func() { operation_setting.AutomaticRetryStatusCodeRanges = orig })
	operation_setting.AutomaticRetryStatusCodeRanges = []operation_setting.StatusCodeRange{{Start: 200, End: 200}}

	decision := decideRetryPolicy(retryPolicyInput{
		HasError: true, HasHTTPResponse: true, UpstreamStatusCode: 200, RemainingRetries: 1,
	})
	require.True(t, decision.Eligible)
	require.True(t, decision.WillRetry)
}

func TestDecideRetryPolicyTransportErrorAndRetryExhaustion(t *testing.T) {
	transport := decideRetryPolicy(retryPolicyInput{
		HasError: true, HasHTTPResponse: false, RemainingRetries: 1,
	})
	require.True(t, transport.Eligible)
	require.True(t, transport.WillRetry)

	exhausted := decideRetryPolicy(retryPolicyInput{
		HasError: true, HasHTTPResponse: false, RemainingRetries: 0,
	})
	require.True(t, exhausted.Eligible)
	require.False(t, exhausted.WillRetry)
	require.Equal(t, RetryStopRetryExhausted, exhausted.StopReason)
}

func TestEffectiveRelayRetryLimitCapsLargeImageProtocols(t *testing.T) {
	tests := []struct {
		name string
		path string
		want int
	}{
		{name: "OpenAI image edit", path: "/v1/images/edits", want: 1},
		{name: "OpenAI image edit trailing slash", path: "/v1/images/edits/", want: 1},
		{name: "OpenAI image generation unchanged", path: "/v1/images/generations", want: 3},
		{name: "Gemini image generation", path: "/v1beta/models/gemini-3.1-flash-image:generateContent", want: 1},
		{name: "Future Gemini image generation", path: "/v1beta/models/gemini-3.3-pro-image:generateContent", want: 1},
		{name: "Gemini text generation unchanged", path: "/v1beta/models/gemini-3.1-flash:generateContent", want: 3},
		{name: "Gemini image understanding model unchanged", path: "/v1beta/models/gemini-3.1-image-understanding:generateContent", want: 3},
		{name: "Gemini image count tokens unchanged", path: "/v1beta/models/gemini-3.1-flash-image:countTokens", want: 3},
		{name: "Chat completions unchanged", path: "/v1/chat/completions", want: 3},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", tt.path, nil)
			require.Equal(t, tt.want, effectiveRelayRetryLimit(c, 3))
		})
	}

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/edits", nil)
	require.Equal(t, 0, effectiveRelayRetryLimit(c, 0))
	require.Equal(t, 1, effectiveRelayRetryLimit(c, 1))
}

func TestSameChannelBackoffBaseIsBounded(t *testing.T) {
	require.Equal(t, 200*time.Millisecond, sameChannelBackoffBase(1))
	require.Equal(t, 500*time.Millisecond, sameChannelBackoffBase(2))
	require.Equal(t, time.Second, sameChannelBackoffBase(3))
	require.Equal(t, 2*time.Second, sameChannelBackoffBase(4))
	require.Equal(t, 2*time.Second, sameChannelBackoffBase(20))
}

func TestRelayRetryLogMessageDistinguishesAssetRepairReplay(t *testing.T) {
	require.Equal(t, "", relayRetryLogMessage([]string{"58"}, false))
	require.Equal(t, "重试：74->58", relayRetryLogMessage([]string{"74", "58"}, false))
	require.Equal(t, "素材修复后重放：channel=58 attempts=2", relayRetryLogMessage([]string{"58", "58"}, true))
}

func TestRetryBudgetIncludesSameChannelBackoff(t *testing.T) {
	setting := operation_setting.GetRetryPolicySetting()
	oldEnabled := setting.SafetyEnabled
	oldMaxElapsed := setting.MaxElapsedSeconds
	setting.SafetyEnabled = true
	setting.MaxElapsedSeconds = 1
	t.Cleanup(func() {
		setting.SafetyEnabled = oldEnabled
		setting.MaxElapsedSeconds = oldMaxElapsed
	})

	info := &relaycommon.RelayInfo{StartTime: time.Now().Add(-900 * time.Millisecond)}
	param := &service.RetryParam{
		LastChannelID:        111,
		ChannelAttemptCounts: map[int]int{111: 1},
	}
	require.True(t, retryWouldExceedSafetyBudget(info, param, 111))
	require.False(t, retryWouldExceedSafetyBudget(info, param, 148))
}

func TestBuildRetryAttemptAdminInfo(t *testing.T) {
	info := &relaycommon.RelayInfo{StartTime: time.Now().Add(-time.Second)}
	info.MarkPayloadStarted()
	attempt := &AttemptSnapshot{
		AttemptIndex: 2, RetryRound: 1, ChannelAttemptCount: 2,
		Duration: 25 * time.Millisecond, ClientStatusCode: 524, PayloadStarted: true,
	}
	decision := RetryDecision{
		Eligible: true, WillRetry: false, StopReason: RetryStopPayloadStarted, UpstreamStatusCode: 524,
	}

	retryInfo := buildRetryAttemptAdminInfo(nil, info, attempt, decision)
	require.Equal(t, 2, retryInfo["attempt_index"])
	require.Equal(t, 1, retryInfo["retry_round"])
	require.Equal(t, int64(25), retryInfo["attempt_duration_ms"])
	require.Equal(t, 524, retryInfo["upstream_status_code"])
	require.Equal(t, "payload_started", retryInfo["retry_stop_reason"])
	require.Equal(t, true, retryInfo["payload_started"])
	require.Equal(t, "terminal_error_after_retry", retryInfo["outcome"])
	require.Equal(t, 3, retryInfo["attempt_count"])
	require.Equal(t, 2, retryInfo["retry_count"])
}

func TestBuildRetryAttemptAdminInfoRecordsTerminalOutcomeAfterRetry(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("use_channel", []string{"111", "148", "148"})
	info := &relaycommon.RelayInfo{StartTime: time.Now().Add(-time.Second)}
	attempt := &AttemptSnapshot{AttemptIndex: 2}
	decision := RetryDecision{StopReason: RetryStopRetryExhausted, UpstreamStatusCode: 524}

	retryInfo := buildRetryAttemptAdminInfo(c, info, attempt, decision)
	require.Equal(t, "terminal_error_after_retry", retryInfo["outcome"])
	require.Equal(t, 3, retryInfo["attempt_count"])
	require.Equal(t, 2, retryInfo["retry_count"])
}

func TestBuildRetryAttemptAdminInfoRecordsStreamInterruption(t *testing.T) {
	info := &relaycommon.RelayInfo{IsStream: true}
	info.MarkPayloadStarted()

	retryInfo := buildRetryAttemptAdminInfo(nil, info, &AttemptSnapshot{IsStream: true, PayloadStarted: true}, RetryDecision{
		StopReason: RetryStopPayloadStarted,
	})
	require.Equal(t, "stream_interrupted", retryInfo["outcome"])
}

func TestBuildRetryAttemptAdminInfoUsesAttemptSnapshotAfterNextAttemptMutatesRelayInfo(t *testing.T) {
	info := &relaycommon.RelayInfo{IsStream: true}
	info.MarkPayloadStarted()
	attempt := &AttemptSnapshot{
		AttemptIndex:   0,
		UsedChannels:   []string{"111"},
		IsStream:       true,
		PayloadStarted: false,
	}

	retryInfo := buildRetryAttemptAdminInfo(nil, info, attempt, RetryDecision{
		StopReason: RetryStopSafetyBudgetExceeded,
	})
	require.Equal(t, false, retryInfo["payload_started"])
	require.Equal(t, "terminal_error_no_retry", retryInfo["outcome"])
	require.Equal(t, 1, retryInfo["attempt_count"])
}

func TestNormalizeTaskSubmitOutcomePreservesAcceptedResultAfterClientCancellation(t *testing.T) {
	policySetting := operation_setting.GetRetryPolicySetting()
	oldSafetyEnabled := policySetting.SafetyEnabled
	policySetting.SafetyEnabled = true
	t.Cleanup(func() { policySetting.SafetyEnabled = oldSafetyEnabled })

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	requestContext, cancel := context.WithCancel(context.Background())
	c.Request = httptest.NewRequest("POST", "/v1/videos", nil).WithContext(requestContext)
	cancel()

	result := &relay.TaskSubmitResult{UpstreamTaskID: "upstream-task-1"}
	require.Nil(t, normalizeTaskSubmitOutcome(c, result, nil))

	upstreamErr := &dto.TaskError{Code: "upstream_failed", StatusCode: 500}
	normalizedErr := normalizeTaskSubmitOutcome(c, nil, upstreamErr)
	require.NotNil(t, normalizedErr)
	require.Equal(t, 499, normalizedErr.StatusCode)
}

func TestPendingChannelFailureStopClearsWillRetry(t *testing.T) {
	pending := &pendingChannelFailure{
		decision: RetryDecision{Eligible: true, WillRetry: true},
	}

	pending.stop(RetryStopSafetyBudgetExceeded)

	require.False(t, pending.decision.WillRetry)
	require.Equal(t, RetryStopSafetyBudgetExceeded, pending.decision.StopReason)
	retryInfo := buildRetryAttemptAdminInfo(nil, nil, nil, pending.decision)
	require.Equal(t, false, retryInfo["will_retry"])
	require.Equal(t, "safety_budget_exceeded", retryInfo["retry_stop_reason"])
}

func TestMarkChannelPendingAutoDisableExcludesBeforeSelection(t *testing.T) {
	oldEnabled := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = true
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = oldEnabled })

	param := &service.RetryParam{}
	channelError := *types.NewChannelError(111, 1, "primary", false, "key", true)
	relayErr := types.NewError(errors.New("channel transport failed"), types.ErrorCodeChannelResponseTimeExceeded)

	require.True(t, markChannelPendingAutoDisable(param, channelError, relayErr))
	require.Contains(t, param.ExcludedChannelIDs, 111)
}

func TestAttemptSnapshotUsesMonotonicActualAttemptIndex(t *testing.T) {
	retry := 0
	param := &service.RetryParam{Retry: &retry}
	channel := &model.Channel{Id: 111}

	param.RecordAttempt(channel.Id)
	first := captureAttemptSnapshot(nil, channel, param)

	param.SetRetry(0)
	param.RecordAttempt(channel.Id)
	second := captureAttemptSnapshot(nil, channel, param)

	require.Equal(t, 0, first.AttemptIndex)
	require.Equal(t, 1, second.AttemptIndex)
}

func TestRetrySafetyDoesNotTreatStreamPingAsPayload(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{IsStream: true}
	relaycommon.SetRelayInfo(c, info)

	require.NoError(t, helper.PingData(c))
	require.True(t, c.Writer.Written())

	_, payloadStarted, _, _ := retryPolicySafetyInput(c, info)
	require.False(t, payloadStarted)

	require.NoError(t, helper.StringData(c, `{"id":"chunk"}`))
	_, payloadStarted, _, _ = retryPolicySafetyInput(c, info)
	require.True(t, payloadStarted)
}

func TestGetChannelPreservesInitiallySelectedMultiKeyMetadata(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(c, constant.ContextKeyChannelId, 111)
	common.SetContextKey(c, constant.ContextKeyChannelType, 1)
	common.SetContextKey(c, constant.ContextKeyChannelName, "primary")
	common.SetContextKey(c, constant.ContextKeyChannelIsMultiKey, true)
	c.Set("auto_ban", true)

	channel, err := getChannel(c, &relaycommon.RelayInfo{}, &service.RetryParam{})
	require.Nil(t, err)
	require.Equal(t, 111, channel.Id)
	require.True(t, channel.ChannelInfo.IsMultiKey)
	require.True(t, channel.GetAutoBan())
}
