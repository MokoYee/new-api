package middleware

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVideoProxyLogRecordsGetURIAndResponseWithoutRequestBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logBuffer := captureVideoProxyLogs(t)

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(common.RequestIdKey, "req-video-get")
		c.Next()
	})
	router.Use(VideoProxyLog("task"))
	router.GET("/api/v3/contents/generations/tasks/:task_id", func(c *gin.Context) {
		c.Set("id", 101)
		c.Set("token_id", 1001)
		c.Set("channel_id", 90)
		c.Set("channel_name", "turbo")
		c.JSON(http.StatusOK, gin.H{"id": c.Param("task_id"), "status": "running"})
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v3/contents/generations/tasks/task-public-1?verbose=true", nil)
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code)
	logOutput := logBuffer.String()
	contextLine := videoProxyLogLine(t, logOutput, "video_proxy_context")
	requestLine := videoProxyLogLine(t, logOutput, "video_proxy_request")
	responseLine := videoProxyLogLine(t, logOutput, "video_proxy_response")
	assert.Contains(t, contextLine, `request_id="req-video-get"`)
	assert.Contains(t, contextLine, `mode="task"`)
	assert.Contains(t, contextLine, `method="GET"`)
	assert.Contains(t, contextLine, `path="/api/v3/contents/generations/tasks/:task_id"`)
	assert.Contains(t, contextLine, `uri="/api/v3/contents/generations/tasks/task-public-1?verbose=true"`)
	assert.Contains(t, requestLine, "body=<empty>")
	assert.Contains(t, responseLine, "status_code=200")
	assert.Contains(t, responseLine, `body={"id":"task-public-1","status":"running"}`)
	assertVideoProxyLogOrder(t, logOutput)
}

func TestVideoProxyLogPreservesAndRecordsJSONRequestBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logBuffer := captureVideoProxyLogs(t)

	var handlerBody string
	router := gin.New()
	router.Use(VideoProxyLog("task"))
	router.POST("/api/v3/contents/generations/tasks", func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		handlerBody = string(body)
		c.JSON(http.StatusCreated, gin.H{"id": "task-public-2"})
	})

	requestBody := `{"model":"seedance-video","prompt":"customer prompt"}`
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(requestBody))
	request.Header.Set("Content-Type", "application/json; charset=utf-8")
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusCreated, recorder.Code)
	assert.JSONEq(t, requestBody, handlerBody)
	logOutput := logBuffer.String()
	requestLine := videoProxyLogLine(t, logOutput, "video_proxy_request")
	responseLine := videoProxyLogLine(t, logOutput, "video_proxy_response")
	assert.Contains(t, requestLine, "body="+requestBody)
	assert.Contains(t, responseLine, `body={"id":"task-public-2"}`)
	assert.NotContains(t, requestLine, `\"model\"`)
	assert.NotContains(t, responseLine, `\"id\"`)
	assertVideoProxyLogOrder(t, logOutput)
}

func captureVideoProxyLogs(t *testing.T) *bytes.Buffer {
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

func videoProxyLogLine(t *testing.T, output, event string) string {
	t.Helper()
	marker := event + " "
	markerIndex := strings.Index(output, marker)
	require.NotEqual(t, -1, markerIndex)
	line := output[markerIndex:]
	if end := strings.IndexByte(line, '\n'); end >= 0 {
		line = line[:end]
	}
	return line
}

func assertVideoProxyLogOrder(t *testing.T, output string) {
	t.Helper()
	contextIndex := strings.Index(output, "video_proxy_context ")
	requestIndex := strings.Index(output, "video_proxy_request ")
	responseIndex := strings.Index(output, "video_proxy_response ")
	require.GreaterOrEqual(t, contextIndex, 0)
	require.Greater(t, requestIndex, contextIndex)
	require.Greater(t, responseIndex, requestIndex)
	assert.Equal(t, 1, strings.Count(output, "video_proxy_context "))
	assert.Equal(t, 1, strings.Count(output, "video_proxy_request "))
	assert.Equal(t, 1, strings.Count(output, "video_proxy_response "))
}
