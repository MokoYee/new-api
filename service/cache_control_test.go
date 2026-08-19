package service

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMatchResponseCacheRuleIsDisabledByDefault(t *testing.T) {
	setting := operation_setting.GetResponseCacheSetting()
	original := *setting
	t.Cleanup(func() { *setting = original })

	*setting = operation_setting.ResponseCacheSetting{
		Enabled: false,
		Rules: []operation_setting.ResponseCacheRule{{
			Name:       "probe",
			Enabled:    true,
			UserIds:    []int{12},
			ModelRegex: []string{"^gpt-.*$"},
			PathRegex:  []string{"^/v1/chat/completions$"},
		}},
	}

	_, ok := MatchResponseCacheRule(ResponseCacheMatchInput{
		UserId:          12,
		Model:           "gpt-5-mini",
		Path:            "/v1/chat/completions",
		RequestBytes:    100,
		EstimatedTokens: 10,
	})
	require.False(t, ok)
}

func TestMatchResponseCacheRuleUsesIndependentSmallRequestBounds(t *testing.T) {
	setting := operation_setting.GetResponseCacheSetting()
	original := *setting
	t.Cleanup(func() { *setting = original })

	*setting = operation_setting.ResponseCacheSetting{
		Enabled: true,
		Rules: []operation_setting.ResponseCacheRule{{
			Name:             "probe",
			Enabled:          true,
			Priority:         100,
			UserIds:          []int{12},
			TokenIds:         []int{34},
			ModelRegex:       []string{"^gpt-.*$"},
			PathRegex:        []string{"^/v1/chat/completions$"},
			MaxInputTokens:   256,
			MaxRequestBytes:  16 * 1024,
			MaxResponseBytes: 256 * 1024,
			TTLSeconds:       900,
		}},
	}

	rule, ok := MatchResponseCacheRule(ResponseCacheMatchInput{
		UserId:          12,
		TokenId:         34,
		Model:           "gpt-5-mini",
		Path:            "/v1/chat/completions",
		RequestBytes:    512,
		EstimatedTokens: 32,
	})
	require.True(t, ok)
	assert.Equal(t, "probe", rule.Name)

	_, ok = MatchResponseCacheRule(ResponseCacheMatchInput{
		UserId:          12,
		TokenId:         34,
		Model:           "gpt-5-mini",
		Path:            "/v1/chat/completions",
		RequestBytes:    512,
		EstimatedTokens: 300,
	})
	require.False(t, ok)
}

func TestBuildResponseCacheKeyCanonicalizesJSONAndSeparatesUsers(t *testing.T) {
	rule := operation_setting.ResponseCacheRule{Name: "probe", Version: 3}
	a, err := BuildResponseCacheKey(rule, ResponseCacheKeyInput{
		UserId: 1,
		Group:  "default",
		Format: types.RelayFormatOpenAI,
		Path:   "/v1/chat/completions",
		Model:  "gpt-5-mini",
		Body:   []byte(`{"model":"gpt-5-mini","messages":[{"role":"user","content":"ping"}],"stream":false}`),
	})
	require.NoError(t, err)
	b, err := BuildResponseCacheKey(rule, ResponseCacheKeyInput{
		UserId: 1,
		Group:  "default",
		Format: types.RelayFormatOpenAI,
		Path:   "/v1/chat/completions",
		Model:  "gpt-5-mini",
		Body:   []byte(`{"stream":false,"messages":[{"content":"ping","role":"user"}],"model":"gpt-5-mini"}`),
	})
	require.NoError(t, err)
	c, err := BuildResponseCacheKey(rule, ResponseCacheKeyInput{
		UserId: 2,
		Group:  "default",
		Format: types.RelayFormatOpenAI,
		Path:   "/v1/chat/completions",
		Model:  "gpt-5-mini",
		Body:   []byte(`{"model":"gpt-5-mini","messages":[{"role":"user","content":"ping"}],"stream":false}`),
	})
	require.NoError(t, err)

	assert.Equal(t, a, b)
	assert.NotEqual(t, a, c)
	d, err := BuildResponseCacheKey(rule, ResponseCacheKeyInput{
		UserId:          1,
		Group:           "default",
		Format:          types.RelayFormatOpenAI,
		Path:            "/v1/chat/completions?beta=true",
		Model:           "gpt-5-mini",
		SemanticHeaders: map[string]string{"openai-beta": "responses=v1"},
		Body:            []byte(`{"model":"gpt-5-mini","messages":[{"role":"user","content":"ping"}],"stream":false}`),
	})
	require.NoError(t, err)
	assert.NotEqual(t, a, d)
}

func TestApplyPromptFingerprintJSONKeepsMessageStructure(t *testing.T) {
	fingerprint := "\u200b\u200c"
	tests := []struct {
		name     string
		format   types.RelayFormat
		input    string
		expected string
	}{
		{
			name:     "openai chat existing system",
			format:   types.RelayFormatOpenAI,
			input:    `{"model":"gpt-5","messages":[{"role":"system","content":"be concise"},{"role":"user","content":"hello"}]}`,
			expected: `{"model":"gpt-5","messages":[{"role":"system","content":"\u200b\u200cbe concise"},{"role":"user","content":"hello"}]}`,
		},
		{
			name:     "openai chat user fallback",
			format:   types.RelayFormatOpenAI,
			input:    `{"model":"gpt-5","messages":[{"role":"user","content":[{"type":"text","text":"hello"},{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]}]}`,
			expected: `{"model":"gpt-5","messages":[{"role":"user","content":[{"type":"text","text":"\u200b\u200chello"},{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]}]}`,
		},
		{
			name:     "openai responses instructions",
			format:   types.RelayFormatOpenAIResponses,
			input:    `{"model":"gpt-5","instructions":"be concise","input":"hello"}`,
			expected: `{"model":"gpt-5","instructions":"\u200b\u200cbe concise","input":"hello"}`,
		},
		{
			name:     "openai responses input fallback",
			format:   types.RelayFormatOpenAIResponses,
			input:    `{"model":"gpt-5","input":[{"role":"user","content":[{"type":"input_text","text":"hello"}]}]}`,
			expected: `{"model":"gpt-5","input":[{"role":"user","content":[{"type":"input_text","text":"\u200b\u200chello"}]}]}`,
		},
		{
			name:     "claude string system",
			format:   types.RelayFormatClaude,
			input:    `{"model":"claude-sonnet","system":"be concise","messages":[{"role":"user","content":"hello"}]}`,
			expected: `{"model":"claude-sonnet","system":"\u200b\u200cbe concise","messages":[{"role":"user","content":"hello"}]}`,
		},
		{
			name:     "claude system block",
			format:   types.RelayFormatClaude,
			input:    `{"model":"claude-sonnet","system":[{"type":"text","text":"be concise"}],"messages":[{"role":"user","content":"hello"}]}`,
			expected: `{"model":"claude-sonnet","system":[{"type":"text","text":"\u200b\u200cbe concise"}],"messages":[{"role":"user","content":"hello"}]}`,
		},
		{
			name:     "claude user fallback",
			format:   types.RelayFormatClaude,
			input:    `{"model":"claude-sonnet","messages":[{"role":"user","content":[{"type":"text","text":"hello"}]}]}`,
			expected: `{"model":"claude-sonnet","messages":[{"role":"user","content":[{"type":"text","text":"\u200b\u200chello"}]}]}`,
		},
		{
			name:     "gemini existing system",
			format:   types.RelayFormatGemini,
			input:    `{"systemInstruction":{"parts":[{"text":"be concise"}]},"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`,
			expected: `{"systemInstruction":{"parts":[{"text":"\u200b\u200cbe concise"}]},"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`,
		},
		{
			name:     "gemini user fallback",
			format:   types.RelayFormatGemini,
			input:    `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`,
			expected: `{"contents":[{"role":"user","parts":[{"text":"\u200b\u200chello"}]}]}`,
		},
		{
			name:     "gemini omitted role fallback",
			format:   types.RelayFormatGemini,
			input:    `{"contents":[{"role":"model","parts":[{"text":"prior response"}]},{"parts":[{"text":"hello"}]}]}`,
			expected: `{"contents":[{"role":"model","parts":[{"text":"prior response"}]},{"parts":[{"text":"\u200b\u200chello"}]}]}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, applied, err := applyPromptFingerprintJSON(tt.format, []byte(tt.input), fingerprint)
			require.NoError(t, err)
			require.True(t, applied)
			assert.JSONEq(t, tt.expected, string(got))
		})
	}
}

func TestApplyPromptFingerprintJSONSkipsRequestsWithoutText(t *testing.T) {
	tests := []struct {
		name   string
		format types.RelayFormat
		body   string
	}{
		{
			name:   "openai image only",
			format: types.RelayFormatOpenAI,
			body:   `{"model":"gpt-5","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]}]}`,
		},
		{
			name:   "openai tool call only",
			format: types.RelayFormatOpenAI,
			body:   `{"model":"gpt-5","messages":[{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"health","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_1","content":"ok"}]}`,
		},
		{
			name:   "responses function output only",
			format: types.RelayFormatOpenAIResponses,
			body:   `{"model":"gpt-5","input":[{"type":"function_call_output","call_id":"call_1","output":"ok"}]}`,
		},
		{
			name:   "claude tool result only",
			format: types.RelayFormatClaude,
			body:   `{"model":"claude-sonnet","messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool_1","content":"ok"}]}]}`,
		},
		{
			name:   "gemini function response only",
			format: types.RelayFormatGemini,
			body:   `{"contents":[{"role":"user","parts":[{"functionResponse":{"name":"health","response":{"status":"ok"}}}]}]}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := []byte(tt.body)
			got, applied, err := applyPromptFingerprintJSON(tt.format, body, "\u200b\u200c")

			require.NoError(t, err)
			assert.False(t, applied)
			assert.Equal(t, body, got)
		})
	}
}

func TestApplyPromptFingerprintJSONRejectsInvalidInput(t *testing.T) {
	_, applied, err := applyPromptFingerprintJSON(types.RelayFormatOpenAI, []byte(`{"messages":`), "\u200b\u200c")

	assert.False(t, applied)
	require.Error(t, err)
}

func TestApplyPromptFingerprintJSONRejectsUnsupportedFormat(t *testing.T) {
	_, applied, err := applyPromptFingerprintJSON(types.RelayFormat("unsupported"), []byte(`{"input":"hello"}`), "\u200b\u200c")

	assert.False(t, applied)
	require.ErrorContains(t, err, "unsupported upstream cache control format")
}

func TestBuildPromptFingerprintIsInvisibleAndStableWithinScope(t *testing.T) {
	originalSecret := common.SessionSecret
	common.SessionSecret = "test-prompt-fingerprint-secret"
	t.Cleanup(func() { common.SessionSecret = originalSecret })

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{UserId: 12, RequestId: "req-1"}
	rule := operation_setting.UpstreamCacheControlRule{
		Name: "kimi-large", Mode: "time_bucket", BucketSeconds: 600, SamplePercent: 100,
	}
	now := time.Unix(1_800_000_000, 0)

	first, sampled := buildPromptFingerprint(c, info, rule, now)
	require.True(t, sampled)
	second, sampled := buildPromptFingerprint(c, info, rule, now.Add(599*time.Second))
	require.True(t, sampled)
	nextBucket, sampled := buildPromptFingerprint(c, info, rule, now.Add(600*time.Second))
	require.True(t, sampled)

	assert.Equal(t, first, second)
	assert.NotEqual(t, first, nextBucket)
	require.Len(t, []rune(first), 16)
	for _, character := range first {
		assert.Contains(t, []rune{'\u200b', '\u200c'}, character)
	}

	perRequestRule := rule
	perRequestRule.Mode = "per_request"
	perRequestFirst, sampled := buildPromptFingerprint(c, info, perRequestRule, now)
	require.True(t, sampled)
	info.RequestId = "req-2"
	perRequestSecond, sampled := buildPromptFingerprint(c, info, perRequestRule, now)
	require.True(t, sampled)
	assert.NotEqual(t, perRequestFirst, perRequestSecond)
}

func TestApplyUpstreamCacheControlJSONUsesConfiguredUsageOffset(t *testing.T) {
	setting := operation_setting.GetUpstreamCacheControlSetting()
	originalSetting := *setting
	originalSecret := common.SessionSecret
	t.Cleanup(func() {
		*setting = originalSetting
		common.SessionSecret = originalSecret
	})
	*setting = operation_setting.UpstreamCacheControlSetting{
		Enabled: true,
		Rules: []operation_setting.UpstreamCacheControlRule{{
			Name: "kimi-k3", Enabled: true, ChannelIds: []int{7}, ModelRegex: []string{"^kimi-k3$"},
			MinRequestBytes: 1, Mode: "per_request", SamplePercent: 100, UsageOffsetTokens: 14,
		}},
	}
	common.SessionSecret = "test-prompt-fingerprint-secret"

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		UserId: 12, RequestId: "req-1", OriginModelName: "kimi-k3", RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 7, UpstreamModelName: "kimi-k3"},
	}
	body := []byte(`{"model":"kimi-k3","messages":[{"role":"user","content":"hello"}]}`)

	updated := ApplyUpstreamCacheControlJSON(c, info, body)

	assert.NotEqual(t, body, updated)
	meta, ok := getUpstreamCacheControlMeta(c)
	require.True(t, ok)
	assert.Equal(t, 14, meta.InjectedTokens)
	usage := AdjustUpstreamCacheControlBillingUsage(c, &dto.Usage{PromptTokens: 100, InputTokens: 100, CompletionTokens: 5, TotalTokens: 105})
	assert.Equal(t, 86, usage.PromptTokens)
	assert.Equal(t, 86, usage.InputTokens)
	assert.Equal(t, 91, usage.TotalTokens)
}

func TestApplyUpstreamCacheControlJSONUsesOriginalRequestStreamOnRetry(t *testing.T) {
	setting := operation_setting.GetUpstreamCacheControlSetting()
	originalSetting := *setting
	originalSecret := common.SessionSecret
	t.Cleanup(func() {
		*setting = originalSetting
		common.SessionSecret = originalSecret
	})
	nonStreaming := false
	*setting = operation_setting.UpstreamCacheControlSetting{
		Enabled: true,
		Rules: []operation_setting.UpstreamCacheControlRule{{
			Name: "kimi-k3", Enabled: true, ChannelIds: []int{7}, ModelRegex: []string{"^kimi-k3$"},
			Stream: &nonStreaming, MinRequestBytes: 1, Mode: "per_request", SamplePercent: 100,
		}},
	}
	common.SessionSecret = "test-prompt-fingerprint-secret"

	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"kimi-k3","messages":[{"role":"user","content":"hello"}]}`)
	info := &relaycommon.RelayInfo{
		UserId: 12, RequestId: "req-1", OriginModelName: "kimi-k3", RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 7, UpstreamModelName: "kimi-k3"},
	}

	nonStreamContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	nonStreamContext.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	assert.NotEqual(t, body, ApplyUpstreamCacheControlJSON(nonStreamContext, info, body))

	streamContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	streamContext.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info.IsStream = true
	assert.Equal(t, body, ApplyUpstreamCacheControlJSON(streamContext, info, body))
	_, ok := getUpstreamCacheControlMeta(streamContext)
	assert.False(t, ok)

	retryContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	retryContext.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	retryContext.Set(string(constant.ContextKeyIsStream), false)
	assert.NotEqual(t, body, ApplyUpstreamCacheControlJSON(retryContext, info, body))
}

func TestMatchUpstreamCacheControlRuleUsesLargeRequestFloor(t *testing.T) {
	setting := operation_setting.GetUpstreamCacheControlSetting()
	original := *setting
	t.Cleanup(func() { *setting = original })

	*setting = operation_setting.UpstreamCacheControlSetting{
		Enabled: true,
		Rules: []operation_setting.UpstreamCacheControlRule{{
			Name:           "k3-large",
			Enabled:        true,
			ChannelIds:     []int{7},
			ModelRegex:     []string{"^claude-.*$"},
			MinInputTokens: 2_000,
			Mode:           "time_bucket",
			BucketSeconds:  600,
			SamplePercent:  100,
		}},
	}

	_, ok := MatchUpstreamCacheControlRule(UpstreamCacheControlMatchInput{
		UserId:          12,
		ChannelId:       7,
		Model:           "claude-sonnet-4-6",
		EstimatedTokens: 100,
	})
	require.False(t, ok)

	rule, ok := MatchUpstreamCacheControlRule(UpstreamCacheControlMatchInput{
		UserId:          12,
		ChannelId:       7,
		Model:           "claude-sonnet-4-6",
		EstimatedTokens: 4_000,
	})
	require.True(t, ok)
	assert.Equal(t, "k3-large", rule.Name)
}

func TestMatchUpstreamCacheControlRuleFiltersByStream(t *testing.T) {
	setting := operation_setting.GetUpstreamCacheControlSetting()
	original := *setting
	t.Cleanup(func() { *setting = original })

	streaming := true
	nonStreaming := false
	tests := []struct {
		name          string
		ruleStream    *bool
		requestStream bool
		wantMatch     bool
	}{
		{name: "omitted matches streaming", requestStream: true, wantMatch: true},
		{name: "omitted matches non-streaming", requestStream: false, wantMatch: true},
		{name: "streaming only matches streaming", ruleStream: &streaming, requestStream: true, wantMatch: true},
		{name: "streaming only rejects non-streaming", ruleStream: &streaming, requestStream: false, wantMatch: false},
		{name: "non-streaming only matches non-streaming", ruleStream: &nonStreaming, requestStream: false, wantMatch: true},
		{name: "non-streaming only rejects streaming", ruleStream: &nonStreaming, requestStream: true, wantMatch: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			*setting = operation_setting.UpstreamCacheControlSetting{
				Enabled: true,
				Rules: []operation_setting.UpstreamCacheControlRule{{
					Name: "k3-large", Enabled: true, ChannelIds: []int{7}, ModelRegex: []string{"^kimi-k3$"},
					Stream: tt.ruleStream, MinInputTokens: 2_000, Mode: "per_request", SamplePercent: 100,
				}},
			}

			_, ok := MatchUpstreamCacheControlRule(UpstreamCacheControlMatchInput{
				ChannelId: 7, Model: "kimi-k3", Stream: tt.requestStream, EstimatedTokens: 4_000,
			})
			assert.Equal(t, tt.wantMatch, ok)
		})
	}
}

func TestUpstreamCacheControlRuleWithoutStreamRemainsCompatible(t *testing.T) {
	var rules []operation_setting.UpstreamCacheControlRule
	require.NoError(t, common.UnmarshalJsonStr(`[{"name":"legacy","enabled":true,"channel_ids":[7],"model_regex":["^kimi-k3$"],"min_input_tokens":2000,"mode":"per_request","sample_percent":100}]`, &rules))
	require.Len(t, rules, 1)
	assert.Nil(t, rules[0].Stream)

	setting := operation_setting.GetUpstreamCacheControlSetting()
	original := *setting
	t.Cleanup(func() { *setting = original })
	*setting = operation_setting.UpstreamCacheControlSetting{Enabled: true, Rules: rules}

	for _, stream := range []bool{false, true} {
		_, ok := MatchUpstreamCacheControlRule(UpstreamCacheControlMatchInput{
			ChannelId: 7, Model: "kimi-k3", Stream: stream, EstimatedTokens: 4_000,
		})
		assert.True(t, ok)
	}
}

func TestResponseCacheRejectsNestedMedia(t *testing.T) {
	assert.True(t, isSafeResponseCacheRequest([]byte(`{"model":"gpt-5","messages":[{"role":"user","content":"ping"}]}`)))
	assert.False(t, isSafeResponseCacheRequest([]byte(`{"model":"gpt-5","messages":[{"role":"user","content":[{"type":"text","text":"describe"},{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]}]}`)))
	assert.False(t, isSafeResponseCacheRequest([]byte(`{"model":"gpt-5","input":[{"type":"input_file","file_id":"file-1"}]}`)))
}

func TestResponseCacheOnlyStoresStructuredTextResponses(t *testing.T) {
	assert.True(t, isResponseCacheFormatSupported(types.RelayFormatOpenAI))
	assert.False(t, isResponseCacheFormatSupported(types.RelayFormatOpenAIRealtime))
	assert.True(t, isCacheableResponseContent([]byte(`{"id":"chatcmpl-1"}`), "application/json"))
	assert.True(t, isCacheableResponseContent([]byte("data: {\"id\":\"chatcmpl-1\"}\n\ndata: [DONE]\n\n"), "text/event-stream"))
	assert.False(t, isCacheableResponseContent([]byte{0x00, 0x01}, "application/octet-stream"))
}

func TestFinalizeResponseCacheStoresSmallJSONResponse(t *testing.T) {
	addr, commands := startResponseCacheFakeRedis(t)
	originalRedisEnabled := common.RedisEnabled
	originalRedis := common.RDB
	common.RedisEnabled = true
	common.RDB = redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() {
		common.RedisEnabled = originalRedisEnabled
		common.RDB = originalRedis
	})

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	rule := operation_setting.ResponseCacheRule{
		Name: "probe", Enabled: true, MaxResponseBytes: 4096, TTLSeconds: 900,
	}
	beforeStats := GetResponseCacheStats()
	beforeRuleStats := beforeStats.Rules["probe"]
	capture := beginResponseCacheCapture(c, rule, "newapi:response-cache:v1:test")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}
	body := []byte(`{"id":"chatcmpl-1","created":100,"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":8,"completion_tokens":3,"total_tokens":11}}`)

	serviceBodyBefore := recorder.Body.Len()
	IOCopyBytesGracefully(c, resp, body)
	CaptureResponseCacheUsage(c, &dto.Usage{
		PromptTokens:     8,
		CompletionTokens: 3,
		TotalTokens:      11,
		ImageBilling: &dto.ImageBillingUsage{
			InputCount:       2,
			OutputCount:      3,
			LargeOutputCount: 1,
			OutputSizes:      []string{"1024x1024", "2048x2048"},
		},
	})
	err := FinalizeResponseCache(c, &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAI}, capture)

	require.NoError(t, err)
	require.Greater(t, recorder.Body.Len(), serviceBodyBefore)
	require.NotNil(t, capture.usage)
	require.Equal(t, http.StatusOK, capture.status)
	require.Equal(t, body, capture.body.Bytes())
	afterStats := GetResponseCacheStats()
	afterRuleStats := afterStats.Rules["probe"]
	assert.Equal(t, beforeStats.Captures+1, afterStats.Captures)
	assert.Equal(t, beforeStats.FinalizeAttempts+1, afterStats.FinalizeAttempts)
	assert.Equal(t, beforeStats.Writes+1, afterStats.Writes)
	assert.Equal(t, beforeRuleStats.Captures+1, afterRuleStats.Captures)
	assert.Equal(t, beforeRuleStats.FinalizeAttempts+1, afterRuleStats.FinalizeAttempts)
	assert.Equal(t, beforeRuleStats.Writes+1, afterRuleStats.Writes)
	select {
	case command := <-commands:
		require.Len(t, command, 5)
		assert.Equal(t, "set", strings.ToLower(command[0]))
		assert.Equal(t, "newapi:response-cache:v1:test", command[1])
		var entry responseCacheEntry
		require.NoError(t, common.Unmarshal([]byte(command[2]), &entry))
		assert.Equal(t, http.StatusOK, entry.StatusCode)
		assert.Equal(t, "application/json", entry.ContentType)
		assert.Equal(t, body, entry.Body)
		assert.Equal(t, 8, entry.Usage.PromptTokens)
		assert.Equal(t, 3, entry.Usage.CompletionTokens)
		assert.Equal(t, 11, entry.Usage.TotalTokens)
		require.NotNil(t, entry.ImageBilling)
		assert.Equal(t, 2, entry.ImageBilling.InputCount)
		assert.Equal(t, 3, entry.ImageBilling.OutputCount)
		assert.Equal(t, 1, entry.ImageBilling.LargeOutputCount)
		assert.Equal(t, []string{"1024x1024", "2048x2048"}, entry.ImageBilling.OutputSizes)
		assert.Equal(t, types.RelayFormatOpenAI, entry.FinalFormat)
		assert.Equal(t, "ex", strings.ToLower(command[3]))
		assert.Equal(t, "900", command[4])
	case <-time.After(time.Second):
		t.Fatal("expected response cache SET command")
	}
}

func TestAbortResponseCacheTracksRootOnlyDiagnostics(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	rule := operation_setting.ResponseCacheRule{
		Name: "abort-probe", Enabled: true, MaxResponseBytes: 4096, TTLSeconds: 900,
	}
	beforeStats := GetResponseCacheStats()
	beforeRuleStats := beforeStats.Rules["abort-probe"]
	originalWriter := c.Writer

	capture := beginResponseCacheCapture(c, rule, "newapi:response-cache:v1:abort-test")
	AbortResponseCache(c, &relaycommon.RelayInfo{}, capture)

	afterStats := GetResponseCacheStats()
	afterRuleStats := afterStats.Rules["abort-probe"]
	assert.Equal(t, beforeStats.Captures+1, afterStats.Captures)
	assert.Equal(t, beforeStats.Aborts+1, afterStats.Aborts)
	assert.Equal(t, beforeStats.AbortReasons["new_api_error"]+1, afterStats.AbortReasons["new_api_error"])
	assert.Equal(t, beforeRuleStats.Captures+1, afterRuleStats.Captures)
	assert.Equal(t, beforeRuleStats.Aborts+1, afterRuleStats.Aborts)
	assert.Equal(t, beforeRuleStats.AbortReasons["new_api_error"]+1, afterRuleStats.AbortReasons["new_api_error"])
	assert.Same(t, originalWriter, c.Writer)
}

func TestResponseCacheFillOnClientAbortDetachesRequestContextAndSwallowsWrites(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	clientCtx, cancelClient := context.WithCancel(request.Context())
	originalRequest := request.WithContext(clientCtx)
	c.Request = originalRequest
	rule := operation_setting.ResponseCacheRule{
		Name: "abort-fill-probe", Enabled: true, MaxResponseBytes: 4096, TTLSeconds: 900, FillOnClientAbort: true,
	}
	beforeStats := GetResponseCacheStats()
	beforeRuleStats := beforeStats.Rules["abort-fill-probe"]
	capture := beginResponseCacheCapture(c, rule, "newapi:response-cache:v1:abort-fill-test")

	PrepareResponseCacheFillOnClientAbort(c, capture)
	fillCtx := c.Request.Context()
	cancelClient()
	require.Error(t, clientCtx.Err())
	require.NoError(t, fillCtx.Err())
	require.True(t, ResponseCacheClientAborted(c))
	require.True(t, ResponseCacheFillOnClientAbortEnabled(c))
	afterPrepareStats := GetResponseCacheStats()
	afterPrepareRuleStats := afterPrepareStats.Rules["abort-fill-probe"]
	assert.Equal(t, beforeStats.FillOnClientAbort+1, afterPrepareStats.FillOnClientAbort)
	assert.Equal(t, beforeRuleStats.FillOnClientAbort+1, afterPrepareRuleStats.FillOnClientAbort)

	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(http.StatusOK)
	n, err := c.Writer.Write([]byte(`{"id":"chatcmpl-fill"}`))
	require.NoError(t, err)
	assert.Equal(t, len(`{"id":"chatcmpl-fill"}`), n)
	assert.Equal(t, 0, recorder.Body.Len())
	assert.Equal(t, http.StatusOK, capture.status)
	assert.Equal(t, []byte(`{"id":"chatcmpl-fill"}`), capture.body.Bytes())

	FinishResponseCacheFill(c, capture)
	assert.Error(t, fillCtx.Err())
	assert.Same(t, originalRequest, c.Request)
}

func startResponseCacheFakeRedis(t *testing.T) (string, <-chan []string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	commands := make(chan []string, 4)
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go handleResponseCacheFakeRedisConn(conn, commands)
		}
	}()
	return listener.Addr().String(), commands
}

func handleResponseCacheFakeRedisConn(conn net.Conn, commands chan<- []string) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	for {
		args, err := readRESPArray(reader)
		if err != nil {
			return
		}
		if len(args) > 0 {
			commands <- args
		}
		_, _ = conn.Write([]byte("+OK\r\n"))
	}
}

func readRESPArray(reader *bufio.Reader) ([]string, error) {
	line, err := reader.ReadString('\n')
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(line, "*") {
		return nil, io.ErrUnexpectedEOF
	}
	count, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "*")))
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, count)
	for i := 0; i < count; i++ {
		line, err = reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(line, "$") {
			return nil, io.ErrUnexpectedEOF
		}
		size, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "$")))
		if err != nil {
			return nil, err
		}
		data := make([]byte, size+2)
		if _, err := io.ReadFull(reader, data); err != nil {
			return nil, err
		}
		args = append(args, string(data[:size]))
	}
	return args, nil
}

func TestRewriteCachedResponseRefreshesIdentityAndTimestamps(t *testing.T) {
	input := []byte(`{"id":"resp_old","created_at":100,"output":[{"id":"msg_old"}]}`)
	updated, err := rewriteCachedResponse(input, "application/json")
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, common.Unmarshal(updated, &payload))
	assert.NotEqual(t, "resp_old", payload["id"])
	assert.Greater(t, int64(payload["created_at"].(float64)), int64(100))
	output := payload["output"].([]any)
	assert.NotEqual(t, "msg_old", output[0].(map[string]any)["id"])
}

func TestAdjustUpstreamCacheControlBillingUsageDoesNotMutateRawUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(upstreamCacheControlContextKey, upstreamCacheControlMeta{InjectedTokens: 7})
	raw := &dto.Usage{PromptTokens: 100, InputTokens: 100, CompletionTokens: 25, TotalTokens: 125}

	adjusted := AdjustUpstreamCacheControlBillingUsage(c, raw)

	require.NotSame(t, raw, adjusted)
	assert.Equal(t, 100, raw.PromptTokens)
	assert.Equal(t, 93, adjusted.PromptTokens)
	assert.Equal(t, 93, adjusted.InputTokens)
	assert.Equal(t, 118, adjusted.TotalTokens)
}

func TestAdjustUpstreamCacheControlResponseJSONHidesInjectedTokens(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(upstreamCacheControlContextKey, upstreamCacheControlMeta{InjectedTokens: 7})

	tests := []struct {
		name     string
		input    string
		path     []string
		expected float64
	}{
		{name: "openai chat", input: `{"usage":{"prompt_tokens":100,"completion_tokens":25,"total_tokens":125,"prompt_tokens_details":{"text_tokens":90}}}`, path: []string{"usage", "prompt_tokens"}, expected: 93},
		{name: "responses", input: `{"response":{"usage":{"input_tokens":100,"output_tokens":25,"total_tokens":125,"input_tokens_details":{"text_tokens":90}}}}`, path: []string{"response", "usage", "input_tokens"}, expected: 93},
		{name: "claude", input: `{"type":"message_start","message":{"usage":{"input_tokens":100,"output_tokens":0}}}`, path: []string{"message", "usage", "input_tokens"}, expected: 93},
		{name: "gemini", input: `{"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":25,"totalTokenCount":125,"promptTokensDetails":[{"modality":"TEXT","tokenCount":90}]}}`, path: []string{"usageMetadata", "promptTokenCount"}, expected: 93},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			adjusted := AdjustUpstreamCacheControlResponseJSON(c, []byte(tt.input))
			var payload map[string]any
			require.NoError(t, common.Unmarshal(adjusted, &payload))
			var value any = payload
			for _, key := range tt.path {
				value = value.(map[string]any)[key]
			}
			assert.Equal(t, tt.expected, value)
		})
	}
}

func TestAdjustUpstreamCacheControlResponseJSONIsNoopWithoutAppliedRule(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	body := []byte(`{"usage":{"prompt_tokens":100,"total_tokens":125}}`)

	assert.Equal(t, body, AdjustUpstreamCacheControlResponseJSON(c, body))
}

func TestUpstreamCacheControlResponseWriterAdjustsJSONAndSSEWithoutBuffering(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set(upstreamCacheControlContextKey, upstreamCacheControlMeta{InjectedTokens: 7})
	ensureUpstreamCacheControlResponseWriter(c)

	_, err := c.Writer.WriteString("data: {\"usage\":{\"prompt_tokens\":100,\"total_tokens\":125}}\n\n")
	require.NoError(t, err)
	assert.Contains(t, recorder.Body.String(), `"prompt_tokens":93`)
	assert.Contains(t, recorder.Body.String(), `"total_tokens":118`)

	recorder.Body.Reset()
	_, err = c.Writer.Write([]byte(`{"usageMetadata":{"promptTokenCount":100,"totalTokenCount":125}}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"usageMetadata":{"promptTokenCount":93,"totalTokenCount":118}}`, recorder.Body.String())
}

func TestIOCopyBytesGracefullyAdjustsUsageOnceAndUpdatesContentLength(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set(upstreamCacheControlContextKey, upstreamCacheControlMeta{InjectedTokens: 7})
	ensureUpstreamCacheControlResponseWriter(c)
	body := []byte(`{"usage":{"prompt_tokens":100,"completion_tokens":25,"total_tokens":125}}`)
	response := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}

	IOCopyBytesGracefully(c, response, body)

	assert.JSONEq(t, `{"usage":{"prompt_tokens":93,"completion_tokens":25,"total_tokens":118}}`, recorder.Body.String())
	assert.Equal(t, strconv.Itoa(recorder.Body.Len()), recorder.Header().Get("Content-Length"))
}

func TestResetUpstreamCacheControlAttemptKeepsFingerprintStateButClearsBillingAdjustment(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(upstreamCacheControlContextKey, upstreamCacheControlMeta{InjectedTokens: 7})
	c.Set(upstreamCacheControlStateKey, upstreamCacheControlState{Fingerprints: map[string]string{"rule|time_bucket": "fingerprint"}})

	ResetUpstreamCacheControlAttempt(c)
	raw := &dto.Usage{PromptTokens: 100, InputTokens: 100, CompletionTokens: 25, TotalTokens: 125}
	adjusted := AdjustUpstreamCacheControlBillingUsage(c, raw)

	assert.Same(t, raw, adjusted)
	stateValue, ok := c.Get(upstreamCacheControlStateKey)
	require.True(t, ok)
	state := stateValue.(upstreamCacheControlState)
	assert.Equal(t, "fingerprint", state.Fingerprints["rule|time_bucket"])
}

func TestCacheControlRuleValidationKeepsModulesIndependent(t *testing.T) {
	responseRules := `[{"name":"probe","enabled":true,"user_ids":[1],"model_regex":["^gpt-"],"path_regex":["^/v1/chat/completions$"],"max_request_bytes":4096,"max_response_bytes":65536,"ttl_seconds":900}]`
	upstreamRules := `[{"name":"large","enabled":true,"channel_ids":[2],"model_regex":["^gpt-"],"min_input_tokens":8192,"mode":"time_bucket","bucket_seconds":600,"sample_percent":10,"usage_offset_tokens":14}]`
	require.NoError(t, operation_setting.ValidateResponseCacheRulesJSON(responseRules))
	require.NoError(t, operation_setting.ValidateUpstreamCacheControlRulesJSON(upstreamRules))

	assert.Error(t, operation_setting.ValidateResponseCacheRulesJSON(`[{"name":"global","model_regex":[".*"],"path_regex":[".*"],"max_request_bytes":4096,"max_response_bytes":65536,"ttl_seconds":900}]`))
	assert.Error(t, operation_setting.ValidateResponseCacheRulesJSON(`[{"name":"latency","user_ids":[1],"model_regex":[".*"],"path_regex":[".*"],"max_request_bytes":4096,"max_response_bytes":65536,"ttl_seconds":900,"hit_latency_min_ms":2000,"hit_latency_max_ms":1000}]`))
	assert.Error(t, operation_setting.ValidateResponseCacheRulesJSON(`[{"name":"negative-latency","user_ids":[1],"model_regex":[".*"],"path_regex":[".*"],"max_request_bytes":4096,"max_response_bytes":65536,"ttl_seconds":900,"hit_latency_min_ms":-1}]`))
	assert.Error(t, operation_setting.ValidateUpstreamCacheControlRulesJSON(`[{"name":"all-channels","model_regex":[".*"],"min_input_tokens":8192,"mode":"per_request","sample_percent":100}]`))
	assert.Error(t, operation_setting.ValidateUpstreamCacheControlRulesJSON(`[{"name":"offset","channel_ids":[2],"model_regex":["^gpt-"],"min_input_tokens":8192,"mode":"per_request","sample_percent":100,"usage_offset_tokens":257}]`))
}

func TestCacheControlModulesMatchIndependently(t *testing.T) {
	responseSetting := operation_setting.GetResponseCacheSetting()
	upstreamSetting := operation_setting.GetUpstreamCacheControlSetting()
	originalResponse := *responseSetting
	originalUpstream := *upstreamSetting
	t.Cleanup(func() {
		*responseSetting = originalResponse
		*upstreamSetting = originalUpstream
	})

	*responseSetting = operation_setting.ResponseCacheSetting{Enabled: true, Rules: []operation_setting.ResponseCacheRule{{
		Name: "probe", Enabled: true, UserIds: []int{1}, ModelRegex: []string{"^gpt-"}, PathRegex: []string{"chat"},
		MaxRequestBytes: 4096, MaxResponseBytes: 65536, TTLSeconds: 900,
	}}}
	*upstreamSetting = operation_setting.UpstreamCacheControlSetting{Enabled: true, Rules: []operation_setting.UpstreamCacheControlRule{{
		Name: "large", Enabled: true, ChannelIds: []int{2}, ModelRegex: []string{"^gpt-"},
		MinInputTokens: 8192, Mode: "time_bucket", BucketSeconds: 600, SamplePercent: 100,
	}}}

	_, responseMatched := MatchResponseCacheRule(ResponseCacheMatchInput{UserId: 1, Model: "gpt-5", Path: "/v1/chat/completions", RequestBytes: 100})
	_, upstreamMatched := MatchUpstreamCacheControlRule(UpstreamCacheControlMatchInput{ChannelId: 2, Model: "gpt-5", EstimatedTokens: 10_000})
	require.True(t, responseMatched)
	require.True(t, upstreamMatched)

	responseSetting.Enabled = false
	_, responseMatched = MatchResponseCacheRule(ResponseCacheMatchInput{UserId: 1, Model: "gpt-5", Path: "/v1/chat/completions", RequestBytes: 100})
	_, upstreamMatched = MatchUpstreamCacheControlRule(UpstreamCacheControlMatchInput{ChannelId: 2, Model: "gpt-5", EstimatedTokens: 10_000})
	assert.False(t, responseMatched)
	assert.True(t, upstreamMatched)
}
