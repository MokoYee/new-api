package relay

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

// TestUnifiedVideoPollingCancellationStopsUpstream 验证真实注册适配器及兼容桥传递取消信号。
// 使用本地上游阻塞不同网络阶段，避免只验证接口存在而遗漏内部读取响应体的路径。
func TestUnifiedVideoPollingCancellationStopsUpstream(t *testing.T) {
	service.InitHttpClient()
	client := service.GetHttpClient()
	previousTransport := client.Transport
	t.Cleanup(func() { client.Transport = previousTransport })
	for _, channelType := range []int{
		constant.ChannelTypeDoubaoVideo, constant.ChannelTypeVolcEngine,
		constant.ChannelTypeTurboVideo, constant.ChannelTypeVVDance,
		constant.ChannelTypeBytePlusDance, constant.ChannelTypeSeedanceBearer,
		constant.ChannelTypeAIPing, constant.ChannelTypeDXSeedance, constant.ChannelTypeSophnet, constant.ChannelTypeMLSVNEX,
	} {
		t.Run(constant.GetChannelTypeName(channelType), func(t *testing.T) {
			for _, stage := range []struct {
				name   string
				status int
			}{
				{name: "waiting_headers"},
				{name: "reading_success_body", status: http.StatusOK},
				{name: "reading_error_body", status: http.StatusBadRequest},
				{name: "draining_retryable_body", status: http.StatusServiceUnavailable},
			} {
				t.Run(stage.name, func(t *testing.T) {
					started := make(chan struct{})
					canceled := make(chan struct{})
					release := make(chan struct{})
					server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if stage.status != 0 {
							w.WriteHeader(stage.status)
							w.(http.Flusher).Flush()
						}
						close(started)
						select {
						case <-r.Context().Done():
							close(canceled)
						case <-release:
						}
					}))
					t.Cleanup(func() {
						close(release)
						server.Close()
					})
					client.Transport = server.Client().Transport
					baseURL := server.URL
					if channelType == constant.ChannelTypeMLSVNEX {
						baseURL += "/ai/api/seedance2FromBot:1.1"
					}
					adaptor := GetTaskPollingAdaptor(constant.TaskPlatform(strconv.Itoa(channelType)))
					require.NotNil(t, adaptor)
					adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
						ChannelType: channelType, ChannelBaseUrl: baseURL, ApiKey: "sk-test",
					}})
					contextAdaptor, ok := adaptor.(service.ContextTaskPollingAdaptor)
					require.True(t, ok, "统一协议轮询必须支持上下文取消")
					ctx, cancel := context.WithCancel(context.Background())
					defer cancel()
					done := make(chan error, 1)
					responseReady := make(chan struct{})
					go func() {
						resp, err := contextAdaptor.FetchTaskWithContext(ctx, baseURL, "sk-test", &model.Task{
							PrivateData: model.TaskPrivateData{UpstreamTaskID: "upstream-task"},
						}, "")
						close(responseReady)
						if err == nil && resp != nil {
							_, err = io.ReadAll(resp.Body)
							_ = resp.Body.Close()
						}
						done <- err
					}()
					select {
					case <-started:
					case <-time.After(2 * time.Second):
						t.Fatal("上游查询未开始")
					}
					if stage.status == http.StatusOK {
						// 等待响应返回到调用方，确保取消仍能中断随后读取响应体的操作。
						select {
						case <-responseReady:
						case <-time.After(2 * time.Second):
							t.Fatal("上游查询未返回响应头")
						}
					}
					cancel()
					select {
					case err := <-done:
						require.Error(t, err)
					case <-time.After(2 * time.Second):
						t.Fatal("取消轮询后，上游请求仍未结束")
					}
					select {
					case <-canceled:
					case <-time.After(2 * time.Second):
						t.Fatal("调用方已返回，但底层上游请求未被取消")
					}
				})
			}
		})
	}
}

func TestOfficialVideoTaskFetchUsesCurrentUserAndOfficialResponse(t *testing.T) {
	originalDB := model.DB
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.VolcArkTaskDeletion{}))
	t.Cleanup(func() {
		model.DB = originalDB
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	platform := constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeTurboVideo))
	now := time.Now().Unix()
	tasks := []model.Task{
		{
			TaskID:    "task_shared_id",
			UserId:    101,
			Platform:  platform,
			Status:    model.TaskStatusSuccess,
			CreatedAt: 100,
			UpdatedAt: 200,
			PrivateData: model.TaskPrivateData{
				TokenId: 1001,
			},
		},
		{
			TaskID:    "task_shared_id",
			UserId:    202,
			Platform:  platform,
			Status:    model.TaskStatusInProgress,
			CreatedAt: 110,
			UpdatedAt: 120,
			Properties: model.Properties{
				OriginModelName: "doubao-seedance-2-0-mini-260615",
			},
			PrivateData: model.TaskPrivateData{
				TokenId: 2002,
			},
		},
		{
			TaskID:     "task_succeeded",
			UserId:     202,
			Platform:   platform,
			Status:     model.TaskStatusSuccess,
			CreatedAt:  210,
			UpdatedAt:  220,
			FinishTime: 230,
			Properties: model.Properties{
				OriginModelName: "doubao-seedance-2-0-fast-260128",
			},
			PrivateData: model.TaskPrivateData{TokenId: 2002, ResultURL: "https://example.com/video.mp4"},
			Data:        []byte(`{"content":{"last_frame_url":"https://example.com/last-frame.png"},"usage":{"completion_tokens":110000,"total_tokens":120000}}`),
		},
		{
			TaskID:    "task_failed",
			UserId:    202,
			Platform:  platform,
			Status:    model.TaskStatusFailure,
			CreatedAt: 310,
			UpdatedAt: 320,
			Properties: model.Properties{
				OriginModelName: "doubao-seedance-2-0-260128",
			},
			PrivateData: model.TaskPrivateData{TokenId: 2002},
			FailReason:  "OutputVideoSensitiveContentDetected.PolicyViolation: The request failed because the output video may be related to copyright restrictions.",
			Data:        []byte(`{"error":{"code":"CONTENT_POLICY","message":"asset asset-upstream-secret was not found"}}`),
		},
		{
			TaskID:     "task_without_token",
			UserId:     202,
			Platform:   platform,
			Status:     model.TaskStatusInProgress,
			Properties: model.Properties{OriginModelName: "doubao-seedance-2-0-mini-260615"},
		},
		{
			TaskID:    "cgt-20260730175939-nbf6p",
			UserId:    202,
			Platform:  platform,
			Status:    model.TaskStatusInProgress,
			CreatedAt: now,
			UpdatedAt: now,
			Properties: model.Properties{
				OriginModelName: "doubao-seedance-2-0-260128",
			},
			PrivateData: model.TaskPrivateData{
				TokenId: 2002,
				VolcArkContext: &model.VolcArkTaskContext{
					ServiceTier:           "default",
					ExecutionExpiresAfter: 172800,
					GenerateAudio:         true,
					OutputFormat:          "mp4",
				},
			},
		},
	}
	for i := range tasks {
		require.NoError(t, db.Create(&tasks[i]).Error)
	}

	tests := []struct {
		name                 string
		taskID               string
		wantStatus           string
		wantModel            string
		wantURL              string
		wantLastFrameURL     string
		wantCompletionTokens int
		wantTotalTokens      int
		wantErrorCode        string
		wantErrorMessage     string
	}{
		{
			name:       "processing",
			taskID:     "task_shared_id",
			wantStatus: "running",
			wantModel:  "doubao-seedance-2-0-mini-260615",
		},
		{
			name:                 "succeeded",
			taskID:               "task_succeeded",
			wantStatus:           "succeeded",
			wantModel:            "doubao-seedance-2-0-fast-260128",
			wantURL:              "https://example.com/video.mp4",
			wantLastFrameURL:     "https://example.com/last-frame.png",
			wantCompletionTokens: 110000,
			wantTotalTokens:      120000,
		},
		{
			name:             "failed",
			taskID:           "task_failed",
			wantStatus:       "failed",
			wantModel:        "doubao-seedance-2-0-260128",
			wantErrorCode:    "OutputVideoSensitiveContentDetected.PolicyViolation",
			wantErrorMessage: "The request failed because the output video may be related to copyright restrictions.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newVideoTaskFetchContext(tt.taskID, 202, 2002, "/api/v3/contents/generations/tasks/"+tt.taskID)
			responseBody, taskErr := videoFetchByIDRespBodyBuilder(c)
			require.Nil(t, taskErr)

			var response taskdto.VideoGenerationTaskResponse
			require.NoError(t, common.Unmarshal(responseBody, &response))
			assert.Equal(t, tt.taskID, response.ID)
			assert.Equal(t, tt.wantModel, response.Model)
			assert.Equal(t, tt.wantStatus, response.Status)
			assert.True(t, response.CreatedAt > 0)
			assert.True(t, response.UpdatedAt > 0)
			assert.False(t, gjson.GetBytes(responseBody, "completed_at").Exists())
			assert.False(t, gjson.GetBytes(responseBody, "code").Exists())
			assert.False(t, gjson.GetBytes(responseBody, "data").Exists())
			assert.False(t, gjson.GetBytes(responseBody, "task_id").Exists())
			assert.False(t, gjson.GetBytes(responseBody, "object").Exists())
			assert.False(t, gjson.GetBytes(responseBody, "progress").Exists())
			assert.True(t, gjson.GetBytes(responseBody, "content").Exists())
			assert.True(t, gjson.GetBytes(responseBody, "usage").Exists())
			assert.True(t, gjson.GetBytes(responseBody, "error").Exists())

			if tt.wantURL == "" {
				assert.Nil(t, response.Content)
			} else {
				require.NotNil(t, response.Content)
				assert.Equal(t, tt.wantURL, response.Content.VideoURL)
				assert.Equal(t, tt.wantLastFrameURL, response.Content.LastFrameURL)
				assert.Equal(t, tt.wantLastFrameURL, gjson.GetBytes(responseBody, "content.last_frame_url").String())
				assert.False(t, gjson.GetBytes(responseBody, "last_frame_url").Exists())
			}
			if tt.wantCompletionTokens == 0 && tt.wantTotalTokens == 0 {
				assert.Nil(t, response.Usage)
			} else {
				require.NotNil(t, response.Usage)
				assert.Equal(t, tt.wantCompletionTokens, response.Usage.CompletionTokens)
				assert.Equal(t, tt.wantTotalTokens, response.Usage.TotalTokens)
			}
			if tt.wantErrorCode == "" {
				assert.Nil(t, response.Error)
			} else {
				require.NotNil(t, response.Error)
				assert.Equal(t, tt.wantErrorCode, response.Error.Code)
				assert.Equal(t, tt.wantErrorMessage, response.Error.Message)
				assert.NotContains(t, string(responseBody), "asset-upstream-secret")
				assert.NotContains(t, string(responseBody), "upstream-task-secret")
				assert.NotContains(t, string(responseBody), "provider.example.com")
			}
		})
	}

	otherUserContext := newVideoTaskFetchContext("task_shared_id", 303, 2002, "/api/v3/contents/generations/tasks/task_shared_id")
	_, taskErr := videoFetchByIDRespBodyBuilder(otherUserContext)
	require.NotNil(t, taskErr)
	assert.Equal(t, "task_not_exist", taskErr.Code)

	otherTokenContext := newVideoTaskFetchContext("task_shared_id", 202, 2003, "/api/v3/contents/generations/tasks/task_shared_id")
	_, taskErr = videoFetchByIDRespBodyBuilder(otherTokenContext)
	require.NotNil(t, taskErr)
	assert.Equal(t, "task_not_exist", taskErr.Code)

	withoutTokenContext := newVideoTaskFetchContext("task_without_token", 202, 2002, "/api/v3/contents/generations/tasks/task_without_token")
	_, taskErr = videoFetchByIDRespBodyBuilder(withoutTokenContext)
	require.NotNil(t, taskErr)
	assert.Equal(t, "task_not_exist", taskErr.Code)

	unknownContext := newVideoTaskFetchContext("task_unknown", 202, 2002, "/api/v3/contents/generations/tasks/task_unknown")
	_, taskErr = videoFetchByIDRespBodyBuilder(unknownContext)
	require.NotNil(t, taskErr)
	assert.Equal(t, "task_not_exist", taskErr.Code)

	arkContext := newVideoTaskFetchContext(
		"cgt-20260730175939-nbf6p",
		202,
		2002,
		"/ark/api/v3/contents/generations/tasks/cgt-20260730175939-nbf6p",
	)
	arkBody, taskErr := videoFetchByIDRespBodyBuilder(arkContext)
	require.Nil(t, taskErr)
	assert.Equal(t, "cgt-20260730175939-nbf6p", gjson.GetBytes(arkBody, "id").String())
	assert.Equal(t, "running", gjson.GetBytes(arkBody, "status").String())
	assert.False(t, gjson.GetBytes(arkBody, "task_id").Exists())

	arkTask := tasks[len(tasks)-1]
	require.NoError(t, model.MarkVolcArkTaskDeleted(arkTask.PrivateData.TokenId, arkTask.ID, now))
	_, taskErr = videoFetchByIDRespBodyBuilder(arkContext)
	require.NotNil(t, taskErr)
	assert.Equal(t, "NotFound.TaskId", taskErr.Code)
	assert.Equal(t, "The specified Task cgt-20260730175939-nbf6p is not found.", taskErr.Message)
	assert.Equal(t, http.StatusNotFound, taskErr.StatusCode)

	unifiedContext := newVideoTaskFetchContext(
		arkTask.TaskID,
		arkTask.UserId,
		arkTask.PrivateData.TokenId,
		"/api/v3/contents/generations/tasks/"+arkTask.TaskID,
	)
	unifiedBody, taskErr := videoFetchByIDRespBodyBuilder(unifiedContext)
	require.Nil(t, taskErr)
	assert.Equal(t, arkTask.TaskID, gjson.GetBytes(unifiedBody, "id").String())
	assert.Equal(t, "running", gjson.GetBytes(unifiedBody, "status").String())

	arkOtherTokenContext := newVideoTaskFetchContext(
		"cgt-20260730175939-nbf6p",
		202,
		2003,
		"/ark/api/v3/contents/generations/tasks/cgt-20260730175939-nbf6p",
	)
	_, taskErr = videoFetchByIDRespBodyBuilder(arkOtherTokenContext)
	require.NotNil(t, taskErr)
	assert.Equal(t, "NotFound.TaskId", taskErr.Code)
	assert.Equal(t, "The specified Task cgt-20260730175939-nbf6p is not found.", taskErr.Message)

	legacyTaskOnArkContext := newVideoTaskFetchContext(
		"task_succeeded",
		202,
		2002,
		"/ark/api/v3/contents/generations/tasks/task_succeeded",
	)
	_, taskErr = videoFetchByIDRespBodyBuilder(legacyTaskOnArkContext)
	require.NotNil(t, taskErr)
	assert.Equal(t, "NotFound.TaskId", taskErr.Code)
	assert.Equal(t, "The specified Task task_succeeded is not found.", taskErr.Message)
}

func TestOfficialVideoTaskFailureResponseRedactsProviderDetails(t *testing.T) {
	task := &model.Task{
		TaskID: "task_public",
		Status: model.TaskStatusFailure,
		FailReason: "UPSTREAM_FAILURE: upstream task mvt-private failed for asset asset-private at " +
			"https://provider.example.com/internal/path?api_key=secret using model internal-model",
		Properties: model.Properties{
			OriginModelName:   "public-model",
			UpstreamModelName: "internal-model",
		},
		PrivateData: model.TaskPrivateData{UpstreamTaskID: "mvt-private"},
	}

	response := TaskModel2VideoGenerationTask(task)
	require.NotNil(t, response.Error)
	assert.Equal(t, "UPSTREAM_FAILURE", response.Error.Code)
	assert.Contains(t, response.Error.Message, "upstream task [redacted]")
	assert.Contains(t, response.Error.Message, "asset [redacted]")
	for _, privateValue := range []string{
		"mvt-private",
		"asset-private",
		"provider.example.com",
		"internal-model",
		"secret",
	} {
		assert.NotContains(t, response.Error.Message, privateValue)
	}
}

func TestTaskModel2DtoReturnsRequestedVideoDuration(t *testing.T) {
	task := &model.Task{
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{Duration: 30},
		},
	}

	assert.Equal(t, 30, TaskModel2Dto(task).Duration)

	task.PrivateData.BillingContext = nil
	task.PrivateData.VolcArkContext = &model.VolcArkTaskContext{Duration: 15}
	assert.Equal(t, 15, TaskModel2Dto(task).Duration)

	task.PrivateData.VolcArkContext = nil
	assert.Zero(t, TaskModel2Dto(task).Duration)
}

func TestTaskModel2DtoReturnsPublicModelAndNetQuota(t *testing.T) {
	tests := []struct {
		name      string
		task      *model.Task
		wantModel string
	}{
		{
			name: "prefer requested model snapshot",
			task: &model.Task{
				Properties: model.Properties{
					OriginModelName:   "dreamina-seedance-2-0",
					UpstreamModelName: "provider-internal-model",
				},
				PrivateData: model.TaskPrivateData{
					BillingContext: &model.TaskBillingContext{OriginModelName: "legacy-model"},
				},
			},
			wantModel: "dreamina-seedance-2-0",
		},
		{
			name: "fall back to billing snapshot for historical task",
			task: &model.Task{
				PrivateData: model.TaskPrivateData{
					BillingContext: &model.TaskBillingContext{OriginModelName: "doubao-seedance-2-0"},
				},
			},
			wantModel: "doubao-seedance-2-0",
		},
		{
			name: "do not expose upstream model as requested model",
			task: &model.Task{
				Properties: model.Properties{UpstreamModelName: "provider-internal-model"},
			},
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			testCase.task.Quota = 123456
			response := TaskModel2Dto(testCase.task)

			assert.Equal(t, testCase.wantModel, response.Model)
			assert.Equal(t, 123456, response.Quota)
		})
	}
}

func TestOfficialVideoTaskFailureResponseFallsBackWithoutReason(t *testing.T) {
	response := TaskModel2VideoGenerationTask(&model.Task{
		TaskID: "task_public",
		Status: model.TaskStatusFailure,
	})

	require.NotNil(t, response.Error)
	assert.Equal(t, "task_failed", response.Error.Code)
	assert.Equal(t, "The video generation task failed.", response.Error.Message)
}

func TestUnifiedVideoTaskStatusDoesNotExposeQueuedState(t *testing.T) {
	for _, status := range []model.TaskStatus{
		model.TaskStatusNotStart,
		model.TaskStatusSubmitted,
		model.TaskStatusQueued,
		model.TaskStatusInProgress,
	} {
		t.Run(string(status), func(t *testing.T) {
			response := TaskModel2VideoGenerationTask(&model.Task{
				TaskID: "task-public",
				Status: status,
			})

			assert.Equal(t, "running", response.Status)
		})
	}
}

func TestUnifiedVideoTaskResponseIncludesDraft(t *testing.T) {
	tests := []struct {
		name      string
		context   *model.VolcArkTaskContext
		data      string
		wantDraft bool
	}{
		{name: "request snapshot true", context: &model.VolcArkTaskContext{Draft: true}, wantDraft: true},
		{name: "request snapshot false", context: &model.VolcArkTaskContext{Draft: false}},
		{name: "upstream true overrides snapshot", context: &model.VolcArkTaskContext{Draft: false}, data: `{"draft":true}`, wantDraft: true},
		{name: "upstream false overrides snapshot", context: &model.VolcArkTaskContext{Draft: true}, data: `{"draft":false}`, wantDraft: false},
		{name: "historical task defaults false"},
		{name: "nested upstream response", context: &model.VolcArkTaskContext{Draft: false}, data: `{"data":{"draft":true}}`, wantDraft: true},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			task := &model.Task{
				TaskID: "task-draft",
				PrivateData: model.TaskPrivateData{
					VolcArkContext: testCase.context,
				},
				Data: []byte(testCase.data),
			}
			response := TaskModel2VideoGenerationTask(task)
			assert.Equal(t, testCase.wantDraft, response.Draft)
			assert.Equal(t, TaskModel2VolcArkVideoTask(task).Draft, response.Draft)
			body, err := common.Marshal(response)
			require.NoError(t, err)
			assert.Equal(t, testCase.wantDraft, gjson.GetBytes(body, "draft").Bool())
			assert.True(t, gjson.GetBytes(body, "draft").Exists())
		})
	}
}

func TestLegacyVideoTaskFetchReturnsCompatibleSanitizedResponse(t *testing.T) {
	originalDB := model.DB
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	t.Cleanup(func() {
		model.DB = originalDB
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	task := model.Task{
		TaskID:     "task_legacy_fetch",
		UserId:     404,
		Group:      "internal-group",
		ChannelId:  987,
		Quota:      123456,
		Platform:   constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeTurboVideo)),
		Status:     model.TaskStatusInProgress,
		Progress:   "35%",
		CreatedAt:  1779381684,
		UpdatedAt:  1779381700,
		SubmitTime: 1779381684,
		StartTime:  1779381690,
		Properties: model.Properties{
			OriginModelName:   "dreamina-seedance-2-0-mini",
			UpstreamModelName: "dreamina-seedance-2-0-mini-internal",
		},
		Data: []byte(`{
			"code":"success",
			"data":{
				"id":13146,
				"task_id":"upstream-task-secret",
				"group":"internal-group",
				"channelId":987,
				"properties":{"upstream_model_name":"internal-model-secret"},
				"data":{"task":{"id":"upstream-provider-task","model":"internal-model-secret","upstreamModelName":"internal-camel-model","status":"processing","outputs":[]}}
			},
			"message":""
		}`),
	}
	require.NoError(t, db.Create(&task).Error)

	c := newVideoTaskFetchContext(task.TaskID, task.UserId, 0, "/v1/video/generations/"+task.TaskID)
	responseBody, taskErr := videoFetchByIDRespBodyBuilder(c)
	require.Nil(t, taskErr)

	var response dto.LegacyVideoGenerationTaskResponse
	require.NoError(t, common.Unmarshal(responseBody, &response))
	assert.Equal(t, task.TaskID, response.ID)
	assert.Equal(t, task.TaskID, response.TaskID)
	assert.Equal(t, task.Properties.OriginModelName, response.Model)
	assert.Equal(t, dto.VideoStatusInProgress, response.Status)
	assert.Equal(t, 35, response.Progress)
	assert.Nil(t, response.Metadata)
	assert.Nil(t, response.Error)
	assert.Equal(t, taskdto.TaskSuccessCode, response.Code)
	assert.Equal(t, task.TaskID, response.Data.TaskID)
	assert.Equal(t, string(model.TaskStatusInProgress), response.Data.Status)
	assert.Equal(t, "35%", response.Data.Progress)
	assert.Empty(t, response.Data.ResultURL)
	assert.NotContains(t, string(responseBody), "internal-group")
	assert.NotContains(t, string(responseBody), "internal-model-secret")
	assert.NotContains(t, string(responseBody), "upstream-task-secret")
	assert.NotContains(t, string(responseBody), "upstream-provider-task")
	assert.NotContains(t, string(responseBody), "internal-camel-model")
	for _, internalField := range []string{"platform", "user_id", "group", "channel_id", "quota", "action", "upstream_model_name"} {
		assert.False(t, gjson.GetBytes(responseBody, internalField).Exists(), internalField)
		assert.False(t, gjson.GetBytes(responseBody, "data."+internalField).Exists(), internalField)
	}
	assert.False(t, gjson.GetBytes(responseBody, "data.data").Exists())
	assert.False(t, gjson.GetBytes(responseBody, "data.properties").Exists())
	assert.False(t, gjson.GetBytes(responseBody, "data.id").Exists())

	completedTask := model.Task{
		TaskID:    "task_legacy_completed",
		UserId:    task.UserId,
		Platform:  task.Platform,
		Status:    model.TaskStatusSuccess,
		Progress:  "100%",
		CreatedAt: 1779381684,
		Properties: model.Properties{
			OriginModelName: "dreamina-seedance-2-0",
		},
		PrivateData: model.TaskPrivateData{
			ResultURL: "https://example.com/generated-video.mp4",
		},
	}
	require.NoError(t, db.Create(&completedTask).Error)

	openAIContext := newVideoTaskFetchContext(completedTask.TaskID, completedTask.UserId, 0, "/v1/videos/"+completedTask.TaskID)
	responseBody, taskErr = videoFetchByIDRespBodyBuilder(openAIContext)
	require.Nil(t, taskErr)

	var videoResponse dto.OpenAIVideo
	require.NoError(t, common.Unmarshal(responseBody, &videoResponse))
	assert.Equal(t, completedTask.TaskID, videoResponse.ID)
	assert.Equal(t, completedTask.TaskID, videoResponse.TaskID)
	assert.Equal(t, completedTask.Properties.OriginModelName, videoResponse.Model)
	assert.Equal(t, dto.VideoStatusCompleted, videoResponse.Status)
	assert.Equal(t, 100, videoResponse.Progress)
	assert.Equal(t, completedTask.PrivateData.ResultURL, videoResponse.Metadata["url"])

	legacyCompletedContext := newVideoTaskFetchContext(completedTask.TaskID, completedTask.UserId, 0, "/v1/video/generations/"+completedTask.TaskID)
	responseBody, taskErr = videoFetchByIDRespBodyBuilder(legacyCompletedContext)
	require.Nil(t, taskErr)
	response = dto.LegacyVideoGenerationTaskResponse{}
	require.NoError(t, common.Unmarshal(responseBody, &response))
	require.NotNil(t, response.Metadata)
	assert.Equal(t, completedTask.PrivateData.ResultURL, response.Metadata.URL)
	assert.Equal(t, completedTask.PrivateData.ResultURL, response.Data.ResultURL)
	assert.Equal(t, dto.VideoStatusCompleted, response.Status)
	assert.Equal(t, 100, response.Progress)

	failedTask := model.Task{
		TaskID:     "task_legacy_failed",
		UserId:     404,
		Status:     model.TaskStatusFailure,
		Progress:   "100%",
		CreatedAt:  1779381800,
		UpdatedAt:  1779381900,
		FinishTime: 1779381900,
		FailReason: "upstream task upstream-task-secret failed at https://provider.example.com",
		Properties: model.Properties{
			OriginModelName:   "dreamina-seedance-2-0-mini",
			UpstreamModelName: "dreamina-seedance-2-0-mini-internal",
		},
		PrivateData: model.TaskPrivateData{ResultURL: "https://internal.example.com/should-not-be-returned.mp4"},
		Data:        []byte(`{"error":{"code":"CONTENT_POLICY","message":"asset asset-upstream-secret was not found"}}`),
	}
	require.NoError(t, db.Create(&failedTask).Error)
	legacyFailedContext := newVideoTaskFetchContext(failedTask.TaskID, failedTask.UserId, 0, "/v1/video/generations/"+failedTask.TaskID)
	responseBody, taskErr = videoFetchByIDRespBodyBuilder(legacyFailedContext)
	require.Nil(t, taskErr)
	response = dto.LegacyVideoGenerationTaskResponse{}
	require.NoError(t, common.Unmarshal(responseBody, &response))
	require.NotNil(t, response.Error)
	assert.Equal(t, "task_failed", response.Error.Code)
	assert.Equal(t, failedTask.FailReason, response.Error.Message)
	assert.Equal(t, response.Error.Message, response.Data.FailReason)
	assert.Nil(t, response.Metadata)
	assert.Empty(t, response.Data.ResultURL)
	assert.False(t, gjson.GetBytes(responseBody, "data.data").Exists())
	assert.NotContains(t, string(responseBody), "asset-upstream-secret")
	for _, secret := range []string{"internal.example.com", "dreamina-seedance-2-0-mini-internal"} {
		assert.NotContains(t, string(responseBody), secret)
	}
}

func TestOfficialVideoTaskFetchDoesNotCallRealtimeUpstream(t *testing.T) {
	originalDB := model.DB
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.Channel{}))
	t.Cleanup(func() {
		model.DB = originalDB
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestCount++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	baseURL := server.URL
	channel := model.Channel{
		Type:    constant.ChannelTypeGemini,
		Key:     "test-key",
		BaseURL: &baseURL,
		Status:  common.ChannelStatusEnabled,
	}
	require.NoError(t, db.Create(&channel).Error)

	task := model.Task{
		TaskID:    "task_local_only",
		UserId:    505,
		ChannelId: channel.Id,
		Platform:  constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeGemini)),
		Status:    model.TaskStatusInProgress,
		Properties: model.Properties{
			OriginModelName: "veo-3.0-generate-preview",
		},
		PrivateData: model.TaskPrivateData{TokenId: 5050},
	}
	require.NoError(t, db.Create(&task).Error)

	c := newVideoTaskFetchContext(task.TaskID, task.UserId, 5050, "/api/v3/contents/generations/tasks/"+task.TaskID)
	responseBody, taskErr := videoFetchByIDRespBodyBuilder(c)
	require.Nil(t, taskErr)
	assert.Equal(t, 0, requestCount)
	assert.Equal(t, "running", gjson.GetBytes(responseBody, "status").String())
}

func newVideoTaskFetchContext(taskID string, userID, tokenID int, path string) *gin.Context {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, path, nil)
	c.Params = gin.Params{{Key: "task_id", Value: taskID}}
	c.Set("id", userID)
	c.Set("token_id", tokenID)
	return c
}
