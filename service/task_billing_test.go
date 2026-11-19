package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMain(m *testing.M) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		panic("failed to open test db: " + err.Error())
	}
	sqlDB, err := db.DB()
	if err != nil {
		panic("failed to get sql.DB: " + err.Error())
	}
	sqlDB.SetMaxOpenConns(1)

	model.DB = db
	model.LOG_DB = db

	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled = false
	common.BatchUpdateEnabled = false
	common.LogConsumeEnabled = true
	if err := i18n.Init(); err != nil {
		panic("failed to load locales: " + err.Error())
	}

	if err := db.AutoMigrate(
		&model.Task{},
		&model.User{},
		&model.Token{},
		&model.Log{},
		&model.Channel{},
		&model.Midjourney{},
		&model.TopUp{},
		&model.UserSubscription{},
		&model.UsageDailyStats{},
		&model.UsageSummaryRun{},
		&model.SeedanceTaskLog{},
		&model.SystemTask{},
		&model.SystemTaskLock{},
	); err != nil {
		panic("failed to migrate: " + err.Error())
	}

	os.Exit(m.Run())
}

// ---------------------------------------------------------------------------
// Seed helpers
// ---------------------------------------------------------------------------

func truncate(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		model.DB.Exec("DELETE FROM tasks")
		model.DB.Exec("DELETE FROM users")
		model.DB.Exec("DELETE FROM tokens")
		model.DB.Exec("DELETE FROM logs")
		model.DB.Exec("DELETE FROM channels")
		model.DB.Exec("DELETE FROM midjourneys")
		model.DB.Exec("DELETE FROM top_ups")
		model.DB.Exec("DELETE FROM user_subscriptions")
		model.DB.Exec("DELETE FROM system_task_locks")
		model.DB.Exec("DELETE FROM system_tasks")
	})
}

func seedUser(t *testing.T, id int, quota int) {
	t.Helper()
	user := &model.User{Id: id, Username: "test_user", Quota: quota, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(user).Error)
}

func seedToken(t *testing.T, id int, userId int, key string, remainQuota int) {
	t.Helper()
	token := &model.Token{
		Id:          id,
		UserId:      userId,
		Key:         key,
		Name:        "test_token",
		Status:      common.TokenStatusEnabled,
		RemainQuota: remainQuota,
		UsedQuota:   0,
	}
	require.NoError(t, model.DB.Create(token).Error)
}

func seedSubscription(t *testing.T, id int, userId int, amountTotal int64, amountUsed int64) {
	t.Helper()
	sub := &model.UserSubscription{
		Id:          id,
		UserId:      userId,
		AmountTotal: amountTotal,
		AmountUsed:  amountUsed,
		Status:      "active",
		StartTime:   time.Now().Unix(),
		EndTime:     time.Now().Add(30 * 24 * time.Hour).Unix(),
	}
	require.NoError(t, model.DB.Create(sub).Error)
}

func seedChannel(t *testing.T, id int) {
	t.Helper()
	ch := &model.Channel{Id: id, Name: "test_channel", Key: "sk-test", Status: common.ChannelStatusEnabled}
	require.NoError(t, model.DB.Create(ch).Error)
}

func seedChargedAccounting(t *testing.T, userID, channelID, tokenID, quota, requestCount int) {
	t.Helper()
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", userID).Updates(map[string]any{
		"used_quota":    quota,
		"request_count": requestCount,
	}).Error)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channelID).
		Update("used_quota", quota).Error)
	if tokenID > 0 {
		require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", tokenID).
			Update("used_quota", quota).Error)
	}
}

func makeTask(userId, channelId, quota, tokenId int, billingSource string, subscriptionId int) *model.Task {
	return &model.Task{
		TaskID:    "task_" + time.Now().Format("150405.000"),
		UserId:    userId,
		ChannelId: channelId,
		Quota:     quota,
		Status:    model.TaskStatus(model.TaskStatusInProgress),
		Group:     "default",
		Data:      json.RawMessage(`{}`),
		CreatedAt: time.Now().Unix(),
		UpdatedAt: time.Now().Unix(),
		Properties: model.Properties{
			OriginModelName: "test-model",
		},
		PrivateData: model.TaskPrivateData{
			BillingSource:  billingSource,
			SubscriptionId: subscriptionId,
			TokenId:        tokenId,
			BillingContext: &model.TaskBillingContext{
				ModelPrice:      0.02,
				GroupRatio:      1.0,
				OriginModelName: "test-model",
			},
		},
	}
}

func TestPriceDataOtherRatiosFilterAndSnapshot(t *testing.T) {
	priceData := types.PriceData{}

	priceData.AddOtherRatio("zero", 0)
	priceData.AddOtherRatio("negative", -0.5)
	priceData.AddOtherRatio("nan", math.NaN())
	priceData.AddOtherRatio("inf", math.Inf(1))
	priceData.AddOtherRatio("one", 1)
	priceData.AddOtherRatio("positive", 2.5)

	ratios := priceData.OtherRatios()
	require.Len(t, ratios, 2)
	assert.Equal(t, 1.0, ratios["one"])
	assert.Equal(t, 2.5, ratios["positive"])
	assert.True(t, priceData.HasOtherRatio("one"))
	assert.False(t, priceData.HasOtherRatio("zero"))

	ratios["positive"] = 99
	ratios["new"] = 3
	nextSnapshot := priceData.OtherRatios()
	assert.Equal(t, 2.5, nextSnapshot["positive"])
	assert.NotContains(t, nextSnapshot, "new")
}

func TestPriceDataReplaceAndApplyOtherRatios(t *testing.T) {
	priceData := types.PriceData{}

	replaced := priceData.ReplaceOtherRatios(map[string]float64{
		"zero":     0,
		"negative": -3,
		"nan":      math.NaN(),
		"inf":      math.Inf(1),
		"one":      1,
		"duration": 2,
		"size":     1.5,
	})

	require.True(t, replaced)
	assert.Equal(t, 3.0, priceData.OtherRatioMultiplier())
	assert.Equal(t, 30.0, priceData.ApplyOtherRatiosToFloat(10))
	assert.Equal(t, 10.0, priceData.RemoveOtherRatiosFromFloat(30))
	assert.True(t, decimal.NewFromInt(30).Equal(priceData.ApplyOtherRatiosToDecimal(decimal.NewFromInt(10))))

	replaced = priceData.ReplaceOtherRatios(map[string]float64{
		"zero": 0,
		"nan":  math.NaN(),
	})

	require.False(t, replaced)
	assert.Nil(t, priceData.OtherRatios())
	assert.Equal(t, 1.0, priceData.OtherRatioMultiplier())
}

func TestTaskBillingOtherFiltersHistoricalOtherRatios(t *testing.T) {
	task := makeTask(1, 1, 100, 0, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.OtherRatios = map[string]float64{
		"seconds":  2,
		"identity": 1,
		"zero":     0,
		"negative": -1,
		"nan":      math.NaN(),
		"inf":      math.Inf(1),
	}

	other := taskBillingOther(task).Snapshot()

	assert.Equal(t, 2.0, other["seconds"])
	assert.Equal(t, 1.0, other["identity"])
	assert.NotContains(t, other, "zero")
	assert.NotContains(t, other, "negative")
	assert.NotContains(t, other, "nan")
	assert.NotContains(t, other, "inf")
	assert.NotContains(t, other, "billing_mode")
	assert.NotContains(t, other, "expr_b64")
	assert.NotContains(t, other, "matched_tier")
	assert.NotContains(t, other, "usage_facts")
}

func TestTaskBillingOtherIncludesTieredSnapshotAndKeepsUsageFactsNested(t *testing.T) {
	task := makeTask(1, 1, 100, 0, BillingSourceWallet, 0)
	expression := `tier("720P", u("seconds") * 5)`
	task.PrivateData.BillingContext.TieredSnapshot = &billingexpr.BillingSnapshot{
		ExprString:    expression,
		EstimatedTier: "720P",
		UsageFacts: map[string]any{
			"resolution": "720P",
			"seconds":    5,
		},
	}

	other := taskBillingOther(task).Snapshot()

	assert.Equal(t, "tiered_expr", other["billing_mode"])
	assert.Equal(t, base64.StdEncoding.EncodeToString([]byte(expression)), other["expr_b64"])
	assert.Equal(t, "720P", other["matched_tier"])
	facts, ok := other["usage_facts"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, map[string]any{
		"resolution": "720P",
		"seconds":    5,
	}, facts)
	assert.NotContains(t, other, "resolution")
	assert.NotContains(t, other, "seconds")
}

func TestTaskBillingOtherOmitsEmptyUsageFacts(t *testing.T) {
	task := makeTask(1, 1, 100, 0, BillingSourceWallet, 0)
	expression := `tier("base", 1)`
	task.PrivateData.BillingContext.TieredSnapshot = &billingexpr.BillingSnapshot{
		ExprString:    expression,
		EstimatedTier: "base",
		UsageFacts:    map[string]any{},
	}

	other := taskBillingOther(task).Snapshot()

	assert.Equal(t, "tiered_expr", other["billing_mode"])
	assert.Equal(t, base64.StdEncoding.EncodeToString([]byte(expression)), other["expr_b64"])
	assert.Equal(t, "base", other["matched_tier"])
	assert.NotContains(t, other, "usage_facts")
}

func callLogTaskConsumption(t *testing.T, info *relaycommon.RelayInfo, task *model.Task) *model.Log {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	ctx.Set("token_name", "test_token")
	LogTaskConsumption(ctx, info, task)
	log := getLastLog(t)
	require.NotNil(t, log)
	return log
}

func TestLogTaskConsumptionIncludesTieredSnapshotUsageFacts(t *testing.T) {
	truncate(t)
	const userID, channelID = 40, 40
	seedUser(t, userID, 10_000)
	seedChannel(t, channelID)

	expression := `tier("720P", u("seconds") * 5)`
	task := makeTask(userID, channelID, 100, 0, BillingSourceWallet, 0)
	info := &relaycommon.RelayInfo{
		UserId:          userID,
		TokenId:         0,
		OriginModelName: "wan2.5-i2v-preview",
		UsingGroup:      "default",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: channelID},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{Action: "GENERATE"},
		PriceData: types.PriceData{
			ModelPrice:     0.02,
			Quota:          100,
			GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1},
		},
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			ExprString:    expression,
			EstimatedTier: "720P",
			UsageFacts: map[string]any{
				"resolution": "720P",
				"seconds":    5,
			},
		},
	}

	log := callLogTaskConsumption(t, info, task)

	var other map[string]any
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
	assert.Equal(t, "tiered_expr", other["billing_mode"])
	assert.Equal(t, base64.StdEncoding.EncodeToString([]byte(expression)), other["expr_b64"])
	assert.Equal(t, "720P", other["matched_tier"])
	facts, ok := other["usage_facts"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "720P", facts["resolution"])
	assert.Equal(t, float64(5), facts["seconds"])
	assert.NotContains(t, other, "resolution")
	assert.NotContains(t, other, "seconds")
	assert.Contains(t, log.Content, "Billing parameters: ")
	assert.Contains(t, log.Content, "resolution: 720P")
	assert.Contains(t, log.Content, "seconds: 5")
}

func TestLogTaskConsumptionWithoutSnapshotKeepsRatioMode(t *testing.T) {
	truncate(t)
	const userID, channelID = 41, 41
	seedUser(t, userID, 10_000)
	seedChannel(t, channelID)

	priceData := types.PriceData{
		ModelPrice:     0.02,
		Quota:          100,
		GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1},
	}
	priceData.AddOtherRatio("size", 2)
	task := makeTask(userID, channelID, 100, 0, BillingSourceWallet, 0)
	info := &relaycommon.RelayInfo{
		UserId:          userID,
		TokenId:         0,
		OriginModelName: "test-model",
		UsingGroup:      "default",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: channelID},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{Action: "GENERATE"},
		PriceData:       priceData,
	}

	log := callLogTaskConsumption(t, info, task)

	var other map[string]any
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
	assert.Equal(t, true, other["is_task"])
	assert.Equal(t, "/v1/videos", other["request_path"])
	assert.NotContains(t, other, "billing_mode")
	assert.NotContains(t, other, "expr_b64")
	assert.NotContains(t, other, "matched_tier")
	assert.NotContains(t, other, "usage_facts")
	assert.Equal(t, "Action GENERATE, Billing parameters: size: 2.00", log.Content)
	// The web console renders content_parts in the viewer's language; content
	// keeps the English text.
	assert.Equal(t, []any{
		map[string]any{"key": "Action {{action}}", "params": map[string]any{"action": "GENERATE"}},
		map[string]any{"key": "Billing parameters: {{params}}", "params": map[string]any{"params": "size: 2.00"}},
	}, other["content_parts"])
}

// Task logs distinguish jobs the client polls from requests whose HTTP call
// returned the deliverable itself, and flag results the gateway did not keep.
func TestLogTaskConsumptionMarksInlineResultsAndDiscardedArtifacts(t *testing.T) {
	for _, tc := range []struct {
		name               string
		status             model.TaskStatus
		discarded          bool
		pinnedProtocol     string
		wantSync, wantKept bool
	}{
		{"asynchronous job", model.TaskStatusNotStart, false, "", false, true},
		{"immediate result on a discarding route", model.TaskStatusSuccess, true, "", true, false},
		{"openai image request waits for an asynchronous upstream task", model.TaskStatusNotStart, false, jsplugin.ProtocolOpenAIImage, true, true},
		{"immediate failure", model.TaskStatusFailure, false, "", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			const userID, channelID = 43, 43
			seedUser(t, userID, 10_000)
			seedChannel(t, channelID)
			task := makeTask(userID, channelID, 100, 0, BillingSourceWallet, 0)
			task.Status = tc.status
			task.PrivateData.ResultDiscarded = tc.discarded
			info := &relaycommon.RelayInfo{
				UserId: userID, OriginModelName: "qwen-image-plus", UsingGroup: "default",
				ChannelMeta:   &relaycommon.ChannelMeta{ChannelId: channelID},
				TaskRelayInfo: &relaycommon.TaskRelayInfo{Action: "text_to_image"},
				PriceData:     types.PriceData{ModelPrice: 0.03, Quota: 100, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
			}
			gin.SetMode(gin.TestMode)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
			ctx.Set("token_name", "test_token")
			if tc.pinnedProtocol != "" {
				ctx.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{Protocol: tc.pinnedProtocol})
			}
			LogTaskConsumption(ctx, info, task)
			log := getLastLog(t)
			require.NotNil(t, log)
			var other map[string]any
			require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
			assert.Equal(t, true, other["is_task"])
			if tc.wantSync {
				assert.Equal(t, true, other["task_sync"])
			} else {
				assert.NotContains(t, other, "task_sync")
			}
			if tc.wantKept {
				assert.NotContains(t, other, "result_discarded")
			} else {
				assert.Equal(t, true, other["result_discarded"])
			}
		})
	}
}

func TestTaskBillingOtherSeparatesPluginAndRootDiagnostics(t *testing.T) {
	task := makeTask(1, 1, 100, 0, BillingSourceWallet, 0)
	task.TaskID = "task_public"
	task.PrivateData.UpstreamTaskID = "upstream-private"
	task.PrivateData.NodeName = "node-a"
	task.PrivateData.Execution = &model.TaskExecutionSnapshot{
		TaskPlugin: &model.TaskPluginSnapshot{
			Key:     "document-parser",
			Name:    "Document Parser",
			Version: "1.2.3",
			Author: &model.TaskPluginAuthorSnapshot{
				Name: "Community Author",
				URL:  "https://plugins.example/author",
			},
			APIVersion: 1,
			Generation: 42,
		},
	}

	other := taskBillingOther(task).Snapshot()

	assert.Equal(t, "task_public", other["task_id"])
	adminInfo, ok := other["admin_info"].(map[string]any)
	require.True(t, ok)
	pluginInfo, ok := adminInfo["task_plugin"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "document-parser", pluginInfo["key"])
	assert.Equal(t, "1.2.3", pluginInfo["version"])
	assert.Equal(t, map[string]any{
		"name": "Community Author",
		"url":  "https://plugins.example/author",
	}, pluginInfo["author"])

	rootInfo, ok := other["root_info"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "upstream-private", rootInfo["upstream_task_id"])
	assert.Equal(t, "node-a", rootInfo["node_name"])
	runtimeInfo, ok := rootInfo["task_plugin"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, uint64(42), runtimeInfo["generation"])
	assert.NotContains(t, runtimeInfo, "author")
}

func TestTaskBillingContextPriceDataFiltersMultiplier(t *testing.T) {
	priceData := taskBillingContextPriceData(&model.TaskBillingContext{
		OtherRatios: map[string]float64{
			"seconds":  2,
			"size":     3,
			"identity": 1,
			"zero":     0,
			"negative": -1,
			"nan":      math.NaN(),
			"inf":      math.Inf(1),
		},
	})

	require.NotNil(t, priceData)
	assert.Equal(t, 6.0, priceData.OtherRatioMultiplier())
	assert.Equal(t, map[string]float64{
		"seconds":  2,
		"size":     3,
		"identity": 1,
	}, priceData.OtherRatios())
}

func TestRecalculateVVDanceTaskUsesSnapshotAndAddsRequestDetails(t *testing.T) {
	truncate(t)
	const userID, tokenID, channelID = 41, 41, 41
	seedUser(t, userID, 10000)
	seedToken(t, tokenID, userID, "sk-vvdance-snapshot", 10000)
	seedChannel(t, channelID)

	inputHasVideo := true
	task := makeTask(userID, channelID, 1000, tokenID, BillingSourceWallet, 0)
	task.Platform = constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeVVDance))
	task.PrivateData.BillingContext.ModelRatio = 2
	task.PrivateData.BillingContext.GroupRatio = 0.5
	task.PrivateData.BillingContext.OtherRatios = map[string]float64{"vvdance_tier": 0.5}
	task.PrivateData.BillingContext.Resolution = "1080p"
	task.PrivateData.BillingContext.Duration = 4
	task.PrivateData.BillingContext.InputHasVideo = &inputHasVideo
	require.NoError(t, model.DB.Create(task).Error)

	RecalculateTaskQuotaByTokens(context.Background(), task, 1000)

	assert.Equal(t, 500, task.Quota)
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Contains(t, log.Content, "tokens=1000, modelRatio=2.00, groupRatio=0.50, otherMultiplier=0.5000")
	assert.Contains(t, log.Content, "\n分辨率 1080p，输入包含视频，时长 4s")
}

func TestVideoTaskBillingDetailsUsesExplicitVideoInputLabels(t *testing.T) {
	withVideo := true
	withoutVideo := false
	testCases := []struct {
		name          string
		inputHasVideo *bool
		expected      string
	}{
		{name: "with video", inputHasVideo: &withVideo, expected: "分辨率 720p，输入包含视频，时长 15s"},
		{name: "without video", inputHasVideo: &withoutVideo, expected: "分辨率 720p，输入不包含视频，时长 15s"},
		{name: "not recorded", expected: "分辨率 720p，视频输入未记录，时长 15s"},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			actual := videoTaskBillingDetails(&model.TaskBillingContext{
				Resolution:    "720p",
				Duration:      15,
				InputHasVideo: testCase.inputHasVideo,
			})
			assert.Equal(t, testCase.expected, actual)
		})
	}
}

// ---------------------------------------------------------------------------
// Read-back helpers
// ---------------------------------------------------------------------------

func getUserQuota(t *testing.T, id int) int {
	t.Helper()
	var user model.User
	require.NoError(t, model.DB.Select("quota").Where("id = ?", id).First(&user).Error)
	return user.Quota
}

func getUserUsageAccounting(t *testing.T, id int) (int, int) {
	t.Helper()
	var user model.User
	require.NoError(t, model.DB.Select("used_quota", "request_count").Where("id = ?", id).First(&user).Error)
	return user.UsedQuota, user.RequestCount
}

func getChannelUsedQuota(t *testing.T, id int) int64 {
	t.Helper()
	var channel model.Channel
	require.NoError(t, model.DB.Select("used_quota").Where("id = ?", id).First(&channel).Error)
	return channel.UsedQuota
}

func getTokenRemainQuota(t *testing.T, id int) int {
	t.Helper()
	var token model.Token
	require.NoError(t, model.DB.Select("remain_quota").Where("id = ?", id).First(&token).Error)
	return token.RemainQuota
}

func getTokenUsedQuota(t *testing.T, id int) int {
	t.Helper()
	var token model.Token
	require.NoError(t, model.DB.Select("used_quota").Where("id = ?", id).First(&token).Error)
	return token.UsedQuota
}

func getSubscriptionUsed(t *testing.T, id int) int64 {
	t.Helper()
	var sub model.UserSubscription
	require.NoError(t, model.DB.Select("amount_used").Where("id = ?", id).First(&sub).Error)
	return sub.AmountUsed
}

func getTaskQuota(t *testing.T, id int64) int {
	t.Helper()
	var task model.Task
	require.NoError(t, model.DB.Select("quota").Where("id = ?", id).First(&task).Error)
	return task.Quota
}

func getMidjourneyTask(t *testing.T, id int) model.Midjourney {
	t.Helper()
	var task model.Midjourney
	require.NoError(t, model.DB.First(&task, id).Error)
	return task
}

func getLastLog(t *testing.T) *model.Log {
	t.Helper()
	var log model.Log
	err := model.LOG_DB.Order("id desc").First(&log).Error
	if err != nil {
		return nil
	}
	return &log
}

func countLogs(t *testing.T) int64 {
	t.Helper()
	var count int64
	model.LOG_DB.Model(&model.Log{}).Count(&count)
	return count
}

func TestLogTaskConsumptionStoresUpstreamRequestIDInDedicatedColumn(t *testing.T) {
	truncate(t)

	const userID, channelID, tokenID = 31, 31, 31
	seedUser(t, userID, 10000)
	seedToken(t, tokenID, userID, "sk-log-task", 5000)
	seedChannel(t, channelID)

	c, _ := gin.CreateTestContext(nil)
	c.Set("username", "test_user")
	c.Set(common.RequestIdKey, "req-task-submit")
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)

	info := &relaycommon.RelayInfo{
		UserId:          userID,
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: channelID},
		OriginModelName: "happyhorse-1.0-t2v",
		TokenId:         tokenID,
		UsingGroup:      "default",
		RequestId:       "req-task-submit",
		PriceData: types.PriceData{
			Quota:      123,
			ModelPrice: 0.01,
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			Action:            "video_generation",
			PublicTaskID:      "task-public",
			UpstreamRequestID: "a9922866-075d-9797-8eb0-7b72d5cbd528",
			UpstreamTaskID:    "cms-upstream-task",
		},
	}

	LogTaskConsumption(c, info)

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, "req-task-submit", log.RequestId)
	assert.Equal(t, "a9922866-075d-9797-8eb0-7b72d5cbd528", log.UpstreamRequestId)
	assert.NotContains(t, log.Content, "上游 request_id")

	var other map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(log.Other), &other))
	assert.Equal(t, "task-public", other["task_id"])
	assert.NotContains(t, other, "upstream_request_id")
	adminInfo, ok := other["admin_info"].(map[string]interface{})
	require.True(t, ok)
	assert.NotContains(t, adminInfo, "upstream_task_id")

	userLogs, total, err := model.GetUserLogs(userID, model.LogFilter{Type: model.LogTypeConsume, RequestId: "req-task-submit"}, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, userLogs, 1)
	var userOther map[string]interface{}
	require.NoError(t, common.Unmarshal([]byte(userLogs[0].Other), &userOther))
	assert.NotContains(t, userOther, "admin_info")
}

func TestLogTaskConsumptionIncludesTieredVideoBillingDetails(t *testing.T) {
	truncate(t)

	const userID, channelID, tokenID = 34, 34, 34
	seedUser(t, userID, 10000)
	seedToken(t, tokenID, userID, "sk-log-wan-video", 5000)
	seedChannel(t, channelID)

	c, _ := gin.CreateTestContext(nil)
	c.Set("username", "test_user")
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", nil)
	c.Request.Header.Set("Accept-Language", "zh-CN")
	inputHasVideo := false
	info := &relaycommon.RelayInfo{
		UserId:          userID,
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: channelID},
		OriginModelName: "wan2.7-t2v",
		TokenId:         tokenID,
		UsingGroup:      "default",
		PriceData: types.PriceData{
			Quota:      82192,
			ModelPrice: 0.164384,
		},
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode:   "tiered_expr",
			ExprString:    `tier("720p", fixed(param("duration") * 0.082192))`,
			EstimatedTier: "720p",
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			Action:               "textGenerate",
			BillingUsageType:     relaycommon.TaskBillingUsageTypeVideoDuration,
			BillingResolution:    "720p",
			BillingDuration:      2,
			BillingInputHasVideo: &inputHasVideo,
		},
	}

	LogTaskConsumption(c, info)

	log := getLastLog(t)
	require.NotNil(t, log)
	// The content column keeps the English fallback. The structured message
	// parts in `other` are translated by the web console for the viewer.
	assert.Equal(t, "Action textGenerate, 分辨率 720p，输入不包含视频，时长 2s, 计费档位 720p", log.Content)
}

func TestTaskConsumeAndRefundLogsShareCorrelationIDs(t *testing.T) {
	truncate(t)

	const userID, channelID, tokenID = 33, 33, 33
	const requestID = "req-task-billing-chain"
	const taskID = "task_billing_chain"
	const quota = 1200
	seedUser(t, userID, 10000)
	seedToken(t, tokenID, userID, "sk-task-billing-chain", 5000)
	seedChannel(t, channelID)

	c, _ := gin.CreateTestContext(nil)
	c.Set("username", "test_user")
	c.Set(common.RequestIdKey, requestID)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)

	info := &relaycommon.RelayInfo{
		UserId:          userID,
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: channelID},
		OriginModelName: "test-model",
		TokenId:         tokenID,
		UsingGroup:      "default",
		RequestId:       requestID,
		PriceData: types.PriceData{
			Quota:      quota,
			ModelPrice: 0.01,
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			Action:       "video_generation",
			PublicTaskID: taskID,
		},
	}
	task := makeTask(userID, channelID, quota, tokenID, BillingSourceWallet, 0)
	task.TaskID = taskID
	task.RequestId = requestID

	LogTaskConsumption(c, info)
	RefundTaskQuota(context.Background(), task, "task failed")

	logs, total, err := model.GetAllLogs(model.LogFilter{RequestId: requestID}, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	require.Len(t, logs, 2)
	logTypes := make(map[int]bool, len(logs))
	for _, log := range logs {
		logTypes[log.Type] = true
		assert.Equal(t, requestID, log.RequestId)
		var other map[string]interface{}
		require.NoError(t, common.Unmarshal([]byte(log.Other), &other))
		assert.Equal(t, taskID, other["task_id"])
	}
	assert.True(t, logTypes[model.LogTypeConsume])
	assert.True(t, logTypes[model.LogTypeRefund])

	userLogs, userTotal, err := model.GetUserLogs(userID, model.LogFilter{RequestId: requestID}, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(2), userTotal)
	assert.Len(t, userLogs, 2)

	otherUserLogs, otherUserTotal, err := model.GetUserLogs(userID+1, model.LogFilter{RequestId: requestID}, 0, 10)
	require.NoError(t, err)
	assert.Zero(t, otherUserTotal)
	assert.Empty(t, otherUserLogs)
}

func TestLogTaskConsumptionOmitsEmptyUpstreamRequestID(t *testing.T) {
	truncate(t)

	const userID, channelID, tokenID = 32, 32, 32
	seedUser(t, userID, 10000)
	seedToken(t, tokenID, userID, "sk-log-task-empty", 5000)
	seedChannel(t, channelID)

	c, _ := gin.CreateTestContext(nil)
	c.Set("username", "test_user")
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)

	info := &relaycommon.RelayInfo{
		UserId:          userID,
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: channelID},
		OriginModelName: "happyhorse-1.0-t2v",
		TokenId:         tokenID,
		UsingGroup:      "default",
		PriceData: types.PriceData{
			Quota:      123,
			ModelPrice: 0.01,
		},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			Action: "video_generation",
		},
	}

	LogTaskConsumption(c, info)

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Empty(t, log.UpstreamRequestId)
	assert.NotContains(t, log.Content, "上游 request_id")

	var other map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(log.Other), &other))
	_, ok := other["upstream_request_id"]
	assert.False(t, ok)
}

// ===========================================================================

func TestRefundTaskQuota_Wallet(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 1, 1, 1
	const initQuota, preConsumed = 10000, 3000
	const tokenRemain = 5000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-test-key", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	require.NoError(t, model.DB.Create(task).Error)

	assert.True(t, RefundTaskQuota(ctx, task, "task failed: upstream error"))

	// User quota should increase by preConsumed
	assert.Equal(t, initQuota+preConsumed, getUserQuota(t, userID))

	// Token remain_quota should increase, used_quota should decrease
	assert.Equal(t, tokenRemain+preConsumed, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))

	// A refund log should be created
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Equal(t, preConsumed, log.Quota)
	assert.Equal(t, "test-model", log.ModelName)
	assert.NotEmpty(t, log.RequestId)
	assert.Zero(t, task.Quota)
	assert.Zero(t, getTaskQuota(t, task.ID))
}

func TestRefundTaskQuota_Subscription(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID, subID = 2, 2, 2, 1
	const preConsumed = 2000
	const subTotal, subUsed int64 = 100000, 50000
	const tokenRemain = 8000

	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, "sk-sub-key", tokenRemain)
	seedChannel(t, channelID)
	seedSubscription(t, subID, userID, subTotal, subUsed)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceSubscription, subID)
	require.NoError(t, model.DB.Create(task).Error)

	assert.True(t, RefundTaskQuota(ctx, task, "subscription task failed"))

	// Subscription used should decrease by preConsumed
	assert.Equal(t, subUsed-int64(preConsumed), getSubscriptionUsed(t, subID))

	// Token should also be refunded
	assert.Equal(t, tokenRemain+preConsumed, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Zero(t, getTaskQuota(t, task.ID))
}

// 零费用任务也必须发布结算凭据，且不能增加退款或改变用户余额。
func TestArkZeroQuotaCompletionAndFailurePublishSettlement(t *testing.T) {
	for _, flow := range []string{"free_model", "free_group", "batch_failure", "poll_failure", "timeout"} {
		t.Run(flow, func(t *testing.T) {
			truncate(t)
			const userID, initialQuota = 701, 10000
			seedUser(t, userID, initialQuota)
			task := makeTask(userID, 0, 0, 0, BillingSourceWallet, 0)
			task.TaskID = "ark_zero_" + flow
			task.Status = model.TaskStatusInProgress
			task.PrivateData.VolcArkContext = &model.VolcArkTaskContext{}
			task.PrivateData.BillingContext = &model.TaskBillingContext{ModelRatio: 1, GroupRatio: 1}
			switch flow {
			case "free_model":
				task.Status = model.TaskStatusSuccess
				task.PrivateData.BillingContext.ModelRatio = 0
			case "free_group":
				task.Status = model.TaskStatusSuccess
				task.PrivateData.BillingContext.GroupRatio = 0
			case "timeout":
				task.SubmitTime = time.Now().Add(-time.Hour).Unix()
				previousTimeout := constant.TaskTimeoutMinutes
				constant.TaskTimeoutMinutes = 1
				t.Cleanup(func() { constant.TaskTimeoutMinutes = previousTimeout })
			}
			require.NoError(t, model.DB.Create(task).Error)
			switch flow {
			case "free_model", "free_group":
				RecalculateTaskQuotaByTokens(context.Background(), task, 100)
			case "batch_failure":
				require.NoError(t, applyPluginBatchResult(context.Background(), &mockAdaptor{}, task, &BatchTaskResult{TaskInfo: relaycommon.TaskInfo{Status: model.TaskStatusFailure}}, http.StatusOK))
			case "poll_failure":
				require.NoError(t, failPluginTaskFromPoll(context.Background(), &mockAdaptor{}, task, task.Status, "upstream task not found"))
			case "timeout":
				sweepTimedOutTasks(context.Background())
			}
			var stored model.Task
			require.NoError(t, model.DB.First(&stored, task.ID).Error)
			require.NotNil(t, stored.PrivateData.BillingSettlement)
			assert.Zero(t, stored.PrivateData.BillingSettlement.Quota)
			assert.Equal(t, common.QuotaPerUnit, stored.PrivateData.BillingSettlement.QuotaPerUnit)
			assert.Zero(t, stored.Quota)
			assert.Equal(t, initialQuota, getUserQuota(t, userID))
			assert.Zero(t, countLogs(t))
		})
	}
}

func TestRefundTaskQuota_ZeroQuota(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID = 3
	seedUser(t, userID, 5000)

	task := makeTask(userID, 0, 0, 0, BillingSourceWallet, 0)

	assert.True(t, RefundTaskQuota(ctx, task, "zero quota task"))

	// No change to user quota
	assert.Equal(t, 5000, getUserQuota(t, userID))

	// No log created
	assert.Equal(t, int64(0), countLogs(t))
}

func TestRefundTaskQuota_NoToken(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, channelID = 4, 4
	const initQuota, preConsumed = 10000, 1500

	seedUser(t, userID, initQuota)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, 0, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, 0, BillingSourceWallet, 0) // TokenId=0
	require.NoError(t, model.DB.Create(task).Error)

	assert.True(t, RefundTaskQuota(ctx, task, "no token task failed"))

	// User quota refunded
	assert.Equal(t, initQuota+preConsumed, getUserQuota(t, userID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))

	// Log created
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Zero(t, getTaskQuota(t, task.ID))
}

func TestRefundTaskQuota_FundingFailureKeepsAccountingAndPendingMarker(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, channelID, preConsumed = 5, 5, 1200
	seedUser(t, userID, 5000)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, 0, preConsumed, 1)
	task := makeTask(userID, channelID, preConsumed, 0, BillingSourceSubscription, 9999)
	task.Status = model.TaskStatusFailure
	require.NoError(t, model.DB.Create(task).Error)

	assert.False(t, RefundTaskQuota(ctx, task, "subscription missing"))
	assert.Equal(t, 5000, getUserQuota(t, userID))
	assert.Equal(t, preConsumed, task.Quota)
	assert.Equal(t, preConsumed, getTaskQuota(t, task.ID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, preConsumed, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(preConsumed), getChannelUsedQuota(t, channelID))
	assert.Equal(t, int64(0), countLogs(t))
}

func TestRefundTaskQuota_TieredVideoRefundsFullPreConsume(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 5, 5, 5
	const initialQuota, preConsumedQuota = 1_000_000, 587_500
	seedUser(t, userID, initialQuota)
	seedToken(t, tokenID, userID, "sk-tiered-refund", initialQuota)
	seedChannel(t, channelID)

	expression := `tier("1080p_video", c * 4.7)`
	task := makeTask(userID, channelID, preConsumedQuota, tokenID, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.TieredBillingSnapshot = &billingexpr.BillingSnapshot{
		BillingMode:              "tiered_expr",
		ExprString:               expression,
		ExprHash:                 billingexpr.ExprHashString(expression),
		GroupRatio:               1,
		EstimatedQuotaAfterGroup: preConsumedQuota,
		EstimatedTier:            "1080p_video",
		QuotaPerUnit:             common.QuotaPerUnit,
		ExprVersion:              1,
	}

	RefundTaskQuota(ctx, task, "upstream task failed")

	assert.Equal(t, initialQuota+preConsumedQuota, getUserQuota(t, userID))
	assert.Equal(t, initialQuota+preConsumedQuota, getTokenRemainQuota(t, tokenID))
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Equal(t, preConsumedQuota, log.Quota)
	var other map[string]any
	require.NoError(t, common.Unmarshal([]byte(log.Other), &other))
	assert.Equal(t, "tiered_expr", other["billing_mode"])
	assert.Equal(t, "1080p_video", other["matched_tier"])
}

// ===========================================================================
// RecalculateTaskQuota tests
// ===========================================================================

func TestRecalculate_PositiveDelta(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 10, 10, 10
	const initQuota, preConsumed = 10000, 2000
	const actualQuota = 3000 // under-charged by 1000
	const tokenRemain = 5000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-recalc-pos", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.RequestId = "req-task-recalculate"

	RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("adaptor adjustment"))

	// User quota should decrease by the delta (1000 additional charge)
	assert.Equal(t, initQuota-(actualQuota-preConsumed), getUserQuota(t, userID))

	// Token should also be charged the delta
	assert.Equal(t, tokenRemain-(actualQuota-preConsumed), getTokenRemainQuota(t, tokenID))
	assert.Equal(t, actualQuota, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, actualQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))

	// task.Quota should be updated to actualQuota
	assert.Equal(t, actualQuota, task.Quota)

	// Log type should be Consume (additional charge)
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeConsume, log.Type)
	assert.Equal(t, actualQuota-preConsumed, log.Quota)
	assert.Equal(t, "req-task-recalculate", log.RequestId)
}

func TestRecalculate_NegativeDelta(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 11, 11, 11
	const initQuota, preConsumed = 10000, 5000
	const actualQuota = 3000 // over-charged by 2000
	const tokenRemain = 5000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-recalc-neg", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)

	RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("adaptor adjustment"))

	// User quota should increase by abs(delta) = 2000 (refund overpayment)
	assert.Equal(t, initQuota+(preConsumed-actualQuota), getUserQuota(t, userID))

	// Token should be refunded the difference
	assert.Equal(t, tokenRemain+(preConsumed-actualQuota), getTokenRemainQuota(t, tokenID))
	assert.Equal(t, actualQuota, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, actualQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))

	// task.Quota updated
	assert.Equal(t, actualQuota, task.Quota)

	// Log type should be Refund
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Equal(t, preConsumed-actualQuota, log.Quota)
}

func TestRecalculate_ZeroDelta(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID = 12
	const initQuota, preConsumed = 10000, 3000

	seedUser(t, userID, initQuota)

	task := makeTask(userID, 0, preConsumed, 0, BillingSourceWallet, 0)

	RecalculateTaskQuota(ctx, task, preConsumed, common.NewMessage("exact match"))

	// No change to user quota
	assert.Equal(t, initQuota, getUserQuota(t, userID))

	// No log created (delta is zero)
	assert.Equal(t, int64(0), countLogs(t))
}

func TestRecalculate_UntrustedActualQuotaZeroIsIgnored(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, preConsumed = 13, 5000
	const initQuota = 10000

	seedUser(t, userID, initQuota)

	task := makeTask(userID, 0, preConsumed, 0, BillingSourceWallet, 0)
	require.NoError(t, model.DB.Create(task).Error)

	RecalculateTaskQuota(ctx, task, 0, common.NewMessage("zero actual"))

	assert.Equal(t, initQuota, getUserQuota(t, userID))
	assert.Equal(t, preConsumed, task.Quota)
	log := getLastLog(t)
	assert.Nil(t, log)
}

func TestRecalculate_RejectsNegativeActualQuota(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, preConsumed = 34, 5000
	const initQuota = 10000
	seedUser(t, userID, initQuota)
	task := makeTask(userID, 0, preConsumed, 0, BillingSourceWallet, 0)

	RecalculateTaskQuota(ctx, task, -1, common.NewMessage("invalid negative actual"))

	assert.Equal(t, initQuota, getUserQuota(t, userID))
	assert.Equal(t, preConsumed, task.Quota)
	assert.Equal(t, int64(0), countLogs(t))
}

func TestRecalculate_Subscription_NegativeDelta(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID, subID = 14, 14, 14, 2
	const preConsumed = 5000
	const actualQuota = 2000 // over-charged by 3000
	const subTotal, subUsed int64 = 100000, 50000
	const tokenRemain = 8000

	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, "sk-sub-recalc", tokenRemain)
	seedChannel(t, channelID)
	seedSubscription(t, subID, userID, subTotal, subUsed)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceSubscription, subID)

	RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("subscription over-charge"))

	// Subscription used should decrease by delta (refund 3000)
	assert.Equal(t, subUsed-int64(preConsumed-actualQuota), getSubscriptionUsed(t, subID))

	// Token refunded
	assert.Equal(t, tokenRemain+(preConsumed-actualQuota), getTokenRemainQuota(t, tokenID))
	assert.Equal(t, actualQuota, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, actualQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))

	assert.Equal(t, actualQuota, task.Quota)

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
}

// ===========================================================================
// CAS + Billing integration tests
// Simulates the flow in updateVideoSingleTask (service/task_polling.go)
// ===========================================================================

// simulatePollBilling reproduces the CAS + billing logic from updateVideoSingleTask.
// It takes a persisted task (already in DB), applies the new status, and performs
// the conditional update + billing exactly as the polling loop does.
func simulatePollBilling(ctx context.Context, task *model.Task, newStatus model.TaskStatus, actualQuota int) {
	snap := task.Snapshot()

	shouldRefund := false
	shouldSettle := false
	quota := task.Quota

	task.Status = newStatus
	switch string(newStatus) {
	case model.TaskStatusSuccess:
		task.Progress = "100%"
		task.FinishTime = 9999
		shouldSettle = true
	case model.TaskStatusFailure:
		task.Progress = "100%"
		task.FinishTime = 9999
		task.FailReason = "upstream error"
		if quota != 0 {
			shouldRefund = true
		}
	default:
		task.Progress = "50%"
	}

	isDone := task.Status == model.TaskStatus(model.TaskStatusSuccess) || task.Status == model.TaskStatus(model.TaskStatusFailure)
	if isDone && snap.Status != task.Status {
		won, err := task.UpdateWithStatus(snap.Status)
		if err != nil {
			shouldRefund = false
			shouldSettle = false
		} else if !won {
			shouldRefund = false
			shouldSettle = false
		}
	} else if !snap.Equal(task.Snapshot()) {
		_, _ = task.UpdateWithStatus(snap.Status)
	}

	if shouldSettle && actualQuota > 0 {
		RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("test settle"))
	}
	if shouldRefund {
		RefundTaskQuota(ctx, task, task.FailReason)
	}
}

func TestCASGuardedRefund_Win(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 20, 20, 20
	const initQuota, preConsumed = 10000, 4000
	const tokenRemain = 6000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-cas-refund-win", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.Status = model.TaskStatus(model.TaskStatusInProgress)
	require.NoError(t, model.DB.Create(task).Error)

	simulatePollBilling(ctx, task, model.TaskStatus(model.TaskStatusFailure), 0)

	// CAS wins: task in DB should now be FAILURE
	var reloaded model.Task
	require.NoError(t, model.DB.First(&reloaded, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusFailure, reloaded.Status)
	assert.Zero(t, reloaded.Quota)

	// Refund should have happened
	assert.Equal(t, initQuota+preConsumed, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain+preConsumed, getTokenRemainQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
}

func TestCASGuardedRefund_Lose(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 21, 21, 21
	const initQuota, preConsumed = 10000, 4000
	const tokenRemain = 6000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-cas-refund-lose", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	// Create task with IN_PROGRESS in DB
	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.Status = model.TaskStatus(model.TaskStatusInProgress)
	require.NoError(t, model.DB.Create(task).Error)

	// Simulate another process already transitioning to FAILURE
	model.DB.Model(&model.Task{}).Where("id = ?", task.ID).Update("status", model.TaskStatusFailure)

	// Our process still has the old in-memory state (IN_PROGRESS) and tries to transition
	// task.Status is still IN_PROGRESS in the snapshot
	simulatePollBilling(ctx, task, model.TaskStatus(model.TaskStatusFailure), 0)

	// CAS lost: user quota should NOT change (no double refund)
	assert.Equal(t, initQuota, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain, getTokenRemainQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, preConsumed, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(preConsumed), getChannelUsedQuota(t, channelID))

	// No billing log should be created
	assert.Equal(t, int64(0), countLogs(t))
}

func TestCASGuardedSettle_Win(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 22, 22, 22
	const initQuota, preConsumed = 10000, 5000
	const actualQuota = 3000 // over-charged, should get partial refund
	const tokenRemain = 8000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-cas-settle-win", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.Status = model.TaskStatus(model.TaskStatusInProgress)
	require.NoError(t, model.DB.Create(task).Error)

	simulatePollBilling(ctx, task, model.TaskStatus(model.TaskStatusSuccess), actualQuota)

	// CAS wins: task should be SUCCESS
	var reloaded model.Task
	require.NoError(t, model.DB.First(&reloaded, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusSuccess, reloaded.Status)

	// Settlement should refund the over-charge (5000 - 3000 = 2000 back to user)
	assert.Equal(t, initQuota+(preConsumed-actualQuota), getUserQuota(t, userID))
	assert.Equal(t, tokenRemain+(preConsumed-actualQuota), getTokenRemainQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, actualQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))

	// task.Quota should be updated to actualQuota
	assert.Equal(t, actualQuota, task.Quota)
}

func TestNonTerminalUpdate_NoBilling(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, channelID = 23, 23
	const initQuota, preConsumed = 10000, 3000

	seedUser(t, userID, initQuota)
	seedChannel(t, channelID)

	task := makeTask(userID, channelID, preConsumed, 0, BillingSourceWallet, 0)
	task.Status = model.TaskStatus(model.TaskStatusInProgress)
	task.Progress = "20%"
	require.NoError(t, model.DB.Create(task).Error)

	// Simulate a non-terminal poll update (still IN_PROGRESS, progress changed)
	simulatePollBilling(ctx, task, model.TaskStatus(model.TaskStatusInProgress), 0)

	// User quota should NOT change
	assert.Equal(t, initQuota, getUserQuota(t, userID))

	// No billing log
	assert.Equal(t, int64(0), countLogs(t))

	// Task progress should be updated in DB
	var reloaded model.Task
	require.NoError(t, model.DB.First(&reloaded, task.ID).Error)
	assert.Equal(t, "50%", reloaded.Progress)
}

// ===========================================================================
// Mock adaptor for settleTaskBillingOnComplete tests
// ===========================================================================

type mockAdaptor struct {
	adjustReturn int
	adjustCalls  int
}

func (m *mockAdaptor) Init(_ *relaycommon.RelayInfo) {}
func (m *mockAdaptor) FetchTask(string, string, *model.Task, string) (*http.Response, error) {
	return nil, nil
}
func (m *mockAdaptor) ParseTaskResult(*model.Task, *http.Response, []byte) (*relaycommon.TaskInfo, error) {
	return nil, nil
}
func (m *mockAdaptor) AdjustBillingOnComplete(_ *model.Task, _ *relaycommon.TaskInfo) int {
	m.adjustCalls++
	return m.adjustReturn
}

// ===========================================================================
// PerCallBilling tests — settleTaskBillingOnComplete
// ===========================================================================

func TestSettle_PerCallBilling_SkipsAdaptorAdjust(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 30, 30, 30
	const initQuota, preConsumed = 10000, 5000
	const tokenRemain = 8000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-percall-adaptor", tokenRemain)
	seedChannel(t, channelID)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.PerCallBilling = true

	adaptor := &mockAdaptor{adjustReturn: 2000}
	taskResult := &relaycommon.TaskInfo{Status: model.TaskStatusSuccess}

	settleTaskBillingOnComplete(ctx, adaptor, task, taskResult)

	// Per-call: no adjustment despite adaptor returning 2000
	assert.Equal(t, initQuota, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, preConsumed, task.Quota)
	assert.Equal(t, int64(0), countLogs(t))
}

func TestSettle_PerCallBilling_SkipsTotalTokens(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 31, 31, 31
	const initQuota, preConsumed = 10000, 4000
	const tokenRemain = 7000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-percall-tokens", tokenRemain)
	seedChannel(t, channelID)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.PerCallBilling = true

	adaptor := &mockAdaptor{adjustReturn: 0}
	taskResult := &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, TotalTokens: 9999}

	settleTaskBillingOnComplete(ctx, adaptor, task, taskResult)

	// Per-call: no recalculation by tokens
	assert.Equal(t, initQuota, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, preConsumed, task.Quota)
	assert.Equal(t, int64(0), countLogs(t))
}

func TestSettle_NonPerCallBilling_AppliesAdaptorAdjustment(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 32, 32, 32
	const initQuota, preConsumed = 10000, 5000
	const adaptorQuota = 3000
	const tokenRemain = 8000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-nonpercall-adj", tokenRemain)
	seedChannel(t, channelID)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	// PerCallBilling defaults to false

	adaptor := &mockAdaptor{adjustReturn: adaptorQuota}
	taskResult := &relaycommon.TaskInfo{Status: model.TaskStatusSuccess}

	settleTaskBillingOnComplete(ctx, adaptor, task, taskResult)

	// Non-per-call: adaptor adjustment applies (refund 2000)
	assert.Equal(t, initQuota+(preConsumed-adaptorQuota), getUserQuota(t, userID))
	assert.Equal(t, tokenRemain+(preConsumed-adaptorQuota), getTokenRemainQuota(t, tokenID))
	assert.Equal(t, adaptorQuota, task.Quota)

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
}

func TestSettle_TaskUsageFactsUsesFrozenExpression(t *testing.T) {
	// 原生和插件任务均按冻结用量表达式结算，旧 token/时长测试继续独立覆盖。
	for _, plugin := range []bool{true, false} {
		t.Run(strconv.FormatBool(plugin), func(t *testing.T) {
			truncate(t)
			ctx := context.Background()

			const userID, tokenID, channelID = 33, 33, 33
			initialQuota := common.QuotaRound(10 * common.QuotaPerUnit)
			preConsumedQuota := common.QuotaRound(4 * 0.01 * common.QuotaPerUnit)
			actualQuota := common.QuotaRound(2 * 0.01 * common.QuotaPerUnit)
			seedUser(t, userID, initialQuota)
			seedToken(t, tokenID, userID, "sk-plugin-usage-facts", initialQuota)
			seedChannel(t, channelID)

			expression := `tier("units", u("units") * 0.01)`
			task := makeTask(userID, channelID, preConsumedQuota, tokenID, BillingSourceWallet, 0)
			task.Status = model.TaskStatusSuccess
			if plugin {
				task.PrivateData.Execution = &model.TaskExecutionSnapshot{
					TaskPlugin: &model.TaskPluginSnapshot{Key: "usage-facts-plugin", Name: "Usage Facts", Version: "1.0.0"},
				}
			}
			task.PrivateData.BillingContext.TieredBillingSnapshot = &billingexpr.BillingSnapshot{
				BillingMode:              "tiered_expr",
				ExprString:               expression,
				ExprHash:                 billingexpr.ExprHashString(expression),
				GroupRatio:               1,
				EstimatedTier:            "units",
				EstimatedQuotaAfterGroup: preConsumedQuota,
				QuotaPerUnit:             common.QuotaPerUnit,
				ExprVersion:              1,
				TaskUsageBilling:         true,
				UsageFacts:               map[string]any{"units": float64(4)},
			}
			require.NoError(t, model.DB.Create(task).Error)

			adaptor := &mockAdaptor{adjustReturn: 999999}
			settleTaskBillingOnComplete(ctx, adaptor, task, &relaycommon.TaskInfo{
				Status:      model.TaskStatusSuccess,
				TotalTokens: 999999,
				UsageFacts:  map[string]any{"units": float64(2)},
			})

			assert.Equal(t, actualQuota, task.Quota)
			assert.Zero(t, adaptor.adjustCalls, "用量快照结算不能回退到适配器调价")
			assert.Equal(t, initialQuota+(preConsumedQuota-actualQuota), getUserQuota(t, userID))
			assert.Equal(t, initialQuota+(preConsumedQuota-actualQuota), getTokenRemainQuota(t, tokenID))

			log := getLastLog(t)
			require.NotNil(t, log)
			assert.Equal(t, model.LogTypeRefund, log.Type)
			var other map[string]any
			require.NoError(t, common.Unmarshal([]byte(log.Other), &other))
			assert.Equal(t, float64(2), other["usage_facts"].(map[string]any)["units"])
		})
	}
}

func TestSettle_PluginZeroUsagePolicy(t *testing.T) {
	const expression = `u("free") == true ? tier("free", u("units") * 0) : tier("paid", u("units") * 0.01)`
	for _, tc := range []struct {
		name   string
		facts  map[string]any
		refund bool
		legacy bool
	}{
		{name: "zero usage keeps reservation", facts: map[string]any{"units": float64(0)}},
		{name: "missing usage keeps reservation"},
		{name: "invalid usage keeps reservation", facts: map[string]any{"units": nil}},
		{name: "explicit free tier refunds", facts: map[string]any{"units": float64(0), "free": true}, refund: true},
		{name: "legacy snapshot keeps reservation", facts: map[string]any{"units": float64(0)}, legacy: true},
		{name: "legacy explicit free tier refunds", facts: map[string]any{"units": float64(0), "free": true}, refund: true, legacy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			const userID, tokenID, channelID = 34, 34, 34
			const initialQuota, preConsumedQuota = 5_000_000, 20_000
			seedUser(t, userID, initialQuota)
			seedToken(t, tokenID, userID, "sk-plugin-zero-usage", initialQuota)
			seedChannel(t, channelID)
			seedChargedAccounting(t, userID, channelID, tokenID, preConsumedQuota, 1)

			task := makeTask(userID, channelID, preConsumedQuota, tokenID, BillingSourceWallet, 0)
			task.Status = model.TaskStatusSuccess
			task.RequestId = "req-plugin-zero-usage"
			task.PrivateData.Execution = &model.TaskExecutionSnapshot{
				TaskPlugin: &model.TaskPluginSnapshot{Key: "usage-facts-plugin", Name: "Usage Facts", Version: "1.0.0"},
			}
			snapshot := &billingexpr.BillingSnapshot{
				BillingMode:              "tiered_expr",
				ExprString:               expression,
				ExprHash:                 billingexpr.ExprHashString(expression),
				GroupRatio:               1,
				EstimatedTier:            "paid",
				EstimatedQuotaAfterGroup: preConsumedQuota,
				QuotaPerUnit:             500_000,
				TaskUsageBilling:         true,
				UsageFacts:               map[string]any{"units": float64(4), "free": false},
			}
			if tc.legacy {
				task.PrivateData.BillingContext.TieredSnapshot = snapshot
			} else {
				task.PrivateData.BillingContext.TieredBillingSnapshot = snapshot
			}
			require.NoError(t, model.DB.Create(task).Error)
			adaptor := &mockAdaptor{adjustReturn: 999999}
			settleTaskBillingOnComplete(context.Background(), adaptor, task, &relaycommon.TaskInfo{
				Status: model.TaskStatusSuccess, UsageFacts: tc.facts,
			})

			refunded := 0
			if tc.refund {
				refunded = preConsumedQuota
				log := getLastLog(t)
				require.NotNil(t, log)
				assert.Equal(t, model.LogTypeRefund, log.Type)
				assert.Equal(t, refunded, log.Quota)
				assert.Equal(t, task.RequestId, log.RequestId)
				assert.Equal(t, int64(1), countLogs(t))
			} else {
				assert.Zero(t, countLogs(t))
			}
			assert.Zero(t, adaptor.adjustCalls)
			assert.Equal(t, preConsumedQuota-refunded, task.Quota)
			assert.Equal(t, task.Quota, getTaskQuota(t, task.ID))
			assert.Equal(t, initialQuota+refunded, getUserQuota(t, userID))
			assert.Equal(t, initialQuota+refunded, getTokenRemainQuota(t, tokenID))
			usedQuota, requestCount := getUserUsageAccounting(t, userID)
			assert.Equal(t, preConsumedQuota-refunded, usedQuota)
			assert.Equal(t, 1, requestCount)
			assert.Equal(t, int64(preConsumedQuota-refunded), getChannelUsedQuota(t, channelID))
			assert.Equal(t, preConsumedQuota-refunded, getTokenUsedQuota(t, tokenID))
			assert.Equal(t, "paid", snapshot.EstimatedTier)
			assert.Equal(t, map[string]any{"units": float64(4), "free": false}, snapshot.UsageFacts)
		})
	}
}

func TestSettle_TieredVideoBillingUsesFrozenExpressionAndUpstreamTokens(t *testing.T) {
	testCases := []struct {
		name             string
		platform         constant.TaskPlatform
		completionTokens int
		totalTokens      int
	}{
		{
			name:             "vvdance prefers completion tokens",
			platform:         constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeVVDance)),
			completionTokens: 100000,
			totalTokens:      999999,
		},
		{
			name:             "seedanceBearer seedance prefers completion tokens",
			platform:         constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSeedanceBearer)),
			completionTokens: 100000,
			totalTokens:      999999,
		},
		{
			name:        "turbo falls back to total tokens",
			platform:    constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeTurboVideo)),
			totalTokens: 100000,
		},
	}

	for index, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			truncate(t)
			ctx := context.Background()
			userID := 60 + index
			tokenID := 60 + index
			channelID := 60 + index
			const initialQuota = 1_000_000
			const preConsumedQuota = 587_500

			seedUser(t, userID, initialQuota)
			seedToken(t, tokenID, userID, "sk-tiered-video-"+strconv.Itoa(index), initialQuota)
			seedChannel(t, channelID)

			inputHasVideo := true
			expression := `c < 150000 && param("resolution") == "1080p" && param("input_has_video") == true ? tier("actual_1080p_video", c * 4.7) : tier("estimated_1080p_video", c * 4.7)`
			task := makeTask(userID, channelID, preConsumedQuota, tokenID, BillingSourceWallet, 0)
			task.Platform = testCase.platform
			task.PrivateData.BillingContext.Resolution = "1080p"
			task.PrivateData.BillingContext.Duration = 4
			task.PrivateData.BillingContext.InputHasVideo = &inputHasVideo
			task.PrivateData.BillingContext.TieredBillingSnapshot = &billingexpr.BillingSnapshot{
				BillingMode:               "tiered_expr",
				ModelName:                 "seedance-tiered-video-test",
				ExprString:                expression,
				ExprHash:                  billingexpr.ExprHashString(expression),
				GroupRatio:                1,
				EstimatedCompletionTokens: 250_000,
				EstimatedQuotaAfterGroup:  preConsumedQuota,
				EstimatedTier:             "estimated_1080p_video",
				QuotaPerUnit:              common.QuotaPerUnit,
				ExprVersion:               1,
			}
			require.NoError(t, model.DB.Create(task).Error)
			var persistedTask model.Task
			require.NoError(t, model.DB.First(&persistedTask, task.ID).Error)
			require.NotNil(t, persistedTask.PrivateData.BillingContext)
			require.NotNil(t, persistedTask.PrivateData.BillingContext.TieredBillingSnapshot)
			require.Equal(t, expression, persistedTask.PrivateData.BillingContext.TieredBillingSnapshot.ExprString)
			task = &persistedTask

			adaptor := &mockAdaptor{adjustReturn: 900000}
			settleTaskBillingOnComplete(ctx, adaptor, task, &relaycommon.TaskInfo{
				Status:           model.TaskStatusSuccess,
				CompletionTokens: testCase.completionTokens,
				TotalTokens:      testCase.totalTokens,
			})

			const actualQuota = 235_000
			assert.Equal(t, actualQuota, task.Quota)
			assert.Equal(t, 0, adaptor.adjustCalls, "表达式模式不能再调用渠道适配器调价")
			assert.Equal(t, initialQuota+(preConsumedQuota-actualQuota), getUserQuota(t, userID))
			assert.Equal(t, initialQuota+(preConsumedQuota-actualQuota), getTokenRemainQuota(t, tokenID))

			log := getLastLog(t)
			require.NotNil(t, log)
			assert.Equal(t, model.LogTypeRefund, log.Type)
			assert.Contains(t, log.Content, "tokens=100000")
			assert.Contains(t, log.Content, "tier=actual_1080p_video")
			assert.Contains(t, log.Content, "分辨率 1080p，输入包含视频，时长 4s")
			var other map[string]any
			require.NoError(t, common.Unmarshal([]byte(log.Other), &other))
			assert.Equal(t, "actual_1080p_video", other["matched_tier"])
		})
	}
}

func TestSettle_TieredVideoBillingAllowsZeroCostTier(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 70, 70, 70
	const initialQuota, preConsumedQuota = 1_000_000, 250_000
	seedUser(t, userID, initialQuota)
	seedToken(t, tokenID, userID, "sk-tiered-video-zero", initialQuota)
	seedChannel(t, channelID)

	expression := `c < 150000 ? tier("free_tier", c * 0) : tier("paid_tier", c * 2)`
	task := makeTask(userID, channelID, preConsumedQuota, tokenID, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.TieredBillingSnapshot = &billingexpr.BillingSnapshot{
		BillingMode:               "tiered_expr",
		ExprString:                expression,
		ExprHash:                  billingexpr.ExprHashString(expression),
		GroupRatio:                1,
		EstimatedCompletionTokens: 250_000,
		EstimatedQuotaAfterGroup:  preConsumedQuota,
		EstimatedTier:             "paid_tier",
		QuotaPerUnit:              common.QuotaPerUnit,
		ExprVersion:               1,
	}
	require.NoError(t, model.DB.Create(task).Error)

	settleTaskBillingOnComplete(ctx, &mockAdaptor{}, task, &relaycommon.TaskInfo{
		Status:           model.TaskStatusSuccess,
		CompletionTokens: 100_000,
	})

	assert.Zero(t, task.Quota)
	assert.Equal(t, initialQuota+preConsumedQuota, getUserQuota(t, userID))
	assert.Equal(t, initialQuota+preConsumedQuota, getTokenRemainQuota(t, tokenID))
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Equal(t, preConsumedQuota, log.Quota)
	var other map[string]any
	require.NoError(t, common.Unmarshal([]byte(log.Other), &other))
	assert.Equal(t, "free_tier", other["matched_tier"])
}

func TestSettle_TieredVideoBillingUsesActualDurationAndResolution(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 71, 71, 71
	initialQuota := int(20 * common.QuotaPerUnit)
	preConsumedQuota := int(5 * common.QuotaPerUnit)
	actualQuota := int(6 * common.QuotaPerUnit)
	seedUser(t, userID, initialQuota)
	seedToken(t, tokenID, userID, "sk-tiered-video-duration", initialQuota)
	seedChannel(t, channelID)

	inputHasVideo := false
	expression := `param("resolution") == "720p" ? tier("720p", fixed(param("duration") * 0.6)) : tier("1080p", fixed(param("duration") * 1))`
	task := makeTask(userID, channelID, preConsumedQuota, tokenID, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.Resolution = "1080p"
	task.PrivateData.BillingContext.Duration = 5
	task.PrivateData.BillingContext.InputHasVideo = &inputHasVideo
	task.PrivateData.BillingContext.BillingUsageType = relaycommon.TaskBillingUsageTypeVideoDuration
	task.PrivateData.BillingContext.TieredBillingSnapshot = &billingexpr.BillingSnapshot{
		BillingMode:              "tiered_expr",
		ModelName:                "wan2.7-i2v-2026-04-25",
		ExprString:               expression,
		ExprHash:                 billingexpr.ExprHashString(expression),
		GroupRatio:               1,
		EstimatedQuotaAfterGroup: preConsumedQuota,
		EstimatedTier:            "1080p",
		QuotaPerUnit:             common.QuotaPerUnit,
		ExprVersion:              1,
	}
	require.NoError(t, model.DB.Create(task).Error)

	adaptor := &mockAdaptor{adjustReturn: int(10 * common.QuotaPerUnit)}
	settleTaskBillingOnComplete(ctx, adaptor, task, &relaycommon.TaskInfo{
		Status:            model.TaskStatusSuccess,
		BillingDuration:   10,
		BillingResolution: "720P",
	})

	assert.Equal(t, actualQuota, task.Quota)
	assert.Equal(t, 0, adaptor.adjustCalls)
	assert.Equal(t, initialQuota-(actualQuota-preConsumedQuota), getUserQuota(t, userID))
	assert.Equal(t, initialQuota-(actualQuota-preConsumedQuota), getTokenRemainQuota(t, tokenID))
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeConsume, log.Type)
	assert.Contains(t, log.Content, "duration=10s, resolution=720p")
	assert.Contains(t, log.Content, "tier=720p")
}

func TestSettle_TieredVideoBillingRefundsFractionalDuration(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	const userID, tokenID, channelID = 74, 74, 74
	const initialQuota, preConsumedQuota, actualQuota = 10_000_000, 1_290_441, 434_449
	seedUser(t, userID, initialQuota)
	seedToken(t, tokenID, userID, "sk-wan3-fractional-duration", initialQuota)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumedQuota, 1)

	// 保留线上价格和倍率：预扣 30 秒，实际输入 5.1 秒加输出 5 秒，按 10.1 秒结算。
	expression := `param("resolution") == "480p" ? tier("480p", fixed(param("duration") * 0.0661764705882353)) : param("resolution") == "720p" ? tier("720p", fixed(param("duration") * 0.1323529411764706)) : tier("1080p", fixed(param("duration") * 0.2647058823529412))`
	inputHasVideo := true
	task := makeTask(userID, channelID, preConsumedQuota, tokenID, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.Resolution = "720p"
	task.PrivateData.BillingContext.Duration = 5
	task.PrivateData.BillingContext.InputHasVideo = &inputHasVideo
	task.PrivateData.BillingContext.BillingUsageType = relaycommon.TaskBillingUsageTypeVideoDuration
	task.PrivateData.BillingContext.TieredBillingSnapshot = &billingexpr.BillingSnapshot{
		BillingMode:              "tiered_expr",
		ModelName:                "wan3.0-video-prime",
		ExprString:               expression,
		ExprHash:                 billingexpr.ExprHashString(expression),
		GroupRatio:               0.65,
		EstimatedQuotaAfterGroup: preConsumedQuota,
		EstimatedTier:            "720p",
		QuotaPerUnit:             common.QuotaPerUnit,
		ExprVersion:              1,
	}
	require.NoError(t, model.DB.Create(task).Error)

	adaptor := &mockAdaptor{}
	settleTaskBillingOnComplete(ctx, adaptor, task, &relaycommon.TaskInfo{
		Status:                     model.TaskStatusSuccess,
		BillingDuration:            10.1,
		BillingResolution:          "720P",
		BillingInputVideoDuration:  common.GetPointer(5.1),
		BillingOutputVideoDuration: common.GetPointer(5.0),
	})

	const refundQuota = preConsumedQuota - actualQuota
	assert.Equal(t, actualQuota, task.Quota)
	assert.Equal(t, actualQuota, getTaskQuota(t, task.ID))
	assert.Zero(t, adaptor.adjustCalls)
	assert.Equal(t, initialQuota+refundQuota, getUserQuota(t, userID))
	assert.Equal(t, initialQuota+refundQuota, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, actualQuota, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, actualQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Equal(t, refundQuota, log.Quota)
	assert.Contains(t, log.Content, "duration=10.1s, resolution=720p")
	assert.Contains(t, log.Content, "输入视频 5.1s")
	assert.Contains(t, log.Content, "输出视频 5s")
	assert.Contains(t, log.Content, "总时长 10.1s")
	assert.Contains(t, log.Content, "tier=720p")
	var other map[string]any
	require.NoError(t, common.Unmarshal([]byte(log.Other), &other))
	assert.Equal(t, float64(preConsumedQuota), other["pre_consumed_quota"])
	assert.Equal(t, float64(actualQuota), other["actual_quota"])

	// 同一终态重复结算不得重复退款，也不能改写请求时长或冻结的预扣快照。
	RecalculateTaskQuotaByVideoUsage(ctx, task, &relaycommon.TaskInfo{
		BillingDuration:   10.1,
		BillingResolution: "720P",
	})
	assert.Equal(t, initialQuota+refundQuota, getUserQuota(t, userID))
	assert.Equal(t, initialQuota+refundQuota, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, int64(1), countLogs(t))
	assert.Equal(t, 5, task.PrivateData.BillingContext.Duration)
	assert.Equal(t, preConsumedQuota, task.PrivateData.BillingContext.TieredBillingSnapshot.EstimatedQuotaAfterGroup)
}

func TestSettle_TieredVideoBillingKeepsPreConsumeWithoutActualUsage(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 72, 72, 72
	initialQuota := int(20 * common.QuotaPerUnit)
	preConsumedQuota := int(5 * common.QuotaPerUnit)
	seedUser(t, userID, initialQuota)
	seedToken(t, tokenID, userID, "sk-tiered-video-no-usage", initialQuota)
	seedChannel(t, channelID)

	expression := `tier("1080p", fixed(param("duration") * 1))`
	task := makeTask(userID, channelID, preConsumedQuota, tokenID, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.BillingUsageType = relaycommon.TaskBillingUsageTypeVideoDuration
	task.PrivateData.BillingContext.TieredBillingSnapshot = &billingexpr.BillingSnapshot{
		BillingMode:              "tiered_expr",
		ExprString:               expression,
		ExprHash:                 billingexpr.ExprHashString(expression),
		GroupRatio:               1,
		EstimatedQuotaAfterGroup: preConsumedQuota,
		EstimatedTier:            "1080p",
		QuotaPerUnit:             common.QuotaPerUnit,
		ExprVersion:              1,
	}
	require.NoError(t, model.DB.Create(task).Error)

	settleTaskBillingOnComplete(ctx, &mockAdaptor{}, task, &relaycommon.TaskInfo{
		Status: model.TaskStatusSuccess,
	})
	// WARNING：非有限数和越界时长必须保留预扣，不能参与金额计算。
	for _, duration := range []float64{-1, 0, math.NaN(), math.Inf(1), math.Inf(-1), relaycommon.MaxTaskDurationSeconds + 0.1} {
		RecalculateTaskQuotaByVideoUsage(ctx, task, &relaycommon.TaskInfo{
			BillingDuration:   duration,
			BillingResolution: "1080P",
		})
	}
	RecalculateTaskQuotaByVideoUsage(ctx, task, &relaycommon.TaskInfo{
		BillingDuration:   10.1,
		BillingResolution: " ",
	})

	assert.Equal(t, preConsumedQuota, task.Quota)
	assert.Equal(t, initialQuota, getUserQuota(t, userID))
	assert.Equal(t, initialQuota, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, int64(0), countLogs(t))
}

func TestActualVideoUsageDetailsOmitsInputWhenNoInputVideo(t *testing.T) {
	inputHasVideo := false
	details := actualVideoUsageDetails(&relaycommon.TaskInfo{
		BillingDuration:            5,
		BillingResolution:          "480p",
		BillingInputVideoDuration:  common.GetPointer(0.0),
		BillingOutputVideoDuration: common.GetPointer(5.0),
	}, &inputHasVideo)

	assert.Equal(t, "分辨率 480p，输出视频 5s，总时长 5s", details)
	assert.NotContains(t, details, "输入视频")
}

func TestSettle_TieredBillingIgnoresVideoUsageWithoutDurationUsageType(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 73, 73, 73
	initialQuota := int(20 * common.QuotaPerUnit)
	preConsumedQuota := int(5 * common.QuotaPerUnit)
	seedUser(t, userID, initialQuota)
	seedToken(t, tokenID, userID, "sk-tiered-non-video-duration", initialQuota)
	seedChannel(t, channelID)

	expression := `tier("token", c * 1)`
	task := makeTask(userID, channelID, preConsumedQuota, tokenID, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.TieredBillingSnapshot = &billingexpr.BillingSnapshot{
		BillingMode:              "tiered_expr",
		ExprString:               expression,
		ExprHash:                 billingexpr.ExprHashString(expression),
		GroupRatio:               1,
		EstimatedQuotaAfterGroup: preConsumedQuota,
		EstimatedTier:            "token",
		QuotaPerUnit:             common.QuotaPerUnit,
		ExprVersion:              1,
	}
	require.NoError(t, model.DB.Create(task).Error)

	settleTaskBillingOnComplete(ctx, &mockAdaptor{}, task, &relaycommon.TaskInfo{
		Status:            model.TaskStatusSuccess,
		BillingDuration:   10,
		BillingResolution: "720p",
	})

	assert.Equal(t, preConsumedQuota, task.Quota)
	assert.Equal(t, initialQuota, getUserQuota(t, userID))
	assert.Equal(t, initialQuota, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, int64(0), countLogs(t))
}
