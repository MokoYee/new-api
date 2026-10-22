package ali

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsWan3XModelMatchesCompatibleModelFamily(t *testing.T) {
	tests := []struct {
		model string
		want  bool
	}{
		{model: "wan3.0-video", want: true},
		{model: "wan3.0-video-prime", want: true},
		{model: "wan3.1-video", want: true},
		{model: "WAN3.12-VIDEO", want: true},
		{model: "wan3-video", want: false},
		{model: "wan3.0-video-preview", want: true},
		{model: "wan3.0-videox", want: false},
		{model: "wan3.0-video-", want: false},
		{model: "wan3.x-video", want: false},
	}

	for _, testCase := range tests {
		t.Run(testCase.model, func(t *testing.T) {
			assert.Equal(t, testCase.want, isWan3XModel(testCase.model))
		})
	}
}

func TestValidateRequestAndSetActionAcceptsWan3MediaOnlyInputs(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{
			name: "native media",
			body: `{"model":"wan3.0-video","input":{"media":[{"type":"reference_image","url":"https://example.com/reference.png"}]},"parameters":{"duration":-1}}`,
		},
		{
			name: "single image",
			body: `{"model":"wan3.0-video","image":"https://example.com/first.png"}`,
		},
		{
			name: "image list",
			body: `{"model":"wan3.0-video","images":["https://example.com/first.png","https://example.com/last.png"]}`,
		},
		{
			name: "input reference",
			body: `{"model":"wan3.0-video","input_reference":"https://example.com/first.png"}`,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(testCase.body))
			ctx.Request.Header.Set("Content-Type", "application/json")
			info := testRelayInfo()

			taskErr := (&TaskAdaptor{}).ValidateRequestAndSetAction(ctx, info)

			require.Nil(t, taskErr)
			assert.Equal(t, constant.TaskActionGenerate, info.Action)
			req, err := relaycommon.GetTaskRequest(ctx)
			require.NoError(t, err)
			assert.Equal(t, "wan3.0-video", req.Model)
		})
	}
}

func TestValidateRequestAndSetActionUsesMappedWan3Protocol(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(`{
		"model":"customer-video-model",
		"input":{"media":[{"type":"reference_image","url":"https://example.com/reference.png"}]}
	}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	info := testRelayInfo()
	info.ChannelMeta.IsModelMapped = true
	info.ChannelMeta.UpstreamModelName = "wan3.1-video"

	taskErr := (&TaskAdaptor{}).ValidateRequestAndSetAction(ctx, info)

	require.Nil(t, taskErr)
	assert.Equal(t, constant.TaskActionGenerate, info.Action)
	req, err := relaycommon.GetTaskRequest(ctx)
	require.NoError(t, err)
	assert.Equal(t, "customer-video-model", req.Model)
}

func TestValidateRequestAndSetActionKeepsPromptRequiredForEarlierAliModels(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(`{
		"model":"wan2.7-i2v",
		"input":{"media":[{"type":"first_frame","url":"https://example.com/first.png"}]}
	}`))
	ctx.Request.Header.Set("Content-Type", "application/json")

	taskErr := (&TaskAdaptor{}).ValidateRequestAndSetAction(ctx, testRelayInfo())

	require.NotNil(t, taskErr)
	assert.Equal(t, "invalid_request", taskErr.Code)
	assert.Contains(t, taskErr.Message, "prompt is required")
}

func TestConvertToAliRequestWan3UsesOfficialDefaults(t *testing.T) {
	req := relaycommon.TaskSubmitReq{
		Model:  "wan3.0-video",
		Prompt: "a cinematic sunrise",
	}

	aliReq, err := (&TaskAdaptor{}).convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	assert.Equal(t, "1080P", aliReq.Parameters.Resolution)
	assert.Equal(t, "adaptive", aliReq.Parameters.Ratio)
	assert.Equal(t, 5, aliReq.Parameters.Duration)
	assert.Nil(t, aliReq.Parameters.Audio)
	require.NotNil(t, aliReq.Parameters.PromptExtend)
	assert.True(t, *aliReq.Parameters.PromptExtend)
	assert.Empty(t, aliReq.Input.NegativePrompt)
	assert.Empty(t, aliReq.Parameters.Size)
}

func TestConvertToAliRequestWan3PreservesPromptExtendOverride(t *testing.T) {
	falseValue := false
	req := relaycommon.TaskSubmitReq{
		Model:  "wan3.0-video-prime",
		Prompt: "a cinematic sunrise",
		Parameters: map[string]interface{}{
			"prompt_extend": falseValue,
		},
	}

	aliReq, err := (&TaskAdaptor{}).convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	require.NotNil(t, aliReq.Parameters.PromptExtend)
	assert.False(t, *aliReq.Parameters.PromptExtend)
	assert.Equal(t, "wan3.0-video-prime", aliReq.Model)
}

func TestConvertToAliRequestWan3PreservesNativeMediaAndOptionalScalars(t *testing.T) {
	seed := 0
	req := relaycommon.TaskSubmitReq{
		Model: "wan3.1-video",
		Input: map[string]interface{}{
			"media": []interface{}{
				map[string]interface{}{
					"type": "FILE",
					"url":  " https://example.com/reference.pdf ",
				},
			},
		},
		Parameters: map[string]interface{}{
			"resolution": "480p",
			"ratio":      "adaptive",
			"duration":   -1,
			"audio":      false,
			"seed":       seed,
		},
		Metadata: map[string]interface{}{
			"input": map[string]interface{}{
				"negative_prompt": "must not be forwarded",
			},
		},
	}

	aliReq, err := (&TaskAdaptor{}).convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	assert.Equal(t, []AliVideoMedia{{Type: "file", URL: "https://example.com/reference.pdf"}}, aliReq.Input.Media)
	assert.Equal(t, "480P", aliReq.Parameters.Resolution)
	assert.Equal(t, -1, aliReq.Parameters.Duration)
	require.NotNil(t, aliReq.Parameters.Audio)
	assert.False(t, *aliReq.Parameters.Audio)
	require.NotNil(t, aliReq.Parameters.Seed)
	assert.Zero(t, *aliReq.Parameters.Seed)
	assert.Empty(t, aliReq.Input.NegativePrompt)

	body, marshalErr := common.Marshal(aliReq)
	require.NoError(t, marshalErr)
	assert.Contains(t, string(body), `"seed":0`)
	assert.NotContains(t, string(body), "negative_prompt")
}

func TestConvertToAliRequestWan3BuildsFirstAndLastFramesFromLegacyImages(t *testing.T) {
	req := relaycommon.TaskSubmitReq{
		Model:  "wan3.0-video",
		Prompt: "interpolate the frames",
		Images: []string{
			"https://example.com/first.png",
			"https://example.com/last.png",
		},
		Size:     "832x480",
		Duration: 30,
	}

	aliReq, err := (&TaskAdaptor{}).convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	assert.Equal(t, []AliVideoMedia{
		{Type: "first_frame", URL: "https://example.com/first.png"},
		{Type: "last_frame", URL: "https://example.com/last.png"},
	}, aliReq.Input.Media)
	assert.Equal(t, "480P", aliReq.Parameters.Resolution)
	assert.Equal(t, "16:9", aliReq.Parameters.Ratio)
	assert.Equal(t, 30, aliReq.Parameters.Duration)
}

func TestConvertToAliRequestWan3UsesImageAndImageListAsFirstAndLastFrames(t *testing.T) {
	req := relaycommon.TaskSubmitReq{
		Model:  "wan3.0-video",
		Image:  " https://example.com/first.png ",
		Images: []string{" https://example.com/last.png "},
	}

	aliReq, err := (&TaskAdaptor{}).convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	assert.Equal(t, []AliVideoMedia{
		{Type: "first_frame", URL: "https://example.com/first.png"},
		{Type: "last_frame", URL: "https://example.com/last.png"},
	}, aliReq.Input.Media)
}

func TestConvertToAliRequestWan3RejectsInvalidProtocolCombinations(t *testing.T) {
	tests := []struct {
		name    string
		req     relaycommon.TaskSubmitReq
		wantErr string
	}{
		{
			name: "frame and reference modes are mutually exclusive",
			req: relaycommon.TaskSubmitReq{
				Model: "wan3.0-video",
				Input: map[string]interface{}{
					"media": []interface{}{
						map[string]interface{}{"type": "first_frame", "url": "https://example.com/first.png"},
						map[string]interface{}{"type": "reference_image", "url": "https://example.com/reference.png"},
					},
				},
			},
			wantErr: "cannot be mixed",
		},
		{
			name: "file and link are mutually exclusive",
			req: relaycommon.TaskSubmitReq{
				Model: "wan3.0-video",
				Input: map[string]interface{}{
					"media": []interface{}{
						map[string]interface{}{"type": "file", "url": "https://example.com/reference.pdf"},
						map[string]interface{}{"type": "link", "url": "https://example.com/article"},
					},
				},
			},
			wantErr: "one file or one link",
		},
		{
			name: "last frame requires first frame",
			req: relaycommon.TaskSubmitReq{
				Model: "wan3.0-video",
				Input: map[string]interface{}{
					"media": []interface{}{
						map[string]interface{}{"type": "last_frame", "url": "https://example.com/last.png"},
					},
				},
			},
			wantErr: "requires first_frame",
		},
		{
			name: "duration above limit",
			req: relaycommon.TaskSubmitReq{
				Model:    "wan3.0-video",
				Prompt:   "too long",
				Duration: 31,
			},
			wantErr: "between 2 and 30 seconds",
		},
		{
			name: "unsupported resolution",
			req: relaycommon.TaskSubmitReq{
				Model:  "wan3.0-video",
				Prompt: "unsupported resolution",
				Size:   "4k",
			},
			wantErr: "resolution must be",
		},
		{
			name: "metadata cannot bypass duration limit",
			req: relaycommon.TaskSubmitReq{
				Model:  "wan3.0-video",
				Prompt: "metadata override",
				Metadata: map[string]interface{}{
					"parameters": map[string]interface{}{"duration": 31},
				},
			},
			wantErr: "between 2 and 30 seconds",
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := (&TaskAdaptor{}).convertToAliRequest(testRelayInfo(), testCase.req)
			require.ErrorContains(t, err, testCase.wantErr)
		})
	}
}

func TestPrepareBillingRequestWan3UsesBoundedReservation(t *testing.T) {
	tests := []struct {
		name                string
		req                 relaycommon.TaskSubmitReq
		wantDuration        int
		wantBillingDuration int
		wantVideo           bool
	}{
		{
			name: "native reference video keeps requested five-second duration",
			req: relaycommon.TaskSubmitReq{
				Model: "wan3.0-video-prime",
				Input: map[string]any{
					"media": []any{map[string]any{"type": "reference_video", "url": "https://example.com/reference.mp4"}},
				},
				Parameters: map[string]any{"duration": 5, "resolution": "720P"},
			},
			wantDuration:        30,
			wantBillingDuration: 5,
			wantVideo:           true,
		},
		{
			name:                "default output duration",
			req:                 relaycommon.TaskSubmitReq{Model: "wan3.0-video", Prompt: "default duration"},
			wantDuration:        5,
			wantBillingDuration: 5,
		},
		{
			name: "known duration",
			req: relaycommon.TaskSubmitReq{
				Model:    "wan3.0-video",
				Prompt:   "fixed duration",
				Duration: 12,
				Size:     "480p",
			},
			wantDuration:        12,
			wantBillingDuration: 12,
		},
		{
			name: "smart duration reserves protocol maximum",
			req: relaycommon.TaskSubmitReq{
				Model:    "wan3.0-video",
				Prompt:   "smart duration",
				Duration: -1,
			},
			wantDuration:        30,
			wantBillingDuration: -1,
		},
		{
			name: "reference video reserves total-duration maximum",
			req: relaycommon.TaskSubmitReq{
				Model:  "wan3.0-video",
				Prompt: "Video 1 continues",
				Input: map[string]interface{}{
					"media": []interface{}{
						map[string]interface{}{"type": "reference_video", "url": "https://example.com/reference.mp4"},
					},
				},
				Duration: 10,
			},
			wantDuration:        30,
			wantBillingDuration: 10,
			wantVideo:           true,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Set("task_request", testCase.req)
			info := testRelayInfo()

			err := (&TaskAdaptor{}).PrepareBillingRequest(ctx, info)

			require.NoError(t, err)
			require.NotNil(t, info.TaskRelayInfo)
			assert.Equal(t, relaycommon.TaskBillingUsageTypeVideoDuration, info.TaskRelayInfo.BillingUsageType)
			assert.Equal(t, testCase.wantBillingDuration, info.TaskRelayInfo.BillingDuration)
			require.NotNil(t, info.TaskRelayInfo.BillingInputHasVideo)
			assert.Equal(t, testCase.wantVideo, *info.TaskRelayInfo.BillingInputHasVideo)
			var billingInput relaycommon.VideoTaskBillingInput
			require.NoError(t, common.Unmarshal(info.BillingRequestInput.Body, &billingInput))
			assert.Equal(t, float64(testCase.wantDuration), billingInput.Duration)
			assert.Equal(t, testCase.wantVideo, billingInput.InputHasVideo)
		})
	}
}

func TestParseTaskResultWan3ExtractsAllBillingResolutions(t *testing.T) {
	task := &model.Task{Properties: model.Properties{OriginModelName: "wan3.0-video"}}
	for _, resolution := range []string{"480", "720", "1080"} {
		t.Run(resolution+"p", func(t *testing.T) {
			result, err := (&TaskAdaptor{}).ParseTaskResultForTask([]byte(`{
				"output":{"task_id":"task-upstream","task_status":"SUCCEEDED","video_url":"https://example.com/video.mp4"},
				"usage":{"duration":30.0,"input_video_duration":15.0,"output_video_duration":15.0,"video_count":1,"SR":`+resolution+`}
			}`), task)

			require.NoError(t, err)
			assert.Equal(t, float64(30), result.BillingDuration)
			assert.Equal(t, resolution+"p", result.BillingResolution)
		})
	}
}

func TestParseTaskResultWan3PreservesFractionalBillingDuration(t *testing.T) {
	tests := []struct {
		name           string
		usage          string
		wantDuration   float64
		wantResolution string
	}{
		{name: "online input plus output", usage: `"duration":10.1,"input_video_duration":5.1,"output_video_duration":5,"SR":720`, wantDuration: 10.1, wantResolution: "720p"},
		{name: "numeric string", usage: `"duration":"10.1","SR":"480"`, wantDuration: 10.1, wantResolution: "480p"},
		{name: "near protocol maximum", usage: `"duration":29.99,"SR":1080`, wantDuration: 29.99, wantResolution: "1080p"},
		{name: "missing duration", usage: `"SR":720`},
		{name: "below protocol minimum", usage: `"duration":1.99,"SR":720`},
		{name: "above protocol maximum", usage: `"duration":30.01,"SR":720`},
		{name: "negative duration", usage: `"duration":-10.1,"SR":720`},
		{name: "not a number", usage: `"duration":"NaN","SR":720`},
		{name: "infinite duration", usage: `"duration":"+Inf","SR":720`},
		{name: "unsupported resolution", usage: `"duration":10.1,"SR":4320`},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			// 保留生产回包的小数总时长；别名模型也必须按最终上游模型选择用量边界。
			task := &model.Task{Properties: model.Properties{OriginModelName: "customer-video", UpstreamModelName: "wan3.0-video-prime"}}
			result, err := (&TaskAdaptor{}).ParseTaskResultForTask([]byte(`{
				"output":{"task_status":"SUCCEEDED","video_url":"https://example.com/video.mp4"},
				"usage":{`+testCase.usage+`}
			}`), task)
			require.NoError(t, err)
			assert.Equal(t, string(model.TaskStatusSuccess), result.Status)
			assert.Equal(t, testCase.wantDuration, result.BillingDuration)
			assert.Equal(t, testCase.wantResolution, result.BillingResolution)
			if strings.Contains(testCase.usage, `"input_video_duration"`) {
				require.NotNil(t, result.BillingInputVideoDuration)
				assert.Equal(t, 5.1, *result.BillingInputVideoDuration)
			}
			if strings.Contains(testCase.usage, `"output_video_duration"`) {
				require.NotNil(t, result.BillingOutputVideoDuration)
				assert.Equal(t, 5.0, *result.BillingOutputVideoDuration)
			}
		})
	}
}

func TestParseTaskResultKeepsWan27UsageBounds(t *testing.T) {
	for _, usage := range []string{
		`"duration":30,"SR":1080`,
		`"duration":15,"SR":480`,
	} {
		result, err := (&TaskAdaptor{}).ParseTaskResultForTask([]byte(`{
			"output":{"task_status":"SUCCEEDED","video_url":"https://example.com/video.mp4"},
			"usage":{`+usage+`}
		}`), &model.Task{Properties: model.Properties{OriginModelName: "wan2.7-t2v"}})

		require.NoError(t, err)
		assert.Zero(t, result.BillingDuration)
		assert.Empty(t, result.BillingResolution)
	}
}
