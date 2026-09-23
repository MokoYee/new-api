package model

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
)

const cursorPageMaxSize = 100

// LogCursorPage is the result of a keyset-paginated usage-log query.
type LogCursorPage struct {
	Logs       []*Log
	HasMore    bool
	NextCursor string
}

type logCursor struct {
	CreatedAt int64 `json:"created_at"`
	ID        int   `json:"id"`
}

func decodeLogCursor(value string) (logCursor, error) {
	if strings.TrimSpace(value) == "" {
		return logCursor{}, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return logCursor{}, errors.New("invalid log cursor")
	}
	var cursor logCursor
	if err := common.Unmarshal(decoded, &cursor); err != nil || cursor.ID <= 0 || cursor.CreatedAt <= 0 {
		return logCursor{}, errors.New("invalid log cursor")
	}
	return cursor, nil
}

func encodeLogCursor(cursor logCursor) (string, error) {
	data, err := common.Marshal(cursor)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

func normalizeCursorLimit(limit int) int {
	if limit <= 0 {
		return 20
	}
	if limit > cursorPageMaxSize {
		return cursorPageMaxSize
	}
	return limit
}

func fetchLogCursorPage(tx *gorm.DB, encodedCursor string, limit int) (LogCursorPage, error) {
	limit = normalizeCursorLimit(limit)
	cursor, err := decodeLogCursor(encodedCursor)
	if err != nil {
		return LogCursorPage{}, err
	}
	if cursor.ID > 0 {
		tx = tx.Where("(logs.created_at < ?) OR (logs.created_at = ? AND logs.id < ?)", cursor.CreatedAt, cursor.CreatedAt, cursor.ID)
	}
	var logs []*Log
	if err := tx.Order("logs.created_at desc, logs.id desc").Limit(limit + 1).Find(&logs).Error; err != nil {
		return LogCursorPage{}, err
	}
	page := LogCursorPage{Logs: logs}
	if len(logs) <= limit {
		return page, nil
	}
	page.HasMore = true
	page.Logs = logs[:limit]
	last := page.Logs[len(page.Logs)-1]
	page.NextCursor, err = encodeLogCursor(logCursor{CreatedAt: last.CreatedAt, ID: last.Id})
	return page, err
}

func applyLogCursorCommonFilters(tx *gorm.DB, logType int, startTimestamp, endTimestamp int64, modelName, tokenName, group, requestID, upstreamRequestID string) (*gorm.DB, error) {
	if logType != LogTypeUnknown {
		tx = tx.Where("logs.type = ?", logType)
	}
	var err error
	if tx, err = applyExplicitLogTextFilter(tx, "logs.model_name", modelName); err != nil {
		return nil, err
	}
	if tokenName != "" {
		tx = tx.Where("logs.token_name = ?", tokenName)
	}
	if requestID != "" {
		tx = tx.Where("logs.request_id = ?", requestID)
	}
	if upstreamRequestID != "" {
		tx = tx.Where("logs.upstream_request_id = ?", upstreamRequestID)
	}
	if startTimestamp != 0 {
		tx = tx.Where("logs.created_at >= ?", startTimestamp)
	}
	if endTimestamp != 0 {
		tx = tx.Where("logs.created_at <= ?", endTimestamp)
	}
	if group != "" {
		tx = tx.Where("logs."+logGroupCol+" = ?", group)
	}
	return tx, nil
}

func GetAllLogsCursor(userID, logType int, startTimestamp, endTimestamp int64, modelName, username, tokenName string, channel int, group, requestID, upstreamRequestID, cursor string, limit int) (LogCursorPage, error) {
	tx := LOG_DB.Model(&Log{})
	var err error
	if tx, err = applyLogCursorCommonFilters(tx, logType, startTimestamp, endTimestamp, modelName, tokenName, group, requestID, upstreamRequestID); err != nil {
		return LogCursorPage{}, err
	}
	if userID > 0 {
		tx = tx.Where("logs.user_id = ?", userID)
	} else {
		if tx, err = applyExplicitLogTextFilter(tx, "logs.username", username); err != nil {
			return LogCursorPage{}, err
		}
	}
	if channel != 0 {
		tx = tx.Where("logs.channel_id = ?", channel)
	}
	page, err := fetchLogCursorPage(tx, cursor, limit)
	if err != nil {
		return LogCursorPage{}, err
	}
	if err := attachCursorLogChannelNames(page.Logs); err != nil {
		return LogCursorPage{}, err
	}
	return page, nil
}

func GetUserLogsCursor(userID, logType int, startTimestamp, endTimestamp int64, modelName, tokenName, group, requestID, upstreamRequestID, cursor string, limit int) (LogCursorPage, error) {
	tx := LOG_DB.Model(&Log{}).Where("logs.user_id = ?", userID)
	var err error
	if tx, err = applyLogCursorCommonFilters(tx, logType, startTimestamp, endTimestamp, modelName, tokenName, group, requestID, upstreamRequestID); err != nil {
		return LogCursorPage{}, err
	}
	page, err := fetchLogCursorPage(tx, cursor, limit)
	if err != nil {
		return LogCursorPage{}, err
	}
	formatUserLogs(page.Logs, 0)
	return page, nil
}

func GetManagedLogsCursor(userIDs []int, selectedUserID, logType int, startTimestamp, endTimestamp int64, modelName, username, tokenName, group, requestID, cursor string, limit int) (LogCursorPage, error) {
	if len(userIDs) == 0 {
		return LogCursorPage{}, nil
	}
	tx := LOG_DB.Model(&Log{}).Where("logs.user_id IN ?", userIDs)
	var err error
	if tx, err = applyLogCursorCommonFilters(tx, logType, startTimestamp, endTimestamp, modelName, tokenName, group, requestID, ""); err != nil {
		return LogCursorPage{}, err
	}
	if selectedUserID > 0 {
		tx = tx.Where("logs.user_id = ?", selectedUserID)
	} else {
		if tx, err = applyExplicitLogTextFilter(tx, "logs.username", username); err != nil {
			return LogCursorPage{}, err
		}
	}
	page, err := fetchLogCursorPage(tx, cursor, limit)
	if err != nil {
		return LogCursorPage{}, err
	}
	formatManagedLogs(page.Logs, 0)
	return page, nil
}

func attachCursorLogChannelNames(logs []*Log) error {
	channelIds := types.NewSet[int]()
	for _, log := range logs {
		if log.ChannelId != 0 {
			channelIds.Add(log.ChannelId)
		}
	}
	if channelIds.Len() == 0 {
		return nil
	}
	channelMap, err := GetChannelNamesByIds(channelIds.Items())
	if err != nil {
		return fmt.Errorf("get channel names: %w", err)
	}
	for _, log := range logs {
		log.ChannelName = channelMap[log.ChannelId]
	}
	return nil
}
