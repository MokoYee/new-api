package limiter

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/go-redis/redis/v8"
)

const fixedWindowScript = `
local count = redis.call('INCR', KEYS[1])
if count == 1 then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
end
local ttl = redis.call('TTL', KEYS[1])
if ttl < 0 then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
  ttl = redis.call('TTL', KEYS[1])
end
if count > tonumber(ARGV[1]) then
  return {0, count, ttl}
end
return {1, count, ttl}
`

// FixedWindowTake 使用单条 Redis Lua 脚本原子完成计数、过期时间和放行判断。
// 固定窗口边界允许短时双倍突发，这是现有限流器需要保持的既有行为。
func FixedWindowTake(ctx context.Context, client *redis.Client, key string, maximum int, durationSeconds int64) (bool, int64, int64, error) {
	if client == nil {
		return false, 0, 0, errors.New("Redis client is not initialized")
	}
	if key == "" {
		return false, 0, 0, errors.New("rate limit key is empty")
	}
	if maximum <= 0 {
		return false, 0, 0, errors.New("rate limit maximum must be positive")
	}
	if durationSeconds <= 0 {
		return false, 0, 0, errors.New("rate limit duration must be positive")
	}

	values, err := client.Eval(
		ctx,
		fixedWindowScript,
		[]string{key},
		maximum,
		durationSeconds,
	).Slice()
	if err != nil {
		return false, 0, 0, err
	}
	if len(values) != 3 {
		return false, 0, 0, fmt.Errorf("unexpected Redis rate limit reply length %d", len(values))
	}

	allowedValue, err := redisInteger(values[0])
	if err != nil {
		return false, 0, 0, err
	}
	count, err := redisInteger(values[1])
	if err != nil {
		return false, 0, 0, err
	}
	ttlSeconds, err := redisInteger(values[2])
	if err != nil {
		return false, 0, 0, err
	}

	return allowedValue == 1, count, ttlSeconds, nil
}

func redisInteger(value any) (int64, error) {
	switch typed := value.(type) {
	case int64:
		return typed, nil
	case string:
		return strconv.ParseInt(typed, 10, 64)
	case []byte:
		return strconv.ParseInt(string(typed), 10, 64)
	default:
		return 0, fmt.Errorf("unexpected Redis integer reply type %T", value)
	}
}
