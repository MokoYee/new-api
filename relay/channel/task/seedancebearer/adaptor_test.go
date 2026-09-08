package seedancebearer

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newSeedanceBearerTaskContext(body string) *gin.Context {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	return ctx
}

func newSeedanceBearerTaskAdaptor() *TaskAdaptor {
	adaptor := &TaskAdaptor{}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelBaseUrl: "https://video.example.com/api/v3",
		ApiKey:         "sk-seedance-test",
	}})
	return adaptor
}

func TestSeedanceBearerTaskValidationAcceptsDocumentedRequest(t *testing.T) {
	ctx := newSeedanceBearerTaskContext(`{
		"model":"doubao-seedance-2-5-260628",
		"content":[{"type":"text","text":"生成一段视频"}],
		"generate_audio":false,
		"duration":30,
		"resolution":"720p",
		"ratio":"16:9",
		"seed":-1,
		"omni_reference_task_type":"reference",
		"output_format":"mov",
		"execution_expires_after":172800,
		"priority":0,
		"safety_identifier":"user-hash",
		"bitrate_mode":"high",
		"tools":[{"type":"web_search"}]
	}`)
	info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}}

	taskErr := newSeedanceBearerTaskAdaptor().ValidateRequestAndSetAction(ctx, info)
	require.Nil(t, taskErr)
	assert.Equal(t, constant.TaskActionGenerate, info.Action)
	assert.Equal(t, "sk-seedance-test", info.TaskRelayInfo.PollingKey)
}

func TestSeedanceBearerTaskValidationRejectsOnlyRequiredAndBillingSafetyViolations(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "duration below billing minimum", body: `{"model":"doubao-seedance-2-5","content":[{"type":"text","text":"x"}],"duration":0}`},
		{name: "duration above billing maximum", body: `{"model":"doubao-seedance-2-5","content":[{"type":"text","text":"x"}],"duration":31}`},
		{name: "missing media URL", body: `{"model":"doubao-seedance-2-5","content":[{"type":"image_url","image_url":{}}]}`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			taskErr := newSeedanceBearerTaskAdaptor().ValidateRequestAndSetAction(newSeedanceBearerTaskContext(test.body), &relaycommon.RelayInfo{})
			require.NotNil(t, taskErr)
			assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
		})
	}
}

func TestSeedanceBearerTaskValidationPassesProviderFieldsToUpstream(t *testing.T) {
	body := `{
		"model":"doubao-seedance-2-5-260628",
		"content":[{"type":"text","text":"x"}],
		"callback_url":"https://client.example.com/callback",
		"safety_identifier":{"user_id":"user-hash"},
		"duration":1,
		"resolution":"future-resolution",
		"ratio":"future-ratio",
		"output_format":"future-format",
		"bitrate_mode":"future-bitrate-mode",
		"omni_reference_task_type":"future-task-type",
		"execution_expires_after":1,
		"priority":99,
		"seed":-999,
		"tools":{"type":"future-tool"}
	}`
	require.Nil(t, newSeedanceBearerTaskAdaptor().ValidateRequestAndSetAction(newSeedanceBearerTaskContext(body), &relaycommon.RelayInfo{}))
}

func TestSeedanceBearerMatchesDocumentedModelFamilies(t *testing.T) {
	adapter := newSeedanceBearerTaskAdaptor()
	assert.True(t, adapter.MatchesTaskModel("doubao-seedance-2-5-260628"))
	assert.True(t, adapter.MatchesTaskModel("minimax-h3"))
	assert.False(t, adapter.MatchesTaskModel("unrelated-video-model"))
}

func TestSeedanceBearerPrepareBillingRequestKeepsSeedanceBearerDurationSafetyBound(t *testing.T) {
	ctx := newSeedanceBearerTaskContext(`{
		"model":"public-seedance-model",
		"content":[{"type":"text","text":"x"}],
		"duration":1
	}`)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		UpstreamModelName: "doubao-seedance-2-0-260128",
	}}

	require.Nil(t, newSeedanceBearerTaskAdaptor().ValidateRequestAndSetAction(ctx, info))
	require.NoError(t, newSeedanceBearerTaskAdaptor().PrepareBillingRequest(ctx, info))

	tooLong := newSeedanceBearerTaskContext(fmt.Sprintf(`{
		"model":"public-seedance-model",
		"content":[{"type":"text","text":"x"}],
		"duration":%d
	}`, maxDurationSeconds+1))
	assert.ErrorContains(t, newSeedanceBearerTaskAdaptor().PrepareBillingRequest(tooLong, info), "between 1 and")
}

func TestSeedanceBearerBuildRequestBodyMapsModelAndPreservesExplicitFalse(t *testing.T) {
	ctx := newSeedanceBearerTaskContext(`{
		"model":"public-seedance-model",
		"content":[{"type":"text","text":"x"}],
		"generate_audio":false,
		"watermark":false,
		"priority":0,
		"callback_url":"https://client.example.com/callback",
		"safety_identifier":"client-safety-id",
		"resolution":"future-resolution",
		"tools":[{"type":"future-tool"}]
	}`)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		IsModelMapped: true, UpstreamModelName: "doubao-seedance-2-5-260628",
	}}

	requestBody, err := newSeedanceBearerTaskAdaptor().BuildRequestBody(ctx, info)
	require.NoError(t, err)
	body, err := io.ReadAll(requestBody)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"model":"doubao-seedance-2-5-260628",
		"content":[{"type":"text","text":"x"}],
		"generate_audio":false,
		"watermark":false,
		"priority":0,
		"callback_url":"https://client.example.com/callback",
		"safety_identifier":"client-safety-id",
		"resolution":"future-resolution",
		"tools":[{"type":"future-tool"}]
	}`, string(body))
}

func TestSeedanceBearerTaskResponseAndPollingContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, relayconstant.OfficialVideoTaskPath, nil)
	response := &http.Response{
		Header: http.Header{"X-Request-Id": []string{"upstream-request"}},
		Body: io.NopCloser(strings.NewReader(
			`{"id":"cgt-upstream","status":"queued","model":"upstream-model"}`,
		)),
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: "public-seedance-model",
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task-public"},
	}

	upstreamTaskID, taskData, taskErr := (&TaskAdaptor{}).DoResponse(ctx, response, info)
	require.Nil(t, taskErr)
	assert.Equal(t, "cgt-upstream", upstreamTaskID)
	assert.Equal(t, "upstream-request", info.TaskRelayInfo.UpstreamRequestID)
	assert.NotContains(t, recorder.Body.String(), "cgt-upstream")
	assert.NotContains(t, recorder.Body.String(), "upstream-model")
	assert.JSONEq(t, recorder.Body.String(), string(taskData))
	assert.Equal(t, "task-public", info.PublicTaskID)

	succeeded, err := (&TaskAdaptor{}).ParseTaskResult([]byte(`{
		"status":"succeeded",
		"content":{"video_url":"https://video.example.com/result.mp4"},
		"usage":{"completion_tokens":216900,"total_tokens":216900}
	}`))
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusSuccess, succeeded.Status)
	assert.Equal(t, "https://video.example.com/result.mp4", succeeded.Url)
	assert.Equal(t, 216900, succeeded.CompletionTokens)

	for _, status := range []string{"failed", "cancelled", "expired"} {
		failed, err := (&TaskAdaptor{}).ParseTaskResult([]byte(
			`{"status":"` + status + `","error":{"code":"TASK_TERMINATED","message":"task stopped"}}`,
		))
		require.NoError(t, err)
		assert.Equal(t, model.TaskStatusFailure, failed.Status)
		assert.Equal(t, "TASK_TERMINATED: task stopped", failed.Reason)
	}

	_, err = (&TaskAdaptor{}).ParseTaskResult([]byte(`{
		"status":"succeeded","content":{"video_url":"https://video.example.com/missing-usage.mp4"}
	}`))
	assert.ErrorContains(t, err, "usage.completion_tokens")
}

func TestConfirmedMissingVideoAssetBindingsUsesSeedanceBearerArkContract(t *testing.T) {
	bindings := map[string]string{
		"asset-public-a": "asset-20260828160330-7xgbv",
		"asset-public-b": "asset-upstream-b",
	}
	taskErr := &taskdto.TaskError{
		Code:       "fail_to_fetch_task",
		StatusCode: http.StatusBadRequest,
		Message:    `{"error":{"code":"InvalidParameter","message":"The parameter content[0].image_url.url specified in the request is not valid: The specified asset asset-20260828160330-7xgbv is not found. Request id: 021788017509748370bb23d252740693083f3a4ebee927fcd79b2"}}`,
	}

	assert.Equal(t, map[string]string{"asset-public-a": "asset-20260828160330-7xgbv"}, confirmedMissingVideoAssetBindings(taskErr, bindings))
	assert.Nil(t, confirmedMissingVideoAssetBindings(&taskdto.TaskError{
		Code:       "fail_to_fetch_task",
		StatusCode: http.StatusBadRequest,
		Message:    `{"error":{"code":"InvalidParameter","message":"resource download failed"}}`,
	}, bindings))
}

func TestSeedanceBearerArkTaskUsesPlatformIDAndPersistsUpstreamBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, relayconstant.VolcArkVideoTaskPath, nil)
	response := &http.Response{
		Header: http.Header{},
		Body: io.NopCloser(strings.NewReader(
			`{"id":"cgt-seedance-upstream","status":"queued","model":"upstream-model"}`,
		)),
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: "public-seedance-model",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: constant.ChannelTypeSeedanceBearer},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "cgt-platform-placeholder"},
	}

	upstreamTaskID, taskData, taskErr := (&TaskAdaptor{}).DoResponse(ctx, response, info)
	require.Nil(t, taskErr)
	assert.Equal(t, "cgt-seedance-upstream", upstreamTaskID)
	assert.Equal(t, "cgt-platform-placeholder", info.PublicTaskID)
	assert.Contains(t, recorder.Body.String(), `"id":"cgt-platform-placeholder"`)
	assert.JSONEq(t, recorder.Body.String(), string(taskData))

	task := model.InitTask(constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSeedanceBearer)), info)
	task.PrivateData.UpstreamTaskID = upstreamTaskID
	assert.Equal(t, "cgt-platform-placeholder", task.TaskID)
	assert.Equal(t, "cgt-seedance-upstream", task.PrivateData.UpstreamTaskID)
}

func TestSeedanceBearerConvertToOpenAIVideoPreservesPublicIdentityAndFailure(t *testing.T) {
	data, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(&model.Task{
		TaskID: "task-public", Status: model.TaskStatusFailure, FailReason: "CONTENT_RISK: rejected",
	})
	require.NoError(t, err)
	var response dto.OpenAIVideo
	require.NoError(t, common.Unmarshal(data, &response))
	assert.Equal(t, "task-public", response.ID)
	require.NotNil(t, response.Error)
	assert.Equal(t, "CONTENT_RISK: rejected", response.Error.Message)
}
