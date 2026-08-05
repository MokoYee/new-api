package model

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
)

// AsyncTaskQuotaReservation 描述异步任务提交上游前需要同时预留的钱包与令牌额度。
type AsyncTaskQuotaReservation struct {
	UserID       int
	TokenID      int
	TokenKey     string
	ConsumeToken bool
	Quota        int
}

// ReserveAsyncTaskQuota 原子预留钱包与有限额令牌额度。
// 条件更新本身就是准入判定：余额足够时并发请求均可继续，但同一份余额不能重复消费。
// 该操作必须绕过批量记账，因为调用上游前必须依据数据库权威余额完成判定。
func ReserveAsyncTaskQuota(reservation AsyncTaskQuotaReservation) error {
	if err := validateAsyncTaskQuotaReservation(reservation); err != nil {
		return err
	}
	if reservation.Quota == 0 {
		return nil
	}

	err := DB.Transaction(func(tx *gorm.DB) error {
		userResult := tx.Model(&User{}).
			Where("id = ? AND quota >= ?", reservation.UserID, reservation.Quota).
			UpdateColumn("quota", gorm.Expr("quota - ?", reservation.Quota))
		if userResult.Error != nil {
			return userResult.Error
		}
		if userResult.RowsAffected != 1 {
			return ErrInsufficientUserQuota
		}

		if !reservation.ConsumeToken {
			return nil
		}
		tokenQuery := tx.Model(&Token{}).
			Where("id = ? AND user_id = ?", reservation.TokenID, reservation.UserID).
			Where("unlimited_quota = ? OR remain_quota >= ?", true, reservation.Quota)
		tokenResult := tokenQuery.Updates(map[string]interface{}{
			"remain_quota":  gorm.Expr("remain_quota - ?", reservation.Quota),
			"used_quota":    gorm.Expr("used_quota + ?", reservation.Quota),
			"accessed_time": common.GetTimestamp(),
		})
		if tokenResult.Error != nil {
			return tokenResult.Error
		}
		if tokenResult.RowsAffected != 1 {
			return ErrInsufficientTokenQuota
		}
		return nil
	})
	if err != nil {
		return err
	}

	adjustAsyncTaskQuotaReservationCache(reservation, -reservation.Quota)
	return nil
}

// ReleaseAsyncTaskQuota 撤销结算前失败请求的预留。
// BillingSession 保证至多释放一次；钱包与仍存在的令牌在同一事务中恢复。
// 令牌可能在请求执行期间被用户删除，此时仍必须退还钱包余额。
func ReleaseAsyncTaskQuota(reservation AsyncTaskQuotaReservation) error {
	if err := validateAsyncTaskQuotaReservation(reservation); err != nil {
		return err
	}
	if reservation.Quota == 0 {
		return nil
	}

	tokenReleased := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		userResult := tx.Model(&User{}).
			Where("id = ?", reservation.UserID).
			UpdateColumn("quota", gorm.Expr("quota + ?", reservation.Quota))
		if userResult.Error != nil {
			return userResult.Error
		}
		if userResult.RowsAffected != 1 {
			return fmt.Errorf("%w: reserved user no longer exists", ErrDatabase)
		}

		if !reservation.ConsumeToken {
			return nil
		}
		tokenResult := tx.Model(&Token{}).
			Where("id = ? AND user_id = ?", reservation.TokenID, reservation.UserID).
			Updates(map[string]interface{}{
				"remain_quota": gorm.Expr("remain_quota + ?", reservation.Quota),
				"used_quota":   gorm.Expr("used_quota - ?", reservation.Quota),
			})
		if tokenResult.Error != nil {
			return tokenResult.Error
		}
		if tokenResult.RowsAffected == 1 {
			tokenReleased = true
		}
		return nil
	})
	if err != nil {
		return err
	}

	cacheReservation := reservation
	cacheReservation.ConsumeToken = tokenReleased
	adjustAsyncTaskQuotaReservationCache(cacheReservation, reservation.Quota)
	return nil
}

func validateAsyncTaskQuotaReservation(reservation AsyncTaskQuotaReservation) error {
	if reservation.UserID <= 0 {
		return fmt.Errorf("invalid reservation user id")
	}
	if reservation.Quota < 0 {
		return fmt.Errorf("reservation quota cannot be negative")
	}
	if reservation.ConsumeToken && reservation.TokenID <= 0 {
		return fmt.Errorf("invalid reservation token id")
	}
	return nil
}

func adjustAsyncTaskQuotaReservationCache(reservation AsyncTaskQuotaReservation, delta int) {
	if !common.RedisEnabled || delta == 0 {
		return
	}
	gopool.Go(func() {
		if err := cacheIncrUserQuota(reservation.UserID, int64(delta)); err != nil {
			common.SysLog("failed to adjust user cache after async task quota reservation: " + err.Error())
		}
	})
	if !reservation.ConsumeToken || reservation.TokenKey == "" {
		return
	}
	gopool.Go(func() {
		if err := cacheIncrTokenQuota(reservation.TokenKey, int64(delta)); err != nil {
			common.SysLog("failed to adjust token cache after async task quota reservation: " + err.Error())
		}
	})
}
