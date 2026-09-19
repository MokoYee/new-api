package model

import (
	"encoding/base64"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

type AuditLogCursorPage struct {
	Logs       []*AuditLog
	HasMore    bool
	NextCursor string
}

type auditLogCursor struct {
	CreatedAt int64  `json:"created_at"`
	EventID   string `json:"event_id"`
}

func decodeAuditLogCursor(value string) (auditLogCursor, error) {
	if strings.TrimSpace(value) == "" {
		return auditLogCursor{}, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return auditLogCursor{}, errors.New("invalid audit cursor")
	}
	var cursor auditLogCursor
	if err := common.Unmarshal(decoded, &cursor); err != nil || cursor.CreatedAt <= 0 || cursor.EventID == "" {
		return auditLogCursor{}, errors.New("invalid audit cursor")
	}
	return cursor, nil
}

func encodeAuditLogCursor(cursor auditLogCursor) (string, error) {
	data, err := common.Marshal(cursor)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

func GetAuditLogsCursor(filter AuditLogFilter, encodedCursor string, limit, viewerRole int) (AuditLogCursorPage, error) {
	limit = normalizeCursorLimit(limit)
	cursor, err := decodeAuditLogCursor(encodedCursor)
	if err != nil {
		return AuditLogCursorPage{}, err
	}
	query := LOG_DB.Model(&AuditLog{})
	if viewerRole < common.RoleRootUser {
		query = query.Where("actor_role IN ?", []int{common.RoleCommonUser, common.RoleAdminUser})
	}
	if filter.UserId > 0 {
		query = query.Where("user_id = ?", filter.UserId)
	}
	if filter.Username != "" {
		query = query.Where("username = ?", filter.Username)
	}
	if filter.Category != "" {
		query = query.Where("category = ?", filter.Category)
	}
	if filter.TokenRef != "" {
		query = query.Where("token_ref = ?", filter.TokenRef)
	}
	if filter.ExcludeTokenRef != "" {
		query = query.Where("token_ref <> ?", filter.ExcludeTokenRef)
	}
	if filter.RequestId != "" {
		query = query.Where("request_id = ?", filter.RequestId)
	}
	if filter.StartTimestamp > 0 {
		query = query.Where("created_at >= ?", filter.StartTimestamp)
	}
	if filter.EndTimestamp > 0 {
		query = query.Where("created_at <= ?", filter.EndTimestamp)
	}
	if filter.Success != nil {
		query = query.Where("success = ?", *filter.Success)
	}
	if cursor.CreatedAt > 0 {
		query = query.Where("(created_at < ?) OR (created_at = ? AND event_id < ?)", cursor.CreatedAt, cursor.CreatedAt, cursor.EventID)
	}
	var logs []*AuditLog
	if err := query.Order("created_at desc").Order("event_id desc").Limit(limit + 1).Find(&logs).Error; err != nil {
		return AuditLogCursorPage{}, err
	}
	page := AuditLogCursorPage{Logs: logs}
	if len(logs) > limit {
		page.HasMore = true
		page.Logs = logs[:limit]
		last := page.Logs[len(page.Logs)-1]
		page.NextCursor, err = encodeAuditLogCursor(auditLogCursor{CreatedAt: last.CreatedAt, EventID: last.EventId})
		if err != nil {
			return AuditLogCursorPage{}, err
		}
	}
	visibility := logOtherVisibilityUser
	if !filter.SelfView && viewerRole >= common.RoleRootUser {
		visibility = logOtherVisibilityRoot
	} else if !filter.SelfView && viewerRole >= common.RoleAdminUser {
		visibility = logOtherVisibilityAdmin
	}
	for _, entry := range page.Logs {
		if visibility != logOtherVisibilityRoot {
			entry.Other.RootInfo = nil
		}
		if visibility == logOtherVisibilityUser {
			entry.Other.AdminInfo = nil
			entry.Other.AuditInfo = nil
		}
	}
	return page, nil
}
