package controller

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func setupGatewayTelemetryControllerTestDB(t *testing.T) {
	t.Helper()
	originalLogDB := model.LOG_DB
	db, err := gorm.Open(sqlite.Open("file:gateway-telemetry-controller?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.RelayRequestOutcome{}, &model.RelayRequestTrace{}))
	require.NoError(t, db.Exec("DELETE FROM logs").Error)
	require.NoError(t, db.Exec("DELETE FROM relay_request_traces").Error)
	require.NoError(t, db.Exec("DELETE FROM relay_request_outcomes").Error)
	model.LOG_DB = db
	t.Cleanup(func() { model.LOG_DB = originalLogDB })
}

func TestGatewayTelemetryCursorRoundTripAndValidation(t *testing.T) {
	cursor := model.GatewayTelemetryCursor{Id: 123}
	encoded, err := encodeGatewayTelemetryCursor(cursor)
	require.NoError(t, err)
	decoded, err := decodeGatewayTelemetryCursor(encoded)
	require.NoError(t, err)
	assert.Equal(t, cursor, decoded)

	invalidVersion, err := common.Marshal(gatewayTelemetryCursorEnvelope{Version: 99, ID: 123})
	require.NoError(t, err)
	_, err = decodeGatewayTelemetryCursor(base64.RawURLEncoding.EncodeToString(invalidVersion))
	assert.Error(t, err)
	_, err = decodeGatewayTelemetryCursor("not-base64")
	assert.Error(t, err)
}

func TestGetGatewayTelemetryRequestOutcomesUsesKeysetPageWithoutTotal(t *testing.T) {
	setupGatewayTelemetryControllerTestDB(t)
	for _, requestID := range []string{"req-a", "req-b", "req-c"} {
		require.NoError(t, model.InsertRelayRequestTelemetry(&model.RelayRequestOutcome{
			RequestId: requestID, RecordedAt: 100, FinalOutcome: "first_attempt_success", RouteJson: "[]",
		}, nil))
	}

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/admin/telemetry/v1/request-outcomes?limit=2", nil)
	GetGatewayTelemetryRequestOutcomes(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	body := recorder.Body.String()
	assert.True(t, gjson.Get(body, "success").Bool())
	assert.Equal(t, int64(2), gjson.Get(body, "data.items.#").Int())
	assert.True(t, gjson.Get(body, "data.has_more").Bool())
	nextCursor := gjson.Get(body, "data.next_cursor").String()
	assert.NotEmpty(t, nextCursor)
	assert.False(t, gjson.Get(body, "data.total").Exists())

	recorder = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/admin/telemetry/v1/request-outcomes?limit=2&cursor="+nextCursor, nil)
	GetGatewayTelemetryRequestOutcomes(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "req-c", gjson.Get(recorder.Body.String(), "data.items.0.event_id").String())
	assert.False(t, gjson.Get(recorder.Body.String(), "data.has_more").Bool())
}

func TestGetGatewayTelemetryRequestOutcomesRejectsInvalidLimitAndCursor(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, target := range []string{
		"/api/admin/telemetry/v1/request-outcomes?limit=501",
		"/api/admin/telemetry/v1/request-outcomes?cursor=invalid",
	} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, target, nil)
		GetGatewayTelemetryRequestOutcomes(c)
		assert.Equal(t, http.StatusBadRequest, recorder.Code)
	}
}

func TestGetGatewayTelemetryBillingBackfillUsesCheckpointBounds(t *testing.T) {
	setupGatewayTelemetryControllerTestDB(t)
	t.Setenv("GATEWAY_TELEMETRY_ENABLED", "true")
	t.Setenv("GATEWAY_TELEMETRY_BILLING_EVENTS_ENABLED", "true")

	floor := &model.Log{RequestId: "req-floor", CreatedAt: 1, Type: model.LogTypeConsume}
	require.NoError(t, model.LOG_DB.Create(floor).Error)
	require.NoError(t, model.LOG_DB.Create(&model.Log{
		RequestId: "req-error", CreatedAt: 2, Type: model.LogTypeError,
	}).Error)
	require.NoError(t, model.LOG_DB.Create(&model.Log{
		RequestId: "req-refund", CreatedAt: 3, Type: model.LogTypeRefund,
	}).Error)
	latest := &model.Log{RequestId: "req-latest", CreatedAt: 4, Type: model.LogTypeConsume}
	require.NoError(t, model.LOG_DB.Create(latest).Error)

	floorCursor, err := encodeGatewayTelemetryCursor(model.GatewayTelemetryCursor{Id: int64(floor.Id)})
	require.NoError(t, err)
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(
		http.MethodGet,
		"/api/admin/telemetry/v1/billing-events/checkpoint?floor_cursor="+url.QueryEscape(floorCursor),
		nil,
	)
	GetGatewayTelemetryBillingCheckpoint(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	body := recorder.Body.String()
	assert.True(t, gjson.Get(body, "data.has_backfill").Bool())
	forwardCursor := gjson.Get(body, "data.forward_cursor").String()
	backfillCursor := gjson.Get(body, "data.backfill_cursor").String()
	decodedForward, err := decodeGatewayTelemetryCursor(forwardCursor)
	require.NoError(t, err)
	assert.Equal(t, int64(latest.Id), decodedForward.Id)

	recorder = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(
		http.MethodGet,
		"/api/admin/telemetry/v1/billing-events/backfill?limit=10&cursor="+
			url.QueryEscape(backfillCursor)+"&floor_cursor="+url.QueryEscape(floorCursor),
		nil,
	)
	GetGatewayTelemetryBillingBackfill(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	body = recorder.Body.String()
	assert.Equal(t, int64(2), gjson.Get(body, "data.items.#").Int())
	assert.Equal(t, "req-latest", gjson.Get(body, "data.items.0.request_id").String())
	assert.Equal(t, "req-refund", gjson.Get(body, "data.items.1.request_id").String())
	assert.False(t, gjson.Get(body, "data.has_more").Bool())
}

func TestGetGatewayTelemetryBillingCheckpointDoesNotMoveAHighCursorBackward(t *testing.T) {
	setupGatewayTelemetryControllerTestDB(t)
	t.Setenv("GATEWAY_TELEMETRY_ENABLED", "true")
	t.Setenv("GATEWAY_TELEMETRY_BILLING_EVENTS_ENABLED", "true")

	latest := &model.Log{RequestId: "req-latest", CreatedAt: 1, Type: model.LogTypeConsume}
	require.NoError(t, model.LOG_DB.Create(latest).Error)
	floorCursor, err := encodeGatewayTelemetryCursor(model.GatewayTelemetryCursor{Id: int64(latest.Id) + 100})
	require.NoError(t, err)

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(
		http.MethodGet,
		"/api/admin/telemetry/v1/billing-events/checkpoint?floor_cursor="+url.QueryEscape(floorCursor),
		nil,
	)
	GetGatewayTelemetryBillingCheckpoint(c)

	require.Equal(t, http.StatusOK, recorder.Code)
	body := recorder.Body.String()
	assert.False(t, gjson.Get(body, "data.has_backfill").Bool())
	assert.Equal(t, floorCursor, gjson.Get(body, "data.forward_cursor").String())
	assert.Empty(t, gjson.Get(body, "data.backfill_cursor").String())
}

func TestGatewayTelemetryExportRejectsClickHouseInsteadOfReturningEmptyPages(t *testing.T) {
	originalLogDatabaseType := common.LogDatabaseType()
	common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
	t.Cleanup(func() { common.SetLogDatabaseType(originalLogDatabaseType) })

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/admin/telemetry/v1/request-outcomes", nil)
	GetGatewayTelemetryRequestOutcomes(c)

	assert.Equal(t, http.StatusNotFound, recorder.Code)
	assert.False(t, gjson.Get(recorder.Body.String(), "success").Bool())
}

func TestGetGatewayTelemetryRequestTraceUsesExactRequestID(t *testing.T) {
	setupGatewayTelemetryControllerTestDB(t)
	require.NoError(t, model.InsertRelayRequestTelemetry(
		&model.RelayRequestOutcome{RequestId: "req-trace", RecordedAt: 100, FinalOutcome: "terminal_error_no_retry", RouteJson: "[1]"},
		&model.RelayRequestTrace{RequestId: "req-trace", RecordedAt: 100, FinalOutcome: "terminal_error_no_retry", AttemptsJson: "[]"},
	))

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/admin/telemetry/v1/request-traces/req-trace", nil)
	c.Params = gin.Params{{Key: "request_id", Value: "req-trace"}}
	GetGatewayTelemetryRequestTrace(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "req-trace", gjson.Get(recorder.Body.String(), "data.item.request_id").String())

	recorder = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/admin/telemetry/v1/request-traces/missing", nil)
	c.Params = gin.Params{{Key: "request_id", Value: "missing"}}
	GetGatewayTelemetryRequestTrace(c)
	assert.Equal(t, http.StatusNotFound, recorder.Code)
}
