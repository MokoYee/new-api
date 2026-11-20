// Package personalcredential 为 OAuth 委托创建新版个人令牌提供事务适配。
// 令牌明文只在创建响应中返回一次，数据库只保存摘要。
package personalcredential

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"gorm.io/gorm"
)

var ErrConflict = errors.New("personal token operation conflicts with a newer credential")
var ErrStorage = errors.New("personal token storage unavailable")

// Result 中的令牌明文只允许在首次创建响应中返回，不能写入审计、数据库或缓存。
type Result struct {
	Token    string   `json:"personal_token"`
	TokenID  int      `json:"token_id"`
	Scopes   []string `json:"scopes,omitempty"`
	Created  bool     `json:"created"`
	Replayed bool     `json:"replayed"`
}

// Create 在 OAuth 授权事务中创建新版 PAT。
// 幂等检查和授权日志由调用方在同一个事务中完成，避免令牌与审计记录出现分离。
func Create(tx *gorm.DB, userID int, name string, scopes []string) (Result, error) {
	result := Result{}
	if userID <= 0 || name == "" || len(scopes) == 0 {
		return result, ErrConflict
	}

	suffix, err := common.GenerateRandomCharsKey(43)
	if err != nil {
		return Result{}, ErrStorage
	}
	raw := model.AccessTokenPrefix + suffix
	token := &model.UserAccessToken{
		Name:      name,
		TokenHash: model.AccessTokenFingerprint(raw),
		TokenHint: model.AccessTokenHint(raw),
		ExpiresAt: 0,
		CreatedAt: common.GetTimestamp(),
	}
	if err = token.SetScopes(scopes); err != nil {
		return Result{}, ErrStorage
	}
	if err = model.CreateUserAccessTokenWithTx(tx, userID, token, service.AccessTokenMaxPerUser); err != nil {
		return Result{}, err
	}
	return Result{Token: raw, TokenID: token.Id, Scopes: scopes, Created: true}, nil
}

// RequestKey 将客户端、用户和幂等键绑定，避免不同授权主体共享回执。
func RequestKey(clientID string, userID int, key string) string {
	sum := sha256.Sum256([]byte(clientID + "\x00" + strconv.Itoa(userID) + "\x00" + key))
	return hex.EncodeToString(sum[:])
}
