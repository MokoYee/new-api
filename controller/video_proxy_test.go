package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestExtractGenericVideoURLFromTaskDataSkipsSelfProxyURL(t *testing.T) {
	task := &model.Task{
		TaskID: "task_public",
		Data: []byte(`{
			"code": "success",
			"data": {
				"result_url": "https://api.chinarouter.net/v1/videos/task_public/content",
				"data": {
					"content": {
						"video_url": "https://model.service-inference.ai/v1/video/files/mvt-test"
					}
				}
			}
		}`),
	}

	got := extractGenericVideoURLFromTaskData(task)

	require.Equal(t, "https://model.service-inference.ai/v1/video/files/mvt-test", got)
}

func TestExtractGenericVideoURLFromTaskDataReturnsEmptyForOnlySelfProxyURL(t *testing.T) {
	task := &model.Task{
		TaskID: "task_public",
		Data: []byte(`{
			"code": "success",
			"data": {
				"result_url": "https://api.chinarouter.net/v1/videos/task_public/content"
			}
		}`),
	}

	got := extractGenericVideoURLFromTaskData(task)

	require.Empty(t, got)
}

func TestExtractGenericVideoURLFromTaskDataReturnsNestedURLWhenResultURLMissing(t *testing.T) {
	task := &model.Task{
		TaskID: "task_public",
		Data: []byte(`{
			"code": "success",
			"data": {
				"data": {
					"content": {
						"video_url": "https://model.service-inference.ai/v1/video/files/mvt-test"
					}
				}
			}
		}`),
	}

	got := extractGenericVideoURLFromTaskData(task)

	require.Equal(t, "https://model.service-inference.ai/v1/video/files/mvt-test", got)
}
