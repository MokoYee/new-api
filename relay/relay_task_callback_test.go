package relay

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStripVolcArkCallbackURLRemovesOnlyRootField(t *testing.T) {
	body, err := stripVolcArkCallbackURL(strings.NewReader(`{
		"callback_url":"https://client.example.com/callback",
		"model":"doubao-seedance-2-0",
		"metadata":{"callback_url":"keep-this-value"}
	}`))
	require.NoError(t, err)
	data, err := io.ReadAll(body)
	require.NoError(t, err)
	assert.NotContains(t, string(data), `"callback_url":"https://client.example.com/callback"`)
	assert.Contains(t, string(data), `"model":"doubao-seedance-2-0"`)
	assert.Contains(t, string(data), `"callback_url":"keep-this-value"`)
}
