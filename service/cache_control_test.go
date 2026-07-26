package service

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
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

func TestInjectUpstreamCacheSaltJSON(t *testing.T) {
	tests := []struct {
		name   string
		format types.RelayFormat
		input  string
	}{
		{
			name:   "openai chat",
			format: types.RelayFormatOpenAI,
			input:  `{"model":"gpt-5","messages":[{"role":"user","content":"hello"}]}`,
		},
		{
			name:   "openai responses",
			format: types.RelayFormatOpenAIResponses,
			input:  `{"model":"gpt-5","instructions":"be concise","input":"hello"}`,
		},
		{
			name:   "claude",
			format: types.RelayFormatClaude,
			input:  `{"model":"claude-sonnet","system":"be concise","messages":[{"role":"user","content":"hello"}]}`,
		},
		{
			name:   "gemini",
			format: types.RelayFormatGemini,
			input:  `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := injectUpstreamCacheSaltJSON(tt.format, []byte(tt.input), "salt123")
			require.NoError(t, err)
			var payload map[string]any
			require.NoError(t, common.Unmarshal(got, &payload))
			marker := `<platform_cache_partition v="1">salt123</platform_cache_partition>`
			switch tt.format {
			case types.RelayFormatOpenAI:
				messages := payload["messages"].([]any)
				first := messages[0].(map[string]any)
				assert.Equal(t, "system", first["role"])
				assert.Equal(t, marker, first["content"])
			case types.RelayFormatOpenAIResponses:
				assert.Equal(t, marker+"\nbe concise", payload["instructions"])
			case types.RelayFormatClaude:
				assert.Equal(t, marker+"\nbe concise", payload["system"])
			case types.RelayFormatGemini:
				instruction := payload["systemInstruction"].(map[string]any)
				parts := instruction["parts"].([]any)
				assert.Equal(t, marker, parts[0].(map[string]any)["text"])
			}
		})
	}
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

func TestResetUpstreamCacheControlAttemptKeepsSaltStateButClearsBillingAdjustment(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(upstreamCacheControlContextKey, upstreamCacheControlMeta{InjectedTokens: 7})
	c.Set(upstreamCacheControlStateKey, upstreamCacheControlState{Salts: map[string]string{"rule|time_bucket": "salt"}})

	ResetUpstreamCacheControlAttempt(c)
	raw := &dto.Usage{PromptTokens: 100, InputTokens: 100, CompletionTokens: 25, TotalTokens: 125}
	adjusted := AdjustUpstreamCacheControlBillingUsage(c, raw)

	assert.Same(t, raw, adjusted)
	stateValue, ok := c.Get(upstreamCacheControlStateKey)
	require.True(t, ok)
	state := stateValue.(upstreamCacheControlState)
	assert.Equal(t, "salt", state.Salts["rule|time_bucket"])
}

func TestCacheControlRuleValidationKeepsModulesIndependent(t *testing.T) {
	responseRules := `[{"name":"probe","enabled":true,"user_ids":[1],"model_regex":["^gpt-"],"path_regex":["^/v1/chat/completions$"],"max_request_bytes":4096,"max_response_bytes":65536,"ttl_seconds":900}]`
	upstreamRules := `[{"name":"large","enabled":true,"channel_ids":[2],"model_regex":["^gpt-"],"min_input_tokens":8192,"mode":"time_bucket","bucket_seconds":600,"sample_percent":10}]`
	require.NoError(t, operation_setting.ValidateResponseCacheRulesJSON(responseRules))
	require.NoError(t, operation_setting.ValidateUpstreamCacheControlRulesJSON(upstreamRules))

	assert.Error(t, operation_setting.ValidateResponseCacheRulesJSON(`[{"name":"global","model_regex":[".*"],"path_regex":[".*"],"max_request_bytes":4096,"max_response_bytes":65536,"ttl_seconds":900}]`))
	assert.Error(t, operation_setting.ValidateUpstreamCacheControlRulesJSON(`[{"name":"all-channels","model_regex":[".*"],"min_input_tokens":8192,"mode":"per_request","sample_percent":100}]`))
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
