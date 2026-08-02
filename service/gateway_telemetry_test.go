package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestGatewayTelemetryFinalOutcome(t *testing.T) {
	err := types.NewErrorWithStatusCode(errors.New("upstream failed"), types.ErrorCode("upstream_error"), 500)
	tests := []struct {
		name           string
		supported      bool
		relayErr       *types.NewAPIError
		attemptCount   int
		isStream       bool
		payloadStarted bool
		clientAborted  bool
		want           string
	}{
		{name: "first attempt success", supported: true, attemptCount: 1, want: GatewayTelemetryOutcomeFirstAttemptSuccess},
		{name: "recovered success", supported: true, attemptCount: 2, want: GatewayTelemetryOutcomeRecoveredSuccess},
		{name: "terminal no retry", supported: true, relayErr: err, attemptCount: 1, want: GatewayTelemetryOutcomeTerminalNoRetry},
		{name: "terminal after retry", supported: true, relayErr: err, attemptCount: 3, want: GatewayTelemetryOutcomeTerminalAfterRetry},
		{name: "stream interrupted", supported: true, relayErr: err, attemptCount: 1, isStream: true, payloadStarted: true, want: GatewayTelemetryOutcomeStreamInterrupted},
		{name: "client abort wins", supported: true, relayErr: err, attemptCount: 2, isStream: true, payloadStarted: true, clientAborted: true, want: GatewayTelemetryOutcomeClientAborted},
		{name: "unsupported mode", supported: false, relayErr: err, attemptCount: 1, want: GatewayTelemetryOutcomeExcluded},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, gatewayTelemetryFinalOutcome(test.supported, test.relayErr, test.attemptCount, test.isStream, test.payloadStarted, test.clientAborted))
		})
	}
}

func TestGatewayTelemetrySupportsClaudeMessages(t *testing.T) {
	assert.True(t, gatewayTelemetrySupportedRelayMode(relayconstant.RelayModeUnknown, types.RelayFormatClaude))
}

func TestBuildGatewayTelemetryRecordRecomputesSupportFromFinalRelayInfo(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	startedAt := time.UnixMilli(1_000)
	state := &gatewayTelemetryState{
		requestID: "req-final-support", requestPath: "/unknown", relayFormat: types.RelayFormatOpenAI,
		relayMode: relayconstant.RelayModeUnknown, startedAt: startedAt, trafficSource: "production",
		sourceInstance: "test-node", supported: false,
	}
	info := &relaycommon.RelayInfo{
		RequestId: "req-final-support", RelayMode: relayconstant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI, StartTime: startedAt,
	}
	relayErr := types.NewErrorWithStatusCode(errors.New("upstream failed"), types.ErrorCode("upstream_error"), 500)
	attempts := []GatewayTelemetryAttempt{{
		AttemptIndex: 0, ChannelID: 1, StartedAt: 1_000, DurationMs: 100,
		UpstreamStatusCode: 500, ClientStatusCode: 500, ErrorCode: "upstream_error",
	}}

	record := buildGatewayTelemetryRecord(c, state, info, relayErr, GatewayTelemetryUsage{}, attempts, time.UnixMilli(1_100), false)

	require.NotNil(t, record.Outcome)
	assert.Equal(t, GatewayTelemetryOutcomeTerminalNoRetry, record.Outcome.FinalOutcome)
}

func TestGatewayTelemetryRetentionRequiresBothFeatureSwitches(t *testing.T) {
	handler := gatewayTelemetryRetentionHandler{}
	t.Setenv("GATEWAY_TELEMETRY_ENABLED", "false")
	t.Setenv("GATEWAY_TELEMETRY_RETENTION_ENABLED", "true")
	assert.False(t, handler.Enabled())

	t.Setenv("GATEWAY_TELEMETRY_ENABLED", "true")
	t.Setenv("GATEWAY_TELEMETRY_RETENTION_ENABLED", "false")
	assert.False(t, handler.Enabled())

	t.Setenv("GATEWAY_TELEMETRY_RETENTION_ENABLED", "true")
	assert.True(t, handler.Enabled())
}

func TestBuildGatewayTelemetryRecordRecoveredSuccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	startedAt := time.UnixMilli(1_000)
	finishedAt := time.UnixMilli(1_500)
	state := &gatewayTelemetryState{
		requestID: "req-recovered", requestPath: "/v1/chat/completions", relayFormat: types.RelayFormatOpenAI,
		relayMode: relayconstant.RelayModeChatCompletions, startedAt: startedAt, trafficSource: "production",
		sourceInstance: "test-node", supported: true, tracesEnabled: true,
	}
	info := &relaycommon.RelayInfo{
		RequestId: "req-recovered", UserId: 11, TokenId: 22, UsingGroup: "vip", OriginModelName: "model-a",
		RelayMode: relayconstant.RelayModeChatCompletions, RelayFormat: types.RelayFormatOpenAI, StartTime: startedAt,
		FirstResponseTime: time.UnixMilli(1_400), ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 2, UpstreamModelName: "model-upstream"},
	}
	attempts := []GatewayTelemetryAttempt{
		{AttemptIndex: 0, ChannelID: 1, StartedAt: 1_010, DurationMs: 100, UpstreamStatusCode: 524, ClientStatusCode: 524, ErrorCode: "bad_response_status_code", ErrorCategory: "upstream_5xx", RetryEligible: true, WillRetry: true},
		{AttemptIndex: 1, RetryRound: 1, ChannelID: 2, StartedAt: 1_200, DurationMs: 300, UpstreamStatusCode: 200, ClientStatusCode: 200},
	}

	record := buildGatewayTelemetryRecord(c, state, info, nil, GatewayTelemetryUsage{PromptTokens: 10, CompletionTokens: 20, CacheTokens: 3, QuotaUnits: 99}, attempts, finishedAt, false)
	require.NotNil(t, record.Outcome)
	assert.Equal(t, GatewayTelemetryOutcomeRecoveredSuccess, record.Outcome.FinalOutcome)
	assert.Equal(t, 2, record.Outcome.AttemptCount)
	assert.Equal(t, 1, record.Outcome.RetryCount)
	assert.Equal(t, 1, record.Outcome.InitialChannelId)
	assert.Equal(t, 2, record.Outcome.FinalChannelId)
	assert.Equal(t, "[1,2]", record.Outcome.RouteJson)
	assert.Equal(t, int64(200), record.Outcome.RetryOverheadMs)
	assert.Equal(t, int64(400), record.Outcome.FirstResponseTimeMs)
	assert.Equal(t, int64(3), record.Outcome.CacheTokens)
	require.NotNil(t, record.Trace)
	assert.Equal(t, "test-node", record.Trace.SourceInstance)
	assert.Equal(t, "status=524 code=bad_response_status_code category=upstream_5xx", record.Trace.ErrorSummary)
	assert.Contains(t, record.Trace.AttemptsJson, "\"channel_id\":1")
}

func TestBuildGatewayTelemetryRecordDoesNotPersistRawErrorText(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	state := &gatewayTelemetryState{
		requestID: "req-error", requestPath: "/v1/chat/completions", relayFormat: types.RelayFormatOpenAI,
		relayMode: relayconstant.RelayModeChatCompletions, startedAt: time.UnixMilli(1_000), trafficSource: "production",
		sourceInstance: "test-node", supported: true, tracesEnabled: true,
	}
	secretText := "raw upstream body with customer prompt"
	relayErr := types.NewErrorWithStatusCode(errors.New(secretText), types.ErrorCode("bad_response_status_code"), 524)
	attempts := []GatewayTelemetryAttempt{{AttemptIndex: 0, ChannelID: 1, StartedAt: 1_000, DurationMs: 100, UpstreamStatusCode: 524, ClientStatusCode: 524, ErrorCode: "bad_response_status_code"}}

	record := buildGatewayTelemetryRecord(c, state, nil, relayErr, GatewayTelemetryUsage{}, attempts, time.UnixMilli(1_100), false)
	require.NotNil(t, record.Trace)
	assert.NotContains(t, record.Trace.ErrorSummary, secretText)
	assert.Equal(t, "status=524 code=bad_response_status_code category=upstream_5xx", record.Trace.ErrorSummary)
}

func TestFinalizeGatewayTelemetryIsIdempotent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	state := &gatewayTelemetryState{
		requestID: "req-once", startedAt: time.Now(), supported: true, outcomesEnabled: false,
		attempts: make(map[int]GatewayTelemetryAttempt),
	}
	c.Set(gatewayTelemetryContextKey, state)

	FinalizeGatewayTelemetrySuccess(c, nil, GatewayTelemetryUsage{})
	FinalizeGatewayTelemetryFailure(c, nil, types.NewError(errors.New("late error"), types.ErrorCode("late_error")))

	state.mu.Lock()
	defer state.mu.Unlock()
	assert.True(t, state.finalized)
}

func TestCaptureGatewayTelemetryUsageDoesNotFinalizeBeforeRelayOutcome(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	state := &gatewayTelemetryState{
		requestID: "req-stream-late-error", startedAt: time.Now(), supported: true,
		attempts: make(map[int]GatewayTelemetryAttempt),
	}
	c.Set(gatewayTelemetryContextKey, state)

	CaptureGatewayTelemetryUsage(c, GatewayTelemetryUsage{
		PromptTokens: 10, CompletionTokens: 3, CacheTokens: 2, QuotaUnits: 99,
	})

	state.mu.Lock()
	defer state.mu.Unlock()
	assert.False(t, state.finalized)
	assert.Equal(t, int64(10), state.usage.PromptTokens)
	assert.Equal(t, int64(99), state.usage.QuotaUnits)
}

func TestRunGatewayTelemetryRetentionBatchesStopsAtLimitAndEmptyBatch(t *testing.T) {
	calls := 0
	deleted, err := runGatewayTelemetryRetentionBatches(context.Background(), 5, 0, func() (int64, error) {
		calls++
		if calls == 3 {
			return 0, nil
		}
		return 7, nil
	})
	require.NoError(t, err)
	assert.Equal(t, 3, calls)
	assert.Equal(t, int64(14), deleted)

	calls = 0
	deleted, err = runGatewayTelemetryRetentionBatches(context.Background(), 2, 0, func() (int64, error) {
		calls++
		return 5, nil
	})
	require.NoError(t, err)
	assert.Equal(t, 2, calls)
	assert.Equal(t, int64(10), deleted)
}

func TestRunGatewayTelemetryRetentionBatchesHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	deleted, err := runGatewayTelemetryRetentionBatches(ctx, 5, 1000, func() (int64, error) {
		calls++
		cancel()
		return 3, nil
	})
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, calls)
	assert.Equal(t, int64(3), deleted)
}

func TestGatewayTelemetryQueueConcurrentShutdownAccountsForEveryRecord(t *testing.T) {
	originalLogDB := model.LOG_DB
	db, err := gorm.Open(sqlite.Open("file:gateway-telemetry-queue?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.RelayRequestOutcome{}, &model.RelayRequestTrace{}))
	require.NoError(t, db.Exec("DELETE FROM relay_request_outcomes").Error)
	require.NoError(t, db.Exec("DELETE FROM relay_request_traces").Error)
	model.LOG_DB = db
	t.Cleanup(func() { model.LOG_DB = originalLogDB })

	queue := &gatewayTelemetryQueue{
		records:       make(chan model.RelayRequestTelemetryRecord, 200),
		stop:          make(chan struct{}),
		done:          make(chan struct{}),
		batchSize:     10,
		flushInterval: time.Hour,
	}
	go queue.run()

	const records = 100
	start := make(chan struct{})
	var producers sync.WaitGroup
	producers.Add(records)
	for index := 0; index < records; index++ {
		index := index
		go func() {
			defer producers.Done()
			<-start
			requestID := fmt.Sprintf("req-shutdown-%d", index)
			queue.enqueue(model.RelayRequestTelemetryRecord{Outcome: &model.RelayRequestOutcome{
				RequestId: requestID, RecordedAt: int64(index + 1), FinalOutcome: GatewayTelemetryOutcomeFirstAttemptSuccess, RouteJson: "[]",
			}})
		}()
	}

	close(start)
	shutdownResult := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		shutdownResult <- queue.shutdown(ctx)
	}()
	producers.Wait()
	require.NoError(t, <-shutdownResult)

	enqueued := queue.enqueued.Load()
	dropped := queue.dropped.Load()
	assert.Equal(t, int64(records), enqueued+dropped)
	assert.Equal(t, enqueued, queue.written.Load())
	assert.Zero(t, queue.failed.Load())

	var stored int64
	require.NoError(t, db.Model(&model.RelayRequestOutcome{}).Count(&stored).Error)
	assert.Equal(t, enqueued, stored)
}
