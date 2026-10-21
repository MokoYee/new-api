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
	relaykitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBuildRequestHeaderSetsDataInspectionOnlyWhenChannelEnablesIt(t *testing.T) {
	tests := []struct {
		name               string
		url                string
		disableInspection  bool
		wantDataInspection bool
	}{
		{
			name: "Singapore endpoint defaults to inspection enabled",
			url:  "https://dashscope-intl.aliyuncs.com/api/v1/services/aigc/video-generation/video-synthesis",
		},
		{
			name:               "authorized Singapore workspace disables inspection",
			url:                "https://workspace-123.ap-southeast-1.maas.aliyuncs.com/api/v1/services/aigc/video-generation/video-synthesis",
			disableInspection:  true,
			wantDataInspection: true,
		},
		{
			name:               "authorized Beijing workspace disables inspection",
			url:                "https://workspace-123.cn-beijing.maas.aliyuncs.com/api/v1/services/aigc/video-generation/video-synthesis",
			disableInspection:  true,
			wantDataInspection: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			adaptor := &TaskAdaptor{}
			adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType: constant.ChannelTypeAli,
				ApiKey:      "test-key",
				ChannelOtherSettings: relaykitdto.ChannelOtherSettings{
					DisableDataInspection: tt.disableInspection,
				},
			}})
			req := httptest.NewRequest(http.MethodPost, tt.url, nil)
			req.Header.Set("X-DashScope-DataInspection", "stale-value")

			err := adaptor.BuildRequestHeader(nil, req, nil)

			require.NoError(t, err)
			require.Equal(t, "Bearer test-key", req.Header.Get("Authorization"))
			require.Equal(t, "application/json", req.Header.Get("Content-Type"))
			require.Equal(t, "enable", req.Header.Get("X-DashScope-Async"))
			if tt.wantDataInspection {
				require.Equal(t, `{"input":"disable","output":"disable"}`, req.Header.Get("X-DashScope-DataInspection"))
			} else {
				require.Empty(t, req.Header.Get("X-DashScope-DataInspection"))
			}
		})
	}
}

func TestNormalizeAliTaskBaseURLSupportsCompatibleModeEndpoint(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		want    string
	}{
		{
			name:    "workspace root",
			baseURL: "https://workspace.cn-beijing.maas.aliyuncs.com/",
			want:    "https://workspace.cn-beijing.maas.aliyuncs.com",
		},
		{
			name:    "compatible mode endpoint",
			baseURL: "https://workspace.cn-beijing.maas.aliyuncs.com/compatible-mode/v1",
			want:    "https://workspace.cn-beijing.maas.aliyuncs.com",
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			baseURL, err := normalizeAliTaskBaseURL(testCase.baseURL)
			require.NoError(t, err)
			require.Equal(t, testCase.want, baseURL)
		})
	}
}

func TestBuildRequestURLUsesWorkspaceRootForCompatibleModeEndpoint(t *testing.T) {
	adaptor := &TaskAdaptor{baseURL: "https://workspace.cn-beijing.maas.aliyuncs.com/compatible-mode/v1"}

	requestURL, err := adaptor.BuildRequestURL(&relaycommon.RelayInfo{})

	require.NoError(t, err)
	require.Equal(t,
		"https://workspace.cn-beijing.maas.aliyuncs.com/api/v1/services/aigc/video-generation/video-synthesis",
		requestURL,
	)
}

func testRelayInfo() *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{},
	}
}

func TestConvertToAliRequestWan27I2VBuildsMediaFromImage(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:    "wan2.7-i2v",
		Prompt:   "animate the first frame",
		Image:    "https://example.com/first.png",
		Size:     "720p",
		Duration: 10,
	}

	aliReq, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	require.Equal(t, "wan2.7-i2v", aliReq.Model)
	require.Equal(t, "720P", aliReq.Parameters.Resolution)
	require.Equal(t, 10, aliReq.Parameters.Duration)
	require.Equal(t, []AliVideoMedia{
		{Type: "first_frame", URL: "https://example.com/first.png"},
	}, aliReq.Input.Media)
	require.Empty(t, aliReq.Input.ImgURL)

	body, err := common.Marshal(aliReq)
	require.NoError(t, err)
	require.Contains(t, string(body), `"media"`)
	require.NotContains(t, string(body), `"img_url"`)
}

func TestConvertToAliRequestWan27I2VUsesOfficialDefaults(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:  "wan2.7-i2v-2026-04-25",
		Prompt: "animate the first frame",
		Image:  "https://example.com/first.png",
	}

	aliReq, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	require.Equal(t, "1080P", aliReq.Parameters.Resolution)
	require.Equal(t, 5, aliReq.Parameters.Duration)
}

func TestPrepareBillingRequestWan27I2VMarksDurationSettlement(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("task_request", relaycommon.TaskSubmitReq{
		Model: "wan2.7-i2v-2026-04-25",
		Image: "https://example.com/first.png",
	})
	info := testRelayInfo()

	err := (&TaskAdaptor{}).PrepareBillingRequest(c, info)

	require.NoError(t, err)
	require.NotNil(t, info.TaskRelayInfo)
	require.Equal(t, relaycommon.TaskBillingUsageTypeVideoDuration, info.TaskRelayInfo.BillingUsageType)
	require.Equal(t, "1080p", info.TaskRelayInfo.BillingResolution)
	require.Equal(t, 5, info.TaskRelayInfo.BillingDuration)
}

func TestConvertToAliRequestWan27T2VUsesOfficialDefaults(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:  "wan2.7-t2v-2026-06-12",
		Prompt: "a cinematic sunrise",
	}

	aliReq, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	require.Equal(t, "1080P", aliReq.Parameters.Resolution)
	require.Equal(t, "16:9", aliReq.Parameters.Ratio)
	require.Equal(t, 5, aliReq.Parameters.Duration)
	require.Empty(t, aliReq.Parameters.Size)
}

func TestConvertToAliRequestWan27T2VMapsLegacySizeToOfficialParameters(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:    "wan2.7-t2v",
		Prompt:   "a cinematic sunrise",
		Size:     "1280*720",
		Duration: 10,
	}

	aliReq, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	require.Equal(t, "720P", aliReq.Parameters.Resolution)
	require.Equal(t, "16:9", aliReq.Parameters.Ratio)
	require.Equal(t, 10, aliReq.Parameters.Duration)
	require.Empty(t, aliReq.Parameters.Size)
}

func TestConvertToAliRequestWan27R2VPreservesNativeMedia(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:  "wan2.7-r2v-2026-06-12",
		Prompt: "Video 1 walks into Image 1",
		Input: map[string]interface{}{
			"media": []interface{}{
				map[string]interface{}{
					"type":            "reference_video",
					"url":             "https://example.com/reference.mp4",
					"reference_voice": "https://example.com/voice.mp3",
				},
			},
		},
		Parameters: map[string]interface{}{
			"resolution": "720P",
			"ratio":      "9:16",
			"duration":   10,
		},
	}

	aliReq, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	require.Equal(t, "720P", aliReq.Parameters.Resolution)
	require.Equal(t, "9:16", aliReq.Parameters.Ratio)
	require.Equal(t, 10, aliReq.Parameters.Duration)
	require.Equal(t, []AliVideoMedia{
		{
			Type:           "reference_video",
			URL:            "https://example.com/reference.mp4",
			ReferenceVoice: "https://example.com/voice.mp3",
		},
	}, aliReq.Input.Media)
}

func TestPrepareBillingRequestWan27ModelsUsesBillableDuration(t *testing.T) {
	tests := []struct {
		name           string
		req            relaycommon.TaskSubmitReq
		wantResolution string
		wantDuration   int
		wantVideo      bool
	}{
		{
			name: "text to video",
			req: relaycommon.TaskSubmitReq{
				Model:  "wan2.7-t2v",
				Prompt: "a cinematic sunrise",
			},
			wantResolution: "1080p",
			wantDuration:   5,
		},
		{
			name: "image to video continuation",
			req: relaycommon.TaskSubmitReq{
				Model:  "wan2.7-i2v",
				Prompt: "continue the clip",
				Input: map[string]interface{}{
					"media": []interface{}{
						map[string]interface{}{
							"type": "first_clip",
							"url":  "https://example.com/first.mp4",
						},
					},
				},
				Duration: 15,
			},
			wantResolution: "1080p",
			wantDuration:   15,
			wantVideo:      true,
		},
		{
			name: "reference image to video",
			req: relaycommon.TaskSubmitReq{
				Model:  "wan2.7-r2v",
				Prompt: "Image 1 starts dancing",
				Input: map[string]interface{}{
					"media": []interface{}{
						map[string]interface{}{
							"type": "reference_image",
							"url":  "https://example.com/reference.png",
						},
					},
				},
			},
			wantResolution: "1080p",
			wantDuration:   5,
		},
		{
			name: "reference video reserves capped input duration",
			req: relaycommon.TaskSubmitReq{
				Model:  "wan2.7-r2v",
				Prompt: "Video 1 starts dancing",
				Input: map[string]interface{}{
					"media": []interface{}{
						map[string]interface{}{
							"type": "reference_video",
							"url":  "https://example.com/reference.mp4",
						},
					},
				},
				Duration: 10,
			},
			wantResolution: "1080p",
			wantDuration:   15,
			wantVideo:      true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Set("task_request", test.req)
			info := testRelayInfo()

			err := (&TaskAdaptor{}).PrepareBillingRequest(ctx, info)

			require.NoError(t, err)
			require.NotNil(t, info.TaskRelayInfo)
			require.NotNil(t, info.BillingRequestInput)
			require.Equal(t, relaycommon.TaskBillingUsageTypeVideoDuration, info.TaskRelayInfo.BillingUsageType)
			require.Equal(t, test.wantResolution, info.TaskRelayInfo.BillingResolution)
			require.Equal(t, test.wantDuration, info.TaskRelayInfo.BillingDuration)
			require.NotNil(t, info.TaskRelayInfo.BillingInputHasVideo)
			require.Equal(t, test.wantVideo, *info.TaskRelayInfo.BillingInputHasVideo)
			var billingInput relaycommon.VideoTaskBillingInput
			require.NoError(t, common.Unmarshal(info.BillingRequestInput.Body, &billingInput))
			require.Equal(t, test.wantResolution, billingInput.Resolution)
			require.Equal(t, float64(test.wantDuration), billingInput.Duration)
			require.Equal(t, test.wantVideo, billingInput.InputHasVideo)
		})
	}
}

func TestConvertToAliRequestWan27R2VValidatesMediaSpecificDuration(t *testing.T) {
	tests := []struct {
		name    string
		req     relaycommon.TaskSubmitReq
		wantErr string
	}{
		{
			name: "requires reference media",
			req: relaycommon.TaskSubmitReq{
				Model:  "wan2.7-r2v",
				Prompt: "missing reference",
			},
			wantErr: "requires reference_image or reference_video",
		},
		{
			name: "reference video limits output duration to ten seconds",
			req: relaycommon.TaskSubmitReq{
				Model:  "wan2.7-r2v",
				Prompt: "Video 1 starts dancing",
				Input: map[string]interface{}{
					"media": []interface{}{
						map[string]interface{}{
							"type": "reference_video",
							"url":  "https://example.com/reference.mp4",
						},
					},
				},
				Duration: 11,
			},
			wantErr: "duration must be between 2 and 10 seconds",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := (&TaskAdaptor{}).convertToAliRequest(testRelayInfo(), test.req)

			require.ErrorContains(t, err, test.wantErr)
		})
	}
}

func TestConvertToAliRequestWan27I2VRejectsInvalidBillingParameters(t *testing.T) {
	tests := []struct {
		name string
		req  relaycommon.TaskSubmitReq
	}{
		{
			name: "unsupported resolution",
			req: relaycommon.TaskSubmitReq{
				Model:  "wan2.7-i2v",
				Prompt: "animate",
				Image:  "https://example.com/first.png",
				Size:   "4k",
			},
		},
		{
			name: "duration above official limit",
			req: relaycommon.TaskSubmitReq{
				Model:    "wan2.7-i2v",
				Prompt:   "animate",
				Image:    "https://example.com/first.png",
				Duration: 16,
			},
		},
		{
			name: "metadata cannot bypass duration validation",
			req: relaycommon.TaskSubmitReq{
				Model:  "wan2.7-i2v",
				Prompt: "animate",
				Image:  "https://example.com/first.png",
				Metadata: map[string]interface{}{
					"parameters": map[string]interface{}{"duration": 16},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := (&TaskAdaptor{}).convertToAliRequest(testRelayInfo(), tt.req)
			require.Error(t, err)
		})
	}
}

func TestConvertToAliRequestWan27I2VBuildsFirstAndLastFrameFromImages(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:  "wan2.7-i2v",
		Prompt: "interpolate between frames",
		Images: []string{
			"https://example.com/first.png",
			"https://example.com/last.png",
		},
	}

	aliReq, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	require.Equal(t, []AliVideoMedia{
		{Type: "first_frame", URL: "https://example.com/first.png"},
		{Type: "last_frame", URL: "https://example.com/last.png"},
	}, aliReq.Input.Media)
}

func TestConvertToAliRequestWan27I2VPrefersImageBeforeImagesAndInputReference(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:          "wan2.7-i2v",
		Prompt:         "use the direct image",
		Image:          " https://example.com/direct.png ",
		Images:         []string{"https://example.com/images-first.png", " https://example.com/images-last.png "},
		InputReference: "https://example.com/input-reference.png",
	}

	aliReq, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	require.Equal(t, []AliVideoMedia{
		{Type: "first_frame", URL: "https://example.com/direct.png"},
		{Type: "last_frame", URL: "https://example.com/images-last.png"},
	}, aliReq.Input.Media)
}

func TestConvertToAliRequestWan27I2VFallsBackToFirstNonEmptyImage(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:  "wan2.7-i2v",
		Prompt: "skip blank images",
		Image:  " ",
		Images: []string{
			" ",
			" https://example.com/first.png ",
			" https://example.com/last.png ",
		},
		InputReference: "https://example.com/input-reference.png",
	}

	aliReq, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	require.Equal(t, []AliVideoMedia{
		{Type: "first_frame", URL: "https://example.com/first.png"},
		{Type: "last_frame", URL: "https://example.com/last.png"},
	}, aliReq.Input.Media)
}

func TestConvertToAliRequestWan27I2VKeepsExplicitMetadataMedia(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:          "wan2.7-i2v",
		Prompt:         "continue the clip",
		Image:          "https://example.com/direct.png",
		Images:         []string{"https://example.com/images-first.png", "https://example.com/images-last.png"},
		InputReference: "https://example.com/input-reference.png",
		Metadata: map[string]interface{}{
			"input": map[string]interface{}{
				"media": []interface{}{
					map[string]interface{}{
						"type": "first_clip",
						"url":  "https://example.com/input.mp4",
					},
				},
			},
		},
	}

	aliReq, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	require.Equal(t, []AliVideoMedia{
		{Type: "first_clip", URL: "https://example.com/input.mp4"},
	}, aliReq.Input.Media)
	require.Empty(t, aliReq.Input.ImgURL)

	body, err := common.Marshal(aliReq)
	require.NoError(t, err)
	require.Contains(t, string(body), `"media"`)
	require.NotContains(t, string(body), `"img_url"`)
}

func TestConvertToAliRequestWan27I2VRequiresMedia(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:  "wan2.7-i2v",
		Prompt: "animate without a frame",
	}

	_, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "requires image"))
}

func TestConvertToAliRequestWan25I2VKeepsLegacyImgURL(t *testing.T) {
	adaptor := &TaskAdaptor{}
	req := relaycommon.TaskSubmitReq{
		Model:  "wan2.5-i2v-preview",
		Prompt: "animate the first frame",
		Image:  "https://example.com/first.png",
	}

	aliReq, err := adaptor.convertToAliRequest(testRelayInfo(), req)

	require.NoError(t, err)
	require.Equal(t, "https://example.com/first.png", aliReq.Input.ImgURL)
	require.Empty(t, aliReq.Input.Media)

	body, err := common.Marshal(aliReq)
	require.NoError(t, err)
	require.Contains(t, string(body), `"img_url"`)
	require.NotContains(t, string(body), `"media"`)
}

func TestParseTaskResultWan27ExtractsActualBillingUsage(t *testing.T) {
	result, err := (&TaskAdaptor{}).ParseTaskResult([]byte(`{
			"output":{"task_id":"task-upstream","task_status":"SUCCEEDED","video_url":"https://example.com/video.mp4"},
			"usage":{"duration":15.0,"input_video_duration":5.0,"output_video_duration":10.0,"video_count":1,"SR":"720"},
			"request_id":"request-upstream"
		}`))

	require.NoError(t, err)
	require.Equal(t, string(model.TaskStatusSuccess), result.Status)
	require.Equal(t, float64(15), result.BillingDuration)
	require.Equal(t, "720p", result.BillingResolution)
}

func TestParseTaskResultWan27I2VIgnoresInvalidBillingUsage(t *testing.T) {
	result, err := (&TaskAdaptor{}).ParseTaskResult([]byte(`{
		"output":{"task_id":"task-upstream","task_status":"SUCCEEDED","video_url":"https://example.com/video.mp4"},
		"usage":{"duration":9999,"video_count":1,"SR":4096}
	}`))

	require.NoError(t, err)
	require.Zero(t, result.BillingDuration)
	require.Empty(t, result.BillingResolution)
}

func TestParseTaskResultKeepsProviderSpecificUsageOpaque(t *testing.T) {
	result, err := (&TaskAdaptor{}).ParseTaskResult([]byte(`{
		"output":{"task_id":"task-upstream","task_status":"SUCCEEDED","video_url":"https://example.com/video.mp4"},
		"usage":"provider-specific"
	}`))

	require.NoError(t, err)
	require.Equal(t, string(model.TaskStatusSuccess), result.Status)
	require.Equal(t, "https://example.com/video.mp4", result.Url)
	require.Zero(t, result.BillingDuration)
	require.Empty(t, result.BillingResolution)
}
