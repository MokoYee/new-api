package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupUsageIntradayControllerTest(t *testing.T) {
	t.Helper()
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.UsageIntradayUserStats{}, &model.UsageIntradayUserState{}))
}

func TestGetUsageIntradayUserStatsForcesOneRowPerUser(t *testing.T) {
	setupUsageIntradayControllerTest(t)
	today := time.Now().Format("2006-01-02")
	require.NoError(t, model.DB.Create(&model.User{Id: 701, Username: "admin-view-user"}).Error)
	require.NoError(t, model.DB.Create(&[]model.UsageIntradayUserStats{
		{BucketStart: 1, StatDate: today, UserId: 701, UsernameSnapshot: "admin-view-user", TokenId: 1, ModelName: "gpt-a", RequestCount: 1, NetQuota: 10},
		{BucketStart: 2, StatDate: today, UserId: 701, UsernameSnapshot: "admin-view-user", TokenId: 2, ModelName: "gpt-b", RequestCount: 2, NetQuota: 20},
	}).Error)
	require.NoError(t, model.SaveUsageIntradayUserState(context.Background(), today, time.Now().Unix()))

	engine := gin.New()
	engine.GET("/intraday", GetUsageIntradayUserStats)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/intraday?group_by=detail", nil))
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Items       []model.UsageUserStats `json:"items"`
			Total       int64                  `json:"total"`
			GroupBy     string                 `json:"group_by"`
			AsOf        int64                  `json:"as_of"`
			Provisional bool                   `json:"provisional"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))

	require.True(t, response.Success)
	assert.Equal(t, model.UsageStatsGroupByUser, response.Data.GroupBy)
	assert.EqualValues(t, 1, response.Data.Total)
	assert.True(t, response.Data.Provisional)
	assert.NotZero(t, response.Data.AsOf)
	require.Len(t, response.Data.Items, 1)
	assert.EqualValues(t, 3, response.Data.Items[0].RequestCount)
	assert.EqualValues(t, 30, response.Data.Items[0].NetQuota)
}

func TestGetUsageIntradayUserStatsBoundsPaginationValues(t *testing.T) {
	setupUsageIntradayControllerTest(t)
	today := time.Now().Format("2006-01-02")
	rows := make([]model.UsageIntradayUserStats, 0, common.ItemsPerPage+1)
	for i := 1; i <= common.ItemsPerPage+1; i++ {
		rows = append(rows, model.UsageIntradayUserStats{
			BucketStart:      int64(i),
			StatDate:         today,
			UserId:           900 + i,
			DimensionHash:    "pagination-" + strconv.Itoa(i),
			UsernameSnapshot: "pagination-user",
			RequestCount:     1,
		})
	}
	require.NoError(t, model.DB.Create(&rows).Error)

	engine := gin.New()
	engine.GET("/intraday", GetUsageIntradayUserStats)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/intraday?p=-1&page_size=-1", nil))
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Items    []model.UsageUserStats `json:"items"`
			Total    int64                  `json:"total"`
			Page     int                    `json:"page"`
			PageSize int                    `json:"page_size"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))

	require.True(t, response.Success)
	assert.Equal(t, 1, response.Data.Page)
	assert.Equal(t, common.ItemsPerPage, response.Data.PageSize)
	assert.EqualValues(t, common.ItemsPerPage+1, response.Data.Total)
	assert.Len(t, response.Data.Items, common.ItemsPerPage)

	upperBoundRecorder := httptest.NewRecorder()
	engine.ServeHTTP(upperBoundRecorder, httptest.NewRequest(http.MethodGet, "/intraday?page_size=101", nil))
	var upperBoundResponse struct {
		Success bool `json:"success"`
		Data    struct {
			PageSize int `json:"page_size"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(upperBoundRecorder.Body.Bytes(), &upperBoundResponse))
	require.True(t, upperBoundResponse.Success)
	assert.Equal(t, 100, upperBoundResponse.Data.PageSize)
}

func TestGetSelfUsageIntradayUserStatsIgnoresRequestedUserID(t *testing.T) {
	setupUsageIntradayControllerTest(t)
	today := time.Now().Format("2006-01-02")
	require.NoError(t, model.DB.Create(&[]model.UsageIntradayUserStats{
		{BucketStart: 10, StatDate: today, UserId: 801, UsernameSnapshot: "self", TokenId: 1, ModelName: "gpt-self", RequestCount: 1, NetQuota: 11},
		{BucketStart: 11, StatDate: today, UserId: 802, UsernameSnapshot: "other", TokenId: 2, ModelName: "gpt-other", RequestCount: 9, NetQuota: 99},
	}).Error)

	engine := gin.New()
	engine.GET("/self", func(c *gin.Context) {
		c.Set("id", 801)
		GetSelfUsageIntradayUserStats(c)
	})
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/self?user_id=802&group_by=detail", nil))
	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Items   []usageSelfUserStats `json:"items"`
			Total   int64                `json:"total"`
			GroupBy string               `json:"group_by"`
			AsOf    int64                `json:"as_of"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))

	require.True(t, response.Success)
	assert.EqualValues(t, 1, response.Data.Total)
	require.Len(t, response.Data.Items, 1)
	assert.Equal(t, model.UsageStatsGroupByUser, response.Data.GroupBy)
	assert.Empty(t, response.Data.Items[0].ModelName)
	assert.EqualValues(t, 801, response.Data.Items[0].UserId)
	assert.NotContains(t, recorder.Body.String(), `"user_remark"`)
	assert.EqualValues(t, 0, response.Data.AsOf)
	assert.Contains(t, recorder.Header().Get("Cache-Control"), "no-store")
}
