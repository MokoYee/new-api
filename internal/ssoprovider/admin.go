package ssoprovider

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type clientInput struct {
	Name               string   `json:"name"`
	Description        string   `json:"description"`
	Homepage           string   `json:"homepage"`
	LogoURL            string   `json:"logo_url"`
	RedirectURIs       []string `json:"redirect_uris"`
	Enabled            bool     `json:"enabled"`
	AllowPersonalToken bool     `json:"allow_personal_token"`
	Revision           int64    `json:"revision"`
}
type clientView struct {
	Client
	RedirectURIs []string `json:"redirect_uris"`
	Scopes       []string `json:"scopes"`
}

func viewClient(client Client) clientView {
	redirects := []string{}
	_ = common.UnmarshalJsonStr(client.RedirectURIs, &redirects)
	scopes := []string{userScope}
	if client.AllowPersonalToken {
		scopes = append(scopes, personalTokenScope)
	}
	return clientView{Client: client, RedirectURIs: redirects, Scopes: scopes}
}

// validateClient 在边界校验元数据与精确回调地址；主页不参与回调白名单。
func validateClient(input *clientInput) error {
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || len(input.Name) > 128 || len(input.Description) > 2000 {
		return errors.New("Invalid application name or description")
	}
	for _, raw := range []string{input.Homepage, input.LogoURL} {
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || len(raw) > 2048 || !validHTTPSURL(u) || u.Fragment != "" {
			return errors.New("Application URLs must use HTTPS (loopback HTTP is allowed)")
		}
	}
	if len(input.RedirectURIs) == 0 || len(input.RedirectURIs) > 10 {
		return errors.New("Register between 1 and 10 callback URLs")
	}
	seen := map[string]bool{}
	for _, raw := range input.RedirectURIs {
		u, err := url.Parse(raw)
		if err != nil || len(raw) > 2048 || !validHTTPSURL(u) || u.Fragment != "" || strings.ContainsAny(raw, "*\r\n\t ") || seen[raw] {
			return errors.New("Invalid or duplicate callback URL; wildcards and fragments are forbidden")
		}
		q := u.Query()
		for _, key := range []string{"code", "state", "error", "iss"} {
			if q.Has(key) {
				return errors.New("Callback URL contains a reserved OAuth parameter")
			}
		}
		seen[raw] = true
	}
	return nil
}
func idempotencyKey(c *gin.Context) (string, error) {
	key, err := uuid.Parse(c.GetHeader("Idempotency-Key"))
	if err != nil {
		return "", errors.New("A UUID Idempotency-Key header is required")
	}
	return digest(c.GetString("session_id") + "\x00" + key.String()), nil
}
func (p *Provider) status(c *gin.Context) {
	iss, err := p.ready()
	if err != nil {
		success(c, gin.H{"ready": false, "message": err.Error()})
		return
	}
	success(c, gin.H{"ready": true, "issuer": iss, "discovery_url": iss + "/.well-known/openid-configuration"})
}
func (p *Provider) listClients(c *gin.Context) {
	page, size, ok := pagination(c)
	if !ok {
		return
	}
	rows := []Client{}
	var total int64
	q := p.db().Model(&Client{})
	if err := q.Count(&total).Error; err != nil {
		p.internalError(c, err)
		return
	}
	if err := q.Order("created_at DESC").Order("id ASC").Offset((page - 1) * size).Limit(size).Find(&rows).Error; err != nil {
		p.internalError(c, err)
		return
	}
	items := make([]clientView, 0, len(rows))
	for _, row := range rows {
		items = append(items, viewClient(row))
	}
	success(c, gin.H{"items": items, "total": total, "page": page, "page_size": size})
}
func (p *Provider) createClient(c *gin.Context) {
	var input clientInput
	if !readJSON(c, &input) {
		return
	}
	if err := validateClient(&input); err != nil {
		fail(c, 400, err.Error())
		return
	}
	if !consumeAdminProof(c, "create") {
		return
	}
	key, err := idempotencyKey(c)
	if err != nil {
		fail(c, 400, err.Error())
		return
	}
	secret, err := randomSecret()
	if err != nil {
		p.internalError(c, err)
		return
	}
	clientID, err := randomSecret()
	if err != nil {
		p.internalError(c, err)
		return
	}
	redirects, err := common.Marshal(input.RedirectURIs)
	if err != nil {
		p.internalError(c, err)
		return
	}
	now := time.Now().Unix()
	client := Client{ID: "oauth_" + clientID, Name: input.Name, Description: input.Description, Homepage: input.Homepage,
		AllowPersonalToken: input.AllowPersonalToken, LogoURL: input.LogoURL, RedirectURIs: string(redirects), SecretHash: digest(secret), Enabled: input.Enabled, Revision: 1,
		CreatedBy: c.GetInt("id"), CreateKey: key, CreatedAt: now, UpdatedAt: now}
	err = p.db().Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&client).Error; err != nil {
			return err
		}
		return audit(tx, c, &client, nil, "client_created")
	})
	if err != nil {
		var existing Client
		if e := p.db().Where("create_key = ? AND created_by = ?", key, c.GetInt("id")).First(&existing).Error; e == nil {
			if existing.Name != input.Name || existing.Description != input.Description || existing.Homepage != input.Homepage || existing.LogoURL != input.LogoURL || existing.RedirectURIs != string(redirects) || existing.Enabled != input.Enabled || existing.AllowPersonalToken != input.AllowPersonalToken {
				fail(c, 409, "Idempotency key was already used for another request")
				return
			}
			success(c, gin.H{"client": viewClient(existing), "client_secret": "", "replayed": true})
			return
		}
		// 唯一索引负责并发竞争；事务回滚后再查询，避免 PostgreSQL 错误事务状态。
		exists, lookupErr := clientNameExists(p.db(), input.Name, "")
		if lookupErr != nil {
			p.internalError(c, lookupErr)
			return
		}
		if exists {
			fail(c, 409, "Application name already exists")
			return
		}
		p.internalError(c, err)
		return
	}
	success(c, gin.H{"client": viewClient(client), "client_secret": secret})
}
func (p *Provider) updateClient(c *gin.Context) {
	var input clientInput
	if !readJSON(c, &input) {
		return
	}
	if err := validateClient(&input); err != nil {
		fail(c, 400, err.Error())
		return
	}
	if !consumeAdminProof(c, "update") {
		return
	}
	redirects, err := common.Marshal(input.RedirectURIs)
	if err != nil {
		p.internalError(c, err)
		return
	}
	var client *Client
	err = p.db().Transaction(func(tx *gorm.DB) error {
		var e error
		client, e = lockClient(tx, c.Param("client_id"))
		if e != nil {
			return e
		}
		if client.Revision != input.Revision {
			return errConflict
		}
		client.Name = input.Name
		client.Description = input.Description
		client.Homepage = input.Homepage
		client.LogoURL = input.LogoURL
		client.RedirectURIs = string(redirects)
		client.Enabled = input.Enabled
		client.AllowPersonalToken = input.AllowPersonalToken
		client.Revision++
		client.UpdatedAt = time.Now().Unix()
		if e = tx.Save(client).Error; e != nil {
			return e
		}
		return audit(tx, c, client, nil, "client_updated")
	})
	if errors.Is(err, errConflict) {
		fail(c, 409, "Application changed; reload before editing")
		return
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, 404, "Application not found")
		return
	}
	if err != nil {
		exists, lookupErr := clientNameExists(p.db(), input.Name, c.Param("client_id"))
		if lookupErr != nil {
			p.internalError(c, lookupErr)
			return
		}
		if exists {
			fail(c, 409, "Application name already exists")
			return
		}
		p.internalError(c, err)
		return
	}
	success(c, viewClient(*client))
}

var errConflict = errors.New("conflicting or expired operation")

func (p *Provider) rotateSecret(c *gin.Context) {
	var input struct{}
	if !readJSON(c, &input) || !consumeAdminProof(c, "rotate") {
		return
	}
	key, err := idempotencyKey(c)
	if err != nil {
		fail(c, 400, err.Error())
		return
	}
	secret, err := randomSecret()
	if err != nil {
		p.internalError(c, err)
		return
	}
	var client *Client
	replayed := false
	err = p.db().Transaction(func(tx *gorm.DB) error {
		var e error
		client, e = lockClient(tx, c.Param("client_id"))
		if e != nil {
			return e
		}
		if client.RotationKey == key {
			replayed = true
			return nil
		}
		client.SecretHash = digest(secret)
		client.RotationKey = key
		client.Revision++
		client.UpdatedAt = time.Now().Unix()
		if e = tx.Save(client).Error; e != nil {
			return e
		}
		return audit(tx, c, client, nil, "secret_rotated")
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(c, 404, "Application not found")
		return
	}
	if err != nil {
		p.internalError(c, err)
		return
	}
	if replayed {
		secret = ""
	}
	success(c, gin.H{"client": viewClient(*client), "client_secret": secret, "replayed": replayed})
}
func pagination(c *gin.Context) (int, int, bool) {
	page, size := 1, 20
	for name, target := range map[string]*int{"page": &page, "page_size": &size} {
		if raw := c.Query(name); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 1000000 {
				fail(c, 400, "Invalid pagination")
				return 0, 0, false
			}
			*target = n
		}
	}
	return page, min(size, 100), true
}
func (p *Provider) listEvents(c *gin.Context) {
	page, size, ok := pagination(c)
	if !ok {
		return
	}
	q := p.db().Model(&Event{})
	if username := c.Query("username"); username != "" {
		q = q.Where("username = ?", username)
	}
	if client := c.Query("client_id"); client != "" {
		q = q.Where("client_id = ?", client)
	}
	if action := c.Query("action"); action != "" {
		q = q.Where("action = ?", action)
	}
	for name, op := range map[string]string{"start_time": ">=", "end_time": "<="} {
		if raw := c.Query(name); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n < 0 {
				fail(c, 400, "Invalid event time range")
				return
			}
			q = q.Where("created_at "+op+" ?", n)
		}
	}
	var total int64
	items := []Event{}
	if err := q.Count(&total).Error; err != nil {
		p.internalError(c, err)
		return
	}
	if err := q.Order("id DESC").Offset((page - 1) * size).Limit(size).Find(&items).Error; err != nil {
		p.internalError(c, err)
		return
	}
	success(c, gin.H{"items": items, "total": total, "page": page, "page_size": size})
}

// clientNameExists 在唯一约束冲突后查询同名应用；编辑时排除当前客户端。
func clientNameExists(db *gorm.DB, name, excludeID string) (bool, error) {
	var count int64
	query := db.Model(&Client{}).Where("name = ?", name)
	if excludeID != "" {
		query = query.Where("id <> ?", excludeID)
	}
	if err := query.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}
