package ssoprovider

import (
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func (p *Provider) authorize(c *gin.Context) {
	iss, err := p.ready()
	if err != nil {
		fail(c, 503, "SSO is not configured")
		return
	}
	q := c.Request.URL.Query()
	for _, values := range q {
		if len(values) != 1 {
			protocolError(c, 400, "invalid_request")
			return
		}
	}
	var client Client
	if err = p.db().Where("id = ? AND enabled = ?", q.Get("client_id"), true).First(&client).Error; err != nil {
		protocolError(c, 400, "invalid_client")
		return
	}
	var redirects []string
	if err = common.UnmarshalJsonStr(client.RedirectURIs, &redirects); err != nil {
		p.internalError(c, err)
		return
	}
	// 在完成白名单精确匹配之前，所有错误均留在本站，防止开放重定向。
	if !slices.Contains(redirects, q.Get("redirect_uri")) {
		protocolError(c, 400, "invalid_request")
		return
	}
	challenge, err := base64.RawURLEncoding.DecodeString(q.Get("code_challenge"))
	scopes := strings.Fields(q.Get("scope"))
	if err != nil || len(challenge) != 32 || len(q.Get("code_challenge")) != 43 || q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" || len(q.Get("state")) < 1 || len(q.Get("state")) > 1024 || len(q.Get("nonce")) > 256 {
		protocolError(c, 400, "invalid_request")
		return
	}
	if !slices.Contains(scopes, userScope) || len(scopes) > 2 {
		protocolError(c, 400, "invalid_scope")
		return
	}
	// 管理员许可仅限定可申请范围，不能扩大客户端本次明确申请的权限。
	for _, scope := range scopes {
		if scope != userScope && (scope != personalTokenScope || !client.AllowPersonalToken) {
			protocolError(c, 400, "invalid_scope")
			return
		}
	}
	for _, field := range []string{"request", "request_uri", "claims", "max_age", "id_token_hint", "login_hint", "acr_values"} {
		if q.Has(field) {
			protocolError(c, 400, "request_not_supported")
			return
		}
	}
	if mode := q.Get("response_mode"); mode != "" && mode != "query" {
		protocolError(c, 400, "invalid_request")
		return
	}
	if prompt := q.Get("prompt"); prompt != "" && prompt != "consent" {
		if prompt == "none" {
			c.Redirect(302, callback(q.Get("redirect_uri"), q.Get("state"), iss, "error", "interaction_required"))
			return
		}
		protocolError(c, 400, "invalid_request")
		return
	}
	raw, err := randomSecret()
	if err != nil {
		p.internalError(c, err)
		return
	}
	browser, err := c.Cookie(browserCookie)
	if err != nil || len(browser) != 43 {
		browser, err = randomSecret()
		if err != nil {
			p.internalError(c, err)
			return
		}
	}
	origin, _ := url.Parse(iss)
	// 授权入口与交互接口分属 /oauth2 和 /api/sso，浏览器绑定 Cookie 需覆盖两者。
	http.SetCookie(c.Writer, &http.Cookie{Name: browserCookie, Value: browser, Path: "/", MaxAge: int(flowTTL.Seconds()), HttpOnly: true, Secure: origin.Scheme == "https", SameSite: http.SameSiteLaxMode})
	now := time.Now().Unix()
	flow := Flow{ID: uuid.NewString(), RequestHash: digest(raw), BrowserHash: digest(browser), ClientID: client.ID, ClientRevision: client.Revision, Issuer: iss,
		RedirectURI: q.Get("redirect_uri"), Scope: strings.Join(scopes, " "), State: q.Get("state"), Nonce: q.Get("nonce"), Challenge: q.Get("code_challenge"), Status: "pending", CreatedAt: now, ExpiresAt: now + int64(flowTTL.Seconds())}
	if err = p.db().Create(&flow).Error; err != nil {
		p.internalError(c, err)
		return
	}
	if p.nextCleanup.Load() < now {
		p.pruneExpired()
	}
	c.Redirect(302, "/oauth2/consent?request="+url.QueryEscape(raw))
}
func callback(uri, state, iss, key, value string) string {
	u, _ := url.Parse(uri)
	q := u.Query()
	q.Set(key, value)
	q.Set("state", state)
	q.Set("iss", iss)
	u.RawQuery = q.Encode()
	return u.String()
}
func (p *Provider) browserFlow(c *gin.Context) (*Flow, error) {
	raw := c.Param("request")
	browser, err := c.Cookie(browserCookie)
	if err != nil || len(raw) != 43 || len(browser) != 43 {
		return nil, errConflict
	}
	var flow Flow
	if err = p.db().Where("request_hash = ?", digest(raw)).First(&flow).Error; err != nil {
		return nil, err
	}
	if !secretMatches(browser, flow.BrowserHash) || flow.ExpiresAt <= time.Now().Unix() || flow.Status != "pending" {
		return nil, errConflict
	}
	if flow.UserID != 0 && (flow.UserID != c.GetInt("id") || flow.SessionID != c.GetString("session_id")) {
		return nil, errConflict
	}
	return &flow, nil
}
func (p *Provider) interaction(c *gin.Context) {
	flow, err := p.browserFlow(c)
	if err != nil {
		fail(c, 400, "Authorization expired or belongs to another browser")
		return
	}
	identity, _ := middleware.GetSessionAuthIdentity(c)
	session, err := model.GetUserSessionBySID(identity.SessionID)
	if err != nil {
		fail(c, 401, "Session expired")
		return
	}
	var client *Client
	err = p.db().Transaction(func(tx *gorm.DB) error {
		var e error
		client, e = lockClient(tx, flow.ClientID)
		if e != nil {
			return e
		}
		if !client.Enabled || client.Revision != flow.ClientRevision {
			return errConflict
		}
		now := time.Now().Unix()
		result := tx.Model(&Flow{}).Where("id = ? AND status = ? AND expires_at > ? AND user_id = 0", flow.ID, "pending", now).Updates(map[string]any{
			"user_id": identity.UserID, "session_id": identity.SessionID, "session_version": identity.SessionVersion, "auth_version": identity.UserAuthVersion, "auth_time": session.CreatedAt})
		if result.Error != nil {
			return result.Error
		}
		if e = tx.Where("id = ?", flow.ID).First(flow).Error; e != nil {
			return e
		}
		if flow.UserID != identity.UserID || flow.SessionID != identity.SessionID || flow.Status != "pending" {
			return errConflict
		}
		viewed := tx.Model(&Flow{}).Where("id = ? AND viewed_at = 0", flow.ID).Update("viewed_at", now)
		if viewed.Error != nil {
			return viewed.Error
		}
		if viewed.RowsAffected == 1 {
			return audit(tx, c, client, flow, "consent_viewed")
		}
		return nil
	})
	if err != nil {
		fail(c, 400, "Authorization expired or application changed")
		return
	}
	user, err := model.GetUserCache(identity.UserID)
	if err != nil {
		p.internalError(c, err)
		return
	}
	success(c, gin.H{"client": viewClient(*client), "username": user.Username, "system_name": common.SystemName, "scope": strings.Fields(flow.Scope), "csrf_token": csrfToken(flow), "expires_at": flow.ExpiresAt})
}
func (p *Provider) decide(c *gin.Context) {
	var input struct {
		Allow     *bool  `json:"allow"`
		CSRFToken string `json:"csrf_token"`
	}
	if !readJSON(c, &input) {
		return
	}
	flow, err := p.browserFlow(c)
	if err != nil || flow.UserID == 0 || input.Allow == nil || subtle.ConstantTimeCompare([]byte(input.CSRFToken), []byte(csrfToken(flow))) != 1 {
		fail(c, 400, "Invalid or expired authorization")
		return
	}
	if err = validFlowSession(flow); err != nil {
		fail(c, 401, "Session expired; sign in again")
		return
	}
	code, err := randomSecret()
	if err != nil {
		p.internalError(c, err)
		return
	}
	hash := digest(code)
	var client *Client
	err = p.db().Transaction(func(tx *gorm.DB) error {
		var e error
		client, e = lockClient(tx, flow.ClientID)
		if e != nil {
			return e
		}
		if !client.Enabled || client.Revision != flow.ClientRevision {
			return errConflict
		}
		if e = activeSession(tx, flow); e != nil {
			return e
		}
		updates := map[string]any{"status": "denied"}
		action := "consent_denied"
		if *input.Allow {
			updates = map[string]any{"status": "approved", "code_hash": hash, "expires_at": time.Now().Add(codeTTL).Unix()}
			action = "consent_approved"
		}
		result := tx.Model(&Flow{}).Where("id = ? AND status = ? AND expires_at > ? AND user_id = ? AND session_id = ?", flow.ID, "pending", time.Now().Unix(), c.GetInt("id"), c.GetString("session_id")).Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errConflict
		}
		return audit(tx, c, client, flow, action)
	})
	if errors.Is(err, errConflict) {
		fail(c, 409, "Authorization already completed or expired")
		return
	}
	if err != nil {
		p.internalError(c, err)
		return
	}
	target := callback(flow.RedirectURI, flow.State, flow.Issuer, "error", "access_denied")
	if *input.Allow {
		target = callback(flow.RedirectURI, flow.State, flow.Issuer, "code", code)
		// 仅在用户明确同意且事务成功后记录账户安全事件；不记录授权码或令牌。
		model.RecordAuditLog(c, model.AuditLog{
			UserId: flow.UserID, Username: c.GetString("username"), ActorRole: c.GetInt("role"),
			Category: model.AuditCategorySecurity, Action: "user.oauth_authorize", AuthMethod: "session", Status: http.StatusOK, Success: true,
			Content: "Authorized application " + client.Name,
			Other:   model.AuditOther{Op: &model.AuditOperation{Action: "user.oauth_authorize", Params: model.AuditFields{"client_id": client.ID, "client_name": client.Name}}},
		})
	}
	success(c, gin.H{"redirect_uri": target})
}
