package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func setupVideoMaterialLogControllerTest(t *testing.T) {
	t.Helper()
	originalLogDB := model.LOG_DB
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.VideoMaterialLog{}))
	model.LOG_DB = db
	t.Cleanup(func() { model.LOG_DB = originalLogDB })
}

func TestGetVideoMaterialLogsFiltersAndReturnsResultSummary(t *testing.T) {
	setupVideoMaterialLogControllerTest(t)
	for _, entry := range []*model.VideoMaterialLog{
		{
			RequestID: "req-controller-1", CreatedAt: 100, Username: "alice", ChannelID: 90,
			Mode: model.VideoMaterialLogModeUnified, Action: "CreateAsset", Method: "POST", Path: "/api/v3/",
			PublicAssetID: "asset-controller-1", StatusCode: 200, Outcome: model.VideoMaterialLogOutcomeSuccess,
		},
		{
			RequestID: "req-controller-2", CreatedAt: 200, Username: "bob", ChannelID: 91,
			Mode: model.VideoMaterialLogModeTurboCompatible, Action: "CreateAsset", Method: "POST", Path: "/api/v1/assets",
			StatusCode: 400, Outcome: model.VideoMaterialLogOutcomeFailure,
			ErrorCode: "InvalidParameter", ErrorMessage: "invalid source URL",
		},
	} {
		require.NoError(t, model.InsertVideoMaterialLog(context.Background(), entry))
	}

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/video-material-log/?p=1&page_size=10&mode=unified&outcome=success&channel_id=90", nil)
	GetVideoMaterialLogs(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	body := recorder.Body.String()
	assert.True(t, gjson.Get(body, "success").Bool())
	assert.Equal(t, int64(1), gjson.Get(body, "data.total").Int())
	assert.Equal(t, "req-controller-1", gjson.Get(body, "data.items.0.request_id").String())
	assert.False(t, gjson.Get(body, "data.items.0.request_body").Exists())

	recorder = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/video-material-log/?p=1&page_size=10&outcome=failure", nil)
	GetVideoMaterialLogs(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	body = recorder.Body.String()
	assert.Equal(t, "invalid source URL", gjson.Get(body, "data.items.0.error_message").String())

	recorder = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/video-material-log/req-controller-1", nil)
	c.Params = gin.Params{{Key: "request_id", Value: "req-controller-1"}}
	GetVideoMaterialLog(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "asset-controller-1", gjson.Get(recorder.Body.String(), "data.public_asset_id").String())
	assert.False(t, gjson.Get(recorder.Body.String(), "data.request_body").Exists())
	assert.False(t, gjson.Get(recorder.Body.String(), "data.response_body").Exists())
}

func TestGetVideoMaterialLogsRejectsInvalidFilters(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, target := range []string{
		"/api/video-material-log/?p=0",
		"/api/video-material-log/?page_size=-1",
		"/api/video-material-log/?start_timestamp=bad",
		"/api/video-material-log/?start_timestamp=20&end_timestamp=10",
		"/api/video-material-log/?channel_id=0",
		"/api/video-material-log/?mode=unknown",
		"/api/video-material-log/?outcome=unknown",
		"/api/video-material-log/?username=" + strings.Repeat("a", 129),
	} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, target, nil)
		GetVideoMaterialLogs(c)
		assert.Equal(t, http.StatusBadRequest, recorder.Code, target)
	}
}

func TestVideoMaterialLogsExposeMainRequestIDAndKeepDistinctDetails(t *testing.T) {
	setupVideoMaterialLogControllerTest(t)
	gin.SetMode(gin.TestMode)
	const requestID = "202611040753258010021578268d9d6U5hDdec8"
	entries := []*model.VideoMaterialLog{
		{RequestID: requestID, Action: "CreateAsset"},
		{RequestID: requestID + ":reupload:asset-one", Action: "ReuploadAsset"},
		{RequestID: requestID + ":reupload:asset-one:djrrkgwlohb5", Action: "ReuploadAsset", ErrorCode: "InternalError"},
		{RequestID: requestID + ":reupload:asset-two:another-retry", Action: "ReuploadAsset", ErrorCode: "ServiceUnavailable"},
		{RequestID: requestID + ":poll-timeout:asset-one", Action: "AssetPollTimeout"},
	}
	for _, entry := range entries {
		entry.CreatedAt = 100
		entry.Username = "alice"
		entry.Mode = model.VideoMaterialLogModeUnified
		entry.Outcome = model.VideoMaterialLogOutcomeSuccess
		require.NoError(t, model.InsertVideoMaterialLog(context.Background(), entry))
	}

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/video-material-log/?request_id="+requestID, nil)
	GetVideoMaterialLogs(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	items := gjson.Get(recorder.Body.String(), "data.items").Array()
	require.Len(t, items, len(entries))
	logIDs := make([]string, 0, len(items))
	for _, item := range items {
		assert.Equal(t, requestID, item.Get("request_id").String())
		logIDs = append(logIDs, item.Get("log_id").String())
	}
	for _, entry := range entries {
		assert.Contains(t, logIDs, entry.RequestID)

		// 同一主请求下的每次重传仍能精确查看，不能误读其它素材或其它重试的详情。
		recorder = httptest.NewRecorder()
		c, _ = gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/video-material-log/"+entry.RequestID, nil)
		c.Params = gin.Params{{Key: "request_id", Value: entry.RequestID}}
		GetVideoMaterialLog(c)
		require.Equal(t, http.StatusOK, recorder.Code)
		detail := gjson.Get(recorder.Body.String(), "data")
		assert.Equal(t, requestID, detail.Get("request_id").String())
		assert.Equal(t, entry.RequestID, detail.Get("log_id").String())
		assert.Equal(t, entry.Action, detail.Get("action").String())
		assert.Equal(t, entry.ErrorCode, detail.Get("error_code").String())
	}
}

func TestGetVideoMaterialLogReturnsNotFound(t *testing.T) {
	setupVideoMaterialLogControllerTest(t)
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/video-material-log/missing", nil)
	c.Params = gin.Params{{Key: "request_id", Value: "missing"}}
	GetVideoMaterialLog(c)
	assert.Equal(t, http.StatusNotFound, recorder.Code)
}

func TestGetVideoMaterialQPMStatsReturnsFilteredCounts(t *testing.T) {
	setupVideoMaterialLogControllerTest(t)
	now := time.Now().Unix()
	require.NoError(t, model.InsertVideoMaterialLog(context.Background(), &model.VideoMaterialLog{
		RequestID: "qpm-controller", CreatedAt: now - 5, Username: "alice", ChannelID: 90,
		Mode: model.VideoMaterialLogModeUnified, Action: "CreateAsset", Method: "POST", Path: "/api/v3/", Outcome: model.VideoMaterialLogOutcomeSuccess,
	}))
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		target string
		want   int64
	}{
		{target: "/api/video-material-log/stat?username=alice", want: 1},
		{target: "/api/video-material-log/stat?username=alice&channel_id=90", want: 1},
		{target: "/api/video-material-log/stat?channel_id=91", want: 0},
		{target: "/api/video-material-log/stat?username=alice&start_timestamp=1&end_timestamp=2", want: 1},
	} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, tc.target, nil)
		GetVideoMaterialQPMStats(c)
		require.Equal(t, http.StatusOK, recorder.Code)
		assert.Equal(t, tc.want, gjson.Get(recorder.Body.String(), "data.peak_24h").Int())
		assert.Equal(t, tc.want, gjson.Get(recorder.Body.String(), "data.current").Int())
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/video-material-log/stat?channel_id=0", nil)
	GetVideoMaterialQPMStats(c)
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}
