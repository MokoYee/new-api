package model

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

const (
	arkAccessKeyPrefix       = "AKAP"
	arkAccessKeyRandomBytes  = 16
	arkSecretKeyRandomBytes  = 16
	arkCredentialCreateTries = 5
)

var (
	ErrArkCredentialExists  = errors.New("Ark credential already exists")
	ErrArkCredentialChanged = errors.New("Ark credential has changed")
)

// ArkCredential 将 Ark 素材签名凭证绑定到现有平台令牌。
// SecretKey 必须供服务端验签使用，但严禁通过任何 JSON 响应序列化。
type ArkCredential struct {
	Id          int    `json:"id"`
	UserId      int    `json:"user_id" gorm:"not null;index"`
	TokenId     int    `json:"token_id" gorm:"not null;uniqueIndex"`
	AccessKey   string `json:"access_key" gorm:"type:varchar(64);not null;uniqueIndex"`
	SecretKey   string `json:"-" gorm:"type:varchar(128);not null"`
	CreatedTime int64  `json:"created_time" gorm:"bigint;not null"`
}

func (ArkCredential) TableName() string {
	return "token_ark_credentials"
}

func generateArkCredentialKeyPair() (string, string, error) {
	accessKeyBytes := make([]byte, arkAccessKeyRandomBytes)
	if _, err := rand.Read(accessKeyBytes); err != nil {
		return "", "", fmt.Errorf("generate Ark access key: %w", err)
	}
	secretKeyBytes := make([]byte, arkSecretKeyRandomBytes)
	if _, err := rand.Read(secretKeyBytes); err != nil {
		return "", "", fmt.Errorf("generate Ark secret key: %w", err)
	}
	secretKeyPayload := base64.RawURLEncoding.EncodeToString([]byte(hex.EncodeToString(secretKeyBytes)))
	accessKeyPayload := base64.RawURLEncoding.EncodeToString([]byte(hex.EncodeToString(accessKeyBytes)))
	return arkAccessKeyPrefix + accessKeyPayload,
		base64.StdEncoding.EncodeToString([]byte(secretKeyPayload)), nil
}

func GetArkCredentialByAccessKey(accessKey string) (*ArkCredential, error) {
	if accessKey == "" {
		return nil, gorm.ErrRecordNotFound
	}
	credential := &ArkCredential{}
	if err := DB.Where("access_key = ?", accessKey).First(credential).Error; err != nil {
		return nil, err
	}
	return credential, nil
}

func GetArkCredentialByTokenAndUser(tokenId, userId int) (*ArkCredential, error) {
	if tokenId <= 0 || userId <= 0 {
		return nil, gorm.ErrRecordNotFound
	}
	credential := &ArkCredential{}
	if err := DB.Where("token_id = ? AND user_id = ?", tokenId, userId).First(credential).Error; err != nil {
		return nil, err
	}
	return credential, nil
}

// CreateArkCredentialForToken 原子地为一个令牌签发唯一凭证。
// 唯一冲突由数据库约束裁决，避免多实例并发下重复签发。
func CreateArkCredentialForToken(tokenId, userId int) (*ArkCredential, error) {
	if tokenId <= 0 || userId <= 0 {
		return nil, gorm.ErrRecordNotFound
	}

	var created *ArkCredential
	// DEBUG 模式也不能让 GORM 将 SecretKey 写入 SQL 日志。
	credentialDB := DB.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	err := credentialDB.Transaction(func(tx *gorm.DB) error {
		var token Token
		if err := lockForUpdate(tx).Select("id").Where("id = ? AND user_id = ?", tokenId, userId).First(&token).Error; err != nil {
			return err
		}

		for attempt := 0; attempt < arkCredentialCreateTries; attempt++ {
			accessKey, secretKey, err := generateArkCredentialKeyPair()
			if err != nil {
				return err
			}
			credential := &ArkCredential{
				UserId:      userId,
				TokenId:     tokenId,
				AccessKey:   accessKey,
				SecretKey:   secretKey,
				CreatedTime: common.GetTimestamp(),
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(credential).Error; err != nil {
				return err
			}

			// 不依赖 RowsAffected：MySQL 在 clientFoundRows 配置下会把无操作更新报告为 1。
			// 回读 token 唯一记录可稳定地区分新插入、同 token 冲突和极低概率 AK 碰撞。
			var persisted ArkCredential
			err = tx.Where("token_id = ?", tokenId).First(&persisted).Error
			if err == nil && persisted.AccessKey == accessKey && persisted.SecretKey == secretKey {
				credential.Id = persisted.Id
				created = credential
				return nil
			}
			if err == nil {
				return ErrArkCredentialExists
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			// 只有 AccessKey 的极低概率随机碰撞会到达这里，重新生成后重试。
		}
		return errors.New("failed to generate a unique Ark access key")
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// RotateArkCredentialForToken 原子替换令牌关联的签名凭证。
// expectedAccessKey 是客户端读取到的版本条件，防止重试或并发操作连续轮换凭证。
func RotateArkCredentialForToken(tokenId, userId int, expectedAccessKey string) (*ArkCredential, error) {
	if tokenId <= 0 || userId <= 0 || expectedAccessKey == "" {
		return nil, gorm.ErrRecordNotFound
	}

	accessKey, secretKey, err := generateArkCredentialKeyPair()
	if err != nil {
		return nil, err
	}
	rotated := &ArkCredential{
		UserId:      userId,
		TokenId:     tokenId,
		AccessKey:   accessKey,
		SecretKey:   secretKey,
		CreatedTime: common.GetTimestamp(),
	}

	// DEBUG 模式也不能让 GORM 将 SecretKey 写入 SQL 日志。
	credentialDB := DB.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	result := credentialDB.Model(&ArkCredential{}).
		Where("token_id = ? AND user_id = ? AND access_key = ?", tokenId, userId, expectedAccessKey).
		Select("access_key", "secret_key", "created_time").
		Updates(rotated)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 {
		return nil, ErrArkCredentialChanged
	}
	return rotated, nil
}

func deleteArkCredentialsByTokenIdsWithTx(tx *gorm.DB, tokenIds []int) error {
	if len(tokenIds) == 0 {
		return nil
	}
	return tx.Where("token_id IN ?", tokenIds).Delete(&ArkCredential{}).Error
}
