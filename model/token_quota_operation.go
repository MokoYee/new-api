package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	TokenQuotaActionIncrease = "increase"
	TokenQuotaActionDecrease = "decrease"
)

var (
	ErrTokenQuotaOperationInvalid      = errors.New("invalid token quota operation")
	ErrTokenQuotaOperationConflict     = errors.New("token quota operation idempotency conflict")
	ErrTokenQuotaOperationInsufficient = errors.New("insufficient token quota")
	ErrTokenQuotaOperationUnavailable  = errors.New("token quota operations are unavailable while batch updates are enabled")
)

// TokenQuotaOperation 保存外部额度调整的幂等结果和审计快照。
// used_quota 不参与外部额度调整，它只记录真实请求消耗和退款。
type TokenQuotaOperation struct {
	ID             int64  `json:"id" gorm:"primaryKey"`
	UserID         int    `json:"user_id" gorm:"not null;index"`
	TokenID        int    `json:"token_id" gorm:"not null;index;uniqueIndex:idx_token_quota_operation_key,priority:1"`
	IdempotencyKey string `json:"idempotency_key" gorm:"type:varchar(128);not null;uniqueIndex:idx_token_quota_operation_key,priority:2"`
	Action         string `json:"action" gorm:"type:varchar(16);not null"`
	Amount         int    `json:"amount" gorm:"not null"`
	BeforeQuota    int    `json:"before_quota" gorm:"not null"`
	AfterQuota     int    `json:"after_quota" gorm:"not null"`
	CreatedAt      int64  `json:"created_at" gorm:"bigint;not null;index"`
	UpdatedAt      int64  `json:"updated_at" gorm:"bigint;not null"`
}

func (TokenQuotaOperation) TableName() string {
	return "token_quota_operations"
}

type TokenQuotaOperationResult struct {
	Operation *TokenQuotaOperation
	Token     *Token
	Replayed  bool
}

func validTokenQuotaAction(action string) bool {
	switch action {
	case TokenQuotaActionIncrease, TokenQuotaActionDecrease:
		return true
	default:
		return false
	}
}

// ApplyTokenQuotaOperation 在 Token 行锁事务中执行一次额度操作。
// 同一 Token 和幂等键重复请求只返回第一次结果，不会重复改额度。
func ApplyTokenQuotaOperation(userID, tokenID int, action string, amount int, idempotencyKey string) (*TokenQuotaOperationResult, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	idempotencyKey = strings.TrimSpace(idempotencyKey)
	if userID <= 0 || tokenID <= 0 || !validTokenQuotaAction(action) || amount <= 0 || idempotencyKey == "" || len(idempotencyKey) > 128 {
		return nil, ErrTokenQuotaOperationInvalid
	}
	maxQuota := int(1000000000 * common.QuotaPerUnit)
	if amount > maxQuota {
		return nil, ErrTokenQuotaOperationInvalid
	}

	result := &TokenQuotaOperationResult{}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var token Token
		if err := lockForUpdate(tx).Where("id = ? and user_id = ?", tokenID, userID).First(&token).Error; err != nil {
			return err
		}

		var existing TokenQuotaOperation
		lookup := tx.Where("token_id = ? and idempotency_key = ?", tokenID, idempotencyKey).Limit(1).Find(&existing)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected > 0 {
			if existing.Action != action || existing.Amount != amount || existing.UserID != userID {
				return ErrTokenQuotaOperationConflict
			}
			result.Operation = &existing
			result.Token = &token
			result.Replayed = true
			return nil
		}
		if common.BatchUpdateEnabled {
			return ErrTokenQuotaOperationUnavailable
		}

		if token.UnlimitedQuota {
			return ErrTokenQuotaOperationInvalid
		}
		beforeQuota := token.RemainQuota
		afterQuota := beforeQuota
		switch action {
		case TokenQuotaActionIncrease:
			if beforeQuota > maxQuota-amount {
				return ErrTokenQuotaOperationInvalid
			}
			afterQuota += amount
		case TokenQuotaActionDecrease:
			if beforeQuota < amount {
				return ErrTokenQuotaOperationInsufficient
			}
			afterQuota -= amount
		}

		now := common.GetTimestamp()
		if err := tx.Model(&Token{}).Where("id = ? and user_id = ?", tokenID, userID).Updates(map[string]any{
			"remain_quota":  afterQuota,
			"accessed_time": now,
		}).Error; err != nil {
			return err
		}
		token.AccessedTime = now
		op := &TokenQuotaOperation{
			UserID: userID, TokenID: tokenID, IdempotencyKey: idempotencyKey,
			Action: action, Amount: amount, BeforeQuota: beforeQuota,
			AfterQuota: afterQuota, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(op).Error; err != nil {
			return err
		}
		token.RemainQuota = afterQuota
		result.Operation = op
		result.Token = &token
		return nil
	})
	if err != nil {
		return nil, err
	}
	if result.Token != nil && !result.Replayed && shouldUpdateRedis(true, nil) {
		cacheDelta := amount
		if action == TokenQuotaActionDecrease {
			cacheDelta = -amount
		}
		cacheErr := cacheIncrTokenQuotaIfExists(result.Token.Key, cacheDelta)
		if cacheErr != nil {
			common.SysLog("failed to update token cache after quota operation: " + cacheErr.Error())
		}
	}
	return result, nil
}
