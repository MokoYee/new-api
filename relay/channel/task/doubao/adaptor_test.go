package doubao

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBuildRequestBodyPassesSeedanceWatermarkAndBitrateMode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(`{
		"model":"doubao-seedance-2-0-260128",
		"prompt":"生成视频",
		"watermark":false,
		"bitrate_mode":"high"
	}`))
	ctx.Request.Header.Set("Content-Type", "application/json")

	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		IsModelMapped:     true,
		UpstreamModelName: "doubao-seedance-2-0-260128",
	}}
	var request relaycommon.TaskSubmitReq
	require.NoError(t, common.UnmarshalBodyReusable(ctx, &request))
	ctx.Set("task_request", request)
	adaptor := &TaskAdaptor{}

	body, err := adaptor.BuildRequestBody(ctx, info)
	require.NoError(t, err)
	data, err := io.ReadAll(body)
	require.NoError(t, err)
	require.JSONEq(t, `{
		"model":"doubao-seedance-2-0-260128",
		"content":[{"type":"text","text":"生成视频"}],
		"watermark":false,
		"bitrate_mode":"high"
	}`, string(data))
}
