package hcatom

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHCAtomTaskValidationAndModelMapping(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(
		`{"model":"doubao-seedance-2-5","content":[{"type":"text"}],"duration":30,"generate_audio":false,"omni_reference_task_type":"reference"}`,
	))
	ctx.Request.Header.Set("Content-Type", "application/json")
	info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	adaptor := &TaskAdaptor{}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelBaseUrl: "https://atom.example.com",
		ApiKey:         "sk-hc-atom",
	}})

	taskErr := adaptor.ValidateRequestAndSetAction(ctx, info)
	require.Nil(t, taskErr)
	assert.Equal(t, "sk-hc-atom", info.TaskRelayInfo.PollingKey)
	assert.Equal(t, constant.TaskActionGenerate, info.Action)

	requestBody, err := adaptor.BuildRequestBody(ctx, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		IsModelMapped: true, UpstreamModelName: "doubao-seedance-2-5-260801",
	}})
	require.NoError(t, err)
	body, err := io.ReadAll(requestBody)
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"doubao-seedance-2-5-260801","content":[{"type":"text"}],"duration":30,"generate_audio":false,"omni_reference_task_type":"reference"}`, string(body))
}

func TestHCAtomTaskRejectsInvalidOmniReferenceTaskType(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(
		`{"model":"doubao-seedance-2-5","content":[{"type":"text"}],"omni_reference_task_type":"editing"}`,
	))
	ctx.Request.Header.Set("Content-Type", "application/json")
	adaptor := &TaskAdaptor{}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelBaseUrl: "https://atom.example.com", ApiKey: "sk-hc-atom",
	}})

	taskErr := adaptor.ValidateRequestAndSetAction(ctx, &relaycommon.RelayInfo{})
	require.NotNil(t, taskErr)
	assert.Equal(t, "invalid_omni_reference_task_type", taskErr.Code)
	assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
}

func TestHCAtomTaskDurationUsesOnlyPlatformSafetyBoundary(t *testing.T) {
	for _, testCase := range []struct {
		duration int
		valid    bool
	}{
		{duration: -1, valid: true},
		{duration: 30, valid: true},
		{duration: relaycommon.MaxTaskDurationSeconds, valid: true},
		{duration: -2, valid: false},
		{duration: relaycommon.MaxTaskDurationSeconds + 1, valid: false},
	} {
		t.Run(fmt.Sprintf("duration_%d", testCase.duration), func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(
				fmt.Sprintf(`{"model":"doubao-seedance-2-5","content":[{"type":"text"}],"duration":%d}`, testCase.duration),
			))
			ctx.Request.Header.Set("Content-Type", "application/json")
			adaptor := &TaskAdaptor{}
			adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
				ChannelBaseUrl: "https://atom.example.com", ApiKey: "sk-hc-atom",
			}})
			taskErr := adaptor.ValidateRequestAndSetAction(ctx, &relaycommon.RelayInfo{})
			if testCase.valid {
				require.Nil(t, taskErr)
				return
			}
			require.NotNil(t, taskErr)
			assert.Equal(t, "invalid_duration", taskErr.Code)
		})
	}
}

func TestHCAtomTaskRejectsDirectUpstreamCallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(
		`{"model":"doubao-seedance-2-5","content":[{"type":"text"}],"callback_url":"https://client.example.com/video-callback"}`,
	))
	ctx.Request.Header.Set("Content-Type", "application/json")
	adaptor := &TaskAdaptor{}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelBaseUrl: "https://atom.example.com", ApiKey: "sk-hc-atom",
	}})

	taskErr := adaptor.ValidateRequestAndSetAction(ctx, &relaycommon.RelayInfo{})
	require.NotNil(t, taskErr)
	assert.Equal(t, "invalid_request", taskErr.Code)
	assert.Contains(t, taskErr.Message, "callback_url")
}

func TestHCAtomTaskResponseAndPollingContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	response := &http.Response{
		Header: http.Header{"X-Request-Id": []string{"upstream-request"}},
		Body:   io.NopCloser(strings.NewReader(`{"id":"cgt-upstream","status":"queued","model":"upstream-model"}`)),
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: "doubao-seedance-2-5",
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task-public"},
	}

	upstreamTaskID, taskData, taskErr := (&TaskAdaptor{}).DoResponse(ctx, response, info)
	require.Nil(t, taskErr)
	assert.Equal(t, "cgt-upstream", upstreamTaskID)
	assert.Equal(t, "upstream-request", info.TaskRelayInfo.UpstreamRequestID)
	assert.NotContains(t, recorder.Body.String(), "cgt-upstream")
	assert.NotContains(t, recorder.Body.String(), "upstream-model")
	assert.JSONEq(t, recorder.Body.String(), string(taskData))

	succeeded, err := (&TaskAdaptor{}).ParseTaskResult([]byte(`{
		"status":"succeeded",
		"content":{"video_url":"https://video.example.com/result.mp4"},
		"usage":{"completion_tokens":60682,"total_tokens":60682}
	}`))
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusSuccess, succeeded.Status)
	assert.Equal(t, "https://video.example.com/result.mp4", succeeded.Url)
	assert.Equal(t, 60682, succeeded.TotalTokens)

	_, err = (&TaskAdaptor{}).ParseTaskResult([]byte(`{
		"status":"succeeded",
		"content":{"video_url":"https://video.example.com/result-without-usage.mp4"}
	}`))
	require.ErrorContains(t, err, "usage.completion_tokens")

	for upstream, expected := range map[string]string{
		"queued": string(model.TaskStatusQueued), "running": string(model.TaskStatusInProgress),
		"failed": string(model.TaskStatusFailure), "cancelled": string(model.TaskStatusFailure),
	} {
		result, err := (&TaskAdaptor{}).ParseTaskResult([]byte(`{"status":"` + upstream + `","error":{"code":"TASK_FAILED","message":"rejected"}}`))
		require.NoError(t, err)
		assert.Equal(t, expected, result.Status)
	}

	failedData, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(&model.Task{
		TaskID: "task-public", Status: model.TaskStatusFailure, FailReason: "TASK_FAILED: rejected",
	})
	require.NoError(t, err)
	var failedVideo dto.OpenAIVideo
	require.NoError(t, common.Unmarshal(failedData, &failedVideo))
	require.NotNil(t, failedVideo.Error)
	assert.Equal(t, "TASK_FAILED: rejected", failedVideo.Error.Message)
}
