package seedancebearer

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeHTTPSBaseURL(t *testing.T) {
	normalized, err := NormalizeHTTPSBaseURL(" https://video.example.com/api/v3/ ")
	require.NoError(t, err)
	assert.Equal(t, "https://video.example.com/api/v3", normalized)

	for _, value := range []string{
		"http://video.example.com/api/v3",
		"https://user:secret@video.example.com/api/v3",
		"https://video.example.com/api/v3?token=secret",
	} {
		_, err = NormalizeHTTPSBaseURL(value)
		assert.Error(t, err)
	}
}

func TestNormalizeAPIKeyRejectsStatefulMultiKeyEncoding(t *testing.T) {
	key, err := NormalizeAPIKey(" sk-seedance-test ")
	require.NoError(t, err)
	assert.Equal(t, "sk-seedance-test", key)

	for _, value := range []string{"", "sk-one|sk-two", "sk-one\nsk-two"} {
		_, err = NormalizeAPIKey(value)
		assert.Error(t, err)
	}
}

func TestNormalizeProjectNameDefaultsAndBounds(t *testing.T) {
	projectName, err := NormalizeProjectName("")
	require.NoError(t, err)
	assert.Equal(t, DefaultProjectName, projectName)

	_, err = NormalizeProjectName("project\nother")
	assert.Error(t, err)

	_, err = NormalizeProjectName(strings.Repeat("项", 256))
	assert.Error(t, err)
}

func TestNormalizeRegionDefaultsAndBounds(t *testing.T) {
	region, err := NormalizeRegion("")
	require.NoError(t, err)
	assert.Equal(t, DefaultMaterialRegion, region)

	region, err = NormalizeRegion(" AP-SOUTHEAST-1 ")
	require.NoError(t, err)
	assert.Equal(t, "ap-southeast-1", region)

	_, err = NormalizeRegion("ap_southeast_1")
	assert.Error(t, err)
}
