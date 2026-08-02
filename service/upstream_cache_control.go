package service

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

const (
	upstreamCacheControlContextKey = "upstream_cache_control"
	upstreamCacheControlStateKey   = "upstream_cache_control_state"
	upstreamCacheControlWriterKey  = "upstream_cache_control_writer"
	upstreamCacheControlBypassKey  = "upstream_cache_control_response_bypass"
)

type upstreamCacheControlState struct {
	Fingerprints map[string]string
	Applied      bool
}

type upstreamCacheControlMeta struct {
	RuleName                    string `json:"rule_name"`
	Mode                        string `json:"mode"`
	InjectedTokens              int    `json:"injected_tokens"`
	UpstreamPromptTokens        int    `json:"upstream_prompt_tokens,omitempty"`
	UpstreamCacheReadTokens     int    `json:"upstream_cache_read_tokens,omitempty"`
	UpstreamCacheCreationTokens int    `json:"upstream_cache_creation_tokens,omitempty"`
	UsageCaptured               bool   `json:"-"`
}

type upstreamCacheControlResponseWriter struct {
	gin.ResponseWriter
	context *gin.Context
}

func (w *upstreamCacheControlResponseWriter) Write(data []byte) (int, error) {
	if w.context != nil && !w.context.GetBool(upstreamCacheControlBypassKey) {
		data = AdjustUpstreamCacheControlResponseData(w.context, data)
	}
	return w.ResponseWriter.Write(data)
}

func (w *upstreamCacheControlResponseWriter) WriteString(data string) (int, error) {
	if w.context != nil && !w.context.GetBool(upstreamCacheControlBypassKey) {
		data = string(AdjustUpstreamCacheControlResponseData(w.context, []byte(data)))
	}
	return w.ResponseWriter.WriteString(data)
}

type UpstreamCacheControlStats struct {
	Enabled             bool  `json:"enabled"`
	SecretReady         bool  `json:"secret_ready"`
	Applied             int64 `json:"applied"`
	InjectedTokens      int64 `json:"injected_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
	Errors              int64 `json:"errors"`
}

var upstreamCacheControlApplied atomic.Int64
var upstreamCacheControlTokens atomic.Int64
var upstreamCacheControlCacheReadTokens atomic.Int64
var upstreamCacheControlCacheCreationTokens atomic.Int64
var upstreamCacheControlErrors atomic.Int64

func ApplyUpstreamCacheControlJSON(c *gin.Context, info *relaycommon.RelayInfo, body []byte) []byte {
	setting := operation_setting.GetUpstreamCacheControlSetting()
	if setting == nil || !setting.Enabled || c == nil || info == nil || info.ChannelMeta == nil {
		return body
	}
	isStream := info.IsStream
	if _, exists := c.Get(string(constant.ContextKeyIsStream)); exists {
		isStream = common.GetContextKeyBool(c, constant.ContextKeyIsStream)
	}
	rule, ok := MatchUpstreamCacheControlRule(UpstreamCacheControlMatchInput{
		UserId: info.UserId, TokenId: info.TokenId, Group: info.UsingGroup,
		ChannelId: info.ChannelId, ChannelType: info.ChannelType,
		Model: info.OriginModelName, UpstreamModel: info.UpstreamModelName, Path: c.Request.URL.Path,
		Stream: isStream, RequestBytes: len(body), EstimatedTokens: info.GetEstimatePromptTokens(),
	})
	if !ok {
		return body
	}
	if strings.TrimSpace(common.SessionSecret) == "" {
		upstreamCacheControlErrors.Add(1)
		return body
	}

	state := upstreamCacheControlState{Fingerprints: make(map[string]string)}
	if value, exists := c.Get(upstreamCacheControlStateKey); exists {
		if previous, valid := value.(upstreamCacheControlState); valid {
			state = previous
			if state.Fingerprints == nil {
				state.Fingerprints = make(map[string]string)
			}
		}
	}
	ruleStateKey := rule.Name + "|" + strings.ToLower(strings.TrimSpace(rule.Mode))
	fingerprint, decided := state.Fingerprints[ruleStateKey]
	sampled := decided && fingerprint != ""
	if !decided {
		fingerprint, sampled = buildPromptFingerprint(c, info, rule, time.Now())
		state.Fingerprints[ruleStateKey] = fingerprint
		c.Set(upstreamCacheControlStateKey, state)
	}
	if !sampled {
		return body
	}
	updated, applied, err := applyPromptFingerprintJSON(info.GetFinalRequestRelayFormat(), body, fingerprint)
	if err != nil {
		upstreamCacheControlErrors.Add(1)
		return body
	}
	if !applied {
		return body
	}
	tokens := rule.UsageOffsetTokens
	if tokens <= 0 {
		tokens = CountTextToken(fingerprint, info.OriginModelName)
	}
	if tokens <= 0 {
		tokens = 1
	}
	if !state.Applied {
		upstreamCacheControlApplied.Add(1)
		upstreamCacheControlTokens.Add(int64(tokens))
		state.Applied = true
		c.Set(upstreamCacheControlStateKey, state)
	}
	c.Set(upstreamCacheControlContextKey, upstreamCacheControlMeta{RuleName: rule.Name, Mode: rule.Mode, InjectedTokens: tokens})
	ensureUpstreamCacheControlResponseWriter(c)
	return updated
}

func ensureUpstreamCacheControlResponseWriter(c *gin.Context) {
	if c == nil || c.Writer == nil || c.GetBool(upstreamCacheControlWriterKey) {
		return
	}
	c.Writer = &upstreamCacheControlResponseWriter{ResponseWriter: c.Writer, context: c}
	c.Set(upstreamCacheControlWriterKey, true)
}

func ResetUpstreamCacheControlAttempt(c *gin.Context) {
	if c != nil {
		c.Set(upstreamCacheControlContextKey, nil)
	}
}

func buildPromptFingerprint(c *gin.Context, info *relaycommon.RelayInfo, rule operation_setting.UpstreamCacheControlRule, now time.Time) (string, bool) {
	mode := strings.ToLower(strings.TrimSpace(rule.Mode))
	scope := strconv.Itoa(info.UserId)
	switch mode {
	case "session_stable":
		header := strings.TrimSpace(rule.SessionHeader)
		if header == "" {
			header = "X-Session-ID"
		}
		session := strings.TrimSpace(c.GetHeader(header))
		if session == "" {
			return "", false
		}
		scope += "|" + session
	case "time_bucket":
		bucket := rule.BucketSeconds
		if bucket <= 0 {
			bucket = 600
		}
		scope += "|" + strconv.FormatInt(now.Unix()/int64(bucket), 10)
	case "per_request":
		scope += "|" + info.RequestId
	case "user_stable":
	default:
		return "", false
	}

	secret := []byte(common.SessionSecret)
	sampleMac := hmac.New(sha256.New, secret)
	_, _ = sampleMac.Write([]byte("sample|" + rule.Name + "|" + info.RequestId + "|" + scope))
	sample := int(sampleMac.Sum(nil)[0]) * 100 / 256
	percent := rule.SamplePercent
	if percent > 100 {
		percent = 100
	}
	if sample >= percent {
		return "", false
	}

	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(fmt.Sprintf("prompt-fingerprint|%s|%s|%s", rule.Name, mode, scope)))
	digest := mac.Sum(nil)
	var fingerprint strings.Builder
	for bit := 0; bit < 16; bit++ {
		if digest[bit/8]&(1<<uint(bit%8)) == 0 {
			fingerprint.WriteRune('\u200b')
		} else {
			fingerprint.WriteRune('\u200c')
		}
	}
	return fingerprint.String(), true
}

func AdjustUpstreamCacheControlBillingUsage(c *gin.Context, usage *dto.Usage) *dto.Usage {
	if c == nil || usage == nil {
		return usage
	}
	value, ok := c.Get(upstreamCacheControlContextKey)
	if !ok {
		return usage
	}
	meta, ok := value.(upstreamCacheControlMeta)
	if !ok || meta.InjectedTokens <= 0 {
		return usage
	}
	adjusted := *usage
	adjusted.PromptTokens = max(0, adjusted.PromptTokens-meta.InjectedTokens)
	adjusted.InputTokens = max(0, adjusted.InputTokens-meta.InjectedTokens)
	adjusted.TotalTokens = adjusted.PromptTokens + adjusted.CompletionTokens
	return &adjusted
}

// AdjustUpstreamCacheControlResponseJSON removes platform-injected prompt tokens
// from customer-visible usage without mutating the raw usage used for auditing.
func AdjustUpstreamCacheControlResponseJSON(c *gin.Context, body []byte) []byte {
	meta, ok := getUpstreamCacheControlMeta(c)
	if !ok || meta.InjectedTokens <= 0 || len(body) == 0 {
		return body
	}

	var payload any
	if err := common.Unmarshal(body, &payload); err != nil {
		return body
	}
	if !adjustCustomerVisibleUsage(payload, meta.InjectedTokens) {
		return body
	}
	adjusted, err := common.Marshal(payload)
	if err != nil {
		upstreamCacheControlErrors.Add(1)
		return body
	}
	return adjusted
}

// AdjustUpstreamCacheControlResponseData handles either a JSON response body or
// complete SSE data lines while preserving event framing and streaming writes.
func AdjustUpstreamCacheControlResponseData(c *gin.Context, body []byte) []byte {
	adjusted := AdjustUpstreamCacheControlResponseJSON(c, body)
	if !bytes.Equal(adjusted, body) || !bytes.Contains(body, []byte("data:")) {
		return adjusted
	}

	lines := strings.SplitAfter(string(body), "\n")
	changed := false
	for i, line := range lines {
		ending := ""
		content := line
		if strings.HasSuffix(content, "\n") {
			ending = "\n"
			content = strings.TrimSuffix(content, "\n")
		}
		if strings.HasSuffix(content, "\r") {
			ending = "\r" + ending
			content = strings.TrimSuffix(content, "\r")
		}
		if !strings.HasPrefix(content, "data:") {
			continue
		}
		payloadStart := len("data:")
		for payloadStart < len(content) && (content[payloadStart] == ' ' || content[payloadStart] == '\t') {
			payloadStart++
		}
		payload := []byte(content[payloadStart:])
		updated := AdjustUpstreamCacheControlResponseJSON(c, payload)
		if bytes.Equal(updated, payload) {
			continue
		}
		lines[i] = content[:payloadStart] + string(updated) + ending
		changed = true
	}
	if !changed {
		return body
	}
	return []byte(strings.Join(lines, ""))
}

func getUpstreamCacheControlMeta(c *gin.Context) (upstreamCacheControlMeta, bool) {
	if c == nil {
		return upstreamCacheControlMeta{}, false
	}
	value, ok := c.Get(upstreamCacheControlContextKey)
	if !ok {
		return upstreamCacheControlMeta{}, false
	}
	meta, ok := value.(upstreamCacheControlMeta)
	return meta, ok
}

func adjustCustomerVisibleUsage(value any, injectedTokens int) bool {
	changed := false
	switch node := value.(type) {
	case map[string]any:
		for key, child := range node {
			switch key {
			case "usage":
				if usage, ok := child.(map[string]any); ok {
					changed = adjustStandardUsageMap(usage, injectedTokens) || changed
				}
			case "usageMetadata", "usage_metadata":
				if usage, ok := child.(map[string]any); ok {
					changed = adjustGeminiUsageMap(usage, injectedTokens) || changed
				}
			}
			changed = adjustCustomerVisibleUsage(child, injectedTokens) || changed
		}
	case []any:
		for _, child := range node {
			changed = adjustCustomerVisibleUsage(child, injectedTokens) || changed
		}
	}
	return changed
}

func adjustStandardUsageMap(usage map[string]any, injectedTokens int) bool {
	promptReduction := decrementUsageNumber(usage, "prompt_tokens", injectedTokens)
	inputReduction := decrementUsageNumber(usage, "input_tokens", injectedTokens)
	reduction := max(promptReduction, inputReduction)
	if reduction > 0 {
		decrementUsageNumber(usage, "total_tokens", reduction)
		decrementUsageTextDetails(usage, "prompt_tokens_details", reduction)
		decrementUsageTextDetails(usage, "input_tokens_details", reduction)
	}
	return reduction > 0
}

func adjustGeminiUsageMap(usage map[string]any, injectedTokens int) bool {
	reduction := decrementUsageNumber(usage, "promptTokenCount", injectedTokens)
	if reduction == 0 {
		return false
	}
	decrementUsageNumber(usage, "totalTokenCount", reduction)
	if details, ok := usage["promptTokensDetails"].([]any); ok {
		decrementGeminiTextDetails(details, reduction)
	}
	return true
}

func decrementUsageTextDetails(usage map[string]any, key string, reduction int) {
	details, ok := usage[key].(map[string]any)
	if !ok {
		return
	}
	decrementUsageNumber(details, "text_tokens", reduction)
}

func decrementGeminiTextDetails(details []any, reduction int) {
	remaining := reduction
	for _, item := range details {
		detail, ok := item.(map[string]any)
		if !ok || !strings.EqualFold(common.Interface2String(detail["modality"]), "TEXT") {
			continue
		}
		remaining -= decrementUsageNumber(detail, "tokenCount", remaining)
		if remaining <= 0 {
			return
		}
	}
}

func decrementUsageNumber(values map[string]any, key string, reduction int) int {
	if reduction <= 0 {
		return 0
	}
	value, exists := values[key]
	if !exists {
		return 0
	}
	current, ok := jsonUsageInt(value)
	if !ok || current <= 0 {
		return 0
	}
	deducted := min(current, reduction)
	values[key] = current - deducted
	return deducted
}

func jsonUsageInt(value any) (int, bool) {
	switch number := value.(type) {
	case float64:
		return int(number), number >= 0 && number == float64(int(number))
	case float32:
		return int(number), number >= 0 && number == float32(int(number))
	case int:
		return number, number >= 0
	case int64:
		return int(number), number >= 0
	case int32:
		return int(number), number >= 0
	default:
		return 0, false
	}
}

func CaptureUpstreamCacheControlRawUsage(c *gin.Context, usage *dto.Usage) {
	if c == nil || usage == nil {
		return
	}
	value, ok := c.Get(upstreamCacheControlContextKey)
	if !ok {
		return
	}
	meta, ok := value.(upstreamCacheControlMeta)
	if !ok || meta.UsageCaptured {
		return
	}
	cacheRead := max(usage.PromptCacheHitTokens, usage.PromptTokensDetails.CachedTokens)
	cacheCreation := usage.PromptTokensDetails.CacheCreationTokensTotal()
	if usage.InputTokensDetails != nil {
		cacheRead = max(cacheRead, usage.InputTokensDetails.CachedTokens)
		cacheCreation = max(cacheCreation, usage.InputTokensDetails.CacheCreationTokensTotal())
	}
	cacheCreation = max(cacheCreation, usage.ClaudeCacheCreation5mTokens+usage.ClaudeCacheCreation1hTokens)
	meta.UpstreamPromptTokens = usage.PromptTokens
	meta.UpstreamCacheReadTokens = cacheRead
	meta.UpstreamCacheCreationTokens = cacheCreation
	meta.UsageCaptured = true
	c.Set(upstreamCacheControlContextKey, meta)
	upstreamCacheControlCacheReadTokens.Add(int64(cacheRead))
	upstreamCacheControlCacheCreationTokens.Add(int64(cacheCreation))
}

func AppendUpstreamCacheControlAdminInfo(c *gin.Context, adminInfo map[string]interface{}) {
	if c == nil || adminInfo == nil {
		return
	}
	value, ok := c.Get(upstreamCacheControlContextKey)
	if !ok {
		return
	}
	meta, ok := value.(upstreamCacheControlMeta)
	if ok {
		adminInfo["upstream_cache_control"] = meta
	}
}

func AppendResponseCacheAdminInfo(c *gin.Context, adminInfo map[string]interface{}) {
	if IsResponseCacheHit(c) && adminInfo != nil {
		info := map[string]any{
			"hit":              true,
			"upstream_request": false,
		}
		if sourceChannelId := c.GetInt(responseCacheSourceChannelKey); sourceChannelId > 0 {
			info["source_channel"] = sourceChannelId
		}
		if latencyMs := c.GetInt(responseCacheSyntheticLatencyKey); latencyMs > 0 {
			info["synthetic_latency_ms"] = latencyMs
		}
		adminInfo["response_cache"] = info
	}
}

func GetUpstreamCacheControlStats() UpstreamCacheControlStats {
	setting := operation_setting.GetUpstreamCacheControlSetting()
	return UpstreamCacheControlStats{
		Enabled:             setting != nil && setting.Enabled,
		SecretReady:         strings.TrimSpace(common.SessionSecret) != "",
		Applied:             upstreamCacheControlApplied.Load(),
		InjectedTokens:      upstreamCacheControlTokens.Load(),
		CacheReadTokens:     upstreamCacheControlCacheReadTokens.Load(),
		CacheCreationTokens: upstreamCacheControlCacheCreationTokens.Load(),
		Errors:              upstreamCacheControlErrors.Load(),
	}
}
