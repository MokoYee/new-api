package byteplusdance

import (
	"fmt"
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

func TestValidateRequestStoresOnlyVideoPollingCredential(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(
		`{"model":"dreamina-seedance-2-0","content":[{"type":"text"}],"duration":-1,"omni_reference_task_type":"edit"}`,
	))
	ctx.Request.Header.Set("Content-Type", "application/json")
	info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	adaptor := &TaskAdaptor{}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelBaseUrl: "https://ark.ap-southeast.bytepluses.com/api/v3",
		ApiKey:         "video-key|material-access|material-secret",
	}})

	taskErr := adaptor.ValidateRequestAndSetAction(ctx, info)
	require.Nil(t, taskErr)
	assert.Equal(t, "video-key", info.TaskRelayInfo.PollingKey)
	assert.Equal(t, constant.TaskActionGenerate, info.Action)
	assert.NotContains(t, info.TaskRelayInfo.PollingKey, "material")
}

func TestValidateRequestOnlyEnforcesDurationSafetyBounds(t *testing.T) {
	tests := []struct {
		name      string
		duration  int
		wantError bool
	}{
		{name: "smart", duration: -1},
		{name: "zero passes through", duration: 0},
		{name: "below legacy minimum passes through", duration: 3},
		{name: "legacy maximum", duration: 15},
		{name: "extended duration", duration: 30},
		{name: "future duration", duration: 45},
		{name: "safety maximum", duration: relaycommon.MaxTaskDurationSeconds},
		{name: "below smart sentinel", duration: -2, wantError: true},
		{name: "above safety maximum", duration: relaycommon.MaxTaskDurationSeconds + 1, wantError: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(
				fmt.Sprintf(`{"model":"dreamina-seedance-2-0","content":[{"type":"text"}],"duration":%d}`, test.duration),
			))
			ctx.Request.Header.Set("Content-Type", "application/json")
			info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
			adaptor := &TaskAdaptor{}
			adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
				ChannelBaseUrl: "https://ark.ap-southeast.bytepluses.com/api/v3",
				ApiKey:         "video-key|material-access|material-secret",
			}})

			taskErr := adaptor.ValidateRequestAndSetAction(ctx, info)
			if test.wantError {
				require.NotNil(t, taskErr)
				assert.Equal(t, "invalid_duration", taskErr.Code)
				return
			}
			require.Nil(t, taskErr)
		})
	}
}

func TestBuildRequestBodyPreservesModelMappingAndFalse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	newContext := func() *gin.Context {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(
			`{"model":"dreamina-seedance-2-0","content":[{"type":"text"}],"generate_audio":false,"watermark":false,"omni_reference_task_type":"reference"}`,
		))
		ctx.Request.Header.Set("Content-Type", "application/json")
		return ctx
	}

	requestBody, err := (&TaskAdaptor{}).BuildRequestBody(newContext(), &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{IsModelMapped: true, UpstreamModelName: "ep-20260717162146-972mz"},
	})
	require.NoError(t, err)
	body, err := io.ReadAll(requestBody)
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"ep-20260717162146-972mz","content":[{"type":"text"}],"generate_audio":false,"watermark":false,"omni_reference_task_type":"reference"}`, string(body))

	requestBody, err = (&TaskAdaptor{}).BuildRequestBody(newContext(), &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{IsModelMapped: true, UpstreamModelName: "dreamina-seedance-2-0"},
	})
	require.NoError(t, err)
	body, err = io.ReadAll(requestBody)
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"dreamina-seedance-2-0","content":[{"type":"text"}],"generate_audio":false,"watermark":false,"omni_reference_task_type":"reference"}`, string(body))

	requestBody, err = (&TaskAdaptor{}).BuildRequestBody(newContext(), &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}})
	require.NoError(t, err)
	body, err = io.ReadAll(requestBody)
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"dreamina-seedance-2-0","content":[{"type":"text"}],"generate_audio":false,"watermark":false,"omni_reference_task_type":"reference"}`, string(body))
}

func TestValidateRequestRejectsInvalidOmniReferenceTaskType(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(
		`{"model":"doubao-seedance-2-5","content":[{"type":"text"}],"omni_reference_task_type":"editing"}`,
	))
	ctx.Request.Header.Set("Content-Type", "application/json")

	taskErr := (&TaskAdaptor{}).ValidateRequestAndSetAction(ctx, &relaycommon.RelayInfo{})
	require.NotNil(t, taskErr)
	assert.Equal(t, "invalid_omni_reference_task_type", taskErr.Code)
	assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
}

func TestDoResponseHidesBytePlusTaskAndEndpointIDs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	resp := &http.Response{
		Header: http.Header{"X-Request-Id": []string{"upstream-request"}},
		Body:   io.NopCloser(strings.NewReader(`{"id":"cgt-upstream","model":"ep-internal"}`)),
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: "dreamina-seedance-2-0",
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_public"},
	}

	upstreamTaskID, taskData, taskErr := (&TaskAdaptor{}).DoResponse(ctx, resp, info)
	require.Nil(t, taskErr)
	assert.Equal(t, "cgt-upstream", upstreamTaskID)
	assert.Equal(t, "upstream-request", info.TaskRelayInfo.UpstreamRequestID)
	assert.NotContains(t, recorder.Body.String(), "cgt-upstream")
	assert.NotContains(t, recorder.Body.String(), "ep-internal")
	assert.JSONEq(t, recorder.Body.String(), string(taskData))
}

func TestParseTaskResultUsesBytePlusOfficialContract(t *testing.T) {
	adaptor := &TaskAdaptor{}
	result, err := adaptor.ParseTaskResult([]byte(`{
		"id":"cgt-upstream",
		"status":"succeeded",
		"content":{"video_url":"https://video.example.com/result.mp4"},
		"usage":{"completion_tokens":87300,"total_tokens":87300}
	}`))
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusSuccess, result.Status)
	assert.Equal(t, "https://video.example.com/result.mp4", result.Url)
	assert.Equal(t, 87300, result.CompletionTokens)

	for _, status := range []string{"failed", "expired", "cancelled"} {
		failed, err := adaptor.ParseTaskResult([]byte(`{"status":"` + status + `","error":{"code":"TASK_TERMINATED","message":"task stopped"}}`))
		require.NoError(t, err)
		assert.Equal(t, model.TaskStatusFailure, failed.Status)
		assert.Equal(t, "TASK_TERMINATED: task stopped", failed.Reason)
	}
}

func TestConfirmedMissingVideoAssetBindingsRequiresExactBytePlusAsset(t *testing.T) {
	bindings := map[string]string{"asset-public": "asset-upstream"}
	confirmed := (&TaskAdaptor{}).ConfirmedMissingVideoAssetBindings(&taskdto.TaskError{
		Code:       "fail_to_fetch_task",
		StatusCode: http.StatusBadRequest,
		Message:    `{"error":{"code":"InvalidParameter","message":"The specified asset asset-upstream is not found"}}`,
	}, bindings)
	assert.Equal(t, bindings, confirmed)

	assert.Nil(t, (&TaskAdaptor{}).ConfirmedMissingVideoAssetBindings(&taskdto.TaskError{
		Code:       "fail_to_fetch_task",
		StatusCode: http.StatusBadRequest,
		Message:    `{"error":{"code":"InvalidParameter","message":"The specified asset asset-other is not found"}}`,
	}, bindings))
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
