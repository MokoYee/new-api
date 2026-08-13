package controller

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type arkCredentialResponse struct {
	Exists      bool   `json:"exists"`
	AccessKey   string `json:"access_key"`
	SecretKey   string `json:"secret_key"`
	CreatedTime int64  `json:"created_time"`
}

func setupArkCredentialControllerTest(t *testing.T) *model.Token {
	t.Helper()
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ArkCredential{}))
	return seedToken(t, db, 811, "ark-controller-token", "ark-controller-token-key")
}

func arkCredentialControllerContext(t *testing.T, method string, tokenId, userId int) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	target := "/api/token/" + strconv.Itoa(tokenId) + "/ark-credential"
	ctx, recorder := newAuthenticatedContext(t, method, target, nil, userId)
	ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(tokenId)}}
	return ctx, recorder
}

func arkCredentialRotateControllerContext(t *testing.T, tokenId, userId int, accessKey string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	target := "/api/token/" + strconv.Itoa(tokenId) + "/ark-credential/rotate"
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, target, map[string]string{"access_key": accessKey}, userId)
	ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(tokenId)}}
	return ctx, recorder
}

func TestTokenArkCredentialIsReturnedOnlyOnFirstCreation(t *testing.T) {
	token := setupArkCredentialControllerTest(t)

	beforeCtx, beforeRecorder := arkCredentialControllerContext(t, http.MethodGet, token.Id, token.UserId)
	GetTokenArkCredential(beforeCtx)
	beforeResponse := decodeAPIResponse(t, beforeRecorder)
	require.True(t, beforeResponse.Success, beforeResponse.Message)
	var before arkCredentialResponse
	require.NoError(t, common.Unmarshal(beforeResponse.Data, &before))
	assert.False(t, before.Exists)

	createCtx, createRecorder := arkCredentialControllerContext(t, http.MethodPost, token.Id, token.UserId)
	CreateTokenArkCredential(createCtx)
	createResponse := decodeAPIResponse(t, createRecorder)
	require.True(t, createResponse.Success, createResponse.Message)
	var created arkCredentialResponse
	require.NoError(t, common.Unmarshal(createResponse.Data, &created))
	assert.Len(t, created.AccessKey, 47)
	assert.Len(t, created.SecretKey, 60)
	assert.Positive(t, created.CreatedTime)

	getCtx, getRecorder := arkCredentialControllerContext(t, http.MethodGet, token.Id, token.UserId)
	GetTokenArkCredential(getCtx)
	getResponse := decodeAPIResponse(t, getRecorder)
	require.True(t, getResponse.Success, getResponse.Message)
	var status arkCredentialResponse
	require.NoError(t, common.Unmarshal(getResponse.Data, &status))
	assert.True(t, status.Exists)
	assert.Equal(t, created.AccessKey, status.AccessKey)
	assert.Empty(t, status.SecretKey)
	assert.NotContains(t, getRecorder.Body.String(), created.SecretKey)

	repeatCtx, repeatRecorder := arkCredentialControllerContext(t, http.MethodPost, token.Id, token.UserId)
	CreateTokenArkCredential(repeatCtx)
	assert.Equal(t, http.StatusConflict, repeatRecorder.Code)
	assert.Contains(t, repeatRecorder.Body.String(), `"success":false`)
	assert.NotContains(t, repeatRecorder.Body.String(), created.SecretKey)
}

func TestTokenArkCredentialRequiresTokenOwnership(t *testing.T) {
	token := setupArkCredentialControllerTest(t)

	createCtx, createRecorder := arkCredentialControllerContext(t, http.MethodPost, token.Id, 812)
	CreateTokenArkCredential(createCtx)
	assert.False(t, decodeAPIResponse(t, createRecorder).Success)

	getCtx, getRecorder := arkCredentialControllerContext(t, http.MethodGet, token.Id, 812)
	GetTokenArkCredential(getCtx)
	assert.False(t, decodeAPIResponse(t, getRecorder).Success)
	assert.False(t, strings.Contains(getRecorder.Body.String(), "AKAP"))
}

func TestTokenArkCredentialRotationReturnsNewSecretOnlyOnce(t *testing.T) {
	token := setupArkCredentialControllerTest(t)
	original, err := model.CreateArkCredentialForToken(token.Id, token.UserId)
	require.NoError(t, err)

	rotateCtx, rotateRecorder := arkCredentialRotateControllerContext(t, token.Id, token.UserId, original.AccessKey)
	RotateTokenArkCredential(rotateCtx)
	rotateResponse := decodeAPIResponse(t, rotateRecorder)
	require.True(t, rotateResponse.Success, rotateResponse.Message)
	var rotated arkCredentialResponse
	require.NoError(t, common.Unmarshal(rotateResponse.Data, &rotated))
	assert.NotEqual(t, original.AccessKey, rotated.AccessKey)
	assert.NotEqual(t, original.SecretKey, rotated.SecretKey)
	assert.Len(t, rotated.AccessKey, 47)
	assert.Len(t, rotated.SecretKey, 60)

	getCtx, getRecorder := arkCredentialControllerContext(t, http.MethodGet, token.Id, token.UserId)
	GetTokenArkCredential(getCtx)
	getResponse := decodeAPIResponse(t, getRecorder)
	require.True(t, getResponse.Success, getResponse.Message)
	var status arkCredentialResponse
	require.NoError(t, common.Unmarshal(getResponse.Data, &status))
	assert.Equal(t, rotated.AccessKey, status.AccessKey)
	assert.Empty(t, status.SecretKey)
	assert.NotContains(t, getRecorder.Body.String(), rotated.SecretKey)

	staleCtx, staleRecorder := arkCredentialRotateControllerContext(t, token.Id, token.UserId, original.AccessKey)
	RotateTokenArkCredential(staleCtx)
	assert.Equal(t, http.StatusConflict, staleRecorder.Code)
	assert.NotContains(t, staleRecorder.Body.String(), rotated.SecretKey)
}

func TestTokenArkCredentialRotationRequiresOwnershipAndExpectedAccessKey(t *testing.T) {
	token := setupArkCredentialControllerTest(t)
	original, err := model.CreateArkCredentialForToken(token.Id, token.UserId)
	require.NoError(t, err)

	wrongOwnerCtx, wrongOwnerRecorder := arkCredentialRotateControllerContext(t, token.Id, token.UserId+1, original.AccessKey)
	RotateTokenArkCredential(wrongOwnerCtx)
	assert.Equal(t, http.StatusConflict, wrongOwnerRecorder.Code)

	missingKeyCtx, missingKeyRecorder := arkCredentialRotateControllerContext(t, token.Id, token.UserId, "")
	RotateTokenArkCredential(missingKeyCtx)
	assert.False(t, decodeAPIResponse(t, missingKeyRecorder).Success)

	persisted, err := model.GetArkCredentialByTokenAndUser(token.Id, token.UserId)
	require.NoError(t, err)
	assert.Equal(t, original.AccessKey, persisted.AccessKey)
	assert.Equal(t, original.SecretKey, persisted.SecretKey)
}
