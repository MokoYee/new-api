package middleware

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// SystemPerformanceCheck 检查系统性能中间件
func SystemPerformanceCheck() gin.HandlerFunc {
	return systemPerformanceCheck(common.GetSystemStatus)
}

func systemPerformanceCheck(getStatus func() common.SystemStatus) gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		// 任务详情读取本地结果，过载时仍需让客户端取回已完成任务；后续鉴权照常执行。
		if c.Request.Method == http.MethodGet && constant.IsVolcArkVideoTaskDetailPath(path) {
			c.Next()
			return
		}
		if err := checkSystemPerformance(common.GetPerformanceMonitorConfig(), getStatus()); err != nil {
			// Ark 会对客户端隐藏内部错误，先记录同一资源快照的拒绝原因，且不记录查询参数。
			logger.LogWarn(c, "system_resource_overloaded method=%q path=%q code=%q status_code=%d reason=%q",
				c.Request.Method, path, err.GetErrorCode(), err.StatusCode, err.Error())
			if strings.HasPrefix(path, "/v1/messages") {
				c.JSON(err.StatusCode, gin.H{
					"error": err.ToClaudeError(),
				})
			} else {
				c.JSON(err.StatusCode, gin.H{
					"error": err.ToOpenAIError(),
				})
			}
			c.Abort()
			return
		}
		c.Next()
	}
}

// checkSystemPerformance 检查系统性能是否超过阈值
func checkSystemPerformance(config common.PerformanceMonitorConfig, status common.SystemStatus) *types.NewAPIError {
	if !config.Enabled {
		return nil
	}

	// 检查 CPU
	if config.CPUThreshold > 0 && int(status.CPUUsage) > config.CPUThreshold {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("system cpu overloaded (current: %.1f%%, threshold: %d%%)", status.CPUUsage, config.CPUThreshold),
			"system_cpu_overloaded", http.StatusServiceUnavailable)
	}

	// 检查内存
	if config.MemoryThreshold > 0 && int(status.MemoryUsage) > config.MemoryThreshold {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("system memory overloaded (current: %.1f%%, threshold: %d%%)", status.MemoryUsage, config.MemoryThreshold),
			"system_memory_overloaded", http.StatusServiceUnavailable)
	}

	// 检查磁盘
	if config.DiskThreshold > 0 && int(status.DiskUsage) > config.DiskThreshold {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("system disk overloaded (current: %.1f%%, threshold: %d%%)", status.DiskUsage, config.DiskThreshold),
			"system_disk_overloaded", http.StatusServiceUnavailable)
	}

	return nil
}
