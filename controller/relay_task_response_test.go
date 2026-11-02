package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOfficialVideoTaskSubmitPreservesLegacyResponseContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", nil)

	suppressTaskProviderResponse(c, func() {
		c.Header("Content-Disposition", `attachment; filename="upstream.json"`)
		c.Header("Content-Length", "999")
		c.Header("X-Upstream-Task", "upstream-task-id")
		providerResponse := dto.NewOpenAIVideo()
		providerResponse.ID = "upstream-id"
		providerResponse.TaskID = "upstream-task-id"
		providerResponse.Progress = 10
		c.JSON(http.StatusCreated, providerResponse)
	})

	response := officialVideoTaskCreatedResponse(&model.Task{
		TaskID:     "task_public_id",
		SubmitTime: 1779381684,
		Properties: model.Properties{OriginModelName: "dreamina-seedance-2-0"},
	})
	c.JSON(http.StatusOK, response)

	var decoded dto.OpenAIVideo
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &decoded))
	assert.Equal(t, response.ID, decoded.ID)
	assert.Equal(t, response.ID, decoded.TaskID)
	assert.Equal(t, "dreamina-seedance-2-0", decoded.Model)
	assert.Equal(t, dto.VideoStatusInProgress, decoded.Status)
	assert.Equal(t, int64(1779381684), decoded.CreatedAt)
	assert.Contains(t, gjson.ParseBytes(recorder.Body.Bytes()).Map(), "task_id")
	assert.NotContains(t, recorder.Body.String(), "upstream-id")
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Empty(t, recorder.Header().Get("Content-Disposition"))
	assert.Empty(t, recorder.Header().Get("Content-Length"))
	assert.Empty(t, recorder.Header().Get("X-Upstream-Task"))
}

func TestRespondTaskErrorNormalizesProviderErrors(t *testing.T) {
	tests := []struct {
		name          string
		method        string
		path          string
		code          string
		message       string
		data          any
		localError    bool
		statusCode    int
		wantCode      string
		wantMessage   string
		wantDataField string
		wantDataValue string
		wantLog       bool
	}{
		{
			name:        "unified Turbo nested 400 error",
			method:      http.MethodPost,
			path:        "/api/v3/contents/generations/tasks",
			code:        "fail_to_fetch_task",
			message:     `{"error":{"code":"***.PrivacyInformation","message":"The request failed because the input image may contain real person"}}`,
			statusCode:  http.StatusBadRequest,
			wantCode:    "***.PrivacyInformation",
			wantMessage: "The request failed because the input image may contain real person",
			wantLog:     false,
		},
		{
			name:          "unified VVDance top-level 503 error",
			method:        http.MethodPost,
			path:          "/api/v3/contents/generations/tasks",
			code:          "fail_to_fetch_task",
			message:       `{"code":"CONTENT_POLICY","message":"audio contains sensitive information","data":{"stage":"audio"}}`,
			statusCode:    http.StatusServiceUnavailable,
			wantCode:      "CONTENT_POLICY",
			wantMessage:   "audio contains sensitive information",
			wantDataField: "data.stage",
			wantDataValue: "audio",
			wantLog:       false,
		},
		{
			name:        "unified query nested 502 error",
			method:      http.MethodGet,
			path:        "/api/v3/contents/generations/tasks/task-public",
			code:        "fail_to_fetch_task",
			message:     `{"error":{"code":"UPSTREAM_TIMEOUT","message":"task query timed out"}}`,
			statusCode:  http.StatusBadGateway,
			wantCode:    "UPSTREAM_TIMEOUT",
			wantMessage: "task query timed out",
			wantLog:     true,
		},
		{
			name:        "legacy Turbo nested 400 error",
			method:      http.MethodPost,
			path:        "/v1/video/generations",
			code:        "fail_to_fetch_task",
			message:     `{"error":{"code":"InvalidParameter","message":"asset asset-client-visible is not found"}}`,
			statusCode:  http.StatusBadRequest,
			wantCode:    "InvalidParameter",
			wantMessage: "asset asset-client-visible is not found",
			wantLog:     true,
		},
		{
			name:        "provider plain-text 502 error",
			method:      http.MethodPost,
			path:        "/api/v3/contents/generations/tasks",
			code:        "fail_to_fetch_task",
			message:     "upstream gateway timeout",
			data:        map[string]any{"upstream_task_id": "internal-task-id"},
			statusCode:  http.StatusBadGateway,
			wantCode:    "fail_to_fetch_task",
			wantMessage: "upstream gateway timeout",
			wantLog:     false,
		},
		{
			name:          "official local validation error",
			method:        http.MethodPost,
			path:          "/api/v3/contents/generations/tasks",
			code:          "invalid_duration",
			message:       "duration must be between 4 and 15",
			data:          map[string]any{"field": "duration"},
			localError:    true,
			statusCode:    http.StatusBadRequest,
			wantCode:      "invalid_duration",
			wantMessage:   "duration must be between 4 and 15",
			wantDataField: "data.field",
			wantDataValue: "duration",
		},
		{
			name:        "official local internal error",
			method:      http.MethodPost,
			path:        "/api/v3/contents/generations/tasks",
			code:        "task_persist_failed",
			message:     "database connection failed",
			localError:  true,
			statusCode:  http.StatusInternalServerError,
			wantCode:    "video_task_submit_failed",
			wantMessage: "The video task could not be submitted. Please try again later.",
			wantLog:     true,
		},
		{
			name:        "official unmarked platform internal error",
			method:      http.MethodPost,
			path:        "/api/v3/contents/generations/tasks",
			code:        "gen_relay_info_failed",
			message:     "database connection failed with internal details",
			statusCode:  http.StatusInternalServerError,
			wantCode:    "video_task_submit_failed",
			wantMessage: "The video task could not be submitted. Please try again later.",
			wantLog:     true,
		},
		{
			name:        "official local query internal error",
			method:      http.MethodGet,
			path:        "/api/v3/contents/generations/tasks/task-public",
			code:        "get_task_failed",
			message:     "database connection failed",
			localError:  true,
			statusCode:  http.StatusInternalServerError,
			wantCode:    "video_task_query_failed",
			wantMessage: "The video task could not be queried. Please try again later.",
			wantLog:     true,
		},
		{
			name:        "official upstream capacity exhausted",
			method:      http.MethodPost,
			path:        "/api/v3/contents/generations/tasks",
			code:        "get_channel_failed",
			message:     "no available channel",
			localError:  true,
			statusCode:  http.StatusTooManyRequests,
			wantCode:    "get_channel_failed",
			wantMessage: "No upstream capacity is currently available for this group. Please try again later.",
		},
		{
			name:        "asset preparation timeout keeps its retry reason",
			method:      http.MethodPost,
			path:        "/api/v3/contents/generations/tasks",
			code:        "asset_repair_in_progress",
			message:     "The asset is being restored. Please retry the video task later.",
			localError:  true,
			statusCode:  http.StatusTooManyRequests,
			wantCode:    "asset_repair_in_progress",
			wantMessage: "The asset is being restored. Please retry the video task later.",
		},
		{
			name:        "official public asset verification keeps waiting reason",
			method:      http.MethodPost,
			path:        "/api/v3/contents/generations/tasks",
			code:        "public_asset_verification_in_progress",
			message:     "The official public asset is being verified. Please retry shortly.",
			localError:  true,
			statusCode:  http.StatusTooManyRequests,
			wantCode:    "public_asset_verification_in_progress",
			wantMessage: "The official public asset is being verified. Please retry shortly.",
		},
		{
			name:        "legacy task capacity message remains unchanged",
			method:      http.MethodPost,
			path:        "/v1/video/generations",
			code:        "get_channel_failed",
			message:     "legacy capacity message",
			localError:  true,
			statusCode:  http.StatusTooManyRequests,
			wantCode:    "get_channel_failed",
			wantMessage: "legacy capacity message",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			var logBuffer bytes.Buffer
			common.LogWriterMu.Lock()
			originalWriter := gin.DefaultWriter
			originalErrorWriter := gin.DefaultErrorWriter
			gin.DefaultWriter = &logBuffer
			gin.DefaultErrorWriter = &logBuffer
			common.LogWriterMu.Unlock()
			t.Cleanup(func() {
				common.LogWriterMu.Lock()
				gin.DefaultWriter = originalWriter
				gin.DefaultErrorWriter = originalErrorWriter
				common.LogWriterMu.Unlock()
			})

			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(tt.method, tt.path, nil)
			c.Set(common.RequestIdKey, "req-video-task-error")
			c.Set("id", 101)
			c.Set("token_id", 1001)
			c.Set("channel_id", 90)
			c.Set("channel_name", "video-upstream")

			respondTaskError(c, &taskdto.TaskError{
				Code:       tt.code,
				Message:    tt.message,
				Data:       tt.data,
				StatusCode: tt.statusCode,
				LocalError: tt.localError,
			})

			assert.Equal(t, tt.statusCode, recorder.Code)
			if tt.code == "asset_repair_in_progress" || tt.code == "public_asset_verification_in_progress" {
				assert.Equal(t, "3", recorder.Header().Get("Retry-After"))
			}
			assert.Equal(t, tt.wantCode, gjson.GetBytes(recorder.Body.Bytes(), "code").String())
			assert.Equal(t, tt.wantMessage, gjson.GetBytes(recorder.Body.Bytes(), "message").String())
			assert.Equal(t, "req-video-task-error", gjson.GetBytes(recorder.Body.Bytes(), "request_id").String())
			if tt.wantDataField != "" {
				assert.Equal(t, tt.wantDataValue, gjson.GetBytes(recorder.Body.Bytes(), tt.wantDataField).String())
			} else {
				assert.Equal(t, "null", gjson.GetBytes(recorder.Body.Bytes(), "data").Raw)
			}
			assert.NotContains(t, recorder.Body.String(), "internal-task-id")
			assert.NotContains(t, recorder.Body.String(), "upstream_response")
			if tt.wantLog {
				assert.Contains(t, logBuffer.String(), `| req-video-task-error | video_task_error`)
				assert.Contains(t, logBuffer.String(), `status_code=`)
				assert.Contains(t, logBuffer.String(), `internal_code="`+tt.code+`"`)
				assert.Contains(t, logBuffer.String(), `channel_id=90`)
				assert.Contains(t, logBuffer.String(), `reason=`+tt.message)
			} else {
				assert.NotContains(t, logBuffer.String(), "video_task_error")
			}
		})
	}
}
