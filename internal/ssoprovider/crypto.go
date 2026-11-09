package ssoprovider

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math/big"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/setting/system_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const basePath = "/oauth2"
const browserCookie = "new_api_sso_browser"
const tokenTTL = 15 * time.Minute
const codeTTL = time.Minute
const flowTTL = 10 * time.Minute

// Provider 不持有用户态共享内存，数据库负责一次性消费与跨实例一致性。
type Provider struct {
	db          func() *gorm.DB
	keyMu       sync.Mutex
	privateKey  *rsa.PrivateKey
	keyID       string
	nextCleanup atomic.Int64
}

func randomSecret() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}
func digest(raw string) string { sum := sha256.Sum256([]byte(raw)); return hex.EncodeToString(sum[:]) }
func secretMatches(raw, hash string) bool {
	return subtle.ConstantTimeCompare([]byte(digest(raw)), []byte(hash)) == 1
}

// issuer 只信任显式部署配置，不从可伪造的 Host/X-Forwarded-Host 构造签发者。
func issuer() (string, error) {
	raw := strings.TrimRight(os.Getenv("SSO_ISSUER"), "/")
	if raw == "" {
		raw = strings.TrimRight(system_setting.ServerAddress, "/") + basePath
	}
	u, err := url.Parse(raw)
	if err != nil || !validHTTPSURL(u) || u.RawQuery != "" || u.Fragment != "" || u.Path != basePath {
		return "", errors.New("SSO_ISSUER must use the public HTTPS origin followed by /oauth2 (loopback HTTP is allowed)")
	}
	return raw, nil
}
func validHTTPSURL(u *url.URL) bool {
	if u == nil || u.Host == "" || u.User != nil || u.Opaque != "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	return u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")
}

// encryptionAEAD 拒绝进程随机默认值，避免重启或多实例解不开已持久化的私钥。
func encryptionAEAD() (cipher.AEAD, error) {
	secret := os.Getenv("SSO_KEY_ENCRYPTION_SECRET")
	if secret == "" {
		secret = os.Getenv("CRYPTO_SECRET")
	}
	if secret == "" {
		secret = os.Getenv("SESSION_SECRET")
	}
	if len(secret) < 32 {
		return nil, errors.New("set a persistent SSO_KEY_ENCRYPTION_SECRET (at least 32 bytes), or CRYPTO_SECRET / SESSION_SECRET")
	}
	key := sha256.Sum256([]byte("new-api-sso-signing-key-v1\x00" + secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// signingKey 并发首次启动使用唯一键收敛为一把持久化密钥；不会覆盖其它实例的密钥。
func (p *Provider) signingKey() (*rsa.PrivateKey, string, error) {
	p.keyMu.Lock()
	defer p.keyMu.Unlock()
	if p.privateKey != nil {
		return p.privateKey, p.keyID, nil
	}
	aead, err := encryptionAEAD()
	if err != nil {
		return nil, "", err
	}
	var stored SigningKey
	err = p.db().Where("id = ?", "primary").First(&stored).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		key, e := rsa.GenerateKey(rand.Reader, 2048)
		if e != nil {
			return nil, "", e
		}
		nonce := make([]byte, aead.NonceSize())
		if _, e = rand.Read(nonce); e != nil {
			return nil, "", e
		}
		encrypted := aead.Seal(nonce, nonce, x509.MarshalPKCS1PrivateKey(key), []byte("primary"))
		stored = SigningKey{ID: "primary", Encrypted: base64.RawStdEncoding.EncodeToString(encrypted), CreatedAt: time.Now().Unix()}
		if e = p.db().Clauses(clause.OnConflict{DoNothing: true}).Create(&stored).Error; e != nil {
			return nil, "", e
		}
		err = p.db().Where("id = ?", "primary").First(&stored).Error
	}
	if err != nil {
		return nil, "", err
	}
	encrypted, err := base64.RawStdEncoding.DecodeString(stored.Encrypted)
	if err != nil || len(encrypted) < aead.NonceSize() {
		return nil, "", errors.New("invalid SSO signing key")
	}
	plain, err := aead.Open(nil, encrypted[:aead.NonceSize()], encrypted[aead.NonceSize():], []byte("primary"))
	if err != nil {
		return nil, "", errors.New("cannot decrypt SSO signing key; check the persistent encryption secret")
	}
	key, err := x509.ParsePKCS1PrivateKey(plain)
	if err != nil {
		return nil, "", err
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, "", err
	}
	p.privateKey = key
	p.keyID = digest(string(pub))[:24]
	return key, p.keyID, nil
}

func publicJWK(key *rsa.PrivateKey, kid string) map[string]string {
	return map[string]string{"kty": "RSA", "use": "sig", "alg": "RS256", "kid": kid,
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}
}

// lockClient 先用无值变更 UPDATE 获取数据库写锁，再读取当前版本。
// 三种方言均支持；不使用不兼容 SQLite 的 FOR UPDATE，也不依赖 MySQL 的 RowsAffected 语义。
func lockClient(tx *gorm.DB, id string) (*Client, error) {
	if err := tx.Model(&Client{}).Where("id = ?", id).UpdateColumn("revision", gorm.Expr("revision")).Error; err != nil {
		return nil, err
	}
	var client Client
	if err := tx.Where("id = ?", id).First(&client).Error; err != nil {
		return nil, err
	}
	return &client, nil
}
