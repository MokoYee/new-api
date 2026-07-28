package turbovideo

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBuildRequestURLUsesTurboContentGenerationTasksPath(t *testing.T) {
	adaptor := &TaskAdaptor{}
	adaptor.Init(&relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelBaseUrl: "https://turbo-api.com/",
		},
	})

	got, err := adaptor.BuildRequestURL(&relaycommon.RelayInfo{})
	require.NoError(t, err)
	require.Equal(t, "https://turbo-api.com/api/v3/contents/generations/tasks", got)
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
	require.NoError(t, err)
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	require.Equal(t, "/v1/video/generations/task-upstream-1", gotPath)
	require.Equal(t, "Bearer test-key", gotAuthorization)
}

func TestBuildCreateRequestPreservesBodyAndAppliesModelMapping(t *testing.T) {
	var gotPath string
	var gotAuthorization string
	var gotContentType string
	var gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuthorization = r.Header.Get("Authorization")
		gotContentType = r.Header.Get("Content-Type")
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		gotBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"task-upstream-1"}`))
	}))
	defer server.Close()

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(`{"model":"public-model","prompt":"cat","content":[{"type":"text","text":"cat"}]}`))
	c.Request.Header.Set("Content-Type", "application/json")

	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelBaseUrl:    server.URL,
			ApiKey:            "upstream-key",
			IsModelMapped:     true,
			UpstreamModelName: "upstream-model",
		},
	}
	adaptor := &TaskAdaptor{}
	adaptor.Init(info)

	requestURL, err := adaptor.BuildRequestURL(info)
	require.NoError(t, err)
	requestBody, err := adaptor.BuildRequestBody(c, info)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, requestURL, requestBody)
	require.NoError(t, err)
	require.NoError(t, adaptor.BuildRequestHeader(c, req, info))

	resp, err := server.Client().Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()

	require.Equal(t, "/api/v3/contents/generations/tasks", gotPath)
	require.Equal(t, "Bearer upstream-key", gotAuthorization)
	require.Equal(t, "application/json", gotContentType)
	require.JSONEq(t, `{"model":"upstream-model","prompt":"cat","content":[{"type":"text","text":"cat"}]}`, gotBody)
}

func TestValidateRequestAllowsContentOnlyRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	body := `{"model":"dreamina-seedance-2-0-260128","content":[{"type":"text","text":"cat running"}]}`
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	info := &relaycommon.RelayInfo{}
	taskErr := (&TaskAdaptor{}).ValidateRequestAndSetAction(c, info)
	require.Nil(t, taskErr)
	require.Equal(t, constant.TaskActionGenerate, info.Action)

	req, err := relaycommon.GetTaskRequest(c)
	require.NoError(t, err)
	require.Empty(t, req.Prompt)
	require.Equal(t, "dreamina-seedance-2-0-260128", req.Model)

	requestBody, err := (&TaskAdaptor{}).BuildRequestBody(c, &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{},
	})
	require.NoError(t, err)
	data, err := io.ReadAll(requestBody)
	require.NoError(t, err)
	require.JSONEq(t, body, string(data))
}

func TestValidateRequestRejectsInvalidJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(`{"model":`))
	c.Request.Header.Set("Content-Type", "application/json")

	taskErr := (&TaskAdaptor{}).ValidateRequestAndSetAction(c, &relaycommon.RelayInfo{})
	require.NotNil(t, taskErr)
	require.Equal(t, "invalid_request", taskErr.Code)
	require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
	require.True(t, taskErr.LocalError)
}

func TestEstimateBillingUsesOfficialDreaminaSeedancePricingTiers(t *testing.T) {
	testCases := []struct {
		name       string
		model      string
		resolution string
		hasVideo   bool
		wantRatio  float64
	}{
		{name: "standard 720 image input", model: "dreamina-seedance-2-0-260128", resolution: "720p", wantRatio: 7.0 / 4.3},
		{name: "standard 720 video input", model: "dreamina-seedance-2-0-260128", resolution: "720p", hasVideo: true, wantRatio: 1},
		{name: "standard 1080 image input", model: "dreamina-seedance-2-0-260128", resolution: "1080p", wantRatio: 7.7 / 4.3},
		{name: "standard 1080 video input", model: "dreamina-seedance-2-0-260128", resolution: "1080p", hasVideo: true, wantRatio: 4.7 / 4.3},
		{name: "standard 4k image input", model: "dreamina-seedance-2-0-260128", resolution: "4K", wantRatio: 4.0 / 4.3},
		{name: "standard 4k video input", model: "dreamina-seedance-2-0-260128", resolution: "4K", hasVideo: true, wantRatio: 2.4 / 4.3},
		{name: "fast image input", model: "dreamina-seedance-2-0-fast-260128", resolution: "720p", wantRatio: 5.6 / 3.3},
		{name: "fast video input", model: "dreamina-seedance-2-0-fast-260128", resolution: "720p", hasVideo: true, wantRatio: 1},
		{name: "mini image input", model: "dreamina-seedance-2-0-mini-260615", resolution: "480p", wantRatio: 3.5 / 2.1},
		{name: "mini video input", model: "dreamina-seedance-2-0-mini", resolution: "480p", hasVideo: true, wantRatio: 1},
		{name: "missing resolution uses standard tier", model: "dreamina-seedance-2-0", wantRatio: 7.0 / 4.3},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			contentType := "image_url"
			if testCase.hasVideo {
				contentType = "video_url"
			}
			body := fmt.Sprintf(
				`{"model":"public-model","content":[{"type":"text","text":"hello"},{"type":"%s"}],"resolution":"%s"}`,
				contentType,
				testCase.resolution,
			)
			gin.SetMode(gin.TestMode)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{
					UpstreamModelName: testCase.model,
				},
				TaskRelayInfo: &relaycommon.TaskRelayInfo{},
			}
			adaptor := &TaskAdaptor{}
			adaptor.Init(info)
			require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))

			ratios := adaptor.EstimateBilling(c, info)

			require.InDelta(t, testCase.wantRatio, ratios["turbo_tier"], 1e-9)
			require.Equal(t, strings.ToLower(testCase.resolution), info.TaskRelayInfo.BillingResolution)
			require.NotNil(t, info.TaskRelayInfo.BillingInputHasVideo)
			require.Equal(t, testCase.hasVideo, *info.TaskRelayInfo.BillingInputHasVideo)
		})
	}
}

func TestEstimateBillingSkipsUnknownTurboModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/v3/contents/generations/tasks",
		strings.NewReader(`{"model":"future-model","content":[{"type":"text","text":"hello"}],"resolution":"720p"}`),
	)
	c.Request.Header.Set("Content-Type", "application/json")
	info := &relaycommon.RelayInfo{
		ChannelMeta:   &relaycommon.ChannelMeta{UpstreamModelName: "future-model"},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{},
	}
	adaptor := &TaskAdaptor{}
	adaptor.Init(info)
	require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))

	require.Nil(t, adaptor.EstimateBilling(c, info))
}

func TestConfirmedMissingVideoAssetBindingsUsesTurboContract(t *testing.T) {
	bindings := map[string]string{
		"asset-public-a": "asset-upstream-a",
		"asset-public-b": "asset-upstream-b",
	}
	tests := []struct {
		name    string
		message string
		want    map[string]string
	}{
		{
			name:    "deleted registered asset",
			message: `{"error":{"code":"InvalidParameter","message":"The parameter content[1].image_url.url specified in the request is not valid: The specified asset asset-upstream-b is not found"}}`,
			want:    map[string]string{"asset-public-b": "asset-upstream-b"},
		},
		{
			name:    "registered asset from another channel",
			message: `{"error":{"code":"InvalidParameter","message":"The parameter content[1].image_url.url specified in the request is not valid: SID[asset-upstream-a] is invalid"}}`,
			want:    map[string]string{"asset-public-a": "asset-upstream-a"},
		},
		{
			name:    "never registered asset",
			message: `{"error":{"code":"InvalidParameter","message":"The parameter content[1].image_url.url specified in the request is not valid: SID[asset-never-existed] is invalid"}}`,
		},
		{
			name:    "source URL download failure",
			message: `{"error":{"code":"InvalidParameter","message":"The parameter content[1].image_url specified in the request is not valid: resource download failed"}}`,
		},
		{
			name:    "asset id prefix only",
			message: `{"error":{"code":"InvalidParameter","message":"The specified asset asset-upstream-a-copy is not found"}}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			taskErr := &dto.TaskError{
				Code:       "fail_to_fetch_task",
				Message:    test.message,
				StatusCode: http.StatusBadRequest,
			}
			require.Equal(t, test.want, confirmedMissingVideoAssetBindings(taskErr, bindings))
		})
	}
}

func TestConfirmedMissingVideoAssetBindingsRejectsNonUpstreamBadRequest(t *testing.T) {
	message := `{"error":{"code":"InvalidParameter","message":"The specified asset asset-upstream is not found"}}`
	tests := []struct {
		name       string
		code       string
		message    string
		statusCode int
	}{
		{name: "local validation error", code: "invalid_request", message: message, statusCode: http.StatusBadRequest},
		{name: "upstream server error", code: "fail_to_fetch_task", message: message, statusCode: http.StatusServiceUnavailable},
		{name: "unstructured response", code: "fail_to_fetch_task", message: "The specified asset asset-upstream is not found", statusCode: http.StatusBadRequest},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			taskErr := &dto.TaskError{
				Code:       test.code,
				Message:    test.message,
				StatusCode: test.statusCode,
			}
			require.Nil(t, confirmedMissingVideoAssetBindings(taskErr, map[string]string{"asset-public": "asset-upstream"}))
		})
	}
}
