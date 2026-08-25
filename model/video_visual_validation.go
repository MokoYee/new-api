/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
package model

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// VideoVisualValidationSession 只保存真人认证令牌的哈希和渠道绑定。
// 明文 BytedToken 由客户端在查询时重新提交，不得持久化。
type VideoVisualValidationSession struct {
	ID          int64  `json:"-" gorm:"primaryKey"`
	TokenHash   string `json:"-" gorm:"type:varchar(64);not null;uniqueIndex"`
	UserID      int    `json:"-" gorm:"not null;index"`
	TokenID     int    `json:"-" gorm:"not null;index:idx_visual_validation_token_expiry,priority:1"`
	ChannelID   int    `json:"-" gorm:"not null;index"`
	Provider    string `json:"-" gorm:"type:varchar(64);not null"`
	ProjectName string `json:"-" gorm:"type:varchar(255);not null"`
	GroupID     string `json:"-" gorm:"type:varchar(128);not null;default:''"`
	ExpiresAt   int64  `json:"-" gorm:"bigint;not null;index;index:idx_visual_validation_token_expiry,priority:2"`
	CreatedAt   int64  `json:"-" gorm:"bigint;not null"`
	UpdatedAt   int64  `json:"-" gorm:"bigint;not null"`
}

func videoVisualValidationTokenHash(bytedToken string) string {
	return fmt.Sprintf("%x", common.Sha256Raw([]byte(strings.TrimSpace(bytedToken))))
}

func InsertVideoVisualValidationSession(session *VideoVisualValidationSession, bytedToken string) error {
	if session == nil || session.UserID <= 0 || session.TokenID <= 0 || session.ChannelID <= 0 ||
		strings.TrimSpace(session.Provider) == "" || strings.TrimSpace(session.ProjectName) == "" ||
		strings.TrimSpace(bytedToken) == "" || session.ExpiresAt <= 0 {
		return gorm.ErrInvalidData
	}
	session.TokenHash = videoVisualValidationTokenHash(bytedToken)
	now := common.GetTimestamp()
	if session.CreatedAt == 0 {
		session.CreatedAt = now
	}
	session.UpdatedAt = now
	return DB.Create(session).Error
}

func GetVideoVisualValidationSession(tokenID int, bytedToken string) (*VideoVisualValidationSession, bool, error) {
	bytedToken = strings.TrimSpace(bytedToken)
	if tokenID <= 0 || bytedToken == "" {
		return nil, false, nil
	}
	var session VideoVisualValidationSession
	result := DB.Where("token_id = ? and token_hash = ?", tokenID, videoVisualValidationTokenHash(bytedToken)).
		Limit(1).Find(&session)
	if result.Error != nil {
		return nil, false, result.Error
	}
	return &session, result.RowsAffected == 1, nil
}

// DeleteExpiredVideoVisualValidationSessions 有界清理过期真人认证会话。
func DeleteExpiredVideoVisualValidationSessions(before int64, limit int) (int64, error) {
	if before <= 0 {
		return 0, gorm.ErrInvalidData
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	var ids []int64
	if err := DB.Model(&VideoVisualValidationSession{}).
		Where("expires_at < ?", before).Order("id ASC").Limit(limit).Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	result := DB.Where("id IN ?", ids).Delete(&VideoVisualValidationSession{})
	return result.RowsAffected, result.Error
}

// CompleteVideoVisualValidationSession 原子登记真人组并完成认证会话。
// 重复查询返回同一 GroupId；不同 Token 不能复用同一认证令牌。
func CompleteVideoVisualValidationSession(tokenID int, bytedToken, publicGroupID, upstreamGroupID string) (string, error) {
	bytedToken = strings.TrimSpace(bytedToken)
	publicGroupID = NormalizeVideoAssetGroupID(publicGroupID)
	upstreamGroupID = NormalizeVideoAssetGroupID(upstreamGroupID)
	if tokenID <= 0 || bytedToken == "" || publicGroupID == "" || upstreamGroupID == "" {
		return "", gorm.ErrInvalidData
	}
	groupID := ""
	err := DB.Transaction(func(tx *gorm.DB) error {
		var session VideoVisualValidationSession
		if err := lockForUpdate(tx).Where("token_id = ? and token_hash = ?", tokenID, videoVisualValidationTokenHash(bytedToken)).
			First(&session).Error; err != nil {
			return err
		}
		if strings.TrimSpace(session.GroupID) != "" {
			groupID = session.GroupID
			return nil
		}
		var existing VideoAssetGroup
		result := tx.Where("public_group_id = ?", publicGroupID).Limit(1).Find(&existing)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 1 {
			if existing.TokenID != session.TokenID || existing.ChannelID != session.ChannelID ||
				existing.Provider != session.Provider || existing.UpstreamGroupID != upstreamGroupID ||
				existing.ProjectName != session.ProjectName || existing.GroupType != VideoAssetGroupTypeLivenessFace || existing.DeletedAt != 0 {
				return errors.New("visual validation group binding conflicts with an existing group")
			}
		} else {
			now := common.GetTimestamp()
			group := &VideoAssetGroup{
				PublicGroupID: publicGroupID, UserID: session.UserID, TokenID: session.TokenID,
				ChannelID: session.ChannelID, Provider: session.Provider, UpstreamGroupID: upstreamGroupID,
				Name: "LivenessFace", GroupType: VideoAssetGroupTypeLivenessFace,
				ProjectName: session.ProjectName, Status: VideoAssetGroupStatusActive,
				CreatedAt: now, UpdatedAt: now,
			}
			if err := tx.Create(group).Error; err != nil {
				return err
			}
		}
		now := common.GetTimestamp()
		result = tx.Model(&VideoVisualValidationSession{}).
			Where("id = ? and group_id = ?", session.ID, "").
			Updates(map[string]any{"group_id": publicGroupID, "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("visual validation session was completed concurrently")
		}
		groupID = publicGroupID
		return nil
	})
	return groupID, err
}
