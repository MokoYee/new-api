package model

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func createArkCredentialTestToken(t *testing.T, userId int, key string) *Token {
	t.Helper()
	token := &Token{
		UserId:         userId,
		Key:            key,
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
	}
	require.NoError(t, DB.Create(token).Error)
	return token
}

func TestCreateArkCredentialHasOfficialShapeAndSingleTokenOwnership(t *testing.T) {
	truncateTables(t)
	token := createArkCredentialTestToken(t, 701, "ark-shape-token")

	credential, err := CreateArkCredentialForToken(token.Id, token.UserId)
	require.NoError(t, err)
	assert.Len(t, credential.AccessKey, 47)
	assert.True(t, strings.HasPrefix(credential.AccessKey, "AKAP"))
	accessKeyHex, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(credential.AccessKey, "AKAP"))
	require.NoError(t, err)
	assert.Len(t, accessKeyHex, 32)
	_, err = hex.DecodeString(string(accessKeyHex))
	require.NoError(t, err)
	assert.Len(t, credential.SecretKey, 60)
	assert.True(t, strings.HasSuffix(credential.SecretKey, "=="))
	secretPayload, err := base64.StdEncoding.DecodeString(credential.SecretKey)
	require.NoError(t, err)
	assert.Len(t, secretPayload, 43)
	secretHex, err := base64.RawURLEncoding.DecodeString(string(secretPayload))
	require.NoError(t, err)
	assert.Len(t, secretHex, 32)
	_, err = hex.DecodeString(string(secretHex))
	require.NoError(t, err)
	assert.Positive(t, credential.CreatedTime)

	stored, err := GetArkCredentialByAccessKey(credential.AccessKey)
	require.NoError(t, err)
	assert.Equal(t, token.Id, stored.TokenId)
	assert.Equal(t, token.UserId, stored.UserId)
	assert.Equal(t, credential.SecretKey, stored.SecretKey)

	_, err = CreateArkCredentialForToken(token.Id, token.UserId)
	assert.ErrorIs(t, err, ErrArkCredentialExists)
}

func TestCreateArkCredentialConcurrentRequestsCreateExactlyOne(t *testing.T) {
	truncateTables(t)
	token := createArkCredentialTestToken(t, 702, "ark-concurrent-token")

	const workers = 8
	var waitGroup sync.WaitGroup
	errorsByWorker := make(chan error, workers)
	for range workers {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			_, err := CreateArkCredentialForToken(token.Id, token.UserId)
			errorsByWorker <- err
		}()
	}
	waitGroup.Wait()
	close(errorsByWorker)

	successes := 0
	conflicts := 0
	for err := range errorsByWorker {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrArkCredentialExists):
			conflicts++
		default:
			require.NoError(t, err)
		}
	}
	assert.Equal(t, 1, successes)
	assert.Equal(t, workers-1, conflicts)

	var count int64
	require.NoError(t, DB.Model(&ArkCredential{}).Where("token_id = ?", token.Id).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestRotateArkCredentialReplacesKeysAndRejectsStaleRequest(t *testing.T) {
	truncateTables(t)
	token := createArkCredentialTestToken(t, 706, "ark-rotate-token")
	original, err := CreateArkCredentialForToken(token.Id, token.UserId)
	require.NoError(t, err)

	rotated, err := RotateArkCredentialForToken(token.Id, token.UserId, original.AccessKey)
	require.NoError(t, err)
	assert.NotEqual(t, original.AccessKey, rotated.AccessKey)
	assert.NotEqual(t, original.SecretKey, rotated.SecretKey)
	assert.Len(t, rotated.AccessKey, 47)
	assert.Len(t, rotated.SecretKey, 60)

	_, err = GetArkCredentialByAccessKey(original.AccessKey)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	persisted, err := GetArkCredentialByAccessKey(rotated.AccessKey)
	require.NoError(t, err)
	assert.Equal(t, token.Id, persisted.TokenId)
	assert.Equal(t, token.UserId, persisted.UserId)
	assert.Equal(t, rotated.SecretKey, persisted.SecretKey)

	_, err = RotateArkCredentialForToken(token.Id, token.UserId, original.AccessKey)
	assert.ErrorIs(t, err, ErrArkCredentialChanged)
	unchanged, err := GetArkCredentialByTokenAndUser(token.Id, token.UserId)
	require.NoError(t, err)
	assert.Equal(t, rotated.AccessKey, unchanged.AccessKey)
	assert.Equal(t, rotated.SecretKey, unchanged.SecretKey)
}

func TestRotateArkCredentialRequiresOwnerAndExistingCredential(t *testing.T) {
	truncateTables(t)
	token := createArkCredentialTestToken(t, 707, "ark-rotate-owner-token")
	original, err := CreateArkCredentialForToken(token.Id, token.UserId)
	require.NoError(t, err)

	_, err = RotateArkCredentialForToken(token.Id, 708, original.AccessKey)
	assert.ErrorIs(t, err, ErrArkCredentialChanged)
	_, err = RotateArkCredentialForToken(token.Id+1, token.UserId, original.AccessKey)
	assert.ErrorIs(t, err, ErrArkCredentialChanged)

	persisted, err := GetArkCredentialByTokenAndUser(token.Id, token.UserId)
	require.NoError(t, err)
	assert.Equal(t, original.AccessKey, persisted.AccessKey)
	assert.Equal(t, original.SecretKey, persisted.SecretKey)
}

func TestDeleteTokenAndBatchDeleteRemoveArkCredentials(t *testing.T) {
	truncateTables(t)
	single := createArkCredentialTestToken(t, 703, "ark-single-delete-token")
	batchOne := createArkCredentialTestToken(t, 703, "ark-batch-delete-token-one")
	batchTwo := createArkCredentialTestToken(t, 703, "ark-batch-delete-token-two")
	for _, token := range []*Token{single, batchOne, batchTwo} {
		_, err := CreateArkCredentialForToken(token.Id, token.UserId)
		require.NoError(t, err)
	}

	require.NoError(t, DeleteTokenById(single.Id, single.UserId))
	_, err := GetArkCredentialByTokenAndUser(single.Id, single.UserId)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)

	deleted, err := BatchDeleteTokens([]int{batchOne.Id, batchTwo.Id}, batchOne.UserId)
	require.NoError(t, err)
	assert.Equal(t, 2, deleted)
	var count int64
	require.NoError(t, DB.Model(&ArkCredential{}).Where("token_id IN ?", []int{batchOne.Id, batchTwo.Id}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestDeleteTokenRollsBackWhenCredentialCleanupFails(t *testing.T) {
	truncateTables(t)
	token := createArkCredentialTestToken(t, 704, "ark-delete-rollback-token")
	_, err := CreateArkCredentialForToken(token.Id, token.UserId)
	require.NoError(t, err)
	require.NoError(t, DB.Exec(`CREATE TRIGGER block_ark_credential_delete
		BEFORE DELETE ON token_ark_credentials
		BEGIN SELECT RAISE(ABORT, 'blocked credential delete'); END`).Error)
	t.Cleanup(func() { _ = DB.Exec("DROP TRIGGER IF EXISTS block_ark_credential_delete").Error })

	err = DeleteTokenById(token.Id, token.UserId)
	require.Error(t, err)

	var tokenCount int64
	require.NoError(t, DB.Model(&Token{}).Where("id = ?", token.Id).Count(&tokenCount).Error)
	assert.EqualValues(t, 1, tokenCount)
	var credentialCount int64
	require.NoError(t, DB.Model(&ArkCredential{}).Where("token_id = ?", token.Id).Count(&credentialCount).Error)
	assert.EqualValues(t, 1, credentialCount)
}

func TestValidateUserTokenByIdReusesTokenValidation(t *testing.T) {
	truncateTables(t)
	token := createArkCredentialTestToken(t, 705, "ark-token-id-validation")

	validated, err := ValidateUserTokenById(token.Id)
	require.NoError(t, err)
	assert.Equal(t, token.Id, validated.Id)

	require.NoError(t, DB.Model(token).Update("status", common.TokenStatusDisabled).Error)
	_, err = ValidateUserTokenById(token.Id)
	assert.ErrorIs(t, err, ErrTokenInvalid)
}
