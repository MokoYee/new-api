package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelayTaskRepairsTurboAssetAndChargesOnceAcrossHTTPReplay(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	originalLogDSN, hadLogDSN := os.LookupEnv("LOG_SQL_DSN")
	require.NoError(t, os.Unsetenv("LOG_SQL_DSN"))
	t.Cleanup(func() {
		if hadLogDSN {
			require.NoError(t, os.Setenv("LOG_SQL_DSN", originalLogDSN))
			return
		}
		require.NoError(t, os.Unsetenv("LOG_SQL_DSN"))
	})
	require.NoError(t, model.InitLogDB())
	service.InitHttpClient()
	require.NoError(t, model.DB.AutoMigrate(
		&model.User{},
		&model.Token{},
		&model.Task{},
		&model.Log{},
		&model.UserSubscription{},
	))

	originalRedisEnabled := common.RedisEnabled
	originalBatchUpdateEnabled := common.BatchUpdateEnabled
	originalLogConsumeEnabled := common.LogConsumeEnabled
	common.RedisEnabled = false
	common.BatchUpdateEnabled = false
	common.LogConsumeEnabled = true
	t.Cleanup(func() {
		common.RedisEnabled = originalRedisEnabled
		common.BatchUpdateEnabled = originalBatchUpdateEnabled
		common.LogConsumeEnabled = originalLogConsumeEnabled
	})

	const (
		modelName    = "seedance-repair-billing-test"
		userID       = 701
		tokenID      = 702
		channelID    = 703
		initialQuota = 1_000_000
	)
	originalModelPrices := ratio_setting.ModelPrice2JSONString()
	modelPrices := ratio_setting.GetModelPriceCopy()
	modelPrices[modelName] = 0.01
	modelPriceJSON, err := common.Marshal(modelPrices)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(string(modelPriceJSON)))
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(originalModelPrices))
	})

	var taskBodiesMu sync.Mutex
	taskBodies := make([]string, 0, 2)
	assetCreateCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == relayconstant.OfficialVideoTaskPath:
			body, readErr := io.ReadAll(r.Body)
			require.NoError(t, readErr)
			taskBodiesMu.Lock()
			taskBodies = append(taskBodies, string(body))
			attempt := len(taskBodies)
			taskBodiesMu.Unlock()
			if attempt == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"code":"InvalidParameter","message":"The specified asset asset-old is not found"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"upstream-task","status":"queued"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-old":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			assetCreateCalls++
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	priority := int64(1)
	weight := uint(0)
	autoBan := 0
	channelSettings, err := common.Marshal(dto.ChannelSettings{AssetBaseURL: server.URL})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.Channel{
		Id:       channelID,
		Type:     constant.ChannelTypeTurboVideo,
		Key:      "upstream-key",
		Status:   common.ChannelStatusEnabled,
		Name:     "turbo-repair-billing",
		BaseURL:  common.GetPointer(server.URL),
		Models:   modelName,
		Group:    "default",
		Priority: &priority,
		Weight:   &weight,
		AutoBan:  &autoBan,
		Setting:  common.GetPointer(string(channelSettings)),
	}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{
		Group:     "default",
		Model:     modelName,
		ChannelId: channelID,
		Enabled:   true,
		Priority:  &priority,
		Weight:    weight,
	}).Error)
	require.NoError(t, model.DB.Create(&model.User{
		Id:       userID,
		Username: "repair-billing-user",
		Status:   common.UserStatusEnabled,
		Quota:    initialQuota,
		Group:    "default",
	}).Error)
	require.NoError(t, model.DB.Create(&model.Token{
		Id:          tokenID,
		UserId:      userID,
		Key:         "repair-billing-token",
		Name:        "repair-billing-token",
		Status:      common.TokenStatusEnabled,
		RemainQuota: initialQuota,
	}).Error)
	group := &model.VideoAssetGroup{
		PublicGroupID:   "group-public",
		UserID:          userID,
		TokenID:         tokenID,
		ChannelID:       channelID,
		Provider:        model.VideoAssetProviderTurboVideo,
		UpstreamGroupID: "group-upstream",
		Name:            "references",
		Status:          model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	require.NoError(t, model.InsertVideoAssetForActiveGroup(group, &model.VideoAsset{
		PublicAssetID:    "asset-public",
		UserID:           userID,
		TokenID:          tokenID,
		GroupID:          group.ID,
		ChannelID:        channelID,
		Provider:         model.VideoAssetProviderTurboVideo,
		AssetType:        "Image",
		Status:           model.VideoAssetStatusCompleted,
		DisplayName:      "reference",
		SourceURL:        "https://cdn.example.com/reference.png",
		UpstreamAssetID:  "asset-old",
		UpstreamAssetURL: "asset://asset-old",
	}))

	requestBody := `{"model":"seedance-repair-billing-test","content":[{"type":"image_url","image_url":{"url":"asset://asset-old"}}]}`
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, relayconstant.OfficialVideoTaskPath, strings.NewReader(requestBody))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, "req-repair-billing")
	c.Set("id", userID)
	c.Set("token_id", tokenID)
	c.Set("username", "repair-billing-user")
	c.Set("token_name", "repair-billing-token")
	common.SetContextKey(c, constant.ContextKeyUserId, userID)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUserQuota, initialQuota)
	common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
	common.SetContextKey(c, constant.ContextKeyTokenId, tokenID)
	common.SetContextKey(c, constant.ContextKeyTokenKey, "repair-billing-token")
	common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
	common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, false)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)

	RelayTask(c)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Len(t, taskBodies, 2)
	assert.Contains(t, taskBodies[0], `"url":"asset://asset-old"`)
	assert.Contains(t, taskBodies[1], `"url":"asset://asset-new"`)
	assert.Equal(t, 1, assetCreateCalls)

	asset, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, "asset-public")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "asset-new", asset.UpstreamAssetID)
	assert.Equal(t, int64(1), asset.BindingVersion)

	var consumeLogs []model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&consumeLogs).Error)
	require.Len(t, consumeLogs, 1)
	chargedQuota := consumeLogs[0].Quota
	require.Positive(t, chargedQuota)
	assert.Equal(t, "req-repair-billing", consumeLogs[0].RequestId)

	var user model.User
	require.NoError(t, model.DB.Select("quota", "used_quota", "request_count").First(&user, userID).Error)
	assert.Equal(t, initialQuota-chargedQuota, user.Quota)
	assert.Equal(t, chargedQuota, user.UsedQuota)
	assert.Equal(t, 1, user.RequestCount)

	var token model.Token
	require.NoError(t, model.DB.Select("remain_quota", "used_quota").First(&token, tokenID).Error)
	assert.Equal(t, initialQuota-chargedQuota, token.RemainQuota)
	assert.Equal(t, chargedQuota, token.UsedQuota)

	var refundCount int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeRefund).Count(&refundCount).Error)
	assert.Zero(t, refundCount)
}
