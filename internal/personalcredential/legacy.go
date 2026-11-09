// Package personalcredential 隔离当前单个人系统令牌存储，供 OAuth 模块委托调用。
// TODO: 合并官方多令牌版本后替换此适配层；官方仅存摘要，禁止恢复可重复查询明文的设计。
package personalcredential

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

var ErrConflict = errors.New("personal token operation conflicts with a newer credential")
var ErrStorage = errors.New("personal token storage unavailable")

// Operation 仅存幂等回执和凭据摘要；调用方传入含客户端与用户绑定的请求摘要。
type Operation struct {
	ID        string `gorm:"primaryKey;size:64"`
	Action    string `gorm:"size:16;not null"`
	TokenRef  string `gorm:"size:64;not null"`
	CreatedAt int64
}

func (Operation) TableName() string { return "sso_personal_token_operations" }

// Migrate 仅创建委托操作回执表，不改变主站用户表。
func Migrate(db *gorm.DB) error { return db.AutoMigrate(&Operation{}) }

// Result 中的令牌仅允许直接返回经授权的调用方，不能写入审计或响应缓存。
type Result struct {
	Token    string `json:"personal_token"`
	Created  bool   `json:"created"`
	Replayed bool   `json:"replayed"`
}

// GetOrCreate 仅在令牌不存在时创建，已有令牌保持不变。
// 必须在调用方事务中执行，事务同时包含授权复核、令牌读写及审计。
// 对用户行执行无值变化的更新以串行化不同客户端的写入；兼容三种数据库。
func GetOrCreate(tx *gorm.DB, userID int, key string) (Result, error) {
	result := Result{}
	// WARNING: 当前版本存储明文，禁用此适配层 SQL 日志，错误也不携带 SQL 或参数。
	tx = tx.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	if userID <= 0 || key == "" {
		return result, ErrConflict
	}
	if err := tx.Model(&model.User{}).Where("id = ?", userID).UpdateColumn("auth_version", gorm.Expr("auth_version")).Error; err != nil {
		return result, ErrStorage
	}
	// 写入事务使用当前读，避免 MySQL 可重复读快照在等待另一客户端后读到旧令牌。
	userQuery := tx.Select("id", "access_token", "status")
	if tx.Dialector.Name() != "sqlite" {
		userQuery = userQuery.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var user model.User
	if err := userQuery.First(&user, userID).Error; err != nil {
		return result, ErrStorage
	}
	if user.Status != common.UserStatusEnabled {
		return result, ErrConflict
	}
	result.Token = strings.TrimRight(user.GetAccessToken(), " ")
	var previous Operation
	receiptQuery := tx.Where("id = ?", key)
	if tx.Dialector.Name() != "sqlite" {
		receiptQuery = receiptQuery.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err := receiptQuery.Take(&previous).Error
	if err == nil {
		if previous.Action != "create" || previous.TokenRef != model.AccessTokenFingerprint(result.Token) {
			return Result{}, ErrConflict
		}
		result.Replayed = true
		return result, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return Result{}, ErrStorage
	}
	if result.Token == "" {
		// 24 个随机字节生成 32 字符令牌，兼容当前 users.access_token 的 char(32)。
		var raw [24]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return Result{}, ErrStorage
		}
		result.Token = base64.RawURLEncoding.EncodeToString(raw[:])
		if err := tx.Model(&model.User{}).Where("id = ?", userID).Updates(map[string]any{"access_token": result.Token, "access_token_created_at": time.Now().Unix()}).Error; err != nil {
			return Result{}, ErrStorage
		}
		result.Created = true
	}
	receipt := Operation{ID: key, Action: "create", TokenRef: model.AccessTokenFingerprint(result.Token), CreatedAt: time.Now().Unix()}
	if err := tx.Create(&receipt).Error; err != nil {
		return Result{}, ErrStorage
	}
	return result, nil
}

// RequestKey 把幂等键绑定至客户端和用户，防止跨授权主体共享回执。
func RequestKey(clientID string, userID int, key string) string {
	// 使用结构明确的分隔与固定整数，调用方不接收任意目标用户参数。
	sum := sha256.Sum256([]byte(clientID + "\x00" + strconv.Itoa(userID) + "\x00" + key))
	return hex.EncodeToString(sum[:])
}
