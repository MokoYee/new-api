package controller

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/ali"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func captureAliASRLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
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
	return &logBuffer
}

const asrTestKey = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const asrTestModel = "speech-local"

func setupAliASRTest(t *testing.T, upstream http.HandlerFunc) (string, <-chan struct{}) {
	t.Helper()
	setupVideoAssetResolveTestDB(t)
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Token{}, &model.Log{}, &model.UserSubscription{}))
	oldRedis, oldBatch, oldLogs, oldQuota := common.RedisEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled, common.QuotaPerUnit
	common.RedisEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled, common.QuotaPerUnit = false, false, true, 1_000_000
	t.Cleanup(func() {
		common.RedisEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled, common.QuotaPerUnit = oldRedis, oldBatch, oldLogs, oldQuota
	})
	withTieredBillingConfig(t, map[string]string{asrTestModel: billing_setting.BillingModeTieredExpr}, map[string]string{asrTestModel: `tier("asr", p * 1)`})
	require.NoError(t, model.DB.Create(&model.User{Id: 981, Username: "asr-user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 1_000_000, Group: "default", Setting: `{"billing_preference":"wallet_only"}`}).Error)
	require.NoError(t, model.DB.Create(&model.Token{Id: 982, UserId: 981, Key: asrTestKey, Name: "asr-key", Status: common.TokenStatusEnabled, RemainQuota: 1_000_000, ExpiredTime: -1, Group: "default"}).Error)
	provider := httptest.NewServer(upstream)
	t.Cleanup(provider.Close)
	priority := int64(1)
	require.NoError(t, model.DB.Create(&model.Channel{Id: 983, Type: constant.ChannelTypeAli, Name: "asr-channel", Key: "upstream-asr-key", Status: common.ChannelStatusEnabled, BaseURL: &provider.URL, Models: asrTestModel, Group: "default", Priority: &priority, ModelMapping: common.GetPointer(`{"speech-local":"qwen-audio-3.0-asr-flash-streaming"}`)}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{ChannelId: 983, Model: asrTestModel, Group: "default", Enabled: true, Priority: &priority}).Error)
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies(nil))
	done := make(chan struct{}, 8)
	engine.GET(ali.ASRPath, middleware.RequestId(), middleware.TokenAuth(), func(c *gin.Context) { defer func() { done <- struct{}{} }(); RelayAliASR(c) })
	gateway := httptest.NewServer(engine)
	t.Cleanup(gateway.Close)
	return "ws" + strings.TrimPrefix(gateway.URL, "http") + ali.ASRPath, done
}

func dialAliASRTest(t *testing.T, endpoint string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(endpoint, http.Header{"Authorization": {"Bearer sk-" + asrTestKey}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	return conn
}

func asrRunTaskBody(id string) []byte {
	return []byte(fmt.Sprintf(`{"header":{"action":"run-task","task_id":%q,"streaming":"duplex"},"payload":{"task_group":"audio","task":"asr","function":"recognition","model":"speech-local","parameters":{"format":"wav","sample_rate":16000,"semantic_punctuation_enabled":false,"max_sentence_silence":0},"input":{"context":[]}}}`, id))
}

func TestAliASRNativeSDKFlowPreservesFramesAndSettlesEachTaskOnce(t *testing.T) {
	// 覆盖中间结果、心跳和重复最终句，客户端仍应收到原始报文。
	payloads := []string{
		`{"output":{"sentence":{"text":"\u4f60","sentence_end":false,"sentence_id":1}},"usage":null}`,
		`{"output":{"sentence":{"text":"\u4f60\u597d\u3002","sentence_end":true,"sentence_id":1}},"usage":{"duration":3}}`,
		`{"output":{"sentence":{"text":"\u4f60\u597d\u3002","sentence_end":true,"sentence_id":1}},"usage":{"duration":3}}`,
		`{"output":{"sentence":{"text":"heartbeat","sentence_end":true,"heartbeat":true,"sentence_id":0}},"usage":null}`,
		`{"output":{"sentence":{"text":"OK!","sentence_end":true,"sentence_id":2}},"usage":{"duration":5}}`,
		`{"output":{"sentence":{"text":"\u4f60\u597d\u3002","sentence_end":true,"sentence_id":1}},"usage":{"duration":3}}`,
	}
	for _, subscription := range []bool{false, true} {
		t.Run(fmt.Sprintf("subscription=%t", subscription), func(t *testing.T) {
			logBuffer := captureAliASRLogs(t)
			var upstreamCalls atomic.Int32
			endpoint, done := setupAliASRTest(t, func(w http.ResponseWriter, r *http.Request) {
				upstreamCalls.Add(1)
				assert.Equal(t, ali.ASRPath, r.URL.Path)
				assert.Equal(t, "Bearer upstream-asr-key", r.Header.Get("Authorization"))
				u := websocket.Upgrader{}
				conn, err := u.Upgrade(w, r, nil)
				require.NoError(t, err)
				defer conn.Close()
				_, request, err := conn.ReadMessage()
				require.NoError(t, err)
				assert.Equal(t, ali.ASRStreamingModel, gjson.GetBytes(request, "payload.model").String())
				assert.Equal(t, "false", gjson.GetBytes(request, "payload.parameters.semantic_punctuation_enabled").Raw)
				assert.Equal(t, "0", gjson.GetBytes(request, "payload.parameters.max_sentence_silence").Raw)
				id := gjson.GetBytes(request, "header.task_id").String()
				require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"header":{"task_id":%q,"event":"task-started"},"payload":{}}`, id))))
				typ, audio, err := conn.ReadMessage()
				require.NoError(t, err)
				assert.Equal(t, websocket.BinaryMessage, typ)
				assert.Equal(t, []byte{0, 1, 2, 255}, audio)
				_, finish, err := conn.ReadMessage()
				require.NoError(t, err)
				assert.Equal(t, "finish-task", gjson.GetBytes(finish, "header.action").String())
				for _, payload := range payloads {
					require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"header":{"task_id":%q,"event":"result-generated"},"payload":%s}`, id, payload))))
				}
				require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"header":{"task_id":%q,"event":"task-finished"},"payload":{"usage":null}}`, id))))
			})
			if subscription {
				require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}))
				require.NoError(t, model.DB.Create(&model.SubscriptionPlan{Id: 984, Title: "asr-subscription", QuotaResetPeriod: model.SubscriptionResetNever}).Error)
				require.NoError(t, model.DB.Create(&model.UserSubscription{Id: 985, UserId: 981, PlanId: 984, AmountTotal: 1_000_000, Status: "active", StartTime: common.GetTimestamp(), EndTime: common.GetTimestamp() + 3600}).Error)
				require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", 981).Update("setting", `{"billing_preference":"subscription_only"}`).Error)
				t.Cleanup(func() { model.InvalidateSubscriptionPlanCache(984) })
			}
			client := dialAliASRTest(t, endpoint)
			for range 2 {
				id := uuid.NewString()
				require.NoError(t, client.WriteMessage(websocket.TextMessage, asrRunTaskBody(id)))
				_, started, err := client.ReadMessage()
				require.NoError(t, err)
				require.Equal(t, "task-started", gjson.GetBytes(started, "header.event").String(), string(started))
				require.NoError(t, client.WriteMessage(websocket.BinaryMessage, []byte{0, 1, 2, 255}))
				require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"header":{"action":"finish-task","task_id":%q,"streaming":"duplex"},"payload":{"input":{}}}`, id))))
				for _, payload := range payloads {
					_, result, err := client.ReadMessage()
					require.NoError(t, err)
					assert.Equal(t, fmt.Sprintf(`{"header":{"task_id":%q,"event":"result-generated"},"payload":%s}`, id, payload), string(result))
				}
				_, finished, err := client.ReadMessage()
				require.NoError(t, err)
				assert.Equal(t, "task-finished", gjson.GetBytes(finished, "header.event").String())
			}
			require.NoError(t, client.Close())
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("ASR gateway did not stop")
			}
			assert.EqualValues(t, 2, upstreamCalls.Load())
			logOutput := logBuffer.String()
			assert.Equal(t, 2, strings.Count(logOutput, "ali_asr_task_summary "))
			assert.Equal(t, 2, strings.Count(logOutput, `end_reason="completed" duration_seconds=5 usage_reported=true final_sentences=2 final_characters=6`))
			assert.NotContains(t, logOutput, "\u4f60\u597d\u3002")
			assert.NotContains(t, logOutput, "OK!")
			assert.NotContains(t, logOutput, asrTestKey)
			assert.NotContains(t, logOutput, "upstream-asr-key")
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
			require.Len(t, logs, 2)
			assert.NotEmpty(t, logs[0].RequestId)
			assert.NotEqual(t, logs[0].RequestId, logs[1].RequestId)
			for _, entry := range logs {
				assert.Equal(t, 83, entry.Quota)
				assert.Equal(t, 83, entry.PromptTokens)
				assert.Contains(t, entry.Content, "5 seconds")
			}
			var user model.User
			require.NoError(t, model.DB.First(&user, 981).Error)
			if subscription {
				assert.Equal(t, 1_000_000, user.Quota)
				var sub model.UserSubscription
				require.NoError(t, model.DB.First(&sub, 985).Error)
				assert.EqualValues(t, 166, sub.AmountUsed)
				var reservations []model.SubscriptionPreConsumeRecord
				require.NoError(t, model.DB.Find(&reservations).Error)
				assert.Len(t, reservations, 2)
			} else {
				assert.Equal(t, 1_000_000-166, user.Quota)
			}
			assert.Equal(t, 166, user.UsedQuota)
			var token model.Token
			require.NoError(t, model.DB.First(&token, 982).Error)
			assert.Equal(t, 1_000_000-166, token.RemainQuota)
			assert.Equal(t, 166, token.UsedQuota)
		})
	}
}

func TestAliASRRejectsModelRestrictionBeforeUpstream(t *testing.T) {
	logBuffer := captureAliASRLogs(t)
	var calls atomic.Int32
	endpoint, done := setupAliASRTest(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(500) })
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", 982).Updates(map[string]any{"model_limits_enabled": true, "model_limits": "another-model"}).Error)
	client := dialAliASRTest(t, endpoint)
	require.NoError(t, client.WriteMessage(websocket.TextMessage, asrRunTaskBody(uuid.NewString())))
	_, body, err := client.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, "AccessDenied", gjson.GetBytes(body, "header.error_code").String())
	assert.Zero(t, calls.Load())
	waitAliASRStopped(t, done)
	assert.Equal(t, 1, strings.Count(logBuffer.String(), "ali_asr_task_summary "))
	assert.Contains(t, logBuffer.String(), `end_reason="access_denied"`)
}

func TestAliASRRejectsUnauthorizedHandshake(t *testing.T) {
	endpoint, _ := setupAliASRTest(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected upstream call") })
	for _, tc := range []struct {
		name    string
		headers http.Header
		status  int
	}{
		{name: "anonymous", status: http.StatusUnauthorized},
		{name: "cross origin", headers: http.Header{"Authorization": {"Bearer sk-" + asrTestKey}, "Origin": {"https://untrusted.example"}}, status: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, response, err := websocket.DefaultDialer.Dial(endpoint, tc.headers)
			require.Error(t, err)
			require.NotNil(t, response)
			defer response.Body.Close()
			assert.Equal(t, tc.status, response.StatusCode)
		})
	}
}

func TestAliASRDurationConversionRejectsOverflow(t *testing.T) {
	_, err := service.ASRDurationUsage(-1)
	require.Error(t, err)
	_, err = service.ASRDurationUsage(1 << 62)
	require.Error(t, err)
	usage, err := service.ASRDurationUsage(60)
	require.NoError(t, err)
	assert.Equal(t, 1000, usage.PromptTokens)
}

func waitAliASRStopped(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ASR connection did not close")
	}
}

func TestAliASRFailureAndDisconnectAccounting(t *testing.T) {
	for _, tc := range []struct {
		name          string
		wallet        int
		token         int
		duration      int
		upstreamFails bool
		wrongTaskID   bool
		expires       bool
		charge        int
		endReason     string
		reportedZero  bool
	}{
		{name: "upstream failure refunds reservation", wallet: 1_000_000, token: 1_000_000, upstreamFails: true, endReason: "upstream_failed"},
		{name: "upstream failure with reported zero usage", wallet: 1_000_000, token: 1_000_000, upstreamFails: true, reportedZero: true, endReason: "upstream_failed"},
		{name: "client disconnect settles known duration", wallet: 1_000_000, token: 1_000_000, duration: 5, charge: 83, endReason: "client_disconnected"},
		{name: "wallet exhausted stops upstream", wallet: 1500, token: 1_000_000, duration: 61, charge: 1017, endReason: "quota_reservation_failed"},
		{name: "token exhausted rolls back wallet reserve", wallet: 1_000_000, token: 1500, duration: 61, charge: 1017, endReason: "quota_reservation_failed"},
		{name: "wrong task ID closes upstream and refunds", wallet: 1_000_000, token: 1_000_000, wrongTaskID: true, endReason: "stream_error"},
		{name: "expiry closes active stream and refunds", wallet: 1_000_000, token: 1_000_000, expires: true, endReason: "token_expired"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logBuffer := captureAliASRLogs(t)
			upstreamClosed := make(chan struct{})
			endpoint, done := setupAliASRTest(t, func(w http.ResponseWriter, r *http.Request) {
				defer close(upstreamClosed)
				u := websocket.Upgrader{}
				conn, err := u.Upgrade(w, r, nil)
				if !assert.NoError(t, err) {
					return
				}
				defer conn.Close()
				assert.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
				_, body, err := conn.ReadMessage()
				if !assert.NoError(t, err) {
					return
				}
				id := gjson.GetBytes(body, "header.task_id").String()
				assert.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"header":{"task_id":%q,"event":"task-started"},"payload":{}}`, id))))
				if tc.upstreamFails {
					usage := "null"
					if tc.reportedZero {
						usage = `{"duration":0}`
					}
					assert.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"header":{"task_id":%q,"event":"task-failed","error_code":"InvalidParameter","error_message":"unsupported audio"},"payload":{"usage":%s}}`, id, usage))))
				} else if tc.duration > 0 {
					assert.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"header":{"task_id":%q,"event":"result-generated"},"payload":{"usage":{"duration":%d}}}`, id, tc.duration))))
				}
				_, _, err = conn.ReadMessage()
				assert.Error(t, err)
				if netErr, ok := err.(interface{ Timeout() bool }); ok {
					assert.False(t, netErr.Timeout(), "gateway should close upstream without waiting for the read timeout")
				}
			})
			require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", 981).Update("quota", tc.wallet).Error)
			require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", 982).Update("remain_quota", tc.token).Error)
			if tc.expires {
				require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", 982).Update("expired_time", common.GetTimestamp()+1).Error)
			}
			client := dialAliASRTest(t, endpoint)
			require.NoError(t, client.WriteMessage(websocket.TextMessage, asrRunTaskBody(uuid.NewString())))
			_, body, err := client.ReadMessage()
			require.NoError(t, err)
			require.Equal(t, "task-started", gjson.GetBytes(body, "header.event").String(), string(body))
			if tc.wrongTaskID {
				require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"header":{"action":"finish-task","task_id":%q}}`, uuid.NewString()))))
			}
			_, body, err = client.ReadMessage()
			require.NoError(t, err)
			switch {
			case tc.expires:
				assert.Equal(t, "AccessDenied", gjson.GetBytes(body, "header.error_code").String())
			case tc.wrongTaskID:
				assert.Equal(t, "task-failed", gjson.GetBytes(body, "header.event").String())
			case tc.upstreamFails:
				assert.Equal(t, "task-failed", gjson.GetBytes(body, "header.event").String())
				assert.Equal(t, "InvalidParameter", gjson.GetBytes(body, "header.error_code").String())
				assert.Equal(t, "unsupported audio", gjson.GetBytes(body, "header.error_message").String())
			case tc.duration > 60:
				assert.Equal(t, "QuotaExhausted", gjson.GetBytes(body, "header.error_code").String())
			default:
				assert.Equal(t, "result-generated", gjson.GetBytes(body, "header.event").String())
			}
			require.NoError(t, client.Close())
			waitAliASRStopped(t, done)
			waitAliASRStopped(t, upstreamClosed)
			// 请求失败的预扣退款在现有计费服务中异步执行，必须等到账本恢复再销毁数据库。
			require.EventuallyWithT(t, func(c *assert.CollectT) {
				var user model.User
				var token model.Token
				assert.NoError(c, model.DB.First(&user, 981).Error)
				assert.NoError(c, model.DB.First(&token, 982).Error)
				assert.Equal(c, tc.wallet-tc.charge, user.Quota)
				assert.Equal(c, tc.charge, user.UsedQuota)
				assert.Equal(c, tc.token-tc.charge, token.RemainQuota)
				assert.Equal(c, tc.charge, token.UsedQuota)
			}, 3*time.Second, 10*time.Millisecond)
			logOutput := logBuffer.String()
			assert.Equal(t, 1, strings.Count(logOutput, "ali_asr_task_summary "))
			assert.Contains(t, logOutput, fmt.Sprintf("end_reason=%q duration_seconds=%d usage_reported=%t", tc.endReason, tc.duration, tc.duration > 0 || tc.reportedZero))
			if tc.upstreamFails {
				assert.Contains(t, logOutput, `upstream_error_code="InvalidParameter"`)
				assert.NotContains(t, logOutput, "unsupported audio")
			}
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
			if tc.charge == 0 {
				assert.Empty(t, logs)
			} else {
				require.Len(t, logs, 1)
				assert.Equal(t, tc.charge, logs[0].Quota)
			}
		})
	}
}

func TestAliASRRevalidatesTokenOnReusedConnection(t *testing.T) {
	for _, tc := range []struct {
		name         string
		update       map[string]any
		limitTotal   bool
		limitSuccess bool
		redis        bool
	}{
		{name: "disabled", update: map[string]any{"status": common.TokenStatusDisabled}},
		{name: "expired", update: map[string]any{"expired_time": common.GetTimestamp() - 1}},
		{name: "model permission removed", update: map[string]any{"model_limits_enabled": true, "model_limits": "another-model"}},
		{name: "memory total rate limit", limitTotal: true},
		{name: "memory success rate limit", limitSuccess: true},
		{name: "redis total rate limit", limitTotal: true, redis: true},
		{name: "redis success rate limit", limitSuccess: true, redis: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			endpoint, done := setupAliASRTest(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				u := websocket.Upgrader{}
				conn, err := u.Upgrade(w, r, nil)
				if !assert.NoError(t, err) {
					return
				}
				defer conn.Close()
				_, body, err := conn.ReadMessage()
				if !assert.NoError(t, err) {
					return
				}
				id := gjson.GetBytes(body, "header.task_id").String()
				assert.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"header":{"task_id":%q,"event":"task-started"},"payload":{}}`, id))))
				_, _, err = conn.ReadMessage()
				if !assert.NoError(t, err) {
					return
				}
				assert.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"header":{"task_id":%q,"event":"task-finished"},"payload":{"usage":{"duration":5}}}`, id))))
			})
			if tc.limitTotal || tc.limitSuccess {
				oldEnabled, oldTotal, oldSuccess, oldDuration := setting.ModelRequestRateLimitEnabled, setting.ModelRequestRateLimitCount, setting.ModelRequestRateLimitSuccessCount, setting.ModelRequestRateLimitDurationMinutes
				oldGroups := setting.ModelRequestRateLimitGroup2JSONString()
				require.NoError(t, setting.UpdateModelRequestRateLimitGroupByJSONString(`{}`))
				setting.ModelRequestRateLimitEnabled, setting.ModelRequestRateLimitDurationMinutes = true, 1
				setting.ModelRequestRateLimitCount, setting.ModelRequestRateLimitSuccessCount = 0, 0
				if tc.limitTotal {
					setting.ModelRequestRateLimitCount = 1
				}
				if tc.limitSuccess {
					setting.ModelRequestRateLimitSuccessCount = 1
				}
				t.Cleanup(func() {
					setting.ModelRequestRateLimitEnabled, setting.ModelRequestRateLimitCount, setting.ModelRequestRateLimitSuccessCount, setting.ModelRequestRateLimitDurationMinutes = oldEnabled, oldTotal, oldSuccess, oldDuration
					require.NoError(t, setting.UpdateModelRequestRateLimitGroupByJSONString(oldGroups))
				})
				if tc.redis {
					server := miniredis.RunT(t)
					client := redis.NewClient(&redis.Options{Addr: server.Addr()})
					oldRDB := common.RDB
					common.RDB, common.RedisEnabled = client, true
					t.Cleanup(func() { common.RDB, common.RedisEnabled = oldRDB, false; _ = client.Close() })
				}
			}
			client := dialAliASRTest(t, endpoint)
			id := uuid.NewString()
			require.NoError(t, client.WriteMessage(websocket.TextMessage, asrRunTaskBody(id)))
			_, body, err := client.ReadMessage()
			require.NoError(t, err)
			require.Equal(t, "task-started", gjson.GetBytes(body, "header.event").String())
			require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf(`{"header":{"action":"finish-task","task_id":%q},"payload":{"input":{}}}`, id))))
			_, body, err = client.ReadMessage()
			require.NoError(t, err)
			require.Equal(t, "task-finished", gjson.GetBytes(body, "header.event").String())
			if tc.update != nil {
				require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", 982).Updates(tc.update).Error)
			}
			require.NoError(t, client.WriteMessage(websocket.TextMessage, asrRunTaskBody(uuid.NewString())))
			_, body, err = client.ReadMessage()
			require.NoError(t, err)
			expectedCode := "AccessDenied"
			if tc.limitTotal || tc.limitSuccess {
				expectedCode = "Throttling"
			}
			assert.Equal(t, expectedCode, gjson.GetBytes(body, "header.error_code").String())
			waitAliASRStopped(t, done)
			assert.EqualValues(t, 1, calls.Load())
		})
	}
}
