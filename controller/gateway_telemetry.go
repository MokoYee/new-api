package controller

import (
	"context"
	"encoding/base64"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	gatewayTelemetryDefaultLimit        = 200
	gatewayTelemetryMaximumLimit        = 500
	gatewayTelemetryQueryTimeout        = 2 * time.Second
	gatewayTelemetryCursorVersion       = 1
	gatewayTelemetryGeneratedTimeFormat = time.RFC3339Nano
)

type gatewayTelemetryCursorEnvelope struct {
	Version int   `json:"v"`
	ID      int64 `json:"id"`
}

func GetGatewayTelemetrySchema(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"schema_version":             model.GatewayTelemetrySchemaVersion,
			"export_supported":           model.GatewayTelemetryExportSupported(),
			"streams":                    []string{"request_outcome", "request_trace", "billing_event"},
			"billing_backfill_supported": true,
			"cursor": gin.H{
				"version": gatewayTelemetryCursorVersion,
				"order":   []string{"id"},
			},
			"final_outcomes": []string{
				service.GatewayTelemetryOutcomeFirstAttemptSuccess,
				service.GatewayTelemetryOutcomeRecoveredSuccess,
				service.GatewayTelemetryOutcomeTerminalNoRetry,
				service.GatewayTelemetryOutcomeTerminalAfterRetry,
				service.GatewayTelemetryOutcomeStreamInterrupted,
				service.GatewayTelemetryOutcomeClientAborted,
				service.GatewayTelemetryOutcomeExcluded,
			},
			"default_limit": gatewayTelemetryDefaultLimit,
			"maximum_limit": gatewayTelemetryMaximumLimit,
			"generated_at":  time.Now().UTC().Format(gatewayTelemetryGeneratedTimeFormat),
		},
	})
}

func GetGatewayTelemetryRequestOutcomes(c *gin.Context) {
	if gatewayTelemetryExportUnavailable(c) {
		return
	}
	cursor, limit, err := parseGatewayTelemetryPage(c)
	if err != nil {
		gatewayTelemetryBadRequest(c, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), gatewayTelemetryQueryTimeout)
	defer cancel()
	rows, err := model.GetRelayRequestOutcomesAfterContext(ctx, cursor, limit+1)
	if err != nil {
		gatewayTelemetryQueryError(c)
		return
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	nextCursor := ""
	if len(rows) > 0 {
		nextCursor, err = encodeGatewayTelemetryCursor(model.GatewayTelemetryCursor{Id: rows[len(rows)-1].Id})
		if err != nil {
			gatewayTelemetryQueryError(c)
			return
		}
	}
	gatewayTelemetryPageResponse(c, rows, nextCursor, hasMore)
}

func GetGatewayTelemetryRequestTraces(c *gin.Context) {
	if gatewayTelemetryExportUnavailable(c) {
		return
	}
	cursor, limit, err := parseGatewayTelemetryPage(c)
	if err != nil {
		gatewayTelemetryBadRequest(c, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), gatewayTelemetryQueryTimeout)
	defer cancel()
	rows, err := model.GetRelayRequestTracesAfterContext(ctx, cursor, limit+1)
	if err != nil {
		gatewayTelemetryQueryError(c)
		return
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	nextCursor := ""
	if len(rows) > 0 {
		nextCursor, err = encodeGatewayTelemetryCursor(model.GatewayTelemetryCursor{Id: rows[len(rows)-1].Id})
		if err != nil {
			gatewayTelemetryQueryError(c)
			return
		}
	}
	gatewayTelemetryPageResponse(c, rows, nextCursor, hasMore)
}

func GetGatewayTelemetryBillingEvents(c *gin.Context) {
	if gatewayTelemetryExportUnavailable(c) {
		return
	}
	if !service.GatewayTelemetryBillingEventsEnabled() {
		gatewayTelemetryPageResponse(c, []model.BillingEvent{}, "", false)
		return
	}
	cursor, limit, err := parseGatewayTelemetryPage(c)
	if err != nil {
		gatewayTelemetryBadRequest(c, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), gatewayTelemetryQueryTimeout)
	defer cancel()
	rows, err := model.GetBillingEventsAfterContext(ctx, cursor, limit+1)
	if err != nil {
		gatewayTelemetryQueryError(c)
		return
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	nextCursor := ""
	if len(rows) > 0 {
		nextCursor, err = encodeGatewayTelemetryCursor(model.GatewayTelemetryCursor{Id: rows[len(rows)-1].Id})
		if err != nil {
			gatewayTelemetryQueryError(c)
			return
		}
	}
	gatewayTelemetryPageResponse(c, rows, nextCursor, hasMore)
}

func GetGatewayTelemetryBillingCheckpoint(c *gin.Context) {
	if gatewayTelemetryExportUnavailable(c) || gatewayTelemetryBillingUnavailable(c) {
		return
	}
	floor, err := decodeGatewayTelemetryCursor(strings.TrimSpace(c.Query("floor_cursor")))
	if err != nil {
		gatewayTelemetryBadRequest(c, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), gatewayTelemetryQueryTimeout)
	defer cancel()
	latest, err := model.GetLatestBillingEventCursorContext(ctx)
	if err != nil {
		gatewayTelemetryQueryError(c)
		return
	}
	if latest.Id <= floor.Id {
		forwardCursor := strings.TrimSpace(c.Query("floor_cursor"))
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data": gin.H{
				"schema_version":  model.GatewayTelemetrySchemaVersion,
				"forward_cursor":  forwardCursor,
				"backfill_cursor": "",
				"has_backfill":    false,
				"generated_at":    time.Now().UTC().Format(gatewayTelemetryGeneratedTimeFormat),
			},
		})
		return
	}
	if latest.Id == math.MaxInt64 {
		gatewayTelemetryQueryError(c)
		return
	}
	forwardCursor, err := encodeGatewayTelemetryCursor(latest)
	if err != nil {
		gatewayTelemetryQueryError(c)
		return
	}
	backfillCursor, err := encodeGatewayTelemetryCursor(model.GatewayTelemetryCursor{Id: latest.Id + 1})
	if err != nil {
		gatewayTelemetryQueryError(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"schema_version":  model.GatewayTelemetrySchemaVersion,
			"forward_cursor":  forwardCursor,
			"backfill_cursor": backfillCursor,
			"has_backfill":    true,
			"generated_at":    time.Now().UTC().Format(gatewayTelemetryGeneratedTimeFormat),
		},
	})
}

func GetGatewayTelemetryBillingBackfill(c *gin.Context) {
	if gatewayTelemetryExportUnavailable(c) || gatewayTelemetryBillingUnavailable(c) {
		return
	}
	cursor, limit, err := parseGatewayTelemetryPage(c)
	if err != nil {
		gatewayTelemetryBadRequest(c, err)
		return
	}
	floor, err := decodeGatewayTelemetryCursor(strings.TrimSpace(c.Query("floor_cursor")))
	if err != nil || cursor.Id <= 0 || floor.Id >= cursor.Id {
		gatewayTelemetryBadRequest(c, errors.New("invalid billing backfill bounds"))
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), gatewayTelemetryQueryTimeout)
	defer cancel()
	rows, err := model.GetBillingEventsBeforeContext(ctx, cursor, floor, limit+1)
	if err != nil {
		gatewayTelemetryQueryError(c)
		return
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	nextCursor := ""
	if len(rows) > 0 {
		if rows[len(rows)-1].Id <= 0 {
			gatewayTelemetryQueryError(c)
			return
		}
		nextCursor, err = encodeGatewayTelemetryCursor(model.GatewayTelemetryCursor{Id: rows[len(rows)-1].Id})
		if err != nil {
			gatewayTelemetryQueryError(c)
			return
		}
	}
	gatewayTelemetryPageResponse(c, rows, nextCursor, hasMore)
}

func GetGatewayTelemetryRequestTrace(c *gin.Context) {
	if gatewayTelemetryExportUnavailable(c) {
		return
	}
	requestID := strings.TrimSpace(c.Param("request_id"))
	if requestID == "" || len(requestID) > 64 {
		gatewayTelemetryBadRequest(c, errors.New("invalid request_id"))
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), gatewayTelemetryQueryTimeout)
	defer cancel()
	trace, err := model.GetRelayRequestTraceByRequestIdContext(ctx, requestID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "request trace not found"})
		return
	}
	if err != nil {
		gatewayTelemetryQueryError(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"schema_version": model.GatewayTelemetrySchemaVersion,
			"item":           trace,
			"generated_at":   time.Now().UTC().Format(gatewayTelemetryGeneratedTimeFormat),
		},
	})
}

func GetGatewayTelemetryHealth(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), gatewayTelemetryQueryTimeout)
	defer cancel()
	storageHealthy := model.CheckGatewayTelemetryStorage(ctx) == nil
	writers := []model.RelayTelemetryWriterHealth{}
	if storageHealthy {
		var err error
		writers, err = model.ListRelayTelemetryWriterHealth(ctx, time.Now().Add(-2*time.Minute).UnixMilli())
		if err != nil {
			storageHealthy = false
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"schema_version":   model.GatewayTelemetrySchemaVersion,
			"export_supported": model.GatewayTelemetryExportSupported(),
			"storage_healthy":  storageHealthy,
			"writer":           service.GetGatewayTelemetryHealth(),
			"writers":          writers,
			"generated_at":     time.Now().UTC().Format(gatewayTelemetryGeneratedTimeFormat),
		},
	})
}

func gatewayTelemetryExportUnavailable(c *gin.Context) bool {
	if model.GatewayTelemetryExportSupported() {
		return false
	}
	c.JSON(http.StatusNotFound, gin.H{
		"success": false,
		"message": model.ErrGatewayTelemetryExportUnsupported.Error(),
	})
	return true
}

func gatewayTelemetryBillingUnavailable(c *gin.Context) bool {
	if service.GatewayTelemetryBillingEventsEnabled() {
		return false
	}
	c.JSON(http.StatusNotFound, gin.H{
		"success": false,
		"message": "gateway billing telemetry is disabled",
	})
	return true
}

func parseGatewayTelemetryPage(c *gin.Context) (model.GatewayTelemetryCursor, int, error) {
	limit := gatewayTelemetryDefaultLimit
	if rawLimit := strings.TrimSpace(c.Query("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 || parsed > gatewayTelemetryMaximumLimit {
			return model.GatewayTelemetryCursor{}, 0, errors.New("limit must be between 1 and 500")
		}
		limit = parsed
	}
	cursor, err := decodeGatewayTelemetryCursor(strings.TrimSpace(c.Query("cursor")))
	return cursor, limit, err
}

func encodeGatewayTelemetryCursor(cursor model.GatewayTelemetryCursor) (string, error) {
	payload, err := common.Marshal(gatewayTelemetryCursorEnvelope{
		Version: gatewayTelemetryCursorVersion, ID: cursor.Id,
	})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(payload), nil
}

func decodeGatewayTelemetryCursor(raw string) (model.GatewayTelemetryCursor, error) {
	if raw == "" {
		return model.GatewayTelemetryCursor{}, nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return model.GatewayTelemetryCursor{}, errors.New("invalid cursor")
	}
	var envelope gatewayTelemetryCursorEnvelope
	if err := common.Unmarshal(payload, &envelope); err != nil {
		return model.GatewayTelemetryCursor{}, errors.New("invalid cursor")
	}
	if envelope.Version != gatewayTelemetryCursorVersion || envelope.ID <= 0 {
		return model.GatewayTelemetryCursor{}, errors.New("invalid cursor")
	}
	return model.GatewayTelemetryCursor{Id: envelope.ID}, nil
}

func gatewayTelemetryPageResponse(c *gin.Context, items any, nextCursor string, hasMore bool) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"schema_version": model.GatewayTelemetrySchemaVersion,
			"items":          items,
			"next_cursor":    nextCursor,
			"has_more":       hasMore,
			"generated_at":   time.Now().UTC().Format(gatewayTelemetryGeneratedTimeFormat),
		},
	})
}

func gatewayTelemetryBadRequest(c *gin.Context, err error) {
	c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
}

func gatewayTelemetryQueryError(c *gin.Context) {
	c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "gateway telemetry query failed"})
}
