package model

import (
	"context"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
)

func cacheSetToken(token Token) error {
	key := common.GenerateHMAC(token.Key)
	token.Clean()
	err := common.RedisHSetObj(fmt.Sprintf("token:%s", key), &token, time.Duration(common.RedisKeyCacheSeconds())*time.Second)
	if err != nil {
		return err
	}
	return nil
}

func cacheDeleteToken(key string) error {
	key = common.GenerateHMAC(key)
	err := common.RedisDelKey(fmt.Sprintf("token:%s", key))
	if err != nil {
		return err
	}
	return nil
}

func cacheIncrTokenQuota(key string, increment int64) error {
	key = common.GenerateHMAC(key)
	err := common.RedisHIncrBy(fmt.Sprintf("token:%s", key), constant.TokenFiledRemainQuota, increment)
	if err != nil {
		return err
	}
	return nil
}

func cacheDecrTokenQuota(key string, decrement int64) error {
	return cacheIncrTokenQuota(key, -decrement)
}

func cacheIncrTokenQuotaIfExists(key string, increment int) error {
	key = common.GenerateHMAC(key)
	cacheKey := fmt.Sprintf("token:%s", key)
	_, err := common.RDB.Eval(context.Background(), `
		if redis.call('EXISTS', KEYS[1]) == 0 then
			return 0
		end
		return redis.call('HINCRBY', KEYS[1], ARGV[1], ARGV[2])
	`, []string{cacheKey}, constant.TokenFiledRemainQuota, increment).Result()
	return err
}

func cachePatchTokenFieldsIfExists(token Token, fields []string) error {
	args := make([]any, 0, len(fields)*2)
	for _, field := range fields {
		switch field {
		case "name":
			args = append(args, "Name", token.Name)
		case "status":
			args = append(args, "Status", token.Status)
		case "expired_time":
			args = append(args, "ExpiredTime", token.ExpiredTime)
		case "unlimited_quota":
			args = append(args, "UnlimitedQuota", token.UnlimitedQuota)
		case "model_limits_enabled":
			args = append(args, "ModelLimitsEnabled", token.ModelLimitsEnabled)
		case "model_limits":
			args = append(args, "ModelLimits", token.ModelLimits)
		case "allow_ips":
			value := ""
			if token.AllowIps != nil {
				value = *token.AllowIps
			}
			args = append(args, "AllowIps", value)
		case "group":
			args = append(args, "Group", token.Group)
		case "cross_group_retry":
			args = append(args, "CrossGroupRetry", token.CrossGroupRetry)
		case "auto_groups":
			args = append(args, "AutoGroups", token.AutoGroups)
		}
	}
	if len(args) == 0 {
		return nil
	}
	cacheKey := fmt.Sprintf("token:%s", common.GenerateHMAC(token.Key))
	_, err := common.RDB.Eval(context.Background(), `
		if redis.call('EXISTS', KEYS[1]) == 0 then
			return 0
		end
		for i = 1, #ARGV, 2 do
			redis.call('HSET', KEYS[1], ARGV[i], ARGV[i + 1])
		end
		return 1
	`, []string{cacheKey}, args...).Result()
	return err
}

func cacheSetTokenField(key string, field string, value string) error {
	key = common.GenerateHMAC(key)
	err := common.RedisHSetField(fmt.Sprintf("token:%s", key), field, value)
	if err != nil {
		return err
	}
	return nil
}

// CacheGetTokenByKey 从缓存中获取 token，如果缓存中不存在，则从数据库中获取
func cacheGetTokenByKey(key string) (*Token, error) {
	hmacKey := common.GenerateHMAC(key)
	if !common.RedisEnabled {
		return nil, fmt.Errorf("redis is not enabled")
	}
	var token Token
	err := common.RedisHGetObj(fmt.Sprintf("token:%s", hmacKey), &token)
	if err != nil {
		return nil, err
	}
	token.Key = key
	return &token, nil
}
