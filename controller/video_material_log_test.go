package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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

func TestGetVideoMaterialLogsFiltersAndKeepsBodiesInDetailOnly(t *testing.T) {
	setupVideoMaterialLogControllerTest(t)
	for _, entry := range []*model.VideoMaterialLog{
		{
			RequestID: "req-controller-1", CreatedAt: 100, Username: "alice", ChannelID: 90,
			Mode: model.VideoMaterialLogModeUnified, Action: "CreateAsset", Method: "POST", Path: "/api/v3/",
			PublicAssetID: "asset-controller-1", StatusCode: 200, Outcome: model.VideoMaterialLogOutcomeSuccess,
			RequestBody: `{"URL":"https://example.com/a.png"}`, ResponseBody: `{"Result":{"Id":"asset-controller-1"}}`,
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
	assert.False(t, gjson.Get(body, "data.items.0.response_body").Exists())

	recorder = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/video-material-log/req-controller-1", nil)
	c.Params = gin.Params{{Key: "request_id", Value: "req-controller-1"}}
	GetVideoMaterialLog(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	requestBody := gjson.Get(recorder.Body.String(), "data.request_body").String()
	assert.Equal(t, "https://example.com/a.png", gjson.Get(requestBody, "URL").String())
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
