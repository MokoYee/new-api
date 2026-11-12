package middleware

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/vvdance"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	arkMaterialTestAccessKey = "AKAPark-material-auth-test-access-key"
	arkMaterialTestSecretKey = "ark-material-auth-test-secret-key"
)

func setupArkMaterialAuthTestDB(t *testing.T) (*model.User, *model.Token, *model.ArkCredential) {
	t.Helper()
	previousDB := model.DB
	previousType := common.MainDatabaseType()
	previousRedis := common.RedisEnabled
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.ArkCredential{}))
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetMainDatabaseType(previousType)
		common.RedisEnabled = previousRedis
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	user := &model.User{
		Username: "ark-material-user-" + strings.ReplaceAll(t.Name(), "/", "-"),
		Password: "password-placeholder",
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
		Group:    "default",
		Quota:    1000,
		AffCode:  "ark-material-aff-" + strings.ReplaceAll(t.Name(), "/", "-"),
	}
	require.NoError(t, db.Create(user).Error)
	token := &model.Token{
		UserId:         user.Id,
		Key:            "ark-material-token-" + strings.ReplaceAll(t.Name(), "/", "-"),
		Name:           "Ark material token",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
	}
	require.NoError(t, db.Create(token).Error)
	credential := &model.ArkCredential{
		UserId:      user.Id,
		TokenId:     token.Id,
		AccessKey:   arkMaterialTestAccessKey,
		SecretKey:   arkMaterialTestSecretKey,
		CreatedTime: common.GetTimestamp(),
	}
	require.NoError(t, db.Create(credential).Error)
	return user, token, credential
}

func signArkMaterialTestRequest(t *testing.T, request *http.Request, body []byte, accessKey, secretKey string, now time.Time) {
	signArkMaterialTestRequestWithRegion(t, request, body, accessKey, secretKey, arkMaterialRegion, now)
}

func signArkMaterialTestRequestWithRegion(t *testing.T, request *http.Request, body []byte, accessKey, secretKey, region string, now time.Time) {
	t.Helper()
	headers, err := vvdance.SignMaterialRequest(request.Method, request.URL, body, vvdance.Credentials{
		APIKey: accessKey, APISecret: secretKey,
	}, region, arkMaterialService, now)
	require.NoError(t, err)
	vvdance.ApplyMaterialHeaders(request, headers)
}

func arkMaterialErrorCode(t *testing.T, recorder *httptest.ResponseRecorder) string {
	t.Helper()
	var response dto.VolcArkErrorResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.NotNil(t, response.ResponseMetadata.Error)
	return response.ResponseMetadata.Error.Code
}

func TestVideoMaterialAccessRestrictsAllUserCredentials(t *testing.T) {
	user, token, credential := setupArkMaterialAuthTestDB(t)
	token.Key = "materialaccessfirstkey"
	require.NoError(t, model.DB.Model(token).Update("key", token.Key).Error)
	secondToken := *token
	secondToken.Id = 0
	secondToken.Key = "materialaccesssecondkey"
	require.NoError(t, model.DB.Create(&secondToken).Error)
	router := gin.New()
	router.Use(BodyStorageCleanup())
	router.POST("/api/v3/", VideoMaterialAuthDispatch(), VideoMaterialAccess(), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	for _, disabled := range []bool{false, true, false} {
		user.SetSetting(kitdto.UserSetting{VideoMaterialDisabled: disabled})
		require.NoError(t, model.DB.Model(user).Update("setting", user.Setting).Error)
		for _, authentication := range []string{token.Key, secondToken.Key, "hmac"} {
			for _, action := range []string{"CreateAssetGroup", "GetAssetGroup", "CreateAsset", "GetAsset", "ListAssets", "CreateVisualValidateSession"} {
				body := []byte(`{}`)
				request := httptest.NewRequest(http.MethodPost, "https://gateway.example/api/v3/?Action="+action+"&Version=2024-01-01", strings.NewReader(string(body)))
				if authentication == "hmac" {
					signArkMaterialTestRequest(t, request, body, credential.AccessKey, credential.SecretKey, time.Now().UTC())
				} else {
					request.Header.Set("Authorization", "Bearer sk-"+authentication)
				}
				recorder := httptest.NewRecorder()
				router.ServeHTTP(recorder, request)
				if disabled {
					require.Equal(t, http.StatusForbidden, recorder.Code, recorder.Body.String())
					assert.Equal(t, "AccessDenied", arkMaterialErrorCode(t, recorder))
				} else {
					assert.Equal(t, http.StatusNoContent, recorder.Code, recorder.Body.String())
				}
			}
		}
	}
}

func TestVideoMaterialAccessFailsClosedOnUnavailablePermission(t *testing.T) {
	user, _, _ := setupArkMaterialAuthTestDB(t)
	for _, test := range []struct {
		name    string
		userID  int
		setting string
	}{
		{name: "missing authentication", userID: 0},
		{name: "missing user", userID: user.Id + 1},
		{name: "invalid setting", userID: user.Id, setting: `{`},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, model.DB.Model(user).Update("setting", test.setting).Error)
			router := gin.New()
			router.GET("/v1/video/assets/example", func(c *gin.Context) { c.Set("id", test.userID) }, VideoMaterialAccess(), func(c *gin.Context) {
				t.Fatal("permission lookup failure must not reach material handling")
			})
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/video/assets/example", nil))
			assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
			assert.JSONEq(t, `{"error":{"code":"InternalError","type":"api_error","message":"Material library access could not be checked. Please try again later."}}`, recorder.Body.String())
		})
	}
	// 数据库异常也必须拒绝访问，不能以默认设置放行。
	require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("test_material_permission_failure", func(tx *gorm.DB) {
		tx.AddError(errors.New("permission database unavailable"))
	}))
	t.Cleanup(func() { _ = model.DB.Callback().Query().Remove("test_material_permission_failure") })
	router := gin.New()
	router.POST("/api/v3/", func(c *gin.Context) { c.Set("id", user.Id) }, VideoMaterialAccess())
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/v3/?Action=CreateAsset", strings.NewReader(`{}`)))
	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	assert.Equal(t, "InternalError", arkMaterialErrorCode(t, recorder))
}

func TestVerifyArkMaterialSignatureMatchesOfficialReferenceVector(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"GroupId":"group-test","ProjectName":"default"}`)
	now := time.Date(2026, time.August, 5, 8, 31, 46, 0, time.UTC)
	request := httptest.NewRequest(http.MethodPost, "https://vvdance.yongmuai.com/?Action=CreateAsset&Version=2024-01-01", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Date", "20260805T083146Z")
	request.Header.Set("X-Content-Sha256", "df1be21bde063e7aef90dd7e7e27cf9f9d97ff6b4d9f28f94fe604c0697586da")
	authorization := "HMAC-SHA256 Credential=access-key/20260805/cn-beijing/ark/request, SignedHeaders=content-type;host;x-content-sha256;x-date, Signature=c04c85ade370e76ba44c3d5740cc3062b29b014b1d78db30838324643d293589"
	request.Header.Set("Authorization", authorization)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = request
	t.Cleanup(func() { common.CleanupBodyStorage(context) })

	parsed, authErr := parseArkMaterialAuthorization(authorization)
	require.Nil(t, authErr)
	require.Nil(t, verifyArkMaterialSignature(context, parsed, "secret-key", now))
	restoredBody, err := io.ReadAll(context.Request.Body)
	require.NoError(t, err)
	assert.Equal(t, body, restoredBody)
}

func TestVideoMaterialAuthDispatchAuthenticatesHMACAndRestoresTokenContext(t *testing.T) {
	_, token, credential := setupArkMaterialAuthTestDB(t)
	gin.SetMode(gin.TestMode)
	body := []byte(`{"ProjectName":"default","PageNumber":1}`)
	var bodySeenByHandler []byte
	router := gin.New()
	router.Use(BodyStorageCleanup())
	router.POST("/api/v3/", VideoMaterialAuthDispatch(), func(c *gin.Context) {
		assert.Equal(t, token.UserId, c.GetInt("id"))
		assert.Equal(t, token.Id, c.GetInt("token_id"))
		assert.Equal(t, token.Key, c.GetString("token_key"))
		assert.Equal(t, "default", common.GetContextKeyString(c, constant.ContextKeyUsingGroup))
		assert.True(t, common.GetContextKeyBool(c, constant.ContextKeyUnifiedVideoMaterial))
		assert.True(t, common.GetContextKeyBool(c, constant.ContextKeyVolcArkVideoMaterial))
		var err error
		bodySeenByHandler, err = io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		c.Status(http.StatusNoContent)
	})
	request := httptest.NewRequest(http.MethodPost, "https://gateway.example/api/v3/?Action=ListAssets&Version=2024-01-01", strings.NewReader(string(body)))
	signArkMaterialTestRequest(t, request, body, credential.AccessKey, credential.SecretKey, time.Now().UTC())
	recorder := httptest.NewRecorder()

	router.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusNoContent, recorder.Code)
	assert.Equal(t, body, bodySeenByHandler)
}

func TestVideoMaterialAuthDispatchStoresNonDefaultRequestRegion(t *testing.T) {
	_, _, credential := setupArkMaterialAuthTestDB(t)
	gin.SetMode(gin.TestMode)
	body := []byte(`{"ProjectName":"default"}`)
	region := "ap-southeast-1"
	seenRegion := ""
	router := gin.New()
	router.Use(BodyStorageCleanup())
	router.POST("/api/v3/", VideoMaterialAuthDispatch(), func(c *gin.Context) {
		seenRegion = common.GetContextKeyString(c, constant.ContextKeyVideoMaterialRequestRegion)
		c.Status(http.StatusNoContent)
	})
	request := httptest.NewRequest(http.MethodPost, "https://gateway.example/api/v3/?Action=ListAssets&Version=2024-01-01", strings.NewReader(string(body)))
	signArkMaterialTestRequestWithRegion(t, request, body, credential.AccessKey, credential.SecretKey, region, time.Now().UTC())
	recorder := httptest.NewRecorder()

	router.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusNoContent, recorder.Code)
	assert.Equal(t, region, seenRegion)
}

func TestVideoMaterialAuthDispatchMarksBearerAsUnifiedMaterialRequest(t *testing.T) {
	_, token, _ := setupArkMaterialAuthTestDB(t)
	token.Key = "bearermaterialkey"
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", token.Id).Update("key", token.Key).Error)

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/api/v3/", VideoMaterialAuthDispatch(), func(c *gin.Context) {
		assert.True(t, common.GetContextKeyBool(c, constant.ContextKeyUnifiedVideoMaterial))
		assert.False(t, common.GetContextKeyBool(c, constant.ContextKeyVolcArkVideoMaterial))
		c.Status(http.StatusNoContent)
	})
	request := httptest.NewRequest(http.MethodPost, "/api/v3/?Action=ListAssets&Version=2024-01-01", strings.NewReader(`{}`))
	request.Header.Set("Authorization", "Bearer sk-"+token.Key)
	recorder := httptest.NewRecorder()

	router.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusNoContent, recorder.Code)
}

func TestVideoMaterialAuthDispatchNeverFallsBackFromMalformedBearer(t *testing.T) {
	nextCalled := false
	router := gin.New()
	router.POST("/api/v3/", VideoMaterialAuthDispatch(), func(c *gin.Context) {
		nextCalled = true
		c.Status(http.StatusNoContent)
	})
	request := httptest.NewRequest(http.MethodPost, "/api/v3/?Action=ListAssets&Version=2024-01-01", strings.NewReader(`{}`))
	request.Header.Set("Authorization", "Bearer sk-invalid unexpected")
	recorder := httptest.NewRecorder()

	router.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
	assert.JSONEq(t, `{"error":{"message":"invalid authorization scheme","type":"authentication_error"}}`, recorder.Body.String())
	assert.False(t, nextCalled, "Bearer 认证失败后不能进入 HMAC 或素材业务链路")
}

func TestVideoMaterialAuthDispatchPreservesLegacyErrorsOutsideHMAC(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name    string
		headers []string
	}{
		{name: "missing authorization"},
		{name: "duplicate authorization", headers: []string{"Bearer first", "Bearer second"}},
		{name: "unknown scheme", headers: []string{"Basic credential"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			nextCalled := false
			router := gin.New()
			router.POST("/api/v3/", VideoMaterialAuthDispatch(), func(c *gin.Context) {
				nextCalled = true
				c.Status(http.StatusNoContent)
			})
			request := httptest.NewRequest(http.MethodPost, "/api/v3/?Action=ListAssets&Version=2024-01-01", strings.NewReader(`{}`))
			for _, header := range test.headers {
				request.Header.Add("Authorization", header)
			}
			recorder := httptest.NewRecorder()

			router.ServeHTTP(recorder, request)

			assert.Equal(t, http.StatusUnauthorized, recorder.Code)
			assert.JSONEq(t, `{"error":{"message":"invalid authorization scheme","type":"authentication_error"}}`, recorder.Body.String())
			assert.False(t, nextCalled)
		})
	}
}

func TestVideoMaterialAuthDispatchRejectsInvalidHMACRequests(t *testing.T) {
	_, token, credential := setupArkMaterialAuthTestDB(t)
	gin.SetMode(gin.TestMode)
	now := time.Now().UTC()
	body := []byte(`{"ProjectName":"default"}`)

	tests := []struct {
		name       string
		prepare    func(*http.Request)
		wantStatus int
		wantCode   string
	}{
		{
			name: "unknown access key",
			prepare: func(request *http.Request) {
				signArkMaterialTestRequest(t, request, body, "AKAPunknown-access-key", credential.SecretKey, now)
			},
			wantStatus: http.StatusUnauthorized,
			wantCode:   "InvalidAccessKey",
		},
		{
			name: "tampered body",
			prepare: func(request *http.Request) {
				signArkMaterialTestRequest(t, request, []byte(`{"ProjectName":"other"}`), credential.AccessKey, credential.SecretKey, now)
			},
			wantStatus: http.StatusUnauthorized,
			wantCode:   "SignatureDoesNotMatch",
		},
		{
			name: "expired timestamp",
			prepare: func(request *http.Request) {
				signArkMaterialTestRequest(t, request, body, credential.AccessKey, credential.SecretKey, now.Add(-16*time.Minute))
			},
			wantStatus: http.StatusBadRequest,
			wantCode:   "InvalidTimestamp",
		},
		{
			name: "invalid credential region format",
			prepare: func(request *http.Request) {
				signArkMaterialTestRequest(t, request, body, credential.AccessKey, credential.SecretKey, now)
				request.Header.Set("Authorization", strings.Replace(request.Header.Get("Authorization"), "/cn-beijing/ark/request", "/ap_southeast_1/ark/request", 1))
			},
			wantStatus: http.StatusBadRequest,
			wantCode:   "InvalidAuthorization",
		},
		{
			name: "invalid credential service",
			prepare: func(request *http.Request) {
				signArkMaterialTestRequest(t, request, body, credential.AccessKey, credential.SecretKey, now)
				request.Header.Set("Authorization", strings.Replace(request.Header.Get("Authorization"), "/ark/request", "/material/request", 1))
			},
			wantStatus: http.StatusBadRequest,
			wantCode:   "InvalidCredential",
		},
		{
			name: "missing date",
			prepare: func(request *http.Request) {
				signArkMaterialTestRequest(t, request, body, credential.AccessKey, credential.SecretKey, now)
				request.Header.Del("X-Date")
			},
			wantStatus: http.StatusBadRequest,
			wantCode:   "MissingRequestInfo",
		},
		{
			name: "missing content type",
			prepare: func(request *http.Request) {
				signArkMaterialTestRequest(t, request, body, credential.AccessKey, credential.SecretKey, now)
				request.Header.Del("Content-Type")
			},
			wantStatus: http.StatusBadRequest,
			wantCode:   "MissingRequestInfo",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			nextCalled := false
			router := gin.New()
			router.Use(BodyStorageCleanup())
			router.POST("/api/v3/", VideoMaterialAuthDispatch(), func(c *gin.Context) {
				nextCalled = true
				c.Status(http.StatusNoContent)
			})
			request := httptest.NewRequest(http.MethodPost, "https://gateway.example/api/v3/?Action=ListAssets&Version=2024-01-01", strings.NewReader(string(body)))
			test.prepare(request)
			recorder := httptest.NewRecorder()

			router.ServeHTTP(recorder, request)

			assert.Equal(t, test.wantStatus, recorder.Code)
			assert.Equal(t, test.wantCode, arkMaterialErrorCode(t, recorder))
			assert.False(t, nextCalled)
		})
	}

	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", token.Id).Update("status", common.TokenStatusDisabled).Error)
	router := gin.New()
	router.Use(BodyStorageCleanup())
	router.POST("/api/v3/", VideoMaterialAuthDispatch(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	request := httptest.NewRequest(http.MethodPost, "https://gateway.example/api/v3/?Action=ListAssets&Version=2024-01-01", strings.NewReader(string(body)))
	signArkMaterialTestRequest(t, request, body, credential.AccessKey, credential.SecretKey, now)
	recorder := httptest.NewRecorder()

	router.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
	assert.Equal(t, "InvalidAccessKey", arkMaterialErrorCode(t, recorder))
}
