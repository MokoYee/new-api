package ssoprovider

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"gorm.io/gorm"
)

var verifierPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

const userScope = "user"

func (p *Provider) discovery(c *gin.Context) {
	iss, err := p.ready()
	if err != nil {
		protocolError(c, 503, "temporarily_unavailable")
		return
	}
	c.JSON(200, gin.H{"issuer": iss, "authorization_endpoint": iss + "/authorize", "token_endpoint": iss + "/token",
		"jwks_uri": iss + "/jwks", "revocation_endpoint": iss + "/revoke",
		"response_types_supported": []string{"code"}, "response_modes_supported": []string{"query"}, "grant_types_supported": []string{"authorization_code"},
		"subject_types_supported": []string{"public"}, "id_token_signing_alg_values_supported": []string{"RS256"},
		"scopes_supported": []string{userScope, personalTokenScope}, "token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
		"revocation_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"}, "code_challenge_methods_supported": []string{"S256"},
		"claims_supported": []string{"iss", "sub", "aud", "exp", "iat", "auth_time", "nonce", "at_hash", "id", "username"},
		"authorization_response_iss_parameter_supported": true, "request_parameter_supported": false, "request_uri_parameter_supported": false})
}
func (p *Provider) jwks(c *gin.Context) {
	key, kid, err := p.signingKey()
	if err != nil {
		protocolError(c, 503, "temporarily_unavailable")
		return
	}
	c.JSON(200, gin.H{"keys": []map[string]string{publicJWK(key, kid)}})
}

// clientCredentials 拒绝双重认证与重复参数，杜绝协议层参数污染。
func clientCredentials(c *gin.Context) (string, string, error) {
	if c.ContentType() != "application/x-www-form-urlencoded" || c.Request.URL.RawQuery != "" {
		return "", "", errors.New("invalid form")
	}
	if err := c.Request.ParseForm(); err != nil {
		return "", "", err
	}
	for _, values := range c.Request.PostForm {
		if len(values) != 1 {
			return "", "", errors.New("duplicate parameter")
		}
	}
	id, secret := c.PostForm("client_id"), c.PostForm("client_secret")
	if c.GetHeader("Authorization") != "" {
		if id != "" || secret != "" {
			return "", "", errors.New("multiple authentication methods")
		}
		var ok bool
		id, secret, ok = c.Request.BasicAuth()
		if !ok {
			return "", "", errors.New("invalid basic authentication")
		}
		var err error
		id, err = url.QueryUnescape(id)
		if err != nil {
			return "", "", err
		}
		secret, err = url.QueryUnescape(secret)
		if err != nil {
			return "", "", err
		}
	}
	if len(id) > 64 || len(secret) != 43 {
		return "", "", errors.New("invalid credentials")
	}
	return id, secret, nil
}

// exchange 在同一事务内串行化客户端变更、授权码消费和令牌生成。
// 有效授权码被重放时撤销该码产生的访问令牌，符合 ASVS 5.0.0 10.4.2。
func (p *Provider) exchange(c *gin.Context) {
	iss, err := p.ready()
	if err != nil {
		protocolError(c, 503, "temporarily_unavailable")
		return
	}
	id, secret, err := clientCredentials(c)
	if err != nil {
		protocolError(c, 401, "invalid_client")
		return
	}
	var client Client
	if err = p.db().Where("id = ? AND enabled = ?", id, true).First(&client).Error; err != nil || !secretMatches(secret, client.SecretHash) {
		protocolError(c, 401, "invalid_client")
		return
	}
	if c.PostForm("grant_type") != "authorization_code" {
		protocolError(c, 400, "unsupported_grant_type")
		return
	}
	code, verifier := c.PostForm("code"), c.PostForm("code_verifier")
	if len(code) != 43 || !verifierPattern.MatchString(verifier) {
		protocolError(c, 400, "invalid_grant")
		return
	}
	var flow Flow
	if err = p.db().Where("code_hash = ?", digest(code)).First(&flow).Error; err != nil {
		protocolError(c, 400, "invalid_grant")
		return
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	if flow.ClientID != id || flow.RedirectURI != c.PostForm("redirect_uri") || flow.Challenge != challenge || flow.Issuer != iss {
		protocolError(c, 400, "invalid_grant")
		return
	}
	user, err := model.GetUserCache(flow.UserID)
	if err != nil {
		protocolError(c, 400, "invalid_grant")
		return
	}
	raw, err := randomSecret()
	if err != nil {
		p.internalError(c, err)
		return
	}
	key, kid, err := p.signingKey()
	if err != nil {
		protocolError(c, 503, "temporarily_unavailable")
		return
	}
	now := time.Now()
	expires := now.Add(tokenTTL)
	hash := sha256.Sum256([]byte(raw))
	claims := jwt.MapClaims{"iss": iss, "sub": subject(flow.UserID), "aud": id, "iat": now.Unix(), "exp": expires.Unix(), "auth_time": flow.AuthTime, "at_hash": base64.RawURLEncoding.EncodeToString(hash[:16])}
	if flow.Nonce != "" {
		claims["nonce"] = flow.Nonce
	}
	claims["id"] = flow.UserID
	claims["username"] = user.Username
	signed := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	signed.Header["kid"] = kid
	idToken, err := signed.SignedString(key)
	if err != nil {
		p.internalError(c, err)
		return
	}
	replayed := false
	err = p.db().Transaction(func(tx *gorm.DB) error {
		current, e := lockClient(tx, id)
		if e != nil {
			return e
		}
		if !current.Enabled || current.Revision != flow.ClientRevision || !secretMatches(secret, current.SecretHash) {
			return errConflict
		}
		if e = tx.Where("id = ?", flow.ID).First(&flow).Error; e != nil {
			return e
		}
		if flow.Status == "used" {
			replayed = true
			if e = tx.Model(&AccessToken{}).Where("flow_id = ? AND revoked_at = 0", flow.ID).Update("revoked_at", now.Unix()).Error; e != nil {
				return e
			}
			return audit(tx, c, current, &flow, "code_replayed")
		}
		if flow.Status != "approved" || flow.ExpiresAt <= now.Unix() {
			return errConflict
		}
		if e = activeSession(tx, &flow); e != nil {
			return errConflict
		}
		result := tx.Model(&Flow{}).Where("id = ? AND status = ? AND expires_at > ?", flow.ID, "approved", now.Unix()).Update("status", "used")
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errConflict
		}
		token := AccessToken{Hash: digest(raw), FlowID: flow.ID, ClientID: id, ClientRevision: flow.ClientRevision, UserID: flow.UserID, SessionID: flow.SessionID,
			SessionVersion: flow.SessionVersion, AuthVersion: flow.AuthVersion, Issuer: iss, Scope: flow.Scope, ExpiresAt: expires.Unix()}
		if e = tx.Create(&token).Error; e != nil {
			return e
		}
		return audit(tx, c, current, &flow, "token_issued")
	})
	if errors.Is(err, errConflict) || replayed {
		protocolError(c, 400, "invalid_grant")
		return
	}
	if err != nil {
		p.internalError(c, err)
		return
	}
	c.JSON(200, gin.H{"access_token": raw, "token_type": "Bearer", "expires_in": int64(tokenTTL.Seconds()), "id_token": idToken, "scope": flow.Scope})
}

func subject(userID int) string { return "user_" + strconv.Itoa(userID) }

// authenticateAccessToken 统一验证本模块凭据、签发者、客户端版本及原始登录会话。
func (p *Provider) authenticateAccessToken(c *gin.Context) (*AccessToken, error) {
	fields := strings.Fields(c.GetHeader("Authorization"))
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") || len(fields[1]) != 43 {
		c.Header("WWW-Authenticate", `Bearer error="invalid_token"`)
		protocolError(c, 401, "invalid_token")
		return nil, errConflict
	}
	var token AccessToken
	if err := p.db().Where("hash = ? AND revoked_at = 0 AND expires_at > ?", digest(fields[1]), time.Now().Unix()).First(&token).Error; err != nil {
		protocolError(c, 401, "invalid_token")
		return nil, errConflict
	}
	iss, err := issuer()
	if err != nil || token.Issuer != iss {
		protocolError(c, 401, "invalid_token")
		return nil, errConflict
	}
	var client Client
	if err = p.db().Where("id = ? AND enabled = ? AND revision = ?", token.ClientID, true, token.ClientRevision).First(&client).Error; err != nil {
		protocolError(c, 401, "invalid_token")
		return nil, errConflict
	}
	identity, err := service.ValidateSessionReference(token.UserID, token.SessionID)
	if err != nil || identity.SessionVersion != token.SessionVersion || identity.UserAuthVersion != token.AuthVersion {
		protocolError(c, 401, "invalid_token")
		return nil, errConflict
	}
	return &token, nil
}

func (p *Provider) userinfo(c *gin.Context) {
	token, err := p.authenticateAccessToken(c)
	if err != nil {
		return
	}
	user, err := model.GetUserCache(token.UserID)
	if err != nil {
		protocolError(c, 401, "invalid_token")
		return
	}
	// 此接口使用应用接入约定的 id/username 结构，不作为 OIDC 标准 UserInfo 端点声明。
	c.JSON(http.StatusOK, gin.H{"id": token.UserID, "username": user.Username})
}

// revoke 实现 RFC 7009：未知或已撤销令牌也返回成功，不泄漏令牌是否存在。
func (p *Provider) revoke(c *gin.Context) {
	id, secret, err := clientCredentials(c)
	if err != nil {
		protocolError(c, 401, "invalid_client")
		return
	}
	var client Client
	if err = p.db().Where("id = ?", id).First(&client).Error; err != nil || !secretMatches(secret, client.SecretHash) {
		protocolError(c, 401, "invalid_client")
		return
	}
	token := c.PostForm("token")
	if len(token) > 256 {
		protocolError(c, 400, "invalid_request")
		return
	}
	if err = p.db().Model(&AccessToken{}).Where("client_id = ? AND hash = ? AND revoked_at = 0", id, digest(token)).Update("revoked_at", time.Now().Unix()).Error; err != nil {
		p.internalError(c, err)
		return
	}
	c.Status(http.StatusOK)
}
