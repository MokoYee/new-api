package service

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

// ASRDurationUsage 沿用音频转写的每分钟 1000 计量单位，不把音频字节数当作实际时长。
func ASRDurationUsage(seconds int64) (*dto.Usage, error) {
	if seconds < 0 {
		return nil, fmt.Errorf("invalid ASR duration")
	}
	units, err := common.QuotaRoundStrict(float64(seconds) / 60 * 1000)
	if err != nil {
		return nil, err
	}
	return &dto.Usage{PromptTokens: units, TotalTokens: units}, nil
}

// ReserveASRDuration 按分钟窗口预留累计时长额度，结束时只结算上游确认的实际秒数。
func ReserveASRDuration(c *gin.Context, info *relaycommon.RelayInfo, seconds int64) error {
	if info.PriceData.FreeModel {
		return nil
	}
	if seconds < 0 || seconds > int64(common.MaxQuota)/1000*60-60 {
		return fmt.Errorf("invalid ASR duration")
	}
	usage, err := ASRDurationUsage(max(int64(60), (seconds+59)/60*60))
	if err != nil {
		return err
	}
	summary := calculateTextQuotaSummary(c, info, usage)
	quota := summary.Quota
	if applied, tieredQuota, _ := TryTieredSettle(info, billingexpr.TokenParams{P: float64(usage.PromptTokens), Len: float64(usage.PromptTokens)}); applied {
		quota = tieredQuota
	}
	if info.QuotaClamp != nil {
		return info.QuotaClamp
	}
	session, ok := info.Billing.(*BillingSession)
	if !ok {
		return fmt.Errorf("ASR billing session is missing")
	}
	return session.reserveASRQuota(quota)
}

// reserveASRQuota 对长连接使用严格余额预留，不能沿用普通结算补扣允许欠费的语义。
func (s *BillingSession) reserveASRQuota(target int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settled || s.refunded {
		return fmt.Errorf("ASR billing session has ended")
	}
	if target < 0 {
		return fmt.Errorf("invalid ASR quota")
	}
	if target <= s.preConsumedQuota {
		return nil
	}
	delta := target - s.preConsumedQuota
	wallet, isWallet := s.funding.(*WalletFunding)
	if isWallet {
		reserved, err := model.TryReserveUserQuota(s.relayInfo.UserId, delta)
		if err != nil {
			return err
		}
		if !reserved {
			return ErrInsufficientWalletQuota
		}
		wallet.consumed += delta
	} else if err := s.reserveFunding(delta, true); err != nil {
		return err
	}
	if err := PreConsumeTokenQuota(s.relayInfo, delta); err != nil {
		s.rollbackFundingReserve(delta)
		return err
	}
	s.preConsumedQuota += delta
	s.tokenConsumed += delta
	s.extraReserved += delta
	s.trusted = false
	s.syncRelayInfo()
	return nil
}
