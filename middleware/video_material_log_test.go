package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupVideoMaterialLogMiddlewareTest(t *testing.T) *gorm.DB {
	t.Helper()
	originalLogDB := model.LOG_DB
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.VideoMaterialLog{}))
	model.LOG_DB = db
	t.Cleanup(func() { model.LOG_DB = originalLogDB })
	return db
}

type countingVideoMaterialBody struct {
	reader    io.Reader
	bytesRead int
}

func (b *countingVideoMaterialBody) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	b.bytesRead += n
	return n, err
}

func (b *countingVideoMaterialBody) Close() error {
	return nil
}

func TestVideoMaterialCreateLogCapturesUnifiedClientContractWithoutConsumingBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupVideoMaterialLogMiddlewareTest(t)
	requestBody := strings.Repeat("x", videoMaterialLogBodyLimit+37)
	var handlerBody string

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(common.RequestIdKey, "req-material-unified")
		c.Set("id", 101)
		c.Set("username", "alice")
		c.Set("token_id", 1001)
		c.Set("token_name", "production")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "seedance")
		common.SetContextKey(c, constant.ContextKeyUnifiedVideoMaterial, true)
		c.Next()
	})
	router.Use(UnifiedVideoMaterialCreateLog())
	router.POST("/api/v3/", func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		handlerBody = string(body)
		c.JSON(http.StatusOK, gin.H{"ResponseMetadata": gin.H{}, "Result": gin.H{"Id": "asset-public-1"}})
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v3/?Action=CreateAsset&Version=2024-01-01", strings.NewReader(requestBody))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, requestBody, handlerBody)
	require.Eventually(t, func() bool {
		var count int64
		return db.Model(&model.VideoMaterialLog{}).Where("request_id = ?", "req-material-unified").Count(&count).Error == nil && count == 1
	}, time.Second, 10*time.Millisecond)
	entry, err := model.GetVideoMaterialLogByRequestID(nil, "req-material-unified")
	require.NoError(t, err)
	assert.Equal(t, model.VideoMaterialLogModeUnified, entry.Mode)
	assert.Equal(t, "/api/v3/?Action=CreateAsset&Version=2024-01-01", entry.Path)
	assert.Equal(t, "asset-public-1", entry.PublicAssetID)
	assert.Equal(t, model.VideoMaterialLogOutcomeSuccess, entry.Outcome)
	assert.Equal(t, videoMaterialLogBodyLimit, len(entry.RequestBody))
	assert.True(t, entry.RequestTruncated)
	assert.False(t, entry.ResponseTruncated)
	assert.Equal(t, "alice", entry.Username)
	assert.Equal(t, "production", entry.TokenName)
	assert.Equal(t, "seedance", entry.GroupName)
	assert.NotContains(t, entry.RequestBody, "Authorization")
}

func TestVideoMaterialCreateLogCapturesTurboCompatibleFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupVideoMaterialLogMiddlewareTest(t)

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(common.RequestIdKey, "req-material-private")
		c.Set("id", 102)
		c.Set("token_id", 1002)
		c.Next()
	})
	router.POST("/api/v1/assets", TurboCompatibleVideoMaterialCreateLog(), func(c *gin.Context) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "InvalidParameter", "message": "invalid URL"}})
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/assets", strings.NewReader(`{"url":"https://example.com/missing.png"}`))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.Eventually(t, func() bool {
		var count int64
		return db.Model(&model.VideoMaterialLog{}).Where("request_id = ?", "req-material-private").Count(&count).Error == nil && count == 1
	}, time.Second, 10*time.Millisecond)
	entry, err := model.GetVideoMaterialLogByRequestID(nil, "req-material-private")
	require.NoError(t, err)
	assert.Equal(t, model.VideoMaterialLogModeTurboCompatible, entry.Mode)
	assert.Equal(t, model.VideoMaterialLogOutcomeFailure, entry.Outcome)
	assert.Equal(t, "InvalidParameter", entry.ErrorCode)
	assert.Equal(t, "invalid URL", entry.ErrorMessage)
	assert.Equal(t, http.StatusBadRequest, entry.StatusCode)
}

func TestVideoMaterialCreateLogOnlyPreReadsBoundedRequestPrefix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupVideoMaterialLogMiddlewareTest(t)
	requestBody := strings.Repeat("x", videoMaterialLogBodyLimit*4)
	countingBody := &countingVideoMaterialBody{reader: strings.NewReader(requestBody)}

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(common.RequestIdKey, "req-material-bounded-read")
		c.Set("token_id", 1003)
		c.Next()
	})
	router.POST("/api/v1/assets", TurboCompatibleVideoMaterialCreateLog(), func(c *gin.Context) {
		c.JSON(http.StatusCreated, gin.H{"id": "asset-bounded-read"})
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/assets", nil)
	request.Body = countingBody
	request.ContentLength = int64(len(requestBody))
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusCreated, recorder.Code)
	assert.Equal(t, videoMaterialLogBodyLimit+1, countingBody.bytesRead)
	replayedBody, err := io.ReadAll(request.Body)
	require.NoError(t, err)
	assert.Equal(t, requestBody, string(replayedBody))
	require.Eventually(t, func() bool {
		var count int64
		return db.Model(&model.VideoMaterialLog{}).Where("request_id = ?", "req-material-bounded-read").Count(&count).Error == nil && count == 1
	}, time.Second, 10*time.Millisecond)
}

func TestVideoMaterialCreateLogOnlyMatchesDocumentedCreateRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	testCases := []struct {
		name    string
		mode    string
		method  string
		target  string
		unified bool
		want    bool
	}{
		{name: "unified create", mode: model.VideoMaterialLogModeUnified, method: http.MethodPost, target: "/api/v3/?Action=CreateAsset", unified: true, want: true},
		{name: "unified list", mode: model.VideoMaterialLogModeUnified, method: http.MethodPost, target: "/api/v3/?Action=ListAssets", unified: true},
		{name: "signed create is excluded", mode: model.VideoMaterialLogModeUnified, method: http.MethodPost, target: "/api/v3/?Action=CreateAsset"},
		{name: "private create", mode: model.VideoMaterialLogModeTurboCompatible, method: http.MethodPost, target: "/api/v1/assets", want: true},
		{name: "private list", mode: model.VideoMaterialLogModeTurboCompatible, method: http.MethodGet, target: "/api/v1/assets"},
		{name: "private recreate", mode: model.VideoMaterialLogModeTurboCompatible, method: http.MethodPost, target: "/api/v1/assets/asset-1/recreate"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(testCase.method, testCase.target, nil)
			common.SetContextKey(c, constant.ContextKeyUnifiedVideoMaterial, testCase.unified)
			assert.Equal(t, testCase.want, shouldRecordVideoMaterialCreate(c, testCase.mode))
		})
	}
}

func TestParseVideoMaterialLogResponseUsesPublicContractFields(t *testing.T) {
	testCases := []struct {
		name        string
		body        string
		wantAsset   string
		wantError   string
		wantMessage string
	}{
		{name: "unified success", body: `{"Result":{"Id":"asset-unified"}}`, wantAsset: "asset-unified"},
		{name: "unified error", body: `{"ResponseMetadata":{"Error":{"Code":"InvalidParameter","Message":"invalid source URL"}}}`, wantError: "InvalidParameter", wantMessage: "invalid source URL"},
		{name: "turbo compatible success", body: `{"id":"asset-private","asset_id":"asset-private"}`, wantAsset: "asset-private"},
		{name: "turbo compatible error", body: `{"error":{"code":"asset_create_failed","message":"download failed"}}`, wantError: "asset_create_failed", wantMessage: "download failed"},
		{name: "string error", body: `{"error":"upstream unavailable"}`, wantMessage: "upstream unavailable"},
		{name: "top-level error", body: `{"code":"invalid_request","message":"URL is required"}`, wantError: "invalid_request", wantMessage: "URL is required"},
		{name: "malformed response", body: `{`, wantAsset: "", wantError: ""},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			assetID, errorCode, errorMessage := parseVideoMaterialLogResponse(testCase.body)
			assert.Equal(t, testCase.wantAsset, assetID)
			assert.Equal(t, testCase.wantError, errorCode)
			assert.Equal(t, testCase.wantMessage, errorMessage)
		})
	}
}
