package model

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const GatewayTelemetrySchemaVersion = 1

var ErrGatewayTelemetryExportUnsupported = errors.New("gateway telemetry export does not support ClickHouse log storage")

type RelayRequestOutcome struct {
	Id                     int64  `json:"-" gorm:"primaryKey;autoIncrement"`
	EventId                string `json:"event_id" gorm:"type:varchar(64);not null;uniqueIndex:idx_relay_outcome_event;index:idx_relay_outcome_cursor,priority:2"`
	RequestId              string `json:"request_id" gorm:"type:varchar(64);not null;uniqueIndex:idx_relay_outcome_request"`
	RecordedAt             int64  `json:"recorded_at" gorm:"bigint;not null;index:idx_relay_outcome_cursor,priority:1"`
	SourceInstance         string `json:"source_instance" gorm:"type:varchar(128);not null;default:''"`
	StartedAt              int64  `json:"started_at" gorm:"bigint;not null;default:0"`
	FinishedAt             int64  `json:"finished_at" gorm:"bigint;not null;default:0"`
	RequestPath            string `json:"request_path" gorm:"type:varchar(191);not null;default:''"`
	RelayMode              int    `json:"relay_mode" gorm:"not null;default:0"`
	RelayFormat            string `json:"relay_format" gorm:"type:varchar(32);not null;default:''"`
	IsStream               bool   `json:"is_stream" gorm:"not null;default:false"`
	TrafficSource          string `json:"traffic_source" gorm:"type:varchar(32);not null;default:'production'"`
	UserId                 int    `json:"user_id" gorm:"not null;default:0"`
	TokenId                int    `json:"token_id" gorm:"not null;default:0"`
	GroupName              string `json:"group_name" gorm:"type:varchar(64);not null;default:''"`
	RequestedModel         string `json:"requested_model" gorm:"type:varchar(191);not null;default:''"`
	UpstreamModel          string `json:"upstream_model" gorm:"type:varchar(191);not null;default:''"`
	InitialChannelId       int    `json:"initial_channel_id" gorm:"not null;default:0"`
	FinalChannelId         int    `json:"final_channel_id" gorm:"not null;default:0"`
	RouteJson              string `json:"route_json" gorm:"type:text;not null"`
	AttemptCount           int    `json:"attempt_count" gorm:"not null;default:0"`
	RetryCount             int    `json:"retry_count" gorm:"not null;default:0"`
	FirstFailureStatusCode int    `json:"first_failure_status_code" gorm:"not null;default:0"`
	FinalStatusCode        int    `json:"final_status_code" gorm:"not null;default:0"`
	FirstFailureErrorCode  string `json:"first_failure_error_code" gorm:"type:varchar(128);not null;default:''"`
	FinalErrorCode         string `json:"final_error_code" gorm:"type:varchar(128);not null;default:''"`
	FinalOutcome           string `json:"final_outcome" gorm:"type:varchar(48);not null;index"`
	RetryStopReason        string `json:"retry_stop_reason" gorm:"type:varchar(64);not null;default:''"`
	ClientAborted          bool   `json:"client_aborted" gorm:"not null;default:false"`
	PayloadStarted         bool   `json:"payload_started" gorm:"not null;default:false"`
	TotalDurationMs        int64  `json:"total_duration_ms" gorm:"bigint;not null;default:0"`
	FirstResponseTimeMs    int64  `json:"first_response_time_ms" gorm:"bigint;not null;default:0"`
	RetryOverheadMs        int64  `json:"retry_overhead_ms" gorm:"bigint;not null;default:0"`
	PromptTokens           int64  `json:"prompt_tokens" gorm:"bigint;not null;default:0"`
	CompletionTokens       int64  `json:"completion_tokens" gorm:"bigint;not null;default:0"`
	CacheTokens            int64  `json:"cache_tokens" gorm:"bigint;not null;default:0"`
	QuotaUnits             int64  `json:"quota_units" gorm:"bigint;not null;default:0"`
}

type RelayRequestTrace struct {
	Id               int64  `json:"-" gorm:"primaryKey;autoIncrement"`
	EventId          string `json:"event_id" gorm:"type:varchar(64);not null;uniqueIndex:idx_relay_trace_event;index:idx_relay_trace_cursor,priority:2"`
	RequestId        string `json:"request_id" gorm:"type:varchar(64);not null;uniqueIndex:idx_relay_trace_request"`
	RecordedAt       int64  `json:"recorded_at" gorm:"bigint;not null;index:idx_relay_trace_cursor,priority:1"`
	SourceInstance   string `json:"source_instance" gorm:"type:varchar(128);not null;default:''"`
	FinalOutcome     string `json:"final_outcome" gorm:"type:varchar(48);not null;index"`
	ErrorFingerprint string `json:"error_fingerprint" gorm:"type:varchar(64);not null;default:''"`
	ErrorSummary     string `json:"error_summary" gorm:"type:varchar(1000);not null;default:''"`
	AttemptsJson     string `json:"attempts_json" gorm:"type:text;not null"`
}

type BillingEvent struct {
	Id                   int64  `json:"-"`
	EventId              string `json:"event_id"`
	RequestId            string `json:"request_id"`
	RecordedAt           int64  `json:"recorded_at"`
	SourceInstance       string `json:"source_instance"`
	BillingEventType     string `json:"billing_event_type"`
	BusinessKind         string `json:"business_kind"`
	BillingStage         string `json:"billing_stage"`
	BusinessRequestCount int    `json:"business_request_count"`
	UserId               int    `json:"user_id"`
	Username             string `json:"username"`
	TokenId              int    `json:"token_id"`
	TokenName            string `json:"token_name"`
	GroupName            string `json:"group_name"`
	ChannelId            int    `json:"channel_id"`
	ModelName            string `json:"model_name"`
	QuotaUnits           int64  `json:"quota_units"`
	PromptTokens         int64  `json:"prompt_tokens"`
	CompletionTokens     int64  `json:"completion_tokens"`
	CacheTokens          int64  `json:"cache_tokens"`
}

type RelayTelemetryWriterHealth struct {
	SourceInstance string `json:"source_instance" gorm:"type:varchar(128);primaryKey"`
	QueueCapacity  int    `json:"queue_capacity" gorm:"not null;default:0"`
	QueueDepth     int    `json:"queue_depth" gorm:"not null;default:0"`
	Enqueued       int64  `json:"enqueued" gorm:"bigint;not null;default:0"`
	Written        int64  `json:"written" gorm:"bigint;not null;default:0"`
	Dropped        int64  `json:"dropped" gorm:"bigint;not null;default:0"`
	Failed         int64  `json:"failed" gorm:"bigint;not null;default:0"`
	LastEnqueueAt  int64  `json:"last_enqueue_at" gorm:"bigint;not null;default:0"`
	LastWriteAt    int64  `json:"last_write_at" gorm:"bigint;not null;default:0"`
	LastErrorAt    int64  `json:"last_error_at" gorm:"bigint;not null;default:0"`
	LastError      string `json:"last_error" gorm:"type:varchar(1000);not null;default:''"`
	UpdatedAt      int64  `json:"updated_at" gorm:"bigint;not null;index;autoCreateTime:false;autoUpdateTime:false"`
}

type GatewayTelemetryCursor struct {
	Id int64 `json:"id"`
}

type RelayRequestTelemetryRecord struct {
	Outcome *RelayRequestOutcome
	Trace   *RelayRequestTrace
}

func InsertRelayRequestTelemetry(outcome *RelayRequestOutcome, trace *RelayRequestTrace) error {
	if outcome == nil && trace == nil {
		return errors.New("telemetry record requires outcome or trace")
	}
	if outcome != nil {
		if strings.TrimSpace(outcome.RequestId) == "" {
			return errors.New("request outcome requires request_id")
		}
		if strings.TrimSpace(outcome.EventId) == "" {
			outcome.EventId = outcome.RequestId
		}
	}
	if trace != nil {
		if strings.TrimSpace(trace.RequestId) == "" {
			return errors.New("request trace requires request_id")
		}
		if strings.TrimSpace(trace.EventId) == "" {
			trace.EventId = trace.RequestId
		}
	}

	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		if outcome != nil {
			if err := LOG_DB.Create(outcome).Error; err != nil {
				return err
			}
		}
		if trace != nil {
			return LOG_DB.Create(trace).Error
		}
		return nil
	}

	return LOG_DB.Transaction(func(tx *gorm.DB) error {
		if outcome != nil {
			result := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "request_id"}},
				DoNothing: true,
			}).Create(outcome)
			if result.Error != nil {
				return result.Error
			}
		}
		if trace == nil {
			return nil
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "request_id"}},
			DoNothing: true,
		}).Create(trace).Error
	})
}

func InsertRelayRequestTelemetryBatch(records []RelayRequestTelemetryRecord, batchSize int) error {
	if len(records) == 0 {
		return nil
	}
	if batchSize < 1 {
		batchSize = 1
	}

	outcomes := make([]RelayRequestOutcome, 0, len(records))
	traces := make([]RelayRequestTrace, 0, len(records))
	for _, record := range records {
		if record.Outcome != nil && strings.TrimSpace(record.Outcome.RequestId) != "" {
			if record.Outcome.EventId == "" {
				record.Outcome.EventId = record.Outcome.RequestId
			}
			outcomes = append(outcomes, *record.Outcome)
		}
		if record.Trace != nil && strings.TrimSpace(record.Trace.RequestId) != "" {
			if record.Trace.EventId == "" {
				record.Trace.EventId = record.Trace.RequestId
			}
			traces = append(traces, *record.Trace)
		}
	}
	if len(outcomes) == 0 && len(traces) == 0 {
		return nil
	}

	write := func(tx *gorm.DB) error {
		outcomeQuery := tx
		traceQuery := tx
		if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			conflict := clause.OnConflict{Columns: []clause.Column{{Name: "request_id"}}, DoNothing: true}
			outcomeQuery = outcomeQuery.Clauses(conflict)
			traceQuery = traceQuery.Clauses(conflict)
		}
		if len(outcomes) > 0 {
			if err := outcomeQuery.CreateInBatches(&outcomes, batchSize).Error; err != nil {
				return err
			}
		}
		if len(traces) > 0 {
			return traceQuery.CreateInBatches(&traces, batchSize).Error
		}
		return nil
	}

	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return write(LOG_DB)
	}
	return LOG_DB.Transaction(write)
}

func GetRelayRequestOutcomesAfter(cursor GatewayTelemetryCursor, limit int) ([]RelayRequestOutcome, error) {
	return GetRelayRequestOutcomesAfterContext(context.Background(), cursor, limit)
}

func GetRelayRequestOutcomesAfterContext(ctx context.Context, cursor GatewayTelemetryCursor, limit int) ([]RelayRequestOutcome, error) {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return nil, ErrGatewayTelemetryExportUnsupported
	}
	if limit < 1 {
		limit = 1
	}
	var rows []RelayRequestOutcome
	err := LOG_DB.WithContext(ctx).Model(&RelayRequestOutcome{}).
		Where("id > ?", cursor.Id).
		Order("id ASC").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

func GetRelayRequestTracesAfter(cursor GatewayTelemetryCursor, limit int) ([]RelayRequestTrace, error) {
	return GetRelayRequestTracesAfterContext(context.Background(), cursor, limit)
}

func GetRelayRequestTracesAfterContext(ctx context.Context, cursor GatewayTelemetryCursor, limit int) ([]RelayRequestTrace, error) {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return nil, ErrGatewayTelemetryExportUnsupported
	}
	if limit < 1 {
		limit = 1
	}
	var rows []RelayRequestTrace
	err := LOG_DB.WithContext(ctx).Model(&RelayRequestTrace{}).
		Where("id > ?", cursor.Id).
		Order("id ASC").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

func GetBillingEventsAfterContext(ctx context.Context, cursor GatewayTelemetryCursor, limit int) ([]BillingEvent, error) {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return nil, ErrGatewayTelemetryExportUnsupported
	}
	if limit < 1 {
		limit = 1
	}
	var logs []Log
	err := LOG_DB.WithContext(ctx).Model(&Log{}).
		Where("id > ?", cursor.Id).
		Where("type IN ?", []int{LogTypeConsume, LogTypeRefund}).
		Order("id ASC").
		Limit(limit).
		Find(&logs).Error
	if err != nil {
		return nil, err
	}
	return billingEventsFromLogs(logs), nil
}

func GetLatestBillingEventCursorContext(ctx context.Context) (GatewayTelemetryCursor, error) {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return GatewayTelemetryCursor{}, ErrGatewayTelemetryExportUnsupported
	}
	var latest Log
	err := LOG_DB.WithContext(ctx).Model(&Log{}).
		Select("id").
		Where("type IN ?", []int{LogTypeConsume, LogTypeRefund}).
		Order("id DESC").
		Take(&latest).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return GatewayTelemetryCursor{}, nil
	}
	if err != nil {
		return GatewayTelemetryCursor{}, err
	}
	return GatewayTelemetryCursor{Id: int64(latest.Id)}, nil
}

func GetBillingEventsBeforeContext(
	ctx context.Context,
	cursor GatewayTelemetryCursor,
	floor GatewayTelemetryCursor,
	limit int,
) ([]BillingEvent, error) {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return nil, ErrGatewayTelemetryExportUnsupported
	}
	if limit < 1 {
		limit = 1
	}
	if cursor.Id <= 0 || floor.Id >= cursor.Id {
		return []BillingEvent{}, nil
	}
	var logs []Log
	err := LOG_DB.WithContext(ctx).Model(&Log{}).
		Where("id < ?", cursor.Id).
		Where("id > ?", floor.Id).
		Where("type IN ?", []int{LogTypeConsume, LogTypeRefund}).
		Order("id DESC").
		Limit(limit).
		Find(&logs).Error
	if err != nil {
		return nil, err
	}
	return billingEventsFromLogs(logs), nil
}

func billingEventsFromLogs(logs []Log) []BillingEvent {
	rows := make([]BillingEvent, 0, len(logs))
	for _, log := range logs {
		other, _ := common.StrToMap(log.Other)
		businessKind := billingBusinessKind(log.ModelName, other)
		billingStage, businessRequestCount := billingEventSemantics(log.Type, businessKind, other)
		rows = append(rows, BillingEvent{
			Id:                   int64(log.Id),
			EventId:              fmt.Sprintf("log-%d", log.Id),
			RequestId:            log.RequestId,
			RecordedAt:           log.CreatedAt * 1000,
			BillingEventType:     billingEventTypeFromLogType(log.Type),
			BusinessKind:         businessKind,
			BillingStage:         billingStage,
			BusinessRequestCount: businessRequestCount,
			UserId:               log.UserId,
			Username:             log.Username,
			TokenId:              log.TokenId,
			TokenName:            log.TokenName,
			GroupName:            log.Group,
			ChannelId:            log.ChannelId,
			ModelName:            log.ModelName,
			QuotaUnits:           int64(log.Quota),
			PromptTokens:         int64(log.PromptTokens),
			CompletionTokens:     int64(log.CompletionTokens),
			CacheTokens:          common.ParseBillingCacheReadTokens(log.Other).Value,
		})
	}
	return rows
}

func GetRelayRequestTraceByRequestId(requestId string) (*RelayRequestTrace, error) {
	return GetRelayRequestTraceByRequestIdContext(context.Background(), requestId)
}

func GetRelayRequestTraceByRequestIdContext(ctx context.Context, requestId string) (*RelayRequestTrace, error) {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return nil, ErrGatewayTelemetryExportUnsupported
	}
	var trace RelayRequestTrace
	err := LOG_DB.WithContext(ctx).Where("request_id = ?", strings.TrimSpace(requestId)).First(&trace).Error
	if err != nil {
		return nil, err
	}
	return &trace, nil
}

func CheckGatewayTelemetryStorage(ctx context.Context) error {
	if LOG_DB == nil {
		return errors.New("log database is not initialized")
	}
	for _, table := range []any{&RelayRequestOutcome{}, &RelayRequestTrace{}, &RelayTelemetryWriterHealth{}} {
		if !LOG_DB.WithContext(ctx).Migrator().HasTable(table) {
			return errors.New("gateway telemetry table is missing")
		}
	}
	return nil
}

func GatewayTelemetryExportSupported() bool {
	return !common.UsingLogDatabase(common.DatabaseTypeClickHouse)
}

func UpsertRelayTelemetryWriterHealth(health *RelayTelemetryWriterHealth) error {
	if health == nil || strings.TrimSpace(health.SourceInstance) == "" {
		return errors.New("telemetry writer health requires source_instance")
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return LOG_DB.Create(health).Error
	}
	return LOG_DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "source_instance"}},
		UpdateAll: true,
	}).Create(health).Error
}

func ListRelayTelemetryWriterHealth(ctx context.Context, updatedAfter int64) ([]RelayTelemetryWriterHealth, error) {
	var rows []RelayTelemetryWriterHealth
	query := LOG_DB.WithContext(ctx).Where("updated_at >= ?", updatedAfter).Order("source_instance ASC")
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		query = query.Table("relay_telemetry_writer_healths FINAL")
	}
	err := query.Find(&rows).Error
	return rows, err
}

func DeleteOldRelayRequestOutcomesBatch(ctx context.Context, cutoffMillis int64, limit int) (int64, error) {
	return deleteOldGatewayTelemetryBatch(ctx, "relay_request_outcomes", &RelayRequestOutcome{}, cutoffMillis, limit)
}

func DeleteOldRelayRequestTracesBatch(ctx context.Context, cutoffMillis int64, limit int) (int64, error) {
	return deleteOldGatewayTelemetryBatch(ctx, "relay_request_traces", &RelayRequestTrace{}, cutoffMillis, limit)
}

func deleteOldGatewayTelemetryBatch(ctx context.Context, tableName string, value any, cutoffMillis int64, limit int) (int64, error) {
	if LOG_DB == nil {
		return 0, errors.New("log database is not initialized")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if cutoffMillis <= 0 {
		return 0, errors.New("telemetry retention cutoff is required")
	}
	if limit < 1 {
		limit = 1
	}

	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		var count int64
		if err := LOG_DB.WithContext(ctx).Table(tableName).Where("recorded_at < ?", cutoffMillis).Count(&count).Error; err != nil {
			return 0, err
		}
		if count == 0 {
			return 0, nil
		}
		statement := "ALTER TABLE " + tableName + " DELETE WHERE recorded_at < ? SETTINGS mutations_sync = 1"
		if err := LOG_DB.WithContext(ctx).Exec(statement, cutoffMillis).Error; err != nil {
			return 0, err
		}
		return count, nil
	}

	var ids []int64
	if err := LOG_DB.WithContext(ctx).Model(value).
		Select("id").
		Where("recorded_at < ?", cutoffMillis).
		Order("recorded_at ASC, event_id ASC").
		Limit(limit).
		Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	result := LOG_DB.WithContext(ctx).Where("id IN ?", ids).Delete(value)
	return result.RowsAffected, result.Error
}
