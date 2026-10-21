package tripo

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	protocol "github.com/QuantumNous/new-api/pkg/tripo"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestPreservesExplicitOptionsAndRejectsPrivateInputs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name, path, body, want string
	}{
		{"explicit zero and false", protocol.TextToModelPath, `{"model":"v2.5-20250123","prompt":"cat","model_seed":0,"texture":false,"pbr":false}`, `{"model":"v2.5-20250123","prompt":"cat","model_seed":0,"texture":false,"pbr":false}`},
		{"custom model preserves explicit options", protocol.TextToModelPath, `{"model":"future-custom-model","prompt":"cat","model_seed":0,"texture":false,"pbr":false}`, `{"model":"future-custom-model","prompt":"cat","model_seed":0,"texture":false,"pbr":false}`},
		{"unknown P model does not inherit old capabilities", protocol.TextToModelPath, `{"model":"P3-future","prompt":"cat","geometry_quality":"detailed","face_limit":3000000}`, `{"model":"P3-future","prompt":"cat","geometry_quality":"detailed","face_limit":3000000}`},
		{"known P1 quad remains rejected", protocol.TextToModelPath, `{"model":"P1-20260311","prompt":"cat","quad":true}`, ""},
		{"known H face limit remains bounded", protocol.TextToModelPath, `{"model":"v3.1-20260211","prompt":"cat","face_limit":1500001}`, ""},
		{"custom model still rejects invalid face limit", protocol.TextToModelPath, `{"model":"future-custom-model","prompt":"cat","face_limit":0}`, ""},
		{"empty model rejected", protocol.TextToModelPath, `{"model":" ","prompt":"cat"}`, ""},
		{"splat routing model stays local", protocol.ImageToSplatPath, `{"model":"tripo-splat","input":"https://images.example/cat.png","model_seed":0}`, `{"input":"https://images.example/cat.png","model_seed":0}`},
		{"splat still rejects mesh model", protocol.ImageToSplatPath, `{"model":"future-custom-model","input":"https://images.example/cat.png"}`, ""},
		{"file token rejected", protocol.ImageToModelPath, `{"model":"v3.1-20260211","input":"file_token_private"}`, ""},
		{"unknown options rejected", protocol.TextToModelPath, `{"model":"v3.1-20260211","prompt":"cat","file_token":"private"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://provider.example", ApiKey: "test-key"}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
			adaptor := &TaskAdaptor{}
			adaptor.Init(info)
			taskErr := adaptor.ValidateRequestAndSetAction(c, info)
			if tc.want == "" {
				require.NotNil(t, taskErr)
				assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
				return
			}
			require.Nil(t, taskErr)
			assert.Equal(t, "test-key", info.PollingKey)
			body, err := adaptor.BuildRequestBody(c, info)
			require.NoError(t, err)
			payload, err := io.ReadAll(body)
			require.NoError(t, err)
			assert.JSONEq(t, tc.want, string(payload))
		})
	}
}

// 公开别名只用于平台计费，提交上游必须保留渠道配置的最终 ID 和计费选项。
func TestMappedCustomModelPreservesUsageFacts(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, protocol.TextToModelPath, strings.NewReader(`{"model":"tripo-v3.1","prompt":"cat","texture_quality":"detailed","geometry_quality":"detailed","quad":true}`))
	info := &relaycommon.RelayInfo{
		OriginModelName: "tripo-v3.1",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelBaseUrl: "https://provider.example", ApiKey: "test-key", UpstreamModelName: "custom-next-version",
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{},
	}
	adaptor := &TaskAdaptor{}
	adaptor.Init(info)
	require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
	body, err := adaptor.BuildRequestBody(c, info)
	require.NoError(t, err)
	payload, err := io.ReadAll(body)
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"custom-next-version","prompt":"cat","texture_quality":"detailed","geometry_quality":"detailed","quad":true}`, string(payload))
	assert.Equal(t, "tripo-v3.1", info.OriginModelName)
	assert.Equal(t, map[string]any{
		"generation_count": float64(1), "action": "text_to_model", "texture_quality": "detailed", "geometry_quality": "detailed", "topology": "quad",
	}, adaptor.ExtractUsageFacts(c, info))
}

func TestTaskResponseUsesPublicIDAndGenerationUsage(t *testing.T) {
	adaptor := &TaskAdaptor{}
	task := &model.Task{TaskID: "task_public", Action: "text_to_model", Status: model.TaskStatusSuccess, PrivateData: model.TaskPrivateData{UpstreamTaskID: "private-upstream"}}
	// 积分即使变化也不能进入平台用量，公开响应不透出上游标识和输入。
	for _, credits := range []string{"10", "999999999"} {
		body := []byte(`{"code":0,"data":{"task_id":"private-upstream","status":"success","progress":100,"credits_consumed":` + credits + `,"input":"private-input","output":{"model_url":"https://models.example/cat.glb"}}}`)
		result, err := adaptor.ParseTaskResult(task, &http.Response{StatusCode: http.StatusOK}, body)
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"generation_count": float64(1)}, result.UsageFacts)
		task.Data = body
		public, err := PublicTaskResponse(task)
		require.NoError(t, err)
		assert.Contains(t, string(public), "task_public")
		assert.Contains(t, string(public), "https://models.example/cat.glb")
		assert.NotContains(t, string(public), "private-upstream")
		assert.NotContains(t, string(public), "private-input")
		assert.NotContains(t, string(public), "credits_consumed")
	}
	_, err := adaptor.ParseTaskResult(task, &http.Response{StatusCode: http.StatusOK}, []byte(`{"code":0,"data":{"task_id":"another-task","status":"failed"}}`))
	require.Error(t, err)
	_, taskErr := adaptor.ParseResponse(nil, &http.Response{Body: io.NopCloser(strings.NewReader(`{"data":{"task_id":"private"}}`))}, &relaycommon.RelayInfo{})
	require.NotNil(t, taskErr)
	assert.True(t, adaptor.TaskSubmitOutcomeUnknown(taskErr))
	var response Response
	public, err := PublicTaskResponse(task)
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(public, &response))
	assert.Equal(t, "task_public", response.Data.TaskID)
}
