package controller

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
)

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
