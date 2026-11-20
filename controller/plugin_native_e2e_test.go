package controller

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type nativeRouteBilling struct {
	events      []string
	preConsumed int
	userID      int
	settled     bool
	reserveErr  error
}

// Settle charges what the reservation did not cover.
func (b *nativeRouteBilling) Settle(quota int) error {
	b.events = append(b.events, "settle")
	if quota > b.preConsumed {
		if err := model.DecreaseUserQuota(b.userID, quota-b.preConsumed, true); err != nil {
			return err
		}
	}
	b.settled = true
	return nil
}

func (b *nativeRouteBilling) Refund(*gin.Context) {
	b.events = append(b.events, "refund")
	if !b.settled && b.preConsumed > 0 {
		_ = model.IncreaseUserQuota(b.userID, b.preConsumed, true)
		b.preConsumed = 0
	}
}

func (b *nativeRouteBilling) NeedsRefund() bool {
	return !b.settled && b.preConsumed > 0
}

func (b *nativeRouteBilling) GetPreConsumedQuota() int {
	return b.preConsumed
}

func (b *nativeRouteBilling) Reserve(quota int) error {
	// Reserve 接收目标额度，重复保留同一额度不得重复扣减余额。
	if quota <= b.preConsumed {
		return nil
	}
	b.events = append(b.events, "reserve")
	if err := model.DecreaseUserQuota(b.userID, quota-b.preConsumed, true); err != nil {
		return err
	}
	b.preConsumed = quota
	return nil
}

// ReserveBeforeSubmit holds nothing: this fixture charges in Reserve once the
// upstream has accepted.
func (*nativeRouteBilling) ReserveBeforeSubmit(int) error { return nil }

func TestKlingNativeRouteSubmitPollSettleAndQuery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()

	previousDB := model.DB
	previousLogDB := model.LOG_DB
	previousMemoryCache := common.MemoryCacheEnabled
	previousBatchUpdate := common.BatchUpdateEnabled
	previousLogConsume := common.LogConsumeEnabled
	previousRedisEnabled := common.RedisEnabled
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.Channel{}, &model.Task{}, &model.Log{}))
	model.DB = database
	model.LOG_DB = database
	common.MemoryCacheEnabled = false
	common.BatchUpdateEnabled = false
	common.LogConsumeEnabled = false
	common.RedisEnabled = false
	previousModelRatios := ratio_setting.ModelRatio2JSONString()
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"kling-v3":1}`))
	t.Cleanup(func() {
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		common.MemoryCacheEnabled = previousMemoryCache
		common.BatchUpdateEnabled = previousBatchUpdate
		common.LogConsumeEnabled = previousLogConsume
		common.RedisEnabled = previousRedisEnabled
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousModelRatios))
	})
	require.NoError(t, database.Create(&model.User{
		Id:       7,
		Username: "native-route-user",
		Group:    "default",
		Quota:    1_000_000,
	}).Error)

	var submitCalls atomic.Int32
	var queryCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/kling/v1/videos/text2video":
			submitCalls.Add(1)
			body, readErr := io.ReadAll(r.Body)
			if !assert.NoError(t, readErr) {
				http.Error(w, "read request", http.StatusInternalServerError)
				return
			}
			assert.Contains(t, string(body), `"model_name":"kling-v3"`)
			_, _ = io.WriteString(w, `{"code":0,"message":"","data":{"task_id":"kling-private-1","task_status":"submitted"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/kling/v1/videos/text2video/kling-private-1":
			queryCalls.Add(1)
			_, _ = io.WriteString(w, `{"code":0,"message":"","data":{"task_id":"kling-private-1","task_status":"succeed","task_status_msg":"","task_result":{"videos":[{"id":"video-private","url":"https://cdn.example/video.mp4","duration":"5"}]},"final_unit_deduction":"1"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	channel := model.Channel{
		Type:    constant.ChannelTypeKling,
		Name:    "kling-native-e2e",
		Key:     "sk-test",
		BaseURL: &upstream.URL,
		Status:  common.ChannelStatusEnabled,
		Models:  "kling-v3",
		Group:   "default",
	}
	require.NoError(t, database.Create(&channel).Error)

	generation := pluginruntime.DefaultRegistry.Generation()
	require.NotNil(t, generation)
	submitBinding, found := generation.LookupDeclaredRoute(http.MethodPost, "/kling/v1/videos/text2video")
	require.True(t, found)
	require.Equal(t, "kling", submitBinding.Plugin.Meta.Key)

	submitRecorder := httptest.NewRecorder()
	submitContext, _ := gin.CreateTestContext(submitRecorder)
	submitContext.Request = httptest.NewRequest(
		http.MethodPost,
		"/kling/v1/videos/text2video",
		bytes.NewBufferString(`{"model_name":"kling-v3","prompt":"a lighthouse"}`),
	)
	submitContext.Request.Header.Set("Content-Type", "application/json")
	submitContext.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{
		Generation: generation,
		Plugin:     submitBinding.Plugin,
		Route:      submitBinding.Route,
	})
	common.SetContextKey(submitContext, constant.ContextKeyUserId, 7)
	common.SetContextKey(submitContext, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(submitContext, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(submitContext, constant.ContextKeyTokenGroup, "default")
	common.SetContextKey(submitContext, constant.ContextKeyUserQuota, 1_000_000)

	middleware.PrepareTaskPluginRoute()(submitContext)
	require.False(t, submitContext.IsAborted(), submitRecorder.Body.String())
	require.Equal(t, "kling-v3", submitContext.GetString("resolved_task_model"))
	require.Equal(t, "text_to_video", submitContext.GetString("task_action"))
	require.Nil(t, middleware.SetupContextForSelectedChannel(submitContext, &channel, "kling-v3"))

	billing := &nativeRouteBilling{userID: 7}
	relayInfo := &relaycommon.RelayInfo{
		UserId:          7,
		UserGroup:       "default",
		UsingGroup:      "default",
		UserQuota:       1_000_000,
		TokenGroup:      "default",
		OriginModelName: "kling-v3",
		Billing:         billing,
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			Action:        submitContext.GetString("task_action"),
			PublicTaskID:  "task_kling_public",
			LockedChannel: &channel,
		},
	}

	outcome, taskErr := executeTaskSubmissionWith(submitContext, relayInfo, relay.RelayTaskSubmit)
	require.Nil(t, taskErr)
	require.NotNil(t, outcome)
	require.Equal(t, []string{"reserve", "settle"}, billing.events)
	require.False(t, submitContext.Writer.Written())

	presentTaskSubmission(submitContext, outcome)
	require.Equal(t, http.StatusOK, submitRecorder.Code)
	assert.Contains(t, submitRecorder.Body.String(), `"task_id":"task_kling_public"`)
	assert.NotContains(t, submitRecorder.Body.String(), "kling-private-1")
	assert.Equal(t, int32(1), submitCalls.Load())

	var persisted model.Task
	require.NoError(t, database.Where("task_id = ?", "task_kling_public").First(&persisted).Error)
	assert.Equal(t, constant.TaskPlatform("kling"), persisted.Platform)
	assert.Equal(t, "kling-private-1", persisted.PrivateData.UpstreamTaskID)
	assert.Equal(t, model.TaskStatus(model.TaskStatusNotStart), persisted.Status)

	previousAdaptorFactory := service.GetTaskAdaptorFunc
	service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor {
		return relay.GetTaskAdaptor(platform)
	}
	t.Cleanup(func() { service.GetTaskAdaptorFunc = previousAdaptorFactory })
	service.DispatchPlatformUpdate(
		context.Background(),
		persisted.Platform,
		map[int][]string{channel.Id: {"kling-private-1"}},
		map[string]*model.Task{"kling-private-1": &persisted},
	)

	require.NoError(t, database.Where("task_id = ?", "task_kling_public").First(&persisted).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), persisted.Status)
	assert.Equal(t, "100%", persisted.Progress)
	assert.Equal(t, 1, persisted.Quota)
	assert.Equal(t, int32(1), queryCalls.Load())
	var settledUser model.User
	require.NoError(t, database.First(&settledUser, 7).Error)
	assert.Equal(t, 999_999, settledUser.Quota)

	queryBinding, found := generation.LookupDeclaredRoute(http.MethodGet, "/kling/v1/videos/text2video/:task_id")
	require.True(t, found)
	queryRecorder := httptest.NewRecorder()
	queryContext, _ := gin.CreateTestContext(queryRecorder)
	queryContext.Request = httptest.NewRequest(http.MethodGet, "/kling/v1/videos/text2video/task_kling_public", nil)
	// The inner plugin router names wildcards by position.
	queryContext.Params = gin.Params{{Key: "s4", Value: "task_kling_public"}}
	queryContext.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{
		Generation: generation,
		Plugin:     queryBinding.Plugin,
		Route:      queryBinding.Route,
	})
	common.SetContextKey(queryContext, constant.ContextKeyUserId, 7)

	middleware.PrepareTaskPluginRoute()(queryContext)

	require.True(t, queryContext.IsAborted())
	require.Equal(t, http.StatusOK, queryRecorder.Code)
	assert.Contains(t, queryRecorder.Body.String(), `"task_id":"task_kling_public"`)
	assert.Contains(t, queryRecorder.Body.String(), `"task_status":"succeed"`)
	assert.NotContains(t, queryRecorder.Body.String(), "kling-private-1")
	assert.NotContains(t, queryRecorder.Body.String(), upstream.URL)
}

// TestMiniMaxSharedNativeProtocol 保护无供应商前缀的输入、渠道选择、任务归属和产物协议。
func TestMiniMaxSharedNativeProtocol(t *testing.T) {
	previousDB := model.DB
	previousSecret, previousAddress := common.CryptoSecret, system_setting.TaskPublicAddress
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate(&model.Task{}))
	model.DB = database
	common.CryptoSecret = "native-artifact-test-secret"
	system_setting.TaskPublicAddress = "https://media.example/gateway"
	t.Cleanup(func() {
		model.DB = previousDB
		common.CryptoSecret, system_setting.TaskPublicAddress = previousSecret, previousAddress
		sqlDB, closeErr := database.DB()
		require.NoError(t, closeErr)
		require.NoError(t, sqlDB.Close())
	})
	generation := pluginruntime.DefaultRegistry.Generation()
	require.NotNil(t, generation)
	candidates := generation.LookupEndpointCandidates(http.MethodPost, "/v2/video_generation", "MiniMax-H3")
	require.Len(t, candidates, 2)
	assert.Equal(t, "aihub", candidates[0].Plugin.Meta.Key)
	assert.Equal(t, "hailuo", candidates[1].Plugin.Meta.Key)

	for _, key := range []string{"aihub", "hailuo"} {
		t.Run(key, func(t *testing.T) {
			plugin, found := generation.Get(key)
			require.True(t, found)
			channel := model.Channel{Id: 12, Type: constant.ChannelTypeTaskPlugin, Status: common.ChannelStatusEnabled}
			channelSettings := dto.ChannelSettings{TaskPluginKey: key}
			if key == "aihub" {
				channelSettings.AIHubChannel = "h3-global"
			}
			channel.SetSetting(channelSettings)
			if key == "hailuo" {
				channel.Type = constant.ChannelTypeMiniMax
			}
			payload := `{"model":"MiniMax-H3","content":[{"type":"text","text":"a lake"}],"duration":4,"resolution":"768P","ratio":"16:9","watermark":false}`
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v2/video_generation", strings.NewReader(payload))
			c.Request.Header.Set("Content-Type", "application/json")
			middleware.PinTaskPluginEndpoint()(c)
			middleware.PrepareTaskPluginEndpoint()(c)
			require.False(t, c.IsAborted(), recorder.Body.String())
			require.Nil(t, middleware.SetupContextForSelectedChannel(c, &channel, "MiniMax-H3"))
			pinnedValue, exists := c.Get(pluginruntime.ContextKeyPinnedEndpoint)
			require.True(t, exists)
			assert.Equal(t, key, pinnedValue.(pluginruntime.PinnedEndpoint).Plugin.Meta.Key)
			assert.True(t, taskPluginRequestUsesNativeLifecycle(c))
			// 最终插件重新解码后仍保留原始报文及显式 false；不得转换成 OpenAI 视频输入。
			protocolValue, _ := c.Get(pluginruntime.ContextKeyProtocolRequest)
			protocolCtx := protocolValue.(pluginruntime.ProtocolRequestContext)
			decoded, decodeErr := plugin.Engine.CallPath(c.Request.Context(), "protocols", []string{"minimax_video", "decodeRequest"}, protocolCtx.JSValue())
			require.NoError(t, decodeErr)
			request := decoded.(map[string]any)["requestBody"].(map[string]any)
			originalBody := request["vendorBody"]
			if originalBody == nil {
				originalBody = request["metadata"]
			}
			metadata, marshalErr := common.Marshal(originalBody)
			require.NoError(t, marshalErr)
			assert.JSONEq(t, payload, string(metadata))

			task := &model.Task{TaskID: "task_" + key, UserId: 7, Platform: constant.TaskPlatform(key), Status: model.TaskStatusSuccess,
				Properties:  model.Properties{OriginModelName: "MiniMax-H3", UpstreamModelName: "MiniMax-H3"},
				PrivateData: model.TaskPrivateData{UpstreamTaskID: "private-1"},
				Data:        []byte(`{"task":{"id":"private-1","model":"MiniMax-H3","status":"succeeded","content":{"url":"https://video-product.cdn.minimax.io/video.mp4"},"usage":{"output_seconds":5}}}`)}
			require.NoError(t, database.Create(task).Error)
			// 创建响应只返回当前插件的 MiniMax 原生报文和公开任务 ID。
			presentTaskSubmission(c, &taskSubmissionOutcome{Task: &model.Task{TaskID: task.TaskID}, RelayInfo: &relaycommon.RelayInfo{}})
			assert.JSONEq(t, `{"task_id":"`+task.TaskID+`"}`, recorder.Body.String())

			router := gin.New()
			router.GET("/v2/query/video_generation/:task_id", func(c *gin.Context) {
				common.SetContextKey(c, constant.ContextKeyUserId, 7)
				c.Next()
			}, RetrieveMiniMaxVideoTask)
			recorder = httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "https://untrusted.example/v2/query/video_generation/"+task.TaskID, nil))
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
			var response struct {
				Task struct {
					ID      string `json:"id"`
					Status  string `json:"status"`
					Content struct {
						URL string `json:"url"`
					} `json:"content"`
					Usage struct {
						Seconds int `json:"output_seconds"`
					} `json:"usage"`
				} `json:"task"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
			assert.Equal(t, task.TaskID, response.Task.ID)
			assert.Equal(t, "succeeded", response.Task.Status)
			assert.Equal(t, 5, response.Task.Usage.Seconds)
			assert.Equal(t, "private, no-store", recorder.Header().Get("Cache-Control"))
			if key == "aihub" {
				assert.Contains(t, response.Task.Content.URL, system_setting.TaskPublicAddress+"/v1/tasks/"+task.TaskID+"/artifacts/video/content")
			} else {
				assert.Equal(t, "https://video-product.cdn.minimax.io/video.mp4", response.Task.Content.URL)
			}
			assert.NotContains(t, recorder.Body.String(), "private-1")
			// 同一地址只能查询当前用户的 MiniMax H3 任务。
			require.NoError(t, database.Model(task).Update("user_id", 8).Error)
			recorder = httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v2/query/video_generation/"+task.TaskID, nil))
			assert.Equal(t, http.StatusNotFound, recorder.Code)
		})
	}
}
