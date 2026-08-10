package hcatom

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeHCAtomChannelConfiguration(t *testing.T) {
	key, err := NormalizeAPIKey(" sk-test ")
	require.NoError(t, err)
	assert.Equal(t, "sk-test", key)

	baseURL, err := NormalizeHTTPSOrigin("https://atom.example.com/")
	require.NoError(t, err)
	assert.Equal(t, "https://atom.example.com", baseURL)

	for _, invalid := range []string{"http://atom.example.com", "https://user@atom.example.com", "https://atom.example.com/v3"} {
		_, err = NormalizeHTTPSOrigin(invalid)
		assert.Error(t, err)
	}
}
