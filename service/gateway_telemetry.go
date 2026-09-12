package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

const gatewayTelemetryContextKey = "gateway_telemetry_state"

const (
	GatewayTelemetryOutcomeFirstAttemptSuccess = "first_attempt_success"
	GatewayTelemetryOutcomeRecoveredSuccess    = "recovered_success"
	GatewayTelemetryOutcomeTerminalNoRetry     = "terminal_error_no_retry"
	GatewayTelemetryOutcomeTerminalAfterRetry  = "terminal_error_after_retry"
	GatewayTelemetryOutcomeStreamInterrupted   = "stream_interrupted"
	GatewayTelemetryOutcomeClientAborted       = "client_aborted"
	GatewayTelemetryOutcomeExcluded            = "excluded"
	GatewayTelemetryDefaultSourceInstance      = "new-api"
	GatewayTelemetryDefaultQueueCapacity       = 10000
	GatewayTelemetryDefaultBatchSize           = 100
	GatewayTelemetryDefaultFlushIntervalMillis = 250
	GatewayTelemetryMaximumErrorSummaryLength  = 1000
	GatewayTelemetryDefaultRetentionDays       = 7
	GatewayTelemetryDefaultRetentionBatchSize  = 5000
	GatewayTelemetryDefaultRetentionMaxBatches = 20
	GatewayTelemetryDefaultRetentionInterval   = 60
	GatewayTelemetryDefaultRetentionDelayMs    = 100
	GatewayTelemetryHealthPublishInterval      = 5 * time.Second
)

type GatewayTelemetryAttempt struct {
	AttemptIndex        int    `json:"attempt_index"`
	RetryRound          int    `json:"retry_round"`
	ChannelID           int    `json:"channel_id"`
	StartedAt           int64  `json:"started_at"`
	DurationMs          int64  `json:"duration_ms"`
	ElapsedMs           int64  `json:"elapsed_ms"`
	UpstreamStatusCode  int    `json:"upstream_status_code"`
	ClientStatusCode    int    `json:"client_status_code"`
	ErrorCode           string `json:"error_code"`
	ErrorCategory       string `json:"error_category"`
	RetryEligible       bool   `json:"retry_eligible"`
	WillRetry           bool   `json:"will_retry"`
	RetryStopReason     string `json:"retry_stop_reason"`
	PayloadStarted      bool   `json:"payload_started"`
	ClientAborted       bool   `json:"client_aborted"`
	ChannelAttemptCount int    `json:"channel_attempt_count"`
}

type GatewayTelemetryUsage struct {
	PromptTokens     int64
	CompletionTokens int64
	CacheTokens      int64
	QuotaUnits       int64
}

type gatewayTelemetryState struct {
	mu              sync.Mutex
	requestID       string
	requestPath     string
	relayFormat     types.RelayFormat
	relayMode       int
	startedAt       time.Time
	trafficSource   string
	sourceInstance  string
	supported       bool
	outcomesEnabled bool
	tracesEnabled   bool
	attempts        map[int]GatewayTelemetryAttempt
	usage           GatewayTelemetryUsage
	finalized       bool
}

type gatewayTelemetryQueue struct {
	records           chan model.RelayRequestTelemetryRecord
	stop              chan struct{}
	done              chan struct{}
	batchSize         int
	flushInterval     time.Duration
	acceptMu          sync.RWMutex
	stopped           bool
	stopOnce          sync.Once
	enqueued          atomic.Int64
	written           atomic.Int64
	dropped           atomic.Int64
	failed            atomic.Int64
	lastEnqueueAt     atomic.Int64
	lastWriteAt       atomic.Int64
	lastErrorAt       atomic.Int64
	lastErrorMu       sync.RWMutex
	lastError         string
	sourceInstance    string
	lastHealthPublish atomic.Int64
}

type GatewayTelemetryHealth struct {
	SourceInstance string `json:"source_instance"`
	Enabled        bool   `json:"enabled"`
	OutcomeEnabled bool   `json:"outcome_enabled"`
	TraceEnabled   bool   `json:"trace_enabled"`
	BillingEnabled bool   `json:"billing_event_enabled"`
	QueueCapacity  int    `json:"queue_capacity"`
	QueueDepth     int    `json:"queue_depth"`
	Enqueued       int64  `json:"enqueued"`
	Written        int64  `json:"written"`
	Dropped        int64  `json:"dropped"`
	Failed         int64  `json:"failed"`
	LastEnqueueAt  int64  `json:"last_enqueue_at"`
	LastWriteAt    int64  `json:"last_write_at"`
	LastErrorAt    int64  `json:"last_error_at"`
	LastError      string `json:"last_error"`
}

var (
	gatewayTelemetryQueueOnce sync.Once
	gatewayTelemetryQueuePtr  atomic.Pointer[gatewayTelemetryQueue]
)

type GatewayTelemetryRetentionPayload struct {
	OutcomeCutoffMillis int64 `json:"outcome_cutoff_millis"`
	TraceCutoffMillis   int64 `json:"trace_cutoff_millis"`
	BatchSize           int   `json:"batch_size"`
	MaxBatches          int   `json:"max_batches"`
	BatchDelayMillis    int   `json:"batch_delay_millis"`
}

type GatewayTelemetryRetentionResult struct {
	DeletedOutcomes int64 `json:"deleted_outcomes"`
	DeletedTraces   int64 `json:"deleted_traces"`
}

type gatewayTelemetryRetentionHandler struct{}

func (gatewayTelemetryRetentionHandler) Type() string {
	return model.SystemTaskTypeGatewayTelemetryRetention
}

func (gatewayTelemetryRetentionHandler) Enabled() bool {
	return GatewayTelemetryEnabled() && common.GetEnvOrDefaultBool("GATEWAY_TELEMETRY_RETENTION_ENABLED", false)
}

func (gatewayTelemetryRetentionHandler) Interval() time.Duration {
	minutes := common.GetEnvOrDefault("GATEWAY_TELEMETRY_RETENTION_INTERVAL_MINUTES", GatewayTelemetryDefaultRetentionInterval)
	if minutes < 1 {
		minutes = 1
	}
	return time.Duration(minutes) * time.Minute
}

func (gatewayTelemetryRetentionHandler) NewPayload() any {
	now := time.Now()
	outcomeDays := common.GetEnvOrDefault("GATEWAY_TELEMETRY_OUTCOME_RETENTION_DAYS", GatewayTelemetryDefaultRetentionDays)
	traceDays := common.GetEnvOrDefault("GATEWAY_TELEMETRY_TRACE_RETENTION_DAYS", GatewayTelemetryDefaultRetentionDays)
	if outcomeDays < 1 {
		outcomeDays = 1
	}
	if traceDays < 1 {
		traceDays = 1
	}
	batchSize := common.GetEnvOrDefault("GATEWAY_TELEMETRY_RETENTION_BATCH_SIZE", GatewayTelemetryDefaultRetentionBatchSize)
	if batchSize < 1 {
		batchSize = 1
	}
	maxBatches := common.GetEnvOrDefault("GATEWAY_TELEMETRY_RETENTION_MAX_BATCHES", GatewayTelemetryDefaultRetentionMaxBatches)
	if maxBatches < 1 {
		maxBatches = 1
	}
	batchDelayMillis := common.GetEnvOrDefault("GATEWAY_TELEMETRY_RETENTION_BATCH_DELAY_MS", GatewayTelemetryDefaultRetentionDelayMs)
	if batchDelayMillis < 0 {
		batchDelayMillis = 0
	}
	return GatewayTelemetryRetentionPayload{
		OutcomeCutoffMillis: now.AddDate(0, 0, -outcomeDays).UnixMilli(),
		TraceCutoffMillis:   now.AddDate(0, 0, -traceDays).UnixMilli(),
		BatchSize:           batchSize,
		MaxBatches:          maxBatches,
		BatchDelayMillis:    batchDelayMillis,
	}
}

func (gatewayTelemetryRetentionHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	if !(gatewayTelemetryRetentionHandler{}).Enabled() {
		if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, GatewayTelemetryRetentionResult{}, ""); err != nil {
			common.SysError(fmt.Sprintf("disabled gateway telemetry retention result persistence failed: %v", err))
		}
		return
	}
	payload := GatewayTelemetryRetentionPayload{}
	if err := task.DecodePayload(&payload); err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	if payload.OutcomeCutoffMillis <= 0 || payload.TraceCutoffMillis <= 0 {
		failSystemTask(task, runnerID, fmt.Errorf("gateway telemetry retention cutoff is required"))
		return
	}
	if payload.BatchSize < 1 {
		payload.BatchSize = GatewayTelemetryDefaultRetentionBatchSize
	}
	if payload.MaxBatches < 1 {
		payload.MaxBatches = GatewayTelemetryDefaultRetentionMaxBatches
	}
	if payload.BatchDelayMillis < 0 {
		payload.BatchDelayMillis = 0
	}

	result := GatewayTelemetryRetentionResult{}
	deleted, err := runGatewayTelemetryRetentionBatches(ctx, payload.MaxBatches, payload.BatchDelayMillis, func() (int64, error) {
		return model.DeleteOldRelayRequestOutcomesBatch(ctx, payload.OutcomeCutoffMillis, payload.BatchSize)
	})
	if err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	result.DeletedOutcomes = deleted
	deleted, err = runGatewayTelemetryRetentionBatches(ctx, payload.MaxBatches, payload.BatchDelayMillis, func() (int64, error) {
		return model.DeleteOldRelayRequestTracesBatch(ctx, payload.TraceCutoffMillis, payload.BatchSize)
	})
	if err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	result.DeletedTraces = deleted
	if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, result, ""); err != nil {
		common.SysError(fmt.Sprintf("gateway telemetry retention result persistence failed: %v", err))
	}
}

func runGatewayTelemetryRetentionBatches(ctx context.Context, maxBatches, delayMillis int, deleteBatch func() (int64, error)) (int64, error) {
	var total int64
	for batch := 0; batch < maxBatches; batch++ {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		deleted, err := deleteBatch()
		if err != nil {
			return total, err
		}
		total += deleted
		if deleted == 0 {
			break
		}
		if delayMillis > 0 && batch+1 < maxBatches {
			timer := time.NewTimer(time.Duration(delayMillis) * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return total, ctx.Err()
			case <-timer.C:
			}
		}
	}
	return total, nil
}

func init() {
	RegisterSystemTaskHandler(gatewayTelemetryRetentionHandler{})
}

func GatewayTelemetryEnabled() bool {
	return common.GetEnvOrDefaultBool("GATEWAY_TELEMETRY_ENABLED", false)
}

func GatewayTelemetryBillingEventsEnabled() bool {
	return GatewayTelemetryEnabled() &&
		common.GetEnvOrDefaultBool("GATEWAY_TELEMETRY_BILLING_EVENTS_ENABLED", false)
}

func InitializeGatewayTelemetry(c *gin.Context, relayFormat types.RelayFormat) {
	if c == nil || !GatewayTelemetryEnabled() {
		return
	}
	startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
	if startTime.IsZero() {
		startTime = time.Now()
	}
	requestPath := ""
	if c.Request != nil && c.Request.URL != nil {
		requestPath = c.Request.URL.Path
	}
	relayMode := relayconstant.Path2RelayMode(requestPath)
	trafficSource := "production"
	if strings.HasPrefix(requestPath, "/pg/") {
		trafficSource = "playground"
	}
	state := &gatewayTelemetryState{
		requestID:       c.GetString(common.RequestIdKey),
		requestPath:     requestPath,
		relayFormat:     relayFormat,
		relayMode:       relayMode,
		startedAt:       startTime,
		trafficSource:   trafficSource,
		sourceInstance:  gatewayTelemetrySourceInstance(),
		supported:       gatewayTelemetrySupportedRelayMode(relayMode, relayFormat),
		outcomesEnabled: common.GetEnvOrDefaultBool("GATEWAY_TELEMETRY_OUTCOMES_ENABLED", false),
		tracesEnabled:   common.GetEnvOrDefaultBool("GATEWAY_TELEMETRY_TRACES_ENABLED", false),
		attempts:        make(map[int]GatewayTelemetryAttempt),
	}
	c.Set(gatewayTelemetryContextKey, state)
}

func CaptureGatewayTelemetryAttempt(c *gin.Context, attempt GatewayTelemetryAttempt) {
	state := gatewayTelemetryStateFromContext(c)
	if state == nil {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.finalized {
		return
	}
	state.attempts[attempt.AttemptIndex] = attempt
}

func CaptureGatewayTelemetryUsage(c *gin.Context, usage GatewayTelemetryUsage) {
	state := gatewayTelemetryStateFromContext(c)
	if state == nil {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.finalized {
		return
	}
	state.usage = usage
}

func FinalizeGatewayTelemetrySuccess(c *gin.Context, info *relaycommon.RelayInfo, usage GatewayTelemetryUsage) {
	finalizeGatewayTelemetry(c, info, nil, usage, false)
}

func FinalizeGatewayTelemetryFailure(c *gin.Context, info *relaycommon.RelayInfo, relayErr *types.NewAPIError) {
	finalizeGatewayTelemetry(c, info, relayErr, GatewayTelemetryUsage{}, false)
}

func FinalizeGatewayTelemetryPanic(c *gin.Context, info *relaycommon.RelayInfo) {
	panicErr := types.NewErrorWithStatusCode(fmt.Errorf("relay panic"), types.ErrorCode("relay_panic"), 500, types.ErrOptionWithNoRecordErrorLog())
	finalizeGatewayTelemetry(c, info, panicErr, GatewayTelemetryUsage{}, true)
}

func finalizeGatewayTelemetry(c *gin.Context, info *relaycommon.RelayInfo, relayErr *types.NewAPIError, usage GatewayTelemetryUsage, panicked bool) {
	state := gatewayTelemetryStateFromContext(c)
	if state == nil {
		return
	}

	state.mu.Lock()
	if state.finalized {
		state.mu.Unlock()
		return
	}
	state.finalized = true
	finishedAt := time.Now()
	attempts := make([]GatewayTelemetryAttempt, 0, len(state.attempts))
	for _, attempt := range state.attempts {
		attempts = append(attempts, attempt)
	}
	sort.Slice(attempts, func(i, j int) bool { return attempts[i].AttemptIndex < attempts[j].AttemptIndex })
	if relayErr == nil {
		attempts = finishSuccessfulTelemetryAttempt(attempts, info, state.startedAt, finishedAt)
	}
	if usage == (GatewayTelemetryUsage{}) {
		usage = state.usage
	}
	record := buildGatewayTelemetryRecord(c, state, info, relayErr, usage, attempts, finishedAt, panicked)
	outcomesEnabled := state.outcomesEnabled
	tracesEnabled := state.tracesEnabled
	state.mu.Unlock()

	if !outcomesEnabled {
		record.Outcome = nil
	}
	if !tracesEnabled {
		record.Trace = nil
	}
	if record.Outcome != nil || record.Trace != nil {
		enqueueGatewayTelemetry(record)
	}
}

func finishSuccessfulTelemetryAttempt(attempts []GatewayTelemetryAttempt, info *relaycommon.RelayInfo, requestStartedAt, finishedAt time.Time) []GatewayTelemetryAttempt {
	channelID := info.GetChannelID()
	if len(attempts) == 0 && channelID > 0 {
		attempts = append(attempts, GatewayTelemetryAttempt{
			AttemptIndex:        0,
			ChannelID:           channelID,
			StartedAt:           requestStartedAt.UnixMilli(),
			ChannelAttemptCount: 1,
		})
	}
	if len(attempts) == 0 {
		return attempts
	}
	last := &attempts[len(attempts)-1]
	if last.ErrorCode != "" || last.UpstreamStatusCode >= 400 || last.ClientStatusCode >= 400 {
		if channelID <= 0 || channelID == last.ChannelID {
			return attempts
		}
		attempts = append(attempts, GatewayTelemetryAttempt{
			AttemptIndex:        last.AttemptIndex + 1,
			RetryRound:          last.RetryRound + 1,
			ChannelID:           channelID,
			StartedAt:           finishedAt.UnixMilli(),
			ChannelAttemptCount: 1,
		})
		last = &attempts[len(attempts)-1]
	}
	if last.StartedAt == 0 {
		last.StartedAt = requestStartedAt.UnixMilli()
	}
	last.DurationMs = finishedAt.UnixMilli() - last.StartedAt
	if last.DurationMs < 0 {
		last.DurationMs = 0
	}
	last.ElapsedMs = finishedAt.Sub(requestStartedAt).Milliseconds()
	last.ClientStatusCode = 200
	last.UpstreamStatusCode = 200
	last.PayloadStarted = info != nil && info.HasPayloadStarted()
	return attempts
}

func buildGatewayTelemetryRecord(c *gin.Context, state *gatewayTelemetryState, info *relaycommon.RelayInfo, relayErr *types.NewAPIError, usage GatewayTelemetryUsage, attempts []GatewayTelemetryAttempt, finishedAt time.Time, panicked bool) model.RelayRequestTelemetryRecord {
	requestID := state.requestID
	if info != nil && strings.TrimSpace(info.RequestId) != "" {
		requestID = info.RequestId
	}
	if requestID == "" && c != nil {
		requestID = c.GetString(common.RequestIdKey)
	}
	if requestID == "" {
		requestID = common.NewRequestId()
	}

	relayMode := state.relayMode
	relayFormat := state.relayFormat
	requestPath := state.requestPath
	userID := 0
	tokenID := 0
	groupName := ""
	requestedModel := ""
	upstreamModel := ""
	isStream := false
	payloadStarted := false
	firstResponseTimeMs := int64(0)
	if info != nil {
		relayMode = info.RelayMode
		relayFormat = info.RelayFormat
		if info.RequestURLPath != "" {
			requestPath = info.RequestURLPath
			if index := strings.IndexByte(requestPath, '?'); index >= 0 {
				requestPath = requestPath[:index]
			}
		}
		userID = info.UserId
		tokenID = info.TokenId
		groupName = info.UsingGroup
		requestedModel = info.OriginModelName
		isStream = info.IsStream
		payloadStarted = info.HasPayloadStarted()
		if info.ChannelMeta != nil {
			upstreamModel = info.ChannelMeta.UpstreamModelName
		}
		if info.FirstResponseTime.After(info.StartTime) {
			firstResponseTimeMs = info.FirstResponseTime.Sub(info.StartTime).Milliseconds()
		}
	} else if c != nil {
		userID = common.GetContextKeyInt(c, constant.ContextKeyUserId)
		tokenID = common.GetContextKeyInt(c, constant.ContextKeyTokenId)
		groupName = common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
		requestedModel = common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
		isStream = common.GetContextKeyBool(c, constant.ContextKeyIsStream)
	}
	supported := state.supported
	if info != nil {
		supported = gatewayTelemetrySupportedRelayMode(relayMode, relayFormat)
	}

	clientAborted := false
	if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
		clientAborted = true
	}
	if relayErr != nil && relayErr.GetErrorCode() == types.ErrorCode("client_closed_request") {
		clientAborted = true
	}
	for i := range attempts {
		if attempts[i].ClientAborted || attempts[i].RetryStopReason == "client_aborted" {
			clientAborted = true
		}
		payloadStarted = payloadStarted || attempts[i].PayloadStarted
	}

	finalOutcome := gatewayTelemetryFinalOutcome(supported, relayErr, len(attempts), isStream, payloadStarted, clientAborted)
	route := make([]int, 0, len(attempts))
	initialChannelID := 0
	finalChannelID := 0
	firstFailureStatus := 0
	firstFailureCode := ""
	firstFailureSeen := false
	for _, attempt := range attempts {
		if attempt.ChannelID > 0 {
			route = append(route, attempt.ChannelID)
			if initialChannelID == 0 {
				initialChannelID = attempt.ChannelID
			}
			finalChannelID = attempt.ChannelID
		}
		if !firstFailureSeen && (attempt.UpstreamStatusCode >= 400 || attempt.ErrorCode != "") {
			firstFailureStatus = attempt.UpstreamStatusCode
			firstFailureCode = attempt.ErrorCode
			firstFailureSeen = true
		}
	}
	if info != nil && finalChannelID == 0 {
		// 预扣失败会早于 InitChannelMeta，不能直接读取嵌入指针上的 ChannelId。
		finalChannelID = info.GetChannelID()
		initialChannelID = finalChannelID
		if finalChannelID > 0 {
			route = append(route, finalChannelID)
		}
	}

	finalStatus := 200
	finalErrorCode := ""
	if relayErr != nil {
		finalStatus = relayErr.StatusCode
		finalErrorCode = string(relayErr.GetErrorCode())
		if !firstFailureSeen {
			firstFailureStatus = relayErr.GetUpstreamStatusCode()
			if firstFailureStatus == 0 {
				firstFailureStatus = finalStatus
			}
			firstFailureCode = finalErrorCode
		}
	}
	if panicked {
		finalStatus = 500
		finalErrorCode = "relay_panic"
	}

	retryCount := 0
	if len(attempts) > 1 {
		retryCount = len(attempts) - 1
	}
	retryStopReason := ""
	if len(attempts) > 0 {
		retryStopReason = attempts[len(attempts)-1].RetryStopReason
	}
	retryOverheadMs := int64(0)
	if retryCount > 0 && attempts[len(attempts)-1].StartedAt > 0 {
		retryOverheadMs = attempts[len(attempts)-1].StartedAt - state.startedAt.UnixMilli()
		if retryOverheadMs < 0 {
			retryOverheadMs = 0
		}
	}

	routeJSON, _ := common.Marshal(route)
	outcome := &model.RelayRequestOutcome{
		EventId:                requestID,
		RequestId:              requestID,
		RecordedAt:             finishedAt.UnixMilli(),
		SourceInstance:         state.sourceInstance,
		StartedAt:              state.startedAt.UnixMilli(),
		FinishedAt:             finishedAt.UnixMilli(),
		RequestPath:            requestPath,
		RelayMode:              relayMode,
		RelayFormat:            string(relayFormat),
		IsStream:               isStream,
		TrafficSource:          state.trafficSource,
		UserId:                 userID,
		TokenId:                tokenID,
		GroupName:              groupName,
		RequestedModel:         requestedModel,
		UpstreamModel:          upstreamModel,
		InitialChannelId:       initialChannelID,
		FinalChannelId:         finalChannelID,
		RouteJson:              string(routeJSON),
		AttemptCount:           len(attempts),
		RetryCount:             retryCount,
		FirstFailureStatusCode: firstFailureStatus,
		FinalStatusCode:        finalStatus,
		FirstFailureErrorCode:  firstFailureCode,
		FinalErrorCode:         finalErrorCode,
		FinalOutcome:           finalOutcome,
		RetryStopReason:        retryStopReason,
		ClientAborted:          clientAborted,
		PayloadStarted:         payloadStarted,
		TotalDurationMs:        finishedAt.Sub(state.startedAt).Milliseconds(),
		FirstResponseTimeMs:    firstResponseTimeMs,
		RetryOverheadMs:        retryOverheadMs,
		PromptTokens:           usage.PromptTokens,
		CompletionTokens:       usage.CompletionTokens,
		CacheTokens:            usage.CacheTokens,
		QuotaUnits:             usage.QuotaUnits,
	}
	if outcome.TotalDurationMs < 0 {
		outcome.TotalDurationMs = 0
	}

	var trace *model.RelayRequestTrace
	if state.tracesEnabled && supported && (retryCount > 0 || relayErr != nil || clientAborted) {
		attemptsJSON, _ := common.Marshal(attempts)
		summaryStatus := finalStatus
		summaryCode := finalErrorCode
		if finalOutcome == GatewayTelemetryOutcomeRecoveredSuccess {
			summaryStatus = firstFailureStatus
			summaryCode = firstFailureCode
		}
		errorCategory := GatewayTelemetryErrorCategory(summaryStatus, summaryCode, clientAborted)
		errorSummary := strings.TrimSpace(fmt.Sprintf("status=%d code=%s category=%s", summaryStatus, summaryCode, errorCategory))
		if len(errorSummary) > GatewayTelemetryMaximumErrorSummaryLength {
			errorSummary = errorSummary[:GatewayTelemetryMaximumErrorSummaryLength]
		}
		fingerprint := fmt.Sprintf("%x", sha256.Sum256([]byte(errorSummary)))
		trace = &model.RelayRequestTrace{
			EventId:          requestID,
			RequestId:        requestID,
			RecordedAt:       finishedAt.UnixMilli(),
			SourceInstance:   state.sourceInstance,
			FinalOutcome:     finalOutcome,
			ErrorFingerprint: fingerprint,
			ErrorSummary:     errorSummary,
			AttemptsJson:     string(attemptsJSON),
		}
	}
	return model.RelayRequestTelemetryRecord{Outcome: outcome, Trace: trace}
}

func gatewayTelemetryFinalOutcome(supported bool, relayErr *types.NewAPIError, attemptCount int, isStream, payloadStarted, clientAborted bool) string {
	if !supported {
		return GatewayTelemetryOutcomeExcluded
	}
	if clientAborted {
		return GatewayTelemetryOutcomeClientAborted
	}
	if relayErr == nil {
		if attemptCount > 1 {
			return GatewayTelemetryOutcomeRecoveredSuccess
		}
		return GatewayTelemetryOutcomeFirstAttemptSuccess
	}
	if isStream && payloadStarted {
		return GatewayTelemetryOutcomeStreamInterrupted
	}
	if attemptCount > 1 {
		return GatewayTelemetryOutcomeTerminalAfterRetry
	}
	return GatewayTelemetryOutcomeTerminalNoRetry
}

func GatewayTelemetryErrorCategory(status int, code string, clientAborted bool) string {
	if clientAborted {
		return "client_aborted"
	}
	if code == "relay_panic" {
		return "panic"
	}
	if status == 0 {
		return "transport"
	}
	if status == 429 {
		return "rate_limit"
	}
	if status >= 500 {
		return "upstream_5xx"
	}
	if status >= 400 {
		return "request_4xx"
	}
	return "none"
}

func gatewayTelemetrySupportedRelayMode(mode int, relayFormat types.RelayFormat) bool {
	if relayFormat == types.RelayFormatOpenAIRealtime || mode == relayconstant.RelayModeRealtime {
		return false
	}
	if relayFormat == types.RelayFormatClaude {
		return true
	}
	switch mode {
	case relayconstant.RelayModeChatCompletions,
		relayconstant.RelayModeCompletions,
		relayconstant.RelayModeEmbeddings,
		relayconstant.RelayModeModerations,
		relayconstant.RelayModeImagesGenerations,
		relayconstant.RelayModeImagesEdits,
		relayconstant.RelayModeEdits,
		relayconstant.RelayModeAudioSpeech,
		relayconstant.RelayModeAudioTranscription,
		relayconstant.RelayModeAudioTranslation,
		relayconstant.RelayModeRerank,
		relayconstant.RelayModeResponses,
		relayconstant.RelayModeResponsesCompact,
		relayconstant.RelayModeGemini:
		return true
	default:
		return false
	}
}

func gatewayTelemetryStateFromContext(c *gin.Context) *gatewayTelemetryState {
	if c == nil {
		return nil
	}
	value, ok := c.Get(gatewayTelemetryContextKey)
	if !ok {
		return nil
	}
	state, _ := value.(*gatewayTelemetryState)
	return state
}

func enqueueGatewayTelemetry(record model.RelayRequestTelemetryRecord) {
	queue := getGatewayTelemetryQueue()
	queue.enqueue(record)
}

func (queue *gatewayTelemetryQueue) enqueue(record model.RelayRequestTelemetryRecord) {
	queue.acceptMu.RLock()
	defer queue.acceptMu.RUnlock()
	if queue.stopped {
		queue.dropped.Add(1)
		return
	}
	select {
	case queue.records <- record:
		queue.enqueued.Add(1)
		queue.lastEnqueueAt.Store(time.Now().UnixMilli())
	default:
		queue.dropped.Add(1)
	}
}

func getGatewayTelemetryQueue() *gatewayTelemetryQueue {
	gatewayTelemetryQueueOnce.Do(func() {
		capacity := common.GetEnvOrDefault("GATEWAY_TELEMETRY_QUEUE_CAPACITY", GatewayTelemetryDefaultQueueCapacity)
		if capacity < 1 {
			capacity = 1
		}
		batchSize := common.GetEnvOrDefault("GATEWAY_TELEMETRY_BATCH_SIZE", GatewayTelemetryDefaultBatchSize)
		if batchSize < 1 {
			batchSize = 1
		}
		if batchSize > capacity {
			batchSize = capacity
		}
		flushMillis := common.GetEnvOrDefault("GATEWAY_TELEMETRY_FLUSH_INTERVAL_MS", GatewayTelemetryDefaultFlushIntervalMillis)
		if flushMillis < 10 {
			flushMillis = 10
		}
		queue := &gatewayTelemetryQueue{
			records:        make(chan model.RelayRequestTelemetryRecord, capacity),
			stop:           make(chan struct{}),
			done:           make(chan struct{}),
			batchSize:      batchSize,
			flushInterval:  time.Duration(flushMillis) * time.Millisecond,
			sourceInstance: gatewayTelemetrySourceInstance(),
		}
		gatewayTelemetryQueuePtr.Store(queue)
		go queue.run()
	})
	return gatewayTelemetryQueuePtr.Load()
}

func (queue *gatewayTelemetryQueue) run() {
	defer close(queue.done)
	ticker := time.NewTicker(queue.flushInterval)
	defer ticker.Stop()
	batch := make([]model.RelayRequestTelemetryRecord, 0, queue.batchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		toWrite := batch
		batch = make([]model.RelayRequestTelemetryRecord, 0, queue.batchSize)
		if err := model.InsertRelayRequestTelemetryBatch(toWrite, queue.batchSize); err != nil {
			queue.failed.Add(int64(len(toWrite)))
			queue.lastErrorAt.Store(time.Now().UnixMilli())
			queue.lastErrorMu.Lock()
			queue.lastError = common.LocalLogPreview(err.Error())
			queue.lastErrorMu.Unlock()
			common.SysError("gateway telemetry batch write failed: " + common.LocalLogPreview(err.Error()))
			queue.publishHealth(false)
			return
		}
		queue.written.Add(int64(len(toWrite)))
		queue.lastWriteAt.Store(time.Now().UnixMilli())
		queue.publishHealth(false)
	}
	for {
		select {
		case record := <-queue.records:
			batch = append(batch, record)
			if len(batch) >= queue.batchSize {
				flush()
			}
		case <-ticker.C:
			flush()
			queue.publishHealth(false)
		case <-queue.stop:
			for {
				select {
				case record := <-queue.records:
					batch = append(batch, record)
					if len(batch) >= queue.batchSize {
						flush()
					}
				default:
					flush()
					queue.publishHealth(true)
					return
				}
			}
		}
	}
}

func ShutdownGatewayTelemetry(ctx context.Context) error {
	queue := gatewayTelemetryQueuePtr.Load()
	if queue == nil {
		return nil
	}
	return queue.shutdown(ctx)
}

func (queue *gatewayTelemetryQueue) shutdown(ctx context.Context) error {
	queue.stopOnce.Do(func() {
		queue.acceptMu.Lock()
		queue.stopped = true
		close(queue.stop)
		queue.acceptMu.Unlock()
	})
	select {
	case <-queue.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func GetGatewayTelemetryHealth() GatewayTelemetryHealth {
	health := GatewayTelemetryHealth{
		SourceInstance: gatewayTelemetrySourceInstance(),
		Enabled:        GatewayTelemetryEnabled(),
		OutcomeEnabled: common.GetEnvOrDefaultBool("GATEWAY_TELEMETRY_OUTCOMES_ENABLED", false),
		TraceEnabled:   common.GetEnvOrDefaultBool("GATEWAY_TELEMETRY_TRACES_ENABLED", false),
		BillingEnabled: GatewayTelemetryBillingEventsEnabled(),
		QueueCapacity:  common.GetEnvOrDefault("GATEWAY_TELEMETRY_QUEUE_CAPACITY", GatewayTelemetryDefaultQueueCapacity),
	}
	queue := gatewayTelemetryQueuePtr.Load()
	if queue == nil {
		return health
	}
	health.QueueCapacity = cap(queue.records)
	health.QueueDepth = len(queue.records)
	health.Enqueued = queue.enqueued.Load()
	health.Written = queue.written.Load()
	health.Dropped = queue.dropped.Load()
	health.Failed = queue.failed.Load()
	health.LastEnqueueAt = queue.lastEnqueueAt.Load()
	health.LastWriteAt = queue.lastWriteAt.Load()
	health.LastErrorAt = queue.lastErrorAt.Load()
	queue.lastErrorMu.RLock()
	health.LastError = queue.lastError
	queue.lastErrorMu.RUnlock()
	return health
}

func gatewayTelemetrySourceInstance() string {
	if source := strings.TrimSpace(common.GetEnvOrDefaultString("GATEWAY_TELEMETRY_SOURCE_INSTANCE", "")); source != "" {
		return source
	}
	if source := strings.TrimSpace(common.NodeName); source != "" {
		return source
	}
	return GatewayTelemetryDefaultSourceInstance
}

func (queue *gatewayTelemetryQueue) publishHealth(force bool) {
	now := time.Now().UnixMilli()
	last := queue.lastHealthPublish.Load()
	if !force && now-last < GatewayTelemetryHealthPublishInterval.Milliseconds() {
		return
	}
	if !queue.lastHealthPublish.CompareAndSwap(last, now) {
		return
	}
	health := GetGatewayTelemetryHealth()
	err := model.UpsertRelayTelemetryWriterHealth(&model.RelayTelemetryWriterHealth{
		SourceInstance: queue.sourceInstance,
		QueueCapacity:  health.QueueCapacity,
		QueueDepth:     health.QueueDepth,
		Enqueued:       health.Enqueued,
		Written:        health.Written,
		Dropped:        health.Dropped,
		Failed:         health.Failed,
		LastEnqueueAt:  health.LastEnqueueAt,
		LastWriteAt:    health.LastWriteAt,
		LastErrorAt:    health.LastErrorAt,
		LastError:      health.LastError,
		UpdatedAt:      now,
	})
	if err != nil {
		queue.lastErrorAt.Store(now)
		queue.lastErrorMu.Lock()
		queue.lastError = common.LocalLogPreview(err.Error())
		queue.lastErrorMu.Unlock()
	}
}
