package vvdance

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
