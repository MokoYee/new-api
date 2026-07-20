package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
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
	assert.Equal(t, dto.VideoStatusQueued, decoded.Status)
	assert.Equal(t, int64(1779381684), decoded.CreatedAt)
	assert.Contains(t, gjson.ParseBytes(recorder.Body.Bytes()).Map(), "task_id")
	assert.NotContains(t, recorder.Body.String(), "upstream-id")
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Empty(t, recorder.Header().Get("Content-Disposition"))
	assert.Empty(t, recorder.Header().Get("Content-Length"))
	assert.Empty(t, recorder.Header().Get("X-Upstream-Task"))
}

func TestRespondTaskErrorSanitizesOnlyOfficialProviderErrors(t *testing.T) {
	tests := []struct {
		name        string
		method      string
		path        string
		localError  bool
		wantCode    string
		wantMessage string
		wantData    bool
		wantSecret  bool
		statusCode  int
	}{
		{
			name:        "official provider error",
			method:      http.MethodPost,
			path:        "/api/v3/contents/generations/tasks",
			wantCode:    "video_task_submit_failed",
			wantMessage: "视频任务提交失败，请稍后重试。",
		},
		{
			name:        "official query provider error",
			method:      http.MethodGet,
			path:        "/api/v3/contents/generations/tasks/task-public",
			wantCode:    "video_task_query_failed",
			wantMessage: "视频任务查询失败，请稍后重试。",
		},
		{
			name:        "legacy provider error",
			method:      http.MethodPost,
			path:        "/v1/video/generations",
			wantCode:    "provider_error",
			wantMessage: "asset asset-upstream-secret failed at https://provider.example.com",
			wantData:    true,
			wantSecret:  true,
		},
		{
			name:        "official local validation error",
			method:      http.MethodPost,
			path:        "/api/v3/contents/generations/tasks",
			localError:  true,
			wantCode:    "invalid_duration",
			wantMessage: "duration must be between 4 and 15",
			wantData:    true,
			statusCode:  http.StatusBadRequest,
		},
		{
			name:        "official local internal error",
			method:      http.MethodPost,
			path:        "/api/v3/contents/generations/tasks",
			localError:  true,
			wantCode:    "video_task_submit_failed",
			wantMessage: "视频任务提交失败，请稍后重试。",
			statusCode:  http.StatusInternalServerError,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(tt.method, tt.path, nil)

			code := "provider_error"
			message := "asset asset-upstream-secret failed at https://provider.example.com"
			if tt.localError {
				code = "invalid_duration"
				message = "duration must be between 4 and 15"
			}
			data := map[string]any{"upstream_task_id": "upstream-task-secret"}
			if tt.localError {
				data = map[string]any{"field": "duration"}
			}
			statusCode := tt.statusCode
			if statusCode == 0 {
				statusCode = http.StatusBadGateway
			}
			respondTaskError(c, &dto.TaskError{
				Code:       code,
				Message:    message,
				Data:       data,
				StatusCode: statusCode,
				LocalError: tt.localError,
			})

			assert.Equal(t, statusCode, recorder.Code)
			assert.Equal(t, tt.wantCode, gjson.GetBytes(recorder.Body.Bytes(), "code").String())
			assert.Equal(t, tt.wantMessage, gjson.GetBytes(recorder.Body.Bytes(), "message").String())
			assert.Equal(t, tt.wantData, gjson.GetBytes(recorder.Body.Bytes(), "data").IsObject())
			assert.Equal(t, tt.wantSecret, strings.Contains(recorder.Body.String(), "asset-upstream-secret"))
			if !tt.wantSecret {
				assert.NotContains(t, recorder.Body.String(), "upstream-task-secret")
				assert.NotContains(t, recorder.Body.String(), "provider.example.com")
			}
		})
	}
}
