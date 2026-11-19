package constant

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPath2RelayMode(t *testing.T) {
	tests := []struct {
		path string
		want int
	}{
		{path: "/v1/alpha/search", want: RelayModeAlphaSearch},
		{path: "/v1/alpha/search?foo=1", want: RelayModeAlphaSearch},
		{path: "/v1/tools/search", want: RelayModeToolsSearch},
		{path: "/v1/tools/fetch", want: RelayModeToolsFetch},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			assert.Equal(t, tt.want, Path2RelayMode(tt.path))
		})
	}
}

func TestPath2RelayModeRecognizesOfficialVideoTaskRoutes(t *testing.T) {
	tests := []struct {
		name string
		path string
		want int
	}{
		{name: "submit", path: "/api/v3/contents/generations/tasks", want: RelayModeVideoSubmit},
		{name: "submit trailing slash", path: "/api/v3/contents/generations/tasks/", want: RelayModeVideoSubmit},
		{name: "fetch", path: "/api/v3/contents/generations/tasks/task_123", want: RelayModeVideoFetchByID},
		{name: "ark submit", path: "/ark/api/v3/contents/generations/tasks", want: RelayModeVideoSubmit},
		{name: "ark submit trailing slash", path: "/ark/api/v3/contents/generations/tasks/", want: RelayModeVideoSubmit},
		{name: "ark fetch", path: "/ark/api/v3/contents/generations/tasks/cgt-20260730175939-nbf6p", want: RelayModeVideoFetchByID},
		{name: "minimax submit", path: "/v2/video_generation", want: RelayModeVideoSubmit},
		{name: "minimax submit trailing slash", path: "/v2/video_generation/", want: RelayModeVideoSubmit},
		{name: "minimax query is not submit", path: "/v2/query/video_generation/task-1", want: RelayModeUnknown},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Path2RelayMode(tt.path))
		})
	}
}
