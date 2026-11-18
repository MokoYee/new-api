package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnifiedVideoMaterialErrorInternalCauseClassification(t *testing.T) {
	clientErr := invalidUnifiedVideoMaterialRequest(fmt.Errorf("invalid field"))
	assert.NoError(t, clientErr.InternalCause())

	upstreamErr := unifiedVideoMaterialUpstreamError("asset_create_failed", "create failed", &videoMaterialAdapterError{
		StatusCode:      http.StatusBadRequest,
		Cause:           fmt.Errorf("upstream rejected request"),
		UpstreamCode:    "InvalidParameter",
		UpstreamMessage: "invalid source URL",
	})
	assert.NoError(t, upstreamErr.InternalCause())
	assert.Equal(t, "InvalidParameter", upstreamErr.Code)
	assert.Equal(t, "invalid source URL", upstreamErr.Message)

	storageCause := fmt.Errorf("database unavailable")
	storageErr := unifiedVideoMaterialStorageError("asset_state_save_failed", "save failed", storageCause)
	assert.ErrorIs(t, storageErr.InternalCause(), storageCause)
}

func TestUnifiedVideoMaterialNoUpstreamResponseUsesPublicMessage(t *testing.T) {
	const address = "https://provider.example.com/private/assetGet"
	const publicMessage = "The asset could not be queried. Please try again later."
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded, io.EOF, io.ErrUnexpectedEOF} {
		t.Run(cause.Error(), func(t *testing.T) {
			upstream := &videoMaterialAdapterError{
				Cause: &url.Error{Op: "Post", URL: address, Err: cause}, OutcomeUnknown: true,
			}
			materialErr := unifiedVideoMaterialUpstreamError("asset_get_failed", publicMessage, upstream)
			assert.Equal(t, http.StatusBadGateway, materialErr.StatusCode)
			assert.Equal(t, "asset_get_failed", materialErr.Code)
			assert.Equal(t, publicMessage, materialErr.Message)
			assert.Same(t, upstream, materialErr.Cause)
			assert.Contains(t, materialErr.Cause.Error(), address)
			assert.Nil(t, materialErr.UpstreamResponse())
		})
	}
}

func TestUnifiedVideoMaterialErrorClientStatusCodeMapping(t *testing.T) {
	t.Parallel()

	upstreamErr := unifiedVideoMaterialUpstreamError("asset_create_failed", "create failed", &videoMaterialAdapterError{
		StatusCode:      http.StatusBadGateway,
		Cause:           fmt.Errorf("upstream rejected request"),
		UpstreamCode:    "QuotaWriteQPMExceeded",
		UpstreamMessage: "Create asset rate limit exceeded, please retry later.",
	})

	testCases := []struct {
		name     string
		mapping  string
		expected int
	}{
		{
			name:     "map by upstream error code keyword",
			mapping:  `{"502":{"code":"429","keywords":["QuotaWriteQPMExceeded"]}}`,
			expected: http.StatusTooManyRequests,
		},
		{
			name:     "map by upstream message keyword",
			mapping:  `{"502":{"code":"429","keywords":["RATE LIMIT EXCEEDED"]}}`,
			expected: http.StatusTooManyRequests,
		},
		{
			name:     "keep status when keyword does not match",
			mapping:  `{"502":{"code":"429","keywords":["context window"]}}`,
			expected: http.StatusBadGateway,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, testCase.expected, upstreamErr.ClientStatusCode(testCase.mapping))
		})
	}

	internalErr := newUnifiedVideoMaterialError(
		"asset_state_save_failed",
		"The asset state could not be saved.",
		http.StatusBadGateway,
		fmt.Errorf("database unavailable"),
	)
	assert.Equal(t, http.StatusBadGateway, internalErr.ClientStatusCode(`{"502":"429"}`))

	// 平台等待状态即使关联了上游错误，也不能透传该错误报文并覆盖任务的 429。
	upstreamCause := &videoMaterialAdapterError{StatusCode: http.StatusBadGateway, ResponseBody: []byte(`{"error":"temporary failure"}`), OutcomeUnknown: true}
	waitingErr := newUnifiedVideoMaterialError("asset_repair_in_progress", "Please retry later.", http.StatusTooManyRequests, upstreamCause)
	assert.Nil(t, waitingErr.UpstreamResponse())
	assert.Equal(t, http.StatusTooManyRequests, waitingErr.ClientStatusCode(""))
}

func TestUnifiedVideoMaterialGroupTypeKeepsLivenessCreationRestrictedToValidation(t *testing.T) {
	groupType, err := normalizeUnifiedVideoMaterialGroupFilterType("livenessface", "Filter.GroupType")
	require.NoError(t, err)
	assert.Equal(t, model.VideoAssetGroupTypeLivenessFace, groupType)

	_, err = normalizeUnifiedVideoMaterialGroupType("LivenessFace", "GroupType")
	require.ErrorContains(t, err, "must be AIGC")
}

func TestUnifiedVideoMaterialAssetPublicURLUsesRegisteredAdapterResponse(t *testing.T) {
	tests := []struct {
		name     string
		asset    *model.VideoAsset
		expected string
	}{
		{
			name: "turbo response",
			asset: &model.VideoAsset{
				PublicAssetID: "asset-public-turbo", Provider: model.VideoAssetProviderTurboVideo,
				UpstreamAssetURL: "asset://upstream-turbo",
				RawResponse:      `{"id":"upstream-turbo","url":"https://assets.example.com/turbo.png?signature=one"}`,
			},
			expected: "https://assets.example.com/turbo.png?signature=one",
		},
		{
			name: "vvdance stored url",
			asset: &model.VideoAsset{
				PublicAssetID: "asset-public-vvdance", Provider: model.VideoAssetProviderVVDance,
				UpstreamAssetURL: "https://assets.example.com/vvdance.png?signature=two",
			},
			expected: "https://assets.example.com/vvdance.png?signature=two",
		},
		{
			name: "ecloud response",
			asset: &model.VideoAsset{
				PublicAssetID: "asset-public-ecloud", Provider: model.VideoAssetProviderECloudDance,
				UpstreamAssetURL: "asset://upstream-ecloud",
				RawResponse:      `{"state":"OK","body":{"assetId":"upstream-ecloud","assetUrl":"https://assets.example.com/ecloud.png?signature=three","status":"ACTIVE"}}`,
			},
			expected: "https://assets.example.com/ecloud.png?signature=three",
		},
		{
			name: "byteplus response",
			asset: &model.VideoAsset{
				PublicAssetID: "asset-public-byteplus", Provider: model.VideoAssetProviderBytePlusDance,
				UpstreamAssetURL: "asset://upstream-byteplus",
				RawResponse:      `{"ResponseMetadata":{"RequestId":"request-one"},"Result":{"Id":"upstream-byteplus","URL":"https://assets.example.com/byteplus.png?signature=four","Status":"Active"}}`,
			},
			expected: "https://assets.example.com/byteplus.png?signature=four",
		},
		{
			name: "seedanceBearer response",
			asset: &model.VideoAsset{
				PublicAssetID: "asset-public-seedance", Provider: model.VideoAssetProviderSeedanceBearer,
				UpstreamAssetURL: "asset://upstream-seedance",
				RawResponse:      `{"ResponseMetadata":{"RequestId":"request-seedance"},"Result":{"Id":"upstream-seedance","URL":"https://assets.example.com/seedanceBearer.png?signature=six","Status":"Active"}}`,
			},
			expected: "https://assets.example.com/seedanceBearer.png?signature=six",
		},
		{
			name: "upstream id is hidden",
			asset: &model.VideoAsset{
				PublicAssetID: "asset-public-fallback", Provider: model.VideoAssetProviderTurboVideo,
				UpstreamAssetURL: "asset://upstream-secret",
				RawResponse:      `{"url":"asset://upstream-secret"}`,
			},
			expected: "asset://asset-public-fallback",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.expected, UnifiedVideoMaterialAssetPublicURL(test.asset))
		})
	}
}

func setupUnifiedVideoMaterialTestDB(t *testing.T) {
	t.Helper()
	setupVVDanceAssetTestDB(t)
	previousRedisEnabled := common.RedisEnabled
	common.RedisEnabled = false
	require.NoError(t, model.DB.AutoMigrate(
		&model.MaterialLibrary{}, &model.MaterialLibraryChannel{}, &model.VideoAssetGroup{}, &model.VideoAssetGroupMaterialBinding{},
		&model.VideoAssetFallbackGroup{}, &model.VideoAssetBinding{}, &model.VideoAssetCreationAttempt{},
		&model.User{}, &model.VideoMaterialLog{},
	))
	t.Cleanup(func() {
		// 日志仍使用当前内存库，等待异步写入结束再由基础夹具恢复全局句柄。
		require.Eventually(t, func() bool { return gopool.WorkerCount() == 0 }, 3*time.Second, 10*time.Millisecond)
		common.RedisEnabled = previousRedisEnabled
	})
}

func newUnifiedVideoMaterialTestContext(t *testing.T, tokenID int, group string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=CreateAsset&Version=2024-01-01", nil)
	ctx.Set("id", 7)
	ctx.Set("token_id", tokenID)
	common.SetContextKey(ctx, constant.ContextKeyUserQuota, 1)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, group)
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, group)
	return ctx
}

func TestUnifiedVideoMaterialCreateRateLimitIsSharedByUser(t *testing.T) {
	previousRedisEnabled := common.RedisEnabled
	previousRedisClient := common.RDB
	redisServer := miniredis.RunT(t)
	redisClient := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	common.RedisEnabled = true
	common.RDB = redisClient
	t.Cleanup(func() {
		_ = redisClient.Close()
		common.RedisEnabled = previousRedisEnabled
		common.RDB = previousRedisClient
	})

	firstToken := newUnifiedVideoMaterialTestContext(t, 101, "default")
	common.SetContextKey(firstToken, constant.ContextKeyVideoMaterialRPM, 2)
	require.Nil(t, checkUnifiedVideoMaterialCreateRateLimit(firstToken))

	secondToken := newUnifiedVideoMaterialTestContext(t, 102, "default")
	common.SetContextKey(secondToken, constant.ContextKeyVideoMaterialRPM, 2)
	require.Nil(t, checkUnifiedVideoMaterialCreateRateLimit(secondToken))

	limited := newUnifiedVideoMaterialTestContext(t, 103, "default")
	common.SetContextKey(limited, constant.ContextKeyVideoMaterialRPM, 2)
	rateLimitErr := checkUnifiedVideoMaterialCreateRateLimit(limited)
	require.Error(t, rateLimitErr)
	assert.Equal(t, "QuotaWriteQPMExceeded", rateLimitErr.Code)
	assert.Equal(t, http.StatusTooManyRequests, rateLimitErr.StatusCode)
	assert.Equal(t, "Create asset rate limit exceeded, please retry later.", rateLimitErr.Message)
	assert.NotEmpty(t, limited.Writer.Header().Get("Retry-After"))

	otherUser := newUnifiedVideoMaterialTestContext(t, 104, "default")
	otherUser.Set("id", 8)
	common.SetContextKey(otherUser, constant.ContextKeyVideoMaterialRPM, 2)
	require.Nil(t, checkUnifiedVideoMaterialCreateRateLimit(otherUser))

	unlimited := newUnifiedVideoMaterialTestContext(t, 105, "default")
	common.SetContextKey(unlimited, constant.ContextKeyVideoMaterialRPM, 0)
	require.Nil(t, checkUnifiedVideoMaterialCreateRateLimit(unlimited))
}

func TestUnifiedVideoMaterialCreateRateLimitFailsClosedWhenRedisIsUnavailable(t *testing.T) {
	previousRedisEnabled := common.RedisEnabled
	previousRedisClient := common.RDB
	common.RedisEnabled = true
	common.RDB = nil
	t.Cleanup(func() {
		common.RedisEnabled = previousRedisEnabled
		common.RDB = previousRedisClient
	})

	ctx := newUnifiedVideoMaterialTestContext(t, 106, "default")
	common.SetContextKey(ctx, constant.ContextKeyVideoMaterialRPM, 1)
	rateLimitErr := checkUnifiedVideoMaterialCreateRateLimit(ctx)

	require.Error(t, rateLimitErr)
	assert.Equal(t, "InternalError", rateLimitErr.Code)
	assert.Equal(t, http.StatusServiceUnavailable, rateLimitErr.StatusCode)
	assert.Error(t, rateLimitErr.InternalCause())
}

func insertUnifiedTurboChannel(t *testing.T, id int, baseURL, group string, multiKey bool) {
	t.Helper()
	setting, err := common.Marshal(relaydto.ChannelSettings{AssetBaseURL: baseURL})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.Channel{
		Id:      id,
		Type:    constant.ChannelTypeTurboVideo,
		Key:     "upstream-key",
		Status:  common.ChannelStatusEnabled,
		Name:    "turbo-material",
		Group:   group,
		Setting: common.GetPointer(string(setting)),
		ChannelInfo: model.ChannelInfo{
			IsMultiKey: multiKey,
		},
	}).Error)
}

func insertUnifiedSeedanceBearerChannel(t *testing.T, id int, baseURL, group string) {
	t.Helper()
	setting, err := common.Marshal(relaydto.ChannelSettings{AssetProjectName: "default"})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.Channel{
		Id:      id,
		Type:    constant.ChannelTypeSeedanceBearer,
		Key:     "sk-seedance-test",
		Status:  common.ChannelStatusEnabled,
		Name:    "seedance-material",
		BaseURL: common.GetPointer(baseURL),
		Group:   group,
		Setting: common.GetPointer(string(setting)),
	}).Error)
}

func TestUnifiedVideoMaterialCreateGroupIsIdempotent(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/api/v1/groups", r.URL.Path)
		_, _ = w.Write([]byte(`{"id":"upstream-idempotent-group"}`))
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 81, server.URL, "default", false)
	request := dto.VolcArkCreateAssetGroupRequest{Name: "campaign", Description: "demo"}

	firstContext := newUnifiedVideoMaterialTestContext(t, 801, "default")
	firstContext.Request.Header.Set(videoMaterialIdempotencyHeader, "group-request-1")
	firstGroup, materialErr := CreateUnifiedVideoAssetGroup(firstContext, request)
	require.Nil(t, materialErr)

	secondContext := newUnifiedVideoMaterialTestContext(t, 801, "default")
	secondContext.Request.Header.Set(videoMaterialIdempotencyHeader, "group-request-1")
	secondGroup, materialErr := CreateUnifiedVideoAssetGroup(secondContext, request)
	require.Nil(t, materialErr)
	require.Equal(t, firstGroup.PublicGroupID, secondGroup.PublicGroupID)
	assert.Equal(t, int32(1), upstreamCalls.Load())
	replayInfo, found := common.GetContextKeyType[UnifiedVideoMaterialIdempotencyLogInfo](secondContext, constant.ContextKeyVideoMaterialIdempotencyLogInfo)
	require.True(t, found)
	assert.Equal(t, videoMaterialIdempotencyResultReplayed, replayInfo.Result)
	assert.Equal(t, firstGroup.PublicGroupID, replayInfo.ExistingPublicGroupID)
	assert.Equal(t, model.VideoAssetGroupStatusActive, replayInfo.ExistingStatus)
	assert.Equal(t, firstGroup.CreatedAt, replayInfo.ExistingCreatedAt)

	conflictContext := newUnifiedVideoMaterialTestContext(t, 801, "default")
	conflictContext.Request.Header.Set(videoMaterialIdempotencyHeader, "group-request-1")
	conflictGroup, materialErr := CreateUnifiedVideoAssetGroup(conflictContext, dto.VolcArkCreateAssetGroupRequest{Name: "different"})
	require.Nil(t, conflictGroup)
	require.NotNil(t, materialErr)
	assert.Equal(t, "idempotency_key_conflict", materialErr.Code)
	assert.Equal(t, http.StatusConflict, materialErr.StatusCode)
	assert.Equal(t, int32(1), upstreamCalls.Load())
	conflictInfo, found := common.GetContextKeyType[UnifiedVideoMaterialIdempotencyLogInfo](conflictContext, constant.ContextKeyVideoMaterialIdempotencyLogInfo)
	require.True(t, found)
	assert.Equal(t, videoMaterialIdempotencyResultConflict, conflictInfo.Result)
	assert.Equal(t, firstGroup.PublicGroupID, conflictInfo.ExistingPublicGroupID)
}

func TestConcurrentUnifiedVideoMaterialCreateGroupCallsUpstreamOnce(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	firstUpstreamCall := make(chan struct{})
	releaseFirstCall := make(chan struct{})
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := upstreamCalls.Add(1)
		if call == 1 {
			close(firstUpstreamCall)
			<-releaseFirstCall
		}
		_, _ = w.Write([]byte(`{"id":"upstream-concurrent-group"}`))
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 83, server.URL, "default", false)
	request := dto.VolcArkCreateAssetGroupRequest{Name: "concurrent"}

	firstContext := newUnifiedVideoMaterialTestContext(t, 803, "default")
	firstContext.Request.Header.Set(videoMaterialIdempotencyHeader, "group-concurrent-request")
	firstResult := make(chan *model.VideoAssetGroup, 1)
	firstError := make(chan *UnifiedVideoMaterialError, 1)
	go func() {
		group, materialErr := CreateUnifiedVideoAssetGroup(firstContext, request)
		firstResult <- group
		firstError <- materialErr
	}()
	<-firstUpstreamCall

	secondContext := newUnifiedVideoMaterialTestContext(t, 803, "default")
	secondContext.Request.Header.Set(videoMaterialIdempotencyHeader, "group-concurrent-request")
	secondGroup, materialErr := CreateUnifiedVideoAssetGroup(secondContext, request)
	require.Nil(t, secondGroup)
	require.NotNil(t, materialErr)
	assert.Equal(t, "idempotency_request_in_progress", materialErr.Code)
	assert.Equal(t, int32(1), upstreamCalls.Load())
	inProgressInfo, found := common.GetContextKeyType[UnifiedVideoMaterialIdempotencyLogInfo](secondContext, constant.ContextKeyVideoMaterialIdempotencyLogInfo)
	require.True(t, found)
	assert.Equal(t, videoMaterialIdempotencyResultInProgress, inProgressInfo.Result)
	assert.NotEmpty(t, inProgressInfo.ExistingPublicGroupID)
	assert.Equal(t, model.VideoAssetGroupStatusCreating, inProgressInfo.ExistingStatus)

	close(releaseFirstCall)
	require.Nil(t, <-firstError)
	createdGroup := <-firstResult
	require.NotNil(t, createdGroup)

	retryContext := newUnifiedVideoMaterialTestContext(t, 803, "default")
	retryContext.Request.Header.Set(videoMaterialIdempotencyHeader, "group-concurrent-request")
	replayedGroup, materialErr := CreateUnifiedVideoAssetGroup(retryContext, request)
	require.Nil(t, materialErr)
	require.Equal(t, createdGroup.PublicGroupID, replayedGroup.PublicGroupID)
	assert.Equal(t, int32(1), upstreamCalls.Load())
}

func TestUnifiedVideoMaterialCreateAssetIsIdempotent(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var assetCreateCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/groups":
			_, _ = w.Write([]byte(`{"id":"upstream-group"}`))
		case "/api/v1/assets":
			assetCreateCalls.Add(1)
			_, _ = w.Write([]byte(`{"id":"upstream-idempotent-asset","status":"completed"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 82, server.URL, "default", false)
	groupContext := newUnifiedVideoMaterialTestContext(t, 802, "default")
	group, materialErr := CreateUnifiedVideoAssetGroup(groupContext, dto.VolcArkCreateAssetGroupRequest{Name: "campaign"})
	require.Nil(t, materialErr)
	request := dto.VolcArkCreateAssetRequest{
		GroupID: group.PublicGroupID,
		Name:    "reference",
		URL:     "https://cdn.example.com/reference.png",
	}

	firstContext := newUnifiedVideoMaterialTestContext(t, 802, "default")
	firstContext.Request.Header.Set(videoMaterialIdempotencyHeader, "asset-request-1")
	firstRecord, materialErr := CreateUnifiedVideoAsset(firstContext, request)
	require.Nil(t, materialErr)

	secondContext := newUnifiedVideoMaterialTestContext(t, 802, "default")
	common.SetContextKey(secondContext, constant.ContextKeyUserQuota, 0)
	secondContext.Request.Header.Set(videoMaterialIdempotencyHeader, "asset-request-1")
	secondRecord, materialErr := CreateUnifiedVideoAsset(secondContext, request)
	require.Nil(t, materialErr)
	require.Equal(t, firstRecord.Asset.PublicAssetID, secondRecord.Asset.PublicAssetID)
	assert.Equal(t, int32(1), assetCreateCalls.Load())
	replayInfo, found := common.GetContextKeyType[UnifiedVideoMaterialIdempotencyLogInfo](secondContext, constant.ContextKeyVideoMaterialIdempotencyLogInfo)
	require.True(t, found)
	assert.Equal(t, videoMaterialIdempotencyResultReplayed, replayInfo.Result)
	assert.Equal(t, firstRecord.Asset.PublicAssetID, replayInfo.ExistingPublicAssetID)
	assert.Equal(t, group.PublicGroupID, replayInfo.ExistingPublicGroupID)
	assert.Equal(t, firstRecord.Asset.Status, replayInfo.ExistingStatus)
	assert.Equal(t, firstRecord.Asset.CreatedAt, replayInfo.ExistingCreatedAt)

	conflictContext := newUnifiedVideoMaterialTestContext(t, 802, "default")
	conflictContext.Request.Header.Set(videoMaterialIdempotencyHeader, "asset-request-1")
	conflictingRequest := request
	conflictingRequest.URL = "https://cdn.example.com/other.png"
	conflictRecord, materialErr := CreateUnifiedVideoAsset(conflictContext, conflictingRequest)
	require.Nil(t, conflictRecord)
	require.NotNil(t, materialErr)
	assert.Equal(t, "idempotency_key_conflict", materialErr.Code)
	assert.Equal(t, http.StatusConflict, materialErr.StatusCode)
	assert.Equal(t, int32(1), assetCreateCalls.Load())
	conflictInfo, found := common.GetContextKeyType[UnifiedVideoMaterialIdempotencyLogInfo](conflictContext, constant.ContextKeyVideoMaterialIdempotencyLogInfo)
	require.True(t, found)
	assert.Equal(t, videoMaterialIdempotencyResultConflict, conflictInfo.Result)
	assert.Equal(t, firstRecord.Asset.PublicAssetID, conflictInfo.ExistingPublicAssetID)

	// 同一个幂等键重放不会新增创建历史，主绑定快照关联同一次激活。
	var attempts []model.VideoAssetCreationAttempt
	require.NoError(t, model.DB.Where("public_asset_id = ?", firstRecord.Asset.PublicAssetID).Find(&attempts).Error)
	require.Len(t, attempts, 1)
	assert.Equal(t, model.VideoAssetCreationOperationCreate, attempts[0].Operation)
	assert.Equal(t, model.VideoAssetCreationStatusActive, attempts[0].Status)
	assert.Equal(t, firstRecord.Asset.CreationAttemptID, attempts[0].ID)
	assert.Positive(t, attempts[0].CreateStartedAt)
	assert.GreaterOrEqual(t, attempts[0].FirstActiveAt, attempts[0].CreateStartedAt)
	assert.Equal(t, attempts[0].FirstActiveAt, attempts[0].FinishedAt)
	assert.Positive(t, attempts[0].BindingID)
}

func TestUnifiedVideoMaterialCreatesSeedanceBearerVideoAndAudioAssets(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var assetCreateCalls atomic.Int32
	var createdAssetTypes []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"group-upstream"}}`)
		case "CreateAsset":
			var request seedanceBearerCreateAssetRequest
			require.NoError(t, common.DecodeJson(r.Body, &request))
			createdAssetTypes = append(createdAssetTypes, request.AssetType)
			assetID := fmt.Sprintf("asset-upstream-%d", assetCreateCalls.Add(1))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"`+assetID+`"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useSeedanceBearerMaterialTestClient(t, server)
	insertUnifiedSeedanceBearerChannel(t, 84, server.URL, "default")

	group, materialErr := CreateUnifiedVideoAssetGroup(
		newUnifiedVideoMaterialTestContext(t, 804, "default"),
		dto.VolcArkCreateAssetGroupRequest{Name: "campaign"},
	)
	require.Nil(t, materialErr)
	assert.True(t, strings.HasPrefix(group.PublicGroupID, "group-"))
	assert.NotEqual(t, "group-upstream", group.PublicGroupID)
	assert.Equal(t, "group-upstream", group.UpstreamGroupID)

	for _, request := range []dto.VolcArkCreateAssetRequest{
		{GroupID: group.PublicGroupID, Name: "reference-video", URL: "https://cdn.example.com/reference.mp4", AssetType: "Video"},
		{GroupID: group.PublicGroupID, Name: "reference-audio", URL: "https://cdn.example.com/reference.mp3", AssetType: "Audio"},
	} {
		record, createErr := CreateUnifiedVideoAsset(newUnifiedVideoMaterialTestContext(t, 804, "default"), request)
		require.Nil(t, createErr)
		require.NotNil(t, record)
		require.NotNil(t, record.Group)
		assert.Equal(t, request.AssetType, record.Asset.AssetType)
		assert.Equal(t, group.PublicGroupID, record.Group.PublicGroupID)
		assert.Equal(t, model.VideoAssetProviderSeedanceBearer, record.Asset.Provider)
		assert.True(t, strings.HasPrefix(record.Asset.PublicAssetID, "asset-"))
		assert.NotEqual(t, record.Asset.UpstreamAssetID, record.Asset.PublicAssetID)
	}

	assert.Equal(t, []string{"Video", "Audio"}, createdAssetTypes)
	assert.Equal(t, int32(2), assetCreateCalls.Load())
	var assetCount int64
	require.NoError(t, model.DB.Model(&model.VideoAsset{}).Count(&assetCount).Error)
	assert.Equal(t, int64(2), assetCount)
}

func TestUnifiedVideoMaterialArkSeedanceBearerUsesPlatformPublicIDs(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"group-seedance-upstream"}}`)
		case "CreateAsset":
			var request seedanceBearerCreateAssetRequest
			require.NoError(t, common.DecodeJson(r.Body, &request))
			assert.Equal(t, "group-seedance-upstream", request.GroupID)
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"asset-seedance-upstream"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useSeedanceBearerMaterialTestClient(t, server)
	insertUnifiedSeedanceBearerChannel(t, 85, server.URL, "default")

	ctx := newUnifiedVideoMaterialTestContext(t, 805, "default")
	common.SetContextKey(ctx, constant.ContextKeyUnifiedVideoMaterial, true)
	group, materialErr := CreateUnifiedVideoAssetGroup(ctx, dto.VolcArkCreateAssetGroupRequest{Name: "campaign"})
	require.Nil(t, materialErr)
	require.NotNil(t, group)
	assert.True(t, strings.HasPrefix(group.PublicGroupID, "group-"))
	assert.NotEqual(t, "group-seedance-upstream", group.PublicGroupID)
	assert.Equal(t, "group-seedance-upstream", group.UpstreamGroupID)

	storedGroup, found, err := model.GetVideoAssetGroupByTokenAndPublicID(805, group.PublicGroupID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, group.ID, storedGroup.ID)
	assert.Equal(t, group.PublicGroupID, storedGroup.PublicGroupID)

	assetCtx := newUnifiedVideoMaterialTestContext(t, 805, "default")
	common.SetContextKey(assetCtx, constant.ContextKeyUnifiedVideoMaterial, true)
	record, materialErr := CreateUnifiedVideoAsset(assetCtx, dto.VolcArkCreateAssetRequest{
		GroupID: group.PublicGroupID,
		Name:    "reference",
		URL:     "https://cdn.example.com/reference.png",
	})
	require.Nil(t, materialErr)
	require.NotNil(t, record)
	assert.True(t, strings.HasPrefix(record.Asset.PublicAssetID, "asset-"))
	assert.NotEqual(t, "asset-seedance-upstream", record.Asset.PublicAssetID)
	assert.Equal(t, "asset-seedance-upstream", record.Asset.UpstreamAssetID)

	storedAsset, found, err := model.GetVideoAssetByTokenAndPublicID(805, record.Asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, record.Asset.ID, storedAsset.ID)
	assert.Equal(t, record.Asset.PublicAssetID, storedAsset.PublicAssetID)
	assert.Equal(t, "asset-seedance-upstream", storedAsset.UpstreamAssetID)
}

func TestUnifiedVideoMaterialFailedIdempotencyReplayRecordsExistingAsset(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	request := dto.VolcArkCreateAssetRequest{
		Name:      "reference",
		URL:       "https://cdn.example.com/failed.png",
		AssetType: "Image",
	}
	ctx := newUnifiedVideoMaterialTestContext(t, 807, "default")
	ctx.Request.Header.Set(videoMaterialIdempotencyHeader, "failed-asset-request")
	idempotencyKey, fingerprint, materialErr := unifiedVideoMaterialIdempotency(ctx, videoMaterialOperationCreateAsset, dto.VolcArkCreateAssetRequest{
		Name: request.Name, URL: request.URL, AssetType: request.AssetType, ProjectName: model.VideoAssetDefaultProjectName,
	})
	require.Nil(t, materialErr)
	require.NoError(t, model.DB.Create(&model.VideoAsset{
		PublicAssetID:      "asset-failed-idempotency",
		UserID:             7,
		TokenID:            807,
		IdempotencyKey:     idempotencyKey,
		RequestFingerprint: fingerprint,
		ProjectName:        model.VideoAssetDefaultProjectName,
		ChannelID:          81,
		Provider:           model.VideoAssetProviderTurboVideo,
		AssetType:          "Image",
		Status:             "failed",
		DisplayName:        request.Name,
		SourceURL:          request.URL,
		CreatedAt:          1_786_432_570,
	}).Error)

	record, materialErr := CreateUnifiedVideoAsset(ctx, request)

	require.Nil(t, record)
	require.NotNil(t, materialErr)
	assert.Equal(t, "idempotency_request_failed", materialErr.Code)
	info, found := common.GetContextKeyType[UnifiedVideoMaterialIdempotencyLogInfo](ctx, constant.ContextKeyVideoMaterialIdempotencyLogInfo)
	require.True(t, found)
	assert.Equal(t, videoMaterialIdempotencyResultFailed, info.Result)
	assert.Equal(t, "asset-failed-idempotency", info.ExistingPublicAssetID)
	assert.Equal(t, "failed", info.ExistingStatus)
	assert.Equal(t, int64(1_786_432_570), info.ExistingCreatedAt)
}

func TestUnifiedVideoMaterialCreateAssetRejectsNonPositiveUserQuota(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls.Add(1)
		http.Error(w, "unexpected upstream call", http.StatusInternalServerError)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 84, server.URL, "default", false)
	ctx := newUnifiedVideoMaterialTestContext(t, 804, "default")
	common.SetContextKey(ctx, constant.ContextKeyUserQuota, 0)

	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		Name: "reference",
		URL:  "https://cdn.example.com/reference.png",
	})

	require.Nil(t, record)
	require.NotNil(t, materialErr)
	assert.Equal(t, "insufficient_user_quota", materialErr.Code)
	assert.Equal(t, http.StatusForbidden, materialErr.StatusCode)
	assert.Equal(t, "The user account balance is insufficient.", materialErr.Message)
	assert.Zero(t, upstreamCalls.Load())
	var assetCount int64
	require.NoError(t, model.DB.Model(&model.VideoAsset{}).Count(&assetCount).Error)
	assert.Zero(t, assetCount)
}

func TestUnifiedVideoMaterialCreateUngroupedTurboAsset(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var assetCreateCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.JSONEq(t, `{"asset_type":"Image","url":"https://cdn.example.com/reference.png","name":"reference"}`, string(body))
			assetCreateCalls.Add(1)
			_, _ = w.Write([]byte(`{"id":"upstream-ungrouped-asset","status":"completed"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/upstream-ungrouped-asset":
			_, _ = w.Write([]byte(`{"id":"upstream-ungrouped-asset","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 85, server.URL, "default", false)

	request := dto.VolcArkCreateAssetRequest{
		Name:      "reference",
		URL:       "https://cdn.example.com/reference.png",
		AssetType: "Image",
	}
	firstContext := newUnifiedVideoMaterialTestContext(t, 805, "default")
	firstContext.Request.Header.Set(videoMaterialIdempotencyHeader, "ungrouped-asset-request")
	created, materialErr := CreateUnifiedVideoAsset(firstContext, request)
	require.Nil(t, materialErr)
	require.NotNil(t, created)
	assert.Zero(t, created.Asset.GroupID)
	assert.Nil(t, created.Group)
	assert.Equal(t, 85, created.Asset.ChannelID)
	assert.Equal(t, model.VideoAssetProviderTurboVideo, created.Asset.Provider)

	replayContext := newUnifiedVideoMaterialTestContext(t, 805, "default")
	replayContext.Request.Header.Set(videoMaterialIdempotencyHeader, "ungrouped-asset-request")
	replayed, materialErr := CreateUnifiedVideoAsset(replayContext, request)
	require.Nil(t, materialErr)
	require.NotNil(t, replayed)
	assert.Equal(t, created.Asset.PublicAssetID, replayed.Asset.PublicAssetID)
	assert.Nil(t, replayed.Group)
	assert.Equal(t, int32(1), assetCreateCalls.Load())

	record, materialErr := GetUnifiedVideoAsset(replayContext, created.Asset.PublicAssetID, "")
	require.Nil(t, materialErr)
	require.NotNil(t, record)
	assert.Nil(t, record.Group)

	records, total, _, _, materialErr := ListUnifiedVideoAssets(replayContext, dto.VolcArkListAssetsRequest{})
	require.Nil(t, materialErr)
	assert.Equal(t, int64(1), total)
	require.Len(t, records, 1)
	assert.Nil(t, records[0].Group)
}

func TestUnifiedVideoMaterialCreatesHiddenTurboGroupWhenUpstreamRequiresIt(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var assetBodies []string
	var groupBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assetBodies = append(assetBodies, string(body))
			if len(assetBodies) == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"group_id and url are required"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"upstream-hidden-group-asset","status":"Active"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/groups":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			groupBody = string(body)
			_, _ = w.Write([]byte(`{"id":"upstream-hidden-group"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 86, server.URL, "default", false)

	ctx := newUnifiedVideoMaterialTestContext(t, 806, "default")
	ctx.Request.Header.Set(videoMaterialIdempotencyHeader, "hidden-group-asset-request")
	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		Name:      "reference",
		URL:       "https://cdn.example.com/reference.png",
		AssetType: "Image",
	})

	require.Nil(t, materialErr)
	require.NotNil(t, record)
	assert.Zero(t, record.Asset.GroupID)
	assert.Nil(t, record.Group)
	require.Len(t, assetBodies, 2)
	require.JSONEq(t, `{"asset_type":"Image","url":"https://cdn.example.com/reference.png","name":"reference"}`, assetBodies[0])
	require.JSONEq(t, `{"group_id":"upstream-hidden-group","asset_type":"Image","url":"https://cdn.example.com/reference.png","name":"reference"}`, assetBodies[1])
	assert.Regexp(t, `^\{"name":"material-[a-zA-Z0-9]{12}","description":""\}$`, groupBody)

	replayContext := newUnifiedVideoMaterialTestContext(t, 806, "default")
	replayContext.Request.Header.Set(videoMaterialIdempotencyHeader, "hidden-group-asset-request")
	replayed, materialErr := CreateUnifiedVideoAsset(replayContext, dto.VolcArkCreateAssetRequest{
		Name:      "reference",
		URL:       "https://cdn.example.com/reference.png",
		AssetType: "Image",
	})
	require.Nil(t, materialErr)
	require.NotNil(t, replayed)
	assert.Equal(t, record.Asset.PublicAssetID, replayed.Asset.PublicAssetID)
	assert.Len(t, assetBodies, 2)
}

func TestUnifiedVideoMaterialCreateUngroupedVVDanceAsset(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var deleteAssetCalls atomic.Int32
	var deleteGroupCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"group-ungrouped"}}`))
		case "CreateAsset":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"upstream-ungrouped"}}`))
		case "GetAsset":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"upstream-ungrouped","GroupId":"group-ungrouped","Status":"Active","URL":"https://ark-media.example.com/reference.png"}}`))
		case "DeleteAsset":
			deleteAssetCalls.Add(1)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{}}`))
		case "DeleteAssetGroup":
			deleteGroupCalls.Add(1)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 22, server.URL, "default", common.ChannelStatusEnabled)

	ctx := newUnifiedVideoMaterialTestContext(t, 806, "default")
	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		Name: "reference",
		URL:  "https://cdn.example.com/reference.png",
	})

	require.Nil(t, materialErr)
	require.NotNil(t, record)
	assert.Zero(t, record.Asset.GroupID)
	assert.Nil(t, record.Group)
	assert.Equal(t, 22, record.Asset.ChannelID)
	assert.Equal(t, model.VideoAssetProviderVVDance, record.Asset.Provider)
	assert.Equal(t, "pending", record.Asset.Status)

	require.Nil(t, DeleteUnifiedVideoAsset(ctx, record.Asset.PublicAssetID, ""))
	_, found, err := model.GetVideoAssetByTokenAndPublicID(record.Asset.TokenID, record.Asset.PublicAssetID)
	require.NoError(t, err)
	assert.False(t, found)
	require.Nil(t, DeleteUnifiedVideoAsset(ctx, record.Asset.PublicAssetID, ""))
	assert.Equal(t, int32(1), deleteAssetCalls.Load(), "幂等删除不能重复调用上游")
	assert.Equal(t, int32(1), deleteGroupCalls.Load(), "内部兜底组只能回收一次")
}

// WARNING: 真实业务原因不能因为含链接、请求 ID、认证错误说明或长消息而被整条替换。
func TestVideoMaterialPublicErrorTextPreservesSafeBusinessCodes(t *testing.T) {
	for _, test := range []struct {
		name        string
		code        string
		message     string
		wantMessage string
	}{
		{name: "download_failure", code: "InvalidParameter.DownloadFailed", message: "source URL download failed"},
		{name: "missing_asset", code: "NotFound.asset_id", message: "The asset is not found."},
		{name: "missing_parameter", code: "MissingParameter.AssetID", message: "Id is required."},
		{name: "rate_limit", code: "QuotaWriteQPMExceeded", message: "Please retry later."},
		{
			name:        "moderation_with_request_and_asset_ids",
			code:        "InputVideoSensitiveContentDetected",
			message:     "The request failed because the input video may contain sensitive information. Request ID: 202611022235132724FB47B885EC9D72DE asset-20261102223513-k6czl",
			wantMessage: "The request failed because the input video may contain sensitive information. Request ID: 202611022235132724FB47B885EC9D72DE asset-20261102223513-k6czl",
		},
		{name: "business_with_request_id", code: "InvalidParameter.DownloadFailed", message: "source URL download failed. RequestId: req-private."},
		{name: "diagnostics_without_reason", code: "InputVideoSensitiveContentDetected", message: "Request ID: req-private asset-private"},
		{name: "upstream_asset_identity", code: "NotFound.asset_id", message: "asset-upstream-private is not found"},
		{name: "upstream_address", code: "InvalidParameter.DownloadFailed", message: "download failed at https://internal.example.com/source"},
		{name: "bare_host", code: "InvalidParameter.DownloadFailed", message: "internal.example.com is unavailable"},
		{name: "host_as_code", code: "internal.example.com", message: "unavailable"},
		{name: "identity_as_code", code: "asset-private-upstream", message: "unavailable"},
		{name: "authentication_diagnostic", code: "SignatureDoesNotMatch", message: "Check your Secret Access Key"},
		{name: "private_content_before_diagnostic", code: "InvalidParameter.DownloadFailed", message: "download failed at https://internal.example.com/source. Request ID: req-private"},
		{name: "long_diagnostic", code: "InvalidParameter.DownloadFailed", message: strings.Repeat("source URL download failed. ", 100)},
		{name: "bearer_credential", code: "InvalidParameter.DownloadFailed", message: "source URL download failed. Request ID: req-private Authorization: Bearer private-token", wantMessage: "source URL download failed. Request ID: req-private Authorization: *** ***"},
		{name: "key_values", code: "AuthenticationFailed", message: "api_key=private-key Secret Access Key: private-secret", wantMessage: "api_key=*** Secret Access Key: ***"},
	} {
		t.Run(test.name, func(t *testing.T) {
			code, message := VideoMaterialPublicErrorText(test.code, test.message, "asset_create_failed", "The asset could not be created.")
			wantMessage := test.wantMessage
			if wantMessage == "" {
				wantMessage = test.message
			}
			assert.Equal(t, test.code, code)
			assert.Equal(t, wantMessage, message)
		})
	}
}

func TestUnifiedVideoMaterialPropagatesTurboUpstreamError(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/api/v1/assets", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":{"code":"InvalidParameter.DownloadFailed","message":"source URL download failed"},"internal_id":"must-not-leak"}`))
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 23, server.URL, "default", false)

	ctx := newUnifiedVideoMaterialTestContext(t, 808, "default")
	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		URL: "https://cdn.example.com/unavailable.png",
	})

	require.Nil(t, record)
	require.NotNil(t, materialErr)
	assert.Equal(t, "InvalidParameter.DownloadFailed", materialErr.Code)
	assert.Equal(t, http.StatusUnprocessableEntity, materialErr.StatusCode)
	assert.Equal(t, "source URL download failed", materialErr.Message)
	assert.NotContains(t, materialErr.Message, "must-not-leak")
}

func TestUnifiedVideoMaterialRetriesTransientTurboDownloadTimeoutOnce(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/api/v1/assets", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if upstreamCalls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"InvalidParameter.DownloadFailed: net/http: TLS handshake timeout"}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"upstream-retried-asset","status":"Active"}`))
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 27, server.URL, "default", false)

	ctx := newUnifiedVideoMaterialTestContext(t, 812, "default")
	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		URL: "https://cdn.example.com/transient.png",
	})

	require.Nil(t, materialErr)
	require.NotNil(t, record)
	assert.Equal(t, int32(2), upstreamCalls.Load())
	assert.Equal(t, "upstream-retried-asset", record.Asset.UpstreamAssetID)
	assert.Equal(t, model.VideoAssetStatusCompleted, record.Asset.Status)
}

func TestUnifiedVideoMaterialPreservesFinalTurboStatusAfterDownloadRetry(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		call := upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(fmt.Sprintf(
			`{"error":{"code":"InvalidParameter.DownloadFailed","message":"TLS handshake timeout on attempt %d"}}`, call,
		)))
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 28, server.URL, "default", false)

	ctx := newUnifiedVideoMaterialTestContext(t, 813, "default")
	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		URL: "https://cdn.example.com/still-timeout.png",
	})

	require.Nil(t, record)
	require.NotNil(t, materialErr)
	assert.Equal(t, int32(2), upstreamCalls.Load())
	assert.Equal(t, "InvalidParameter.DownloadFailed", materialErr.Code)
	assert.Equal(t, http.StatusBadRequest, materialErr.StatusCode)
	assert.Equal(t, "TLS handshake timeout on attempt 2", materialErr.Message)
}

func TestUnifiedVideoMaterialPropagatesVVDanceUpstreamError(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"group-error"}}`))
		case "CreateAsset":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{"Error":{"Code":"InternalError","Message":"Asset processing failed"}},"upstream_asset_id":"must-not-leak"}`))
		case "DeleteAssetGroup":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 24, server.URL, "default", common.ChannelStatusEnabled)

	ctx := newUnifiedVideoMaterialTestContext(t, 809, "default")
	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		URL: "https://cdn.example.com/unavailable.png",
	})

	require.Nil(t, record)
	require.NotNil(t, materialErr)
	assert.Equal(t, "InternalError", materialErr.Code)
	assert.Equal(t, http.StatusBadGateway, materialErr.StatusCode)
	assert.Equal(t, "Asset processing failed", materialErr.Message)
	assert.NotContains(t, materialErr.Message, "must-not-leak")
}

func TestUnifiedVideoMaterialDeletesLocallyAfterVVDanceDeleteRejection(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"group-delete-error"}}`))
		case "CreateAsset":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"upstream-delete-error"}}`))
		case "GetAsset":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"upstream-delete-error","GroupId":"group-delete-error","Status":"Active"}}`))
		case "DeleteAsset":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{"Error":{"Code":"AssetBusy","Message":"asset is still processing"}},"internal_id":"must-not-leak"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 26, server.URL, "default", common.ChannelStatusEnabled)

	ctx := newUnifiedVideoMaterialTestContext(t, 811, "default")
	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		URL: "https://cdn.example.com/reference.png",
	})
	require.Nil(t, materialErr)
	require.NotNil(t, record)

	materialErr = DeleteUnifiedVideoAsset(ctx, record.Asset.PublicAssetID, "")
	require.Nil(t, materialErr)

	_, found, err := model.GetVideoAssetByTokenAndPublicID(record.Asset.TokenID, record.Asset.PublicAssetID)
	require.NoError(t, err)
	assert.False(t, found)
}

func TestUnifiedVideoMaterialFallsBackWhenUpstreamErrorHasNoPublicMessage(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/api/v1/assets", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"internal_id":"must-not-leak"}`))
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 25, server.URL, "default", false)

	ctx := newUnifiedVideoMaterialTestContext(t, 810, "default")
	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		URL: "https://cdn.example.com/unavailable.png",
	})

	require.Nil(t, record)
	require.NotNil(t, materialErr)
	assert.Equal(t, "asset_create_result_unknown", materialErr.Code)
	assert.Equal(t, http.StatusBadGateway, materialErr.StatusCode)
	assert.Equal(t, "The asset creation result is unknown. Please do not retry immediately.", materialErr.Message)
	assert.NotContains(t, materialErr.Message, "must-not-leak")
}

func TestUnifiedTurboCreateAssetFallsBackWhenUpstreamGroupWasRemoved(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var assetBodies []string
	groupCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/groups":
			groupCalls++
			if groupCalls == 1 {
				_, _ = w.Write([]byte(`{"id":"upstream-group"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"upstream-group-rebuilt"}`))
		case "/api/v1/assets":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assetBodies = append(assetBodies, string(body))
			if len(assetBodies) == 1 {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"group not owned: ownership: not found"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"upstream-asset-new","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 84, server.URL, "default", false)
	ctx := newUnifiedVideoMaterialTestContext(t, 804, "default")
	group, materialErr := CreateUnifiedVideoAssetGroup(ctx, dto.VolcArkCreateAssetGroupRequest{Name: "campaign"})
	require.Nil(t, materialErr)

	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		GroupID:   group.PublicGroupID,
		Name:      "reference",
		URL:       "https://cdn.example.com/reference.png",
		AssetType: "Image",
	})

	require.Nil(t, materialErr)
	require.NotNil(t, record)
	require.Equal(t, "upstream-asset-new", record.Asset.UpstreamAssetID)
	require.NotNil(t, record.Group)
	require.Equal(t, "upstream-group-rebuilt", record.Group.UpstreamGroupID)
	require.Equal(t, 2, groupCalls)
	require.Len(t, assetBodies, 2)
	require.JSONEq(t, `{"group_id":"upstream-group","asset_type":"Image","url":"https://cdn.example.com/reference.png","name":"reference"}`, assetBodies[0])
	require.JSONEq(t, `{"group_id":"upstream-group-rebuilt","asset_type":"Image","url":"https://cdn.example.com/reference.png","name":"reference"}`, assetBodies[1])
	storedGroup, found, err := model.GetVideoAssetGroupByTokenAndPublicID(group.TokenID, group.PublicGroupID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "upstream-group-rebuilt", storedGroup.UpstreamGroupID)
}

func TestUnifiedTurboVideoMaterialLifecycleUsesLocalPublicIDs(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)

	collectionListCalls := 0
	assetDeleteCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer upstream-key", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/groups":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.JSONEq(t, `{"name":"campaign","description":"demo"}`, string(body))
			assert.NotContains(t, string(body), "bot-")
			_, _ = w.Write([]byte(`{"id":"upstream-group","name":"campaign"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.JSONEq(t, `{"group_id":"upstream-group","asset_type":"Image","url":"https://cdn.example.com/reference.png","name":"reference"}`, string(body))
			assert.NotContains(t, string(body), "bot-")
			_, _ = w.Write([]byte(`{"id":"upstream-asset","status":"processing"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets":
			collectionListCalls++
			_, _ = w.Write([]byte(`{"items":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/upstream-asset":
			_, _ = w.Write([]byte(`{"id":"upstream-asset","name":"reference","status":"completed"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/groups/upstream-group":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.JSONEq(t, `{"name":"campaign-renamed","description":"demo"}`, string(body))
			_, _ = w.Write([]byte(`{"id":"upstream-group","name":"campaign-renamed"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/assets/upstream-asset":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.JSONEq(t, `{"name":"renamed"}`, string(body))
			_, _ = w.Write([]byte(`{"id":"upstream-asset","name":"renamed","status":"completed"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/assets/upstream-asset":
			assetDeleteCalls++
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/groups/upstream-group":
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 1, server.URL, "default", false)
	ctx := newUnifiedVideoMaterialTestContext(t, 8, "default")

	group, materialErr := CreateUnifiedVideoAssetGroup(ctx, dto.VolcArkCreateAssetGroupRequest{Name: "campaign", Description: "demo"})
	require.Nil(t, materialErr)
	require.Regexp(t, `^group-`, group.PublicGroupID)
	assert.Equal(t, "upstream-group", group.UpstreamGroupID)
	assert.Equal(t, model.VideoAssetGroupStatusActive, group.Status)

	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		GroupID: group.PublicGroupID,
		URL:     "https://cdn.example.com/reference.png",
	})
	require.Nil(t, materialErr)
	require.NotEqual(t, "upstream-asset", record.Asset.PublicAssetID)
	assert.Equal(t, "upstream-asset", record.Asset.UpstreamAssetID)
	assert.Equal(t, group.ID, record.Asset.GroupID)
	assert.Equal(t, group.ProjectName, record.Asset.ProjectName)
	assert.Equal(t, "pending", record.Asset.Status)

	records, total, _, _, materialErr := ListUnifiedVideoAssets(ctx, dto.VolcArkListAssetsRequest{
		Filter: dto.VolcArkAssetFilter{GroupIDs: []string{group.PublicGroupID}},
	})
	require.Nil(t, materialErr)
	assert.Equal(t, int64(1), total)
	require.Len(t, records, 1)
	assert.Equal(t, record.Asset.PublicAssetID, records[0].Asset.PublicAssetID)
	assert.Zero(t, collectionListCalls, "统一列表只能查询本地表")

	otherToken := newUnifiedVideoMaterialTestContext(t, 9, "default")
	_, _, _, _, materialErr = ListUnifiedVideoAssets(otherToken, dto.VolcArkListAssetsRequest{
		Filter: dto.VolcArkAssetFilter{GroupIDs: []string{group.PublicGroupID}},
	})
	require.NotNil(t, materialErr)
	assert.Equal(t, "asset_not_found", materialErr.Code)

	// 素材组更新需要渠道启用；后续禁用场景验证拒绝新资源及存量素材的查询、删除。
	groupName := "campaign-renamed"
	updatedGroup, materialErr := UpdateUnifiedVideoAssetGroup(ctx, dto.VolcArkUpdateAssetGroupRequest{
		ID: group.PublicGroupID, Name: &groupName,
	})
	require.Nil(t, materialErr)
	assert.Equal(t, groupName, updatedGroup.Name)

	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 1).Update("status", common.ChannelStatusManuallyDisabled).Error)
	newResourceContext := newUnifiedVideoMaterialTestContext(t, 8, "default")
	newResourceChannel, _, newResourceErr := SelectUnifiedVideoMaterialChannel(newResourceContext)
	require.Nil(t, newResourceChannel)
	require.NotNil(t, newResourceErr)
	assert.Equal(t, "asset_channel_unavailable", newResourceErr.Code, "禁用渠道不能承接新资源")

	_, materialErr = GetUnifiedVideoAsset(ctx, record.Asset.PublicAssetID, "")
	require.NotNil(t, materialErr)
	assert.Equal(t, "asset_channel_binding_unavailable", materialErr.Code, "没有可用目标渠道时不能查询已禁用渠道")
	// 恢复渠道后继续验证同一公开素材的查询、编辑和删除契约。
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 1).Update("status", common.ChannelStatusEnabled).Error)
	require.Nil(t, RefreshPendingUnifiedVideoAssetsForTask(context.Background(), []*model.VideoAsset{record.Asset}))
	assert.Equal(t, model.VideoAssetStatusCompleted, record.Asset.Status)
	refreshed, materialErr := GetUnifiedVideoAsset(ctx, record.Asset.PublicAssetID, "")
	require.Nil(t, materialErr)
	assert.Equal(t, "completed", refreshed.Asset.Status)
	assert.Equal(t, 1, ctx.GetInt("channel_id"))
	assert.Equal(t, "turbo-material", ctx.GetString("channel_name"))
	assert.Equal(t, model.VideoAssetProviderTurboVideo, ctx.GetString("video_material_provider"))

	newName := "renamed"
	updated, materialErr := UpdateUnifiedVideoAsset(ctx, dto.VolcArkUpdateAssetRequest{ID: record.Asset.PublicAssetID, Name: &newName})
	require.Nil(t, materialErr)
	assert.Equal(t, newName, updated.Asset.DisplayName)

	require.Nil(t, DeleteUnifiedVideoAsset(ctx, record.Asset.PublicAssetID, ""))
	require.Nil(t, DeleteUnifiedVideoAsset(ctx, record.Asset.PublicAssetID, ""))
	assert.Equal(t, 1, assetDeleteCalls, "重复删除不能再次调用上游")
	require.Nil(t, DeleteUnifiedVideoAssetGroup(ctx, group.PublicGroupID, ""))
	_, found, err := model.GetVideoAssetGroupByTokenAndPublicID(group.TokenID, group.PublicGroupID)
	require.NoError(t, err)
	assert.False(t, found)
	assert.Zero(t, collectionListCalls)
}

func TestUnifiedVideoMaterialBindingFailureKeepsPersistedLogContext(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	require.NoError(t, model.DB.Create(&model.Channel{
		Id: 2001, Type: 0, Key: "unused", Status: common.ChannelStatusManuallyDisabled,
		Name: "retired-material-channel", Group: "default",
	}).Error)
	asset := &model.VideoAsset{
		PublicAssetID: "asset-retired-binding", UserID: 7, TokenID: 2001,
		ChannelID: 2001, Provider: model.VideoAssetProviderTurboVideo,
		Status: model.VideoAssetStatusCompleted, UpstreamAssetID: "upstream-retired-binding",
	}
	require.NoError(t, model.InsertVideoAsset(asset))
	ctx := newUnifiedVideoMaterialTestContext(t, asset.TokenID, "default")

	record, materialErr := GetUnifiedVideoAssetForUnifiedAPI(ctx, asset.PublicAssetID, "")

	require.Nil(t, record)
	require.NotNil(t, materialErr)
	assert.Equal(t, "asset_channel_binding_unavailable", materialErr.Code)
	assert.Equal(t, http.StatusServiceUnavailable, materialErr.StatusCode)
	assert.Equal(t, asset.ChannelID, ctx.GetInt("channel_id"))
	assert.Equal(t, "retired-material-channel", ctx.GetString("channel_name"))
	assert.Equal(t, asset.Provider, ctx.GetString("video_material_provider"))

	missingAsset := &model.VideoAsset{
		PublicAssetID: "asset-missing-binding", UserID: 7, TokenID: 2002,
		ChannelID: 2999, Provider: model.VideoAssetProviderTurboVideo,
		Status: model.VideoAssetStatusCompleted, UpstreamAssetID: "upstream-missing-binding",
	}
	require.NoError(t, model.InsertVideoAsset(missingAsset))
	missingContext := newUnifiedVideoMaterialTestContext(t, missingAsset.TokenID, "default")

	missingRecord, missingErr := GetUnifiedVideoAssetForUnifiedAPI(missingContext, missingAsset.PublicAssetID, "")

	require.Nil(t, missingRecord)
	require.NotNil(t, missingErr)
	assert.Equal(t, "asset_channel_binding_unavailable", missingErr.Code)
	assert.Equal(t, missingAsset.ChannelID, missingContext.GetInt("channel_id"))
	assert.Equal(t, missingAsset.Provider, missingContext.GetString("video_material_provider"))
}

func TestUnifiedVideoMaterialGetTurboAssetPersistsStructuredUpstreamFailure(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.VideoMaterialLog{}))
	var getCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/assets/upstream-failed" {
			http.NotFound(w, r)
			return
		}
		getCalls.Add(1)
		_, _ = w.Write([]byte(`{"id":"upstream-failed","status":"Failed","error":"InvalidParameter.HeightTooSmall: Height must be between 300px and 6000px"}`))
	}))
	t.Cleanup(server.Close)
	insertUnifiedTurboChannel(t, 92, server.URL, "default", false)
	asset := &model.VideoAsset{
		PublicAssetID: "asset-turbo-failed", UserID: 7, TokenID: 8, ChannelID: 92,
		Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image", Status: "pending",
		ProjectName: model.VideoAssetDefaultProjectName, UpstreamAssetID: "upstream-failed", UpstreamAssetURL: "asset://upstream-failed",
	}
	require.NoError(t, model.InsertVideoAsset(asset))
	require.NoError(t, model.InsertVideoMaterialLog(context.Background(), &model.VideoMaterialLog{
		RequestID: "req-turbo-create", CreatedAt: 100, TokenID: asset.TokenID,
		Mode: model.VideoMaterialLogModeUnified, Action: "CreateAsset", Method: "POST", Path: "/api/v3/",
		PublicAssetID: asset.PublicAssetID, StatusCode: http.StatusOK, Outcome: model.VideoMaterialLogOutcomeSuccess,
	}))
	ctx := newUnifiedVideoMaterialTestContext(t, asset.TokenID, "default")
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=GetAsset&Version=2024-01-01", nil)

	record, materialErr := GetUnifiedVideoAsset(ctx, asset.PublicAssetID, asset.ProjectName)
	require.Nil(t, materialErr)
	require.NotNil(t, record)
	assert.EqualValues(t, 1, getCalls.Load())
	assert.Equal(t, "failed", record.Asset.Status)
	assert.Equal(t, "InvalidParameter.HeightTooSmall", record.Asset.ErrorCode)
	assert.Equal(t, "Height must be between 300px and 6000px", record.Asset.Error)

	stored, found, err := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, record.Asset.ErrorCode, stored.ErrorCode)
	assert.Equal(t, record.Asset.Error, stored.Error)
	require.Eventually(t, func() bool {
		entry, logErr := model.GetVideoMaterialLogByRequestID(context.Background(), "req-turbo-create")
		return logErr == nil && entry.Outcome == model.VideoMaterialLogOutcomeFailure &&
			entry.ErrorCode == record.Asset.ErrorCode && entry.ErrorMessage == record.Asset.Error && entry.StatusCode == http.StatusOK
	}, time.Second, 10*time.Millisecond)
}

func TestUnifiedVVDanceUsesArkGroupAndFixedChannel(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)

	requestActions := make([]string, 0, 5)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := r.URL.Query().Get("Action")
		requestActions = append(requestActions, action)
		w.Header().Set("Content-Type", "application/json")
		switch action {
		case "CreateAssetGroup":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"group-upstream"}}`))
		case "CreateAsset":
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.Contains(t, string(body), `"URL":"https://cdn.example.com/portrait.png"`)
			assert.Contains(t, string(body), `"GroupId":"group-upstream"`)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"upstream-1"}}`))
		case "GetAsset":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"upstream-1","GroupId":"group-upstream","Status":"Active"}}`))
		case "DeleteAsset", "DeleteAssetGroup":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 21, server.URL, "default", common.ChannelStatusEnabled)
	ctx := newUnifiedVideoMaterialTestContext(t, 18, "default")

	group, materialErr := CreateUnifiedVideoAssetGroup(ctx, dto.VolcArkCreateAssetGroupRequest{Name: "virtual"})
	require.Nil(t, materialErr)
	assert.Equal(t, "group-upstream", group.UpstreamGroupID)
	assert.Equal(t, []string{"CreateAssetGroup"}, requestActions)

	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		GroupID: group.PublicGroupID,
		Name:    "portrait",
		URL:     "https://cdn.example.com/portrait.png",
	})
	require.Nil(t, materialErr)
	assert.Equal(t, 21, record.Asset.ChannelID)
	assert.Equal(t, "pending", record.Asset.Status)
	require.Equal(t, []string{"CreateAssetGroup", "CreateAsset"}, requestActions)

	records, total, _, _, materialErr := ListUnifiedVideoAssets(ctx, dto.VolcArkListAssetsRequest{
		Filter: dto.VolcArkAssetFilter{GroupIDs: []string{group.PublicGroupID}},
	})
	require.Nil(t, materialErr)
	assert.Equal(t, int64(1), total)
	require.Len(t, records, 1)
	require.Len(t, requestActions, 2, "统一列表不能访问共享上游列表")

	require.Nil(t, DeleteUnifiedVideoAsset(ctx, record.Asset.PublicAssetID, ""))
	require.Equal(t, []string{"CreateAssetGroup", "CreateAsset", "DeleteAsset"}, requestActions)
	require.Nil(t, DeleteUnifiedVideoAssetGroup(ctx, group.PublicGroupID, ""))
	require.Equal(t, []string{"CreateAssetGroup", "CreateAsset", "DeleteAsset", "DeleteAssetGroup"}, requestActions)
}

func TestSelectUnifiedVideoMaterialChannelUsesPriorityAndLargestID(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	defer server.Close()
	insertUnifiedTurboChannel(t, 1, server.URL, "default", false)
	insertVVDanceAssetTestChannel(t, 2, server.URL, "default", common.ChannelStatusEnabled)
	insertUnifiedTurboChannel(t, 269, server.URL, "default", false)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 269).Update("name", "retired-dx").Error)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 269).Update("status", common.ChannelStatusManuallyDisabled).Error)
	statusCodeMapping := `{"502":{"code":"429","keywords":["QuotaWriteQPMExceeded"]}}`
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 1).Update("status_code_mapping", statusCodeMapping).Error)
	ctx := newUnifiedVideoMaterialTestContext(t, 8, "default")
	ctx.Set("channel_id", 269)
	ctx.Set("channel_name", "retired-dx")
	ctx.Set("video_material_provider", model.VideoAssetProviderVVDance)
	common.SetContextKey(ctx, constant.ContextKeyChannelStatusCodeMapping, "stale-mapping")

	channel, adapter, materialErr := SelectUnifiedVideoMaterialChannel(ctx)
	require.Nil(t, materialErr)
	require.NotNil(t, channel)
	assert.Equal(t, 2, channel.Id, "优先级相同时选最大可用渠道 ID，不能选禁用的 269")
	assert.Equal(t, 2, ctx.GetInt("channel_id"))
	assert.Equal(t, "channel-2", ctx.GetString("channel_name"))
	assert.Equal(t, adapter.Provider(), ctx.GetString("video_material_provider"))
	assert.Empty(t, common.GetContextKeyString(ctx, constant.ContextKeyChannelStatusCodeMapping))

	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 1).Update("priority", 100).Error)
	channel, _, materialErr = SelectUnifiedVideoMaterialChannel(ctx)
	require.Nil(t, materialErr)
	require.Equal(t, 1, channel.Id, "高优先级胜过大渠道 ID")
	assert.Equal(t, "turbo-material", ctx.GetString("channel_name"))

	ctx.Set(string(constant.ContextKeyTokenSpecificChannelId), "1")
	channel, _, materialErr = SelectUnifiedVideoMaterialChannel(ctx)
	require.Nil(t, materialErr)
	require.Equal(t, 1, channel.Id)
	assert.Equal(t, statusCodeMapping, common.GetContextKeyString(ctx, constant.ContextKeyChannelStatusCodeMapping))

	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 1).Update("channel_info", model.ChannelInfo{IsMultiKey: true}).Error)
	channel, _, materialErr = SelectUnifiedVideoMaterialChannel(ctx)
	require.Nil(t, channel)
	require.NotNil(t, materialErr)
	assert.Equal(t, "asset_channel_unavailable", materialErr.Code)
}

func TestSelectUnifiedVideoMaterialChannelReportsNoAvailableChannelClearly(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	insertUnifiedTurboChannel(t, 269, server.URL, "default", false)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 269).Update("status", common.ChannelStatusManuallyDisabled).Error)

	logBuffer := captureVideoMaterialTestLogs(t)
	ctx := newUnifiedVideoMaterialTestContext(t, 2690, "default")
	channel, _, materialErr := SelectUnifiedVideoMaterialChannel(ctx)

	require.Nil(t, channel)
	require.NotNil(t, materialErr)
	assert.Equal(t, "asset_channel_unavailable", materialErr.Code)
	assert.Equal(t, http.StatusServiceUnavailable, materialErr.StatusCode)
	assert.Equal(t, "The current group has no available asset channel. Please check the channel configuration.", materialErr.Message)
	selectionLine := lastVideoMaterialLogLine(t, logBuffer.String(), "unified material channel selection failed")
	assert.Contains(t, selectionLine, "candidate_ids=[]")
	assert.Contains(t, selectionLine, "configured_candidate_ids=[269]")
}

func TestUnifiedVideoMaterialCreateLogsChannelSelectionBeforeUpstreamCreate(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"upstream-selection-asset","status":"Active"}`))
	}))
	t.Cleanup(server.Close)
	insertUnifiedTurboChannel(t, 101, server.URL, "default", false)
	insertUnifiedTurboChannel(t, 102, server.URL, "default", false)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 101).Update("priority", 100).Error)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 102).Update("priority", 90).Error)

	logBuffer := captureVideoMaterialTestLogs(t)
	ctx := newUnifiedVideoMaterialTestContext(t, 1001, "default")
	requestContext := WithUnifiedVideoMaterialUpstreamLogging(ctx.Request.Context(), "CreateAsset")
	requestContext = context.WithValue(requestContext, common.RequestIdKey, "req-selection-snapshot")
	ctx.Request = ctx.Request.WithContext(requestContext)

	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		Name: "selection-snapshot", URL: "https://cdn.example.com/selection.png", AssetType: "Image",
	})

	require.Nil(t, materialErr)
	require.NotNil(t, record)
	assert.Equal(t, 101, record.Asset.ChannelID, "应命中优先级更高的素材渠道")
	logOutput := logBuffer.String()
	selectionIndex := strings.Index(logOutput, "unified material channel selection resolved ")
	upstreamIndex := strings.Index(logOutput, "material_upstream_request ")
	require.NotEqual(t, -1, selectionIndex)
	require.NotEqual(t, -1, upstreamIndex)
	assert.Less(t, selectionIndex, upstreamIndex, "渠道选择快照必须先于上游 CreateAsset 请求日志")
	selectionLine := logOutput[selectionIndex:]
	if end := strings.IndexByte(selectionLine, '\n'); end >= 0 {
		selectionLine = selectionLine[:end]
	}
	assert.Contains(t, selectionLine, "candidate_ids=[101 102]")
	assert.Contains(t, selectionLine, "candidate_priorities=[101:100 102:90]")
	assert.Contains(t, selectionLine, "selected_channel_id=101")
}

func TestSelectUnifiedVideoMaterialChannelFiltersByRequestRegion(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 11, server.URL, "default", false)
	insertVVDanceAssetTestChannel(t, 12, server.URL, "default", common.ChannelStatusEnabled)
	regionSetting, err := common.Marshal(relaydto.ChannelSettings{AssetRegion: "ap-southeast-1"})
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 12).Update("setting", string(regionSetting)).Error)
	ctx := newUnifiedVideoMaterialTestContext(t, 810, "default")
	common.SetContextKey(ctx, constant.ContextKeyVideoMaterialRequestRegion, "ap-southeast-1")

	channel, adapter, materialErr := SelectUnifiedVideoMaterialChannel(ctx)

	require.Nil(t, materialErr)
	require.NotNil(t, channel)
	assert.Equal(t, 12, channel.Id)
	assert.Equal(t, model.VideoAssetProviderVVDance, adapter.Provider())
}

func TestSelectUnifiedVideoMaterialChannelRejectsUnconfiguredRequestRegion(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 13, server.URL, "default", false)
	ctx := newUnifiedVideoMaterialTestContext(t, 811, "default")
	common.SetContextKey(ctx, constant.ContextKeyVideoMaterialRequestRegion, "ap-southeast-1")

	channel, _, materialErr := SelectUnifiedVideoMaterialChannel(ctx)

	assert.Nil(t, channel)
	require.NotNil(t, materialErr)
	assert.Equal(t, "asset_region_unavailable", materialErr.Code)
	assert.Equal(t, "InvalidParameter", materialErr.ArkErrorCode())
	assert.Equal(t, http.StatusBadRequest, materialErr.StatusCode)
}

func TestUnifiedVideoMaterialCreateSelectsOneOfDifferentPhysicalLibraries(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer second.Close()
	insertUnifiedTurboChannel(t, 41, first.URL, "default", false)
	insertUnifiedTurboChannel(t, 42, second.URL, "default", false)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 42).Update("name", "turbo-material-42").Error)
	ctx := newUnifiedVideoMaterialTestContext(t, 902, "default")
	ctx.Set("channel_id", 269)
	ctx.Set("channel_name", "retired-dx")
	ctx.Set("video_material_provider", model.VideoAssetProviderTurboVideo)

	candidates, materialErr := selectUnifiedVideoMaterialCreateCandidates(ctx, "")

	require.Nil(t, materialErr)
	require.Len(t, candidates, 1)
	assert.Equal(t, 42, candidates[0].channel.Id)
	assert.Equal(t, 42, ctx.GetInt("channel_id"))
	assert.Equal(t, "turbo-material-42", ctx.GetString("channel_name"))
	assert.Equal(t, model.VideoAssetProviderTurboVideo, ctx.GetString("video_material_provider"))
}

func TestUnifiedVideoMaterialCreateAssetWithGroupKeepsPersistedChannel(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var boundChannelCalls atomic.Int32
	boundChannel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		boundChannelCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":"QuotaWriteQPMExceeded","message":"rate limited"}}`))
	}))
	defer boundChannel.Close()
	var otherChannelCalls atomic.Int32
	otherChannel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		otherChannelCalls.Add(1)
		_, _ = w.Write([]byte(`{"id":"must-not-be-created","status":"active"}`))
	}))
	defer otherChannel.Close()
	insertUnifiedTurboChannel(t, 43, boundChannel.URL, "default", false)
	insertUnifiedTurboChannel(t, 44, otherChannel.URL, "default", false)
	group := &model.VideoAssetGroup{
		PublicGroupID:   "group-persisted-channel",
		UserID:          7,
		TokenID:         905,
		ChannelID:       43,
		Provider:        model.VideoAssetProviderTurboVideo,
		UpstreamGroupID: "upstream-group-persisted",
		Name:            "persisted-channel",
		Status:          model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	ctx := newUnifiedVideoMaterialTestContext(t, group.TokenID, "default")

	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		GroupID: group.PublicGroupID, Name: "grouped", URL: "https://cdn.example.com/grouped.png", AssetType: "Image",
	})

	require.Nil(t, record)
	require.NotNil(t, materialErr)
	assert.Equal(t, "QuotaWriteQPMExceeded", materialErr.Code)
	assert.Equal(t, int32(1), boundChannelCalls.Load())
	assert.Zero(t, otherChannelCalls.Load(), "已绑定素材组不能跨渠道创建子素材")
	var stored model.VideoAsset
	require.NoError(t, model.DB.Where("token_id = ? and group_id = ?", group.TokenID, group.ID).Order("id desc").First(&stored).Error)
	assert.Equal(t, group.ChannelID, stored.ChannelID)
	assert.Equal(t, group.Provider, stored.Provider)
}

func TestUnifiedVideoMaterialCreateAssetRebindsGroupRemovedFromCurrentRouteWithoutMigratingExistingAssets(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var groupCalls atomic.Int32
	var assetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/groups":
			groupCalls.Add(1)
			_, _ = w.Write([]byte(`{"id":"target-group"}`))
		case "/api/v1/assets":
			assetCalls.Add(1)
			_, _ = w.Write([]byte(`{"id":"target-asset","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()
	insertUnifiedTurboChannel(t, 1101, "https://old-material.example.com", "legacy", false)
	insertUnifiedTurboChannel(t, 1102, target.URL, "default", false)
	group := &model.VideoAssetGroup{
		PublicGroupID:   "group-lazy-rebind",
		UserID:          7,
		TokenID:         1103,
		ChannelID:       1101,
		Provider:        model.VideoAssetProviderTurboVideo,
		UpstreamGroupID: "old-group",
		Name:            "lazy-rebind",
		Status:          model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	ctx := newUnifiedVideoMaterialTestContext(t, group.TokenID, "default")

	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		GroupID:   group.PublicGroupID,
		Name:      "new-reference",
		URL:       "https://cdn.example.com/new-reference.png",
		AssetType: "Image",
	})

	require.Nil(t, materialErr)
	require.NotNil(t, record)
	assert.EqualValues(t, 1, groupCalls.Load(), "只应为旧组创建一个目标上游组")
	assert.EqualValues(t, 1, assetCalls.Load(), "只应上传本次新增素材")
	assert.Equal(t, 1102, record.Group.ChannelID)
	assert.Equal(t, "target-group", record.Group.UpstreamGroupID)
	assert.Equal(t, "target-asset", record.Asset.UpstreamAssetID)
	assert.Equal(t, model.VideoAssetStatusCompleted, record.Asset.Status)
}

func TestUnifiedVideoMaterialCreateAssetRebindsSeedanceBearerGroupToVVDance(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var groupCalls atomic.Int32
	var assetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			groupCalls.Add(1)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"vv-target-group"}}`))
		case "CreateAsset":
			assetCalls.Add(1)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"vv-target-asset"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()
	insertUnifiedSeedanceBearerChannel(t, 1111, "https://old-seedance.example.com", "default")
	insertVVDanceAssetTestChannel(t, 1112, target.URL, "default", common.ChannelStatusEnabled)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 1111).Update("status", common.ChannelStatusManuallyDisabled).Error)
	group := &model.VideoAssetGroup{
		PublicGroupID: "group-seedance-to-vv", UserID: 7, TokenID: 1113, ChannelID: 1111,
		Provider: model.VideoAssetProviderSeedanceBearer, UpstreamGroupID: "seedance-old-group",
		Name: "seedance-to-vv", Status: model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	ctx := newUnifiedVideoMaterialTestContext(t, group.TokenID, "default")

	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		GroupID: group.PublicGroupID, Name: "new-reference", URL: "https://cdn.example.com/new-reference.png", AssetType: "Image",
	})

	require.Nil(t, materialErr)
	require.NotNil(t, record)
	require.EqualValues(t, 1, groupCalls.Load())
	require.EqualValues(t, 1, assetCalls.Load())
	require.Equal(t, 1112, record.Group.ChannelID)
	require.Equal(t, model.VideoAssetProviderVVDance, record.Group.Provider)
	require.Equal(t, "vv-target-group", record.Group.UpstreamGroupID)
	require.Equal(t, "vv-target-asset", record.Asset.UpstreamAssetID)
	require.Equal(t, "pending", record.Asset.Status)
}

func TestUnifiedVideoMaterialCreateAssetRepairsStaleTargetGroupBindingProjection(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var groupCalls atomic.Int32
	var assetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			groupCalls.Add(1)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"unexpected-group"}}`))
		case "CreateAsset":
			assetCalls.Add(1)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"vv-asset-from-stale-binding"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()
	insertUnifiedSeedanceBearerChannel(t, 1121, "https://old-seedance.example.com", "default")
	insertVVDanceAssetTestChannel(t, 1122, target.URL, "default", common.ChannelStatusEnabled)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 1121).Update("status", common.ChannelStatusManuallyDisabled).Error)
	group := &model.VideoAssetGroup{
		PublicGroupID: "group-stale-target-binding", UserID: 7, TokenID: 1123, ChannelID: 1121,
		Provider: model.VideoAssetProviderSeedanceBearer, UpstreamGroupID: "seedance-old-group",
		Name: "stale-target-binding", Status: model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	targetChannel, err := model.GetChannelById(1122, true)
	require.NoError(t, err)
	targetAdapter := videoMaterialAdapterForChannel(targetChannel)
	targetLibrary, err := resolveVideoMaterialLibrary(targetChannel, targetAdapter)
	require.NoError(t, err)
	require.NoError(t, model.InsertVideoAssetGroupMaterialBinding(&model.VideoAssetGroupMaterialBinding{
		GroupID: group.ID, LibraryKey: targetLibrary.key, MaterialLibraryID: targetLibrary.record.ID,
		ChannelID: 1121, Provider: model.VideoAssetProviderSeedanceBearer,
		UpstreamGroupID: "vv-existing-group", Status: model.VideoAssetGroupBindingStatusActive,
	}))
	ctx := newUnifiedVideoMaterialTestContext(t, group.TokenID, "default")

	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		GroupID: group.PublicGroupID, Name: "new-reference", URL: "https://cdn.example.com/new-reference.png", AssetType: "Image",
	})

	require.Nil(t, materialErr)
	require.NotNil(t, record)
	assert.Zero(t, groupCalls.Load(), "已有目标组 binding 时不应重复创建上游素材组")
	assert.EqualValues(t, 1, assetCalls.Load())
	assert.Equal(t, "vv-existing-group", record.Group.UpstreamGroupID)
	assert.Equal(t, "vv-asset-from-stale-binding", record.Asset.UpstreamAssetID)
	var binding model.VideoAssetGroupMaterialBinding
	require.NoError(t, model.DB.Where("group_id = ? and library_key = ?", group.ID, targetLibrary.key).First(&binding).Error)
	assert.Equal(t, 1122, binding.ChannelID)
	assert.Equal(t, model.VideoAssetProviderVVDance, binding.Provider)
}

func TestUnifiedVideoMaterialCreateCandidatesDoNotCrossAutoGroupOrder(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 71, server.URL, "vip", false)
	insertUnifiedTurboChannel(t, 72, server.URL, "standard", false)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 71).Update("priority", 1).Error)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 72).Update("priority", 100).Error)

	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalGroupRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`[]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"default","vip":"vip","standard":"standard"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1,"standard":1}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalGroupRatios))
	})

	ctx := newUnifiedVideoMaterialTestContext(t, 906, "default")
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "auto")
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip", "standard"})

	candidates, materialErr := selectUnifiedVideoMaterialCreateCandidates(ctx, "")

	require.Nil(t, materialErr)
	require.Len(t, candidates, 1)
	assert.Equal(t, 71, candidates[0].channel.Id)
	assert.Equal(t, "vip", candidates[0].group)
}

func TestSelectUnifiedVideoMaterialChannelUsesTokenAutoGroups(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 3, server.URL, "vip", false)

	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalGroupRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`[]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"default","vip":"vip"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalGroupRatios))
	})

	ctx := newUnifiedVideoMaterialTestContext(t, 8, "default")
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "auto")
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip"})

	channel, _, materialErr := SelectUnifiedVideoMaterialChannel(ctx)

	require.Nil(t, materialErr)
	require.NotNil(t, channel)
	assert.Equal(t, 3, channel.Id)
}

func TestCreateUnifiedVideoAssetRejectsChannelOutsideCurrentGroup(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 61, server.URL, "vip", false)
	group := &model.VideoAssetGroup{
		PublicGroupID:   "group-old-channel",
		UserID:          7,
		TokenID:         8,
		ChannelID:       61,
		Provider:        model.VideoAssetProviderTurboVideo,
		UpstreamGroupID: "upstream-old-group",
		Name:            "old-channel",
		Status:          model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	ctx := newUnifiedVideoMaterialTestContext(t, group.TokenID, "default")

	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		GroupID: group.PublicGroupID,
		Name:    "reference",
		URL:     "https://cdn.example.com/reference.png",
	})

	require.Nil(t, record)
	require.NotNil(t, materialErr)
	assert.Equal(t, "asset_channel_unavailable", materialErr.Code)
	assert.Equal(t, http.StatusConflict, materialErr.StatusCode)
	assert.Contains(t, materialErr.Message, "create the asset group and assets again")
	assert.Zero(t, upstreamCalls.Load())
}

func TestCreateUnifiedVideoAssetRejectsDifferentSpecificChannel(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 61, server.URL, "default", false)
	insertUnifiedTurboChannel(t, 62, server.URL, "default", false)
	group := &model.VideoAssetGroup{
		PublicGroupID:   "group-old-specific-channel",
		UserID:          7,
		TokenID:         8,
		ChannelID:       61,
		Provider:        model.VideoAssetProviderTurboVideo,
		UpstreamGroupID: "upstream-old-group",
		Name:            "old-specific-channel",
		Status:          model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	ctx := newUnifiedVideoMaterialTestContext(t, group.TokenID, "default")
	ctx.Set(string(constant.ContextKeyTokenSpecificChannelId), "62")

	record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		GroupID: group.PublicGroupID,
		Name:    "reference",
		URL:     "https://cdn.example.com/reference.png",
	})

	require.Nil(t, record)
	require.NotNil(t, materialErr)
	assert.Equal(t, "asset_channel_unavailable", materialErr.Code)
	assert.Equal(t, http.StatusConflict, materialErr.StatusCode)
	assert.Contains(t, materialErr.Message, "create the asset group and assets again")
	assert.NotContains(t, materialErr.Message, "61")
	assert.NotContains(t, materialErr.Message, "62")
	assert.Zero(t, upstreamCalls.Load())
}

func TestUnifiedVideoMaterialDeletionIgnoresUnavailableUpstream(t *testing.T) {
	testCases := []struct {
		name       string
		statusCode int
		binding    string
	}{
		{name: "forbidden", statusCode: http.StatusForbidden},
		{name: "not_found", statusCode: http.StatusNotFound},
		{name: "unsupported", statusCode: http.StatusMethodNotAllowed},
		{name: "server_error", statusCode: http.StatusInternalServerError},
		{name: "transport_error"},
		{name: "missing_channel", binding: "missing"},
		{name: "unavailable_adapter", binding: "unavailable"},
	}
	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			var upstreamCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamCalls.Add(1)
				assert.Equal(t, http.MethodDelete, r.Method, "删除不能触发查询或重传")
				if test.statusCode == 0 {
					// 主动断开连接，确定性覆盖上游结果未知，不使用等待超时的测试。
					conn, _, err := w.(http.Hijacker).Hijack()
					if assert.NoError(t, err) {
						assert.NoError(t, conn.Close())
					}
					return
				}
				http.Error(w, `{"error":"upstream deletion failed"}`, test.statusCode)
			}))
			t.Cleanup(server.Close)
			if test.binding != "missing" {
				insertUnifiedTurboChannel(t, 2105, server.URL, "default", false)
				if test.binding == "unavailable" {
					require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 2105).Update("type", constant.ChannelTypeOpenAI).Error)
				}
			}
			ctx := newUnifiedVideoMaterialTestContext(t, 8105, "default")
			common.SetContextKey(ctx, constant.ContextKeyVideoMaterialRequestRegion, "cn-beijing")
			for _, cascade := range []bool{false, true} {
				group := &model.VideoAssetGroup{
					PublicGroupID: fmt.Sprintf("group-delete-local-%t", cascade), UserID: 7, TokenID: 8105,
					ChannelID: 2105, Provider: model.VideoAssetProviderTurboVideo, UpstreamGroupID: "upstream-group",
					Name: "delete-local", Status: model.VideoAssetGroupStatusActive,
				}
				require.NoError(t, model.InsertVideoAssetGroup(group))
				asset := &model.VideoAsset{
					PublicAssetID: fmt.Sprintf("asset-delete-local-%t", cascade), UserID: group.UserID, TokenID: group.TokenID,
					GroupID: group.ID, ChannelID: group.ChannelID, Provider: group.Provider, AssetType: "Image",
					Status: model.VideoAssetStatusCompleted, SourceURL: "https://cdn.example.com/reference.png",
					UpstreamAssetID: "upstream-asset", UpstreamAssetURL: "asset://upstream-asset",
				}
				require.NoError(t, model.InsertVideoAssetForActiveGroup(group, asset))
				if cascade {
					require.Nil(t, RequestUnifiedVideoAssetGroupCascadeDeletion(ctx, group.PublicGroupID, ""))
					_, materialErr := GetUnifiedVideoAssetGroup(ctx, group.PublicGroupID, "")
					require.NotNil(t, materialErr)
					assert.Equal(t, http.StatusNotFound, materialErr.StatusCode)
					_, materialErr = GetUnifiedVideoAssetForUnifiedAPI(ctx, asset.PublicAssetID, "")
					require.NotNil(t, materialErr)
					assert.Equal(t, http.StatusNotFound, materialErr.StatusCode)
					// 级联清理前列表已经不可见，后台进度不影响客户端删除结果。
					records, total, _, _, materialErr := ListUnifiedVideoAssets(ctx, dto.VolcArkListAssetsRequest{})
					require.Nil(t, materialErr)
					assert.Empty(t, records)
					assert.Zero(t, total)
					summary, err := RunVideoAssetGroupCleanupOnce(context.Background())
					require.NoError(t, err)
					assert.Equal(t, 1, summary.GroupsCompleted)
					assert.Equal(t, 1, summary.AssetsDeleted)
					assert.Zero(t, summary.GroupsDeferred)
				} else {
					otherTokenCtx := newUnifiedVideoMaterialTestContext(t, group.TokenID+1, "default")
					require.Nil(t, DeleteUnifiedVideoAsset(otherTokenCtx, asset.PublicAssetID, ""))
					require.Nil(t, DeleteUnifiedVideoAssetGroup(otherTokenCtx, group.PublicGroupID, ""))
					require.Nil(t, DeleteUnifiedVideoAsset(ctx, asset.PublicAssetID, "other-project"))
					_, found, err := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
					require.NoError(t, err)
					require.True(t, found, "跨 Token 或项目的删除不能修改素材")
					require.Zero(t, upstreamCalls.Load())
					require.Nil(t, DeleteUnifiedVideoAsset(ctx, asset.PublicAssetID, ""))
					require.Nil(t, DeleteUnifiedVideoAsset(ctx, asset.PublicAssetID, ""))
					require.Nil(t, DeleteUnifiedVideoAssetGroup(ctx, group.PublicGroupID, ""))
					require.Nil(t, DeleteUnifiedVideoAssetGroup(ctx, group.PublicGroupID, ""))
				}
				_, found, err := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
				require.NoError(t, err)
				assert.False(t, found)
				_, found, err = model.GetVideoAssetGroupByTokenAndPublicID(group.TokenID, group.PublicGroupID)
				require.NoError(t, err)
				assert.False(t, found)
			}
			if test.binding == "" {
				assert.Equal(t, int32(4), upstreamCalls.Load())
			} else {
				assert.Zero(t, upstreamCalls.Load())
			}
		})
	}
}

func TestDeleteUnifiedVVDancePendingAssetRequiresCompletion(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	group := &model.VideoAssetGroup{
		PublicGroupID: "group-pending",
		UserID:        7,
		TokenID:       8,
		ChannelID:     21,
		Provider:      model.VideoAssetProviderVVDance,
		Name:          "pending",
		Status:        model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	asset := &model.VideoAsset{
		PublicAssetID:    "asset-pending",
		UserID:           7,
		TokenID:          8,
		GroupID:          group.ID,
		ChannelID:        group.ChannelID,
		Provider:         group.Provider,
		AssetType:        "Image",
		Status:           "pending",
		UpstreamRecordID: "record-pending",
	}
	require.NoError(t, model.InsertVideoAsset(asset))
	ctx := newUnifiedVideoMaterialTestContext(t, 8, "default")

	materialErr := DeleteUnifiedVideoAsset(ctx, asset.PublicAssetID, "")
	require.NotNil(t, materialErr)
	assert.Equal(t, "asset_not_ready", materialErr.Code)
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "pending", stored.Status)
}

func TestUnifiedVideoMaterialRepairingStateBlocksRefreshUpdateAndDelete(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		http.Error(w, "unexpected upstream call", http.StatusInternalServerError)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 98, server.URL, "default", false)
	group := &model.VideoAssetGroup{
		PublicGroupID: "group-repairing",
		UserID:        7,
		TokenID:       908,
		ChannelID:     98,
		Provider:      model.VideoAssetProviderTurboVideo,
		Name:          "repairing",
		Status:        model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	asset := &model.VideoAsset{
		PublicAssetID:    "asset-repairing",
		UserID:           group.UserID,
		TokenID:          group.TokenID,
		GroupID:          group.ID,
		ChannelID:        group.ChannelID,
		Provider:         group.Provider,
		AssetType:        "Image",
		Status:           model.VideoAssetStatusRepairing,
		DisplayName:      "reference",
		UpstreamAssetID:  "asset-old",
		UpstreamAssetURL: "asset://asset-old",
		RepairLeaseOwner: "worker-a",
		RepairLeaseUntil: common.GetTimestamp() + 60,
	}
	require.NoError(t, model.InsertVideoAssetForActiveGroup(group, asset))
	ctx := newUnifiedVideoMaterialTestContext(t, group.TokenID, "default")

	record, materialErr := GetUnifiedVideoAsset(ctx, asset.PublicAssetID, "")
	require.Nil(t, materialErr)
	require.Equal(t, model.VideoAssetStatusRepairing, record.Asset.Status)
	newName := "renamed"
	_, materialErr = UpdateUnifiedVideoAsset(ctx, dto.VolcArkUpdateAssetRequest{ID: asset.PublicAssetID, Name: &newName})
	require.NotNil(t, materialErr)
	require.Equal(t, "asset_repair_in_progress", materialErr.Code)
	materialErr = DeleteUnifiedVideoAsset(ctx, asset.PublicAssetID, "")
	require.NotNil(t, materialErr)
	require.Equal(t, "asset_repair_in_progress", materialErr.Code)
	require.Zero(t, upstreamCalls.Load())

	records, total, _, _, materialErr := ListUnifiedVideoAssets(ctx, dto.VolcArkListAssetsRequest{
		Filter: dto.VolcArkAssetFilter{Statuses: []string{"Processing"}},
	})
	require.Nil(t, materialErr)
	require.Equal(t, int64(1), total)
	require.Len(t, records, 1)
	require.Equal(t, asset.PublicAssetID, records[0].Asset.PublicAssetID)
}

func TestUnifiedVideoMaterialProjectIsolationAndOptionalGroupFilter(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)

	groups := []*model.VideoAssetGroup{
		{
			PublicGroupID: "group-default-project",
			UserID:        7,
			TokenID:       8,
			ChannelID:     31,
			Provider:      model.VideoAssetProviderTurboVideo,
			Name:          "default-project",
			Status:        model.VideoAssetGroupStatusActive,
		},
		{
			PublicGroupID: "group-other-project",
			UserID:        7,
			TokenID:       8,
			ChannelID:     31,
			Provider:      model.VideoAssetProviderTurboVideo,
			Name:          "other-project",
			ProjectName:   "project-b",
			Status:        model.VideoAssetGroupStatusActive,
		},
	}
	for _, group := range groups {
		require.NoError(t, model.InsertVideoAssetGroup(group))
		require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
			PublicAssetID: "asset-" + group.Name,
			UserID:        group.UserID,
			TokenID:       group.TokenID,
			GroupID:       group.ID,
			ProjectName:   group.ProjectName,
			ChannelID:     group.ChannelID,
			Provider:      group.Provider,
			AssetType:     "Image",
			Status:        "completed",
			DisplayName:   group.Name,
		}))
	}
	ctx := newUnifiedVideoMaterialTestContext(t, 8, "default")

	listedGroups, groupTotal, _, _, materialErr := ListUnifiedVideoAssetGroups(ctx, dto.VolcArkListAssetGroupsRequest{})
	require.Nil(t, materialErr)
	assert.Equal(t, int64(1), groupTotal)
	require.Len(t, listedGroups, 1)
	assert.Equal(t, groups[0].PublicGroupID, listedGroups[0].PublicGroupID)

	listedGroups, groupTotal, _, _, materialErr = ListUnifiedVideoAssetGroups(ctx, dto.VolcArkListAssetGroupsRequest{ProjectName: "project-b"})
	require.Nil(t, materialErr)
	assert.Equal(t, int64(1), groupTotal)
	require.Len(t, listedGroups, 1)
	assert.Equal(t, groups[1].PublicGroupID, listedGroups[0].PublicGroupID)

	_, materialErr = GetUnifiedVideoAssetGroup(ctx, groups[0].PublicGroupID, "project-b")
	require.NotNil(t, materialErr)
	assert.Equal(t, "asset_not_found", materialErr.Code)

	records, total, _, _, materialErr := ListUnifiedVideoAssets(ctx, dto.VolcArkListAssetsRequest{})
	require.Nil(t, materialErr)
	assert.Equal(t, int64(1), total)
	require.Len(t, records, 1)
	assert.Equal(t, "asset-default-project", records[0].Asset.PublicAssetID)

	records, total, _, _, materialErr = ListUnifiedVideoAssets(ctx, dto.VolcArkListAssetsRequest{ProjectName: "project-b"})
	require.Nil(t, materialErr)
	assert.Equal(t, int64(1), total)
	require.Len(t, records, 1)
	assert.Equal(t, "asset-other-project", records[0].Asset.PublicAssetID)

	_, materialErr = GetUnifiedVideoAsset(ctx, "asset-default-project", "project-b")
	require.NotNil(t, materialErr)
	assert.Equal(t, "asset_not_found", materialErr.Code)

	_, materialErr = CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		GroupID:     groups[0].PublicGroupID,
		ProjectName: "project-b",
		URL:         "https://cdn.example.com/reference.png",
	})
	require.NotNil(t, materialErr)
	assert.Equal(t, "asset_not_found", materialErr.Code)
}

func TestDeleteUnifiedVVDanceAssetTreatsUpstreamNotFoundAsSuccess(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("Action") {
		case "GetAsset":
			_, _ = w.Write([]byte(`{"ResponseMetadata":{},"Result":{"Id":"upstream-vvdance-missing","Status":"Active"}}`))
		case "DeleteAsset":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"ResponseMetadata":{"Error":{"Code":"LOCAL_ASSET_NOT_FOUND","Message":"asset not found"}}}`))
		default:
			http.Error(w, "unexpected Ark material action", http.StatusInternalServerError)
		}
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 41, server.URL, "default", common.ChannelStatusEnabled)
	group := &model.VideoAssetGroup{
		PublicGroupID: "group-vvdance-not-found",
		UserID:        7,
		TokenID:       8,
		ChannelID:     41,
		Provider:      model.VideoAssetProviderVVDance,
		Name:          "not-found",
		Status:        model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	asset := &model.VideoAsset{
		PublicAssetID:   "asset-vvdance-not-found",
		UserID:          group.UserID,
		TokenID:         group.TokenID,
		GroupID:         group.ID,
		ChannelID:       group.ChannelID,
		Provider:        group.Provider,
		AssetType:       "Image",
		Status:          "completed",
		UpstreamAssetID: "upstream-vvdance-missing",
	}
	require.NoError(t, model.InsertVideoAssetForActiveGroup(group, asset))
	ctx := newUnifiedVideoMaterialTestContext(t, group.TokenID, "default")

	require.Nil(t, DeleteUnifiedVideoAsset(ctx, asset.PublicAssetID, ""))
	_, found, err := model.GetVideoAssetByTokenAndPublicID(group.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	assert.False(t, found)
}

func TestConcurrentUnifiedAssetDeleteCallsUpstreamOnce(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	firstDeleteStarted := make(chan struct{})
	secondDeleteStarted := make(chan struct{})
	releaseDelete := make(chan struct{})
	var deleteCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			_, _ = w.Write([]byte(`{"id":"upstream-concurrent","status":"completed"}`))
		case http.MethodDelete:
			call := deleteCalls.Add(1)
			if call == 1 {
				close(firstDeleteStarted)
			} else if call == 2 {
				close(secondDeleteStarted)
			}
			<-releaseDelete
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 51, server.URL, "default", false)
	group := &model.VideoAssetGroup{
		PublicGroupID:   "group-concurrent-delete",
		UserID:          7,
		TokenID:         8,
		ChannelID:       51,
		Provider:        model.VideoAssetProviderTurboVideo,
		UpstreamGroupID: "upstream-group",
		Name:            "concurrent-delete",
		Status:          model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	asset := &model.VideoAsset{
		PublicAssetID:    "asset-concurrent-delete",
		UserID:           group.UserID,
		TokenID:          group.TokenID,
		GroupID:          group.ID,
		ChannelID:        group.ChannelID,
		Provider:         group.Provider,
		AssetType:        "Image",
		Status:           "completed",
		UpstreamAssetID:  "upstream-concurrent",
		UpstreamAssetURL: "asset://upstream-concurrent",
	}
	require.NoError(t, model.InsertVideoAssetForActiveGroup(group, asset))
	firstContext := newUnifiedVideoMaterialTestContext(t, group.TokenID, "default")
	secondContext := newUnifiedVideoMaterialTestContext(t, group.TokenID, "default")

	firstResult := make(chan *UnifiedVideoMaterialError, 1)
	go func() {
		firstResult <- DeleteUnifiedVideoAsset(firstContext, asset.PublicAssetID, "")
	}()
	<-firstDeleteStarted

	secondResult := make(chan *UnifiedVideoMaterialError, 1)
	go func() {
		secondResult <- DeleteUnifiedVideoAsset(secondContext, asset.PublicAssetID, "")
	}()

	var secondErr *UnifiedVideoMaterialError
	select {
	case secondErr = <-secondResult:
		assert.Nil(t, secondErr, "本地删除完成后，上游清理未结束也应幂等成功")
	case <-secondDeleteStarted:
		assert.Fail(t, "并发删除重复调用了上游")
	case <-time.After(5 * time.Second):
		assert.Fail(t, "并发删除未及时返回")
	}
	close(releaseDelete)
	require.Nil(t, <-firstResult)
	assert.Equal(t, int32(1), deleteCalls.Load())
}

func TestUnifiedVideoMaterialListsOnlyActiveGroups(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	statuses := []string{
		model.VideoAssetGroupStatusActive,
		model.VideoAssetGroupStatusCreating,
		model.VideoAssetGroupStatusFailed,
		model.VideoAssetGroupStatusDeleting,
	}
	groups := make(map[string]*model.VideoAssetGroup, len(statuses))
	for index, status := range statuses {
		group := &model.VideoAssetGroup{
			PublicGroupID: "group-" + status,
			UserID:        7,
			TokenID:       8,
			ChannelID:     100 + index,
			Provider:      model.VideoAssetProviderTurboVideo,
			Name:          status,
			Status:        status,
		}
		require.NoError(t, model.InsertVideoAssetGroup(group))
		groups[status] = group
	}
	ctx := newUnifiedVideoMaterialTestContext(t, 8, "default")
	creatingGroup := groups[model.VideoAssetGroupStatusCreating]
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID: "asset-hidden-creating-group",
		UserID:        7,
		TokenID:       8,
		GroupID:       creatingGroup.ID,
		ProjectName:   creatingGroup.ProjectName,
		ChannelID:     creatingGroup.ChannelID,
		Provider:      creatingGroup.Provider,
		Status:        "completed",
	}))

	listed, total, _, _, materialErr := ListUnifiedVideoAssetGroups(ctx, dto.VolcArkListAssetGroupsRequest{})
	require.Nil(t, materialErr)
	require.Equal(t, int64(1), total)
	require.Len(t, listed, 1)
	require.Equal(t, groups[model.VideoAssetGroupStatusActive].PublicGroupID, listed[0].PublicGroupID)
	assets, assetTotal, _, _, materialErr := ListUnifiedVideoAssets(ctx, dto.VolcArkListAssetsRequest{})
	require.Nil(t, materialErr)
	require.Zero(t, assetTotal)
	require.Empty(t, assets)

	_, _, _, _, materialErr = ListUnifiedVideoAssetGroups(ctx, dto.VolcArkListAssetGroupsRequest{
		Filter: dto.VolcArkAssetGroupFilter{GroupIDs: []string{groups[model.VideoAssetGroupStatusFailed].PublicGroupID}},
	})
	require.NotNil(t, materialErr)
	require.Equal(t, "asset_not_found", materialErr.Code)

	_, _, _, _, materialErr = ListUnifiedVideoAssets(ctx, dto.VolcArkListAssetsRequest{
		Filter: dto.VolcArkAssetFilter{GroupIDs: []string{groups[model.VideoAssetGroupStatusCreating].PublicGroupID}},
	})
	require.NotNil(t, materialErr)
	require.Equal(t, "asset_not_found", materialErr.Code)
}

func TestUnifiedVideoMaterialNameLimitIs64Characters(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	ctx := newUnifiedVideoMaterialTestContext(t, 8, "default")
	group := &model.VideoAssetGroup{
		PublicGroupID: "group-name-limit",
		UserID:        7,
		TokenID:       8,
		ChannelID:     99,
		Provider:      model.VideoAssetProviderTurboVideo,
		Name:          "name-limit",
		Status:        model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	asset := &model.VideoAsset{
		PublicAssetID: "asset-name-limit",
		UserID:        group.UserID,
		TokenID:       group.TokenID,
		GroupID:       group.ID,
		ProjectName:   group.ProjectName,
		ChannelID:     group.ChannelID,
		Provider:      group.Provider,
		Status:        "completed",
		DisplayName:   "reference",
	}
	require.NoError(t, model.InsertVideoAssetForActiveGroup(group, asset))
	validName := strings.Repeat("名", 64)
	invalidName := strings.Repeat("名", 65)

	_, _, _, _, materialErr := ListUnifiedVideoAssetGroups(ctx, dto.VolcArkListAssetGroupsRequest{
		Filter: dto.VolcArkAssetGroupFilter{Name: validName},
	})
	require.Nil(t, materialErr)
	_, _, _, _, materialErr = ListUnifiedVideoAssets(ctx, dto.VolcArkListAssetsRequest{
		Filter: dto.VolcArkAssetFilter{Name: validName},
	})
	require.Nil(t, materialErr)

	_, _, _, _, materialErr = ListUnifiedVideoAssetGroups(ctx, dto.VolcArkListAssetGroupsRequest{
		Filter: dto.VolcArkAssetGroupFilter{Name: invalidName},
	})
	require.NotNil(t, materialErr)
	require.Equal(t, "invalid_request", materialErr.Code)
	_, _, _, _, materialErr = ListUnifiedVideoAssets(ctx, dto.VolcArkListAssetsRequest{
		Filter: dto.VolcArkAssetFilter{Name: invalidName},
	})
	require.NotNil(t, materialErr)
	require.Equal(t, "invalid_request", materialErr.Code)

	_, materialErr = CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
		GroupID: group.PublicGroupID,
		Name:    invalidName,
		URL:     "https://example.com/reference.png",
	})
	require.NotNil(t, materialErr)
	require.Equal(t, "invalid_request", materialErr.Code)
	_, materialErr = UpdateUnifiedVideoAsset(ctx, dto.VolcArkUpdateAssetRequest{
		ID:   asset.PublicAssetID,
		Name: &invalidName,
	})
	require.NotNil(t, materialErr)
	require.Equal(t, "invalid_request", materialErr.Code)
}
