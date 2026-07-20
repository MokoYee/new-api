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
	"github.com/tidwall/gjson"
)

func TestVideoProxyLogRecordsGetURIAndResponseWithoutRequestBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logBuffer := captureVideoProxyLogs(t)

	router := gin.New()
	router.Use(VideoProxyLog("task"))
	router.GET("/api/v3/contents/generations/tasks/:task_id", func(c *gin.Context) {
		c.Set(common.RequestIdKey, "req-video-get")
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
	entry := lastVideoProxyLogEntry(t, logBuffer.String())
	assert.Equal(t, "task", gjson.Get(entry, "mode").String())
	assert.Equal(t, http.MethodGet, gjson.Get(entry, "method").String())
	assert.Equal(t, "/api/v3/contents/generations/tasks/:task_id", gjson.Get(entry, "path").String())
	assert.Equal(t, "/api/v3/contents/generations/tasks/task-public-1?verbose=true", gjson.Get(entry, "uri").String())
	assert.False(t, gjson.Get(entry, "request_body").Exists())
	assert.JSONEq(t, `{"id":"task-public-1","status":"running"}`, gjson.Get(entry, "response_body").String())
	assert.Equal(t, int64(http.StatusOK), gjson.Get(entry, "status_code").Int())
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
	entry := lastVideoProxyLogEntry(t, logBuffer.String())
	assert.JSONEq(t, requestBody, gjson.Get(entry, "request_body").String())
	assert.JSONEq(t, `{"id":"task-public-2"}`, gjson.Get(entry, "response_body").String())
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

func lastVideoProxyLogEntry(t *testing.T, output string) string {
	t.Helper()
	const marker = "video_proxy "
	markerIndex := strings.LastIndex(output, marker)
	require.NotEqual(t, -1, markerIndex)
	return output[markerIndex+len(marker):]
}
