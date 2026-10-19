package channel_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/ali"
	"github.com/QuantumNous/new-api/relay/channel/task/turbovideo"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	relaykitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDoTaskApiRequestLogsUnifiedUpstreamRequestAndResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()
	logBuffer := captureTaskUpstreamLogs(t)
	requestBody := `{"model":"doubao-seedance-2-0","content":[{"type":"text","text":"test"}]}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.JSONEq(t, requestBody, string(body))
		assert.Equal(t, int64(len(requestBody)), r.ContentLength)
		assert.Equal(t, "Bearer upstream-secret", r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"InvalidParameter","message":"invalid material"}}`))
	}))
	defer server.Close()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, relayconstant.OfficialVideoTaskPath, nil)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, "req-video-upstream")
	c.Set("channel_name", "seedance-primary")
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), common.RequestIdKey, "req-video-upstream"))

	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType:    constant.ChannelTypeTurboVideo,
		ChannelId:      90,
		ChannelBaseUrl: server.URL,
		ApiKey:         "upstream-secret",
	}}
	adaptor := &turbovideo.TaskAdaptor{}
	adaptor.Init(info)

	resp, err := adaptor.DoRequest(c, info, strings.NewReader(requestBody))
	require.NoError(t, err)
	require.NotNil(t, resp)
	responseBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.JSONEq(t, `{"error":{"code":"InvalidParameter","message":"invalid material"}}`, string(responseBody))

	logOutput := logBuffer.String()
	requestLine := taskUpstreamLogLine(t, logOutput, "video_upstream_request")
	responseLine := taskUpstreamLogLine(t, logOutput, "video_upstream_response")
	assert.Contains(t, logOutput, `| req-video-upstream | video_upstream_request`)
	assert.NotContains(t, requestLine, `request_id=`)
	assert.Contains(t, requestLine, `stage="submit" attempt=1`)
	assert.Contains(t, requestLine, `method="POST"`)
	assert.Contains(t, requestLine, `channel_id=90`)
	assert.Contains(t, requestLine, `channel_name="seedance-primary"`)
	assert.Contains(t, requestLine, `provider="turbo-video"`)
	assert.Contains(t, requestLine, "body="+requestBody)
	assert.NotContains(t, requestLine, "filter_flag=")
	assert.Contains(t, responseLine, `method="POST" target="`+server.URL+`/api/v3/contents/generations/tasks" status_code=400 body={"error":{"code":"InvalidParameter","message":"invalid material"}}`)
	assert.Less(t, strings.Index(logOutput, "video_upstream_request "), strings.Index(logOutput, "video_upstream_response "))
	assert.Equal(t, 1, strings.Count(logOutput, "video_upstream_request "))
	assert.Equal(t, 1, strings.Count(logOutput, "video_upstream_response "))
	assert.NotContains(t, logOutput, "upstream-secret")
}

func TestDoTaskApiRequestLogsMiniMaxNativePath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()
	logBuffer := captureTaskUpstreamLogs(t)
	requestBody := `{"model":"MiniMax-H3","prompt":"test"}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.JSONEq(t, requestBody, string(body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"task_id":"upstream-task-1"}`))
	}))
	defer server.Close()

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v2/video_generation", nil)
	c.Set(common.RequestIdKey, "req-minimax-upstream")
	c.Set("channel_name", "aihub")
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), common.RequestIdKey, "req-minimax-upstream"))

	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType:    constant.ChannelTypeTaskPlugin,
		ChannelId:      91,
		ChannelBaseUrl: server.URL,
		ApiKey:         "upstream-secret",
	}}
	adaptor := &testTaskRequestAdaptor{provider: "aihub", target: server.URL + "/v2/video_generation"}
	resp, err := channel.DoTaskApiRequest(adaptor, c, info, strings.NewReader(requestBody))
	require.NoError(t, err)
	require.NotNil(t, resp)
	_, err = io.Copy(io.Discard, resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	logOutput := logBuffer.String()
	requestLine := taskUpstreamLogLine(t, logOutput, "video_upstream_request")
	responseLine := taskUpstreamLogLine(t, logOutput, "video_upstream_response")
	assert.Contains(t, logOutput, `| req-minimax-upstream | video_upstream_request`)
	assert.Contains(t, requestLine, `channel_id=91`)
	assert.Contains(t, requestLine, `channel_name="aihub"`)
	assert.Contains(t, requestLine, `provider="aihub"`)
	assert.Contains(t, requestLine, `target="`+server.URL+`/v2/video_generation"`)
	assert.Contains(t, responseLine, `status_code=200 body={"task_id":"upstream-task-1"}`)
	assert.NotContains(t, logOutput, "upstream-secret")
}

type testTaskRequestAdaptor struct {
	provider string
	target   string
}

func (a *testTaskRequestAdaptor) BuildRequestURL(*relaycommon.RelayInfo) (string, error) {
	return a.target, nil
}
func (a *testTaskRequestAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+info.ApiKey)
	return nil
}
func (a *testTaskRequestAdaptor) GetChannelName() string { return a.provider }

func TestDoTaskApiRequestLogsAliFilterFlag(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()

	for _, testCase := range []struct {
		name                  string
		disableDataInspection bool
		wantFilterFlag        string
	}{
		{name: "default inspection", wantFilterFlag: "false"},
		{name: "authorized inspection bypass", disableDataInspection: true, wantFilterFlag: "true"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			logBuffer := captureTaskUpstreamLogs(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, err := io.Copy(io.Discard, r.Body)
				require.NoError(t, err)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"output":{"task_id":"upstream-task"}}`))
			}))
			defer server.Close()

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, relayconstant.OfficialVideoTaskPath, nil)
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(common.RequestIdKey, "req-ali-filter-flag")
			c.Set("channel_name", "wan-primary")
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), common.RequestIdKey, "req-ali-filter-flag"))

			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:    constant.ChannelTypeAli,
				ChannelId:      95,
				ChannelBaseUrl: server.URL,
				ApiKey:         "ali-upstream-secret",
				ChannelOtherSettings: relaykitdto.ChannelOtherSettings{
					DisableDataInspection: testCase.disableDataInspection,
				},
			}}
			adaptor := &ali.TaskAdaptor{}
			adaptor.Init(info)

			resp, err := adaptor.DoRequest(c, info, strings.NewReader(`{"model":"wan3.0-video"}`))
			require.NoError(t, err)
			require.NotNil(t, resp)
			_, err = io.Copy(io.Discard, resp.Body)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			requestLine := taskUpstreamLogLine(t, logBuffer.String(), "video_upstream_request")
			assert.Contains(t, requestLine, "filter_flag="+testCase.wantFilterFlag)
			assert.NotContains(t, requestLine, "ali-upstream-secret")
			assert.NotContains(t, requestLine, "X-DashScope-DataInspection")
		})
	}
}

func captureTaskUpstreamLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	logBuffer := &bytes.Buffer{}
	common.LogWriterMu.Lock()
	originalWriter := gin.DefaultWriter
	originalErrorWriter := gin.DefaultErrorWriter
	gin.DefaultWriter = logBuffer
	gin.DefaultErrorWriter = logBuffer
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter = originalWriter
		gin.DefaultErrorWriter = originalErrorWriter
		common.LogWriterMu.Unlock()
	})
	return logBuffer
}

func taskUpstreamLogLine(t *testing.T, output, event string) string {
	t.Helper()
	markerIndex := strings.Index(output, event+" ")
	require.NotEqual(t, -1, markerIndex)
	line := output[markerIndex:]
	if end := strings.IndexByte(line, '\n'); end >= 0 {
		line = line[:end]
	}
	return line
}
