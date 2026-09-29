package dxseedance

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDXSeedanceTaskUsesPrivatePathAndPublicTaskID(t *testing.T) {
	adaptor := &TaskAdaptor{}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelBaseUrl: "https://video.example.com", ApiKey: "sk-dx-test",
	}})
	url, err := adaptor.BuildRequestURL(nil)
	require.NoError(t, err)
	assert.Equal(t, "https://video.example.com/v1/seedance/v3/contents/generations/tasks", url)

	request := httptest.NewRequest(http.MethodPost, url, nil)
	require.NoError(t, adaptor.BuildRequestHeader(nil, request, nil))
	assert.Equal(t, "Bearer sk-dx-test", request.Header.Get("Authorization"))

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	response := &http.Response{Body: io.NopCloser(strings.NewReader(`{"id":"cgt-dx-upstream","status":"queued"}`))}
	info := &relaycommon.RelayInfo{
		OriginModelName: "public-seedance", TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task-public"},
	}
	upstreamID, _, taskErr := adaptor.DoResponse(ctx, response, info)
	require.Nil(t, taskErr)
	assert.Equal(t, "cgt-dx-upstream", upstreamID)
	assert.Contains(t, recorder.Body.String(), `"id":"task-public"`)
	assert.NotContains(t, recorder.Body.String(), "cgt-dx-upstream")

	succeeded, err := adaptor.ParseTaskResult([]byte(`{"status":"succeeded","content":{"video_url":"https://video.example.com/result.mp4","last_frame_url":"https://video.example.com/last.png"},"usage":{"completion_tokens":216900}}`))
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusSuccess, succeeded.Status)
	assert.Equal(t, 216900, succeeded.CompletionTokens)
	failed, err := adaptor.ParseTaskResult([]byte(`{"status":"failed","error":{"code":"TASK_FAILED","message":"upstream rejected"}}`))
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusFailure, failed.Status)

	missing := &taskdto.TaskError{Code: "fail_to_fetch_task", StatusCode: http.StatusBadRequest, Message: `{"error":{"code":"InvalidParameter","message":"The specified asset asset-upstream is not found"}}`}
	assert.Nil(t, adaptor.ConfirmedMissingVideoAssetBindings(missing, map[string]string{"asset-public": "asset-upstream"}))
}
