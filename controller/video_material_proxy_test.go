package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestRetiredTurboVideoMaterialEndpointReturnsGone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v1/assets", nil)

	RetiredTurboVideoMaterialEndpoint(ctx)

	assert.Equal(t, http.StatusGone, recorder.Code)
	assert.JSONEq(t, `{
		"error": {
			"type": "deprecated_endpoint",
			"message": "This endpoint has been retired. Use the unified video material API."
		}
	}`, recorder.Body.String())
}

func TestVideoMaterialPublicStatusNormalizesSuccessfulResponses(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		want       int
	}{
		{name: "ok", statusCode: http.StatusOK, want: http.StatusOK},
		{name: "created", statusCode: http.StatusCreated, want: http.StatusOK},
		{name: "accepted", statusCode: http.StatusAccepted, want: http.StatusOK},
		{name: "no content", statusCode: http.StatusNoContent, want: http.StatusOK},
		{name: "bad request", statusCode: http.StatusBadRequest, want: http.StatusBadRequest},
		{name: "upstream unavailable", statusCode: http.StatusServiceUnavailable, want: http.StatusServiceUnavailable},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, videoMaterialPublicStatus(test.statusCode))
		})
	}
}
