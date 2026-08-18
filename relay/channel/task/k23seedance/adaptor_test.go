package k23seedance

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
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newK23TaskContext(body string) *gin.Context {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	return ctx
}

func newK23TaskAdaptor() *TaskAdaptor {
	adaptor := &TaskAdaptor{}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelBaseUrl: "https://ai.k23.cn/seedance",
		ApiKey:         "sk-k23",
	}})
	return adaptor
}

func TestK23TaskValidationAcceptsDocumentedRequest(t *testing.T) {
	ctx := newK23TaskContext(`{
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

	taskErr := newK23TaskAdaptor().ValidateRequestAndSetAction(ctx, info)
	require.Nil(t, taskErr)
	assert.Equal(t, constant.TaskActionGenerate, info.Action)
	assert.Equal(t, "sk-k23", info.TaskRelayInfo.PollingKey)
}

func TestK23TaskValidationRejectsBillingAndLifecycleBoundaryViolations(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "duration below minimum", body: `{"model":"doubao-seedance-2-5","content":[{"type":"text","text":"x"}],"duration":3}`},
		{name: "duration above maximum", body: `{"model":"doubao-seedance-2-5","content":[{"type":"text","text":"x"}],"duration":31}`},
		{name: "seedance 2.0 duration above maximum", body: `{"model":"doubao-seedance-2-0-260128","content":[{"type":"text","text":"x"}],"duration":16}`},
		{name: "seedance 2.0 mini unsupported resolution", body: `{"model":"doubao-seedance-2-0-mini-260615","content":[{"type":"text","text":"x"}],"resolution":"4k"}`},
		{name: "seedance 2.0 fast unsupported resolution", body: `{"model":"doubao-seedance-2-0-fast-260128","content":[{"type":"text","text":"x"}],"resolution":"1080p"}`},
		{name: "seedance 2.0 output format", body: `{"model":"doubao-seedance-2-0-260128","content":[{"type":"text","text":"x"}],"output_format":"mp4"}`},
		{name: "seedance 2.0 omni reference type", body: `{"model":"doubao-seedance-2-0-260128","content":[{"type":"text","text":"x"}],"omni_reference_task_type":"reference"}`},
		{name: "priority above maximum", body: `{"model":"doubao-seedance-2-5","content":[{"type":"text","text":"x"}],"priority":10}`},
		{name: "execution expiry below minimum", body: `{"model":"doubao-seedance-2-5","content":[{"type":"text","text":"x"}],"execution_expires_after":3599}`},
		{name: "callback exposure", body: `{"model":"doubao-seedance-2-5","content":[{"type":"text","text":"x"}],"callback_url":"https://client.example.com/callback"}`},
		{name: "missing media URL", body: `{"model":"doubao-seedance-2-5","content":[{"type":"image_url","image_url":{}}]}`},
		{name: "unsupported tool", body: `{"model":"doubao-seedance-2-5","content":[{"type":"text","text":"x"}],"tools":[{"type":"computer"}]}`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			taskErr := newK23TaskAdaptor().ValidateRequestAndSetAction(newK23TaskContext(test.body), &relaycommon.RelayInfo{})
			require.NotNil(t, taskErr)
			assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
		})
	}
}

func TestK23TaskValidationAllowsSeedance25EvolvingResolutions(t *testing.T) {
	for _, resolution := range []string{"1080p", "4k"} {
		t.Run(resolution, func(t *testing.T) {
			body := fmt.Sprintf(
				`{"model":"doubao-seedance-2-5-260628","content":[{"type":"text","text":"x"}],"resolution":%q}`,
				resolution,
			)
			taskErr := newK23TaskAdaptor().ValidateRequestAndSetAction(newK23TaskContext(body), &relaycommon.RelayInfo{})
			require.Nil(t, taskErr)
		})
	}
}

func TestK23TaskValidationEnforcesSeedance25EditContract(t *testing.T) {
	valid := `{
		"model":"doubao-seedance-2-5-260628",
		"content":[
			{"type":"text","text":"编辑参考视频"},
			{"type":"video_url","video_url":{"url":"https://video.example.com/input.mp4"},"role":"reference_video"}
		],
		"omni_reference_task_type":"edit",
		"ratio":"adaptive",
		"duration":-1
	}`
	require.Nil(t, newK23TaskAdaptor().ValidateRequestAndSetAction(newK23TaskContext(valid), &relaycommon.RelayInfo{}))

	invalidRequests := []string{
		`{"model":"doubao-seedance-2-5-260628","content":[{"type":"text","text":"x"}],"omni_reference_task_type":"edit","ratio":"adaptive","duration":-1}`,
		`{"model":"doubao-seedance-2-5-260628","content":[{"type":"video_url","video_url":{"url":"https://video.example.com/input.mp4"},"role":"reference_video"}],"omni_reference_task_type":"edit","ratio":"16:9","duration":-1}`,
		`{"model":"doubao-seedance-2-5-260628","content":[{"type":"video_url","video_url":{"url":"https://video.example.com/input.mp4"},"role":"reference_video"}],"omni_reference_task_type":"edit","ratio":"adaptive","duration":10}`,
	}
	for _, body := range invalidRequests {
		taskErr := newK23TaskAdaptor().ValidateRequestAndSetAction(newK23TaskContext(body), &relaycommon.RelayInfo{})
		require.NotNil(t, taskErr)
		assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
	}
}

func TestK23PrepareBillingRequestValidatesMappedUpstreamModel(t *testing.T) {
	ctx := newK23TaskContext(`{
		"model":"public-seedance-model",
		"content":[{"type":"text","text":"x"}],
		"duration":30
	}`)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		UpstreamModelName: "doubao-seedance-2-0-260128",
	}}

	require.Nil(t, newK23TaskAdaptor().ValidateRequestAndSetAction(ctx, info))
	assert.ErrorContains(t, newK23TaskAdaptor().PrepareBillingRequest(ctx, info), "between 4 and 15")
}

func TestK23BuildRequestBodyMapsModelAndPreservesExplicitFalse(t *testing.T) {
	ctx := newK23TaskContext(`{
		"model":"public-seedance-model",
		"content":[{"type":"text","text":"x"}],
		"generate_audio":false,
		"watermark":false,
		"priority":0,
		"callback_url":""
	}`)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		IsModelMapped: true, UpstreamModelName: "doubao-seedance-2-5-260628",
	}}

	requestBody, err := newK23TaskAdaptor().BuildRequestBody(ctx, info)
	require.NoError(t, err)
	body, err := io.ReadAll(requestBody)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"model":"doubao-seedance-2-5-260628",
		"content":[{"type":"text","text":"x"}],
		"generate_audio":false,
		"watermark":false,
		"priority":0
	}`, string(body))
}

func TestK23TaskResponseAndPollingContract(t *testing.T) {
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

func TestK23ArkTaskUsesUpstreamIDForResponseAndLocalPersistence(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, relayconstant.VolcArkVideoTaskPath, nil)
	response := &http.Response{
		Header: http.Header{},
		Body: io.NopCloser(strings.NewReader(
			`{"id":"cgt-k23-upstream","status":"queued","model":"upstream-model"}`,
		)),
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: "public-seedance-model",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: constant.ChannelTypeK23Seedance},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "cgt-platform-placeholder"},
	}

	upstreamTaskID, taskData, taskErr := (&TaskAdaptor{}).DoResponse(ctx, response, info)
	require.Nil(t, taskErr)
	assert.Equal(t, "cgt-k23-upstream", upstreamTaskID)
	assert.Equal(t, "cgt-k23-upstream", info.PublicTaskID)
	assert.Contains(t, recorder.Body.String(), `"id":"cgt-k23-upstream"`)
	assert.JSONEq(t, recorder.Body.String(), string(taskData))

	task := model.InitTask(constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeK23Seedance)), info)
	task.PrivateData.UpstreamTaskID = upstreamTaskID
	assert.Equal(t, "cgt-k23-upstream", task.TaskID)
	assert.Equal(t, task.TaskID, task.PrivateData.UpstreamTaskID)
}

func TestK23ConvertToOpenAIVideoPreservesPublicIdentityAndFailure(t *testing.T) {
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
