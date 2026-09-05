package relay

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestTaskModel2VolcArkVideoTaskMatchesRunningContract(t *testing.T) {
	task := &model.Task{
		TaskID:    "cgt-20260730175939-nbf6p",
		Status:    model.TaskStatusInProgress,
		CreatedAt: 1785405585,
		UpdatedAt: 1785405585,
		Properties: model.Properties{
			OriginModelName: "doubao-seedance-2-0-260128",
		},
		PrivateData: model.TaskPrivateData{VolcArkContext: &model.VolcArkTaskContext{
			ServiceTier:           "default",
			ExecutionExpiresAfter: 172800,
			GenerateAudio:         true,
			OutputFormat:          "mp4",
			Resolution:            "720p",
			Ratio:                 "16:9",
			Duration:              4,
		}},
	}

	body, err := common.Marshal(TaskModel2VolcArkVideoTask(task))
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"id":"cgt-20260730175939-nbf6p",
		"model":"doubao-seedance-2-0-260128",
		"status":"running",
		"error":null,
		"created_at":1785405585,
		"updated_at":1785405585,
		"service_tier":"default",
		"execution_expires_after":172800,
		"generate_audio":true,
		"output_format":"mp4",
		"draft":false,
		"priority":0
	}`, string(body))
}

func TestTaskModel2VolcArkVideoTaskMatchesSucceededContract(t *testing.T) {
	task := &model.Task{
		TaskID:    "cgt-20260730175939-nbf6p",
		Status:    model.TaskStatusSuccess,
		CreatedAt: 1785405585,
		UpdatedAt: 1785405821,
		Properties: model.Properties{
			OriginModelName:   "doubao-seedance-2-0-260128",
			UpstreamModelName: "internal-model-must-not-leak",
		},
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "internal-task-must-not-leak",
			ResultURL:      "https://example.com/video.mp4",
			VolcArkContext: &model.VolcArkTaskContext{
				ServiceTier:           "default",
				ExecutionExpiresAfter: 172800,
				GenerateAudio:         true,
				OutputFormat:          "mp4",
				Resolution:            "720p",
				Ratio:                 "16:9",
				Duration:              4,
			},
		},
		Data: []byte(`{
			"usage":{"completion_tokens":195300,"total_tokens":195300},
			"seed":10270,
			"resolution":"720p",
			"ratio":"16:9",
			"duration":4,
			"framespersecond":24,
			"service_tier":"default",
			"execution_expires_after":172800,
			"generate_audio":true,
			"draft":false,
			"priority":0,
			"output_format":"mp4"
		}`),
	}

	body, err := common.Marshal(TaskModel2VolcArkVideoTask(task))
	require.NoError(t, err)
	var response dto.VolcArkVideoTaskResponse
	require.NoError(t, common.Unmarshal(body, &response))
	assert.Equal(t, "succeeded", response.Status)
	require.NotNil(t, response.Content)
	assert.Equal(t, "https://example.com/video.mp4", response.Content.VideoURL)
	require.NotNil(t, response.Usage)
	assert.Equal(t, 195300, response.Usage.CompletionTokens)
	assert.Equal(t, 195300, response.Usage.TotalTokens)
	require.NotNil(t, response.Seed)
	assert.Equal(t, int64(10270), *response.Seed)
	require.NotNil(t, response.Duration)
	assert.Equal(t, 4, *response.Duration)
	require.NotNil(t, response.FramesPerSecond)
	assert.Equal(t, 24, *response.FramesPerSecond)
	assert.Equal(t, "mp4", response.OutputFormat)

	fields := gjson.ParseBytes(body).Map()
	assert.Len(t, fields, 19)
	assert.Contains(t, fields, "error")
	assert.Nil(t, fields["error"].Value())
	for _, forbidden := range []string{"code", "message", "data", "task_id", "object", "progress", "metadata", "request_id"} {
		assert.NotContains(t, fields, forbidden)
	}
	assert.NotContains(t, string(body), "internal-task-must-not-leak")
	assert.NotContains(t, string(body), "internal-model-must-not-leak")
}

func TestTaskModel2VolcArkVideoTaskMatchesFailedContract(t *testing.T) {
	task := &model.Task{
		TaskID:    "cgt-20260730175939-nbf6p",
		Status:    model.TaskStatusFailure,
		CreatedAt: 1785405585,
		UpdatedAt: 1785405600,
		Properties: model.Properties{
			OriginModelName: "doubao-seedance-2-0-260128",
		},
		PrivateData: model.TaskPrivateData{VolcArkContext: &model.VolcArkTaskContext{
			ServiceTier:           "default",
			ExecutionExpiresAfter: 172800,
			GenerateAudio:         true,
			OutputFormat:          "mp4",
		}},
		FailReason: "OutputVideoSensitiveContentDetected.PolicyViolation: The output video is not allowed.",
	}

	body, err := common.Marshal(TaskModel2VolcArkVideoTask(task))
	require.NoError(t, err)
	assert.Equal(t, "failed", gjson.GetBytes(body, "status").String())
	assert.Equal(t, "OutputVideoSensitiveContentDetected.PolicyViolation", gjson.GetBytes(body, "error.code").String())
	assert.Equal(t, "The output video is not allowed.", gjson.GetBytes(body, "error.message").String())
	assert.False(t, gjson.GetBytes(body, "content").Exists())
	assert.False(t, gjson.GetBytes(body, "usage").Exists())
	assert.False(t, gjson.GetBytes(body, "resolution").Exists())
	assert.False(t, gjson.GetBytes(body, "duration").Exists())
}

func TestVolcArkVideoTaskStatusMapsQueuedAndRunningStates(t *testing.T) {
	tests := []struct {
		name   string
		status model.TaskStatus
		data   string
		want   string
	}{
		{name: "not started is accepted", status: model.TaskStatusNotStart, data: `{"status":"provider_created"}`, want: "running"},
		{name: "submitted is accepted", status: model.TaskStatusSubmitted, data: `{"status":"provider_submitted"}`, want: "running"},
		{name: "upstream queued stays publicly running", status: model.TaskStatusQueued, data: `{"status":"provider_pending"}`, want: "running"},
		{name: "running", status: model.TaskStatusInProgress, data: `{"status":"provider_processing"}`, want: "running"},
		{name: "cancelled", status: model.TaskStatusFailure, data: `{"data":{"task":{"status":"cancelled"}}}`, want: "cancelled"},
		{name: "american spelling normalized", status: model.TaskStatusFailure, data: `{"status":"canceled"}`, want: "cancelled"},
		{name: "succeeded", status: model.TaskStatusSuccess, data: `{"status":"provider_completed"}`, want: "succeeded"},
		{name: "failed", status: model.TaskStatusFailure, data: `{"status":"provider_rejected"}`, want: "failed"},
		{name: "expired", status: model.TaskStatusFailure, data: `{"response":{"data":{"status":"expired"}}}`, want: "expired"},
		{name: "unknown internal status", status: model.TaskStatusUnknown, data: `{"status":"provider_waiting"}`, want: "running"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			task := &model.Task{Status: tt.status, Data: []byte(tt.data)}
			assert.Equal(t, tt.want, VolcArkVideoTaskStatus(task))
		})
	}
}

func TestVolcArkNonFailureTerminalStatusesReturnNullError(t *testing.T) {
	for _, status := range []string{"cancelled", "expired"} {
		t.Run(status, func(t *testing.T) {
			task := &model.Task{
				TaskID:    "cgt-" + status,
				Status:    model.TaskStatusFailure,
				CreatedAt: 1785405585,
				UpdatedAt: 1785405600,
				Data:      []byte(`{"status":"` + status + `"}`),
			}
			body, err := common.Marshal(TaskModel2VolcArkVideoTask(task))
			require.NoError(t, err)
			assert.Equal(t, status, gjson.GetBytes(body, "status").String())
			assert.Contains(t, string(body), `"error":null`)
		})
	}
}

func TestTaskModel2VolcArkVideoTaskIncludesOfficialOptionalFields(t *testing.T) {
	task := &model.Task{
		TaskID:    "cgt-optional-fields",
		Status:    model.TaskStatusSuccess,
		CreatedAt: 1785405585,
		UpdatedAt: 1785405821,
		Properties: model.Properties{
			OriginModelName: "doubao-seedance-2-0-260128",
		},
		PrivateData: model.TaskPrivateData{
			ResultURL: "https://example.com/video.mp4",
			VolcArkContext: &model.VolcArkTaskContext{
				Frames:           121,
				SafetyIdentifier: "user-ark-1",
				DraftTaskID:      "cgt-draft-1",
			},
		},
		Data: []byte(`{
			"content":{"last_frame_url":"https://example.com/last-frame.png"},
			"usage":{"completion_tokens":195300,"total_tokens":195300,"tool_usage":{"web_search":2}},
			"tools":[{"type":"web_search"}]
		}`),
	}

	body, err := common.Marshal(TaskModel2VolcArkVideoTask(task))
	require.NoError(t, err)
	assert.Equal(t, "https://example.com/last-frame.png", gjson.GetBytes(body, "content.last_frame_url").String())
	assert.False(t, gjson.GetBytes(body, "last_frame_url").Exists())
	assert.Equal(t, int64(121), gjson.GetBytes(body, "frames").Int())
	assert.False(t, gjson.GetBytes(body, "duration").Exists())
	assert.Equal(t, "web_search", gjson.GetBytes(body, "tools.0.type").String())
	assert.Equal(t, int64(2), gjson.GetBytes(body, "usage.tool_usage.web_search").Int())
	assert.Equal(t, "user-ark-1", gjson.GetBytes(body, "safety_identifier").String())
	assert.Equal(t, "cgt-draft-1", gjson.GetBytes(body, "draft_task_id").String())
}

func TestBuildVolcArkTaskCallbackPayloadUsesPlatformTaskIDAndUpstreamModel(t *testing.T) {
	task := &model.Task{
		TaskID: "cgt-platform-task",
		Status: model.TaskStatusSuccess,
		Properties: model.Properties{
			OriginModelName:   "customer-seedance-model",
			UpstreamModelName: "doubao-seedance-2-0-260128",
		},
		PrivateData: model.TaskPrivateData{ResultURL: "https://example.com/video.mp4"},
	}

	status, body, err := BuildVolcArkTaskCallbackPayload(task)
	require.NoError(t, err)
	assert.Equal(t, "succeeded", status)
	assert.Equal(t, task.TaskID, gjson.GetBytes(body, "id").String())
	assert.Equal(t, task.Properties.UpstreamModelName, gjson.GetBytes(body, "model").String())
}
