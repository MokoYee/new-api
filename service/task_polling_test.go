package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type taskPollingFetchAdaptor struct {
	mu           sync.Mutex
	taskIDs      []string
	responseBody []byte
	fetchErr     error
	fetched      chan string
	blockTaskID  string
	blockStarted chan struct{}
	releaseBlock chan struct{}
	blockOnce    sync.Once
}

type taskAwarePollingFetchAdaptor struct {
	taskPollingFetchAdaptor
	parsedTask *model.Task
}

func (a *taskAwarePollingFetchAdaptor) ParseTaskResultForTask(_ []byte, task *model.Task) (*relaycommon.TaskInfo, error) {
	a.parsedTask = task
	return &relaycommon.TaskInfo{Status: model.TaskStatusInProgress}, nil
}

type sunoFailurePollingAdaptor struct {
	failReason string
}

func (a *sunoFailurePollingAdaptor) Init(_ *relaycommon.RelayInfo) {}

func (a *sunoFailurePollingAdaptor) FetchTask(_ string, _ string, body map[string]any, _ string) (*http.Response, error) {
	taskIDs, _ := body["ids"].([]string)
	items := make([]taskdto.SunoDataResponse, 0, len(taskIDs))
	for _, taskID := range taskIDs {
		items = append(items, taskdto.SunoDataResponse{
			TaskID:     taskID,
			Status:     string(model.TaskStatusFailure),
			FailReason: a.failReason,
			FinishTime: time.Now().Unix(),
		})
	}

	responseBody, err := common.Marshal(taskdto.TaskResponse[[]taskdto.SunoDataResponse]{
		Code: taskdto.TaskSuccessCode,
		Data: items,
	})
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(responseBody)),
	}, nil
}

func (a *sunoFailurePollingAdaptor) ParseTaskResult([]byte) (*relaycommon.TaskInfo, error) {
	return nil, nil
}

func (a *sunoFailurePollingAdaptor) AdjustBillingOnComplete(_ *model.Task, _ *relaycommon.TaskInfo) int {
	return 0
}

func (a *taskPollingFetchAdaptor) Init(_ *relaycommon.RelayInfo) {}

func (a *taskPollingFetchAdaptor) FetchTask(_ string, _ string, body map[string]any, _ string) (*http.Response, error) {
	taskID, _ := body["task_id"].(string)
	if taskID == a.blockTaskID && a.releaseBlock != nil {
		a.blockOnce.Do(func() {
			if a.blockStarted != nil {
				close(a.blockStarted)
			}
		})
		<-a.releaseBlock
	}

	a.mu.Lock()
	a.taskIDs = append(a.taskIDs, taskID)
	a.mu.Unlock()
	if a.fetched != nil {
		select {
		case a.fetched <- taskID:
		default:
		}
	}
	if a.fetchErr != nil {
		return nil, a.fetchErr
	}

	responseBody := a.responseBody
	if len(responseBody) == 0 {
		response := taskdto.TaskResponse[model.Task]{
			Code: taskdto.TaskSuccessCode,
			Data: model.Task{
				TaskID:   taskID,
				Status:   model.TaskStatusInProgress,
				Progress: "30%",
			},
		}
		var err error
		responseBody, err = common.Marshal(response)
		if err != nil {
			return nil, err
		}
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(responseBody)),
		Request:    httptest.NewRequest(http.MethodGet, "https://polling.invalid/tasks/"+taskID, nil),
	}, nil
}

func (a *taskPollingFetchAdaptor) ParseTaskResult([]byte) (*relaycommon.TaskInfo, error) {
	return &relaycommon.TaskInfo{Status: model.TaskStatusInProgress}, nil
}

func (a *taskPollingFetchAdaptor) AdjustBillingOnComplete(_ *model.Task, _ *relaycommon.TaskInfo) int {
	return 0
}

func (a *taskPollingFetchAdaptor) fetchCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.taskIDs)
}

func (a *taskPollingFetchAdaptor) fetchedTaskIDs() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.taskIDs...)
}

func seedTaskPollingChannel(t *testing.T, id int, disableSleep bool) {
	t.Helper()
	ch := &model.Channel{
		Id:     id,
		Type:   constant.ChannelTypeKling,
		Name:   "polling_channel",
		Key:    "sk-test",
		Status: common.ChannelStatusEnabled,
	}
	if disableSleep {
		ch.SetOtherSettings(dto.ChannelOtherSettings{DisableTaskPollingSleep: true})
	}
	require.NoError(t, model.DB.Create(ch).Error)
}

func seedPollingTask(t *testing.T, channelID int, publicID string, upstreamID string) *model.Task {
	t.Helper()
	requestID := "req_" + publicID
	task := &model.Task{
		TaskID:    publicID,
		RequestId: requestID,
		Platform:  constant.TaskPlatform("kling"),
		UserId:    1,
		ChannelId: channelID,
		Action:    constant.TaskActionGenerate,
		Status:    model.TaskStatusInProgress,
		Progress:  "30%",
		CreatedAt: time.Now().Unix(),
		UpdatedAt: time.Now().Unix(),
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: upstreamID,
			RequestId:      requestID,
		},
	}
	require.NoError(t, model.DB.Create(task).Error)
	return task
}

func TestUpdateVideoTasksPollsSameChannelConcurrently(t *testing.T) {
	truncate(t)

	const channelID = 101
	seedTaskPollingChannel(t, channelID, false)
	first := seedPollingTask(t, channelID, "task_public_1", "upstream_1")
	second := seedPollingTask(t, channelID, "task_public_2", "upstream_2")

	adaptor := &taskPollingFetchAdaptor{}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	err := UpdateVideoTasks(ctx, constant.TaskPlatform("kling"), map[int][]string{
		channelID: {
			first.GetUpstreamTaskID(),
			second.GetUpstreamTaskID(),
		},
	}, map[string]*model.Task{
		first.GetUpstreamTaskID():  first,
		second.GetUpstreamTaskID(): second,
	})

	require.NoError(t, err)
	assert.Equal(t, 2, adaptor.fetchCount())
}

func TestUpdateVideoTasksDoesNotDependOnChannelPollingSleepSetting(t *testing.T) {
	truncate(t)

	const channelID = 102
	seedTaskPollingChannel(t, channelID, true)
	first := seedPollingTask(t, channelID, "task_public_3", "upstream_3")
	second := seedPollingTask(t, channelID, "task_public_4", "upstream_4")

	adaptor := &taskPollingFetchAdaptor{}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	err := UpdateVideoTasks(ctx, constant.TaskPlatform("kling"), map[int][]string{
		channelID: {
			first.GetUpstreamTaskID(),
			second.GetUpstreamTaskID(),
		},
	}, map[string]*model.Task{
		first.GetUpstreamTaskID():  first,
		second.GetUpstreamTaskID(): second,
	})

	require.NoError(t, err)
	assert.Equal(t, 2, adaptor.fetchCount())
}

func TestUpdateVideoTasksDefaultSleepDoesNotBlockOtherChannels(t *testing.T) {
	truncate(t)

	const firstChannelID = 201
	const secondChannelID = 202
	seedTaskPollingChannel(t, firstChannelID, false)
	seedTaskPollingChannel(t, secondChannelID, false)
	firstChannelFirst := seedPollingTask(t, firstChannelID, "task_public_5", "upstream_a_1")
	firstChannelSecond := seedPollingTask(t, firstChannelID, "task_public_6", "upstream_a_2")
	secondChannelFirst := seedPollingTask(t, secondChannelID, "task_public_7", "upstream_b_1")
	secondChannelSecond := seedPollingTask(t, secondChannelID, "task_public_8", "upstream_b_2")

	adaptor := &taskPollingFetchAdaptor{}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	err := UpdateVideoTasks(ctx, constant.TaskPlatform("kling"), map[int][]string{
		firstChannelID: {
			firstChannelFirst.GetUpstreamTaskID(),
			firstChannelSecond.GetUpstreamTaskID(),
		},
		secondChannelID: {
			secondChannelFirst.GetUpstreamTaskID(),
			secondChannelSecond.GetUpstreamTaskID(),
		},
	}, map[string]*model.Task{
		firstChannelFirst.GetUpstreamTaskID():   firstChannelFirst,
		firstChannelSecond.GetUpstreamTaskID():  firstChannelSecond,
		secondChannelFirst.GetUpstreamTaskID():  secondChannelFirst,
		secondChannelSecond.GetUpstreamTaskID(): secondChannelSecond,
	})

	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		"upstream_a_1",
		"upstream_a_2",
		"upstream_b_1",
		"upstream_b_2",
	}, adaptor.fetchedTaskIDs())
}

func TestUpdateVideoTasksSlowChannelDoesNotBlockOtherChannels(t *testing.T) {
	truncate(t)

	const slowChannelID = 251
	const fastChannelID = 252
	seedTaskPollingChannel(t, slowChannelID, false)
	seedTaskPollingChannel(t, fastChannelID, true)
	slowTask := seedPollingTask(t, slowChannelID, "task_public_slow", "upstream_slow_1")
	fastFirst := seedPollingTask(t, fastChannelID, "task_public_fast_1", "upstream_fast_parallel_1")
	fastSecond := seedPollingTask(t, fastChannelID, "task_public_fast_2", "upstream_fast_parallel_2")
	slowTaskID := slowTask.GetUpstreamTaskID()
	fastFirstID := fastFirst.GetUpstreamTaskID()
	fastSecondID := fastSecond.GetUpstreamTaskID()

	adaptor := &taskPollingFetchAdaptor{
		fetched:      make(chan string, 4),
		blockTaskID:  slowTaskID,
		blockStarted: make(chan struct{}),
		releaseBlock: make(chan struct{}),
	}
	var releaseOnce sync.Once
	releaseBlockedTask := func() {
		releaseOnce.Do(func() {
			close(adaptor.releaseBlock)
		})
	}
	t.Cleanup(releaseBlockedTask)
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	errCh := make(chan error, 1)
	gopool.Go(func() {
		errCh <- UpdateVideoTasks(context.Background(), constant.TaskPlatform("kling"), map[int][]string{
			slowChannelID: {
				slowTaskID,
			},
			fastChannelID: {
				fastFirstID,
				fastSecondID,
			},
		}, map[string]*model.Task{
			slowTaskID:   slowTask,
			fastFirstID:  fastFirst,
			fastSecondID: fastSecond,
		})
	})

	select {
	case <-adaptor.blockStarted:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("slow channel did not start blocking")
	}

	require.Eventually(t, func() bool {
		fetchedTaskIDs := adaptor.fetchedTaskIDs()
		return len(fetchedTaskIDs) == 2 &&
			fetchedTaskIDs[0] == fastFirstID &&
			fetchedTaskIDs[1] == fastSecondID
	}, 500*time.Millisecond, 10*time.Millisecond)

	releaseBlockedTask()
	require.NoError(t, <-errCh)
	assert.ElementsMatch(t, []string{
		slowTaskID,
		fastFirstID,
		fastSecondID,
	}, adaptor.fetchedTaskIDs())
}

func TestUpdateVideoTasksPollsAllTasksAcrossChannelsConcurrently(t *testing.T) {
	truncate(t)

	const sleepyChannelID = 301
	const fastChannelID = 302
	seedTaskPollingChannel(t, sleepyChannelID, false)
	seedTaskPollingChannel(t, fastChannelID, true)
	sleepyFirst := seedPollingTask(t, sleepyChannelID, "task_public_9", "upstream_sleepy_1")
	sleepySecond := seedPollingTask(t, sleepyChannelID, "task_public_10", "upstream_sleepy_2")
	fastFirst := seedPollingTask(t, fastChannelID, "task_public_11", "upstream_fast_1")
	fastSecond := seedPollingTask(t, fastChannelID, "task_public_12", "upstream_fast_2")

	adaptor := &taskPollingFetchAdaptor{}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	err := UpdateVideoTasks(ctx, constant.TaskPlatform("kling"), map[int][]string{
		sleepyChannelID: {
			sleepyFirst.GetUpstreamTaskID(),
			sleepySecond.GetUpstreamTaskID(),
		},
		fastChannelID: {
			fastFirst.GetUpstreamTaskID(),
			fastSecond.GetUpstreamTaskID(),
		},
	}, map[string]*model.Task{
		sleepyFirst.GetUpstreamTaskID():  sleepyFirst,
		sleepySecond.GetUpstreamTaskID(): sleepySecond,
		fastFirst.GetUpstreamTaskID():    fastFirst,
		fastSecond.GetUpstreamTaskID():   fastSecond,
	})

	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		"upstream_sleepy_1",
		"upstream_sleepy_2",
		"upstream_fast_1",
		"upstream_fast_2",
	}, adaptor.fetchedTaskIDs())
}

func TestExtractVideoTaskResultURLPrefersNestedUpstreamURL(t *testing.T) {
	body := []byte(`{
		"code": "success",
		"data": {
			"task_id": "task_public",
			"status": "SUCCESS",
			"result_url": "https://api.chinarouter.net/v1/videos/task_public/content",
			"data": {
				"content": {
					"video_url": "https://model.service-inference.ai/v1/video/files/mvt-test"
				}
			}
		}
	}`)

	got := extractVideoTaskResultURL(body, "task_public")

	require.Equal(t, "https://model.service-inference.ai/v1/video/files/mvt-test", got)
}

func TestExtractVideoTaskResultURLSkipsSelfProxyURL(t *testing.T) {
	body := []byte(`{
		"code": "success",
		"data": {
			"status": "SUCCESS",
			"result_url": "https://api.chinarouter.net/v1/videos/task_public/content"
		}
	}`)

	got := extractVideoTaskResultURL(body, "task_public")

	require.Empty(t, got)
}

func TestRewriteVideoResponseURLs(t *testing.T) {
	body := []byte(`{
		"result_url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/videos/result.mp4?X-Tos-Signature=abc%2F123",
		"content":{"video_url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/videos/content.mp4#preview"},
		"outputs":[
			"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/videos/output.mp4",
			{"url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/videos/output-object.mp4"},
			"https://other.example.com/videos/untouched.mp4"
		],
		"output_url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/videos/output-field.mp4",
		"input":{"asset_url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/assets/source.png"},
		"thumbnail":{"url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/images/preview.jpg"},
		"metadata":{"content":{"video_url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/videos/metadata.mp4"}},
		"large_id":9007199254740993
	}`)

	rewritten, err := rewriteVideoResponseURLs(
		body,
		"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/videos/result.mp4",
		"https://cdn.example.com",
	)
	require.NoError(t, err)

	var result map[string]json.RawMessage
	require.NoError(t, common.Unmarshal(rewritten, &result))
	assert.Equal(t, "9007199254740993", gjson.GetBytes(rewritten, "large_id").Raw)
	assert.JSONEq(t, `{
		"result_url":"https://cdn.example.com/videos/result.mp4?X-Tos-Signature=abc%2F123",
		"content":{"video_url":"https://cdn.example.com/videos/content.mp4#preview"},
		"outputs":[
			"https://cdn.example.com/videos/output.mp4",
			{"url":"https://cdn.example.com/videos/output-object.mp4"},
			"https://other.example.com/videos/untouched.mp4"
		],
		"output_url":"https://cdn.example.com/videos/output-field.mp4",
		"input":{"asset_url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/assets/source.png"},
		"thumbnail":{"url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/images/preview.jpg"},
		"metadata":{"content":{"video_url":"https://cdn.example.com/videos/metadata.mp4"}},
		"large_id":9007199254740993
	}`, string(rewritten))
}

func TestRewriteVideoResponseURLsKeepsOriginalOnInvalidCDN(t *testing.T) {
	body := []byte(`{"result_url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/videos/result.mp4"}`)

	rewritten, err := rewriteVideoResponseURLs(
		body,
		"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/videos/result.mp4",
		"http://cdn.example.com",
	)

	require.Error(t, err)
	assert.Equal(t, body, rewritten)
}

func TestRewriteVideoResultURLUsesDynamicSourceHost(t *testing.T) {
	resultURL := "https://new-video-storage.example.net/videos/result.mp4?signature=abc#preview"

	rewritten, err := rewriteVideoResultURL(resultURL, "https://cdn.example.com")

	require.NoError(t, err)
	assert.Equal(t, "https://cdn.example.com/videos/result.mp4?signature=abc#preview", rewritten)
}

func TestUpdateVideoSingleTaskPersistsConfiguredVideoCDNResult(t *testing.T) {
	testCases := []struct {
		name        string
		channelID   int
		channelType int
	}{
		{name: "TurboVideo", channelID: 401, channelType: constant.ChannelTypeTurboVideo},
		{name: "BytePlus", channelID: 402, channelType: constant.ChannelTypeBytePlusDance},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			truncate(t)
			task := seedPollingTask(t, testCase.channelID, "task_public_cdn", "task_upstream_cdn")
			channel := &model.Channel{
				Id:      testCase.channelID,
				Type:    testCase.channelType,
				Name:    "video_cdn",
				Key:     "sk-test",
				BaseURL: common.GetPointer("https://video-api.example.com"),
				Status:  common.ChannelStatusEnabled,
			}
			channel.SetSetting(dto.ChannelSettings{VideoCDNBaseURL: "https://cdn.example.com"})

			adaptor := &taskPollingFetchAdaptor{responseBody: []byte(`{
				"code":"success",
				"data":{
					"task_id":"task_upstream_cdn",
					"status":"SUCCESS",
					"data":{
						"content":{"video_url":"https://new-video-storage.example.net/videos/result.mp4?signature=abc"},
						"input":{"asset_url":"https://new-video-storage.example.net/assets/source.png"}
					}
				}
			}`)}

			err := updateVideoSingleTask(
				context.Background(),
				adaptor,
				channel,
				task.GetUpstreamTaskID(),
				map[string]*model.Task{task.GetUpstreamTaskID(): task},
			)
			require.NoError(t, err)

			var saved model.Task
			require.NoError(t, model.DB.First(&saved, task.ID).Error)
			assert.Equal(t, "https://cdn.example.com/videos/result.mp4?signature=abc", saved.GetResultURL())
			assert.Equal(t, "https://cdn.example.com/videos/result.mp4?signature=abc", gjson.GetBytes(saved.Data, "data.data.content.video_url").String())
			assert.Equal(t, "https://new-video-storage.example.net/assets/source.png", gjson.GetBytes(saved.Data, "data.data.input.asset_url").String())
		})
	}
}

func TestUpdateVideoSingleTaskUsesTaskAwareResultParser(t *testing.T) {
	truncate(t)
	const channelID = 406
	task := seedPollingTask(t, channelID, "task_public_aware", "task_upstream_aware")
	task.Properties.OriginModelName = "wan3.0-video"
	require.NoError(t, model.DB.Model(&model.Task{}).Where("id = ?", task.ID).Update("properties", task.Properties).Error)
	channel := &model.Channel{
		Id: channelID, Type: constant.ChannelTypeAli, Name: "task_aware", Key: "sk-test", Status: common.ChannelStatusEnabled,
	}
	adaptor := &taskAwarePollingFetchAdaptor{taskPollingFetchAdaptor: taskPollingFetchAdaptor{
		responseBody: []byte(`{"provider_status":"running"}`),
	}}

	err := updateVideoSingleTask(
		context.Background(),
		adaptor,
		channel,
		task.GetUpstreamTaskID(),
		map[string]*model.Task{task.GetUpstreamTaskID(): task},
	)

	require.NoError(t, err)
	require.Same(t, task, adaptor.parsedTask)
	assert.Equal(t, "wan3.0-video", adaptor.parsedTask.Properties.OriginModelName)
}

func TestUpdateVideoSingleTaskLogsCorrelatedPollingLifecycle(t *testing.T) {
	truncate(t)

	const channelID = 402
	task := seedPollingTask(t, channelID, "task_public_log", "task_upstream_log")
	channel := &model.Channel{
		Id:     channelID,
		Type:   constant.ChannelTypeKling,
		Name:   "polling_log_channel",
		Key:    "sk-test",
		Status: common.ChannelStatusEnabled,
	}
	responseBody := []byte(`{"code":"success","data":{"task_id":"task_upstream_log","status":"FAILURE","fail_reason":"copyright restriction","data":{"error":{"code":"copyright_restricted","message":"output rejected"}}}}`)
	adaptor := &taskPollingFetchAdaptor{responseBody: responseBody}
	logBuffer := captureTaskPollingLogs(t)

	err := updateVideoSingleTask(
		context.Background(),
		adaptor,
		channel,
		task.GetUpstreamTaskID(),
		map[string]*model.Task{task.GetUpstreamTaskID(): task},
	)
	require.NoError(t, err)

	output := logBuffer.String()
	assert.Contains(t, output, `| req_task_public_log | video_task_poll_request`)
	assert.Equal(t, 1, strings.Count(output, "video_task_poll_request "))
	assert.Equal(t, 1, strings.Count(output, "video_upstream_request "))
	assert.Equal(t, 1, strings.Count(output, "video_upstream_response "))
	assert.Equal(t, 1, strings.Count(output, "video_task_poll_response "))
	assert.Contains(t, output, `origin_request_id="req_task_public_log"`)
	assert.Contains(t, output, `public_task_id="task_public_log"`)
	assert.Contains(t, output, `upstream_task_id="task_upstream_log"`)
	assert.Contains(t, output, `channel_id=402 channel_name="polling_log_channel"`)
	assert.Contains(t, output, `video_upstream_request stage="poll"`)
	assert.Contains(t, output, `method="GET" target="https://polling.invalid/tasks/task_upstream_log"`)
	assert.Contains(t, output, `video_upstream_response stage="poll"`)
	assert.Contains(t, output, `status_code=200 body={"code":"success"`)
	assert.Contains(t, output, `previous_status="IN_PROGRESS" status="FAILURE" progress="100%" status_changed=true persisted=true`)
	assertTaskPollingLogOrder(t, output)
	assert.NotContains(t, output, "Task task_public_log failed:")
	assert.NotContains(t, output, "sk-test")
}

func TestUpdateVideoSingleTaskLogsUnchangedPollingLifecycle(t *testing.T) {
	truncate(t)

	const channelID = 403
	task := seedPollingTask(t, channelID, "task_public_unchanged", "task_upstream_unchanged")
	channel := &model.Channel{
		Id:     channelID,
		Type:   constant.ChannelTypeKling,
		Name:   "polling_log_channel",
		Key:    "sk-test",
		Status: common.ChannelStatusEnabled,
	}
	adaptor := &taskPollingFetchAdaptor{}
	logBuffer := captureTaskPollingLogs(t)

	err := updateVideoSingleTask(
		context.Background(),
		adaptor,
		channel,
		task.GetUpstreamTaskID(),
		map[string]*model.Task{task.GetUpstreamTaskID(): task},
	)
	require.NoError(t, err)

	output := logBuffer.String()
	assertTaskPollingLogOrder(t, output)
	assert.Contains(t, output, `previous_status="IN_PROGRESS" status="IN_PROGRESS" progress="30%" status_changed=false persisted=true`)
}

func TestUpdateVideoSingleTaskLogsLifecycleWhenStatusRaceIsLost(t *testing.T) {
	truncate(t)

	const channelID = 404
	task := seedPollingTask(t, channelID, "task_public_race", "task_upstream_race")
	require.NoError(t, model.DB.Model(&model.Task{}).
		Where("id = ?", task.ID).
		Update("status", model.TaskStatusFailure).Error)
	channel := &model.Channel{
		Id:     channelID,
		Type:   constant.ChannelTypeKling,
		Name:   "polling_log_channel",
		Key:    "sk-test",
		Status: common.ChannelStatusEnabled,
	}
	adaptor := &taskPollingFetchAdaptor{responseBody: []byte(`{"code":"success","data":{"task_id":"task_upstream_race","status":"FAILURE","fail_reason":"failed"}}`)}
	logBuffer := captureTaskPollingLogs(t)

	err := updateVideoSingleTask(
		context.Background(),
		adaptor,
		channel,
		task.GetUpstreamTaskID(),
		map[string]*model.Task{task.GetUpstreamTaskID(): task},
	)
	require.NoError(t, err)

	output := logBuffer.String()
	assertTaskPollingLogOrder(t, output)
	assert.Contains(t, output, `previous_status="IN_PROGRESS" status="FAILURE" progress="100%" status_changed=true persisted=false`)
}

func TestUpdateVideoSingleTaskLogsFailedPollingLifecycle(t *testing.T) {
	truncate(t)

	const channelID = 405
	task := seedPollingTask(t, channelID, "task_public_fetch_error", "task_upstream_fetch_error")
	channel := &model.Channel{
		Id:     channelID,
		Type:   constant.ChannelTypeKling,
		Name:   "polling_error_channel",
		Key:    "sk-must-not-leak",
		Status: common.ChannelStatusEnabled,
	}
	adaptor := &taskPollingFetchAdaptor{fetchErr: errors.New("connection refused")}
	logBuffer := captureTaskPollingLogs(t)

	err := updateVideoSingleTask(
		context.Background(),
		adaptor,
		channel,
		task.GetUpstreamTaskID(),
		map[string]*model.Task{task.GetUpstreamTaskID(): task},
	)
	require.ErrorContains(t, err, "connection refused")

	output := logBuffer.String()
	assertTaskPollingLogOrder(t, output)
	assert.Contains(t, output, `| req_task_public_fetch_error | video_task_poll_request`)
	assert.Contains(t, output, `video_upstream_response stage="poll"`)
	assert.Contains(t, output, `status_code=0 body=<empty> error="connection refused"`)
	assert.Contains(t, output, `video_task_poll_response`)
	assert.Contains(t, output, `persisted=false status_code=0 error="fetchTask failed for task task_upstream_fetch_error: connection refused"`)
	assert.NotContains(t, output, "sk-must-not-leak")
}

func assertTaskPollingLogOrder(t *testing.T, output string) {
	t.Helper()
	events := []string{
		"video_task_poll_request ",
		"video_upstream_request ",
		"video_upstream_response ",
		"video_task_poll_response ",
	}
	previousIndex := -1
	for _, event := range events {
		assert.Equal(t, 1, strings.Count(output, event))
		index := strings.Index(output, event)
		require.Greater(t, index, previousIndex)
		previousIndex = index
	}
}

func captureTaskPollingLogs(t *testing.T) *bytes.Buffer {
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

func TestTaskBillingTokenCountUsesProviderCompletionTokens(t *testing.T) {
	usage := &relaycommon.TaskInfo{CompletionTokens: 110000, TotalTokens: 120000}
	vvdanceTask := &model.Task{Platform: constant.TaskPlatform("10021")}
	hcAtomTask := &model.Task{Platform: constant.TaskPlatform("10024")}
	seedanceBearerTask := &model.Task{Platform: constant.TaskPlatform("10025")}
	genericTask := &model.Task{Platform: constant.TaskPlatform("10001")}

	assert.Equal(t, 110000, taskBillingTokenCount(vvdanceTask, usage))
	assert.Equal(t, 110000, taskBillingTokenCount(hcAtomTask, usage))
	assert.Equal(t, 110000, taskBillingTokenCount(seedanceBearerTask, usage))
	assert.Equal(t, 120000, taskBillingTokenCount(genericTask, usage))
}

func TestUpdateSunoTasksStalePollsRefundExactlyOnce(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 401, 401, 401
	const initialUserQuota, initialTokenQuota, taskQuota = 10_000, 6_000, 2_500
	const publicTaskID, upstreamTaskID = "suno_public_refund_once", "suno_upstream_refund_once"

	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, "sk-suno-refund-once", initialTokenQuota)
	baseURL := "https://suno.invalid"
	require.NoError(t, model.DB.Create(&model.Channel{
		Id:      channelID,
		Type:    constant.ChannelTypeSunoAPI,
		Name:    "suno_refund_once",
		Key:     "sk-suno-channel",
		Status:  common.ChannelStatusEnabled,
		BaseURL: &baseURL,
	}).Error)

	task := makeTask(userID, channelID, taskQuota, tokenID, BillingSourceWallet, 0)
	task.TaskID = publicTaskID
	task.Platform = constant.TaskPlatformSuno
	task.Status = model.TaskStatusInProgress
	task.Progress = "50%"
	task.SubmitTime = time.Now().Unix()
	task.PrivateData.UpstreamTaskID = upstreamTaskID
	require.NoError(t, model.DB.Create(task).Error)

	var firstPollTask model.Task
	var staleSecondPollTask model.Task
	require.NoError(t, model.DB.First(&firstPollTask, task.ID).Error)
	require.NoError(t, model.DB.First(&staleSecondPollTask, task.ID).Error)

	adaptor := &sunoFailurePollingAdaptor{failReason: "upstream failed"}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	require.NoError(t, updateSunoTasks(context.Background(), channelID, []string{upstreamTaskID}, map[string]*model.Task{
		upstreamTaskID: &firstPollTask,
	}))
	require.NoError(t, updateSunoTasks(context.Background(), channelID, []string{upstreamTaskID}, map[string]*model.Task{
		upstreamTaskID: &staleSecondPollTask,
	}))

	var reloaded model.Task
	require.NoError(t, model.DB.First(&reloaded, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusFailure, reloaded.Status)
	assert.Zero(t, reloaded.Quota)
	assert.Equal(t, initialUserQuota+taskQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota+taskQuota, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, int64(1), countLogs(t))
}

func TestRunTaskPollingOnceDoesNotRefundHistoricalFailedTask(t *testing.T) {
	truncate(t)

	const userID, initialQuota, taskQuota = 402, 10_000, 1_200
	seedUser(t, userID, initialQuota)

	task := makeTask(userID, 0, taskQuota, 0, BillingSourceWallet, 0)
	task.TaskID = "historical_failed_already_refunded"
	task.Status = model.TaskStatusFailure
	task.Progress = "100%"
	task.SubmitTime = time.Now().Add(-90 * 24 * time.Hour).Unix()
	task.UpdatedAt = time.Now().Add(-time.Minute).Unix()
	require.NoError(t, model.DB.Create(task).Error)

	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &taskPollingFetchAdaptor{}
	}
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	summary := RunTaskPollingOnce(context.Background(), nil)

	assert.Zero(t, summary.UnfinishedTasks)
	assert.Equal(t, initialQuota, getUserQuota(t, userID))
	assert.Equal(t, taskQuota, getTaskQuota(t, task.ID))
	assert.Equal(t, int64(0), countLogs(t))
}

func TestSweepTimedOutTasksHonorsRefundRolloutBoundary(t *testing.T) {
	truncate(t)

	const (
		userID                    = 403
		initialQuota              = 10_000
		legacyTaskQuota           = 1_800
		modernTaskQuota           = 1_200
		progressCompleteTaskQuota = 900
	)
	seedUser(t, userID, initialQuota)

	legacyTask := makeTask(userID, 0, legacyTaskQuota, 0, BillingSourceWallet, 0)
	legacyTask.TaskID = "legacy_timeout_without_refund"
	legacyTask.Progress = "50%"
	legacyTask.SubmitTime = 1771718399 // 2026-02-21 23:59:59 UTC
	require.NoError(t, model.DB.Create(legacyTask).Error)

	modernTask := makeTask(userID, 0, modernTaskQuota, 0, BillingSourceWallet, 0)
	modernTask.TaskID = "modern_timeout_with_refund"
	modernTask.Progress = "50%"
	modernTask.SubmitTime = 1771718400 // 2026-02-22 00:00:00 UTC
	require.NoError(t, model.DB.Create(modernTask).Error)

	progressCompleteTask := makeTask(userID, 0, progressCompleteTaskQuota, 0, BillingSourceWallet, 0)
	progressCompleteTask.TaskID = "in_progress_with_complete_progress"
	progressCompleteTask.Progress = "100%"
	progressCompleteTask.SubmitTime = 1771718401
	require.NoError(t, model.DB.Create(progressCompleteTask).Error)

	previousTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 1
	t.Cleanup(func() { constant.TaskTimeoutMinutes = previousTimeout })

	sweepTimedOutTasks(context.Background())

	var reloadedLegacy model.Task
	var reloadedModern model.Task
	var reloadedProgressComplete model.Task
	require.NoError(t, model.DB.First(&reloadedLegacy, legacyTask.ID).Error)
	require.NoError(t, model.DB.First(&reloadedModern, modernTask.ID).Error)
	require.NoError(t, model.DB.First(&reloadedProgressComplete, progressCompleteTask.ID).Error)
	assert.EqualValues(t, model.TaskStatusFailure, reloadedLegacy.Status)
	assert.EqualValues(t, model.TaskStatusFailure, reloadedModern.Status)
	assert.EqualValues(t, model.TaskStatusFailure, reloadedProgressComplete.Status)
	assert.Zero(t, reloadedLegacy.Quota)
	assert.Zero(t, reloadedModern.Quota)
	assert.Zero(t, reloadedProgressComplete.Quota)
	assert.Contains(t, reloadedLegacy.FailReason, "旧系统遗留任务")
	assert.Contains(t, reloadedModern.FailReason, "任务超时")
	assert.Contains(t, reloadedProgressComplete.FailReason, "任务超时")
	assert.Equal(t, initialQuota+modernTaskQuota+progressCompleteTaskQuota, getUserQuota(t, userID))
	assert.Equal(t, int64(2), countLogs(t))
}
