package middleware

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// TripoSubmissionGuard 在 Token 作用域内保留可选幂等键，成功重发返回同一公开任务。
// 未受理或结果不明的占位不自动清除，调用方应检查原任务或使用新的业务请求键。
func TripoSubmissionGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		key := c.GetHeader("Idempotency-Key")
		if key == "" {
			c.Next()
			return
		}
		if len(key) > 128 || strings.TrimSpace(key) != key || strings.ContainsAny(key, "\r\n\t") {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"code": 400, "message": "invalid Idempotency-Key"})
			return
		}
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"code": 400, "message": "invalid request body"})
			return
		}
		body, err := storage.Bytes()
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"code": 400, "message": "invalid request body"})
			return
		}
		identity := fmt.Sprintf("%d:%d:%s", c.GetInt("id"), c.GetInt("token_id"), key)
		digest := sha256.Sum224([]byte(identity))
		fingerprint := fmt.Sprintf("%x", sha256.Sum256(append([]byte(c.Request.URL.Path+"\n"), body...)))
		reservation, fresh, err := model.ReserveTaskSubmission(c.Request.Context(), fmt.Sprintf("tripo:%x", digest), fingerprint, model.GenerateTaskID())
		if err != nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"code": 503, "message": "task reservation unavailable"})
			return
		}
		if fresh {
			c.Set("task_submission_id", reservation.LockedBy)
			c.Next()
			return
		}
		if reservation.TaskID != fingerprint {
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{"code": 409, "message": "Idempotency-Key was used with a different request"})
			return
		}
		task, exists, err := model.GetByTaskId(c.GetInt("id"), reservation.LockedBy)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"code": 503, "message": "task lookup unavailable"})
			return
		}
		if !exists || task.PrivateData.TokenId != c.GetInt("token_id") || task.Platform != constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeTripo)) {
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{"code": 409, "message": "task submission is pending or its outcome is unknown"})
			return
		}
		c.AbortWithStatusJSON(http.StatusOK, gin.H{"code": 0, "data": gin.H{"task_id": task.TaskID}})
	}
}
