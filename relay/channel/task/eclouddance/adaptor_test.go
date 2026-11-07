package eclouddance

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateRequestSetsOnlyVideoPollingCredential(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/v3/contents/generations/tasks",
		strings.NewReader(`{"model":"doubao-seedance-2.5","content":[{"type":"text","text":"test"}],"duration":-1,"omni_reference_task_type":"edit"}`),
	)
	ctx.Request.Header.Set("Content-Type", "application/json")
	info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	adaptor := &TaskAdaptor{}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelBaseUrl: "https://video.example.com/api/v3",
		ApiKey:         "video-key|material-access|material-secret",
	}})

	taskErr := adaptor.ValidateRequestAndSetAction(ctx, info)
	require.Nil(t, taskErr)
	assert.Equal(t, "video-key", info.TaskRelayInfo.PollingKey)
	assert.Equal(t, constant.TaskActionGenerate, info.Action)
	assert.NotContains(t, info.TaskRelayInfo.PollingKey, "material")
}

func TestValidateRequestRejectsUnboundedDuration(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/v3/contents/generations/tasks",
		strings.NewReader(`{"model":"doubao-seedance-2.0","content":[{"type":"text","text":"test"}],"duration":999999}`),
	)
	ctx.Request.Header.Set("Content-Type", "application/json")
	adaptor := &TaskAdaptor{}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelBaseUrl: "https://video.example.com/api/v3",
		ApiKey:         "video-key|material-access|material-secret",
	}})

	taskErr := adaptor.ValidateRequestAndSetAction(ctx, &relaycommon.RelayInfo{})
	require.NotNil(t, taskErr)
	assert.Equal(t, "invalid_request", taskErr.Code)
	assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
}

func TestBuildRequestBodyPreservesOptionalFalseAndMapsConfiguredModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/v3/contents/generations/tasks",
		strings.NewReader(`{"model":"public-model","content":[{"type":"text"}],"generate_audio":false,"watermark":false,"omni_reference_task_type":"reference"}`),
	)
	ctx.Request.Header.Set("Content-Type", "application/json")

	requestBody, err := (&TaskAdaptor{}).BuildRequestBody(ctx, &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{IsModelMapped: true, UpstreamModelName: "doubao-seedance-2.0"},
	})
	require.NoError(t, err)
	body, err := io.ReadAll(requestBody)
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"doubao-seedance-2.0","content":[{"type":"text"}],"generate_audio":false,"watermark":false,"omni_reference_task_type":"reference"}`, string(body))
}

func TestValidateRequestRejectsInvalidOmniReferenceTaskType(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(
		`{"model":"doubao-seedance-2-5","content":[{"type":"text","text":"test"}],"omni_reference_task_type":"editing"}`,
	))
	ctx.Request.Header.Set("Content-Type", "application/json")
	adaptor := &TaskAdaptor{}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelBaseUrl: "https://video.example.com/api/v3",
		ApiKey:         "video-key|material-access|material-secret",
	}})

	taskErr := adaptor.ValidateRequestAndSetAction(ctx, &relaycommon.RelayInfo{})
	require.NotNil(t, taskErr)
	assert.Equal(t, "invalid_omni_reference_task_type", taskErr.Code)
	assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
}

func TestParseResponseReturnsOnlyPlatformTaskIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	resp := &http.Response{
		Header: http.Header{"X-Request-Id": []string{"upstream-request"}},
		Body:   io.NopCloser(strings.NewReader(`{"id":"cgt-upstream","model":"ep-internal"}`)),
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: "doubao-seedance-2.0",
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_public"},
	}

	parsed, taskErr := (&TaskAdaptor{}).ParseResponse(ctx, resp, info)
	require.Nil(t, taskErr)
	require.NotNil(t, parsed)
	assert.Equal(t, "cgt-upstream", parsed.UpstreamTaskID)
	assert.Equal(t, "upstream-request", info.TaskRelayInfo.UpstreamRequestID)
	assert.NotContains(t, recorder.Body.String(), "cgt-upstream")
	assert.NotContains(t, recorder.Body.String(), "ep-internal")
	clientResponse, ok := parsed.ClientResponse.([]byte)
	require.True(t, ok)
	assert.NotContains(t, string(parsed.TaskData), "cgt-upstream")
	assert.NotContains(t, string(parsed.TaskData), "ep-internal")
	assert.JSONEq(t, string(clientResponse), string(parsed.TaskData))

	var publicResponse dto.OpenAIVideo
	require.NoError(t, common.Unmarshal(parsed.TaskData, &publicResponse))
	assert.Equal(t, "task_public", publicResponse.ID)
	assert.Equal(t, "task_public", publicResponse.TaskID)
	assert.Equal(t, "doubao-seedance-2.0", publicResponse.Model)
}

func TestParseTaskResultUsesVerifiedUpstreamContract(t *testing.T) {
	adaptor := &TaskAdaptor{}
	result, err := adaptor.ParseTaskResult(nil, nil, []byte(`{
		"id":"cgt-upstream",
		"status":"succeeded",
		"content":{"video_url":"https://video.example.com/result.mp4"},
		"usage":{"completion_tokens":87300,"total_tokens":87300}
	}`))
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusSuccess, result.Status)
	assert.Equal(t, "https://video.example.com/result.mp4", result.Url)
	assert.Equal(t, 87300, result.CompletionTokens)
	assert.Equal(t, 87300, result.TotalTokens)

	_, err = adaptor.ParseTaskResult(nil, nil, []byte(`{"status":"succeeded","content":{"video_url":"https://video.example.com/result.mp4"}}`))
	assert.ErrorContains(t, err, "usage.completion_tokens")

	failed, err := adaptor.ParseTaskResult(nil, nil, []byte(`{"status":"failed","error":{"code":"CONTENT_RISK","message":"audio rejected"}}`))
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusFailure, failed.Status)
	assert.Equal(t, "CONTENT_RISK: audio rejected", failed.Reason)
}

func TestConvertToOpenAIVideoPreservesFailureReason(t *testing.T) {
	data, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(&model.Task{
		TaskID: "task-public", Status: model.TaskStatusFailure, FailReason: "CONTENT_RISK: rejected",
	})
	require.NoError(t, err)
	var response dto.OpenAIVideo
	require.NoError(t, common.Unmarshal(data, &response))
	require.NotNil(t, response.Error)
	assert.Equal(t, "CONTENT_RISK: rejected", response.Error.Message)
}

func TestConfirmedMissingVideoAssetBindingsRequiresExactRegisteredAsset(t *testing.T) {
	bindings := map[string]string{"asset-public": "asset-upstream"}
	confirmed := (&TaskAdaptor{}).ConfirmedMissingVideoAssetBindings(&taskdto.TaskError{
		Code:       "fail_to_fetch_task",
		StatusCode: http.StatusBadRequest,
		Message:    `{"error":{"code":"InvalidParameter","message":"The specified asset asset-upstream is not found"}}`,
	}, bindings)
	assert.Equal(t, bindings, confirmed)

	for _, taskErr := range []*taskdto.TaskError{
		{
			Code:       "fail_to_fetch_task",
			StatusCode: http.StatusBadRequest,
			Message:    `{"error":{"code":"InvalidParameter","message":"The specified asset asset-other is not found"}}`,
		},
		{
			Code:       "fail_to_fetch_task",
			StatusCode: http.StatusBadRequest,
			Message:    `{"error":{"code":"InvalidParameter.DownloadFailed","message":"The specified asset asset-upstream is not found"}}`,
		},
		{
			Code:       "fail_to_fetch_task",
			StatusCode: http.StatusServiceUnavailable,
			Message:    `{"error":{"code":"InvalidParameter","message":"The specified asset asset-upstream is not found"}}`,
		},
		{
			Code:       "fail_to_fetch_task",
			StatusCode: http.StatusBadRequest,
			Message:    `{"error":{"code":"InvalidParameter","message":"resource download failed for asset-upstream"}}`,
		},
	} {
		assert.Nil(t, (&TaskAdaptor{}).ConfirmedMissingVideoAssetBindings(taskErr, bindings))
	}
}

func TestTaskSubmitOutcomeUnknownPreventsECloudReplay(t *testing.T) {
	adaptor := &TaskAdaptor{}
	for _, taskErr := range []*taskdto.TaskError{
		{Code: "do_request_failed", StatusCode: http.StatusBadGateway},
		{Code: "invalid_response", StatusCode: http.StatusBadGateway},
		{Code: "read_response_body_failed", StatusCode: http.StatusInternalServerError},
		{Code: "fail_to_fetch_task", StatusCode: http.StatusBadGateway},
		{Code: "fail_to_fetch_task", StatusCode: http.StatusOK},
		{Code: "fail_to_fetch_task", StatusCode: http.StatusNotFound},
	} {
		assert.True(t, adaptor.TaskSubmitOutcomeUnknown(taskErr))
	}

	for _, taskErr := range []*taskdto.TaskError{
		{Code: "invalid_request", StatusCode: http.StatusBadRequest},
		{Code: "fail_to_fetch_task", StatusCode: http.StatusBadRequest},
		{Code: "do_request_failed", StatusCode: http.StatusBadGateway, LocalError: true},
	} {
		assert.False(t, adaptor.TaskSubmitOutcomeUnknown(taskErr))
	}
}
