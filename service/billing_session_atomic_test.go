package service

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestForcePreConsumeWalletRejectsRepeatedBalanceSpend(t *testing.T) {
	truncate(t)
	seedUser(t, 911, 100)
	seedToken(t, 912, 911, "force-pre-consume-token", 1_000)
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(nil)

	newRelayInfo := func() *relaycommon.RelayInfo {
		return &relaycommon.RelayInfo{
			UserId:          911,
			TokenId:         912,
			TokenKey:        "force-pre-consume-token",
			ForcePreConsume: true,
			UserSetting: dto.UserSetting{
				BillingPreference: "wallet_only",
			},
		}
	}

	first := newRelayInfo()
	require.Nil(t, PreConsumeBilling(ctx, 80, first))
	second := newRelayInfo()
	apiErr := PreConsumeBilling(ctx, 80, second)

	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCodeInsufficientUserQuota, apiErr.GetErrorCode())
	assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
	assert.Nil(t, second.Billing)

	var user model.User
	require.NoError(t, model.DB.Select("quota").First(&user, 911).Error)
	assert.Equal(t, 20, user.Quota)
	var token model.Token
	require.NoError(t, model.DB.Select("remain_quota", "used_quota").First(&token, 912).Error)
	assert.Equal(t, 920, token.RemainQuota)
	assert.Equal(t, 80, token.UsedQuota)
}

func TestForcePreConsumeWalletBypassesBatchAccounting(t *testing.T) {
	truncate(t)
	seedUser(t, 921, 100)
	seedToken(t, 922, 921, "force-pre-consume-batch-token", 1_000)
	oldBatchUpdateEnabled := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = true
	t.Cleanup(func() { common.BatchUpdateEnabled = oldBatchUpdateEnabled })
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(nil)
	info := &relaycommon.RelayInfo{
		UserId:          921,
		TokenId:         922,
		TokenKey:        "force-pre-consume-batch-token",
		ForcePreConsume: true,
		UserSetting: dto.UserSetting{
			BillingPreference: "wallet_only",
		},
	}

	require.Nil(t, PreConsumeBilling(ctx, 80, info))

	var user model.User
	require.NoError(t, model.DB.Select("quota").First(&user, 921).Error)
	assert.Equal(t, 20, user.Quota)
	var token model.Token
	require.NoError(t, model.DB.Select("remain_quota", "used_quota").First(&token, 922).Error)
	assert.Equal(t, 920, token.RemainQuota)
	assert.Equal(t, 80, token.UsedQuota)
}
