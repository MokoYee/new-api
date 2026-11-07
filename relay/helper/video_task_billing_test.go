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

			var normalized relaycommon.VideoTaskBillingInput
			require.NoError(t, common.Unmarshal(info.BillingRequestInput.Body, &normalized))
			assert.Equal(t, testCase.wantResolution, normalized.Resolution)
			assert.Equal(t, float64(testCase.wantDuration), normalized.Duration)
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

func TestRequiresTieredVideoTaskBillingUsesProtocolBoundary(t *testing.T) {
	testCases := []struct {
		name        string
		path        string
		channelType int
		want        bool
	}{
		{name: "unified route supports future adapter", path: "/api/v3/contents/generations/tasks", channelType: constant.ChannelTypeGenericVideo, want: true},
		{name: "turbo compatible private route", path: "/v1/video/generations", channelType: constant.ChannelTypeTurboVideo, want: true},
		{name: "vvdance compatible private route", path: "/v1/video/generations", channelType: constant.ChannelTypeVVDance, want: true},
		{name: "ecloud compatible private route", path: "/v1/video/generations", channelType: constant.ChannelTypeECloudDance, want: true},
		{name: "byteplus dance unified route", path: "/api/v3/contents/generations/tasks", channelType: constant.ChannelTypeBytePlusDance, want: true},
		{name: "seedanceBearer compatible private route", path: "/v1/video/generations", channelType: constant.ChannelTypeSeedanceBearer, want: true},
		{name: "sophnet compatible private route", path: "/v1/video/generations", channelType: constant.ChannelTypeSophnet, want: true},
		{name: "unrelated private video adapter", path: "/v1/video/generations", channelType: constant.ChannelTypeGenericVideo, want: false},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, testCase.path, nil)
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{ChannelType: testCase.channelType},
			}

			assert.Equal(t, testCase.want, requiresTieredVideoTaskBilling(ctx, info))
		})
	}
}
