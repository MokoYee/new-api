package controller

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type keyLookupAPIResponse struct {
	Success bool              `json:"success"`
	Message string            `json:"message"`
	Data    keyLookupResponse `json:"data"`
}

func setupKeyLookupControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	db := openTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Log{}))
	require.NoError(t, db.Create(&model.User{
		Id:       1,
		Username: "lookup-user",
		Password: "test-password",
		Group:    "default",
	}).Error)
	return db
}

func newKeyLookupContext(t *testing.T, payload map[string]string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()

	body, err := common.Marshal(payload)
	if err != nil {
		t.Fatalf("failed to marshal request payload: %v", err)
	}

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/key/lookup", bytes.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	return ctx, recorder
}

func decodeKeyLookupResponse(t *testing.T, recorder *httptest.ResponseRecorder) keyLookupAPIResponse {
	t.Helper()

	var response keyLookupAPIResponse
	if err := common.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode key lookup response: %v", err)
	}
	return response
}

func TestNormalizeLookupKey(t *testing.T) {
	cases := map[string]string{
		"raw-key":                "raw-key",
		"sk-raw-key":             "raw-key",
		"Bearer sk-raw-key":      "raw-key",
		"bearer sk-raw-key":      "raw-key",
		"Bearer   sk-raw-key   ": "raw-key",
		"  sk-lookupkey123456  ": "lookupkey123456",
	}

	for input, expected := range cases {
		if actual := normalizeLookupKey(input); actual != expected {
			t.Fatalf("normalizeLookupKey(%q) = %q, want %q", input, actual, expected)
		}
	}
}

func TestQueryKeyUsageRequiresTurnstileTokenWhenEnabled(t *testing.T) {
	previousEnabled := common.TurnstileCheckEnabled
	previousKeyLookupEnabled := common.TurnstileKeyLookupEnabled
	previousSiteKey := common.TurnstileSiteKey
	previousSecret := common.TurnstileSecretKey
	common.TurnstileCheckEnabled = true
	common.TurnstileKeyLookupEnabled = false
	common.TurnstileSiteKey = "test-site"
	common.TurnstileSecretKey = "test-secret"
	t.Cleanup(func() {
		common.TurnstileCheckEnabled = previousEnabled
		common.TurnstileKeyLookupEnabled = previousKeyLookupEnabled
		common.TurnstileSiteKey = previousSiteKey
		common.TurnstileSecretKey = previousSecret
	})

	ctx, recorder := newKeyLookupContext(t, map[string]string{"key": "sk-test"})

	QueryKeyUsage(ctx)

	response := decodeKeyLookupResponse(t, recorder)
	if response.Success {
		t.Fatalf("expected turnstile validation failure")
	}
	if !strings.Contains(response.Message, "Turnstile token") {
		t.Fatalf("expected turnstile error message, got %q", response.Message)
	}
}

func TestQueryKeyUsageRejectsWhenTurnstileDisabled(t *testing.T) {
	previousEnabled := common.TurnstileCheckEnabled
	previousKeyLookupEnabled := common.TurnstileKeyLookupEnabled
	common.TurnstileCheckEnabled = false
	common.TurnstileKeyLookupEnabled = false
	t.Cleanup(func() {
		common.TurnstileCheckEnabled = previousEnabled
		common.TurnstileKeyLookupEnabled = previousKeyLookupEnabled
	})

	ctx, recorder := newKeyLookupContext(t, map[string]string{"key": "sk-test"})

	QueryKeyUsage(ctx)

	response := decodeKeyLookupResponse(t, recorder)
	if response.Success {
		t.Fatalf("expected turnstile disabled failure")
	}
	if !strings.Contains(response.Message, "Turnstile 校验未启用") {
		t.Fatalf("expected turnstile disabled error message, got %q", response.Message)
	}
}

func TestQueryKeyUsageRequiresTurnstileTokenWhenKeyLookupEnabled(t *testing.T) {
	previousEnabled := common.TurnstileCheckEnabled
	previousKeyLookupEnabled := common.TurnstileKeyLookupEnabled
	previousSiteKey := common.TurnstileSiteKey
	previousSecret := common.TurnstileSecretKey
	common.TurnstileCheckEnabled = false
	common.TurnstileKeyLookupEnabled = true
	common.TurnstileSiteKey = "test-site"
	common.TurnstileSecretKey = "test-secret"
	t.Cleanup(func() {
		common.TurnstileCheckEnabled = previousEnabled
		common.TurnstileKeyLookupEnabled = previousKeyLookupEnabled
		common.TurnstileSiteKey = previousSiteKey
		common.TurnstileSecretKey = previousSecret
	})

	ctx, recorder := newKeyLookupContext(t, map[string]string{"key": "sk-test"})

	QueryKeyUsage(ctx)

	response := decodeKeyLookupResponse(t, recorder)
	if response.Success {
		t.Fatalf("expected turnstile validation failure")
	}
	if !strings.Contains(response.Message, "Turnstile token") {
		t.Fatalf("expected turnstile error message, got %q", response.Message)
	}
}

func TestQueryKeyUsageReturnsLatest100Records(t *testing.T) {
	db := setupKeyLookupControllerTestDB(t)

	previousEnabled := common.TurnstileCheckEnabled
	previousKeyLookupEnabled := common.TurnstileKeyLookupEnabled
	previousSiteKey := common.TurnstileSiteKey
	previousSecret := common.TurnstileSecretKey
	previousVerifyURL := turnstileVerifyURL
	verifyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("failed to parse turnstile request: %v", err)
		}
		if r.Form.Get("response") != "valid-turnstile" {
			t.Fatalf("unexpected turnstile response token %q", r.Form.Get("response"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	common.TurnstileCheckEnabled = true
	common.TurnstileKeyLookupEnabled = false
	common.TurnstileSiteKey = "test-site"
	common.TurnstileSecretKey = "test-secret"
	turnstileVerifyURL = verifyServer.URL
	t.Cleanup(func() {
		verifyServer.Close()
		common.TurnstileCheckEnabled = previousEnabled
		common.TurnstileKeyLookupEnabled = previousKeyLookupEnabled
		common.TurnstileSiteKey = previousSiteKey
		common.TurnstileSecretKey = previousSecret
		turnstileVerifyURL = previousVerifyURL
	})

	token := seedToken(t, db, 1, "lookup-token", "lookupkey1234567890")
	billingExpression := `p <= 200000 ? tier("standard", p * 5 + c * 30) : tier("long", p * 10 + c * 60)`
	encodedBillingExpression := base64.StdEncoding.EncodeToString([]byte(billingExpression))
	for i := 0; i < keyLookupLogLimit+5; i++ {
		log := &model.Log{
			UserId:            token.UserId,
			CreatedAt:         int64(1000 + i),
			Type:              model.LogTypeConsume,
			Content:           "模型倍率 1.00，分组倍率 1.00",
			Username:          "hidden-user",
			TokenName:         token.Name,
			ModelName:         "gpt-test",
			Quota:             10,
			PromptTokens:      20,
			CompletionTokens:  30,
			UseTime:           1,
			ChannelId:         99,
			TokenId:           token.Id,
			Ip:                "127.0.0.1",
			RequestId:         "req-hidden",
			UpstreamRequestId: "upstream-hidden",
			Other: common.MapToJsonStr(map[string]interface{}{
				"request_path":        "/v1/chat/completions",
				"cache_tokens":        3,
				"cache_write_tokens":  4,
				"frt":                 1250.0,
				"model_ratio":         0.0,
				"completion_ratio":    6.0,
				"group_ratio":         0.9,
				"user_group_ratio":    -1.0,
				"billing_mode":        "tiered_expr",
				"expr_b64":            encodedBillingExpression,
				"matched_tier":        "standard",
				"upstream_model_name": "hidden-upstream-model",
				"admin_info":          map[string]interface{}{"use_channel": []string{"hidden-channel"}},
			}),
		}
		if err := db.Create(log).Error; err != nil {
			t.Fatalf("failed to create usage log: %v", err)
		}
	}

	ctx, recorder := newKeyLookupContext(t, map[string]string{
		"key":       "Bearer sk-lookupkey1234567890",
		"turnstile": "valid-turnstile",
	})

	QueryKeyUsage(ctx)

	response := decodeKeyLookupResponse(t, recorder)
	if !response.Success {
		t.Fatalf("expected success, got message %q", response.Message)
	}
	if len(response.Data.Logs) != keyLookupLogLimit {
		t.Fatalf("expected %d logs, got %d", keyLookupLogLimit, len(response.Data.Logs))
	}
	if response.Data.Logs[0].CreatedAt != int64(1000+keyLookupLogLimit+4) {
		t.Fatalf("expected newest log first, got created_at=%d", response.Data.Logs[0].CreatedAt)
	}
	if response.Data.Summary.RequestCount != keyLookupLogLimit {
		t.Fatalf("expected request_count=%d, got %d", keyLookupLogLimit, response.Data.Summary.RequestCount)
	}
	if response.Data.Summary.NetQuota != keyLookupLogLimit*10 {
		t.Fatalf("expected net quota=%d, got %d", keyLookupLogLimit*10, response.Data.Summary.NetQuota)
	}
	latest := response.Data.Logs[0]
	require.NotNil(t, latest.FirstResponseTimeMs)
	assert.InDelta(t, 1250, *latest.FirstResponseTimeMs, 0.001)
	require.NotNil(t, latest.Pricing)
	require.NotNil(t, latest.Pricing.InputPrice)
	require.NotNil(t, latest.Pricing.OutputPrice)
	assert.InDelta(t, 5, *latest.Pricing.InputPrice, 0.001)
	assert.InDelta(t, 30, *latest.Pricing.OutputPrice, 0.001)
	assert.Nil(t, latest.Pricing.ModelRatio)
	assert.Nil(t, latest.Pricing.CompletionRatio)
	require.NotNil(t, response.Data.Token.CurrentGroupRatio)
	assert.InDelta(t, 1, *response.Data.Token.CurrentGroupRatio, 0.001)
	assert.False(t, response.Data.Token.HasSpecialRatio)
	if strings.Contains(recorder.Body.String(), token.Key) {
		t.Fatalf("response leaked full token key")
	}
	if strings.Contains(recorder.Body.String(), "req-hidden") ||
		strings.Contains(recorder.Body.String(), "upstream-hidden") ||
		strings.Contains(recorder.Body.String(), "127.0.0.1") ||
		strings.Contains(recorder.Body.String(), "hidden-channel") ||
		strings.Contains(recorder.Body.String(), "hidden-upstream-model") ||
		strings.Contains(recorder.Body.String(), encodedBillingExpression) ||
		strings.Contains(recorder.Body.String(), billingExpression) ||
		strings.Contains(recorder.Body.String(), "matched_tier") {
		t.Fatalf("response leaked internal log fields")
	}
}

func TestBuildKeyLookupPricingKeepsLegacyRatioAndRejectsZeroRatio(t *testing.T) {
	legacy := buildKeyLookupPricing(map[string]interface{}{
		"model_ratio":      2.5,
		"completion_ratio": 6.0,
	})
	require.NotNil(t, legacy)
	require.NotNil(t, legacy.ModelRatio)
	require.NotNil(t, legacy.CompletionRatio)
	assert.InDelta(t, 2.5, *legacy.ModelRatio, 0.001)
	assert.InDelta(t, 6, *legacy.CompletionRatio, 0.001)

	invalidTiered := buildKeyLookupPricing(map[string]interface{}{
		"billing_mode": "tiered_expr",
		"model_ratio":  0.0,
		"expr_b64":     "invalid-base64",
		"matched_tier": "standard",
	})
	assert.Nil(t, invalidTiered)
}

func TestQueryKeyUsageIncludesErrorsWithoutCountingSummary(t *testing.T) {
	db := setupKeyLookupControllerTestDB(t)

	previousEnabled := common.TurnstileCheckEnabled
	previousKeyLookupEnabled := common.TurnstileKeyLookupEnabled
	previousSiteKey := common.TurnstileSiteKey
	previousSecret := common.TurnstileSecretKey
	previousVerifyURL := turnstileVerifyURL
	verifyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("failed to parse turnstile request: %v", err)
		}
		if r.Form.Get("response") != "valid-turnstile" {
			t.Fatalf("unexpected turnstile response token %q", r.Form.Get("response"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	common.TurnstileCheckEnabled = false
	common.TurnstileKeyLookupEnabled = true
	common.TurnstileSiteKey = "test-site"
	common.TurnstileSecretKey = "test-secret"
	turnstileVerifyURL = verifyServer.URL
	t.Cleanup(func() {
		verifyServer.Close()
		common.TurnstileCheckEnabled = previousEnabled
		common.TurnstileKeyLookupEnabled = previousKeyLookupEnabled
		common.TurnstileSiteKey = previousSiteKey
		common.TurnstileSecretKey = previousSecret
		turnstileVerifyURL = previousVerifyURL
	})

	token := seedToken(t, db, 1, "lookup-token", "lookupkey-error")
	logs := []*model.Log{
		{
			UserId:           token.UserId,
			CreatedAt:        1001,
			Type:             model.LogTypeConsume,
			Content:          "模型倍率 1.00，分组倍率 1.00",
			TokenName:        token.Name,
			ModelName:        "gpt-test",
			Quota:            10,
			PromptTokens:     20,
			CompletionTokens: 30,
			UseTime:          1,
			TokenId:          token.Id,
		},
		{
			UserId:    token.UserId,
			CreatedAt: 1002,
			Type:      model.LogTypeError,
			Content:   "invalid request body",
			TokenName: token.Name,
			ModelName: "gpt-test",
			UseTime:   2,
			TokenId:   token.Id,
			Other: common.MapToJsonStr(map[string]interface{}{
				"request_path": "/v1/chat/completions",
			}),
		},
	}
	if err := db.Create(&logs).Error; err != nil {
		t.Fatalf("failed to create usage logs: %v", err)
	}

	ctx, recorder := newKeyLookupContext(t, map[string]string{
		"key":       "sk-lookupkey-error",
		"turnstile": "valid-turnstile",
	})

	QueryKeyUsage(ctx)

	response := decodeKeyLookupResponse(t, recorder)
	if !response.Success {
		t.Fatalf("expected success, got message %q", response.Message)
	}
	if len(response.Data.Logs) != 2 {
		t.Fatalf("expected 2 logs, got %d", len(response.Data.Logs))
	}
	if response.Data.Logs[0].Type != model.LogTypeError {
		t.Fatalf("expected newest error log first, got type=%d", response.Data.Logs[0].Type)
	}
	if response.Data.Summary.RequestCount != 1 {
		t.Fatalf("expected request_count=1, got %d", response.Data.Summary.RequestCount)
	}
	if response.Data.Summary.NetQuota != 10 {
		t.Fatalf("expected net quota=10, got %d", response.Data.Summary.NetQuota)
	}
}
