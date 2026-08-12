package turbovideo

import (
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
	body := `{"model":"dreamina-seedance-2-5","content":[{"type":"text","text":"cat running"}],"omni_reference_task_type":"reference"}`
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	info := &relaycommon.RelayInfo{}
	taskErr := (&TaskAdaptor{}).ValidateRequestAndSetAction(c, info)
	require.Nil(t, taskErr)
	require.Equal(t, constant.TaskActionGenerate, info.Action)

	req, err := relaycommon.GetTaskRequest(c)
	require.NoError(t, err)
	require.Empty(t, req.Prompt)
	require.Equal(t, "dreamina-seedance-2-5", req.Model)

	requestBody, err := (&TaskAdaptor{}).BuildRequestBody(c, &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{},
	})
	require.NoError(t, err)
	data, err := io.ReadAll(requestBody)
	require.NoError(t, err)
	require.JSONEq(t, body, string(data))
}

func TestValidateRequestRejectsInvalidOmniReferenceTaskType(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(
		`{"model":"dreamina-seedance-2-5","content":[{"type":"text"}],"omni_reference_task_type":"editing"}`,
	))
	c.Request.Header.Set("Content-Type", "application/json")

	taskErr := (&TaskAdaptor{}).ValidateRequestAndSetAction(c, &relaycommon.RelayInfo{})
	require.NotNil(t, taskErr)
	require.Equal(t, "invalid_omni_reference_task_type", taskErr.Code)
	require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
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
