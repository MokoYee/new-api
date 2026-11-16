package relay

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	taskmlsvnex "github.com/QuantumNous/new-api/relay/channel/task/mlsvnex"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// 两个独立渠道共用一个适配器，验证真实注册入口、私有路由及公开字段投影。
func TestMLSVNEXRegisteredTaskFlow(t *testing.T) {
	service.InitHttpClient()
	client := service.GetHttpClient()
	originalTransport := client.Transport
	t.Cleanup(func() { client.Transport = originalTransport })
	for _, version := range []struct {
		name, basePath, submitPath, fetchPath, publicModel, mappedModel string
	}{
		{"2.0", "/ai/api/seedance2FromBot:1.1", "/api/v3/contents/generations/tasks", "/getTasks", "doubao-seedance-2-0", "seedance2FromBot"},
		{"2.5", "/ai/api/seedance-2-5FromBot:1.1", "/ark/api/v3/contents/generations/tasks", "/ark/api/v3/contents/generations/tasksGet", "doubao-seedance-2-5", "doubao-seedance-2-5-bot-THD"},
	} {
		t.Run(version.name, func(t *testing.T) {
			var queryStatus atomic.Int32
			detail := `{"id":"cgt-private","model":"private-model","status":"succeeded","content":{"video_url":"https://media.example.com/video.mp4?signature=video","last_frame_url":"https://media.example.com/last.png?signature=frame"},"usage":{"completion_tokens":80770,"total_tokens":80770},"output_format":"mp4"}`
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "Bearer sk-local-test", r.Header.Get("Authorization"))
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Oneapi-Request-Id", "submit-request-id")
				switch r.Method {
				case http.MethodPost:
					assert.Equal(t, version.basePath+version.submitPath, r.URL.Path)
					body, err := io.ReadAll(r.Body)
					require.NoError(t, err)
					assert.Equal(t, version.mappedModel, gjson.GetBytes(body, "model").String())
					assert.True(t, gjson.GetBytes(body, "watermark").Exists())
					assert.False(t, gjson.GetBytes(body, "watermark").Bool())
					assert.False(t, gjson.GetBytes(body, "generate_audio").Bool())
					assert.True(t, gjson.GetBytes(body, "return_last_frame").Bool())
					assert.True(t, gjson.GetBytes(body, "seed").Exists())
					assert.Zero(t, gjson.GetBytes(body, "seed").Int())
					assert.Equal(t, "standard", gjson.GetBytes(body, "bitrate_mode").String())
					if version.name == "2.5" {
						assert.Equal(t, "mp4", gjson.GetBytes(body, "output_format").String())
						assert.Equal(t, "reference", gjson.GetBytes(body, "omni_reference_task_type").String())
					}
					_, err = io.WriteString(w, `{"id":"cgt-private"}`)
					require.NoError(t, err)
				case http.MethodGet:
					assert.Equal(t, version.basePath+version.fetchPath+"/cgt-private", r.URL.Path)
					if status := queryStatus.Load(); status != 0 {
						w.WriteHeader(int(status))
					}
					_, err := io.WriteString(w, detail)
					require.NoError(t, err)
				default:
					t.Errorf("unexpected method: %s", r.Method)
				}
			}))
			defer server.Close()
			client.Transport = server.Client().Transport
			platform := constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeMLSVNEX))
			adapter := GetTaskAdaptor(platform)
			require.NotNil(t, adapter)
			assert.IsType(t, &taskmlsvnex.TaskAdaptor{}, adapter, "直接注册原生任务接口，不经过旧兼容桥")
			assert.Nil(t, GetLegacyTaskAdaptor(platform))
			info := &relaycommon.RelayInfo{
				ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeMLSVNEX, ChannelBaseUrl: server.URL + version.basePath, ApiKey: "sk-local-test", IsModelMapped: true, UpstreamModelName: version.mappedModel},
				OriginModelName: version.publicModel,
				TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_public"},
			}
			adapter.Init(info)
			body := fmt.Sprintf(`{"model":%q,"content":[{"type":"text","text":"晨光下产品缓慢旋转"}],"duration":8,"resolution":"480p","watermark":false,"generate_audio":false,"return_last_frame":true,"seed":0,"bitrate_mode":"standard"}`, version.publicModel)
			if version.name == "2.5" {
				body = strings.TrimSuffix(body, "}") + `,"output_format":"mp4","omni_reference_task_type":"reference"}`
			}
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(body))
			ctx.Request.Header.Set("Content-Type", "application/json")
			require.Nil(t, adapter.ValidateRequestAndSetAction(ctx, info))
			require.NoError(t, adapter.(channel.TaskBillingRequestPreparer).PrepareBillingRequest(ctx, info))
			requestBody, err := adapter.BuildRequestBody(ctx, info)
			require.NoError(t, err)
			response, err := adapter.DoRequest(ctx, info, requestBody)
			require.NoError(t, err)
			submitted, taskErr := adapter.ParseResponse(ctx, response, info)
			require.Nil(t, taskErr)
			assert.False(t, ctx.Writer.Written(), "提交解析不能提前写入客户端响应")
			assert.Equal(t, "submit-request-id", info.UpstreamRequestID)
			assert.Equal(t, "cgt-private", submitted.UpstreamTaskID)
			clientResponse, ok := submitted.ClientResponse.([]byte)
			require.True(t, ok)
			assert.Equal(t, "task_public", gjson.GetBytes(clientResponse, "id").String())
			assert.NotContains(t, string(clientResponse), "cgt-private")
			assert.NotContains(t, string(clientResponse), version.mappedModel)

			// 后台轮询使用新实例，仅依赖持久化渠道与私有任务 ID。
			task := &model.Task{TaskID: "task_public", Platform: platform, Properties: model.Properties{OriginModelName: version.publicModel}, PrivateData: model.TaskPrivateData{UpstreamTaskID: "cgt-private"}}
			poller := GetTaskPollingAdaptor(platform)
			response, err = poller.(service.ContextTaskPollingAdaptor).FetchTaskWithContext(context.Background(), info.ChannelBaseUrl, info.ApiKey, task, "")
			require.NoError(t, err)
			data, err := io.ReadAll(response.Body)
			_ = response.Body.Close()
			require.NoError(t, err)
			result, err := poller.ParseTaskResult(task, response, data)
			require.NoError(t, err)
			assert.Equal(t, model.TaskStatusSuccess, result.Status)
			assert.Equal(t, 80770, result.CompletionTokens)
			task.Status, task.Data = model.TaskStatusSuccess, data
			task.PrivateData.ResultURL = result.Url
			ark := TaskModel2VolcArkVideoTask(task)
			assert.Equal(t, task.TaskID, ark.ID)
			assert.Equal(t, version.publicModel, ark.Model)
			require.NotNil(t, ark.Content)
			assert.Equal(t, result.Url, ark.Content.VideoURL)
			assert.Equal(t, "https://media.example.com/last.png?signature=frame", ark.Content.LastFrameURL)
			assert.Equal(t, "mp4", ark.OutputFormat)
			for _, status := range []int{http.StatusNotFound, http.StatusServiceUnavailable} {
				queryStatus.Store(int32(status))
				_, err := poller.(service.ContextTaskPollingAdaptor).FetchTaskWithContext(context.Background(), info.ChannelBaseUrl, info.ApiKey, task, "")
				require.Error(t, err, "查询 HTTP 错误不应按任务终态处理")
			}
		})
	}
}

// 残缺提交结果不能引发重复付费；解析期间不向客户端暴露私有 ID 或报文。
func TestMLSVNEXSubmissionParsingRejectsUnknownOutcomes(t *testing.T) {
	for _, response := range []struct {
		name string
		body *http.Response
	}{
		{name: "缺失响应"},
		{name: "缺失响应体", body: &http.Response{StatusCode: http.StatusOK}},
		{name: "非JSON响应", body: &http.Response{Body: io.NopCloser(strings.NewReader("<html>error</html>"))}},
		{name: "缺失任务ID", body: &http.Response{Body: io.NopCloser(strings.NewReader(`{}`))}},
		{name: "非字符串任务ID", body: &http.Response{Body: io.NopCloser(strings.NewReader(`{"id":123}`))}},
	} {
		t.Run(response.name, func(t *testing.T) {
			adapter := GetTaskAdaptor(constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeMLSVNEX)))
			info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_public"}}
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			result, taskErr := adapter.ParseResponse(ctx, response.body, info)
			require.NotNil(t, taskErr)
			assert.Nil(t, result)
			assert.True(t, adapter.(channel.TaskSubmitOutcomeClassifier).TaskSubmitOutcomeUnknown(taskErr))
			assert.False(t, ctx.Writer.Written())
		})
	}
}

// 业务参数原样交给上游，保留计费安全边界；不明确的查询结果不能误判终态或重放付费请求。
func TestMLSVNEXValidationAndUnknownOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, path, mapped, parameters string
		valid                          bool
	}{
		{"2.0最大时长", "seedance2FromBot:1.1", "seedance2FromBot", `"duration":15`, true},
		{"2.0业务时长交上游校验", "seedance2FromBot:1.1", "seedance2FromBot", `"duration":16`, true},
		{"业务最小时长交上游校验", "seedance2FromBot:1.1", "seedance2FromBot", `"duration":1`, true},
		{"2.5最大时长", "seedance-2-5FromBot:1.1", "doubao-seedance-2-5-bot-THD", `"duration":30,"output_format":"mov","omni_reference_task_type":"edit"`, true},
		{"缺少映射", "seedance2FromBot:1.1", "doubao-seedance-2-0", `"duration":8`, false},
		{"2.0业务参数及扩展字段透传", "seedance2FromBot:1.1", "seedance2FromBot", `"resolution":"future-resolution","output_format":"future-format","omni_reference_task_type":"future-reference","bitrate_mode":"future-bitrate","provider_extension":{"enabled":false,"level":0}`, true},
		{"2.5业务参数及扩展字段透传", "seedance-2-5FromBot:1.1", "doubao-seedance-2-5-bot-THD", `"resolution":"future-resolution","output_format":"future-format","omni_reference_task_type":"future-reference","bitrate_mode":"high","provider_extension":{"enabled":false,"level":0}`, true},
		{"计费时长不能为零", "seedance2FromBot:1.1", "seedance2FromBot", `"duration":0`, false},
		{"计费时长不能超过安全上限", "seedance-2-5FromBot:1.1", "doubao-seedance-2-5-bot-THD", `"duration":31`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adapter := GetTaskAdaptor(constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeMLSVNEX)))
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://video.example.com/ai/api/" + tc.path, ApiKey: "sk-local-test", UpstreamModelName: tc.mapped}}
			adapter.Init(info)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			body := `{"model":"doubao-seedance-2-0","content":[{"type":"text","text":"产品展示"}],` + tc.parameters + `}`
			ctx.Request = httptest.NewRequest(http.MethodPost, "/ark/api/v3/contents/generations/tasks", strings.NewReader(body))
			ctx.Request.Header.Set("Content-Type", "application/json")
			taskErr := adapter.ValidateRequestAndSetAction(ctx, info)
			err := adapter.(channel.TaskBillingRequestPreparer).PrepareBillingRequest(ctx, info)
			if tc.valid {
				require.Nil(t, taskErr)
				require.NoError(t, err)
				requestBody, err := adapter.BuildRequestBody(ctx, info)
				require.NoError(t, err)
				data, err := io.ReadAll(requestBody)
				require.NoError(t, err)
				assert.JSONEq(t, body, string(data), "业务参数及未知扩展字段应完整透传")
			} else {
				require.Error(t, err)
			}
		})
	}
	adapter := GetTaskPollingAdaptor(constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeMLSVNEX)))
	for _, status := range []string{"queued", "running", "failed", "cancelled", "expired"} {
		result, err := adapter.ParseTaskResult(&model.Task{}, nil, []byte(fmt.Sprintf(`{"status":%q,"error":{"code":"Rejected","message":"request rejected"}}`, status)))
		require.NoError(t, err)
		if status == "queued" {
			assert.Equal(t, model.TaskStatusQueued, result.Status)
		} else if status == "running" {
			assert.Equal(t, model.TaskStatusInProgress, result.Status)
		} else {
			assert.Equal(t, model.TaskStatusFailure, result.Status)
		}
	}
	for _, body := range []string{`{}`, `{"status":"unknown"}`, `{"error":{"code":"InternalServiceError"}}`, `{"status":"succeeded","content":{"video_url":"https://example.com/a.mp4"}}`} {
		_, err := adapter.ParseTaskResult(&model.Task{}, nil, []byte(body))
		require.Error(t, err)
	}
	classifier := adapter.(channel.TaskSubmitOutcomeClassifier)
	assert.True(t, classifier.TaskSubmitOutcomeUnknown(&taskdto.TaskError{Code: "invalid_response", StatusCode: 502}))
	assert.True(t, classifier.TaskSubmitOutcomeUnknown(&taskdto.TaskError{Code: "fail_to_fetch_task", StatusCode: 503}))
	assert.False(t, classifier.TaskSubmitOutcomeUnknown(&taskdto.TaskError{Code: "fail_to_fetch_task", StatusCode: 400}))
}
