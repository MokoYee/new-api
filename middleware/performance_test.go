package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestSystemPerformanceCheckOverloadPolicy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	originalConfig := common.GetPerformanceMonitorConfig()
	t.Cleanup(func() { common.SetPerformanceMonitorConfig(originalConfig) })
	memoryOverload := common.SystemStatus{MemoryUsage: 97.3}

	tests := []struct {
		name       string
		method     string
		path       string
		status     common.SystemStatus
		disabled   bool
		wantCode   string
		wantReason string
	}{
		{name: "Ark task query", method: http.MethodGet, path: constant.VolcArkVideoTaskPath + "/task-1", status: memoryOverload},
		{name: "Ark creation", method: http.MethodPost, path: constant.VolcArkVideoTaskPath, status: memoryOverload,
			wantCode: "system_memory_overloaded", wantReason: "system memory overloaded (current: 97.3%, threshold: 90%)"},
		{name: "Ark deletion", method: http.MethodDelete, path: constant.VolcArkVideoTaskPath + "/task-1", status: memoryOverload,
			wantCode: "system_memory_overloaded", wantReason: "system memory overloaded (current: 97.3%, threshold: 90%)"},
		{name: "unified task query", method: http.MethodGet, path: constant.OfficialVideoTaskPath + "/task-1", status: memoryOverload,
			wantCode: "system_memory_overloaded", wantReason: "system memory overloaded (current: 97.3%, threshold: 90%)"},
		{name: "similar Ark prefix", method: http.MethodGet, path: constant.VolcArkVideoTaskPath + "-extra/task-1", status: memoryOverload,
			wantCode: "system_memory_overloaded", wantReason: "system memory overloaded (current: 97.3%, threshold: 90%)"},
		{name: "CPU overload", method: http.MethodPost, path: "/v1/chat/completions", status: common.SystemStatus{CPUUsage: 96.2},
			wantCode: "system_cpu_overloaded", wantReason: "system cpu overloaded (current: 96.2%, threshold: 90%)"},
		{name: "disk overload with Claude response", method: http.MethodPost, path: "/v1/messages", status: common.SystemStatus{DiskUsage: 98.1},
			wantCode: "system_disk_overloaded", wantReason: "system disk overloaded (current: 98.1%, threshold: 95%)"},
		{name: "disabled protection", method: http.MethodPost, path: constant.VolcArkVideoTaskPath, status: memoryOverload, disabled: true},
		{name: "normal resources", method: http.MethodPost, path: constant.VolcArkVideoTaskPath, status: common.SystemStatus{CPUUsage: 90, MemoryUsage: 90, DiskUsage: 95}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			common.SetPerformanceMonitorConfig(common.PerformanceMonitorConfig{
				Enabled: !tt.disabled, CPUThreshold: 90, MemoryThreshold: 90, DiskThreshold: 95,
			})
			logs := captureVideoProxyLogs(t)
			engine := gin.New()
			engine.Use(func(c *gin.Context) {
				c.Set(common.RequestIdKey, "req-overload")
				c.Next()
			})
			isArk := constant.IsVolcArkVideoTaskCollectionPath(tt.path) || constant.IsVolcArkVideoTaskDetailPath(tt.path)
			if isArk {
				engine.Use(VolcArkTaskContract())
			}
			// 固定资源快照，避免测试依赖宿主机负载或后台采样时机。
			engine.Use(systemPerformanceCheck(func() common.SystemStatus { return tt.status }))
			handlerCalled := false
			engine.Handle(tt.method, tt.path, func(c *gin.Context) {
				handlerCalled = true
				c.JSON(http.StatusOK, gin.H{"status": "succeeded"})
			})
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequest(tt.method, tt.path+"?access_token=private-value", nil))

			if tt.wantCode == "" {
				require.Equal(t, http.StatusOK, recorder.Code)
				assert.True(t, handlerCalled)
				assert.NotContains(t, logs.String(), "system_resource_overloaded")
				return
			}
			require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
			assert.False(t, handlerCalled)
			if isArk {
				assert.JSONEq(t, `{"error":{"code":"InternalServiceError","message":"The service encountered an internal error.","type":"InternalServerError"}}`, recorder.Body.String())
			} else {
				assert.Equal(t, tt.wantReason, gjson.Get(recorder.Body.String(), "error.message").String())
				if tt.path == "/v1/messages" {
					assert.Equal(t, "api_error", gjson.Get(recorder.Body.String(), "error.type").String())
				} else {
					assert.Equal(t, tt.wantCode, gjson.Get(recorder.Body.String(), "error.code").String())
				}
			}
			assert.Contains(t, logs.String(), "| req-overload | system_resource_overloaded ")
			assert.Contains(t, logs.String(), `method="`+tt.method+`" path="`+tt.path+`"`)
			assert.Contains(t, logs.String(), `code="`+tt.wantCode+`" status_code=503`)
			assert.Contains(t, logs.String(), `reason="`+tt.wantReason+`"`)
			assert.NotContains(t, logs.String(), "private-value")
		})
	}
}

func TestSystemPerformanceCheckArkQueryKeepsDownstreamGuards(t *testing.T) {
	gin.SetMode(gin.TestMode)
	originalConfig := common.GetPerformanceMonitorConfig()
	t.Cleanup(func() { common.SetPerformanceMonitorConfig(originalConfig) })
	common.SetPerformanceMonitorConfig(common.PerformanceMonitorConfig{Enabled: true, MemoryThreshold: 90})
	_ = captureVideoProxyLogs(t)
	engine := gin.New()
	engine.Use(VolcArkTaskContract())
	engine.Use(systemPerformanceCheck(func() common.SystemStatus { return common.SystemStatus{MemoryUsage: 97.3} }))
	guardCalled := false
	engine.Use(func(c *gin.Context) {
		guardCalled = true
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": gin.H{"message": "access denied"}})
	})
	handlerCalled := false
	engine.GET(constant.VolcArkVideoTaskPath+"/:task_id", func(c *gin.Context) {
		handlerCalled = true
		c.Status(http.StatusOK)
	})
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, constant.VolcArkVideoTaskPath+"/task-1", nil))

	require.Equal(t, http.StatusForbidden, recorder.Code)
	assert.True(t, guardCalled)
	assert.False(t, handlerCalled)
	assert.Equal(t, "access denied", gjson.Get(recorder.Body.String(), "error.message").String())
}
