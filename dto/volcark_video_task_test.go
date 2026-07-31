package dto

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNewVolcArkTaskFallbackErrorUsesOfficialSemantics(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		wantCode   string
		wantType   string
	}{
		{name: "bad request", statusCode: http.StatusBadRequest, wantCode: "InvalidParameter", wantType: "BadRequest"},
		{name: "unauthorized", statusCode: http.StatusUnauthorized, wantCode: "AuthenticationError", wantType: "Unauthorized"},
		{name: "forbidden", statusCode: http.StatusForbidden, wantCode: "AccessDenied", wantType: "Forbidden"},
		{name: "not found", statusCode: http.StatusNotFound, wantCode: "NotFound.Resource", wantType: "NotFound"},
		{name: "rate limited", statusCode: http.StatusTooManyRequests, wantCode: "ServerOverloaded", wantType: "TooManyRequests"},
		{name: "upstream failure", statusCode: http.StatusBadGateway, wantCode: "InternalServiceError", wantType: "InternalServerError"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := NewVolcArkTaskFallbackError(tt.statusCode)
			assert.Equal(t, tt.wantCode, response.Code)
			assert.Equal(t, tt.wantType, response.Type)
			assert.NotEmpty(t, response.Message)
		})
	}
}
