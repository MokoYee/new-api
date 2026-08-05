package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupTaskQuotaReservationTest(t *testing.T, userQuota int, tokenQuota int) AsyncTaskQuotaReservation {
	t.Helper()
	truncateTables(t)
	require.NoError(t, DB.Exec("DELETE FROM tokens").Error)
	require.NoError(t, DB.Exec("DELETE FROM users").Error)

	user := &User{
		Id:       901,
		Username: "task-reservation-user",
		Password: "password",
		Status:   common.UserStatusEnabled,
		Quota:    userQuota,
	}
	require.NoError(t, DB.Create(user).Error)
	token := &Token{
		Id:          902,
		UserId:      user.Id,
		Key:         "task-reservation-token",
		Name:        "task reservation token",
		Status:      common.TokenStatusEnabled,
		RemainQuota: tokenQuota,
	}
	require.NoError(t, DB.Create(token).Error)

	return AsyncTaskQuotaReservation{
		UserID:       user.Id,
		TokenID:      token.Id,
		TokenKey:     token.Key,
		ConsumeToken: true,
		Quota:        80,
	}
}

func taskQuotaReservationBalances(t *testing.T, reservation AsyncTaskQuotaReservation) (int, int, int) {
	t.Helper()
	var user User
	require.NoError(t, DB.Select("quota").First(&user, reservation.UserID).Error)
	var token Token
	require.NoError(t, DB.Select("remain_quota", "used_quota").First(&token, reservation.TokenID).Error)
	return user.Quota, token.RemainQuota, token.UsedQuota
}

func TestReserveAsyncTaskQuotaAllowsOnlyOneConcurrentSpend(t *testing.T) {
	reservation := setupTaskQuotaReservationTest(t, 100, 1_000)
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- ReserveAsyncTaskQuota(reservation)
		}()
	}
	close(start)

	errs := []error{<-results, <-results}

	successes := 0
	rejections := 0
	for _, err := range errs {
		if err == nil {
			successes++
		} else if assert.ErrorIs(t, err, ErrInsufficientUserQuota) {
			rejections++
		}
	}
	assert.Equal(t, 1, successes)
	assert.Equal(t, 1, rejections)
	userQuota, tokenRemain, tokenUsed := taskQuotaReservationBalances(t, reservation)
	assert.Equal(t, 20, userQuota)
	assert.Equal(t, 920, tokenRemain)
	assert.Equal(t, 80, tokenUsed)
}

func TestReserveAsyncTaskQuotaRollsBackWalletWhenTokenIsInsufficient(t *testing.T) {
	reservation := setupTaskQuotaReservationTest(t, 100, 50)

	err := ReserveAsyncTaskQuota(reservation)

	require.ErrorIs(t, err, ErrInsufficientTokenQuota)
	userQuota, tokenRemain, tokenUsed := taskQuotaReservationBalances(t, reservation)
	assert.Equal(t, 100, userQuota)
	assert.Equal(t, 50, tokenRemain)
	assert.Zero(t, tokenUsed)
}

func TestReleaseAsyncTaskQuotaRestoresWalletAndTokenTogether(t *testing.T) {
	reservation := setupTaskQuotaReservationTest(t, 100, 1_000)
	require.NoError(t, ReserveAsyncTaskQuota(reservation))

	require.NoError(t, ReleaseAsyncTaskQuota(reservation))

	userQuota, tokenRemain, tokenUsed := taskQuotaReservationBalances(t, reservation)
	assert.Equal(t, 100, userQuota)
	assert.Equal(t, 1_000, tokenRemain)
	assert.Zero(t, tokenUsed)
}

func TestReserveAsyncTaskQuotaAllowsAuthoritativeUnlimitedToken(t *testing.T) {
	reservation := setupTaskQuotaReservationTest(t, 100, 0)
	require.NoError(t, DB.Model(&Token{}).Where("id = ?", reservation.TokenID).Update("unlimited_quota", true).Error)

	require.NoError(t, ReserveAsyncTaskQuota(reservation))

	userQuota, tokenRemain, tokenUsed := taskQuotaReservationBalances(t, reservation)
	assert.Equal(t, 20, userQuota)
	assert.Equal(t, -80, tokenRemain)
	assert.Equal(t, 80, tokenUsed)
}

func TestReleaseAsyncTaskQuotaRefundsWalletAfterTokenDeletion(t *testing.T) {
	reservation := setupTaskQuotaReservationTest(t, 100, 1_000)
	require.NoError(t, ReserveAsyncTaskQuota(reservation))
	require.NoError(t, DB.Unscoped().Delete(&Token{}, reservation.TokenID).Error)

	require.NoError(t, ReleaseAsyncTaskQuota(reservation))

	var user User
	require.NoError(t, DB.Select("quota").First(&user, reservation.UserID).Error)
	assert.Equal(t, 100, user.Quota)
}
