package ssoprovider

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/internal/personalcredential"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const personalTokenScope = "personal_token"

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
		result, e = personalcredential.GetOrCreate(tx, token.UserID, key)
		if e != nil {
			return e
		}
		if result.Replayed {
			return nil
		}
		return audit(tx, c, client, &flow, "personal_token_create")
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
	if err != nil {
		p.internalError(c, err)
		return
	}
	c.JSON(200, result)
}

var errPermission = errors.New("personal token permission denied")
