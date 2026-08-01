package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestBuildVolcArkTaskContextKeepsOnlyQueryFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/ark/api/v3/contents/generations/tasks", strings.NewReader(`{
		"model":"doubao-seedance-2-0-260128",
		"content":[
			{"type":"text","text":"private prompt"},
			{"type":"draft_task","draft_task":{"id":"cgt-draft-1"}}
		],
		"generate_audio":true,
		"resolution":"720p",
		"ratio":"16:9",
		"frames":121,
		"safety_identifier":"user-ark-1",
		"watermark":false
	}`))
	c.Request.Header.Set("Content-Type", "application/json")

	context := buildVolcArkTaskContext(c)
	require.NotNil(t, context)
	assert.Equal(t, "default", context.ServiceTier)
	assert.Equal(t, 172800, context.ExecutionExpiresAfter)
	assert.True(t, context.GenerateAudio)
	assert.Equal(t, "720p", context.Resolution)
	assert.Equal(t, "16:9", context.Ratio)
	assert.Equal(t, 121, context.Frames)
	assert.Equal(t, "user-ark-1", context.SafetyIdentifier)
	assert.Equal(t, "cgt-draft-1", context.DraftTaskID)
	serialized, err := common.Marshal(context)
	require.NoError(t, err)
	assert.NotContains(t, string(serialized), "private prompt")
}

func TestBuildVolcArkTaskContextUsesOfficialDefaults(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/ark/api/v3/contents/generations/tasks", strings.NewReader(`{
		"model":"doubao-seedance-2-0-260128",
		"content":[{"type":"text","text":"prompt"}]
	}`))
	c.Request.Header.Set("Content-Type", "application/json")

	context := buildVolcArkTaskContext(c)
	require.NotNil(t, context)
	assert.Equal(t, "default", context.ServiceTier)
	assert.Equal(t, 172800, context.ExecutionExpiresAfter)
	assert.True(t, context.GenerateAudio)
	assert.False(t, context.Draft)
	assert.Zero(t, context.Priority)
	assert.Equal(t, "mp4", context.OutputFormat)
}

func TestRespondTaskErrorUsesStrictVolcArkEnvelope(t *testing.T) {
	tests := []struct {
		name       string
		taskError  *dto.TaskError
		wantStatus int
		wantJSON   string
	}{
		{
			name: "upstream error fields without private provider type",
			taskError: &dto.TaskError{
				Code:       "fail_to_fetch_task",
				Message:    `{"error":{"code":"InputImageSensitiveContentDetected.PrivacyInformation","message":"The input image may contain real person.","param":"content[1]","type":"video_material_proxy_error"}}`,
				StatusCode: http.StatusBadRequest,
			},
			wantStatus: http.StatusBadRequest,
			wantJSON:   `{"error":{"code":"InputImageSensitiveContentDetected.PrivacyInformation","message":"The input image may contain real person.","param":"content[1]","type":"BadRequest"}}`,
		},
		{
			name: "local validation error",
			taskError: &dto.TaskError{
				Code:       "invalid_duration",
				Message:    "duration must be between 4 and 15",
				StatusCode: http.StatusBadRequest,
				LocalError: true,
			},
			wantStatus: http.StatusBadRequest,
			wantJSON:   `{"error":{"code":"InvalidParameter","message":"duration must be between 4 and 15","type":"BadRequest"}}`,
		},
		{
			name: "platform internal error",
			taskError: &dto.TaskError{
				Code:       "task_persist_failed",
				Message:    "database connection details",
				StatusCode: http.StatusInternalServerError,
				LocalError: true,
			},
			wantStatus: http.StatusInternalServerError,
			wantJSON:   `{"error":{"code":"InternalServiceError","message":"The service encountered an internal error.","type":"InternalServerError"}}`,
		},
		{
			name: "official capacity error",
			taskError: &dto.TaskError{
				Code:       "get_channel_failed",
				Message:    "分组 vip 下没有可用渠道",
				StatusCode: http.StatusTooManyRequests,
				LocalError: true,
			},
			wantStatus: http.StatusTooManyRequests,
			wantJSON:   `{"error":{"code":"ServerOverloaded","message":"No upstream capacity is currently available for this group. Please try again later.","type":"TooManyRequests"}}`,
		},
		{
			name: "unstructured upstream error uses official fallback code",
			taskError: &dto.TaskError{
				Code:       "fail_to_fetch_task",
				Message:    "upstream gateway unavailable",
				StatusCode: http.StatusBadGateway,
			},
			wantStatus: http.StatusBadGateway,
			wantJSON:   `{"error":{"code":"InternalServiceError","message":"upstream gateway unavailable","type":"InternalServerError"}}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/ark/api/v3/contents/generations/tasks", nil)
			c.Set(common.RequestIdKey, "must-not-appear-in-body")

			respondTaskError(c, tt.taskError)

			assert.Equal(t, tt.wantStatus, recorder.Code)
			assert.JSONEq(t, tt.wantJSON, recorder.Body.String())
			assert.Len(t, gjson.Parse(recorder.Body.String()).Map(), 1)
			assert.NotContains(t, recorder.Body.String(), "request_id")
			assert.NotContains(t, recorder.Body.String(), "data")
		})
	}
}
