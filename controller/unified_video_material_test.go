package controller

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func captureUnifiedVideoMaterialTestLogs(t *testing.T) *bytes.Buffer {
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

func TestUnifiedVideoMaterialRejectsUnknownActionInVolcArkEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=UnknownAssetAction&Version=2024-01-01", strings.NewReader(`{}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, "req-action-test")

	UnifiedVideoMaterialVolcArk(c)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Equal(t, "req-action-test", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.RequestId").String())
	assert.Equal(t, "UnknownAssetAction", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Action").String())
	assert.Equal(t, "cn-beijing", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Region").String())
	assert.Equal(t, "InvalidAction", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Code").String())
	assert.False(t, gjson.GetBytes(recorder.Body.Bytes(), "Result").Exists())
}

func TestUnifiedVideoMaterialRejectsMissingActionAndVersion(t *testing.T) {
	tests := []struct {
		name string
		url  string
	}{
		{name: "missing action", url: "/api/v3/?Version=2024-01-01"},
		{name: "missing version", url: "/api/v3/?Action=GetAsset"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, test.url, strings.NewReader(`{}`))
			c.Request.Header.Set("Content-Type", "application/json")

			UnifiedVideoMaterialVolcArk(c)

			require.Equal(t, http.StatusBadRequest, recorder.Code)
			assert.Equal(t, "MissingParameter", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Code").String())
			requestID := gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.RequestId").String()
			assert.NotEmpty(t, requestID)
			assert.Equal(t, requestID, recorder.Header().Get(common.RequestIdKey))
		})
	}
}

func TestUnifiedVideoMaterialRecognizesVisualValidationActions(t *testing.T) {
	for _, action := range []string{
		videoMaterialActionCreateVisualValidateSession,
		videoMaterialActionGetVisualValidateResult,
	} {
		t.Run(action, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action="+action+"&Version=2024-01-01", strings.NewReader(`{}`))
			c.Request.Header.Set("Content-Type", "application/json")

			gotAction, version, materialErr := validateUnifiedVideoMaterialAction(c)

			require.Nil(t, materialErr)
			assert.Equal(t, action, gotAction)
			assert.Equal(t, service.UnifiedVideoMaterialVersion, version)
		})
	}
}

func TestUnifiedVideoMaterialVisualValidationReturnsUnsupportedForTurboChannel(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoAssetGroup{}, &model.VideoVisualValidationSession{}))
	channelSetting, err := common.Marshal(relaydto.ChannelSettings{AssetBaseURL: "https://assets.example.com"})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.Channel{
		Id: 9905, Type: constant.ChannelTypeTurboVideo, Key: "turbo-key", Status: common.ChannelStatusEnabled,
		Name: "turbo-no-liveness", Group: "default", Setting: common.GetPointer(string(channelSetting)),
	}).Error)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=CreateVisualValidateSession&Version=2024-01-01", strings.NewReader(`{
		"CallbackURL":"http://example.com/callback",
		"ProjectName":"default"
	}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 7)
	c.Set("token_id", 8)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUserQuota, 1)

	UnifiedVideoMaterialVolcArk(c)

	require.Equal(t, http.StatusNotImplemented, recorder.Code)
	assert.Equal(t, "UnsupportedOperation", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Code").String())
}

func TestUnifiedVideoMaterialRateLimitUsesVolcArkErrorEnvelope(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set(common.RequestIdKey, "req-material-rate-limit")

	writeUnifiedVideoMaterialError(c, videoMaterialActionCreateAsset, service.UnifiedVideoMaterialVersion, &service.UnifiedVideoMaterialError{
		Code:       "QuotaWriteQPMExceeded",
		Message:    "Create asset rate limit exceeded, please retry later.",
		StatusCode: http.StatusTooManyRequests,
	})

	require.Equal(t, http.StatusTooManyRequests, recorder.Code)
	assert.Equal(t, "req-material-rate-limit", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.RequestId").String())
	assert.Equal(t, videoMaterialActionCreateAsset, gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Action").String())
	assert.Equal(t, "QuotaWriteQPMExceeded", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Code").String())
	assert.Equal(t, "Create asset rate limit exceeded, please retry later.", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Message").String())
	assert.False(t, gjson.GetBytes(recorder.Body.Bytes(), "Result").Exists())
}

func TestUnifiedVideoMaterialPublicErrorContract(t *testing.T) {
	tests := []struct {
		name        string
		action      string
		materialErr *service.UnifiedVideoMaterialError
		wantCode    string
		wantStatus  int
	}{
		{
			name:        "asset not found",
			action:      videoMaterialActionGetAsset,
			materialErr: &service.UnifiedVideoMaterialError{Code: "asset_not_found", Message: "missing", StatusCode: http.StatusNotFound},
			wantCode:    "NotFound.asset_id",
			wantStatus:  http.StatusNotFound,
		},
		{
			name:        "update asset uses common not found code",
			action:      videoMaterialActionUpdateAsset,
			materialErr: &service.UnifiedVideoMaterialError{Code: "asset_not_found", Message: "missing", StatusCode: http.StatusNotFound},
			wantCode:    "ResourceNotFound",
			wantStatus:  http.StatusNotFound,
		},
		{
			name:        "group not found",
			action:      videoMaterialActionGetGroup,
			materialErr: &service.UnifiedVideoMaterialError{Code: "asset_not_found", Message: "missing", StatusCode: http.StatusNotFound},
			wantCode:    "ResourceNotFound",
			wantStatus:  http.StatusNotFound,
		},
		{
			name:        "storage failure",
			action:      videoMaterialActionGetAsset,
			materialErr: &service.UnifiedVideoMaterialError{Code: "asset_get_failed", Message: "must not leak", StatusCode: http.StatusInternalServerError, Cause: errors.New("database host must not leak")},
			wantCode:    "InternalError",
			wantStatus:  http.StatusInternalServerError,
		},
		{
			name:        "platform idempotency extension",
			action:      videoMaterialActionCreateAsset,
			materialErr: &service.UnifiedVideoMaterialError{Code: "idempotency_key_conflict", Message: "conflict", StatusCode: http.StatusConflict},
			wantCode:    "idempotency_key_conflict",
			wantStatus:  http.StatusConflict,
		},
		{
			name:        "idempotency internal failure is hidden",
			action:      videoMaterialActionCreateAsset,
			materialErr: &service.UnifiedVideoMaterialError{Code: "idempotency_fingerprint_failed", Message: "must not leak", StatusCode: http.StatusInternalServerError, Cause: errors.New("marshal implementation details")},
			wantCode:    "InternalError",
			wantStatus:  http.StatusInternalServerError,
		},
		{
			name:        "unknown channel internal failure is hidden",
			action:      videoMaterialActionCreateAsset,
			materialErr: &service.UnifiedVideoMaterialError{Code: "asset_channel_lookup_failed", Message: "must not leak", StatusCode: http.StatusInternalServerError, Cause: errors.New("channel database details")},
			wantCode:    "InternalError",
			wantStatus:  http.StatusInternalServerError,
		},
		{
			name:        "platform asset state extension",
			action:      videoMaterialActionDeleteAsset,
			materialErr: &service.UnifiedVideoMaterialError{Code: "asset_not_ready", Message: "processing", StatusCode: http.StatusConflict},
			wantCode:    "asset_not_ready",
			wantStatus:  http.StatusConflict,
		},
		{
			name:        "visual validation unsupported",
			action:      videoMaterialActionCreateVisualValidateSession,
			materialErr: &service.UnifiedVideoMaterialError{Code: "visual_validation_not_supported", Message: "unsupported", StatusCode: http.StatusNotImplemented},
			wantCode:    "UnsupportedOperation",
			wantStatus:  http.StatusNotImplemented,
		},
		{
			name:        "visual validation expired",
			action:      videoMaterialActionGetVisualValidateResult,
			materialErr: &service.UnifiedVideoMaterialError{Code: "visual_validation_session_expired", Message: "expired", StatusCode: http.StatusGone},
			wantCode:    "ExpiredToken",
			wantStatus:  http.StatusGone,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			code, message, status := unifiedVideoMaterialPublicError(test.action, test.materialErr, "")
			assert.Equal(t, test.wantCode, code)
			assert.Equal(t, test.wantStatus, status)
			if test.wantCode == "InternalError" {
				assert.NotContains(t, message, "database")
				assert.NotContains(t, message, "must not leak")
			}
		})
	}
}

// TestUnifiedVideoMaterialGetAssetNotFoundMatchesArkContract 对齐 2026-11-02 官方 GetAsset 实测报文。
// 不存在和无权访问必须返回相同结构，错误内容只能引用客户端请求的平台素材 ID。
func TestUnifiedVideoMaterialGetAssetNotFoundMatchesArkContract(t *testing.T) {
	const publicID = "asset-client-reference"
	for _, scope := range []string{"missing", "other_token", "other_project"} {
		t.Run(scope, func(t *testing.T) {
			setupVideoAssetResolveTestDB(t)
			if scope != "missing" {
				asset := &model.VideoAsset{
					PublicAssetID: publicID, UserID: 7, TokenID: 8, ChannelID: 9911,
					Provider: model.VideoAssetProviderTurboVideo, Status: model.VideoAssetStatusCompleted,
					AssetType: "Image", ProjectName: model.VideoAssetDefaultProjectName,
					UpstreamAssetID: "asset-upstream-private", UpstreamAssetURL: "asset://asset-upstream-private",
				}
				if scope == "other_token" {
					asset.TokenID = 9
				} else {
					asset.ProjectName = "private-project"
				}
				require.NoError(t, model.InsertVideoAsset(asset))
			}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=GetAsset&Version=2024-01-01",
				strings.NewReader(`{"Id":"`+publicID+`"}`))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(common.RequestIdKey, "req-public-not-found")
			c.Set("id", 7)
			c.Set("token_id", 8)

			UnifiedVideoMaterialVolcArk(c)

			require.Equal(t, http.StatusNotFound, recorder.Code)
			assert.JSONEq(t, `{
				"ResponseMetadata": {
					"RequestId": "req-public-not-found", "Action": "GetAsset", "Version": "2024-01-01",
					"Service": "ark", "Region": "cn-beijing",
					"Error": {
						"Code": "NotFound.asset_id",
						"Message": "The specified asset asset-client-reference is not found.",
						"Data": {
							"__Message.parameter": "asset_id",
							"__Message.resourceContent": "asset-client-reference",
							"__Message.resourceType": "asset"
						}
					}
				}
			}`, recorder.Body.String())
			assert.NotContains(t, recorder.Body.String(), "asset-upstream-private")
		})
	}
}

// 写请求尚未取得候选 ID 时返回可查询的 Processing，不能把租约竞争暴露为 409。
func TestUnifiedVideoMaterialGetAssetRepairInProgressReturnsProcessing(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID: "asset-client-reference", UserID: 7, TokenID: 8, ChannelID: 9911,
		Provider: model.VideoAssetProviderTurboVideo, Status: model.VideoAssetStatusRepairing,
		AssetType: "Image", ProjectName: model.VideoAssetDefaultProjectName,
		UpstreamAssetID: "asset-upstream-private", UpstreamAssetURL: "https://private.example.com/old.png",
		RepairLeaseOwner: "existing-worker", RepairLeaseUntil: common.GetTimestamp() + 60,
	}))
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=GetAsset&Version=2024-01-01", strings.NewReader(`{"Id":"asset-client-reference"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 7)
	c.Set("token_id", 8)
	UnifiedVideoMaterialVolcArk(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "Processing", gjson.GetBytes(recorder.Body.Bytes(), "Result.Status").String())
	assert.Equal(t, "asset-client-reference", gjson.GetBytes(recorder.Body.Bytes(), "Result.Id").String())
	assert.False(t, gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error").Exists())
	assert.NotContains(t, recorder.Body.String(), "asset-upstream-private")
	assert.NotContains(t, recorder.Body.String(), "private.example.com")
}

func TestUnifiedVideoMaterialInternalErrorKeepsRequestIDSearchable(t *testing.T) {
	logBuffer := captureUnifiedVideoMaterialTestLogs(t)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=GetAsset&Version=2024-01-01", strings.NewReader(`{}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, "req-material-internal")

	writeUnifiedVideoMaterialError(c, videoMaterialActionGetAsset, service.UnifiedVideoMaterialVersion, &service.UnifiedVideoMaterialError{
		Code: "asset_get_failed", Message: "database details", StatusCode: http.StatusInternalServerError, Cause: errors.New("dial tcp database.internal:3306"),
	})

	require.Equal(t, http.StatusInternalServerError, recorder.Code)
	assert.Equal(t, "req-material-internal", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.RequestId").String())
	assert.Equal(t, "InternalError", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Code").String())
	assert.NotContains(t, recorder.Body.String(), "database")
	assert.Contains(t, logBuffer.String(), `| req-material-internal | material_internal_error`)
	assert.NotContains(t, logBuffer.String(), `request_id="req-material-internal"`)
	assert.Contains(t, logBuffer.String(), `code="asset_get_failed"`)
	assert.Contains(t, logBuffer.String(), "database.internal:3306")
}

func TestUnifiedVideoMaterialVisualValidationLogsRedactCredentials(t *testing.T) {
	logBuffer := captureUnifiedVideoMaterialTestLogs(t)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=GetVisualValidateResult&Version=2024-01-01", strings.NewReader(`{"BytedToken":"vvs-client-secret","ProjectName":"default"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, "req-visual-redaction")

	logUnifiedVideoMaterialRequest(c, videoMaterialActionGetVisualValidateResult, service.UnifiedVideoMaterialVersion)
	logUnifiedVideoMaterialResponse(c, videoMaterialActionCreateVisualValidateSession, service.UnifiedVideoMaterialVersion, http.StatusOK, []byte(`{"Result":{"BytedToken":"vvs-response-secret","H5Link":"https://ark.example.com/h5?byted_token=vvs-response-secret"}}`))

	output := logBuffer.String()
	assert.NotContains(t, output, "vvs-client-secret")
	assert.Contains(t, output, `"BytedToken":"vvs-***cret"`)
	// H5 链接沿用当前日志契约；独立 BytedToken 字段脱敏，链接中的 pl 签名由服务层单独脱敏。
	assert.Contains(t, output, `"H5Link":"https://ark.example.com/h5?byted_token=vvs-response-secret"`)
}

// WARNING: 真实上游错误必须保留原封装和诊断字段，不能被统一层重建成笼统错误。
func TestUnifiedVideoMaterialPassesThroughUpstreamErrors(t *testing.T) {
	for _, test := range []struct {
		name        string
		action      string
		channelType int
		statusCode  int
		body        string
		wantBody    string
		mapping     string
	}{
		{
			name: "official_download_failure", channelType: constant.ChannelTypeBytePlusDance, statusCode: http.StatusBadRequest,
			body: `{"ResponseMetadata":{"RequestId":"20261103060053BDACDA3F58F78F819C7B","Action":"CreateAsset","Version":"2024-01-01","Service":"ark","Region":"cn-beijing","Error":{"Code":"InvalidParameter.DownloadFailed","Message":"[Failed to download media from the provided URL. Please check if the link is accessible.] tos: request error:  Message=fetch-object: Get \"https://balance-probe.invalid/probe.jpg\": Bad Gateway, RequestID=879307e90816ff876ae90816-b691d6d-1xO05G-FO-cb-tos-3az-front-azd-6, EC=","Data":null}}}`,
		},
		{
			name: "official_server_error", channelType: constant.ChannelTypeBytePlusDance, statusCode: http.StatusServiceUnavailable,
			body: `{"ResponseMetadata":{"RequestId":"upstream-request-503","Error":{"Code":"InternalError","Message":"asset-upstream is temporarily unavailable","Data":{"reason":"retry later"}}}}`,
		},
		{
			name: "official_authentication_error", channelType: constant.ChannelTypeBytePlusDance, statusCode: http.StatusUnauthorized,
			body: `{"ResponseMetadata":{"RequestId":"upstream-request-401","Error":{"Code":"SignatureDoesNotMatch","Message":"Check your Secret Access Key and signing method."}}}`,
		},
		{
			name: "official_rate_limit", channelType: constant.ChannelTypeBytePlusDance, statusCode: http.StatusTooManyRequests,
			body: `{"ResponseMetadata":{"RequestId":"upstream-request-429","Error":{"Code":"QuotaWriteQPMExceeded","Message":"Create asset rate limit exceeded, please retry later."}}}`,
		},
		{
			name: "unknown_business_code", channelType: constant.ChannelTypeBytePlusDance, statusCode: http.StatusUnprocessableEntity,
			body: `{"ResponseMetadata":{"RequestId":"upstream-request-422","Error":{"Code":"ProviderNewBusinessReason","Message":"资源暂时不可操作，请联系上游支持","Data":{"resource":"asset-upstream","reason":"new reason"}}}}}`,
		},
		{
			name: "compatible_server_error", channelType: constant.ChannelTypeTurboVideo, statusCode: http.StatusBadGateway,
			body: `{"error":{"code":"InternalError","message":"upstream asset service unavailable"},"request_id":"upstream-request-502"}`,
		},
		{
			name: "plain_gateway_error", channelType: constant.ChannelTypeBytePlusDance, statusCode: http.StatusBadGateway,
			body: "upstream connection closed before response headers\n",
		},
		{
			name: "configured_status_mapping", channelType: constant.ChannelTypeTurboVideo, statusCode: http.StatusBadGateway,
			body: `{"error":{"code":"QuotaWriteQPMExceeded","message":"please retry later"}}`, mapping: `{"502":{"code":"429"}}`,
		},
		{
			name: "only_credential_values_redacted", channelType: constant.ChannelTypeBytePlusDance, statusCode: http.StatusBadRequest,
			body:     `{"ResponseMetadata":{"Error":{"Code":"AuthenticationFailed","Message":"Check your Secret Access Key"}},"Authorization":"Bearer private-token","api_key":"private-key","URL":"https://example.com/image.png?signature=source-signature"}`,
			wantBody: `{"ResponseMetadata":{"Error":{"Code":"AuthenticationFailed","Message":"Check your Secret Access Key"}},"Authorization":"***","api_key":"***","URL":"https://example.com/image.png?signature=source-signature"}`,
		},
		{
			name: "escaped_credentials_preserve_json", channelType: constant.ChannelTypeBytePlusDance, statusCode: http.StatusBadRequest,
			body:     `{"ResponseMetadata":{"Error":{"Code":"AuthenticationFailed","Message":"Authorization: \"Bearer private-token\" api_key=private-key"}},"password":null,"nested":{"api_key":"escaped-\"key"},"resource_id":9007199254740993}`,
			wantBody: `{"ResponseMetadata":{"Error":{"Code":"AuthenticationFailed","Message":"Authorization: \"*** ***\" api_key=***"}},"password":null,"nested":{"api_key":"***"},"resource_id":9007199254740993}`,
		},
		{
			name: "group_keeps_unified_contract", action: videoMaterialActionCreateGroup, channelType: constant.ChannelTypeBytePlusDance, statusCode: http.StatusForbidden,
			body: `{"ResponseMetadata":{"RequestId":"upstream-group-error","Error":{"Code":"OperationDenied","Message":"Group creation is forbidden.","Data":{"reason":"private group detail"}}}}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupVideoAssetResolveTestDB(t)
			logBuffer := captureUnifiedVideoMaterialTestLogs(t)
			var creates atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, http.MethodPost, r.Method)
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Query().Get("Action") {
				case "CreateAssetGroup":
					if test.action != videoMaterialActionCreateGroup {
						_, _ = w.Write([]byte(`{"Result":{"Id":"upstream-group"}}`))
						return
					}
				case "DeleteAssetGroup":
					_, _ = w.Write([]byte(`{"Result":{}}`))
					return
				}
				creates.Add(1)
				w.WriteHeader(test.statusCode)
				_, _ = w.Write([]byte(test.body))
			}))
			t.Cleanup(server.Close)
			aipTestClient(t, server)
			channel := &model.Channel{Id: 9902, Type: test.channelType, Key: "video-key|material-access|material-secret",
				Status: common.ChannelStatusEnabled, Name: "material-upstream-error-test", Group: "default", StatusCodeMapping: common.GetPointer(test.mapping)}
			channel.SetSetting(relaydto.ChannelSettings{AssetBaseURL: server.URL, AssetRegion: "cn-beijing", AssetProjectName: "default"})
			require.NoError(t, model.DB.Create(channel).Error)

			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			action, requestBody := videoMaterialActionCreateAsset, `{"Name":"reference","URL":"https://balance-probe.invalid/probe.jpg","AssetType":"Image"}`
			if test.action != "" {
				action, requestBody = test.action, `{"Name":"reference"}`
			}
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action="+action+"&Version=2024-01-01", strings.NewReader(requestBody))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set("id", 7)
			c.Set("token_id", 8)
			common.SetContextKey(c, constant.ContextKeyUserQuota, 1)
			common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")

			UnifiedVideoMaterialVolcArk(c)

			wantStatus := test.statusCode
			if test.mapping != "" {
				wantStatus = http.StatusTooManyRequests
			}
			assert.Equal(t, wantStatus, recorder.Code)
			wantBody := test.wantBody
			if wantBody == "" {
				wantBody = test.body
			}
			if test.action == videoMaterialActionCreateGroup {
				// 透传范围仅限素材创建与详情查询，其它 Action 保持原统一协议。
				assert.Equal(t, c.GetString(common.RequestIdKey), gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.RequestId").String())
				assert.Equal(t, "OperationDenied", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Code").String())
				assert.NotContains(t, recorder.Body.String(), "private group detail")
			} else {
				assert.Equal(t, wantBody, recorder.Body.String())
			}
			assert.EqualValues(t, 1, creates.Load(), "本次素材创建失败不能因透传而重复发起写入")
			assert.Equal(t, c.GetString(common.RequestIdKey), recorder.Header().Get(common.RequestIdKey))
			assert.Contains(t, logBuffer.String(), "material_client_response")
			assert.NotContains(t, recorder.Body.String(), "asset_create_failed")
			if !gjson.Valid(test.body) {
				assert.Equal(t, "text/plain; charset=utf-8", recorder.Header().Get("Content-Type"))
			}
		})
	}
}

// WARNING: GetAsset 的网络重试耗尽后，下一次查询仍必须复用已保存的上游 ID。
func TestUnifiedVideoMaterialGetAssetEOFResumesSavedBinding(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	var queries, creates atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("Action") != "GetAsset" {
			creates.Add(1)
			http.Error(w, "unexpected upstream write", http.StatusBadRequest)
			return
		}
		var input struct {
			ID string `json:"Id"`
		}
		require.NoError(t, common.DecodeJson(r.Body, &input))
		assert.Equal(t, "asset-upstream-eof", input.ID)
		if queries.Add(1) <= 4 {
			conn, _, err := w.(http.Hijacker).Hijack()
			require.NoError(t, err)
			require.NoError(t, conn.Close())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Result":{"Id":"asset-upstream-eof","Status":"Active"}}`))
	}))
	t.Cleanup(server.Close)
	aipTestClient(t, server)
	channel := &model.Channel{Id: 9903, Type: constant.ChannelTypeBytePlusDance, Key: "video-key|material-access|material-secret",
		Status: common.ChannelStatusEnabled, Group: "default"}
	channel.SetSetting(relaydto.ChannelSettings{AssetBaseURL: server.URL, AssetRegion: "cn-beijing", AssetProjectName: "default"})
	require.NoError(t, model.DB.Create(channel).Error)
	asset := &model.VideoAsset{PublicAssetID: "asset-public-eof", UserID: 7, TokenID: 8, ChannelID: channel.Id,
		Provider: model.VideoAssetProviderBytePlusDance, Status: "pending", AssetType: "Image",
		UpstreamAssetID: "asset-upstream-eof", UpstreamAssetURL: "asset://asset-upstream-eof"}
	require.NoError(t, model.InsertVideoAsset(asset))

	for attempt := range 2 {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=GetAsset&Version=2024-01-01", strings.NewReader(`{"Id":"asset-public-eof"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("id", 7)
		c.Set("token_id", 8)
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")

		UnifiedVideoMaterialVolcArk(c)

		if attempt == 0 {
			assert.Equal(t, http.StatusBadGateway, recorder.Code)
			assert.Equal(t, "asset_get_failed", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Code").String())
			assert.Equal(t, "The asset could not be queried. Please try again later.", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Message").String())
			stored, found, err := model.GetVideoAssetByTokenAndPublicID(8, asset.PublicAssetID)
			require.NoError(t, err)
			require.True(t, found)
			assert.Equal(t, "asset-upstream-eof", stored.UpstreamAssetID)
			assert.Equal(t, "pending", stored.Status)
		} else {
			assert.Equal(t, http.StatusOK, recorder.Code)
			assert.Equal(t, asset.PublicAssetID, gjson.GetBytes(recorder.Body.Bytes(), "Result.Id").String())
			assert.Equal(t, "Active", gjson.GetBytes(recorder.Body.Bytes(), "Result.Status").String())
		}
	}
	assert.EqualValues(t, 5, queries.Load())
	assert.Zero(t, creates.Load())
}

func TestUnifiedVideoMaterialDeleteIsIdempotentAndReturnsEmptyResult(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoAssetGroup{}))
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=DeleteAsset&Version=2024-01-01", strings.NewReader(`{"Id":"asset-missing"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 7)
	c.Set("token_id", 8)
	c.Set(common.RequestIdKey, "req-delete-test")

	UnifiedVideoMaterialVolcArk(c)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "DeleteAsset", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Action").String())
	result := gjson.GetBytes(recorder.Body.Bytes(), "Result")
	require.True(t, result.Exists())
	assert.Equal(t, "{}", result.Raw)
}

func TestUnifiedVideoMaterialLogsJSONRequestAndResponse(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoAssetGroup{}))

	logBuffer := captureUnifiedVideoMaterialTestLogs(t)

	requestBody := `{"Id":"asset-missing","ProjectName":"default"}`
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=DeleteAsset&Version=2024-01-01", strings.NewReader(requestBody))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("Authorization", "Bearer sk-client-secret")
	c.Set("id", 7)
	c.Set("token_id", 8)
	c.Set(common.RequestIdKey, "req-unified-material-log")

	UnifiedVideoMaterialVolcArk(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	logOutput := logBuffer.String()
	requestIndex := strings.Index(logOutput, "material_client_request ")
	responseIndex := strings.Index(logOutput, "material_client_response ")
	require.GreaterOrEqual(t, requestIndex, 0)
	require.Greater(t, responseIndex, requestIndex)
	assert.Contains(t, logOutput, `| req-unified-material-log | material_client_request`)
	assert.Contains(t, logOutput[requestIndex:responseIndex], `mode="unified"`)
	assert.Contains(t, logOutput[requestIndex:responseIndex], `path="/api/v3/"`)
	assert.NotContains(t, logOutput[requestIndex:responseIndex], `uri=`)
	assert.Contains(t, logOutput[requestIndex:responseIndex], `action="DeleteAsset"`)
	assert.Contains(t, logOutput[requestIndex:responseIndex], "body="+requestBody)
	assert.Contains(t, logOutput[responseIndex:], "body="+strings.TrimSpace(recorder.Body.String()))
	assert.NotContains(t, logOutput[requestIndex:responseIndex], `\"Id\"`)
	assert.Contains(t, logOutput[responseIndex:], `status_code=200 body=`+strings.TrimSpace(recorder.Body.String()))
	assert.Equal(t, 1, strings.Count(logOutput, "material_client_request "))
	assert.Equal(t, 1, strings.Count(logOutput, "material_client_response "))
	assert.NotContains(t, logOutput, "sk-client-secret")
}

func TestUnifiedVideoMaterialCreateAssetLogsCompleteSAEChain(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoAssetGroup{}))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/api/v1/assets", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ResponseMetadata":{"Region":"ap-southeast-1"},"id":"upstream-material-1","status":"completed"}`))
	}))
	t.Cleanup(server.Close)
	setting, err := common.Marshal(relaydto.ChannelSettings{AssetBaseURL: server.URL})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.Channel{
		Id:      9901,
		Type:    constant.ChannelTypeTurboVideo,
		Key:     "upstream-key",
		Status:  common.ChannelStatusEnabled,
		Name:    "turbo-material-log-test",
		Group:   "default",
		Setting: common.GetPointer(string(setting)),
	}).Error)

	logBuffer := captureUnifiedVideoMaterialTestLogs(t)
	const requestID = "req-unified-material-complete-chain"
	const idempotencyKey = "material-idempotency-secret"
	const idempotencyKeyHash = "de99c0ab51ce"
	requestBody := `{"Name":"reference","URL":"https://example.com/reference.png"}`
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=CreateAsset&Version=2024-01-01", strings.NewReader(requestBody))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("Idempotency-Key", idempotencyKey)
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), common.RequestIdKey, requestID))
	c.Set(common.RequestIdKey, requestID)
	c.Set("id", 7)
	c.Set("token_id", 8)
	common.SetContextKey(c, constant.ContextKeyUserQuota, 1)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")

	UnifiedVideoMaterialVolcArk(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "ap-southeast-1", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Region").String())
	assert.True(t, strings.HasPrefix(gjson.GetBytes(recorder.Body.Bytes(), "Result.Id").String(), "asset-"))
	assert.NotContains(t, recorder.Body.String(), "upstream-material-1")

	logOutput := logBuffer.String()
	for _, event := range []string{
		"material_client_request",
		"material_upstream_request",
		"material_upstream_response",
		"material_client_response",
	} {
		assert.Equal(t, 1, strings.Count(logOutput, event+" "), event)
		assert.Contains(t, logOutput, "| "+requestID+" | "+event, event)
	}
	assert.Contains(t, logOutput, "body="+requestBody)
	assert.Contains(t, logOutput, `idempotency_key_hash="`+idempotencyKeyHash+`"`)
	assert.NotContains(t, logOutput, "idempotency_key_present=")
	assert.NotContains(t, logOutput, "idempotency_key_sha256=")
	assert.Contains(t, logOutput, `"asset_type":"Image"`)
	assert.Contains(t, logOutput, `"id":"upstream-material-1"`)
	assert.NotContains(t, logOutput, "upstream-key")
	assert.NotContains(t, logOutput, idempotencyKey)

	publicAssetID := gjson.GetBytes(recorder.Body.Bytes(), "Result.Id").String()
	logBuffer.Reset()
	replayRecorder := httptest.NewRecorder()
	replayContext, _ := gin.CreateTestContext(replayRecorder)
	replayContext.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=CreateAsset&Version=2024-01-01", strings.NewReader(requestBody))
	replayContext.Request.Header.Set("Content-Type", "application/json")
	replayContext.Request.Header.Set("Idempotency-Key", idempotencyKey)
	replayContext.Request = replayContext.Request.WithContext(context.WithValue(replayContext.Request.Context(), common.RequestIdKey, "req-unified-material-replay"))
	replayContext.Set(common.RequestIdKey, "req-unified-material-replay")
	replayContext.Set("id", 7)
	replayContext.Set("token_id", 8)
	common.SetContextKey(replayContext, constant.ContextKeyUserQuota, 0)
	common.SetContextKey(replayContext, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(replayContext, constant.ContextKeyUsingGroup, "default")

	UnifiedVideoMaterialVolcArk(replayContext)

	require.Equal(t, http.StatusOK, replayRecorder.Code)
	assert.Equal(t, publicAssetID, gjson.GetBytes(replayRecorder.Body.Bytes(), "Result.Id").String())
	replayLogs := logBuffer.String()
	assert.Equal(t, 1, strings.Count(replayLogs, "material_client_request "))
	assert.Equal(t, 1, strings.Count(replayLogs, "material_client_response "))
	assert.Zero(t, strings.Count(replayLogs, "material_upstream_request "))
	assert.Zero(t, strings.Count(replayLogs, "material_upstream_response "))
	assert.Contains(t, replayLogs, `idempotency_key_hash="`+idempotencyKeyHash+`"`)
	assert.Contains(t, replayLogs, `idempotency_result="replayed"`)
	assert.Contains(t, replayLogs, `existing_public_asset_id="`+publicAssetID+`"`)
	assert.Contains(t, replayLogs, `existing_status="completed"`)
	assert.Regexp(t, `existing_created_at=[1-9][0-9]*`, replayLogs)
	assert.NotContains(t, replayLogs, idempotencyKey)
}

func TestUnifiedVideoMaterialCreateAssetRejectsNonPositiveUserQuota(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/v3/?Action=CreateAsset&Version=2024-01-01",
		strings.NewReader(`{"Name":"reference","URL":"https://example.com/reference.png"}`),
	)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, "req-zero-balance")
	c.Set("id", 7)
	c.Set("token_id", 8)
	common.SetContextKey(c, constant.ContextKeyUserQuota, 0)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")

	UnifiedVideoMaterialVolcArk(c)

	require.Equal(t, http.StatusForbidden, recorder.Code)
	assert.Equal(t, "req-zero-balance", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.RequestId").String())
	assert.Equal(t, "CreateAsset", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Action").String())
	assert.Equal(t, "insufficient_user_quota", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Code").String())
	assert.Equal(t, "The user account balance is insufficient.", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Message").String())
	assert.False(t, gjson.GetBytes(recorder.Body.Bytes(), "Result").Exists())

	var assetCount int64
	require.NoError(t, model.DB.Model(&model.VideoAsset{}).Count(&assetCount).Error)
	assert.Zero(t, assetCount)
}

func TestUnifiedVideoMaterialDeleteGroupReturnsEmptyResult(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoAssetGroup{}))
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=DeleteAssetGroup&Version=2024-01-01", strings.NewReader(`{"Id":"group-missing"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 7)
	c.Set("token_id", 8)
	c.Set(common.RequestIdKey, "req-delete-group-test")

	UnifiedVideoMaterialVolcArk(c)

	assert.Equal(t, http.StatusOK, recorder.Code)
	result := gjson.GetBytes(recorder.Body.Bytes(), "Result")
	require.True(t, result.Exists())
	assert.Equal(t, "{}", result.Raw)
}

func TestUnifiedVideoMaterialListAssetsAllowsEmptyGroupFilter(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoAssetGroup{}))
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=ListAssets&Version=2024-01-01", strings.NewReader(`{}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 7)
	c.Set("token_id", 8)
	c.Set(common.RequestIdKey, "req-list-assets-test")

	UnifiedVideoMaterialVolcArk(c)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, int64(0), gjson.GetBytes(recorder.Body.Bytes(), "Result.TotalCount").Int())
	assert.Equal(t, 0, len(gjson.GetBytes(recorder.Body.Bytes(), "Result.Items").Array()))
}

func TestUnifiedVideoMaterialRejectsLegacyUnknownFilterField(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=ListAssets&Version=2024-01-01", strings.NewReader(`{"Filter":{"Ids":["asset-legacy"]}}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 7)
	c.Set("token_id", 8)
	c.Set(common.RequestIdKey, "req-unknown-field-test")

	UnifiedVideoMaterialVolcArk(c)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Equal(t, "InvalidParameter", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Code").String())
	assert.Equal(t, "The request contains invalid or unsupported parameters.", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Message").String())
}

func TestUnifiedVideoMaterialCreateAssetRejectsLegacyFieldsAsInvalidParameters(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logBuffer := captureUnifiedVideoMaterialTestLogs(t)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/v3/?Action=CreateAsset&Version=2024-01-01",
		strings.NewReader(`{"name":"reference","url":"https://example.com/reference.png","asset_type":"Image"}`),
	)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, "req-legacy-create-fields")

	UnifiedVideoMaterialVolcArk(c)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Equal(t, "InvalidParameter", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Code").String())
	assert.Equal(t, "The request contains invalid or unsupported parameters.", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Message").String())
	assert.NotContains(t, logBuffer.String(), "material_internal_error")
}

func TestUnifiedVideoMaterialCreateAssetAcceptsExtraFields(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	logBuffer := captureUnifiedVideoMaterialTestLogs(t)
	const groupID = "group-20261026022718-yje6w"
	const assetName = "3c8225a88c704c3cb9603823f4eb6372.png"
	const sourceURL = "https://astral-static.yiqishequn.com/ai_metis/image/27e664f9-e4e8-4716-ba7c-4aea8edd9f9c/image_generator/3c8225a88c704c3cb9603823f4eb6372.png"
	upstreamBodies := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/v1/assets", r.URL.Path)
		var body map[string]any
		if !assert.NoError(t, common.DecodeJson(r.Body, &body)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		upstreamBodies <- body
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"upstream-extra-fields-asset","status":"completed"}`))
	}))
	t.Cleanup(server.Close)
	setting, err := common.Marshal(relaydto.ChannelSettings{AssetBaseURL: server.URL})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.Channel{
		Id: 9901, Type: constant.ChannelTypeTurboVideo, Key: "upstream-key",
		Status: common.ChannelStatusEnabled, Name: "turbo-material-extra-fields", Group: "default",
		Setting: common.GetPointer(string(setting)),
	}).Error)
	group := &model.VideoAssetGroup{
		PublicGroupID: groupID, UserID: 734, TokenID: 820233,
		ChannelID: 9901, Provider: model.VideoAssetProviderTurboVideo,
		UpstreamGroupID: "upstream-extra-fields-group", Name: "reference",
		Status: model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/v3/?Action=CreateAsset&Version=2024-01-01",
		strings.NewReader(`{"AssetType":"Image","GroupId":"`+groupID+`","Name":"`+assetName+`","ProjectName":"default","URL":"`+sourceURL+`","model":"doubao-seedance-2-0-fast-260128"}`),
	)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, "req-create-extra-fields")
	c.Set("id", 734)
	c.Set("token_id", 820233)
	common.SetContextKey(c, constant.ContextKeyUserQuota, 1)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })

	UnifiedVideoMaterialVolcArk(c)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	publicAssetID := gjson.GetBytes(recorder.Body.Bytes(), "Result.Id").String()
	assert.True(t, strings.HasPrefix(publicAssetID, "asset-"))
	assert.NotContains(t, recorder.Body.String(), "upstream-extra-fields-asset")
	require.Len(t, upstreamBodies, 1)
	assert.Equal(t, map[string]any{
		"group_id": "upstream-extra-fields-group", "name": assetName, "url": sourceURL, "asset_type": "Image",
	}, <-upstreamBodies)
	asset, found, err := model.GetVideoAssetByTokenAndPublicID(820233, publicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, group.ID, asset.GroupID)
	assert.Equal(t, 9901, asset.ChannelID)
	assert.Equal(t, assetName, asset.DisplayName)
	assert.NotContains(t, logBuffer.String(), "material_internal_error")
}

func TestUnifiedVideoMaterialRejectsMalformedJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/v3/?Action=CreateAsset&Version=2024-01-01",
		strings.NewReader(`{"URL":`),
	)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, "req-malformed-create")

	UnifiedVideoMaterialVolcArk(c)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Equal(t, "InvalidParameter", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Code").String())
	assert.Equal(t, "The request body is not valid JSON.", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Message").String())
}

func TestUnifiedVideoMaterialCreateGroupRequiresOfficialName(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=CreateAssetGroup&Version=2024-01-01", strings.NewReader(`{}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 7)
	c.Set("token_id", 8)
	c.Set(common.RequestIdKey, "req-group-name-test")

	UnifiedVideoMaterialVolcArk(c)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Equal(t, "MissingParameter", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Code").String())
	assert.Equal(t, "Name is required", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Message").String())
}

func TestUnifiedVideoMaterialCreateAssetRequiresURL(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=CreateAsset&Version=2024-01-01", strings.NewReader(`{"Name":"reference"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 7)
	c.Set("token_id", 8)

	UnifiedVideoMaterialVolcArk(c)

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Equal(t, "MissingParameter", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Code").String())
	assert.Equal(t, "URL is required", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Message").String())
}

func TestUnifiedVideoMaterialRejectsMissingResourceIDs(t *testing.T) {
	tests := []struct {
		name     string
		action   string
		body     string
		wantCode string
	}{
		{name: "get group", action: videoMaterialActionGetGroup, body: `{}`, wantCode: "MissingParameter"},
		{name: "update group", action: videoMaterialActionUpdateGroup, body: `{"Name":"renamed"}`, wantCode: "MissingParameter"},
		{name: "delete group", action: videoMaterialActionDeleteGroup, body: `{}`, wantCode: "MissingParameter"},
		{name: "get asset", action: videoMaterialActionGetAsset, body: `{}`, wantCode: "MissingParameter.AssetID"},
		{name: "update asset", action: videoMaterialActionUpdateAsset, body: `{"Name":"renamed"}`, wantCode: "MissingParameter"},
		{name: "delete asset", action: videoMaterialActionDeleteAsset, body: `{}`, wantCode: "MissingParameter"},
		{name: "empty group filter", action: videoMaterialActionListGroups, body: `{"Filter":{"GroupIds":[""]}}`, wantCode: "InvalidParameter"},
		{name: "empty asset group filter", action: videoMaterialActionListAssets, body: `{"Filter":{"GroupIds":[""]}}`, wantCode: "InvalidParameter"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action="+test.action+"&Version=2024-01-01", strings.NewReader(test.body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set("id", 7)
			c.Set("token_id", 8)

			UnifiedVideoMaterialVolcArk(c)

			assert.Equal(t, http.StatusBadRequest, recorder.Code)
			assert.Equal(t, test.wantCode, gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Code").String())
			assert.Contains(t, gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Error.Message").String(), "required")
		})
	}
}

func TestUnifiedVideoMaterialUngroupedAssetDTOOmitsGroupID(t *testing.T) {
	payload, err := common.Marshal(unifiedVideoMaterialAssetToDTO(service.UnifiedVideoAssetRecord{
		Asset: &model.VideoAsset{
			PublicAssetID: "asset-ungrouped",
			ProjectName:   model.VideoAssetDefaultProjectName,
			AssetType:     "Image",
			Status:        model.VideoAssetStatusCompleted,
		},
	}))
	require.NoError(t, err)
	assert.False(t, gjson.GetBytes(payload, "GroupId").Exists())
	assert.Equal(t, "asset-ungrouped", gjson.GetBytes(payload, "Id").String())
	assert.Equal(t, model.VideoAssetDefaultProjectName, gjson.GetBytes(payload, "ProjectName").String())
}

func TestUnifiedVideoMaterialGroupTitleOnlyAppearsInList(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(
		&model.MaterialLibrary{}, &model.MaterialLibraryChannel{}, &model.VideoAssetGroup{}, &model.VideoAssetGroupMaterialBinding{},
	))
	group := &model.VideoAssetGroup{
		PublicGroupID:   "group-title-contract",
		UserID:          7,
		TokenID:         8,
		ChannelID:       10,
		Provider:        model.VideoAssetProviderTurboVideo,
		UpstreamGroupID: "group-title-upstream",
		Name:            "campaign",
		Status:          model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	library, err := model.EnsureMaterialLibrary(
		strings.Repeat("a", 64), strings.Repeat("b", 64), group.Provider, "ap-southeast-1", group.ChannelID,
	)
	require.NoError(t, err)
	require.NoError(t, model.InsertVideoAssetGroupMaterialBinding(&model.VideoAssetGroupMaterialBinding{
		GroupID: group.ID, LibraryKey: library.IdentityHash, MaterialLibraryID: library.ID,
		ChannelID: group.ChannelID, Provider: group.Provider, UpstreamGroupID: group.UpstreamGroupID,
		Status: model.VideoAssetGroupBindingStatusActive,
	}))

	listRecorder := httptest.NewRecorder()
	listContext, _ := gin.CreateTestContext(listRecorder)
	listContext.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=ListAssetGroups&Version=2024-01-01", strings.NewReader(`{}`))
	listContext.Request.Header.Set("Content-Type", "application/json")
	listContext.Set("id", group.UserID)
	listContext.Set("token_id", group.TokenID)
	UnifiedVideoMaterialVolcArk(listContext)

	require.Equal(t, http.StatusOK, listRecorder.Code)
	assert.Equal(t, "ap-southeast-1", gjson.GetBytes(listRecorder.Body.Bytes(), "ResponseMetadata.Region").String())
	assert.Equal(t, group.Name, gjson.GetBytes(listRecorder.Body.Bytes(), "Result.Items.0.Title").String())

	detailRecorder := httptest.NewRecorder()
	detailContext, _ := gin.CreateTestContext(detailRecorder)
	detailContext.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=GetAssetGroup&Version=2024-01-01", strings.NewReader(`{"Id":"group-title-contract"}`))
	detailContext.Request.Header.Set("Content-Type", "application/json")
	detailContext.Set("id", group.UserID)
	detailContext.Set("token_id", group.TokenID)
	UnifiedVideoMaterialVolcArk(detailContext)

	require.Equal(t, http.StatusOK, detailRecorder.Code)
	assert.Equal(t, "ap-southeast-1", gjson.GetBytes(detailRecorder.Body.Bytes(), "ResponseMetadata.Region").String())
	assert.Equal(t, group.Name, gjson.GetBytes(detailRecorder.Body.Bytes(), "Result.Name").String())
	assert.False(t, gjson.GetBytes(detailRecorder.Body.Bytes(), "Result.Title").Exists())
}

func TestUnifiedVideoMaterialListGroupsFallsBackForMixedRegions(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(
		&model.MaterialLibrary{}, &model.MaterialLibraryChannel{}, &model.VideoAssetGroup{}, &model.VideoAssetGroupMaterialBinding{},
	))
	for index, region := range []string{"ap-southeast-1", "eu-west-1"} {
		channelID := 20 + index
		group := &model.VideoAssetGroup{
			PublicGroupID: fmt.Sprintf("group-mixed-region-%d", index), UserID: 7, TokenID: 8,
			ChannelID: channelID, Provider: model.VideoAssetProviderTurboVideo,
			UpstreamGroupID: fmt.Sprintf("group-upstream-%d", index), Name: fmt.Sprintf("group-%d", index),
			Status: model.VideoAssetGroupStatusActive,
		}
		require.NoError(t, model.InsertVideoAssetGroup(group))
		library, err := model.EnsureMaterialLibrary(
			strings.Repeat(fmt.Sprintf("%d", index+1), 64), strings.Repeat(fmt.Sprintf("%d", index+3), 64),
			group.Provider, region, channelID,
		)
		require.NoError(t, err)
		require.NoError(t, model.InsertVideoAssetGroupMaterialBinding(&model.VideoAssetGroupMaterialBinding{
			GroupID: group.ID, LibraryKey: library.IdentityHash, MaterialLibraryID: library.ID,
			ChannelID: channelID, Provider: group.Provider, UpstreamGroupID: group.UpstreamGroupID,
			Status: model.VideoAssetGroupBindingStatusActive,
		}))
	}

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=ListAssetGroups&Version=2024-01-01", strings.NewReader(`{}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 7)
	c.Set("token_id", 8)
	UnifiedVideoMaterialVolcArk(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "cn-beijing", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Region").String())
	assert.Equal(t, int64(2), gjson.GetBytes(recorder.Body.Bytes(), "Result.TotalCount").Int())
}

func TestUnifiedVideoMaterialListAssetsUsesLibraryRegionProjection(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.MaterialLibrary{}, &model.MaterialLibraryChannel{}))
	library, err := model.EnsureMaterialLibrary(
		strings.Repeat("5", 64), strings.Repeat("6", 64), model.VideoAssetProviderTurboVideo, "ap-southeast-1", 30,
	)
	require.NoError(t, err)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID: "asset-region-projection", UserID: 7, TokenID: 8,
		ChannelID: 30, Provider: model.VideoAssetProviderTurboVideo,
		MaterialLibraryID: library.ID, MaterialLibraryKey: library.IdentityHash,
		AssetType: "Image", Status: model.VideoAssetStatusCompleted,
	}))

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v3/?Action=ListAssets&Version=2024-01-01", strings.NewReader(`{}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 7)
	c.Set("token_id", 8)
	UnifiedVideoMaterialVolcArk(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "ap-southeast-1", gjson.GetBytes(recorder.Body.Bytes(), "ResponseMetadata.Region").String())
	assert.Equal(t, int64(1), gjson.GetBytes(recorder.Body.Bytes(), "Result.TotalCount").Int())
}

func TestUnifiedVideoMaterialAssetResponseUsesOfficialURLAndHidesStoredSourceAndUpstreamIDs(t *testing.T) {
	record := service.UnifiedVideoAssetRecord{
		Asset: &model.VideoAsset{
			PublicAssetID:    "asset-public",
			Provider:         model.VideoAssetProviderTurboVideo,
			DisplayName:      "portrait",
			AssetType:        "Image",
			Status:           "completed",
			SourceURL:        "https://private.example.com/source.png",
			UpstreamAssetID:  "upstream-secret",
			UpstreamAssetURL: "asset://upstream-secret",
			RawResponse:      `{"id":"upstream-secret","url":"https://ark-media.example.com/portrait.png?X-Signature=public"}`,
			CreatedAt:        100,
			UpdatedAt:        200,
		},
		Group: &model.VideoAssetGroup{PublicGroupID: "group-public", ProjectName: "default"},
	}

	item := unifiedVideoMaterialAssetToDTO(record)
	body, err := common.Marshal(dto.VolcArkResponse[dto.VolcArkAssetItem]{Result: item})
	require.NoError(t, err)

	assert.Equal(t, "https://ark-media.example.com/portrait.png?X-Signature=public", item.URL)
	assert.NotContains(t, string(body), "private.example.com")
	assert.NotContains(t, string(body), "upstream-secret")
}

func TestUnifiedVideoMaterialGetAssetReturnsRefreshedOfficialURL(t *testing.T) {
	setupVideoAssetResolveTestDB(t)
	realURL := "https://ark-media.example.com/reference.png?X-Signature=refreshed"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/assets/upstream-reference" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"id":"upstream-reference","status":"Active","url":"` + realURL + `"}`))
	}))
	t.Cleanup(server.Close)
	setting, err := common.Marshal(relaydto.ChannelSettings{AssetBaseURL: server.URL})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.Channel{
		Id: 9911, Type: constant.ChannelTypeTurboVideo, Key: "upstream-key",
		Status: common.ChannelStatusEnabled, Name: "turbo-material", Group: "default",
		Setting: common.GetPointer(string(setting)),
	}).Error)
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
		PublicAssetID: "asset-public-reference", UserID: 7, TokenID: 8,
		ChannelID: 9911, Provider: model.VideoAssetProviderTurboVideo, Status: "pending",
		UpstreamAssetID: "upstream-reference", UpstreamAssetURL: "asset://upstream-reference",
		AssetType: "Image", DisplayName: "reference", ProjectName: model.VideoAssetDefaultProjectName,
	}))

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/v3/?Action=GetAsset&Version=2024-01-01",
		strings.NewReader(`{"Id":"asset-public-reference"}`),
	)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 7)
	c.Set("token_id", 8)
	c.Set(common.RequestIdKey, "request-get-asset-url")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")

	UnifiedVideoMaterialVolcArk(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "asset-public-reference", gjson.GetBytes(recorder.Body.Bytes(), "Result.Id").String())
	assert.Equal(t, realURL, gjson.GetBytes(recorder.Body.Bytes(), "Result.URL").String())
	assert.Equal(t, "Active", gjson.GetBytes(recorder.Body.Bytes(), "Result.Status").String())
	assert.NotContains(t, recorder.Body.String(), "asset://upstream-reference")
}

func TestUnifiedVideoMaterialAssetResponseMarksRepairTerminalStatesAsFailed(t *testing.T) {
	tests := []struct {
		status  string
		message string
	}{
		{status: model.VideoAssetStatusRepairFailed, message: "The asset could not be restored. Please upload it again."},
		{status: model.VideoAssetStatusRepairUnknown, message: "The asset restoration result is unknown. Please upload it again."},
	}
	for _, test := range tests {
		t.Run(test.status, func(t *testing.T) {
			item := unifiedVideoMaterialAssetToDTO(service.UnifiedVideoAssetRecord{
				Asset: &model.VideoAsset{
					PublicAssetID: "asset-repair-terminal",
					Status:        test.status,
				},
				Group: &model.VideoAssetGroup{PublicGroupID: "group-public"},
			})

			assert.Equal(t, "Failed", item.Status)
			assert.Equal(t, "asset_reupload_required", item.Error.Code)
			assert.Equal(t, test.message, item.Error.Message)
		})
	}
}

func TestUnifiedVideoMaterialAssetResponseUsesNormalizedUpstreamError(t *testing.T) {
	const upstreamMessage = "The request failed because the input video may contain sensitive information. Request ID: 202611022235132724FB47B885EC9D72DE asset-20261102223513-k6czl"
	item := unifiedVideoMaterialAssetToDTO(service.UnifiedVideoAssetRecord{
		Asset: &model.VideoAsset{
			PublicAssetID: "asset-failed",
			Status:        "failed",
			ErrorCode:     "InputVideoSensitiveContentDetected",
			Error:         upstreamMessage,
			RawResponse:   `{"upstream_asset_id":"must-not-leak"}`,
		},
	})
	body, err := common.Marshal(item)
	require.NoError(t, err)

	assert.Equal(t, "Failed", item.Status)
	assert.Equal(t, "InputVideoSensitiveContentDetected", item.Error.Code)
	assert.Equal(t, upstreamMessage, item.Error.Message)
	assert.NotContains(t, string(body), "must-not-leak")
}

func TestUnifiedVideoMaterialAssetResponseKeepsLegacyErrorCodeFallback(t *testing.T) {
	item := unifiedVideoMaterialAssetToDTO(service.UnifiedVideoAssetRecord{
		Asset: &model.VideoAsset{PublicAssetID: "asset-legacy-failed", Status: "failed", Error: "legacy error"},
	})

	assert.Equal(t, "asset_processing_failed", item.Error.Code)
	assert.Equal(t, "legacy error", item.Error.Message)
}
