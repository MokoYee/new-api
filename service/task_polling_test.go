package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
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
	initInfo     *relaycommon.RelayInfo
	taskIDs      []string
	responseBody []byte
	fetchErr     error
	fetched      chan string
	blockTaskID  string
	blockStarted chan struct{}
	releaseBlock chan struct{}
	blockOnce    sync.Once
}

// contextPollingFetchAdaptor 模拟等待上游响应，验证统一编排确实传递取消及查询期限。
type contextPollingFetchAdaptor struct {
	taskPollingFetchAdaptor
	queryContext chan context.Context
}

func (a *contextPollingFetchAdaptor) FetchTaskWithContext(ctx context.Context, _ string, _ string, _ *model.Task, _ string) (*http.Response, error) {
	a.queryContext <- ctx
	<-ctx.Done()
	return nil, ctx.Err()
}

// platformBarrierPollingAdaptor 在外部释放前阻塞每个平台，防止串行实现因遍历顺序偶然通过。
type platformBarrierPollingAdaptor struct {
	taskPollingFetchAdaptor
	arrived chan string
	release <-chan struct{}
}

func (a *platformBarrierPollingAdaptor) FetchTask(baseURL, key string, task *model.Task, proxy string) (*http.Response, error) {
	a.arrived <- task.GetUpstreamTaskID()
	<-a.release
	return a.taskPollingFetchAdaptor.FetchTask(baseURL, key, task, proxy)
}

type taskAwarePollingFetchAdaptor struct {
	taskPollingFetchAdaptor
	parsedTask   *model.Task
	parsedResult *relaycommon.TaskInfo
}

func (a *taskAwarePollingFetchAdaptor) ParseTaskResultForTask(_ []byte, task *model.Task) (*relaycommon.TaskInfo, error) {
	a.parsedTask = task
	if a.parsedResult != nil {
		return a.parsedResult, nil
	}
	return &relaycommon.TaskInfo{Status: model.TaskStatusInProgress}, nil
}

type sunoFailurePollingAdaptor struct {
	failReason string
}

type batchPollingAdaptor struct {
	taskPollingFetchAdaptor
	batchCalls int
	batchIDs   []string
	results    map[string]*BatchTaskResult
}

func (a *batchPollingAdaptor) FetchMode() string { return "batch" }
func (a *batchPollingAdaptor) FetchBatchTasks(_ string, _ string, tasks []*model.Task, _ string) (*http.Response, error) {
	a.batchCalls++
	a.batchIDs = a.batchIDs[:0]
	for _, task := range tasks {
		a.batchIDs = append(a.batchIDs, task.GetUpstreamTaskID())
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader([]byte(`{}`)))}, nil
}
func (a *batchPollingAdaptor) ParseBatchResult(_ []*model.Task, _ *http.Response, _ []byte) (map[string]*BatchTaskResult, error) {
	if a.results != nil {
		return a.results, nil
	}
	results := make(map[string]*BatchTaskResult, len(a.batchIDs))
	for _, taskID := range a.batchIDs {
		results[taskID] = &BatchTaskResult{TaskInfo: relaycommon.TaskInfo{TaskID: taskID, Status: model.TaskStatusInProgress, Url: "https://example.com/result"}}
	}
	return results, nil
}

func (a *taskPollingFetchAdaptor) Init(info *relaycommon.RelayInfo) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.initInfo = info
}
func (a *taskPollingFetchAdaptor) initChannelMeta() *relaycommon.ChannelMeta {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.initInfo == nil {
		return nil
	}
	return a.initInfo.ChannelMeta
}

func (a *taskPollingFetchAdaptor) FetchTask(_ string, _ string, task *model.Task, _ string) (*http.Response, error) {
	taskID := ""
	if task != nil {
		taskID = task.GetUpstreamTaskID()
	}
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

func (a *taskPollingFetchAdaptor) ParseTaskResult(*model.Task, *http.Response, []byte) (*relaycommon.TaskInfo, error) {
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

func TestRedactVideoResponseBodyPreservesPollingPayloadShape(t *testing.T) {
	rawVideo := strings.Repeat("a", 300)
	body, err := common.Marshal(map[string]any{
		"done": true,
		"name": "operations/provider-task",
		"response": map[string]any{
			"bytesBase64Encoded": "secret-bytes",
			"video":              rawVideo,
			"videos": []any{
				map[string]any{
					"bytesBase64Encoded": "other-secret-bytes",
					"mimeType":           "video/mp4",
					"uri":                "https://media.example/video.mp4",
				},
			},
		},
	})
	require.NoError(t, err)

	var stored map[string]any
	require.NoError(t, common.Unmarshal(redactVideoResponseBody(body), &stored))
	assert.Equal(t, true, stored["done"])
	assert.Equal(t, "operations/provider-task", stored["name"])
	response, ok := stored["response"].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, response, "bytesBase64Encoded")
	assert.Equal(t, strings.Repeat("a", 256)+"...", response["video"])
	videos, ok := response["videos"].([]any)
	require.True(t, ok)
	require.Len(t, videos, 1)
	video, ok := videos[0].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, video, "bytesBase64Encoded")
	assert.Equal(t, "video/mp4", video["mimeType"])
	assert.Equal(t, "https://media.example/video.mp4", video["uri"])
}

func TestRedactVideoResponseBodyDropsInteractionInlineVideo(t *testing.T) {
	body := []byte(`{"id":"int_1","status":"completed","steps":[{"type":"model_output","content":[{"type":"video","mime_type":"video/mp4","data":"` + strings.Repeat("a", 1024) + `"},{"type":"text","text":"done"}]}]}`)

	var stored map[string]any
	require.NoError(t, common.Unmarshal(redactVideoResponseBody(body), &stored))
	content := stored["steps"].([]any)[0].(map[string]any)["content"].([]any)
	assert.Equal(t, map[string]any{"type": "video", "mime_type": "video/mp4"}, content[0])
	assert.Equal(t, "done", content[1].(map[string]any)["text"])
}

func TestRedactVideoResponseBodyKeepsUntouchedBytes(t *testing.T) {
	body := []byte(`{"name":"op","response":{"videos":[{"uri":"u","bytesBase64Encoded":"x"}],"durationSeconds":8.0,"bytesBase64Encoded":"y"},"done":true}`)

	assert.Equal(t, `{"name":"op","response":{"videos":[{"uri":"u"}],"durationSeconds":8.0},"done":true}`, string(redactVideoResponseBody(body)))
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
		Action:    constant.TaskActionImageToVideo,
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
			slices.Contains(fetchedTaskIDs, fastFirstID) &&
			slices.Contains(fetchedTaskIDs, fastSecondID)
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

func TestRunTaskPollingOnceDoesNotBlockDifferentPlatforms(t *testing.T) {
	truncate(t)
	previousTaskQueryLimit := constant.TaskQueryLimit
	constant.TaskQueryLimit = 1000
	t.Cleanup(func() { constant.TaskQueryLimit = previousTaskQueryLimit })

	const (
		slowChannelID = 561
		fastChannelID = 562
	)
	seedTaskPollingChannel(t, slowChannelID, false)
	seedTaskPollingChannel(t, fastChannelID, true)
	slowTask := seedPollingTask(t, slowChannelID, "task_poll_slow_platform", "upstream_poll_slow")
	fastTask := seedPollingTask(t, fastChannelID, "task_poll_fast_platform", "upstream_poll_fast")
	slowTask.Platform = constant.TaskPlatform("slow-platform")
	fastTask.Platform = constant.TaskPlatform("fast-platform")
	require.NoError(t, model.DB.Model(&model.Task{}).Where("id = ?", slowTask.ID).Update("platform", slowTask.Platform).Error)
	require.NoError(t, model.DB.Model(&model.Task{}).Where("id = ?", fastTask.ID).Update("platform", fastTask.Platform).Error)
	require.Len(t, model.GetAllUnFinishSyncTasks(constant.TaskQueryLimit), 2)

	release := make(chan struct{})
	adaptor := &platformBarrierPollingAdaptor{arrived: make(chan string, 2), release: release}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	var releaseOnce sync.Once
	var summary TaskPollSummary
	done := make(chan struct{})
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(release) })
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Errorf("polling pass did not finish after releasing barrier")
		}
		GetTaskAdaptorFunc = previousFactory
	})

	gopool.Go(func() {
		summary = RunTaskPollingOnce(context.Background(), nil)
		close(done)
	})

	arrived := make([]string, 0, 2)
	for range 2 {
		select {
		case taskID := <-adaptor.arrived:
			arrived = append(arrived, taskID)
		case <-time.After(time.Second):
			t.Fatal("both platforms did not enter polling concurrently")
		}
	}

	releaseOnce.Do(func() { close(release) })
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("polling pass did not finish after releasing barrier")
	}
	assert.Equal(t, 2, summary.PlatformsScanned)
	assert.ElementsMatch(t, []string{slowTask.GetUpstreamTaskID(), fastTask.GetUpstreamTaskID()}, arrived)
	assert.ElementsMatch(t, []string{
		slowTask.GetUpstreamTaskID(),
		fastTask.GetUpstreamTaskID(),
	}, adaptor.fetchedTaskIDs())
}

func TestUpdateVideoSingleTaskQueryTimeoutPreservesTaskAndQuota(t *testing.T) {
	truncate(t)
	const userID, tokenID, channelID = 563, 563, 563
	const initialQuota, preConsumed, tokenRemain = 10000, 4000, 7000
	seedUser(t, userID, initialQuota)
	seedToken(t, tokenID, userID, "sk-query-timeout", tokenRemain)
	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.TaskID = "task_query_timeout"
	task.PrivateData.UpstreamTaskID = "upstream_query_timeout"
	require.NoError(t, model.DB.Create(task).Error)
	ch := &model.Channel{Id: channelID, Type: constant.ChannelTypeDXSeedance, Key: "sk-test"}
	adaptor := &taskPollingFetchAdaptor{fetchErr: context.DeadlineExceeded}
	err := updateVideoSingleTask(context.Background(), adaptor, ch, task.GetUpstreamTaskID(), map[string]*model.Task{
		task.GetUpstreamTaskID(): task,
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusInProgress, persisted.Status)
	assert.Empty(t, persisted.FailReason)
	assert.Equal(t, preConsumed, persisted.Quota)
	assert.Equal(t, initialQuota, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain, getTokenRemainQuota(t, tokenID))
	// 查询超时后，下一次成功查询仍能正常更新进度。
	adaptor.fetchErr = nil
	require.NoError(t, updateVideoSingleTask(context.Background(), adaptor, ch, persisted.GetUpstreamTaskID(), map[string]*model.Task{
		persisted.GetUpstreamTaskID(): &persisted,
	}))
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusInProgress, persisted.Status)
	assert.Equal(t, "30%", persisted.Progress)
	assert.Equal(t, preConsumed, persisted.Quota)
}

func TestUpdateVideoSingleTaskPropagatesPollingCancellation(t *testing.T) {
	truncate(t)
	const channelID = 564
	task := seedPollingTask(t, channelID, "task_poll_canceled", "upstream_poll_canceled")
	ch := &model.Channel{Id: channelID, Type: constant.ChannelTypeDXSeedance, Key: "sk-test"}
	adaptor := &contextPollingFetchAdaptor{queryContext: make(chan context.Context, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- updateVideoSingleTask(ctx, adaptor, ch, task.GetUpstreamTaskID(), map[string]*model.Task{
			task.GetUpstreamTaskID(): task,
		})
	}()
	select {
	case queryCtx := <-adaptor.queryContext:
		_, hasDeadline := queryCtx.Deadline()
		assert.True(t, hasDeadline, "查询必须具有独立期限")
		cancel()
	case <-time.After(time.Second):
		t.Fatal("轮询未调用支持上下文的查询接口")
	}
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("轮询取消未传递到上游查询")
	}
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, task.Status, persisted.Status)
	assert.Equal(t, task.Quota, persisted.Quota)
	assert.Empty(t, persisted.FailReason)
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

func TestUpdateVideoSingleTaskLogsWan3TerminalUpstreamUsage(t *testing.T) {
	truncate(t)
	const channelID = 407
	task := seedPollingTask(t, channelID, "task_public_wan3_usage", "task_upstream_wan3_usage")
	task.Properties.OriginModelName = "wan3.0-video-prime"
	require.NoError(t, model.DB.Model(&model.Task{}).Where("id = ?", task.ID).Update("properties", task.Properties).Error)
	channel := &model.Channel{
		Id: channelID, Type: constant.ChannelTypeAli, Name: "wan3_polling", Key: "sk-test", Status: common.ChannelStatusEnabled,
	}
	responseBody := []byte(`{"output":{"task_status":"SUCCEEDED","video_url":"https://example.com/video.mp4"},"usage":{"duration":10.1,"input_video_duration":5.1,"output_video_duration":5.0,"SR":720}}`)
	adaptor := &taskAwarePollingFetchAdaptor{
		taskPollingFetchAdaptor: taskPollingFetchAdaptor{responseBody: responseBody},
		parsedResult: &relaycommon.TaskInfo{
			TaskID: task.GetUpstreamTaskID(), Status: model.TaskStatusSuccess, Url: "https://example.com/video.mp4",
			BillingDuration: 10.1, BillingResolution: "720p",
		},
	}
	logBuffer := captureTaskPollingLogs(t)

	err := updateVideoSingleTask(
		context.Background(), adaptor, channel, task.GetUpstreamTaskID(),
		map[string]*model.Task{task.GetUpstreamTaskID(): task},
	)
	require.NoError(t, err)

	output := logBuffer.String()
	assert.Contains(t, output, `video_upstream_response stage="poll"`)
	assert.Contains(t, output, `"duration":10.1`)
	assert.Contains(t, output, `"input_video_duration":5.1`)
	assert.Contains(t, output, `"output_video_duration":5`)
	assert.Contains(t, output, `"SR":720`)
	assert.NotContains(t, output, "sk-test")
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
	assert.NotContains(t, output, `origin_request_id=`)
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
	seedanceBearerTask := &model.Task{Platform: constant.TaskPlatform("10025")}
	sophnetTask := &model.Task{Platform: constant.TaskPlatform("10028")}
	genericTask := &model.Task{Platform: constant.TaskPlatform("10001")}

	assert.Equal(t, 110000, taskBillingTokenCount(vvdanceTask, usage))
	assert.Equal(t, 110000, taskBillingTokenCount(seedanceBearerTask, usage))
	assert.Equal(t, 110000, taskBillingTokenCount(sophnetTask, usage))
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

	adaptor := &batchPollingAdaptor{results: map[string]*BatchTaskResult{
		upstreamTaskID: {TaskInfo: relaycommon.TaskInfo{
			TaskID: upstreamTaskID,
			Status: model.TaskStatusFailure,
			Reason: "upstream failed",
		}},
	}}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	require.NoError(t, updateBatchTasks(context.Background(), adaptor, channelID, []string{upstreamTaskID}, map[string]*model.Task{
		upstreamTaskID: &firstPollTask,
	}))
	require.NoError(t, updateBatchTasks(context.Background(), adaptor, channelID, []string{upstreamTaskID}, map[string]*model.Task{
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

// TASK_TIMEOUT_MINUTES defaults to 72 hours, the longest a vendor keeps a
// task running (Ark can be configured to 72h, Vidu off-peak runs 48h).
func TestSweepTimedOutTasksAtTheDefaultDeadline(t *testing.T) {
	truncate(t)

	const userID, initialQuota, taskQuota = 404, 10_000, 1_500
	seedUser(t, userID, initialQuota)
	running := makeTask(userID, 0, taskQuota, 0, BillingSourceWallet, 0)
	running.TaskID = "running_for_60_hours"
	running.Progress = "50%"
	running.SubmitTime = time.Now().Add(-60 * time.Hour).Unix()
	require.NoError(t, model.DB.Create(running).Error)
	stuck := makeTask(userID, 0, taskQuota, 0, BillingSourceWallet, 0)
	stuck.TaskID = "running_for_73_hours"
	stuck.Progress = "50%"
	stuck.SubmitTime = time.Now().Add(-73 * time.Hour).Unix()
	require.NoError(t, model.DB.Create(stuck).Error)

	previousTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 4320
	t.Cleanup(func() { constant.TaskTimeoutMinutes = previousTimeout })

	sweepTimedOutTasks(context.Background())

	var reloadedRunning, reloadedStuck model.Task
	require.NoError(t, model.DB.First(&reloadedRunning, running.ID).Error)
	require.NoError(t, model.DB.First(&reloadedStuck, stuck.ID).Error)
	assert.NotEqualValues(t, model.TaskStatusFailure, reloadedRunning.Status)
	assert.Equal(t, taskQuota, reloadedRunning.Quota)
	assert.EqualValues(t, model.TaskStatusFailure, reloadedStuck.Status)
	assert.Equal(t, "Task timed out", reloadedStuck.FailReason)
	assert.Equal(t, initialQuota+taskQuota, getUserQuota(t, userID))
}

type scriptedPollingAdaptor struct {
	statusCode int
	body       []byte
	fetchErr   error
	parse      *relaycommon.TaskInfo
	parseErr   error
}

func (a *scriptedPollingAdaptor) Init(*relaycommon.RelayInfo) {}
func (a *scriptedPollingAdaptor) FetchTask(string, string, *model.Task, string) (*http.Response, error) {
	if a.fetchErr != nil {
		return nil, a.fetchErr
	}
	code := a.statusCode
	if code == 0 {
		code = http.StatusOK
	}
	body := a.body
	if body == nil {
		body = []byte(`{}`)
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(body))}, nil
}
func (a *scriptedPollingAdaptor) ParseTaskResult(*model.Task, *http.Response, []byte) (*relaycommon.TaskInfo, error) {
	if a.parseErr != nil {
		return nil, a.parseErr
	}
	if a.parse != nil {
		return a.parse, nil
	}
	return &relaycommon.TaskInfo{Status: model.TaskStatusInProgress}, nil
}
func (a *scriptedPollingAdaptor) AdjustBillingOnComplete(*model.Task, *relaycommon.TaskInfo) int {
	return 0
}

type scriptedBatchPollingAdaptor struct {
	scriptedPollingAdaptor
	results map[string]*BatchTaskResult
}

func (a *scriptedBatchPollingAdaptor) FetchMode() string { return "batch" }
func (a *scriptedBatchPollingAdaptor) FetchBatchTasks(string, string, []*model.Task, string) (*http.Response, error) {
	return a.FetchTask("", "", nil, "")
}
func (a *scriptedBatchPollingAdaptor) ParseBatchResult([]*model.Task, *http.Response, []byte) (map[string]*BatchTaskResult, error) {
	if a.parseErr != nil {
		return nil, a.parseErr
	}
	return a.results, nil
}

func TestUpdateVideoSingleTaskPollClassification(t *testing.T) {
	testCases := []struct {
		name          string
		statusCode    int
		fetchErr      error
		parse         *relaycommon.TaskInfo
		parseErr      error
		priorFailures int
		priorState    string
		maxFailures   int
		wantStatus    model.TaskStatus
		wantFailures  int
		wantRefund    bool
		wantReason    string
		wantState     string
		wantUnchanged bool
	}{
		{
			name:          "404 fails immediately and refunds",
			statusCode:    http.StatusNotFound,
			wantStatus:    model.TaskStatusFailure,
			wantRefund:    true,
			wantReason:    "Upstream task not found",
			wantUnchanged: false,
		},
		{
			name:          "401 increments without changing status",
			statusCode:    http.StatusUnauthorized,
			wantStatus:    model.TaskStatusInProgress,
			wantFailures:  1,
			wantUnchanged: true,
		},
		{
			name:          "429 reaches threshold and refunds",
			statusCode:    http.StatusTooManyRequests,
			priorFailures: 2,
			maxFailures:   3,
			wantStatus:    model.TaskStatusFailure,
			wantFailures:  3,
			wantRefund:    true,
			wantReason:    "Failed to query the upstream task status",
		},
		{
			name:          "UNKNOWN increments",
			statusCode:    http.StatusOK,
			parse:         &relaycommon.TaskInfo{Status: model.TaskStatusUnknown, Reason: "weird"},
			wantStatus:    model.TaskStatusInProgress,
			wantFailures:  1,
			wantUnchanged: true,
		},
		{
			name:          "valid 2xx resets the failure counter",
			statusCode:    http.StatusOK,
			parse:         &relaycommon.TaskInfo{Status: model.TaskStatusInProgress},
			priorFailures: 5,
			wantStatus:    model.TaskStatusInProgress,
			wantFailures:  0,
		},
		{
			name:       "omit state preserves previous plugin state",
			statusCode: http.StatusOK,
			parse:      &relaycommon.TaskInfo{Status: model.TaskStatusInProgress},
			priorState: `{"req_key":"keep"}`,
			wantStatus: model.TaskStatusInProgress,
			wantState:  `{"req_key":"keep"}`,
		},
		{
			name:       "returned state replaces plugin state",
			statusCode: http.StatusOK,
			parse: &relaycommon.TaskInfo{
				Status:      model.TaskStatusInProgress,
				PluginState: []byte(`{"req_key":"new"}`),
			},
			priorState: `{"req_key":"old"}`,
			wantStatus: model.TaskStatusInProgress,
			wantState:  `{"req_key":"new"}`,
		},
		{
			name:          "other 4xx non-terminal is unrecognized",
			statusCode:    http.StatusBadRequest,
			parse:         &relaycommon.TaskInfo{Status: model.TaskStatusInProgress},
			wantStatus:    model.TaskStatusInProgress,
			wantFailures:  1,
			wantUnchanged: true,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			truncate(t)
			const userID, tokenID, channelID = 510, 510, 510
			const initialQuota, preConsumed, tokenRemain = 10_000, 4_000, 7_000
			seedUser(t, userID, initialQuota)
			seedToken(t, tokenID, userID, "sk-poll-class", tokenRemain)
			ch := &model.Channel{Id: channelID, Type: constant.ChannelTypeKling, Name: "poll", Key: "sk-test", Status: common.ChannelStatusEnabled}

			if testCase.maxFailures > 0 {
				previous := constant.TaskPollMaxFailures
				constant.TaskPollMaxFailures = testCase.maxFailures
				t.Cleanup(func() { constant.TaskPollMaxFailures = previous })
			}

			task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
			task.TaskID = "task_poll_class"
			task.PrivateData.UpstreamTaskID = "upstream_poll_class"
			task.PrivateData.Execution = &model.TaskExecutionSnapshot{TaskPlugin: &model.TaskPluginSnapshot{Key: "poll-test"}}
			task.PrivateData.PollFailures = testCase.priorFailures
			if testCase.priorState != "" {
				task.PrivateData.PluginState = []byte(testCase.priorState)
			}
			require.NoError(t, model.DB.Create(task).Error)

			adaptor := &scriptedPollingAdaptor{statusCode: testCase.statusCode, fetchErr: testCase.fetchErr, parse: testCase.parse, parseErr: testCase.parseErr}
			require.NoError(t, updateVideoSingleTask(context.Background(), adaptor, ch, task.GetUpstreamTaskID(), map[string]*model.Task{
				task.GetUpstreamTaskID(): task,
			}))

			var persisted model.Task
			require.NoError(t, model.DB.First(&persisted, task.ID).Error)
			assert.EqualValues(t, testCase.wantStatus, persisted.Status)
			assert.Equal(t, testCase.wantFailures, persisted.PrivateData.PollFailures)
			if testCase.wantUnchanged {
				assert.Empty(t, persisted.FailReason)
			}
			if testCase.wantReason != "" {
				assert.Equal(t, testCase.wantReason, persisted.FailReason)
			}
			if testCase.wantState != "" {
				assert.JSONEq(t, testCase.wantState, string(persisted.PrivateData.PluginState))
			}
			if testCase.wantRefund {
				assert.Equal(t, initialQuota+preConsumed, getUserQuota(t, userID))
				assert.Equal(t, tokenRemain+preConsumed, getTokenRemainQuota(t, tokenID))
				assert.Zero(t, persisted.Quota)
				log := getLastLog(t)
				require.NotNil(t, log)
				assert.Equal(t, model.LogTypeRefund, log.Type)
			} else {
				assert.Equal(t, initialQuota, getUserQuota(t, userID))
				assert.Equal(t, tokenRemain, getTokenRemainQuota(t, tokenID))
			}
		})
	}
}

func TestUpdateBatchTasksPollClassification(t *testing.T) {
	testCases := []struct {
		name         string
		statusCode   int
		resultStatus model.TaskStatus
		wantStatus   model.TaskStatus
		wantFailures int
		wantRefund   bool
		wantReason   string
	}{
		{
			name:       "404 fails the batch and refunds",
			statusCode: http.StatusNotFound,
			wantStatus: model.TaskStatusFailure,
			wantRefund: true,
			wantReason: "Upstream task not found",
		},
		{
			name:         "401 increments every task",
			statusCode:   http.StatusUnauthorized,
			wantStatus:   model.TaskStatusInProgress,
			wantFailures: 1,
		},
		{
			name:         "UNKNOWN increments",
			statusCode:   http.StatusOK,
			resultStatus: model.TaskStatusUnknown,
			wantStatus:   model.TaskStatusInProgress,
			wantFailures: 1,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			truncate(t)
			const userID, tokenID, channelID = 610, 610, 610
			const initialQuota, preConsumed, tokenRemain = 10_000, 4_000, 7_000
			seedUser(t, userID, initialQuota)
			seedToken(t, tokenID, userID, "sk-batch-class", tokenRemain)
			seedTaskPollingChannel(t, channelID, true)

			task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
			task.TaskID = "task_batch_class"
			task.PrivateData.UpstreamTaskID = "upstream_batch_class"
			task.PrivateData.Execution = &model.TaskExecutionSnapshot{TaskPlugin: &model.TaskPluginSnapshot{Key: "batch-test"}}
			require.NoError(t, model.DB.Create(task).Error)
			upstreamID := task.GetUpstreamTaskID()

			adaptor := &scriptedBatchPollingAdaptor{
				scriptedPollingAdaptor: scriptedPollingAdaptor{statusCode: testCase.statusCode},
			}
			if testCase.resultStatus != "" {
				adaptor.results = map[string]*BatchTaskResult{
					upstreamID: {TaskInfo: relaycommon.TaskInfo{TaskID: upstreamID, Status: string(testCase.resultStatus), Reason: "weird"}},
				}
			}

			require.NoError(t, UpdateBatchTasks(context.Background(), adaptor, map[int][]string{channelID: {upstreamID}}, map[string]*model.Task{upstreamID: task}))

			var persisted model.Task
			require.NoError(t, model.DB.First(&persisted, task.ID).Error)
			assert.EqualValues(t, testCase.wantStatus, persisted.Status)
			assert.Equal(t, testCase.wantFailures, persisted.PrivateData.PollFailures)
			if testCase.wantReason != "" {
				assert.Equal(t, testCase.wantReason, persisted.FailReason)
			}
			if testCase.wantRefund {
				assert.Equal(t, initialQuota+preConsumed, getUserQuota(t, userID))
				assert.Zero(t, persisted.Quota)
			} else {
				assert.Equal(t, initialQuota, getUserQuota(t, userID))
			}
		})
	}
}

// A task reports once, when it reaches its final state: not per poll, not
// when another poller lost the race, never when no instance may report it.
func TestTaskReportsOnceAtTheFinalState(t *testing.T) {
	truncate(t)
	const userID, tokenID, channelID = 520, 520, 520
	seedUser(t, userID, 10_000)
	seedToken(t, tokenID, userID, "sk-poll-report", 7_000)
	ch := &model.Channel{Id: channelID, Type: constant.ChannelTypeKling, Name: "poll", Key: "sk-test", Status: common.ChannelStatusEnabled}

	var reported []string
	previous := ReportTaskFunc
	ReportTaskFunc = func(task *model.Task) { reported = append(reported, task.TaskID+":"+string(task.Status)) }
	t.Cleanup(func() { ReportTaskFunc = previous })

	newTask := func(id string, plugins bool) *model.Task {
		task := makeTask(userID, channelID, 1_000, tokenID, BillingSourceWallet, 0)
		task.TaskID = id
		task.PrivateData.UpstreamTaskID = "upstream_" + id
		if plugins {
			task.PrivateData.RequestPlugins = &model.TaskRequestPlugins{Instances: []string{"audit"}}
		}
		require.NoError(t, model.DB.Create(task).Error)
		return task
	}
	reload := func(task *model.Task) *model.Task {
		var stored model.Task
		require.NoError(t, model.DB.First(&stored, task.ID).Error)
		return &stored
	}
	poll := func(task *model.Task, status model.TaskStatus) {
		adaptor := &scriptedPollingAdaptor{parse: &relaycommon.TaskInfo{Status: string(status), Url: "https://cdn.example.com/v.mp4"}}
		require.NoError(t, updateVideoSingleTask(context.Background(), adaptor, ch, task.GetUpstreamTaskID(), map[string]*model.Task{
			task.GetUpstreamTaskID(): task,
		}))
	}

	task := newTask("report_once", true)
	stale := reload(task)
	poll(task, model.TaskStatusInProgress)
	poll(reload(task), model.TaskStatusInProgress)
	assert.Empty(t, reported)

	poll(reload(task), model.TaskStatusSuccess)
	assert.Equal(t, []string{"report_once:SUCCESS"}, reported)
	// Another poller that read the row before it finished loses the update.
	poll(stale, model.TaskStatusSuccess)
	assert.Len(t, reported, 1)

	plain := newTask("no_plugins", false)
	poll(plain, model.TaskStatusSuccess)
	assert.Len(t, reported, 1)

	failed := newTask("fails", true)
	poll(failed, model.TaskStatusFailure)
	assert.Equal(t, "fails:FAILURE", reported[1])

	previousTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 1
	t.Cleanup(func() { constant.TaskTimeoutMinutes = previousTimeout })
	timedOut := newTask("times_out", true)
	require.NoError(t, model.DB.Model(&model.Task{}).Where("id = ?", timedOut.ID).Update("submit_time", time.Now().Add(-time.Hour).Unix()).Error)
	sweepTimedOutTasks(context.Background())
	sweepTimedOutTasks(context.Background())
	assert.Equal(t, []string{"report_once:SUCCESS", "fails:FAILURE", "times_out:FAILURE"}, reported)
}
