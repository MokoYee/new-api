package service

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/common/limiter"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const unifiedVideoMaterialCreateRateLimitWindowSeconds int64 = 60

var unifiedVideoMaterialCreateMemoryLimiter common.InMemoryRateLimiter

func checkUnifiedVideoMaterialCreateRateLimit(c *gin.Context) *UnifiedVideoMaterialError {
	maximum := common.GetContextKeyInt(c, constant.ContextKeyVideoMaterialRPM)
	if maximum == 0 {
		return nil
	}
	if maximum < 0 || maximum > model.MaxVideoMaterialRPM {
		return newUnifiedVideoMaterialError(
			"InternalError",
			"The asset rate limit configuration is invalid. Please try again later.",
			http.StatusServiceUnavailable,
			fmt.Errorf("invalid video material RPM %d for user %d", maximum, c.GetInt("id")),
		)
	}

	userID := c.GetInt("id")
	if userID <= 0 {
		return newUnifiedVideoMaterialError(
			"InternalError",
			"The asset rate limit could not be checked. Please try again later.",
			http.StatusServiceUnavailable,
			fmt.Errorf("missing authenticated user for video material rate limit"),
		)
	}

	key := fmt.Sprintf("rateLimit:v2:user:video-material-create:%d", userID)
	retryAfter := unifiedVideoMaterialCreateRateLimitWindowSeconds
	allowed := false
	if common.RedisEnabled {
		requestContext := context.Background()
		if c.Request != nil {
			requestContext = c.Request.Context()
		}
		var err error
		allowed, _, retryAfter, err = limiter.FixedWindowTake(
			requestContext,
			common.RDB,
			key,
			maximum,
			unifiedVideoMaterialCreateRateLimitWindowSeconds,
		)
		if err != nil {
			return newUnifiedVideoMaterialError(
				"InternalError",
				"The asset rate limit could not be checked. Please try again later.",
				http.StatusServiceUnavailable,
				fmt.Errorf("check video material rate limit for user %d: %w", userID, err),
			)
		}
	} else {
		unifiedVideoMaterialCreateMemoryLimiter.Init(time.Minute)
		allowed = unifiedVideoMaterialCreateMemoryLimiter.Request(
			key,
			maximum,
			unifiedVideoMaterialCreateRateLimitWindowSeconds,
		)
	}

	if allowed {
		return nil
	}
	if retryAfter <= 0 {
		retryAfter = unifiedVideoMaterialCreateRateLimitWindowSeconds
	}
	c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
	return newUnifiedVideoMaterialError(
		"QuotaWriteQPMExceeded",
		"Create asset rate limit exceeded, please retry later.",
		http.StatusTooManyRequests,
		nil,
	)
}
