package ssoprovider

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/internal/personalcredential"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const personalTokenScope = "personal_token"

// oauthPersonalTokenScopes 是 OAuth 委托令牌的固定最小权限集合。
// 它覆盖账户额度、用量统计与明细，以及 API Key 的查询、创建、配置、额度和完整 Key 获取。
var oauthPersonalTokenScopes = []string{
	"api_key:read",
	"api_key:reveal",
	"api_key:write",
	"profile:read",
	"usage:read",
}

// personalToken 仅接受 OAuth 凭据绑定的用户，不能通过 user_id 或用户名选择其他账户。
func (p *Provider) personalToken(c *gin.Context) {
	token, err := p.authenticateAccessToken(c)
	if err != nil {
		return
	}
	if !slices.Contains(strings.Fields(token.Scope), personalTokenScope) {
		c.Header("WWW-Authenticate", `Bearer error="insufficient_scope", scope="personal_token"`)
		protocolError(c, 403, "insufficient_scope")
		return
	}
	// 固定契约无请求参数，避免调用方误以为可以选择另一个用户。
	if c.Request.URL.RawQuery != "" {
		protocolError(c, 400, "invalid_request")
		return
	}
	var input map[string]any
	if !readJSON(c, &input) {
		return
	}
	if input == nil || len(input) != 0 {
		protocolError(c, 400, "invalid_request")
		return
	}
	parsed, err := uuid.Parse(c.GetHeader("Idempotency-Key"))
	if err != nil {
		protocolError(c, 400, "invalid_request")
		return
	}
	key := personalcredential.RequestKey(token.ClientID, token.UserID, parsed.String())
	var result personalcredential.Result
	replayed := false
	err = p.db().Transaction(func(tx *gorm.DB) error {
		client, e := lockClient(tx, token.ClientID)
		if e != nil {
			return e
		}
		if !client.Enabled || client.Revision != token.ClientRevision {
			return errConflict
		}
		if !client.AllowPersonalToken {
			return errPermission
		}
		// 再次复核令牌与原始会话，使事务和客户端停用、撤销保持一致。
		var active int64
		if e = tx.Model(&AccessToken{}).Where("hash = ? AND revoked_at = 0 AND expires_at > ?", token.Hash, time.Now().Unix()).Count(&active).Error; e != nil {
			return e
		}
		if active != 1 {
			return errConflict
		}
		flow := Flow{ID: token.FlowID, UserID: token.UserID, SessionID: token.SessionID, SessionVersion: token.SessionVersion, AuthVersion: token.AuthVersion}
		if e = activeSession(tx, &flow); e != nil {
			return errConflict
		}
		// 先锁定用户，再查询幂等事件，确保不同请求键并发时不会重复创建 PAT。
		if e = model.LockUserForAccessToken(tx, token.UserID); e != nil {
			return e
		}
		var previous Event
		e = tx.Where("client_id = ? AND user_id = ? AND action = ? AND idempotency_key_hash = ?", token.ClientID, token.UserID, "personal_token_create", key).First(&previous).Error
		if e == nil {
			replayed = true
			return nil
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		result, e = personalcredential.Create(tx, token.UserID, oauthPersonalTokenName(client.Name), slices.Clone(oauthPersonalTokenScopes))
		if e != nil {
			return e
		}
		return auditWithToken(tx, c, client, &flow, "personal_token_create", result.TokenID, model.AccessTokenFingerprint(result.Token), key)
	})
	if errors.Is(err, errPermission) {
		protocolError(c, 403, "insufficient_scope")
		return
	}
	if errors.Is(err, errConflict) {
		protocolError(c, 401, "invalid_token")
		return
	}
	if errors.Is(err, personalcredential.ErrConflict) {
		protocolError(c, 409, "credential_changed")
		return
	}
	if errors.Is(err, model.ErrAccessTokenLimit) {
		protocolError(c, 409, "personal_token_limit")
		return
	}
	if err != nil {
		p.internalError(c, err)
		return
	}
	if replayed {
		// 新版 PAT 只保存摘要，历史响应中的明文无法恢复；避免用空值伪装成功。
		protocolError(c, 409, "credential_unavailable")
		return
	}
	c.JSON(200, result)
}

func oauthPersonalTokenName(clientName string) string {
	name := "OAuth " + strings.TrimSpace(clientName)
	runes := []rune(name)
	if len(runes) > 64 {
		return string(runes[:64])
	}
	return name
}

var errPermission = errors.New("personal token permission denied")
