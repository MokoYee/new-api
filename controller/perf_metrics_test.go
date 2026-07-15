package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type perfMetricsControllerResponse struct {
	Success bool                    `json:"success"`
	Message string                  `json:"message"`
	Data    perfmetrics.QueryResult `json:"data"`
}

type perfMetricsSummaryControllerResponse struct {
	Success bool                         `json:"success"`
	Message string                       `json:"message"`
	Data    perfmetrics.SummaryAllResult `json:"data"`
}

func setupPerfMetricsControllerTest(t *testing.T) (*gorm.DB, map[string]int) {
	t.Helper()

	originalDB := model.DB
	originalLogDB := model.LOG_DB
	originalRedisEnabled := common.RedisEnabled
	originalGroupRatio := ratio_setting.GroupRatio2JSONString()
	originalUserUsableGroups := setting.UserUsableGroups2JSONString()

	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.PerfMetric{}))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"group-a":1,"group-b":0.5}`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{}`))

	users := []model.User{
		{Id: 101, Username: "perf-user-a", Password: "test", Status: common.UserStatusEnabled, Group: "group-a", AffCode: "perf-user-a-aff"},
		{Id: 102, Username: "perf-user-b", Password: "test", Status: common.UserStatusEnabled, Group: "group-b", AffCode: "perf-user-b-aff"},
	}
	require.NoError(t, db.Create(&users).Error)

	now := time.Now().Unix()
	metrics := []model.PerfMetric{
		{ModelName: "secure-model", Group: "group-a", BucketTs: now, RequestCount: 2, SuccessCount: 2, TotalLatencyMs: 200, OutputTokens: 40, GenerationMs: 1000},
		{ModelName: "secure-model", Group: "group-b", BucketTs: now, RequestCount: 3, SuccessCount: 1, TotalLatencyMs: 900, OutputTokens: 30, GenerationMs: 3000},
	}
	require.NoError(t, db.Create(&metrics).Error)

	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalGroupRatio))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUserUsableGroups))
		model.DB = originalDB
		model.LOG_DB = originalLogDB
		common.RedisEnabled = originalRedisEnabled
	})

	return db, map[string]int{"group-a": users[0].Id, "group-b": users[1].Id}
}

func performPerfMetricsRequest(t *testing.T, handler gin.HandlerFunc, target string, userID int) *httptest.ResponseRecorder {
	t.Helper()

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, target, nil)
	if userID > 0 {
		ctx.Set("id", userID)
	}
	handler(ctx)
	return recorder
}

func TestGetPerfMetricsProtectsGroupDataByVisitor(t *testing.T) {
	_, userIDs := setupPerfMetricsControllerTest(t)

	anonymous := performPerfMetricsRequest(t, GetPerfMetrics, "/api/perf-metrics?model=secure-model", 0)
	require.Equal(t, http.StatusOK, anonymous.Code)
	var anonymousPayload perfMetricsControllerResponse
	require.NoError(t, common.Unmarshal(anonymous.Body.Bytes(), &anonymousPayload))
	require.True(t, anonymousPayload.Success)
	assert.Empty(t, anonymousPayload.Data.Groups)

	anonymousExplicit := performPerfMetricsRequest(t, GetPerfMetrics, "/api/perf-metrics?model=secure-model&group=group-a", 0)
	require.Equal(t, http.StatusForbidden, anonymousExplicit.Code)

	userA := performPerfMetricsRequest(t, GetPerfMetrics, "/api/perf-metrics?model=secure-model", userIDs["group-a"])
	require.Equal(t, http.StatusOK, userA.Code)
	var userAPayload perfMetricsControllerResponse
	require.NoError(t, common.Unmarshal(userA.Body.Bytes(), &userAPayload))
	require.True(t, userAPayload.Success)
	require.Len(t, userAPayload.Data.Groups, 1)
	assert.Equal(t, "group-a", userAPayload.Data.Groups[0].Group)
	assert.Equal(t, int64(100), userAPayload.Data.Groups[0].AvgLatencyMs)

	userAExplicit := performPerfMetricsRequest(t, GetPerfMetrics, "/api/perf-metrics?model=secure-model&group=group-a", userIDs["group-a"])
	require.Equal(t, http.StatusOK, userAExplicit.Code)
	var explicitPayload perfMetricsControllerResponse
	require.NoError(t, common.Unmarshal(userAExplicit.Body.Bytes(), &explicitPayload))
	require.Len(t, explicitPayload.Data.Groups, 1)
	assert.Equal(t, "group-a", explicitPayload.Data.Groups[0].Group)

	userAForbidden := performPerfMetricsRequest(t, GetPerfMetrics, "/api/perf-metrics?model=secure-model&group=group-b", userIDs["group-a"])
	require.Equal(t, http.StatusForbidden, userAForbidden.Code)
}

func TestGetPerfMetricsSummaryUsesOnlyAuthenticatedUserGroups(t *testing.T) {
	_, userIDs := setupPerfMetricsControllerTest(t)

	anonymous := performPerfMetricsRequest(t, GetPerfMetricsSummary, "/api/perf-metrics/summary?hours=24", 0)
	require.Equal(t, http.StatusOK, anonymous.Code)
	var anonymousPayload perfMetricsSummaryControllerResponse
	require.NoError(t, common.Unmarshal(anonymous.Body.Bytes(), &anonymousPayload))
	require.True(t, anonymousPayload.Success)
	assert.Empty(t, anonymousPayload.Data.Models)

	for group, userID := range userIDs {
		t.Run(group, func(t *testing.T) {
			recorder := performPerfMetricsRequest(t, GetPerfMetricsSummary, "/api/perf-metrics/summary?hours=24", userID)
			require.Equal(t, http.StatusOK, recorder.Code)

			var payload perfMetricsSummaryControllerResponse
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
			require.True(t, payload.Success)
			require.Len(t, payload.Data.Models, 1)
			assert.Equal(t, "secure-model", payload.Data.Models[0].ModelName)
			if group == "group-a" {
				assert.Equal(t, int64(100), payload.Data.Models[0].AvgLatencyMs)
				assert.Equal(t, float64(100), payload.Data.Models[0].SuccessRate)
				return
			}
			assert.Equal(t, int64(300), payload.Data.Models[0].AvgLatencyMs)
			assert.InDelta(t, 33.33, payload.Data.Models[0].SuccessRate, 0.01)
		})
	}
}

func TestPerfMetricsVisitorResolutionFailsClosed(t *testing.T) {
	setupPerfMetricsControllerTest(t)

	missingUserID := 999999
	recorder := performPerfMetricsRequest(
		t,
		GetPerfMetrics,
		"/api/perf-metrics?model=secure-model&group=group-a",
		missingUserID,
	)
	require.Equal(t, http.StatusInternalServerError, recorder.Code)
}
