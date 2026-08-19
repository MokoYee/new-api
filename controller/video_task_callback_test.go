package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVideoTaskCallbackLogsSearchableTaskIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/ark/api/v3/contents/generations/tasks/callback", strings.NewReader(`{
		"id":"cgt-callback-test",
		"status":"succeeded",
		"content":{"video_url":"https://example.com/result.mp4"},
		"future_field":"preserved-by-provider"
	}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("X-Request-Id", "upstream-callback-request")

	var logOutput bytes.Buffer
	common.LogWriterMu.Lock()
	originalWriter := gin.DefaultWriter
	gin.DefaultWriter = &logOutput
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter = originalWriter
		common.LogWriterMu.Unlock()
	})

	VideoTaskCallback(c)
	c.Writer.WriteHeaderNow()

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Empty(t, recorder.Body.String())
	logLine := logOutput.String()
	assert.Contains(t, logLine, "video_task_callback_received")
	assert.Contains(t, logLine, `task_id="cgt-callback-test"`)
	assert.Contains(t, logLine, `status="succeeded"`)
	assert.Contains(t, logLine, `upstream_request_id="upstream-callback-request"`)
}

func TestVideoTaskCallbackRejectsPayloadWithoutTaskIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/ark/api/v3/contents/generations/tasks/callback", strings.NewReader(`{"status":"running"}`))

	var logOutput bytes.Buffer
	common.LogWriterMu.Lock()
	originalWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logOutput
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = originalWriter
		common.LogWriterMu.Unlock()
	})

	VideoTaskCallback(c)
	c.Writer.WriteHeaderNow()

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Contains(t, logOutput.String(), "video_task_callback_rejected")
}
