package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestVideoMaterialAuthDispatchNeverFallsBackFromBearer(t *testing.T) {
	nextCalled := false
	engine := gin.New()
	engine.POST("/api/v3/", VideoMaterialAuthDispatch(), func(c *gin.Context) {
		nextCalled = true
		c.Status(http.StatusNoContent)
	})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v3/?Action=ListAssets&Version=2024-01-01", strings.NewReader(`{}`))
	request.Header.Set("Authorization", "Bearer sk-invalid unexpected")
	engine.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
	assert.False(t, nextCalled, "Bearer 认证失败后不能进入签名代理")
}

func TestVideoMaterialAuthDispatchAcceptsOnlyExactSignatureScheme(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name           string
		headers        []string
		wantStatus     int
		wantNextCalled bool
	}{
		{name: "signature", headers: []string{"HMAC-SHA256 Credential=ak/test, SignedHeaders=host, Signature=abc"}, wantStatus: http.StatusNoContent, wantNextCalled: true},
		{name: "unknown", headers: []string{"Basic abc"}, wantStatus: http.StatusUnauthorized},
		{name: "malformed bearer", headers: []string{"Bearer"}, wantStatus: http.StatusUnauthorized},
		{name: "duplicate", headers: []string{"HMAC-SHA256 Credential=a", "HMAC-SHA256 Credential=b"}, wantStatus: http.StatusUnauthorized},
		{name: "missing", wantStatus: http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nextCalled := false
			engine := gin.New()
			engine.POST("/api/v3/", VideoMaterialAuthDispatch(), func(c *gin.Context) {
				nextCalled = true
				c.Status(http.StatusNoContent)
			})
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/api/v3/", nil)
			for _, header := range tt.headers {
				request.Header.Add("Authorization", header)
			}
			engine.ServeHTTP(recorder, request)

			assert.Equal(t, tt.wantStatus, recorder.Code)
			assert.Equal(t, tt.wantNextCalled, nextCalled)
		})
	}
}
