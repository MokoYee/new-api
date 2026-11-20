package ssoprovider

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Register 只有此入口接入主站路由；模块中所有写请求都有正文上限和禁缓存策略。
func Register(router *gin.Engine, api *gin.RouterGroup) {
	p := &Provider{db: func() *gorm.DB { return model.DB }}
	p.register(router.Group(""), api)
}

func (p *Provider) register(root, api *gin.RouterGroup) {
	// 对外协议单独使用 /oauth2，管理接口仍复用主站 /api 的认证与审计中间件。
	protocol := root.Group(basePath, middleware.RouteTag("api"), middleware.AccessTokenAudit(), middleware.BodyStorageCleanup(), middleware.GlobalAPIRateLimit())
	sso := api.Group("/sso")
	for _, group := range []*gin.RouterGroup{protocol, sso} {
		group.Use(func(c *gin.Context) {
			c.Header("Cache-Control", "no-store")
			c.Header("Pragma", "no-cache")
			c.Header("Referrer-Policy", "no-referrer")
			c.Header("X-Content-Type-Options", "nosniff")
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
			c.Next()
		})
	}
	protocol.GET("/.well-known/openid-configuration", p.discovery)
	protocol.GET("/jwks", p.jwks)
	protocol.GET("/authorize", p.authorize)
	protocol.POST("/token", middleware.CriticalRateLimit(), p.exchange)
	protocol.GET("/userinfo", p.userinfo)
	protocol.POST("/personal-token", middleware.CriticalRateLimit(), p.personalToken)
	protocol.POST("/revoke", middleware.CriticalRateLimit(), p.revoke)
	user := sso.Group("", middleware.UserAuth(), requireSession)
	user.GET("/interaction/:request", p.interaction)
	user.POST("/interaction/:request", p.decide)
	admin := sso.Group("/admin", middleware.RootAuth(), requireSession)
	admin.GET("/status", p.status)
	admin.GET("/clients", p.listClients)
	admin.POST("/clients", p.createClient)
	admin.PUT("/clients/:client_id", p.updateClient)
	admin.POST("/clients/:client_id/secret", p.rotateSecret)
	admin.GET("/events", p.listEvents)
}

// requireSession 明确拒绝个人令牌替代浏览器会话；不改变主站认证规则。
func requireSession(c *gin.Context) {
	if _, ok := middleware.GetSessionAuthIdentity(c); !ok {
		c.AbortWithStatusJSON(403, gin.H{"success": false, "message": "A live browser session is required"})
		return
	}
	if c.Request.Method != "GET" && c.GetHeader("Origin") != "" {
		iss, err := issuer()
		if err != nil || !strings.HasPrefix(iss, c.GetHeader("Origin")+"/") {
			c.AbortWithStatusJSON(403, gin.H{"success": false, "message": "Invalid request origin"})
			return
		}
	}
	c.Next()
}

func readJSON(c *gin.Context, v any) bool {
	if !strings.HasPrefix(c.ContentType(), "application/json") {
		fail(c, 415, "JSON request required")
		return false
	}
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil || common.Unmarshal(raw, v) != nil {
		fail(c, 400, "Invalid request body")
		return false
	}
	c.Set("sso_body_hash", digest(string(raw)))
	return true
}
func fail(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{"success": false, "message": message})
}
func success(c *gin.Context, data any) {
	c.JSON(200, gin.H{"success": true, "message": "", "data": data})
}
func protocolError(c *gin.Context, status int, code string) { c.JSON(status, gin.H{"error": code}) }
func (p *Provider) internalError(c *gin.Context, err error) {
	// 不记录请求正文、URL、授权码或可用令牌。
	common.SysError("sso operation failed: " + err.Error())
	fail(c, 500, "SSO operation failed")
}
func (p *Provider) ready() (string, error) {
	iss, err := issuer()
	if err != nil {
		return "", err
	}
	if _, _, err = p.signingKey(); err != nil {
		return "", err
	}
	return iss, nil
}
func csrfToken(flow *Flow) string {
	mac := hmac.New(sha256.New, []byte(common.SessionSecret))
	_, _ = mac.Write([]byte("sso-consent\x00" + flow.ID + "\x00" + flow.SessionID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func validFlowSession(f *Flow) error {
	identity, err := service.ValidateSessionReference(f.UserID, f.SessionID)
	if err != nil {
		return err
	}
	if identity.SessionVersion != f.SessionVersion || identity.UserAuthVersion != f.AuthVersion {
		return errors.New("session changed")
	}
	return nil
}
func audit(tx *gorm.DB, c *gin.Context, client *Client, flow *Flow, action string) error {
	return auditWithToken(tx, c, client, flow, action, 0, "", "")
}

// auditWithToken 将 PAT 关联信息写入同一条 OAuth 授权事件，令管理员可以按客户端查询，
// 同时让幂等回执与令牌创建处于同一个数据库事务中。
func auditWithToken(tx *gorm.DB, c *gin.Context, client *Client, flow *Flow, action string, tokenID int, tokenRef, idempotencyKeyHash string) error {
	userID := c.GetInt("id")
	username := c.GetString("username")
	flowID := ""
	if flow != nil {
		userID = flow.UserID
		flowID = flow.ID
		if username == "" && userID > 0 {
			var user struct{ Username string }
			err := tx.Model(&model.User{}).Select("username").Where("id = ?", userID).Take(&user).Error
			if err != nil {
				return err
			}
			username = user.Username
		}
	}
	var idempotencyHash *string
	if idempotencyKeyHash != "" {
		idempotencyHash = &idempotencyKeyHash
	}
	return tx.Create(&Event{FlowID: flowID, ClientID: client.ID, ClientName: client.Name, UserID: userID,
		Username: username, Action: action, IP: truncate(c.ClientIP(), 64), UserAgent: truncate(c.Request.UserAgent(), 512),
		TokenID: tokenID, TokenRef: tokenRef, IdempotencyKeyHash: idempotencyHash, CreatedAt: time.Now().Unix()}).Error
}
func truncate(value string, n int) string {
	r := []rune(value)
	if len(r) > n {
		return string(r[:n])
	}
	return value
}

// activeSession 使用当前事务复核数据库状态；避免事务内回到全局连接池造成死锁。
func activeSession(tx *gorm.DB, flow *Flow) error {
	var count int64
	if err := tx.Model(&model.UserSession{}).Where("sid = ? AND user_id = ? AND version = ? AND user_auth_version = ? AND status = ? AND revoked_at = 0 AND expires_at > ?", flow.SessionID, flow.UserID, flow.SessionVersion, flow.AuthVersion, model.UserSessionStatusActive, time.Now().Unix()).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return errConflict
	}
	if err := tx.Model(&model.User{}).Where("id = ? AND auth_version = ? AND status = ?", flow.UserID, flow.AuthVersion, common.UserStatusEnabled).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return errConflict
	}
	return nil
}

// consumeAdminProof 在写事务之前消费现有系统的一次性安全凭证，失败时必须重新验证。
func consumeAdminProof(c *gin.Context, action string) bool {
	identity, ok := middleware.GetSessionAuthIdentity(c)
	if !ok {
		fail(c, 403, "A live browser session is required")
		return false
	}
	context, err := common.Marshal(service.SSOClientVerificationContext{ClientID: c.Param("client_id"), Action: action, PayloadHash: c.GetString("sso_body_hash")})
	if err != nil {
		fail(c, 400, "Invalid operation")
		return false
	}
	if _, err = service.ConsumeOperationProof(c.GetHeader("X-Security-Proof"), identity, service.VerificationOperation{Scope: service.VerificationScopeSSOClientManage, Context: context}); err != nil {
		fail(c, 403, "Security verification required or expired")
		return false
	}
	return true
}

// ConsentHeaders 仅保护本模块授权页面，防止嵌入钓鱼、点击劫持和请求句柄泄漏。
func ConsentHeaders(c *gin.Context) {
	if c.Request.URL.Path != "/oauth2/consent" {
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Frame-Options", "DENY")
	c.Header("Content-Security-Policy", "frame-ancestors 'none'; form-action 'self'; base-uri 'self'")
}
