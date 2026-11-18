package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func TestBuildVolcArkTaskContextKeepsOnlyQueryFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/ark/api/v3/contents/generations/tasks", strings.NewReader(`{
		"model":"doubao-seedance-2-0-260128",
		"content":[
			{"type":"text","text":"private prompt"},
			{"type":"draft_task","draft_task":{"id":"cgt-draft-1"}}
		],
		"generate_audio":true,
		"resolution":"720p",
		"ratio":"16:9",
		"frames":121,
		"safety_identifier":"user-ark-1",
		"callback_url":"https://client.example.com/callback",
		"watermark":false
	}`))
	c.Request.Header.Set("Content-Type", "application/json")

	context := buildVolcArkTaskContext(c)
	require.NotNil(t, context)
	assert.Equal(t, "default", context.ServiceTier)
	assert.Equal(t, 172800, context.ExecutionExpiresAfter)
	assert.True(t, context.GenerateAudio)
	assert.Equal(t, "720p", context.Resolution)
	assert.Equal(t, "16:9", context.Ratio)
	assert.Equal(t, 121, context.Frames)
	assert.Equal(t, "user-ark-1", context.SafetyIdentifier)
	assert.Equal(t, "cgt-draft-1", context.DraftTaskID)
	assert.Equal(t, "https://client.example.com/callback", context.CallbackURL)
	serialized, err := common.Marshal(context)
	require.NoError(t, err)
	assert.NotContains(t, string(serialized), "private prompt")
}

func TestResolveVolcArkDraftTaskReferencesMapsPublicTaskID(t *testing.T) {
	db := setupVolcArkTaskDeleteTestDB(t)
	require.NoError(t, db.Create(&model.Task{
		TaskID: "cgt-draft-1",
		UserId: 71,
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "upstream-draft-1",
			TokenId:        701,
		},
	}).Error)

	newContext := func(userID int, tokenID int, taskID string) *gin.Context {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, relayconstant.OfficialVideoTaskPath, strings.NewReader(`{
			"model":"doubao-seedance-2-5-260628",
			"content":[
				{"type":"text","text":"正式提示词"},
				{"type":"draft_task","draft_task":{"id":"`+taskID+`"}}
			],
			"future_field":{"keep":true}
		}`))
		ctx.Request.Header.Set("Content-Type", "application/json")
		ctx.Set("id", userID)
		ctx.Set("token_id", tokenID)
		return ctx
	}

	t.Run("rewrite owned task", func(t *testing.T) {
		ctx := newContext(71, 701, "cgt-draft-1")
		require.Nil(t, resolveVolcArkDraftTaskReferences(ctx))
		storage, err := common.GetBodyStorage(ctx)
		require.NoError(t, err)
		body, err := storage.Bytes()
		require.NoError(t, err)
		assert.Equal(t, "upstream-draft-1", gjson.GetBytes(body, "content.1.draft_task.id").String())
		assert.Equal(t, "正式提示词", gjson.GetBytes(body, "content.0.text").String())
		assert.True(t, gjson.GetBytes(body, "future_field.keep").Bool())
	})

	t.Run("reject task owned by another user", func(t *testing.T) {
		ctx := newContext(72, 701, "cgt-draft-1")
		taskErr := resolveVolcArkDraftTaskReferences(ctx)
		require.NotNil(t, taskErr)
		assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
		assert.Equal(t, "draft_task_not_found", taskErr.Code)
	})

	t.Run("reject task owned by another token", func(t *testing.T) {
		ctx := newContext(71, 702, "cgt-draft-1")
		taskErr := resolveVolcArkDraftTaskReferences(ctx)
		require.NotNil(t, taskErr)
		assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
		assert.Equal(t, "draft_task_not_found", taskErr.Code)
	})
}

func TestBuildVolcArkTaskContextUsesOfficialDefaults(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/ark/api/v3/contents/generations/tasks", strings.NewReader(`{
		"model":"doubao-seedance-2-0-260128",
		"content":[{"type":"text","text":"prompt"}]
	}`))
	c.Request.Header.Set("Content-Type", "application/json")

	context := buildVolcArkTaskContext(c)
	require.NotNil(t, context)
	assert.Equal(t, "default", context.ServiceTier)
	assert.Equal(t, 172800, context.ExecutionExpiresAfter)
	assert.True(t, context.GenerateAudio)
	assert.False(t, context.Draft)
	assert.Zero(t, context.Priority)
	assert.Equal(t, "mp4", context.OutputFormat)
}

func TestRespondTaskErrorUsesStrictVolcArkEnvelope(t *testing.T) {
	tests := []struct {
		name       string
		taskError  *dto.TaskError
		wantStatus int
		wantJSON   string
	}{
		{
			name: "upstream error fields without private provider type",
			taskError: &dto.TaskError{
				Code:       "fail_to_fetch_task",
				Message:    `{"error":{"code":"InputImageSensitiveContentDetected.PrivacyInformation","message":"The input image may contain real person.","param":"content[1]","type":"video_material_proxy_error"}}`,
				StatusCode: http.StatusBadRequest,
			},
			wantStatus: http.StatusBadRequest,
			wantJSON:   `{"error":{"code":"InputImageSensitiveContentDetected.PrivacyInformation","message":"The input image may contain real person.","param":"content[1]","type":"BadRequest"}}`,
		},
		{
			name: "local validation error",
			taskError: &dto.TaskError{
				Code:       "invalid_duration",
				Message:    "duration must be between 4 and 15",
				StatusCode: http.StatusBadRequest,
				LocalError: true,
			},
			wantStatus: http.StatusBadRequest,
			wantJSON:   `{"error":{"code":"InvalidParameter","message":"duration must be between 4 and 15","type":"BadRequest"}}`,
		},
		{
			name: "asset download failure identifies the request field",
			taskError: &dto.TaskError{
				Code:       "asset_reupload_required",
				Message:    "The source file for asset asset-test could not be downloaded. Please upload the asset again.",
				ArkParam:   "content[1].audio_url.url",
				StatusCode: http.StatusBadRequest,
				LocalError: true,
			},
			wantStatus: http.StatusBadRequest,
			wantJSON:   `{"error":{"code":"InvalidParameter","message":"The request failed because the source file for the asset referenced in 'content[1].audio_url.url' could not be downloaded. Request id: request-ark-test","param":"content[1].audio_url.url","type":"BadRequest"}}`,
		},
		{
			name: "platform internal error",
			taskError: &dto.TaskError{
				Code:       "task_persist_failed",
				Message:    "database connection details",
				StatusCode: http.StatusInternalServerError,
				LocalError: true,
			},
			wantStatus: http.StatusInternalServerError,
			wantJSON:   `{"error":{"code":"InternalServiceError","message":"The service encountered an internal error.","type":"InternalServerError"}}`,
		},
		{
			name: "official capacity error",
			taskError: &dto.TaskError{
				Code:       "get_channel_failed",
				Message:    "分组 vip 下没有可用渠道",
				StatusCode: http.StatusTooManyRequests,
				LocalError: true,
			},
			wantStatus: http.StatusTooManyRequests,
			wantJSON:   `{"error":{"code":"ServerOverloaded","message":"No upstream capacity is currently available for this group. Please try again later.","type":"TooManyRequests"}}`,
		},
		{
			name: "unstructured upstream error uses official fallback code",
			taskError: &dto.TaskError{
				Code:       "fail_to_fetch_task",
				Message:    "upstream gateway unavailable",
				StatusCode: http.StatusBadGateway,
			},
			wantStatus: http.StatusBadGateway,
			wantJSON:   `{"error":{"code":"InternalServiceError","message":"upstream gateway unavailable","type":"InternalServerError"}}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/ark/api/v3/contents/generations/tasks", nil)
			c.Set(common.RequestIdKey, "request-ark-test")

			respondTaskError(c, tt.taskError)

			assert.Equal(t, tt.wantStatus, recorder.Code)
			assert.JSONEq(t, tt.wantJSON, recorder.Body.String())
			assert.Len(t, gjson.Parse(recorder.Body.String()).Map(), 1)
			assert.NotContains(t, recorder.Body.String(), "request_id")
			assert.NotContains(t, recorder.Body.String(), "data")
		})
	}
}

func TestRespondTaskErrorUsesAssetNotFoundParameter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/ark/api/v3/contents/generations/tasks", nil)

	param := "content[0].image_url.url"
	message := fmt.Sprintf("The parameter `%s` specified in the request is not valid: The specified asset asset-20260904140951-6mqm4 is not found. Request id: request-missing-asset", param)
	respondTaskError(c, &dto.TaskError{
		Code:       "asset_not_found",
		Message:    message,
		ArkParam:   param,
		StatusCode: http.StatusBadRequest,
		LocalError: true,
	})

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Equal(t, "InvalidParameter", gjson.Get(recorder.Body.String(), "error.code").String())
	assert.Equal(t, message, gjson.Get(recorder.Body.String(), "error.message").String())
	assert.Equal(t, param, gjson.Get(recorder.Body.String(), "error.param").String())
	assert.Equal(t, "BadRequest", gjson.Get(recorder.Body.String(), "error.type").String())
}

func TestDeleteVolcArkVideoTaskHonorsArkVisibleStatus(t *testing.T) {
	db := setupVolcArkTaskDeleteTestDB(t)
	now := time.Now().Unix()
	tests := []struct {
		name       string
		status     model.TaskStatus
		data       string
		wantStatus int
	}{
		{name: "not started", status: model.TaskStatusNotStart, wantStatus: http.StatusConflict},
		{name: "submitted", status: model.TaskStatusSubmitted, wantStatus: http.StatusConflict},
		{name: "queued", status: model.TaskStatusQueued, wantStatus: http.StatusConflict},
		{name: "running", status: model.TaskStatusInProgress, wantStatus: http.StatusConflict},
		{name: "cancelled", status: model.TaskStatusFailure, data: `{"status":"cancelled"}`, wantStatus: http.StatusConflict},
		{name: "succeeded", status: model.TaskStatusSuccess, wantStatus: http.StatusNoContent},
		{name: "failed", status: model.TaskStatusFailure, data: `{"status":"failed"}`, wantStatus: http.StatusNoContent},
		{name: "expired", status: model.TaskStatusFailure, data: `{"status":"expired"}`, wantStatus: http.StatusNoContent},
	}

	for index, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			task := model.Task{
				TaskID:    fmt.Sprintf("cgt-delete-%d", index),
				UserId:    71,
				Status:    tt.status,
				CreatedAt: now,
				PrivateData: model.TaskPrivateData{
					TokenId:        701,
					VolcArkContext: &model.VolcArkTaskContext{},
				},
				Data: []byte(tt.data),
			}
			require.NoError(t, db.Create(&task).Error)

			recorder := deleteVolcArkTaskForTest(task.TaskID, task.UserId, task.PrivateData.TokenId)
			assert.Equal(t, tt.wantStatus, recorder.Code)
			if tt.wantStatus == http.StatusNoContent {
				assert.Empty(t, recorder.Body.String())
			} else {
				assert.Equal(t, "InvalidAction.RunningTaskDeletion", gjson.Get(recorder.Body.String(), "error.code").String())
				assert.Equal(t, "Cannot delete task `"+task.TaskID+"` because it is currently running. Request id: req-delete-test", gjson.Get(recorder.Body.String(), "error.message").String())
				assert.Equal(t, "", gjson.Get(recorder.Body.String(), "error.param").String())
				assert.Equal(t, "Conflict", gjson.Get(recorder.Body.String(), "error.type").String())
			}

			var persisted model.Task
			require.NoError(t, db.First(&persisted, task.ID).Error)
			assert.Equal(t, tt.status, persisted.Status)
			var deletionCount int64
			require.NoError(t, db.Model(&model.VolcArkTaskDeletion{}).Where("task_record_id = ?", task.ID).Count(&deletionCount).Error)
			if tt.wantStatus == http.StatusNoContent {
				assert.EqualValues(t, 1, deletionCount)
			} else {
				assert.Zero(t, deletionCount)
			}
		})
	}
}

func TestDeleteVolcArkVideoTaskReturnsNotFoundOutsideTokenAndAfterDeletion(t *testing.T) {
	db := setupVolcArkTaskDeleteTestDB(t)
	now := time.Now().Unix()
	task := model.Task{
		TaskID:    "cgt-delete-visible",
		UserId:    72,
		Status:    model.TaskStatusSuccess,
		CreatedAt: now,
		PrivateData: model.TaskPrivateData{
			TokenId:        702,
			VolcArkContext: &model.VolcArkTaskContext{},
		},
	}
	require.NoError(t, db.Create(&task).Error)

	crossToken := deleteVolcArkTaskForTest(task.TaskID, task.UserId, 703)
	assert.Equal(t, http.StatusNotFound, crossToken.Code)
	assertVolcArkTaskNotFound(t, crossToken, task.TaskID)

	firstDelete := deleteVolcArkTaskForTest(task.TaskID, task.UserId, task.PrivateData.TokenId)
	assert.Equal(t, http.StatusNoContent, firstDelete.Code)
	repeatedDelete := deleteVolcArkTaskForTest(task.TaskID, task.UserId, task.PrivateData.TokenId)
	assert.Equal(t, http.StatusNotFound, repeatedDelete.Code)
	assertVolcArkTaskNotFound(t, repeatedDelete, task.TaskID)
}

func assertVolcArkTaskNotFound(t *testing.T, recorder *httptest.ResponseRecorder, taskID string) {
	t.Helper()
	assert.Equal(t, "NotFound.TaskId", gjson.Get(recorder.Body.String(), "error.code").String())
	assert.Equal(t, "The specified Task "+taskID+" is not found.", gjson.Get(recorder.Body.String(), "error.message").String())
	assert.Equal(t, "", gjson.Get(recorder.Body.String(), "error.param").String())
	assert.Equal(t, "NotFound", gjson.Get(recorder.Body.String(), "error.type").String())
}

func setupVolcArkTaskDeleteTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	originalDB := model.DB
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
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
	return db
}

func deleteVolcArkTaskForTest(taskID string, userID int, tokenID int) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodDelete, "/ark/api/v3/contents/generations/tasks/"+taskID, nil)
	c.Params = gin.Params{{Key: "task_id", Value: taskID}}
	c.Set("id", userID)
	c.Set("token_id", tokenID)
	c.Set(common.RequestIdKey, "req-delete-test")
	DeleteVolcArkVideoTask(c)
	c.Writer.WriteHeaderNow()
	return recorder
}
