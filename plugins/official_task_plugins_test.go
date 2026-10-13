package plugins_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	builtinplugins "github.com/QuantumNous/new-api/plugins"
	taskadaptor "github.com/QuantumNous/new-api/relay/channel/task/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func loadOfficialTaskPlugin(t *testing.T, key string) *jsplugin.LoadedPlugin {
	t.Helper()
	source, err := builtinplugins.Source(key)
	require.NoError(t, err)
	plugin, err := jsplugin.NewRegistry().RegisterFactory(source, jsplugin.Options{Key: key})
	require.NoError(t, err)
	return plugin
}

func callPluginHook(t *testing.T, plugin *jsplugin.LoadedPlugin, hook string, args ...any) map[string]any {
	t.Helper()
	value, err := plugin.Engine.Call(t.Context(), hook, args...)
	require.NoError(t, err)
	encoded, err := common.Marshal(value)
	require.NoError(t, err)
	var result map[string]any
	require.NoError(t, common.Unmarshal(encoded, &result))
	return result
}

func callPluginNative(t *testing.T, plugin *jsplugin.LoadedPlugin, hook string, args ...any) map[string]any {
	t.Helper()
	value, err := plugin.Engine.CallPath(t.Context(), "native", []string{hook}, args...)
	require.NoError(t, err)
	encoded, err := common.Marshal(value)
	require.NoError(t, err)
	var result map[string]any
	require.NoError(t, common.Unmarshal(encoded, &result))
	return result
}

func TestHailuoH3NativeContract(t *testing.T) {
	plugin := loadOfficialTaskPlugin(t, "hailuo")
	body := map[string]any{"model": "MiniMax-H3", "duration": 5, "resolution": "2K", "aigc_watermark": false, "content": []any{map[string]any{"type": "text", "text": "hello"}, map[string]any{"type": "audio_url", "role": "reference_audio", "audio_url": map[string]any{"url": "https://cdn.example/a.mp3"}}}}
	decoded := callPluginNative(t, plugin, "createH3Task", map[string]any{"body": map[string]any{"kind": "json", "value": body}})
	descriptor := callPluginHook(t, plugin, "buildSubmitRequest", map[string]any{"upstreamModel": "MiniMax-H3", "baseUrl": "https://api.minimax.cn", "apiKey": "private", "requestBody": decoded["requestBody"]})
	upstream := descriptor["body"].(map[string]any)
	assert.Equal(t, "adaptive", upstream["ratio"])
	assert.Equal(t, false, upstream["aigc_watermark"])
	assert.Equal(t, body["content"], upstream["content"])
	assert.Equal(t, "https://api.minimax.cn/v2/video_generation", descriptor["url"])
	platformError := callPluginNative(t, plugin, "error", map[string]any{}, map[string]any{"code": "invalid_request", "httpStatus": 400, "message": "invalid duration"})
	assert.Equal(t, map[string]any{"type": "error", "error": map[string]any{"type": "invalid_request", "http_code": "400", "message": "invalid duration"}}, platformError)
	created := callPluginNative(t, plugin, "taskCreated", map[string]any{}, map[string]any{"task_id": "public-1", "data": map[string]any{"task_id": "private"}})
	assert.Equal(t, map[string]any{"task_id": "public-1"}, created)
	for _, status := range []string{"succeeded", "cancelled"} {
		hostStatus := "SUCCESS"
		if status == "cancelled" {
			hostStatus = "FAILURE"
		}
		presented := callPluginNative(t, plugin, "taskStatus", map[string]any{}, map[string]any{"task_id": "public-1", "status": hostStatus, "data": map[string]any{"task": map[string]any{"id": "private", "model": "MiniMax-H3", "status": status, "usage": map[string]any{"output_seconds": 5}}}})
		assert.Equal(t, map[string]any{"task": map[string]any{"id": "public-1", "model": "MiniMax-H3", "status": status, "usage": map[string]any{"output_seconds": float64(5)}}}, presented)
	}
}

func TestSeedAudioContract(t *testing.T) {
	plugin := loadOfficialTaskPlugin(t, "seed-audio")
	decoded := callPluginNative(t, plugin, "decodeRequest", map[string]any{"body": map[string]any{"kind": "json", "value": map[string]any{
		"model": "seed-audio-1.0", "text_prompt": " hello ", "references": []any{map[string]any{"speaker": "speaker-a"}},
		"audio_config": map[string]any{"speech_rate": 0, "enable_subtitle": false},
	}}})
	require.Equal(t, "seed-audio-1.0", decoded["model"])
	request := decoded["requestBody"].(map[string]any)
	require.Equal(t, " hello ", request["text_prompt"])
	require.Equal(t, "speaker-a", request["references"].([]any)[0].(map[string]any)["speaker"])
	descriptor := callPluginHook(t, plugin, "buildSubmitRequest", map[string]any{"requestBody": request, "baseUrl": "https://openspeech.bytedance.com", "apiKey": "private"})
	assert.Equal(t, request, descriptor["body"])
	assert.Equal(t, "private", descriptor["headers"].(map[string]any)["X-Api-Key"])
	assert.NotEmpty(t, descriptor["headers"].(map[string]any)["X-Api-Request-Id"])
	result := callPluginHook(t, plugin, "parseSubmitResponse", map[string]any{"publicTaskId": "public-1"}, map[string]any{"body": map[string]any{"audio": "YQ==", "duration": 2.5, "original_duration": 5, "url": "https://cdn.example/audio.mp3"}})
	require.Equal(t, "public-1", result["taskId"])
	require.Equal(t, "https://cdn.example/audio.mp3", result["immediate"].(map[string]any)["url"])
	assert.NotContains(t, result["taskData"], "audio")
	assert.Equal(t, "YQ==", result["presentationData"].(map[string]any)["audio"])
	assert.Equal(t, map[string]any{"seconds": float64(120)}, callPluginHook(t, plugin, "extractUsage", map[string]any{"usagePurpose": "facts"}))
	assert.Nil(t, callPluginHook(t, plugin, "extractUsage", map[string]any{"usagePurpose": "billing_ratios"}))
	platformError := callPluginNative(t, plugin, "error", map[string]any{}, map[string]any{"code": "invalid_request", "httpStatus": 400, "message": "invalid reference"})
	assert.Equal(t, map[string]any{"code": float64(400), "message": "invalid reference"}, platformError)
}

func TestSeedAudioRejectsInvalidReferences(t *testing.T) {
	plugin := loadOfficialTaskPlugin(t, "seed-audio")
	for _, tc := range []struct {
		name       string
		references any
		want       string
	}{
		{"not an array", "bad", "must be an array"},
		{"invalid item", []any{nil}, "must be an object"},
		{"missing media", []any{map[string]any{}}, "media is required"},
		{"invalid speaker", []any{map[string]any{"speaker": false}}, "non-empty string"},
		{"same item audio conflict", []any{map[string]any{"speaker": "a", "audio_url": "https://example/a"}}, "mutually exclusive"},
		{"image conflict", []any{map[string]any{"image_url": "a", "image_data": "YQ=="}}, "mutually exclusive"},
		{"mixed references", []any{map[string]any{"speaker": "a"}, map[string]any{"image_url": "b"}}, "cannot be mixed"},
		{"multiple images", []any{map[string]any{"image_url": "a"}, map[string]any{"image_url": "b"}}, "at most one image"},
		{"four audio references", []any{map[string]any{"speaker": "a"}, map[string]any{"speaker": "b"}, map[string]any{"speaker": "c"}, map[string]any{"speaker": "d"}}, "at most three"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := plugin.Engine.CallPath(t.Context(), "native", []string{"decodeRequest"}, map[string]any{"body": map[string]any{"kind": "json", "value": map[string]any{"model": "seed-audio-1.0", "text_prompt": "hello", "references": tc.references}}})
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestSeedAudioSettlesOriginalDuration(t *testing.T) {
	plugin := loadOfficialTaskPlugin(t, "seed-audio")
	for _, duration := range []any{float64(0), float64(5), float64(120), float64(-1), float64(121), "5", nil} {
		facts := callPluginHook(t, plugin, "extractUsageOnComplete", map[string]any{}, map[string]any{}, map[string]any{"duration": 2.5, "original_duration": duration})
		if value, ok := duration.(float64); ok && value >= 0 && value <= 120 {
			assert.Equal(t, map[string]any{"seconds": value}, facts)
		} else {
			assert.Nil(t, facts)
		}
	}
}

// 大报文经过真实适配器，完整音频供原生呈现，任务摘要和结算用量保持有界。
func TestSeedAudioLargeResponseUsesTransientPresentation(t *testing.T) {
	plugin := loadOfficialTaskPlugin(t, "seed-audio")
	audio := strings.Repeat("YQ==", 300000)
	upstream, err := common.Marshal(map[string]any{"audio": audio, "duration": 2.5, "original_duration": 5, "url": "https://cdn.example/audio.mp3"})
	require.NoError(t, err)
	adaptor := taskadaptor.New(plugin)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://openspeech.bytedance.com", ApiKey: "private", UpstreamModelName: "seed-audio-1.0"}, OriginModelName: "seed-audio-1.0", TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "public-1"}}
	adaptor.Init(info)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/seed-audio/api/v3/tts/create", nil)
	c.Set(jsplugin.ContextKeyPinnedRoute, jsplugin.PinnedRoute{Plugin: plugin, Route: plugin.Meta.Routes[0]})
	c.Set("task_request", map[string]any{"model": "seed-audio-1.0", "text_prompt": "hello"})
	_, err = adaptor.BuildRequestBody(c, info)
	require.NoError(t, err)
	parsed, taskErr := adaptor.ParseResponse(c, &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(upstream)))}, info)
	require.Nil(t, taskErr)
	require.NotNil(t, parsed.Immediate)
	assert.Equal(t, map[string]any{"seconds": float64(5)}, parsed.Immediate.UsageFacts)
	assert.JSONEq(t, string(upstream), string(parsed.PresentationData))
	var summary map[string]any
	require.NoError(t, common.Unmarshal(parsed.TaskData, &summary))
	assert.NotContains(t, summary, "audio")
	assert.Equal(t, float64(5), summary["original_duration"])
}
