package plugins_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	builtinplugins "github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/relay/channel"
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
	assert.NotContains(t, upstream, "ratio", "native H3 bodies are forwarded without gateway defaults")
	assert.Equal(t, false, upstream["aigc_watermark"])
	assert.Equal(t, body["content"], upstream["content"])
	assert.Equal(t, "https://api.minimax.cn/v2/video_generation", descriptor["url"])
	platformError := callPluginNative(t, plugin, "error", map[string]any{"path": "/v2/video_generation"}, map[string]any{"code": "invalid_request", "httpStatus": 400, "message": "invalid duration"})
	assert.Equal(t, map[string]any{"type": "error", "error": map[string]any{"type": "bad_request_error", "http_code": "400", "message": "invalid duration"}, "request_id": ""}, platformError)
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
	cdn := "https://cdn.minimax.example/public.mp4?signature=public-signature"
	task := map[string]any{"task_id": "public-1", "status": "SUCCESS", "data": map[string]any{"task": map[string]any{"content": map[string]any{"url": cdn}}}}
	presented := callPluginNative(t, plugin, "taskStatus", map[string]any{}, task)
	assert.Equal(t, cdn, presented["task"].(map[string]any)["content"].(map[string]any)["url"])
	download := callPluginHook(t, plugin, "buildContentRequest", map[string]any{"artifactKey": "video", "data": task["data"], "clientRequest": map[string]any{"method": "GET"}})
	assert.Equal(t, true, download["credentialless"])
	assert.NotContains(t, download, "headers")
}

func TestAIHubH3ContractAndProtectedContent(t *testing.T) {
	plugin := loadOfficialTaskPlugin(t, "aihub")
	body := map[string]any{"model": "MiniMax-H3", "channel": "h3-global", "duration": float64(15), "resolution": "2K", "ratio": "16:9", "content": []any{map[string]any{"type": "text", "text": "a quiet lake"}}}
	decoded := callPluginNative(t, plugin, "createTask", map[string]any{"body": map[string]any{"kind": "json", "value": body}})
	ctx := map[string]any{"upstreamModel": "MiniMax-H3", "baseUrl": "https://upstream.example/prefix", "apiKey": "private-key", "publicTaskId": "public-1", "requestBody": decoded["requestBody"]}
	descriptor := callPluginHook(t, plugin, "buildSubmitRequest", ctx)
	assert.Equal(t, body, descriptor["body"])
	assert.Equal(t, "https://upstream.example/prefix/v2/video_generation", descriptor["url"])
	configured := callPluginHook(t, plugin, "buildSubmitRequest", map[string]any{
		"upstreamModel":  "MiniMax-H3",
		"baseUrl":        "https://upstream.example/prefix",
		"apiKey":         "private-key",
		"requestBody":    map[string]any{"model": "MiniMax-H3", "channel": "h3-cn", "duration": float64(5), "resolution": "768P", "content": body["content"]},
		"channelSetting": map[string]any{"aihub_channel": "h3-vod"},
	})
	assert.Equal(t, "h3-vod", configured["body"].(map[string]any)["channel"])
	defaulted := callPluginHook(t, plugin, "buildSubmitRequest", map[string]any{
		"upstreamModel": "MiniMax-H3",
		"baseUrl":       "https://upstream.example/prefix",
		"apiKey":        "private-key",
		"requestBody":   map[string]any{"model": "MiniMax-H3", "duration": float64(5), "resolution": "768P", "content": body["content"]},
	})
	assert.Equal(t, "h3-global", defaulted["body"].(map[string]any)["channel"])
	assert.Equal(t, "Bearer private-key", descriptor["headers"].(map[string]any)["Authorization"])
	assert.Equal(t, "public-1", descriptor["headers"].(map[string]any)["Idempotency-Key"])
	assert.Equal(t, map[string]any{"seconds": float64(15), "resolution": "2K", "input_images": float64(0), "input_video_seconds": float64(0)}, callPluginHook(t, plugin, "extractUsage", ctx))
	accepted := callPluginHook(t, plugin, "parseSubmitResponse", ctx, map[string]any{"body": map[string]any{"task_id": "private-1"}})
	assert.Equal(t, "private-1", accepted["taskId"])
	assert.Equal(t, map[string]any{"channel": "h3-global"}, accepted["state"])
	assert.Equal(t, map[string]any{"task_id": "public-1"}, callPluginNative(t, plugin, "taskCreated", map[string]any{}, map[string]any{"task_id": "public-1", "data": accepted["taskData"]}))
	query := callPluginHook(t, plugin, "buildQueryRequest", map[string]any{"baseUrl": "https://upstream.example/prefix", "taskId": "private-1", "apiKey": "private-key"})
	assert.Equal(t, "https://upstream.example/prefix/v2/query/video_generation/private-1", query["url"])
	for _, tc := range []struct{ upstream, expected string }{{"submitting", "QUEUED"}, {"submission_unknown", "QUEUED"}, {"queued", "QUEUED"}, {"running", "IN_PROGRESS"}, {"succeeded", "SUCCESS"}, {"failed", "FAILURE"}, {"cancelled", "FAILURE"}, {"new-status", "UNKNOWN"}} {
		t.Run(tc.upstream, func(t *testing.T) {
			result := callPluginHook(t, plugin, "parseTaskResult", map[string]any{}, map[string]any{"task": map[string]any{"status": tc.upstream, "content": map[string]any{"url": "https://untrusted.example/content"}}})
			assert.Equal(t, tc.expected, result["status"])
			assert.NotContains(t, result, "url")
			if tc.upstream == "submitting" || tc.upstream == "submission_unknown" {
				presented := callPluginNative(t, plugin, "taskStatus", map[string]any{}, map[string]any{"task_id": "public-1", "status": tc.expected, "data": map[string]any{"task": map[string]any{"status": tc.upstream}}})
				assert.Equal(t, tc.upstream, presented["task"].(map[string]any)["status"])
			}
		})
	}
	queryError := callPluginHook(t, plugin, "parseTaskResult", map[string]any{}, map[string]any{"error": map[string]any{"code": "unsupported_video_parameter", "message": "channel is unavailable"}}, map[string]any{"status": float64(400)})
	assert.Equal(t, map[string]any{"status": "FAILURE", "progress": "100%", "reason": "channel is unavailable"}, queryError)
	_, queryErr := plugin.Engine.Call(t.Context(), "parseTaskResult", map[string]any{}, map[string]any{"error": map[string]any{"message": "temporarily unavailable"}}, map[string]any{"status": float64(503)})
	require.Error(t, queryErr)
	for _, seconds := range []any{float64(4), float64(5), float64(7.5), float64(15), float64(0), float64(-1), float64(16), float64(1e100), "5", nil} {
		facts := callPluginHook(t, plugin, "extractUsageOnComplete", map[string]any{}, map[string]any{}, map[string]any{"task": map[string]any{"usage": map[string]any{"output_seconds": seconds}}})
		if value, ok := seconds.(float64); ok && value >= 4 && value <= 15 {
			assert.Equal(t, map[string]any{"seconds": value}, facts)
		} else {
			assert.Nil(t, facts)
		}
	}
	// AIHub 区域入口携带渠道密钥；官方公开 CDN 链接必须匿名下载。
	adaptor := taskadaptor.New(plugin)
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://upstream.example/prefix", ApiKey: "private-key"}})
	directTask := &model.Task{Status: model.TaskStatusSuccess, Data: []byte(`{"task":{"content":{"url":"https://video-product.cdn.minimax.io/video.mp4?signature=direct"}}}`)}
	artifacts, err := adaptor.ListArtifacts(directTask)
	require.NoError(t, err)
	assert.Equal(t, []channel.TaskArtifact{{Key: "video", Type: "video", MimeType: "video/mp4"}}, artifacts)
	protectedTask := &model.Task{Status: model.TaskStatusSuccess, Data: []byte(`{"task":{"content":{"url":"https://api.chinarouter.net/v1/tasks/private-1/artifacts/video/content?access=signed"}}}`)}
	artifacts, err = adaptor.ListArtifacts(protectedTask)
	require.NoError(t, err)
	assert.Equal(t, []channel.TaskArtifact{{Key: "video", Type: "video", MimeType: "video/mp4"}}, artifacts)
	globalTask := &model.Task{Status: model.TaskStatusSuccess, PrivateData: model.TaskPrivateData{PluginState: []byte(`{"channel":"h3-global"}`)}, Data: protectedTask.Data}
	artifacts, err = adaptor.ListArtifacts(globalTask)
	require.NoError(t, err)
	assert.Equal(t, []channel.TaskArtifact{{Key: "video", Type: "video", MimeType: "video/mp4"}}, artifacts)
	regionalTask := &model.Task{Status: model.TaskStatusSuccess, PrivateData: model.TaskPrivateData{PluginState: []byte(`{"channel":"h3-vod"}`)}, Data: protectedTask.Data}
	artifacts, err = adaptor.ListArtifacts(regionalTask)
	require.NoError(t, err)
	assert.Equal(t, []channel.TaskArtifact{{Key: "video", Type: "video", MimeType: "video/mp4"}}, artifacts)
	globalPresentation := callPluginNative(t, plugin, "taskStatus", map[string]any{"state": map[string]any{"channel": "h3-global"}}, map[string]any{
		"task_id": "public-1",
		"status":  "SUCCESS",
		"data":    map[string]any{"task": map[string]any{"content": map[string]any{"url": "https://api.chinarouter.net/v1/tasks/private-1/content?signature=upstream"}}},
	})
	assert.Equal(t, "https://api.chinarouter.net/v1/tasks/private-1/content?signature=upstream", globalPresentation["task"].(map[string]any)["content"].(map[string]any)["url"])

	for _, tc := range []struct {
		name, url      string
		credentialless bool
	}{
		{"aihub", "https://upstream.example/v1/videos/private-1/content", false},
		{"aihub separate artifact host", "https://api.chinarouter.net/v1/tasks/private-1/artifacts/video/content?access=signed", false},
		{"aihub regional artifact host", "https://hkapi.chinarouter.net/v1/tasks/private-1/artifacts/video/content?access=signed", false},
		{"minimax signed", "https://video-product.cdn.minimax.io/video.mp4?signature=private-signature", true},
		{"minimax explicit default port", "https://VIDEO-PRODUCT.cdn.minimax.io:443/video.mp4?signature=private-signature", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &model.Task{TaskID: "public-1", PrivateData: model.TaskPrivateData{UpstreamTaskID: "private-1"}, Data: []byte(`{"task":{"content":{"url":"` + tc.url + `"}}}`)}
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				request, err := adaptor.BuildContentRequest(t.Context(), task, "video", channel.TaskArtifactClientRequest{Method: method})
				require.NoError(t, err)
				assert.Equal(t, tc.url, request.URL)
				assert.Equal(t, tc.credentialless, request.Credentialless)
				if tc.credentialless {
					assert.Empty(t, request.Headers)
				} else {
					assert.Equal(t, "Bearer private-key", request.Headers["Authorization"])
					assert.Equal(t, "video/*", request.Headers["Accept"])
				}
				assert.Equal(t, method, request.Method)
			}
		})
	}
}

func TestAIHubMultimodalPassthroughAndUsage(t *testing.T) {
	plugin := loadOfficialTaskPlugin(t, "aihub")
	for _, tc := range []struct {
		name          string
		media         []any
		images, video float64
	}{
		{"frames", []any{map[string]any{"type": "image_url", "role": "first_frame", "image_url": map[string]any{"url": "https://example/first.png"}}, map[string]any{"type": "image_url", "role": "last_frame", "image_url": map[string]any{"url": "https://example/last.png"}}}, 2, 0},
		{"references", []any{map[string]any{"type": "image_url", "role": "reference_image", "image_url": map[string]any{"url": "https://example/image.png"}}, map[string]any{"type": "video_url", "role": "reference_video", "video_url": map[string]any{"url": "https://example/video.mp4"}}, map[string]any{"type": "audio_url", "role": "reference_audio", "audio_url": map[string]any{"url": "https://example/audio.mp3"}}}, 1, 15},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := append([]any{map[string]any{"type": "text", "text": "make a video"}}, tc.media...)
			body := map[string]any{"model": "MiniMax-H3", "channel": "h3-global", "duration": float64(5), "resolution": "768P", "content": content, "aigc_watermark": false, "seed": float64(0), "metadata": map[string]any{"custom": "preserved"}}
			decoded := callPluginNative(t, plugin, "createTask", map[string]any{"body": map[string]any{"kind": "json", "value": body}})
			ctx := map[string]any{"upstreamModel": "MiniMax-H3", "baseUrl": "https://upstream.example", "apiKey": "private", "requestBody": decoded["requestBody"]}
			descriptor := callPluginHook(t, plugin, "buildSubmitRequest", ctx)
			assert.Equal(t, body, descriptor["body"])
			assert.Equal(t, "image_to_video", descriptor["action"])
			assert.Equal(t, map[string]any{"seconds": float64(5), "resolution": "768P", "input_images": tc.images, "input_video_seconds": tc.video}, callPluginHook(t, plugin, "extractUsage", ctx))
			body["ratio"] = "adaptive"
			callPluginNative(t, plugin, "createTask", map[string]any{"body": map[string]any{"kind": "json", "value": body}})
			body["duration"] = 4
			_, err := plugin.Engine.CallPath(t.Context(), "native", []string{"createTask"}, map[string]any{"body": map[string]any{"kind": "json", "value": body}})
			require.NoError(t, err)
		})
	}
	usage := callPluginHook(t, plugin, "extractUsageOnComplete", map[string]any{}, map[string]any{}, map[string]any{"task": map[string]any{"usage": map[string]any{"output_seconds": 5, "input_image_count": 1, "input_seconds": 3.2, "input_audio_seconds": 2.5}}})
	assert.Equal(t, map[string]any{"seconds": float64(5), "input_images": float64(1), "input_video_seconds": 3.2}, usage)
	invalidUsage := callPluginHook(t, plugin, "extractUsageOnComplete", map[string]any{}, map[string]any{}, map[string]any{"task": map[string]any{"usage": map[string]any{"output_seconds": 5, "input_image_count": -1, "input_seconds": 1e100, "input_audio_seconds": "5"}}})
	assert.Equal(t, map[string]any{"seconds": float64(5)}, invalidUsage)
}

func TestAIHubRejectsInvalidBillingParameters(t *testing.T) {
	plugin := loadOfficialTaskPlugin(t, "aihub")
	for _, invalid := range []map[string]any{
		{"duration": 3}, {"duration": 16}, {"duration": 5.5}, {"duration": 1e100}, {"duration": "5"}, {"resolution": "1080P"}, {"resolution": ""},
		{"channel": " h3-global"}, {"channel": "H3-global"}, {"channel": "unknown"}, {"channel": true},
		{"content": []any{}}, {"content": []any{nil}},
		{"content": []any{map[string]any{"type": "text", "text": " "}}},
		{"content": []any{map[string]any{"type": "text", "text": strings.Repeat("字", 7001)}}},
		{"content": []any{map[string]any{"type": "text", "text": "one"}, map[string]any{"type": "text", "text": "two"}}},
		{"content": []any{map[string]any{"type": "text", "text": "lake"}, map[string]any{"type": "audio_url", "role": "reference_audio", "audio_url": map[string]any{"url": "https://example/audio.mp3"}}}},
	} {
		body := map[string]any{"model": "MiniMax-H3", "duration": 5, "resolution": "768P", "ratio": "16:9", "content": []any{map[string]any{"type": "text", "text": "lake"}}}
		for key, value := range invalid {
			body[key] = value
		}
		_, err := plugin.Engine.CallPath(t.Context(), "native", []string{"createTask"}, map[string]any{"body": map[string]any{"kind": "json", "value": body}})
		require.Error(t, err, "%v", invalid)
	}
	for _, media := range []map[string]any{
		{"type": "image_url", "role": "first_frame", "image_url": map[string]any{"url": ""}},
		{"type": "video_url", "role": "reference_video", "video_url": map[string]any{"url": "   "}},
		{"type": "audio_url", "role": "reference_audio", "audio_url": map[string]any{"url": map[string]any{"unexpected": true}}},
	} {
		body := map[string]any{"model": "MiniMax-H3", "duration": 5, "resolution": "768P", "content": []any{map[string]any{"type": "text", "text": "lake"}, media}}
		_, err := plugin.Engine.CallPath(t.Context(), "native", []string{"createTask"}, map[string]any{"body": map[string]any{"kind": "json", "value": body}})
		require.Error(t, err)
	}
	for _, request := range []map[string]any{{"metadata": map[string]any{"duration": 1e100}}, {"metadata": map[string]any{"duration": -1}}} {
		request["prompt"] = "lake"
		_, err := plugin.Engine.Call(t.Context(), "buildSubmitRequest", map[string]any{"upstreamModel": "MiniMax-H3", "requestBody": request})
		require.Error(t, err)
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
