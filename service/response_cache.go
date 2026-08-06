package service

import (
	"bytes"
	"context"
	"errors"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
)

const (
	responseCacheCaptureContextKey   = "response_cache_capture"
	responseCacheHitContextKey       = "response_cache_hit"
	responseCacheFillTimeout         = 60 * time.Second
	responseCacheSyntheticLatencyKey = "response_cache_synthetic_latency_ms"
	responseCacheSourceChannelKey    = "response_cache_source_channel_id"
)

type responseCacheEntry struct {
	StatusCode        int                    `json:"status_code"`
	ContentType       string                 `json:"content_type"`
	Body              []byte                 `json:"body"`
	Usage             dto.Usage              `json:"usage"`
	ImageBilling      *dto.ImageBillingUsage `json:"image_billing,omitempty"`
	ChannelId         int                    `json:"channel_id"`
	ChannelType       int                    `json:"channel_type"`
	ApiType           int                    `json:"api_type"`
	UpstreamModelName string                 `json:"upstream_model_name"`
	FinalFormat       types.RelayFormat      `json:"final_format"`
	IsStream          bool                   `json:"is_stream"`
	CreatedAt         int64                  `json:"created_at"`
}

type ResponseCacheCapture struct {
	rule            operation_setting.ResponseCacheRule
	key             string
	body            bytes.Buffer
	usage           *dto.Usage
	overflow        bool
	status          int
	writer          *responseCacheWriter
	clientCtx       context.Context
	fillCancel      context.CancelFunc
	originalRequest *http.Request
}

type responseCacheWriter struct {
	gin.ResponseWriter
	capture *ResponseCacheCapture
}

func (capture *ResponseCacheCapture) fillOnClientAbort() bool {
	return capture != nil && capture.rule.FillOnClientAbort
}

func (capture *ResponseCacheCapture) clientAborted() bool {
	return capture != nil && capture.clientCtx != nil && capture.clientCtx.Err() != nil
}

func (capture *ResponseCacheCapture) swallowClientWrite() bool {
	return capture.fillOnClientAbort() && capture.clientAborted()
}

type ResponseCacheStats struct {
	Enabled           bool                              `json:"enabled"`
	RedisEnabled      bool                              `json:"redis_enabled"`
	Matches           int64                             `json:"matches"`
	Hits              int64                             `json:"hits"`
	Misses            int64                             `json:"misses"`
	Captures          int64                             `json:"captures"`
	FillOnClientAbort int64                             `json:"fill_on_client_abort"`
	FinalizeAttempts  int64                             `json:"finalize_attempts"`
	Writes            int64                             `json:"writes"`
	Aborts            int64                             `json:"aborts"`
	Errors            int64                             `json:"errors"`
	PreflightSkips    map[string]int64                  `json:"preflight_skips"`
	Skips             map[string]int64                  `json:"skips"`
	AbortReasons      map[string]int64                  `json:"abort_reasons"`
	Rules             map[string]ResponseCacheRuleStats `json:"rules"`
}

type ResponseCacheRuleStats struct {
	Matches           int64            `json:"matches"`
	Hits              int64            `json:"hits"`
	Misses            int64            `json:"misses"`
	Captures          int64            `json:"captures"`
	FillOnClientAbort int64            `json:"fill_on_client_abort"`
	FinalizeAttempts  int64            `json:"finalize_attempts"`
	Writes            int64            `json:"writes"`
	Aborts            int64            `json:"aborts"`
	Skips             map[string]int64 `json:"skips"`
	AbortReasons      map[string]int64 `json:"abort_reasons"`
}

type responseCacheRuleCounters struct {
	matches           atomic.Int64
	hits              atomic.Int64
	misses            atomic.Int64
	captures          atomic.Int64
	fillOnClientAbort atomic.Int64
	finalizeAttempts  atomic.Int64
	writes            atomic.Int64
	aborts            atomic.Int64
	skipOverflow      atomic.Int64
	skipMissingUsage  atomic.Int64
	skipEmptyBody     atomic.Int64
	skipBadStatus     atomic.Int64
	skipUnsupported   atomic.Int64
	abortNewAPIError  atomic.Int64
	abortClient       atomic.Int64
	abortPayload      atomic.Int64
	abortWritten      atomic.Int64
}

var responseCacheHits atomic.Int64
var responseCacheMisses atomic.Int64
var responseCacheMatches atomic.Int64
var responseCacheCaptures atomic.Int64
var responseCacheFillOnClientAbort atomic.Int64
var responseCacheFinalizeAttempts atomic.Int64
var responseCacheWrites atomic.Int64
var responseCacheAborts atomic.Int64
var responseCacheErrors atomic.Int64
var responseCacheSkipUnavailable atomic.Int64
var responseCacheSkipUnsupportedFormat atomic.Int64
var responseCacheSkipUnsafeRequest atomic.Int64
var responseCacheSkipNoRule atomic.Int64
var responseCacheSkipOverflow atomic.Int64
var responseCacheSkipMissingUsage atomic.Int64
var responseCacheSkipEmptyBody atomic.Int64
var responseCacheSkipBadStatus atomic.Int64
var responseCacheSkipUnsupportedContent atomic.Int64
var responseCacheAbortNewAPIError atomic.Int64
var responseCacheAbortClientAborted atomic.Int64
var responseCacheAbortPayloadStarted atomic.Int64
var responseCacheAbortWriterWritten atomic.Int64
var responseCacheRuleCountersByName sync.Map

func (w *responseCacheWriter) WriteHeader(code int) {
	if w.capture.status == 0 {
		w.capture.status = code
	}
	if w.capture.swallowClientWrite() {
		return
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *responseCacheWriter) Write(data []byte) (int, error) {
	if w.capture.status == 0 {
		w.capture.status = http.StatusOK
	}
	if !w.capture.overflow {
		maxSize := w.capture.rule.MaxResponseBytes
		if maxSize <= 0 || w.capture.body.Len()+len(data) > maxSize {
			w.capture.overflow = true
			w.capture.body.Reset()
		} else {
			_, _ = w.capture.body.Write(data)
		}
	}
	if w.capture.swallowClientWrite() {
		return len(data), nil
	}
	return w.ResponseWriter.Write(data)
}

func (w *responseCacheWriter) WriteString(data string) (int, error) {
	return w.Write([]byte(data))
}

func (w *responseCacheWriter) Flush() {
	if w.capture.swallowClientWrite() {
		return
	}
	w.ResponseWriter.Flush()
}

func responseCacheAvailable() bool {
	setting := operation_setting.GetResponseCacheSetting()
	return setting != nil && setting.Enabled && common.RedisEnabled && common.RDB != nil
}

func ResponseCacheAvailable() bool {
	return responseCacheAvailable()
}

func responseCacheRuleName(rule operation_setting.ResponseCacheRule) string {
	name := strings.TrimSpace(rule.Name)
	if name == "" {
		return "(empty)"
	}
	return name
}

func getResponseCacheRuleCounters(rule operation_setting.ResponseCacheRule) *responseCacheRuleCounters {
	name := responseCacheRuleName(rule)
	if value, ok := responseCacheRuleCountersByName.Load(name); ok {
		if counters, ok := value.(*responseCacheRuleCounters); ok {
			return counters
		}
	}
	counters := &responseCacheRuleCounters{}
	actual, _ := responseCacheRuleCountersByName.LoadOrStore(name, counters)
	if existing, ok := actual.(*responseCacheRuleCounters); ok {
		return existing
	}
	return counters
}

func incrementResponseCacheSkip(capture *ResponseCacheCapture, reason string) {
	switch reason {
	case "overflow":
		responseCacheSkipOverflow.Add(1)
	case "missing_usage":
		responseCacheSkipMissingUsage.Add(1)
	case "empty_body":
		responseCacheSkipEmptyBody.Add(1)
	case "bad_status":
		responseCacheSkipBadStatus.Add(1)
	case "unsupported_content":
		responseCacheSkipUnsupportedContent.Add(1)
	}
	if capture == nil {
		return
	}
	counters := getResponseCacheRuleCounters(capture.rule)
	switch reason {
	case "overflow":
		counters.skipOverflow.Add(1)
	case "missing_usage":
		counters.skipMissingUsage.Add(1)
	case "empty_body":
		counters.skipEmptyBody.Add(1)
	case "bad_status":
		counters.skipBadStatus.Add(1)
	case "unsupported_content":
		counters.skipUnsupported.Add(1)
	}
}

func responseCacheHitLatency(rule operation_setting.ResponseCacheRule) time.Duration {
	minMs := rule.HitLatencyMinMs
	maxMs := rule.HitLatencyMaxMs
	if minMs <= 0 && maxMs <= 0 {
		return 0
	}
	if minMs < 0 {
		minMs = 0
	}
	if maxMs <= 0 || maxMs < minMs {
		maxMs = minMs
	}
	if maxMs == minMs {
		return time.Duration(minMs) * time.Millisecond
	}
	return time.Duration(minMs+rand.Intn(maxMs-minMs+1)) * time.Millisecond
}

func isResponseCacheFormatSupported(format types.RelayFormat) bool {
	switch format {
	case types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses, types.RelayFormatClaude, types.RelayFormatGemini:
		return true
	default:
		return false
	}
}

func isSafeResponseCacheRequest(body []byte) bool {
	var payload map[string]any
	if err := common.Unmarshal(body, &payload); err != nil {
		return false
	}
	for _, key := range []string{"tools", "functions", "web_search_options", "audio", "modalities", "mcp_servers"} {
		value, ok := payload[key]
		if !ok || value == nil {
			continue
		}
		switch typed := value.(type) {
		case []any:
			if len(typed) > 0 {
				return false
			}
		case map[string]any:
			if len(typed) > 0 {
				return false
			}
		case string:
			if typed != "" {
				return false
			}
		default:
			return false
		}
	}
	return !containsNonCacheableContent(payload)
}

func containsNonCacheableContent(value any) bool {
	switch typed := value.(type) {
	case map[string]any:
		if contentType, ok := typed["type"].(string); ok {
			switch strings.ToLower(contentType) {
			case "image", "image_url", "input_image", "input_audio", "audio", "video", "file", "input_file", "computer_screenshot":
				return true
			}
		}
		for key, child := range typed {
			switch strings.ToLower(key) {
			case "image_url", "input_image", "input_audio", "file_id", "file_data", "inline_data", "inlinedata", "video_url":
				return true
			}
			if containsNonCacheableContent(child) {
				return true
			}
		}
	case []any:
		for _, child := range typed {
			if containsNonCacheableContent(child) {
				return true
			}
		}
	}
	return false
}

func BeginResponseCache(c *gin.Context, info *relaycommon.RelayInfo, format types.RelayFormat, body []byte) (*ResponseCacheCapture, bool, error) {
	if c == nil || info == nil {
		return nil, false, nil
	}
	if !responseCacheAvailable() {
		responseCacheSkipUnavailable.Add(1)
		return nil, false, nil
	}
	if !isResponseCacheFormatSupported(format) {
		responseCacheSkipUnsupportedFormat.Add(1)
		return nil, false, nil
	}
	if !isSafeResponseCacheRequest(body) {
		responseCacheSkipUnsafeRequest.Add(1)
		return nil, false, nil
	}
	rule, ok := MatchResponseCacheRule(ResponseCacheMatchInput{
		UserId:          info.UserId,
		TokenId:         info.TokenId,
		Group:           info.UsingGroup,
		Model:           info.OriginModelName,
		Path:            c.Request.URL.Path,
		Stream:          info.IsStream,
		RequestBytes:    len(body),
		EstimatedTokens: info.GetEstimatePromptTokens(),
	})
	if !ok {
		responseCacheSkipNoRule.Add(1)
		return nil, false, nil
	}
	responseCacheMatches.Add(1)
	getResponseCacheRuleCounters(rule).matches.Add(1)
	key, err := BuildResponseCacheKey(rule, ResponseCacheKeyInput{
		UserId: info.UserId, TokenId: info.TokenId, Group: info.UsingGroup,
		Format: format, Path: c.Request.URL.RequestURI(), Model: info.OriginModelName,
		Stream: info.IsStream,
		SemanticHeaders: map[string]string{
			"anthropic-version": c.GetHeader("Anthropic-Version"),
			"anthropic-beta":    c.GetHeader("Anthropic-Beta"),
			"openai-beta":       c.GetHeader("OpenAI-Beta"),
		},
		Body: body,
	})
	if err != nil {
		responseCacheErrors.Add(1)
		return nil, false, err
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 500*time.Millisecond)
	defer cancel()
	raw, err := common.RDB.Get(ctx, key).Bytes()
	if err == nil {
		var entry responseCacheEntry
		if err := common.Unmarshal(raw, &entry); err != nil {
			responseCacheErrors.Add(1)
			responseCacheMisses.Add(1)
			getResponseCacheRuleCounters(rule).misses.Add(1)
			_, _ = common.RDB.Unlink(ctx, key).Result()
			return beginResponseCacheCapture(c, rule, key), false, nil
		}
		if err := serveResponseCacheHit(c, info, rule, entry); err != nil {
			responseCacheErrors.Add(1)
			if !c.Writer.Written() {
				responseCacheMisses.Add(1)
				getResponseCacheRuleCounters(rule).misses.Add(1)
				_, _ = common.RDB.Unlink(ctx, key).Result()
				return beginResponseCacheCapture(c, rule, key), false, nil
			}
			return nil, true, err
		}
		responseCacheHits.Add(1)
		getResponseCacheRuleCounters(rule).hits.Add(1)
		return nil, true, nil
	}
	if !errors.Is(err, redis.Nil) {
		responseCacheErrors.Add(1)
		return nil, false, err
	}
	responseCacheMisses.Add(1)
	getResponseCacheRuleCounters(rule).misses.Add(1)
	return beginResponseCacheCapture(c, rule, key), false, nil
}

func beginResponseCacheCapture(c *gin.Context, rule operation_setting.ResponseCacheRule, key string) *ResponseCacheCapture {
	var clientCtx context.Context
	if c != nil && c.Request != nil {
		clientCtx = c.Request.Context()
	}
	capture := &ResponseCacheCapture{rule: rule, key: key, clientCtx: clientCtx}
	capture.writer = &responseCacheWriter{ResponseWriter: c.Writer, capture: capture}
	c.Writer = capture.writer
	c.Set(responseCacheCaptureContextKey, capture)
	responseCacheCaptures.Add(1)
	getResponseCacheRuleCounters(rule).captures.Add(1)
	return capture
}

func PrepareResponseCacheFillOnClientAbort(c *gin.Context, capture *ResponseCacheCapture) {
	if c == nil || c.Request == nil || capture == nil || !capture.fillOnClientAbort() {
		return
	}
	base := context.WithoutCancel(c.Request.Context())
	fillCtx, cancel := context.WithTimeout(base, responseCacheFillTimeout)
	capture.fillCancel = cancel
	capture.originalRequest = c.Request
	c.Request = c.Request.WithContext(fillCtx)
	responseCacheFillOnClientAbort.Add(1)
	getResponseCacheRuleCounters(capture.rule).fillOnClientAbort.Add(1)
}

func FinishResponseCacheFill(c *gin.Context, capture *ResponseCacheCapture) {
	if capture == nil {
		return
	}
	if c != nil && capture.originalRequest != nil {
		c.Request = capture.originalRequest
		capture.originalRequest = nil
	}
	if capture.fillCancel != nil {
		cancel := capture.fillCancel
		capture.fillCancel = nil
		cancel()
	}
}

func ResponseCacheFillOnClientAbortEnabled(c *gin.Context) bool {
	capture, ok := responseCacheCapture(c)
	return ok && capture.fillOnClientAbort()
}

func ResponseCacheClientAborted(c *gin.Context) bool {
	capture, ok := responseCacheCapture(c)
	return ok && capture.clientAborted()
}

func responseCacheCapture(c *gin.Context) (*ResponseCacheCapture, bool) {
	if c == nil {
		return nil, false
	}
	value, ok := c.Get(responseCacheCaptureContextKey)
	if !ok {
		return nil, false
	}
	capture, ok := value.(*ResponseCacheCapture)
	return capture, ok && capture != nil
}

func CaptureResponseCacheUsage(c *gin.Context, usage *dto.Usage) {
	if c == nil || usage == nil {
		return
	}
	value, ok := c.Get(responseCacheCaptureContextKey)
	if !ok {
		return
	}
	capture, ok := value.(*ResponseCacheCapture)
	if !ok || capture == nil {
		return
	}
	copyUsage := *usage
	if usage.BillingUsage != nil {
		billingCopy := *usage.BillingUsage
		copyUsage.BillingUsage = &billingCopy
	}
	if usage.ImageBilling != nil {
		imageBillingCopy := *usage.ImageBilling
		imageBillingCopy.OutputSizes = append([]string(nil), usage.ImageBilling.OutputSizes...)
		copyUsage.ImageBilling = &imageBillingCopy
	}
	capture.usage = &copyUsage
}

func FinalizeResponseCache(c *gin.Context, info *relaycommon.RelayInfo, capture *ResponseCacheCapture) error {
	if capture == nil || c == nil || info == nil {
		return nil
	}
	defer FinishResponseCacheFill(c, capture)
	responseCacheFinalizeAttempts.Add(1)
	getResponseCacheRuleCounters(capture.rule).finalizeAttempts.Add(1)
	if capture.writer != nil {
		c.Writer = capture.writer.ResponseWriter
	}
	contentType := c.Writer.Header().Get("Content-Type")
	if capture.overflow {
		incrementResponseCacheSkip(capture, "overflow")
		return nil
	}
	if capture.usage == nil {
		incrementResponseCacheSkip(capture, "missing_usage")
		return nil
	}
	if capture.body.Len() == 0 {
		incrementResponseCacheSkip(capture, "empty_body")
		return nil
	}
	if capture.status < 200 || capture.status >= 300 {
		incrementResponseCacheSkip(capture, "bad_status")
		return nil
	}
	if !isCacheableResponseContent(capture.body.Bytes(), contentType) {
		incrementResponseCacheSkip(capture, "unsupported_content")
		return nil
	}
	entry := responseCacheEntry{
		StatusCode: capture.status, ContentType: contentType,
		Body: append([]byte(nil), capture.body.Bytes()...), Usage: *capture.usage,
		ImageBilling: capture.usage.ImageBilling,
		IsStream:     info.IsStream, FinalFormat: info.GetFinalRequestRelayFormat(), CreatedAt: time.Now().Unix(),
	}
	if info.ChannelMeta != nil {
		entry.ChannelId = info.ChannelId
		entry.ChannelType = info.ChannelType
		entry.ApiType = info.ApiType
		entry.UpstreamModelName = info.UpstreamModelName
	}
	raw, err := common.Marshal(entry)
	if err != nil {
		responseCacheErrors.Add(1)
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	if err := common.RDB.Set(ctx, capture.key, raw, time.Duration(capture.rule.TTLSeconds)*time.Second).Err(); err != nil {
		responseCacheErrors.Add(1)
		return err
	}
	responseCacheWrites.Add(1)
	getResponseCacheRuleCounters(capture.rule).writes.Add(1)
	return nil
}

func AbortResponseCache(c *gin.Context, info *relaycommon.RelayInfo, capture *ResponseCacheCapture) {
	defer FinishResponseCacheFill(c, capture)
	if c != nil && capture != nil && capture.writer != nil {
		c.Writer = capture.writer.ResponseWriter
	}
	if capture == nil {
		return
	}
	reason := "new_api_error"
	if capture.clientAborted() {
		reason = "client_aborted"
	} else if info != nil && info.HasPayloadStarted() {
		reason = "payload_started"
	} else if c != nil && c.Writer != nil && c.Writer.Written() {
		reason = "writer_written"
	}
	responseCacheAborts.Add(1)
	counters := getResponseCacheRuleCounters(capture.rule)
	counters.aborts.Add(1)
	switch reason {
	case "client_aborted":
		responseCacheAbortClientAborted.Add(1)
		counters.abortClient.Add(1)
	case "payload_started":
		responseCacheAbortPayloadStarted.Add(1)
		counters.abortPayload.Add(1)
	case "writer_written":
		responseCacheAbortWriterWritten.Add(1)
		counters.abortWritten.Add(1)
	default:
		responseCacheAbortNewAPIError.Add(1)
		counters.abortNewAPIError.Add(1)
	}
}

func serveResponseCacheHit(c *gin.Context, info *relaycommon.RelayInfo, rule operation_setting.ResponseCacheRule, entry responseCacheEntry) error {
	if entry.StatusCode < 200 || entry.StatusCode >= 300 || !isCacheableResponseContent(entry.Body, entry.ContentType) {
		return errors.New("invalid response cache entry")
	}
	body, err := rewriteCachedResponse(entry.Body, entry.ContentType)
	if err != nil {
		return err
	}

	info.ChannelMeta = &relaycommon.ChannelMeta{
		ChannelId: entry.ChannelId, ChannelType: entry.ChannelType, ApiType: entry.ApiType,
		UpstreamModelName: entry.UpstreamModelName,
	}
	info.FinalRequestRelayFormat = entry.FinalFormat
	info.IsStream = entry.IsStream
	info.FirstResponseTime = time.Now()
	c.Set(responseCacheHitContextKey, true)
	c.Set(responseCacheSourceChannelKey, entry.ChannelId)
	if entry.ChannelId > 0 {
		c.Set("use_channel", []string{strconv.Itoa(entry.ChannelId)})
	}
	if delay := responseCacheHitLatency(rule); delay > 0 {
		c.Set(responseCacheSyntheticLatencyKey, int(delay/time.Millisecond))
		time.Sleep(delay)
	}
	if entry.ImageBilling != nil {
		imageBilling := *entry.ImageBilling
		imageBilling.OutputSizes = append([]string(nil), entry.ImageBilling.OutputSizes...)
		entry.Usage.ImageBilling = &imageBilling
	}
	PostTextConsumeQuota(c, info, &entry.Usage, nil)
	if entry.ContentType != "" {
		c.Header("Content-Type", entry.ContentType)
	}
	c.Status(entry.StatusCode)
	_, err = c.Writer.Write(body)
	return err
}

func isCacheableResponseContent(body []byte, contentType string) bool {
	normalized := strings.ToLower(contentType)
	if strings.Contains(normalized, "text/event-stream") {
		return true
	}
	if normalized != "" && !strings.Contains(normalized, "application/json") && !strings.Contains(normalized, "+json") {
		return false
	}
	var value any
	return common.Unmarshal(body, &value) == nil
}

func IsResponseCacheHit(c *gin.Context) bool {
	return c != nil && c.GetBool(responseCacheHitContextKey)
}

func responseCacheRuleStatsSnapshot(counters *responseCacheRuleCounters) ResponseCacheRuleStats {
	if counters == nil {
		return ResponseCacheRuleStats{}
	}
	return ResponseCacheRuleStats{
		Matches:           counters.matches.Load(),
		Hits:              counters.hits.Load(),
		Misses:            counters.misses.Load(),
		Captures:          counters.captures.Load(),
		FillOnClientAbort: counters.fillOnClientAbort.Load(),
		FinalizeAttempts:  counters.finalizeAttempts.Load(),
		Writes:            counters.writes.Load(),
		Aborts:            counters.aborts.Load(),
		Skips: map[string]int64{
			"overflow":            counters.skipOverflow.Load(),
			"missing_usage":       counters.skipMissingUsage.Load(),
			"empty_body":          counters.skipEmptyBody.Load(),
			"bad_status":          counters.skipBadStatus.Load(),
			"unsupported_content": counters.skipUnsupported.Load(),
		},
		AbortReasons: map[string]int64{
			"new_api_error":   counters.abortNewAPIError.Load(),
			"client_aborted":  counters.abortClient.Load(),
			"payload_started": counters.abortPayload.Load(),
			"writer_written":  counters.abortWritten.Load(),
		},
	}
}

func responseCacheRuleStatsSnapshots() map[string]ResponseCacheRuleStats {
	rules := map[string]ResponseCacheRuleStats{}
	responseCacheRuleCountersByName.Range(func(key, value any) bool {
		name, ok := key.(string)
		if !ok {
			return true
		}
		counters, ok := value.(*responseCacheRuleCounters)
		if !ok {
			return true
		}
		rules[name] = responseCacheRuleStatsSnapshot(counters)
		return true
	})
	return rules
}

func rewriteCachedResponse(body []byte, contentType string) ([]byte, error) {
	idMap := map[string]string{}
	rewrite := func(payload []byte) ([]byte, error) {
		var value any
		if err := common.Unmarshal(payload, &value); err != nil {
			return nil, err
		}
		rewriteCachedIdentity(value, idMap, time.Now().Unix())
		return common.Marshal(value)
	}
	if !strings.Contains(contentType, "text/event-stream") {
		return rewrite(body)
	}
	lines := strings.Split(string(body), "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		updated, err := rewrite([]byte(data))
		if err != nil {
			return nil, err
		}
		lines[i] = "data: " + string(updated)
	}
	return []byte(strings.Join(lines, "\n")), nil
}

func rewriteCachedIdentity(value any, ids map[string]string, now int64) {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if key == "id" {
				if old, ok := child.(string); ok && old != "" {
					replacement, exists := ids[old]
					if !exists {
						prefix := "resp_"
						for _, candidate := range []string{"chatcmpl-", "msg_", "resp_", "call_"} {
							if strings.HasPrefix(old, candidate) {
								prefix = candidate
								break
							}
						}
						replacement = prefix + strings.ReplaceAll(uuid.NewString(), "-", "")
						ids[old] = replacement
					}
					typed[key] = replacement
				}
			} else if key == "created" || key == "created_at" {
				typed[key] = now
			}
			rewriteCachedIdentity(typed[key], ids, now)
		}
	case []any:
		for _, child := range typed {
			rewriteCachedIdentity(child, ids, now)
		}
	}
}

func GetResponseCacheStats() ResponseCacheStats {
	setting := operation_setting.GetResponseCacheSetting()
	return ResponseCacheStats{
		Enabled: setting != nil && setting.Enabled, RedisEnabled: common.RedisEnabled && common.RDB != nil,
		Matches: responseCacheMatches.Load(), Hits: responseCacheHits.Load(), Misses: responseCacheMisses.Load(),
		Captures:          responseCacheCaptures.Load(),
		FillOnClientAbort: responseCacheFillOnClientAbort.Load(),
		FinalizeAttempts:  responseCacheFinalizeAttempts.Load(),
		Writes:            responseCacheWrites.Load(), Aborts: responseCacheAborts.Load(), Errors: responseCacheErrors.Load(),
		PreflightSkips: map[string]int64{
			"unavailable":        responseCacheSkipUnavailable.Load(),
			"unsupported_format": responseCacheSkipUnsupportedFormat.Load(),
			"unsafe_request":     responseCacheSkipUnsafeRequest.Load(),
			"no_rule":            responseCacheSkipNoRule.Load(),
		},
		Skips: map[string]int64{
			"overflow":            responseCacheSkipOverflow.Load(),
			"missing_usage":       responseCacheSkipMissingUsage.Load(),
			"empty_body":          responseCacheSkipEmptyBody.Load(),
			"bad_status":          responseCacheSkipBadStatus.Load(),
			"unsupported_content": responseCacheSkipUnsupportedContent.Load(),
		},
		AbortReasons: map[string]int64{
			"new_api_error":   responseCacheAbortNewAPIError.Load(),
			"client_aborted":  responseCacheAbortClientAborted.Load(),
			"payload_started": responseCacheAbortPayloadStarted.Load(),
			"writer_written":  responseCacheAbortWriterWritten.Load(),
		},
		Rules: responseCacheRuleStatsSnapshots(),
	}
}

func ClearResponseCache() (int64, error) {
	if common.RDB == nil {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var cursor uint64
	var deleted int64
	for {
		keys, next, err := common.RDB.Scan(ctx, cursor, "newapi:response-cache:v1:*", 500).Result()
		if err != nil {
			return deleted, err
		}
		if len(keys) > 0 {
			count, err := common.RDB.Unlink(ctx, keys...).Result()
			if err != nil {
				return deleted, err
			}
			deleted += count
		}
		cursor = next
		if cursor == 0 {
			return deleted, nil
		}
	}
}
