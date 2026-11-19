package relay

import (
	"bytes"
	"context"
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
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	tasklumlum "github.com/QuantumNous/new-api/relay/channel/task/lumlum"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// 两个公开入口共用原生任务注册；真实 HTTP 模拟验证厂商私有协议不会泄露到客户端。
func TestLumlumRegisteredTaskFlow(t *testing.T) {
	service.InitHttpClient()
	client := service.GetHttpClient()
	originalTransport := client.Transport
	logs := &bytes.Buffer{}
	common.LogWriterMu.Lock()
	originalWriter, originalErrorWriter := gin.DefaultWriter, gin.DefaultErrorWriter
	gin.DefaultWriter, gin.DefaultErrorWriter = logs, logs
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		client.Transport = originalTransport
		common.LogWriterMu.Lock()
		gin.DefaultWriter, gin.DefaultErrorWriter = originalWriter, originalErrorWriter
		common.LogWriterMu.Unlock()
	})
	for _, publicPath := range []string{"/api/v3/contents/generations/tasks", "/ark/api/v3/contents/generations/tasks"} {
		t.Run(publicPath, func(t *testing.T) {
			logs.Reset()
			queryBody := `{"id":"gen_private","status":"processing","type":"video","output":null,"billing":{"usage_tokens":null}}`
			queryStatus := http.StatusOK
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "Bearer sk-local-test", r.Header.Get("Authorization"))
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Request-Id", "submit-request-id")
				if r.Method == http.MethodPost {
					assert.Equal(t, "/api/open-platform/v1/videos/generations", r.URL.Path)
					assert.Equal(t, "task_public", r.Header.Get("Idempotency-Key"))
					body, err := io.ReadAll(r.Body)
					require.NoError(t, err)
					assert.JSONEq(t, `{"model":"dreamina-seedance-2-0-260128-max","content":[{"type":"text","text":"晨光下的产品特写"},{"type":"image_url","role":"first_frame","image_url":{"url":"https://media.example/first.png"}}],"duration":5,"resolution":"480p","seed":0,"generate_audio":false,"watermark":false,"return_last_frame":true}`, string(body))
					w.WriteHeader(http.StatusAccepted)
					_, _ = io.WriteString(w, `{"id":"gen_private","status":"queued","type":"video","billing":{"max_reservation_cents":1472}}`)
					return
				}
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "/api/open-platform/v1/tasks/gen_private", r.URL.Path)
				w.WriteHeader(queryStatus)
				_, _ = io.WriteString(w, queryBody)
			}))
			defer server.Close()
			client.Transport = server.Client().Transport
			platform := constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeLumlum))
			adapter := GetTaskAdaptor(platform)
			require.IsType(t, &tasklumlum.TaskAdaptor{}, adapter)
			assert.Nil(t, GetLegacyTaskAdaptor(platform))
			assert.Equal(t, []constant.EndpointType{constant.EndpointTypeSeedance}, common.GetEndpointTypesByChannelType(constant.ChannelTypeLumlum, "dreamina-seedance-2-0"))
			apiType, _ := common.ChannelType2APIType(constant.ChannelTypeLumlum)
			assert.Equal(t, -1, apiType)
			_, supportsMaterials := service.UnifiedVideoMaterialProviderForChannel(&model.Channel{Type: constant.ChannelTypeLumlum})
			assert.False(t, supportsMaterials)
			info := &relaycommon.RelayInfo{
				ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeLumlum, ChannelBaseUrl: server.URL + "/api/open-platform/v1/", ApiKey: "sk-local-test", IsModelMapped: true, UpstreamModelName: "dreamina-seedance-2-0-260128-max"},
				OriginModelName: "dreamina-seedance-2-0",
				TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_public"},
			}
			adapter.Init(info)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, publicPath, strings.NewReader(`{"model":"dreamina-seedance-2-0","content":[{"type":"text","text":"晨光下的产品特写"},{"type":"image_url","role":"first_frame","image_url":{"url":"https://media.example/first.png"}}],"duration":5,"resolution":"480p","seed":0,"generate_audio":false,"watermark":false,"return_last_frame":true}`))
			ctx.Request.Header.Set("Content-Type", "application/json")
			ctx.Request.Header.Set("Idempotency-Key", "untrusted-shared-key")
			require.Nil(t, adapter.ValidateRequestAndSetAction(ctx, info))
			require.NoError(t, adapter.(channel.TaskBillingRequestPreparer).PrepareBillingRequest(ctx, info))
			body, err := adapter.BuildRequestBody(ctx, info)
			require.NoError(t, err)
			resp, err := adapter.DoRequest(ctx, info, body)
			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, resp.StatusCode, "202 只在当前适配器转换为统一受理成功")
			submitted, taskErr := adapter.ParseResponse(ctx, resp, info)
			require.Nil(t, taskErr)
			assert.Contains(t, logs.String(), "status_code=202", "提交日志必须保留上游真实 HTTP 状态")
			assert.NotContains(t, logs.String(), "status_code=200")
			assert.False(t, ctx.Writer.Written())
			assert.Equal(t, "gen_private", submitted.UpstreamTaskID)
			assert.Equal(t, "submit-request-id", info.UpstreamRequestID)
			assert.Equal(t, "task_public", gjson.GetBytes(submitted.TaskData, "id").String())
			assert.NotContains(t, string(submitted.TaskData), "gen_private")
			// 重建请求头仍使用同一平台任务 ID，不能因重试或客户端幂等键而变化。
			retryRequest := httptest.NewRequest(http.MethodPost, "/", nil)
			require.NoError(t, adapter.BuildRequestHeader(ctx, retryRequest, info))
			assert.Equal(t, "task_public", retryRequest.Header.Get("Idempotency-Key"))

			task := &model.Task{TaskID: "task_public", Platform: platform, Properties: model.Properties{OriginModelName: info.OriginModelName}, PrivateData: model.TaskPrivateData{UpstreamTaskID: submitted.UpstreamTaskID}}
			poller := GetTaskPollingAdaptor(platform)
			// 全新轮询实例仅依赖持久化凭证、地址和私有任务 ID。
			for _, status := range []string{"queued", "processing", "succeeded", "failed"} {
				queryBody = fmt.Sprintf(`{"id":"gen_private","type":"video","status":%q,"output_format":"mp4","output":{"video_url":"https://ark.example.volces.com/video.mp4?X-Tos-Signature=video","last_frame_url":"https://ark.example.volces.com/last.png?X-Tos-Signature=frame"},"billing":{"usage_tokens":80770,"charged_cents":999999},"error":{"code":"GenerationRejected","message":"Reference image was rejected"},"upstream_error":{"secret":"private-diagnostic"}}`, status)
				resp, err = poller.FetchTask(info.ChannelBaseUrl, info.ApiKey, task, "")
				require.NoError(t, err)
				data, err := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				require.NoError(t, err)
				result, err := poller.ParseTaskResult(task, resp, data)
				require.NoError(t, err)
				assert.NotContains(t, string(data), "charged_cents")
				assert.NotContains(t, string(data), "private-diagnostic")
				assert.NotContains(t, string(data), "gen_private")
				switch status {
				case "queued":
					assert.Equal(t, model.TaskStatusQueued, result.Status)
				case "processing":
					assert.Equal(t, model.TaskStatusInProgress, result.Status)
				case "failed":
					assert.Equal(t, model.TaskStatusFailure, result.Status, "必须进入统一异步失败退款路径")
					assert.Equal(t, "GenerationRejected: Reference image was rejected", result.Reason)
				case "succeeded":
					assert.Equal(t, model.TaskStatusSuccess, result.Status)
					assert.Equal(t, 80770, result.CompletionTokens)
					assert.Equal(t, 80770, result.TotalTokens)
					task.Status, task.Data, task.PrivateData.ResultURL = model.TaskStatusSuccess, data, result.Url
					ark := TaskModel2VolcArkVideoTask(task)
					assert.Equal(t, "task_public", ark.ID)
					assert.Equal(t, info.OriginModelName, ark.Model)
					assert.Equal(t, "mp4", ark.OutputFormat)
					require.NotNil(t, ark.Content)
					assert.Equal(t, "https://ark.example.volces.com/video.mp4?X-Tos-Signature=video", ark.Content.VideoURL)
					assert.Equal(t, "https://ark.example.volces.com/last.png?X-Tos-Signature=frame", ark.Content.LastFrameURL)
					require.NotNil(t, ark.Usage)
					assert.Equal(t, 80770, ark.Usage.CompletionTokens)
					unified := TaskModel2VideoGenerationTask(task)
					assert.Equal(t, "task_public", unified.ID)
				}
			}
			for _, status := range []int{401, 404, 429, 503} {
				queryStatus = status
				_, err := poller.FetchTask(info.ChannelBaseUrl, info.ApiKey, task, "")
				require.Error(t, err, "查询错误不能当作终态退款或重新提交")
			}
			queryStatus = http.StatusOK
			for _, invalid := range []string{
				`{}`, `{"id":"gen_private","type":"video","status":"unknown"}`,
				`{"id":"different-task","type":"video","status":"failed"}`,
				`{"id":"gen_private","type":"video","status":"succeeded","output":{}}`,
				`{"id":"gen_private","type":"video","status":"succeeded","output":{"video_url":"https://media.example/video.mp4"},"billing":{"usage_tokens":-1}}`,
				`{"id":"gen_private","type":"video","status":"succeeded","output":{"video_url":"https://media.example/video.mp4"},"billing":{"usage_tokens":2147483648}}`,
			} {
				queryBody = invalid
				_, err := poller.FetchTask(info.ChannelBaseUrl, info.ApiKey, task, "")
				require.Error(t, err)
			}
			cancelled, cancel := context.WithCancel(context.Background())
			cancel()
			_, err = poller.(service.ContextTaskPollingAdaptor).FetchTaskWithContext(cancelled, info.ChannelBaseUrl, info.ApiKey, task, "")
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}

// 新渠道必须沿用模型表达式计费，缺少定价时不能悄悄回落为固定价格。
func TestLumlumRequiresVideoPricing(t *testing.T) {
	require.NoError(t, i18n.Init())
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/ark/api/v3/contents/generations/tasks", nil)
	info := &relaycommon.RelayInfo{
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeLumlum},
		OriginModelName: "lumlum-unconfigured-test-model",
	}
	_, err := taskPriceDataPerCall(ctx, info, &tasklumlum.TaskAdaptor{}, info.OriginModelName)
	require.Error(t, err)
}

// 请求边界在扣费前拒绝不支持的素材引用及越界时长，不能静默伪造素材能力。
func TestLumlumRequestValidation(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"HTTPS图片", `{"model":"dreamina-seedance-2-0","content":[{"type":"image_url","image_url":{"url":"https://media.example/a.png"}}],"duration":5}`, true},
		{"素材引用", `{"model":"dreamina-seedance-2-0","content":[{"type":"image_url","image_url":{"url":"asset://asset-private"}}]}`, false},
		{"非HTTPS参考", `{"model":"dreamina-seedance-2-0","content":[{"type":"audio_url","audio_url":{"url":"http://media.example/a.mp3"}}]}`, false},
		{"不支持样片", `{"model":"dreamina-seedance-2-0","content":[{"type":"draft_task","draft_task":{"id":"task_other"}}]}`, false},
		{"时长越界", `{"model":"dreamina-seedance-2-0","content":[{"type":"text","text":"产品特写"}],"duration":2147483647}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &tasklumlum.TaskAdaptor{}
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://video.example/api", ApiKey: "sk-test"}}
			a.Init(info)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(tc.body))
			ctx.Request.Header.Set("Content-Type", "application/json")
			err := a.ValidateRequestAndSetAction(ctx, info)
			if tc.valid {
				require.Nil(t, err)
			} else {
				require.NotNil(t, err)
				assert.Equal(t, 400, err.StatusCode)
			}
		})
	}
}

// 提交响应残缺和未知受理状态不能触发跨渠道重复生成。
func TestLumlumUnknownSubmitOutcomes(t *testing.T) {
	a := &tasklumlum.TaskAdaptor{}
	for _, body := range []string{`{}`, `{"id":123,"type":"video","status":"queued"}`, `{"id":"gen_private","type":"image","status":"queued"}`, `{"id":"gen_private","type":"video","status":"unknown"}`, `<html>error</html>`} {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		_, taskErr := a.ParseResponse(ctx, &http.Response{StatusCode: 202, Body: io.NopCloser(strings.NewReader(body))}, &relaycommon.RelayInfo{})
		require.NotNil(t, taskErr)
		assert.True(t, a.TaskSubmitOutcomeUnknown(taskErr))
		assert.False(t, ctx.Writer.Written())
	}
	for _, tc := range []struct {
		code    string
		status  int
		unknown bool
	}{
		{"do_request_failed", 500, true}, {"invalid_response", 502, true},
		{"fail_to_fetch_task", 202, true}, {"fail_to_fetch_task", 503, true},
		{"fail_to_fetch_task", 408, true}, {"fail_to_fetch_task", 400, false}, {"fail_to_fetch_task", 429, false},
	} {
		assert.Equal(t, tc.unknown, a.TaskSubmitOutcomeUnknown(&taskdto.TaskError{Code: tc.code, StatusCode: tc.status}))
	}
}
