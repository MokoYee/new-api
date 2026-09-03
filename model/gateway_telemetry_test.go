package model

import (
	"context"
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupGatewayTelemetryTestDB(t *testing.T) {
	t.Helper()
	originalLogDB := LOG_DB
	db, err := gorm.Open(sqlite.Open("file:gateway-telemetry?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Log{}, &RelayRequestOutcome{}, &RelayRequestTrace{}))
	require.NoError(t, db.Exec("DELETE FROM logs").Error)
	require.NoError(t, db.Exec("DELETE FROM relay_request_traces").Error)
	require.NoError(t, db.Exec("DELETE FROM relay_request_outcomes").Error)
	LOG_DB = db
	t.Cleanup(func() { LOG_DB = originalLogDB })
}

func TestInsertRelayRequestTelemetryIsIdempotent(t *testing.T) {
	setupGatewayTelemetryTestDB(t)

	first := &RelayRequestOutcome{RequestId: "req-1", RecordedAt: 100, FinalOutcome: "first_attempt_success", RouteJson: "[]"}
	require.NoError(t, InsertRelayRequestTelemetry(first, nil))
	require.NoError(t, InsertRelayRequestTelemetry(&RelayRequestOutcome{
		RequestId: "req-1", RecordedAt: 101, FinalOutcome: "terminal_error_no_retry", RouteJson: "[]",
	}, nil))

	var rows []RelayRequestOutcome
	require.NoError(t, LOG_DB.Find(&rows).Error)
	require.Len(t, rows, 1)
	assert.Equal(t, "req-1", rows[0].EventId)
	assert.Equal(t, "first_attempt_success", rows[0].FinalOutcome)
}

func TestGetRelayRequestOutcomesAfterUsesInsertionOrderedCursor(t *testing.T) {
	setupGatewayTelemetryTestDB(t)

	require.NoError(t, InsertRelayRequestTelemetry(&RelayRequestOutcome{
		RequestId: "req-newer-event-time", RecordedAt: 200, FinalOutcome: "first_attempt_success", RouteJson: "[]",
	}, nil))
	var first RelayRequestOutcome
	require.NoError(t, LOG_DB.Where("request_id = ?", "req-newer-event-time").First(&first).Error)

	// This event completed earlier but reached the asynchronous writer later.
	require.NoError(t, InsertRelayRequestTelemetry(&RelayRequestOutcome{
		RequestId: "req-late-arrival", RecordedAt: 100, FinalOutcome: "first_attempt_success", RouteJson: "[]",
	}, nil))

	rows, err := GetRelayRequestOutcomesAfter(GatewayTelemetryCursor{Id: first.Id}, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "req-late-arrival", rows[0].EventId)
	assert.Greater(t, rows[0].Id, first.Id)
}

func TestGatewayTelemetryExportExplicitlyRejectsClickHouseCursor(t *testing.T) {
	originalLogDatabaseType := common.LogDatabaseType()
	common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
	t.Cleanup(func() { common.SetLogDatabaseType(originalLogDatabaseType) })

	_, err := GetRelayRequestOutcomesAfter(GatewayTelemetryCursor{}, 10)
	assert.ErrorIs(t, err, ErrGatewayTelemetryExportUnsupported)
}

func TestMigrateGatewayTelemetryDBCreatesTablesAndHealthChecksThem(t *testing.T) {
	originalLogDB := LOG_DB
	db, err := gorm.Open(sqlite.Open("file:gateway-telemetry-migrate?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	LOG_DB = db
	t.Cleanup(func() { LOG_DB = originalLogDB })

	require.NoError(t, migrateGatewayTelemetryDB())
	assert.True(t, db.Migrator().HasTable(&RelayRequestOutcome{}))
	assert.True(t, db.Migrator().HasTable(&RelayRequestTrace{}))
	assert.False(t, db.Migrator().HasTable("billing_events"))
	assert.True(t, db.Migrator().HasTable(&RelayTelemetryWriterHealth{}))
	require.NoError(t, CheckGatewayTelemetryStorage(context.Background()))

	require.NoError(t, db.Migrator().DropTable(&RelayRequestTrace{}))
	assert.Error(t, CheckGatewayTelemetryStorage(context.Background()))
}

func TestUpsertRelayTelemetryWriterHealthKeepsLatestInstanceCounters(t *testing.T) {
	setupGatewayTelemetryTestDB(t)
	require.NoError(t, LOG_DB.AutoMigrate(&RelayTelemetryWriterHealth{}))
	require.NoError(t, LOG_DB.Exec("DELETE FROM relay_telemetry_writer_healths").Error)

	require.NoError(t, UpsertRelayTelemetryWriterHealth(&RelayTelemetryWriterHealth{
		SourceInstance: "node-a", Enqueued: 10, Written: 8, Dropped: 1, UpdatedAt: 100,
	}))
	require.NoError(t, UpsertRelayTelemetryWriterHealth(&RelayTelemetryWriterHealth{
		SourceInstance: "node-a", Enqueued: 20, Written: 18, Dropped: 2, UpdatedAt: 200,
	}))

	rows, err := ListRelayTelemetryWriterHealth(context.Background(), 0)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, int64(20), rows[0].Enqueued)
	assert.Equal(t, int64(2), rows[0].Dropped)
	assert.Equal(t, int64(200), rows[0].UpdatedAt)
}

func TestGetBillingEventsAfterContextReadsExistingConsumeLogs(t *testing.T) {
	setupGatewayTelemetryTestDB(t)

	consume := &Log{
		RequestId:        "req-billing",
		CreatedAt:        1,
		Type:             LogTypeConsume,
		UserId:           7,
		Username:         "customer",
		TokenId:          9,
		TokenName:        "token",
		Group:            "video",
		ChannelId:        90,
		ModelName:        "dreamina-seedance-2-0",
		Quota:            770000,
		PromptTokens:     10,
		CompletionTokens: 20,
		Other:            `{"is_task":true,"cache_read_tokens":123}`,
	}
	require.NoError(t, LOG_DB.Create(consume).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		RequestId: "req-error", CreatedAt: 2, Type: LogTypeError, UserId: 7,
	}).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		RequestId: "req-refund", CreatedAt: 3, Type: LogTypeRefund, UserId: 7,
		ModelName: "dreamina-seedance-2-0", Quota: 1000, Other: `{"task_id":"task-1","cache_tokens":"45"}`,
	}).Error)

	rows, err := GetBillingEventsAfterContext(context.Background(), GatewayTelemetryCursor{}, 10)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, fmt.Sprintf("log-%d", consume.Id), rows[0].EventId)
	assert.Equal(t, int64(1000), rows[0].RecordedAt)
	assert.Equal(t, "video_task", rows[0].BusinessKind)
	assert.Equal(t, "task_submit", rows[0].BillingStage)
	assert.Equal(t, 1, rows[0].BusinessRequestCount)
	assert.Equal(t, int64(770000), rows[0].QuotaUnits)
	assert.Equal(t, int64(10), rows[0].PromptTokens)
	assert.Equal(t, int64(20), rows[0].CompletionTokens)
	assert.Equal(t, int64(123), rows[0].CacheTokens)
	assert.Equal(t, "refund", rows[1].BillingEventType)
	assert.Equal(t, "task_refund", rows[1].BillingStage)
	assert.Zero(t, rows[1].BusinessRequestCount)
	assert.Equal(t, int64(45), rows[1].CacheTokens)

	afterConsume, err := GetBillingEventsAfterContext(
		context.Background(), GatewayTelemetryCursor{Id: int64(consume.Id)}, 10,
	)
	require.NoError(t, err)
	require.Len(t, afterConsume, 1)
	assert.Equal(t, "req-refund", afterConsume[0].RequestId)
}

func TestBillingEventSemanticsCountOnlyBusinessSubmissions(t *testing.T) {
	tests := []struct {
		name         string
		logType      int
		businessKind string
		other        map[string]interface{}
		wantStage    string
		wantRequests int
	}{
		{
			name: "relay consume", logType: LogTypeConsume, businessKind: "relay",
			wantStage: "relay_consume", wantRequests: 1,
		},
		{
			name: "task submit", logType: LogTypeConsume, businessKind: "video_task",
			other:     map[string]interface{}{"is_task": true, "task_id": "task-1"},
			wantStage: "task_submit", wantRequests: 1,
		},
		{
			name: "task supplement", logType: LogTypeConsume, businessKind: "video_task",
			other:     map[string]interface{}{"task_id": "task-1", "pre_consumed_quota": 100, "actual_quota": 120},
			wantStage: "task_settlement", wantRequests: 0,
		},
		{
			name: "task settlement refund", logType: LogTypeRefund, businessKind: "video_task",
			other:     map[string]interface{}{"task_id": "task-1", "pre_consumed_quota": 100, "actual_quota": 80},
			wantStage: "task_settlement", wantRequests: 0,
		},
		{
			name: "task failure refund", logType: LogTypeRefund, businessKind: "video_task",
			other:     map[string]interface{}{"task_id": "task-1", "reason": "failed"},
			wantStage: "task_refund", wantRequests: 0,
		},
		{
			name: "task adjustment", logType: LogTypeManage, businessKind: "async_task",
			other:     map[string]interface{}{"task_id": "task-1"},
			wantStage: "task_adjustment", wantRequests: 0,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stage, requests := billingEventSemantics(test.logType, test.businessKind, test.other)
			assert.Equal(t, test.wantStage, stage)
			assert.Equal(t, test.wantRequests, requests)
		})
	}
}

func TestGetLatestBillingEventCursorIgnoresNonBillingLogs(t *testing.T) {
	setupGatewayTelemetryTestDB(t)

	require.NoError(t, LOG_DB.Create(&Log{
		RequestId: "req-consume", CreatedAt: 1, Type: LogTypeConsume,
	}).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		RequestId: "req-error", CreatedAt: 2, Type: LogTypeError,
	}).Error)
	refund := &Log{RequestId: "req-refund", CreatedAt: 3, Type: LogTypeRefund}
	require.NoError(t, LOG_DB.Create(refund).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		RequestId: "req-latest-error", CreatedAt: 4, Type: LogTypeError,
	}).Error)

	cursor, err := GetLatestBillingEventCursorContext(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(refund.Id), cursor.Id)
}

func TestGetBillingEventsBeforeContextRespectsExclusiveBounds(t *testing.T) {
	setupGatewayTelemetryTestDB(t)

	floor := &Log{RequestId: "req-floor", CreatedAt: 1, Type: LogTypeConsume}
	require.NoError(t, LOG_DB.Create(floor).Error)
	require.NoError(t, LOG_DB.Create(&Log{
		RequestId: "req-error", CreatedAt: 2, Type: LogTypeError,
	}).Error)
	refund := &Log{RequestId: "req-refund", CreatedAt: 3, Type: LogTypeRefund}
	require.NoError(t, LOG_DB.Create(refund).Error)
	latest := &Log{RequestId: "req-latest", CreatedAt: 4, Type: LogTypeConsume}
	require.NoError(t, LOG_DB.Create(latest).Error)

	rows, err := GetBillingEventsBeforeContext(
		context.Background(),
		GatewayTelemetryCursor{Id: int64(latest.Id) + 1},
		GatewayTelemetryCursor{Id: int64(floor.Id)},
		10,
	)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "req-latest", rows[0].RequestId)
	assert.Equal(t, "req-refund", rows[1].RequestId)
}

func TestInsertRelayRequestTelemetryStoresTraceWithOutcome(t *testing.T) {
	setupGatewayTelemetryTestDB(t)

	outcome := &RelayRequestOutcome{
		RequestId: "req-trace", RecordedAt: 100, FinalOutcome: "recovered_success", RouteJson: "[1,2]",
	}
	trace := &RelayRequestTrace{
		RequestId: "req-trace", RecordedAt: 100, FinalOutcome: "recovered_success", AttemptsJson: "[]",
	}
	require.NoError(t, InsertRelayRequestTelemetry(outcome, trace))

	stored, err := GetRelayRequestTraceByRequestId("req-trace")
	require.NoError(t, err)
	assert.Equal(t, "req-trace", stored.EventId)
	assert.Equal(t, "recovered_success", stored.FinalOutcome)
}

func TestInsertRelayRequestTelemetryStoresTraceWithoutOutcome(t *testing.T) {
	setupGatewayTelemetryTestDB(t)

	trace := &RelayRequestTrace{
		RequestId: "req-trace-only", RecordedAt: 100, FinalOutcome: "terminal_error_no_retry", AttemptsJson: "[]",
	}
	require.NoError(t, InsertRelayRequestTelemetry(nil, trace))

	stored, err := GetRelayRequestTraceByRequestId("req-trace-only")
	require.NoError(t, err)
	assert.Equal(t, "req-trace-only", stored.EventId)
}

func TestInsertRelayRequestTelemetryBackfillsMissingTraceOnReplay(t *testing.T) {
	setupGatewayTelemetryTestDB(t)

	outcome := &RelayRequestOutcome{
		RequestId: "req-replay", RecordedAt: 100, FinalOutcome: "recovered_success", RouteJson: "[1,2]",
	}
	require.NoError(t, InsertRelayRequestTelemetry(outcome, nil))
	require.NoError(t, InsertRelayRequestTelemetry(outcome, &RelayRequestTrace{
		RequestId: "req-replay", RecordedAt: 100, FinalOutcome: "recovered_success", AttemptsJson: "[]",
	}))

	stored, err := GetRelayRequestTraceByRequestId("req-replay")
	require.NoError(t, err)
	assert.Equal(t, "req-replay", stored.EventId)
}

func TestInsertRelayRequestTelemetryBatchIsIdempotent(t *testing.T) {
	setupGatewayTelemetryTestDB(t)
	records := []RelayRequestTelemetryRecord{{
		Outcome: &RelayRequestOutcome{RequestId: "req-batch", RecordedAt: 100, FinalOutcome: "terminal_error_no_retry", RouteJson: "[7]"},
		Trace:   &RelayRequestTrace{RequestId: "req-batch", RecordedAt: 100, FinalOutcome: "terminal_error_no_retry", AttemptsJson: "[]"},
	}}

	require.NoError(t, InsertRelayRequestTelemetryBatch(records, 100))
	require.NoError(t, InsertRelayRequestTelemetryBatch(records, 100))

	var outcomeCount int64
	var traceCount int64
	require.NoError(t, LOG_DB.Model(&RelayRequestOutcome{}).Count(&outcomeCount).Error)
	require.NoError(t, LOG_DB.Model(&RelayRequestTrace{}).Count(&traceCount).Error)
	assert.Equal(t, int64(1), outcomeCount)
	assert.Equal(t, int64(1), traceCount)
}

func TestInsertRelayRequestTelemetryBatchStoresTraceOnlyRecords(t *testing.T) {
	setupGatewayTelemetryTestDB(t)
	records := []RelayRequestTelemetryRecord{{
		Trace: &RelayRequestTrace{
			RequestId: "req-batch-trace-only", RecordedAt: 100,
			FinalOutcome: "terminal_error_no_retry", AttemptsJson: "[]",
		},
	}}

	require.NoError(t, InsertRelayRequestTelemetryBatch(records, 100))

	var outcomeCount int64
	var traceCount int64
	require.NoError(t, LOG_DB.Model(&RelayRequestOutcome{}).Count(&outcomeCount).Error)
	require.NoError(t, LOG_DB.Model(&RelayRequestTrace{}).Count(&traceCount).Error)
	assert.Zero(t, outcomeCount)
	assert.Equal(t, int64(1), traceCount)
}

func TestDeleteOldGatewayTelemetryBatchesRespectCutoffAndLimit(t *testing.T) {
	setupGatewayTelemetryTestDB(t)
	for _, recordedAt := range []int64{100, 200, 300, 400} {
		requestID := fmt.Sprintf("req-retention-%d", recordedAt)
		record := RelayRequestTelemetryRecord{
			Outcome: &RelayRequestOutcome{
				RequestId: requestID, RecordedAt: recordedAt, FinalOutcome: "first_attempt_success", RouteJson: "[]",
			},
			Trace: &RelayRequestTrace{
				RequestId: requestID, RecordedAt: recordedAt, FinalOutcome: "terminal_error_no_retry", AttemptsJson: "[]",
			},
		}
		require.NoError(t, InsertRelayRequestTelemetryBatch([]RelayRequestTelemetryRecord{record}, 1))
	}

	deletedOutcomes, err := DeleteOldRelayRequestOutcomesBatch(context.Background(), 350, 2)
	require.NoError(t, err)
	assert.Equal(t, int64(2), deletedOutcomes)
	deletedTraces, err := DeleteOldRelayRequestTracesBatch(context.Background(), 350, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(3), deletedTraces)

	var outcomes []RelayRequestOutcome
	var traces []RelayRequestTrace
	require.NoError(t, LOG_DB.Order("recorded_at").Find(&outcomes).Error)
	require.NoError(t, LOG_DB.Order("recorded_at").Find(&traces).Error)
	require.Len(t, outcomes, 2)
	assert.Equal(t, int64(300), outcomes[0].RecordedAt)
	assert.Equal(t, int64(400), outcomes[1].RecordedAt)
	require.Len(t, traces, 1)
	assert.Equal(t, int64(400), traces[0].RecordedAt)
}
