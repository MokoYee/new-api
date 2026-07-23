package vvdance

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateRequestAllowsContentAndSmartDuration(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(`{"model":"dreamina-seedance-2-0","content":[{"type":"text","text":"hello"}],"duration":-1}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	adaptor := &TaskAdaptor{}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ApiKey: "api-key|api-secret"}})

	taskErr := adaptor.ValidateRequestAndSetAction(ctx, info)
	require.Nil(t, taskErr)
	assert.Equal(t, "api-key", info.TaskRelayInfo.PollingKey)
}

func TestValidateRequestEnforcesVVDanceDurationBounds(t *testing.T) {
	testCases := []struct {
		name      string
		duration  int
		wantError bool
	}{
		{name: "smart", duration: -1},
		{name: "minimum", duration: 4},
		{name: "maximum", duration: 15},
		{name: "below minimum", duration: 3, wantError: true},
		{name: "above maximum", duration: 16, wantError: true},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(fmt.Sprintf(
				`{"model":"doubao-seedance-2-0-mini-260615","content":[{"type":"text","text":"hello"}],"duration":%d}`,
				testCase.duration,
			)))
			ctx.Request.Header.Set("Content-Type", "application/json")
			info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
			adaptor := &TaskAdaptor{}
			adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ApiKey: "api-key|api-secret"}})

			taskErr := adaptor.ValidateRequestAndSetAction(ctx, info)
			if testCase.wantError {
				require.NotNil(t, taskErr)
				assert.Equal(t, "invalid_duration", taskErr.Code)
				return
			}
			require.Nil(t, taskErr)
		})
	}
}

func TestEstimateBillingUsesOfficialVVDancePricingTiers(t *testing.T) {
	testCases := []struct {
		name       string
		model      string
		resolution string
		hasVideo   bool
		wantRatio  float64
	}{
		{name: "doubao standard 720 image", model: "doubao-seedance-2-0-260128", resolution: "720p", wantRatio: 0.046 / 0.051},
		{name: "doubao standard 720 video", model: "doubao-seedance-2-0-260128", resolution: "720p", hasVideo: true, wantRatio: 0.028 / 0.051},
		{name: "doubao standard 1080 image", model: "doubao-seedance-2-0-260128", resolution: "1080p", wantRatio: 1},
		{name: "doubao standard 1080 video", model: "doubao-seedance-2-0-260128", resolution: "1080p", hasVideo: true, wantRatio: 0.031 / 0.051},
		{name: "doubao fast image", model: "doubao-seedance-2-0-fast-260128", resolution: "720p", wantRatio: 1},
		{name: "doubao fast video", model: "doubao-seedance-2-0-fast-260128", resolution: "720p", hasVideo: true, wantRatio: 0.022 / 0.037},
		{name: "doubao mini image", model: "doubao-seedance-2-0-mini-260615", resolution: "480p", wantRatio: 1},
		{name: "doubao mini video", model: "doubao-seedance-2-0-mini-260615", resolution: "480p", hasVideo: true, wantRatio: 0.014 / 0.023},
		{name: "dreamina standard 720 image", model: "dreamina-seedance-2-0-260128", resolution: "720p", wantRatio: 7.0 / 7.7},
		{name: "dreamina standard 720 video", model: "dreamina-seedance-2-0-260128", resolution: "720p", hasVideo: true, wantRatio: 4.3 / 7.7},
		{name: "dreamina standard 1080 image", model: "dreamina-seedance-2-0-260128", resolution: "1080p", wantRatio: 1},
		{name: "dreamina standard 1080 video", model: "dreamina-seedance-2-0-260128", resolution: "1080p", hasVideo: true, wantRatio: 4.7 / 7.7},
		{name: "dreamina fast image", model: "dreamina-seedance-2-0-fast-260128", resolution: "720p", wantRatio: 1},
		{name: "dreamina fast video", model: "dreamina-seedance-2-0-fast-260128", resolution: "720p", hasVideo: true, wantRatio: 3.3 / 5.6},
		{name: "dreamina mini image", model: "dreamina-seedance-2-0-mini-260615", resolution: "720p", wantRatio: 1},
		{name: "dreamina mini video", model: "dreamina-seedance-2-0-mini-260615", resolution: "720p", hasVideo: true, wantRatio: 2.1 / 3.5},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			contentType := "image_url"
			if testCase.hasVideo {
				contentType = "video_url"
			}
			body := fmt.Sprintf(
				`{"model":"public-model","content":[{"type":"text","text":"hello"},{"type":"%s"}],"resolution":"%s","duration":4}`,
				contentType,
				testCase.resolution,
			)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(body))
			ctx.Request.Header.Set("Content-Type", "application/json")
			info := &relaycommon.RelayInfo{
				ChannelMeta:   &relaycommon.ChannelMeta{ApiKey: "api-key|api-secret", UpstreamModelName: testCase.model},
				TaskRelayInfo: &relaycommon.TaskRelayInfo{},
			}
			adaptor := &TaskAdaptor{}
			adaptor.Init(info)
			require.Nil(t, adaptor.ValidateRequestAndSetAction(ctx, info))

			ratios := adaptor.EstimateBilling(ctx, info)

			assert.InDelta(t, testCase.wantRatio, ratios["vvdance_tier"], 1e-9)
			assert.Equal(t, testCase.resolution, info.TaskRelayInfo.BillingResolution)
			assert.Equal(t, 4, info.TaskRelayInfo.BillingDuration)
			require.NotNil(t, info.TaskRelayInfo.BillingInputHasVideo)
			assert.Equal(t, testCase.hasVideo, *info.TaskRelayInfo.BillingInputHasVideo)
		})
	}
}

func TestBuildRequestBodyPreservesExplicitFalseAndMapsModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(`{"model":"public","content":[{"type":"text","text":"hello"}],"generate_audio":false}`))
	ctx.Request.Header.Set("Content-Type", "application/json")

	body, err := (&TaskAdaptor{}).BuildRequestBody(ctx, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{IsModelMapped: true, UpstreamModelName: "upstream"}})
	require.NoError(t, err)
	data, err := io.ReadAll(body)
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"upstream","content":[{"type":"text","text":"hello"}],"generate_audio":false}`, string(data))
}

func TestBuildRequestHeaderAlwaysUsesJSONAndAPIKeyOnly(t *testing.T) {
	adaptor := &TaskAdaptor{apiKey: "api-key"}
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", nil)
	ctx.Request.Header.Set("Content-Type", "text/plain")
	req := httptest.NewRequest(http.MethodPost, "https://upstream.example.com", nil)

	require.NoError(t, adaptor.BuildRequestHeader(ctx, req, nil))
	assert.Equal(t, "application/json", req.Header.Get("Content-Type"))
	assert.Equal(t, "application/json", req.Header.Get("Accept"))
	assert.Equal(t, "Bearer api-key", req.Header.Get("Authorization"))
	assert.NotContains(t, req.Header.Get("Authorization"), "api-secret")
}

func TestParseTaskResultUsesCompletionTokens(t *testing.T) {
	result, err := (&TaskAdaptor{}).ParseTaskResult([]byte(`{"status":"succeeded","content":{"video_url":"https://example.com/video.mp4"},"usage":{"completion_tokens":110000,"total_tokens":120000}}`))
	require.NoError(t, err)
	assert.Equal(t, string(model.TaskStatusSuccess), result.Status)
	assert.Equal(t, 110000, result.CompletionTokens)
	assert.Equal(t, 120000, result.TotalTokens)
}

func TestDoResponsePrefersTaskID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(`{"id":"internal-id","task_id":"task-real"}`))}

	taskID, _, taskErr := (&TaskAdaptor{}).DoResponse(ctx, resp, &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task-public"}})
	require.Nil(t, taskErr)
	assert.Equal(t, "task-real", taskID)
}

func TestConfirmedMissingVideoAssetBindingsUsesVVDanceContracts(t *testing.T) {
	bindings := map[string]string{"asset-public": "asset-upstream"}
	tests := []struct {
		name    string
		message string
		want    bool
	}{
		{
			name:    "vvdance local asset missing",
			message: `{"success":false,"error":{"code":"LOCAL_ASSET_NOT_FOUND","message":"content[1] referenced local asset is missing: asset://asset-upstream"}}`,
			want:    true,
		},
		{
			name:    "underlying ark asset missing",
			message: `{"error":{"code":"InvalidParameter","message":"The specified asset asset-upstream is not found"}}`,
			want:    true,
		},
		{
			name:    "different local asset missing",
			message: `{"success":false,"error":{"code":"LOCAL_ASSET_NOT_FOUND","message":"content[1] referenced local asset is missing: asset://asset-other"}}`,
		},
		{
			name:    "source URL import failed asynchronously",
			message: `{"error":{"code":"LOCAL_ASSET_IMPORT_FAILED","message":"Failed to download media from the provided URL"}}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			taskErr := &dto.TaskError{
				Code:       "fail_to_fetch_task",
				Message:    test.message,
				StatusCode: http.StatusBadRequest,
			}
			require.Equal(t, test.want, len(confirmedMissingVideoAssetBindings(taskErr, bindings)) > 0)
		})
	}
}

func TestConfirmedMissingVideoAssetBindingsRejectsVVDanceErrorBoundary(t *testing.T) {
	message := `{"success":false,"error":{"code":"LOCAL_ASSET_NOT_FOUND","message":"content[1] referenced local asset is missing: asset://asset-upstream"}}`
	tests := []struct {
		name       string
		code       string
		message    string
		statusCode int
	}{
		{name: "local validation error", code: "invalid_request", message: message, statusCode: http.StatusBadRequest},
		{name: "upstream server error", code: "fail_to_fetch_task", message: message, statusCode: http.StatusServiceUnavailable},
		{name: "unstructured response", code: "fail_to_fetch_task", message: "asset-upstream is missing", statusCode: http.StatusBadRequest},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			taskErr := &dto.TaskError{
				Code:       test.code,
				Message:    test.message,
				StatusCode: test.statusCode,
			}
			require.Nil(t, confirmedMissingVideoAssetBindings(taskErr, map[string]string{"asset-public": "asset-upstream"}))
		})
	}
}

func TestParseTaskResultPreservesFailureCodeAndMessage(t *testing.T) {
	result, err := (&TaskAdaptor{}).ParseTaskResult([]byte(`{"status":"expired","error":{"code":"TASK_EXPIRED","message":"result expired"}}`))
	require.NoError(t, err)
	assert.Equal(t, string(model.TaskStatusFailure), result.Status)
	assert.Equal(t, "TASK_EXPIRED: result expired", result.Reason)
}

func TestParseTaskResultTreatsErrorPayloadAsFailure(t *testing.T) {
	adaptor := &TaskAdaptor{}

	result, err := adaptor.ParseTaskResult([]byte(`{"code":"UNAUTHORIZED","message":"invalid credential"}`))
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusFailure, result.Status)
	assert.Equal(t, "UNAUTHORIZED: invalid credential", result.Reason)
}

func TestParseTaskResultRejectsSuccessWithoutVideoURL(t *testing.T) {
	adaptor := &TaskAdaptor{}

	_, err := adaptor.ParseTaskResult([]byte(`{"status":"succeeded","usage":{"completion_tokens":110000}}`))
	require.ErrorContains(t, err, "content.video_url")
}

func TestParseTaskResultRejectsSuccessWithoutCompletionTokens(t *testing.T) {
	adaptor := &TaskAdaptor{}

	_, err := adaptor.ParseTaskResult([]byte(`{"status":"succeeded","content":{"video_url":"https://example.com/video.mp4"},"usage":{"total_tokens":110000}}`))
	require.ErrorContains(t, err, "usage.completion_tokens")
}

func TestParseTaskResultRejectsInvalidJSON(t *testing.T) {
	adaptor := &TaskAdaptor{}

	_, err := adaptor.ParseTaskResult([]byte(`<html>proxy error</html>`))
	require.ErrorContains(t, err, "invalid task response body")
}

func TestFetchTaskReturnsRetryableStatusAsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v3/contents/generations/tasks/task%2Funsafe", r.URL.EscapedPath())
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"code":"RATE_LIMITED","message":"retry later"}`))
	}))
	defer server.Close()

	adaptor := &TaskAdaptor{}
	resp, err := adaptor.FetchTask(server.URL, "api-key", map[string]any{"task_id": "task/unsafe"}, "")
	require.ErrorContains(t, err, "retryable HTTP 429")
	assert.Nil(t, resp)
}

func TestFetchTaskNormalizesTerminalHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	adaptor := &TaskAdaptor{}
	resp, err := adaptor.FetchTask(server.URL, "api-key", map[string]any{"task_id": "missing"}, "")
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	result, err := adaptor.ParseTaskResult(body)
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusFailure, result.Status)
	assert.Equal(t, "HTTP_404: upstream task query failed", result.Reason)
}
