package constant

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPath2RelayModeRecognizesOfficialVideoTaskRoutes(t *testing.T) {
	tests := []struct {
		name string
		path string
		want int
	}{
		{name: "submit", path: "/api/v3/contents/generations/tasks", want: RelayModeVideoSubmit},
		{name: "submit trailing slash", path: "/api/v3/contents/generations/tasks/", want: RelayModeVideoSubmit},
		{name: "fetch", path: "/api/v3/contents/generations/tasks/task_123", want: RelayModeVideoFetchByID},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Path2RelayMode(tt.path))
		})
	}
}
