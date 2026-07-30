package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWebCachePolicySeparatesVersionedAssetsFromEntrypoints(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name     string
		path     string
		expected string
	}{
		{
			name:     "root entrypoint must revalidate",
			path:     "/",
			expected: "no-cache, must-revalidate",
		},
		{
			name:     "spa route must revalidate",
			path:     "/console/log?tab=task",
			expected: "no-cache, must-revalidate",
		},
		{
			name:     "explicit index must revalidate",
			path:     "/index.html",
			expected: "no-cache, must-revalidate",
		},
		{
			name:     "versioned static asset is immutable",
			path:     "/static/js/index.5fe8d37d20.js",
			expected: "public, max-age=31536000, immutable",
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			engine := gin.New()
			engine.Use(Cache())
			engine.GET("/*path", func(c *gin.Context) {
				c.Status(http.StatusNoContent)
			})

			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, testCase.path, nil)
			engine.ServeHTTP(recorder, request)

			require.Equal(t, http.StatusNoContent, recorder.Code)
			assert.Equal(t, testCase.expected, recorder.Header().Get("Cache-Control"))
		})
	}
}
