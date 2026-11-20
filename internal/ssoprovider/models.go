// Package ssoprovider 实现独立的、仅支持授权码和 PKCE 的单点登录模块。
// 它复用主站已验证的登录会话，OAuth 委托令牌由独立适配模块创建新版 PAT。
package ssoprovider

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Client 是管理员预注册的服务端应用；密钥只有高熵摘要进入数据库。
type Client struct {
	ID                 string `json:"client_id" gorm:"primaryKey;size:64"`
	Name               string `json:"name" gorm:"size:128;not null;uniqueIndex:idx_sso_client_name"`
	Description        string `json:"description" gorm:"type:text"`
	Homepage           string `json:"homepage" gorm:"size:2048"`
	LogoURL            string `json:"logo_url" gorm:"size:2048"`
	RedirectURIs       string `json:"-" gorm:"type:text;not null"`
	SecretHash         string `json:"-" gorm:"size:64;not null"`
	AllowPersonalToken bool   `json:"allow_personal_token"`
	Enabled            bool   `json:"enabled"`
	Revision           int64  `json:"revision" gorm:"not null"`
	CreatedBy          int    `json:"created_by"`
	CreateKey          string `json:"-" gorm:"size:64;uniqueIndex"`
	RotationKey        string `json:"-" gorm:"size:64"`
	CreatedAt          int64  `json:"created_at"`
	UpdatedAt          int64  `json:"updated_at"`
}

func (Client) TableName() string { return "sso_clients" }

// Flow 把授权请求、浏览器、用户会话、客户端版本和一次性授权码绑定。
type Flow struct {
	ID             string `gorm:"primaryKey;size:36"`
	RequestHash    string `gorm:"size:64;uniqueIndex;not null"`
	BrowserHash    string `gorm:"size:64;not null"`
	ClientID       string `gorm:"size:64;index;not null"`
	ClientRevision int64
	Issuer         string `gorm:"size:2048"`
	RedirectURI    string `gorm:"type:text"`
	Scope          string `gorm:"size:128"`
	State          string `gorm:"type:text"`
	Nonce          string `gorm:"type:text"`
	Challenge      string `gorm:"size:43"`
	UserID         int    `gorm:"index"`
	SessionID      string `gorm:"size:64"`
	SessionVersion int64
	AuthVersion    int64
	AuthTime       int64
	Status         string  `gorm:"size:16"`
	CodeHash       *string `gorm:"size:64;uniqueIndex"`
	ExpiresAt      int64   `gorm:"index"`
	CreatedAt      int64
	ViewedAt       int64
}

func (Flow) TableName() string { return "sso_flows" }

// AccessToken 仅用于本模块；个人系统令牌能力需管理员许可及用户登录授权。
type AccessToken struct {
	Hash           string `gorm:"primaryKey;size:64"`
	FlowID         string `gorm:"size:36;uniqueIndex"`
	ClientID       string `gorm:"size:64;index"`
	ClientRevision int64
	UserID         int    `gorm:"index"`
	SessionID      string `gorm:"size:64"`
	SessionVersion int64
	AuthVersion    int64
	Issuer         string `gorm:"size:2048"`
	Scope          string `gorm:"size:128"`
	ExpiresAt      int64  `gorm:"index"`
	RevokedAt      int64
}

func (AccessToken) TableName() string { return "sso_access_tokens" }

// Event 按用户和客户端双向索引；不保存授权码、令牌明文、密钥或完整请求地址。
type Event struct {
	ID                 int64   `json:"id" gorm:"primaryKey"`
	FlowID             string  `json:"flow_id" gorm:"size:36;index"`
	ClientID           string  `json:"client_id" gorm:"size:64;index:idx_sso_event_client_time,priority:1"`
	ClientName         string  `json:"client_name" gorm:"size:128"`
	UserID             int     `json:"user_id" gorm:"index:idx_sso_event_user_time,priority:1"`
	Username           string  `json:"username" gorm:"size:128;index"`
	Action             string  `json:"action" gorm:"size:32"`
	IP                 string  `json:"ip" gorm:"size:64"`
	UserAgent          string  `json:"user_agent" gorm:"size:512"`
	TokenID            int     `json:"token_id,omitempty" gorm:"index"`
	TokenRef           string  `json:"token_ref,omitempty" gorm:"size:64;index"`
	IdempotencyKeyHash *string `json:"-" gorm:"size:64;uniqueIndex:idx_sso_event_idempotency"`
	CreatedAt          int64   `json:"created_at" gorm:"index:idx_sso_event_client_time,priority:2;index:idx_sso_event_user_time,priority:2"`
}

func (Event) TableName() string { return "sso_events" }

// SigningKey 保存独立于主站令牌的加密 RSA 私钥，重启和多实例共用。
type SigningKey struct {
	ID        string `gorm:"primaryKey;size:64"`
	Encrypted string `gorm:"type:text;not null"`
	CreatedAt int64
}

func (SigningKey) TableName() string { return "sso_signing_keys" }

// Migrate 仅新增本模块的表；从主节点启动入口调用，不更改现有业务表。
func Migrate(db *gorm.DB) error {
	if !common.IsMasterNode {
		return nil
	}
	if err := db.AutoMigrate(&Client{}, &Flow{}, &AccessToken{}, &Event{}, &SigningKey{}); err != nil {
		return err
	}
	return nil
}

// pruneExpired 只回收短期流程和令牌，授权审计永久保留给运维制定保留策略。
// 请求路径每次最多清理 100 条；避免全表删除或新增后台协程影响主站生命周期。
func (p *Provider) pruneExpired() {
	now := time.Now().Unix()
	previous := p.nextCleanup.Load()
	if previous >= now || !p.nextCleanup.CompareAndSwap(previous, now+300) {
		return
	}
	var ids []string
	if err := p.db().Model(&Flow{}).Where("expires_at < ?", now-86400).Limit(100).Pluck("id", &ids).Error; err == nil && len(ids) > 0 {
		if err := p.db().Where("id IN ?", ids).Delete(&Flow{}).Error; err != nil {
			common.SysError("sso flow cleanup failed: " + err.Error())
		}
	}
	var hashes []string
	if err := p.db().Model(&AccessToken{}).Where("expires_at < ?", now).Limit(100).Pluck("hash", &hashes).Error; err == nil && len(hashes) > 0 {
		if err := p.db().Where("hash IN ?", hashes).Delete(&AccessToken{}).Error; err != nil {
			common.SysError("sso token cleanup failed: " + err.Error())
		}
	}
}
