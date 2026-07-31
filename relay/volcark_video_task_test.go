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
		"created_at":1785405585,
		"updated_at":1785405585,
		"service_tier":"default",
		"execution_expires_after":172800,
		"generate_audio":true,
		"draft":false,
		"priority":0,
		"output_format":"mp4"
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

	fields := gjson.ParseBytes(body).Map()
	assert.Len(t, fields, 18)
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
