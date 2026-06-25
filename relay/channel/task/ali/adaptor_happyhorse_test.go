package ali

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

func TestConvertToAliRequestHappyHorseNativeInput(t *testing.T) {
	body := []byte(`{
		"model": "happyhorse-1.0-r2v",
		"input": {
			"prompt": "[Image 1]中的人物挥手",
			"media": [
				{"type": "reference_image", "url": "https://example.com/1.jpg"},
				{"type": "reference_image", "url": "https://example.com/2.jpg"}
			]
		},
		"parameters": {
			"resolution": "720P",
			"ratio": "16:9",
			"duration": 3,
			"watermark": false
		}
	}`)

	var req relaycommon.TaskSubmitReq
	if err := common.Unmarshal(body, &req); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}

	aliReq, err := (&TaskAdaptor{}).convertToAliRequest(&relaycommon.RelayInfo{}, req)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}

	if aliReq.Model != "happyhorse-1.0-r2v" {
		t.Fatalf("model = %q", aliReq.Model)
	}
	if aliReq.Input.Prompt != "[Image 1]中的人物挥手" {
		t.Fatalf("prompt = %q", aliReq.Input.Prompt)
	}
	if len(aliReq.Input.Media) != 2 {
		t.Fatalf("media length = %d", len(aliReq.Input.Media))
	}
	if aliReq.Input.Media[0].Type != "reference_image" || aliReq.Input.Media[0].URL != "https://example.com/1.jpg" {
		t.Fatalf("unexpected first media: %+v", aliReq.Input.Media[0])
	}
	if aliReq.Parameters.Resolution != "720P" {
		t.Fatalf("resolution = %q", aliReq.Parameters.Resolution)
	}
	if aliReq.Parameters.Ratio != "16:9" {
		t.Fatalf("ratio = %q", aliReq.Parameters.Ratio)
	}
	if aliReq.Parameters.Watermark == nil || *aliReq.Parameters.Watermark {
		t.Fatalf("watermark = %v", aliReq.Parameters.Watermark)
	}

	bodyBytes, err := common.Marshal(aliReq)
	if err != nil {
		t.Fatalf("marshal ali request: %v", err)
	}
	bodyText := string(bodyBytes)
	if !strings.Contains(bodyText, `"watermark":false`) {
		t.Fatalf("watermark false omitted: %s", bodyText)
	}
}

func TestConvertToAliRequestHappyHorse11NativeInput(t *testing.T) {
	body := []byte(`{
		"model": "happyhorse-1.1-r2v",
		"input": {
			"prompt": "[Image 1]中的人物挥手",
			"media": [
				{"type": "reference_image", "url": "https://example.com/1.jpg"},
				{"type": "reference_image", "url": "https://example.com/2.jpg"}
			]
		},
		"parameters": {
			"resolution": "720P",
			"ratio": "16:9",
			"duration": 3,
			"watermark": false
		}
	}`)

	var req relaycommon.TaskSubmitReq
	if err := common.Unmarshal(body, &req); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}

	aliReq, err := (&TaskAdaptor{}).convertToAliRequest(&relaycommon.RelayInfo{}, req)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}

	if aliReq.Model != "happyhorse-1.1-r2v" {
		t.Fatalf("model = %q", aliReq.Model)
	}
	if aliReq.Input.Prompt != "[Image 1]中的人物挥手" {
		t.Fatalf("prompt = %q", aliReq.Input.Prompt)
	}
	if len(aliReq.Input.Media) != 2 {
		t.Fatalf("media length = %d", len(aliReq.Input.Media))
	}
	if aliReq.Input.Media[1].Type != "reference_image" || aliReq.Input.Media[1].URL != "https://example.com/2.jpg" {
		t.Fatalf("unexpected second media: %+v", aliReq.Input.Media[1])
	}
	if aliReq.Parameters.Resolution != "720P" {
		t.Fatalf("resolution = %q", aliReq.Parameters.Resolution)
	}
	if aliReq.Parameters.Ratio != "16:9" {
		t.Fatalf("ratio = %q", aliReq.Parameters.Ratio)
	}
	if aliReq.Parameters.Duration != 3 {
		t.Fatalf("duration = %d", aliReq.Parameters.Duration)
	}
}

func TestConvertToAliRequestHappyHorse11T2VDefaultsRatio(t *testing.T) {
	body := []byte(`{
		"model": "happyhorse-1.1-t2v",
		"input": {
			"prompt": "一匹机械马在城市街道奔跑"
		},
		"parameters": {
			"resolution": "720P"
		}
	}`)

	var req relaycommon.TaskSubmitReq
	if err := common.Unmarshal(body, &req); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}

	aliReq, err := (&TaskAdaptor{}).convertToAliRequest(&relaycommon.RelayInfo{}, req)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}

	if aliReq.Model != "happyhorse-1.1-t2v" {
		t.Fatalf("model = %q", aliReq.Model)
	}
	if aliReq.Parameters.Ratio != "16:9" {
		t.Fatalf("ratio = %q", aliReq.Parameters.Ratio)
	}
	if aliReq.Parameters.Duration != 5 {
		t.Fatalf("duration = %d", aliReq.Parameters.Duration)
	}
}

func TestConvertToAliRequestFutureHappyHorseVersionUsesNativePath(t *testing.T) {
	body := []byte(`{
		"model": "happyhorse-2.0-t2v",
		"input": {
			"prompt": "未来版本也应走 HappyHorse 原生参数转换"
		}
	}`)

	var req relaycommon.TaskSubmitReq
	if err := common.Unmarshal(body, &req); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}

	aliReq, err := (&TaskAdaptor{}).convertToAliRequest(&relaycommon.RelayInfo{}, req)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}

	if aliReq.Model != "happyhorse-2.0-t2v" {
		t.Fatalf("model = %q", aliReq.Model)
	}
	if aliReq.Input.Prompt != "未来版本也应走 HappyHorse 原生参数转换" {
		t.Fatalf("prompt = %q", aliReq.Input.Prompt)
	}
	if aliReq.Parameters.Ratio != "16:9" {
		t.Fatalf("ratio = %q", aliReq.Parameters.Ratio)
	}
	if aliReq.Parameters.Resolution != "720P" {
		t.Fatalf("resolution = %q", aliReq.Parameters.Resolution)
	}
}

func TestConvertToAliRequestHappyHorseVideoEditOmitsUnsupportedParameters(t *testing.T) {
	body := []byte(`{
		"model": "happyhorse-1.0-video-edit",
		"input": {
			"prompt": "将视频调整为电影感暖色调",
			"media": [
				{"type": "video", "url": "https://example.com/input.mp4"}
			]
		},
		"parameters": {
			"resolution": "720P",
			"ratio": "16:9",
			"duration": 3,
			"watermark": false,
			"audio_setting": "origin"
		}
	}`)

	var req relaycommon.TaskSubmitReq
	if err := common.Unmarshal(body, &req); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}

	aliReq, err := (&TaskAdaptor{}).convertToAliRequest(&relaycommon.RelayInfo{}, req)
	if err != nil {
		t.Fatalf("convert request: %v", err)
	}
	if aliReq.Parameters.Duration != 0 {
		t.Fatalf("duration should be omitted for video-edit, got %d", aliReq.Parameters.Duration)
	}
	if aliReq.Parameters.Ratio != "" {
		t.Fatalf("ratio should be omitted for video-edit, got %q", aliReq.Parameters.Ratio)
	}
	if aliReq.Parameters.AudioSetting != "origin" {
		t.Fatalf("audio_setting = %q", aliReq.Parameters.AudioSetting)
	}

	bodyBytes, err := common.Marshal(aliReq)
	if err != nil {
		t.Fatalf("marshal ali request: %v", err)
	}
	bodyText := string(bodyBytes)
	if strings.Contains(bodyText, `"duration"`) || strings.Contains(bodyText, `"ratio"`) {
		t.Fatalf("unsupported video-edit parameters leaked: %s", bodyText)
	}
	if !strings.Contains(bodyText, `"audio_setting":"origin"`) {
		t.Fatalf("audio_setting omitted: %s", bodyText)
	}
}

func TestHappyHorseBillingDurationUsesRequestDurationForVideoEdit(t *testing.T) {
	req := relaycommon.TaskSubmitReq{
		Model:    "happyhorse-1.0-video-edit",
		Duration: 3,
	}

	duration, err := happyHorseBillingDuration("happyhorse-1.0-video-edit", req, 0)
	if err != nil {
		t.Fatalf("billing duration: %v", err)
	}
	if duration != 3 {
		t.Fatalf("billing duration = %v", duration)
	}
}

func TestTaskSubmitReqHasImageDetectsHappyHorseMedia(t *testing.T) {
	body := []byte(`{
		"model": "happyhorse-1.0-i2v",
		"input": {
			"prompt": "让图片动起来",
			"media": [
				{"type": "input_image", "url": "https://example.com/input.jpg"}
			]
		}
	}`)

	var req relaycommon.TaskSubmitReq
	if err := common.Unmarshal(body, &req); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}
	if !req.HasImage() {
		t.Fatal("expected input.media to be treated as image input")
	}
}

func TestDoResponseStoresHappyHorseUpstreamRequestID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	info := &relaycommon.RelayInfo{
		OriginModelName: "happyhorse-1.0-t2v",
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			PublicTaskID: "task_public_123",
		},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body: io.NopCloser(strings.NewReader(`{
		"request_id": "a9922866-075d-9797-8eb0-7b72d5cbd528",
		"output": {
			"task_id": "6f87b5f1-9ed6-4a7f-924c-5d04fb8c3d5f",
			"task_status": "PENDING"
		}
	}`)),
	}

	taskID, _, taskErr := (&TaskAdaptor{}).DoResponse(c, resp, info)
	if taskErr != nil {
		t.Fatalf("do response: %v", taskErr)
	}
	if taskID != "6f87b5f1-9ed6-4a7f-924c-5d04fb8c3d5f" {
		t.Fatalf("task id = %q", taskID)
	}
	if info.UpstreamRequestID != "a9922866-075d-9797-8eb0-7b72d5cbd528" {
		t.Fatalf("upstream request id = %q", info.UpstreamRequestID)
	}
}

func TestParseTaskResultHappyHorseSucceededWithDecimalUsage(t *testing.T) {
	body := []byte(`{
		"request_id": "a9922866-075d-9797-8eb0-7b72d5cbd528",
		"output": {
			"task_id": "6f87b5f1-9ed6-4a7f-924c-5d04fb8c3d5f",
			"task_status": "SUCCEEDED",
			"video_url": "https://example.com/result.mp4"
		},
		"usage": {
			"duration": 6.32,
			"input_video_duration": 3.16,
			"output_video_duration": 3.16,
			"video_count": 1,
			"SR": 720
		}
	}`)

	result, err := (&TaskAdaptor{}).ParseTaskResult(body)
	if err != nil {
		t.Fatalf("parse task result: %v", err)
	}
	if result.Status != "SUCCESS" {
		t.Fatalf("status = %q", result.Status)
	}
	if result.Url != "https://example.com/result.mp4" {
		t.Fatalf("url = %q", result.Url)
	}
}

func TestHappyHorseModelsAreListed(t *testing.T) {
	for _, model := range []string{
		"happyhorse-1.0-t2v",
		"happyhorse-1.0-i2v",
		"happyhorse-1.0-r2v",
		"happyhorse-1.0-video-edit",
		"happyhorse-1.1-t2v",
		"happyhorse-1.1-i2v",
		"happyhorse-1.1-r2v",
	} {
		found := false
		for _, listed := range ModelList {
			if listed == model {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("model %q is not listed", model)
		}
	}
}

func TestHappyHorse11VideoEditIsNotListed(t *testing.T) {
	for _, listed := range ModelList {
		if listed == "happyhorse-1.1-video-edit" {
			t.Fatal("happyhorse-1.1-video-edit should not be listed before upstream supports it")
		}
	}
}
