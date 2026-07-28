package helper

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrepareVideoTaskBillingRequestExtractsCanonicalContext(t *testing.T) {
	testCases := []struct {
		name           string
		body           string
		wantResolution string
		wantDuration   int
		wantVideo      bool
	}{
		{
			name:           "unified request",
			body:           `{"resolution":"1080P","duration":5,"content":[{"type":"text"},{"type":"video_url"}]}`,
			wantResolution: "1080p",
			wantDuration:   5,
			wantVideo:      true,
		},
		{
			name:           "legacy metadata request",
			body:           `{"metadata":{"resolution":"720p","content":[{"type":"image_url"}]}}`,
			wantResolution: "720p",
			wantVideo:      false,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(testCase.body))
			ctx.Request.Header.Set("Content-Type", "application/json")
			info := &relaycommon.RelayInfo{
				ChannelMeta:   &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeTurboVideo},
				TaskRelayInfo: &relaycommon.TaskRelayInfo{},
			}

			require.NoError(t, PrepareVideoTaskBillingRequest(ctx, info))
			assert.Equal(t, testCase.wantResolution, info.TaskRelayInfo.BillingResolution)
			assert.Equal(t, testCase.wantDuration, info.TaskRelayInfo.BillingDuration)
			require.NotNil(t, info.TaskRelayInfo.BillingInputHasVideo)
			assert.Equal(t, testCase.wantVideo, *info.TaskRelayInfo.BillingInputHasVideo)
			require.NotNil(t, info.BillingRequestInput)

			var normalized normalizedVideoTaskBillingRequest
			require.NoError(t, common.Unmarshal(info.BillingRequestInput.Body, &normalized))
			assert.Equal(t, testCase.wantResolution, normalized.Resolution)
			assert.Equal(t, testCase.wantVideo, normalized.InputHasVideo)
			assert.NotContains(t, string(info.BillingRequestInput.Body), "content")
		})
	}
}

func TestPrepareVideoTaskBillingRequestLeavesOtherTaskAdaptersUntouched(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(`{"resolution":"1080p","content":[{"type":"video_url"}]}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	info := &relaycommon.RelayInfo{
		ChannelMeta:   &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeGenericVideo},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{},
	}

	require.NoError(t, PrepareVideoTaskBillingRequest(ctx, info))
	assert.Empty(t, info.TaskRelayInfo.BillingResolution)
	assert.Nil(t, info.TaskRelayInfo.BillingInputHasVideo)
	assert.Nil(t, info.BillingRequestInput)
}

func TestPrepareVideoTaskBillingRequestSupportsFutureUnifiedAdapters(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(`{"resolution":"720p","content":[{"type":"video_url"}]}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	info := &relaycommon.RelayInfo{
		ChannelMeta:   &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeGenericVideo},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{},
	}

	require.NoError(t, PrepareVideoTaskBillingRequest(ctx, info))
	assert.Equal(t, "720p", info.TaskRelayInfo.BillingResolution)
	require.NotNil(t, info.TaskRelayInfo.BillingInputHasVideo)
	assert.True(t, *info.TaskRelayInfo.BillingInputHasVideo)
	assert.NotNil(t, info.BillingRequestInput)
}

func TestLegacySeedanceBillingRatiosPreserveExistingChannels(t *testing.T) {
	testCases := []struct {
		name        string
		channelType int
		model       string
		resolution  string
		hasVideo    bool
		wantRatio   float64
	}{
		{name: "turbo standard 720 image", channelType: constant.ChannelTypeTurboVideo, model: "dreamina-seedance-2-0-260128", resolution: "720p", wantRatio: 7.0 / 4.3},
		{name: "turbo standard 1080 video", channelType: constant.ChannelTypeTurboVideo, model: "dreamina-seedance-2-0-260128", resolution: "1080p", hasVideo: true, wantRatio: 4.7 / 4.3},
		{name: "turbo standard 4k image", channelType: constant.ChannelTypeTurboVideo, model: "dreamina-seedance-2-0", resolution: "4k", wantRatio: 4.0 / 4.3},
		{name: "turbo fast image", channelType: constant.ChannelTypeTurboVideo, model: "dreamina-seedance-2-0-fast-260128", resolution: "720p", wantRatio: 5.6 / 3.3},
		{name: "turbo mini video", channelType: constant.ChannelTypeTurboVideo, model: "dreamina-seedance-2-0-mini-260615", resolution: "480p", hasVideo: true, wantRatio: 1},
		{name: "vvdance doubao standard image", channelType: constant.ChannelTypeVVDance, model: "doubao-seedance-2-0-260128", resolution: "720p", wantRatio: 0.046 / 0.051},
		{name: "vvdance doubao fast video", channelType: constant.ChannelTypeVVDance, model: "doubao-seedance-2-0-fast-260128", resolution: "720p", hasVideo: true, wantRatio: 0.022 / 0.037},
		{name: "vvdance doubao mini video", channelType: constant.ChannelTypeVVDance, model: "doubao-seedance-2-0-mini-260615", resolution: "480p", hasVideo: true, wantRatio: 0.014 / 0.023},
		{name: "vvdance dreamina standard video", channelType: constant.ChannelTypeVVDance, model: "dreamina-seedance-2-0-260128", resolution: "1080p", hasVideo: true, wantRatio: 4.7 / 7.7},
		{name: "vvdance dreamina mini image", channelType: constant.ChannelTypeVVDance, model: "dreamina-seedance-2-0-mini-260615", resolution: "720p", wantRatio: 1},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType:       testCase.channelType,
					UpstreamModelName: testCase.model,
				},
				TaskRelayInfo: &relaycommon.TaskRelayInfo{
					BillingResolution:    testCase.resolution,
					BillingInputHasVideo: common.GetPointer(testCase.hasVideo),
				},
			}

			ratios := LegacySeedanceBillingRatios(info)
			require.Contains(t, ratios, "param_ratio")
			assert.InDelta(t, testCase.wantRatio, ratios["param_ratio"], 1e-9)
		})
	}
}

func TestLegacySeedanceBillingRatiosIgnoreUnknownModel(t *testing.T) {
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeTurboVideo,
			UpstreamModelName: "future-seedance-model",
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			BillingInputHasVideo: common.GetPointer(false),
		},
	}

	assert.Nil(t, LegacySeedanceBillingRatios(info))
}
