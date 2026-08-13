package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/tidwall/gjson"
)

func TestVolcArkTaskContractNormalizesMiddlewareErrors(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		body       string
		wantJSON   string
	}{
		{
			name:       "private authentication error type",
			statusCode: http.StatusUnauthorized,
			body:       `{"error":{"message":"Invalid token","type":"new_api_error","code":"invalid_token"}}`,
			wantJSON:   `{"error":{"code":"AuthenticationError","message":"Invalid token","type":"Unauthorized"}}`,
		},
		{
			name:       "internal overload error",
			statusCode: http.StatusServiceUnavailable,
			body:       `{"code":"system_memory_overloaded","message":"current memory 95.2%","data":null}`,
			wantJSON:   `{"error":{"code":"InternalServiceError","message":"The service encountered an internal error.","type":"InternalServerError"}}`,
		},
		{
			name:       "strict controller error stays unchanged",
			statusCode: http.StatusBadRequest,
			body:       `{"error":{"code":"InvalidParameter","message":"invalid image","param":"content[1]","type":"BadRequest"}}`,
			wantJSON:   `{"error":{"code":"InvalidParameter","message":"invalid image","param":"content[1]","type":"BadRequest"}}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			engine := gin.New()
			engine.Use(VolcArkTaskContract())
			engine.GET("/test", func(c *gin.Context) {
				c.Data(tt.statusCode, "application/json", []byte(tt.body))
			})
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/test", nil))

			assert.Equal(t, tt.statusCode, recorder.Code)
			assert.JSONEq(t, tt.wantJSON, recorder.Body.String())
			assert.Len(t, gjson.Parse(recorder.Body.String()).Map(), 1)
		})
	}
}

func TestVolcArkTaskContractPassesSuccessBodyUnchanged(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(VolcArkTaskContract())
	engine.GET("/test", func(c *gin.Context) {
		c.JSON(http.StatusOK, dto.VolcArkVideoTaskCreatedResponse{ID: "cgt-20260730175939-nbf6p"})
	})
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/test", nil))

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"id":"cgt-20260730175939-nbf6p"}`, recorder.Body.String())
}

func TestVolcArkTaskContractKeepsNoContentBodyEmpty(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(VolcArkTaskContract())
	engine.DELETE("/test", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodDelete, "/test", nil))

	assert.Equal(t, http.StatusNoContent, recorder.Code)
	assert.Empty(t, recorder.Body.String())
	assert.Empty(t, recorder.Header().Get("Content-Type"))
}
