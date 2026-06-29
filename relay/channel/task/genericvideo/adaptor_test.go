package genericvideo

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBuildRequestURLUsesVideoGenerationsPath(t *testing.T) {
	adaptor := &TaskAdaptor{}
	adaptor.Init(&relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelBaseUrl: "https://token.genvia.ai/",
		},
	})

	got, err := adaptor.BuildRequestURL(&relaycommon.RelayInfo{})
	if err != nil {
		t.Fatalf("BuildRequestURL error = %v", err)
	}
	if got != "https://token.genvia.ai/v1/video/generations" {
		t.Fatalf("BuildRequestURL = %q", got)
	}
}

func TestBuildRequestBodyPreservesBodyAndAppliesModelMapping(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", strings.NewReader(`{"model":"public-model","prompt":"dog running","metadata":{"duration":5}}`))
	c.Request.Header.Set("Content-Type", "application/json")

	adaptor := &TaskAdaptor{}
	body, err := adaptor.BuildRequestBody(c, &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			IsModelMapped:     true,
			UpstreamModelName: "upstream-model",
		},
	})
	if err != nil {
		t.Fatalf("BuildRequestBody error = %v", err)
	}
	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("ReadAll error = %v", err)
	}

	want := `{"model":"upstream-model","prompt":"dog running","metadata":{"duration":5}}`
	if string(data) != want {
		t.Fatalf("body = %s, want %s", data, want)
	}
}

func TestEstimateBillingDoesNotUseDurationAsSecondsRatio(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("task_request", relaycommon.TaskSubmitReq{
		Metadata: map[string]interface{}{
			"duration": float64(5),
		},
	})

	got := (&TaskAdaptor{}).EstimateBilling(c, &relaycommon.RelayInfo{})
	if len(got) != 0 {
		t.Fatalf("billing ratios = %#v, want empty", got)
	}
}

func TestDoResponseExtractsTaskID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{"data":{"task_id":"upstream-task-1"}}`)),
	}
	taskID, _, taskErr := (&TaskAdaptor{}).DoResponse(c, resp, &relaycommon.RelayInfo{
		OriginModelName: "dreamina-seedance-2-0-260128",
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			PublicTaskID: "task_public_1",
		},
	})
	if taskErr != nil {
		t.Fatalf("DoResponse taskErr = %v", taskErr)
	}
	if taskID != "upstream-task-1" {
		t.Fatalf("taskID = %q", taskID)
	}
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
}

func TestFetchTaskUsesVideoGenerationsTaskPath(t *testing.T) {
	var gotPath string
	var gotAuthorization string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuthorization = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"SUCCESS"}`))
	}))
	defer server.Close()

	resp, err := (&TaskAdaptor{}).FetchTask(server.URL+"/", "test-key", map[string]any{
		"task_id": "task-upstream-1",
	}, "")
	if err != nil {
		t.Fatalf("FetchTask error = %v", err)
	}
	defer resp.Body.Close()

	if gotPath != "/v1/video/generations/task-upstream-1" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotAuthorization != "Bearer test-key" {
		t.Fatalf("authorization = %q", gotAuthorization)
	}
}

func TestParseTaskResultExtractsSuccessVideoURL(t *testing.T) {
	body := []byte(`{
		"data": {
			"status": "SUCCESS",
			"usage": {
				"completion_tokens": 108900,
				"total_tokens": 108900
			},
			"content": {
				"video_url": "https://example.com/video.mp4"
			}
		}
	}`)

	got, err := (&TaskAdaptor{}).ParseTaskResult(body)
	if err != nil {
		t.Fatalf("ParseTaskResult error = %v", err)
	}
	if got.Status != model.TaskStatusSuccess {
		t.Fatalf("status = %q", got.Status)
	}
	if got.Url != "https://example.com/video.mp4" {
		t.Fatalf("url = %q", got.Url)
	}
	if got.TotalTokens != 108900 {
		t.Fatalf("total tokens = %d", got.TotalTokens)
	}
	if got.CompletionTokens != 108900 {
		t.Fatalf("completion tokens = %d", got.CompletionTokens)
	}
}

func TestParseTaskResultExtractsNestedNewAPIWrappedVideoURL(t *testing.T) {
	body := []byte(`{
		"code": "success",
		"data": {
			"status": "SUCCESS",
			"result_url": "https://api.chinarouter.net/v1/videos/task_public/content",
			"data": {
				"content": {
					"video_url": "https://model.service-inference.ai/v1/video/files/mvt-test"
				},
				"usage": {
					"completion_tokens": 50638,
					"total_tokens": 50638
				}
			}
		}
	}`)

	got, err := (&TaskAdaptor{}).ParseTaskResult(body)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusSuccess, got.Status)
	require.Equal(t, "https://model.service-inference.ai/v1/video/files/mvt-test", got.Url)
	require.Equal(t, 50638, got.TotalTokens)
}
