package eclouddance

import (
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseCredentialsRequiresExactlyThreeNonEmptyParts(t *testing.T) {
	credentials, err := ParseCredentials(" video-key | access-key | secret-key ")
	require.NoError(t, err)
	assert.Equal(t, "video-key", credentials.VideoAPIKey)
	assert.Equal(t, "access-key", credentials.MaterialAccessKey)
	assert.Equal(t, "secret-key", credentials.MaterialSecretKey)
	credentials, err = ParseCredentials("video-key|access-key|secret-key==")
	require.NoError(t, err)
	assert.Equal(t, "secret-key==", credentials.MaterialSecretKey)

	for _, value := range []string{
		"video-key|access-key",
		"video-key|access-key|",
		"video-key|access-key|secret-key|extra",
		"video-key|access-key|secret-key\n",
	} {
		_, err := ParseCredentials(value)
		assert.Error(t, err, value)
	}
}

func TestNormalizeHTTPSURLsPreserveVideoPathAndRejectMaterialPath(t *testing.T) {
	baseURL, err := NormalizeHTTPSBaseURL(" https://video.example.com/api/v3/ ")
	require.NoError(t, err)
	assert.Equal(t, "https://video.example.com/api/v3", baseURL)

	origin, err := NormalizeHTTPSOrigin("https://material.example.com/")
	require.NoError(t, err)
	assert.Equal(t, "https://material.example.com", origin)

	_, err = NormalizeHTTPSOrigin("https://material.example.com/prefix")
	assert.ErrorContains(t, err, "without a path")
	for _, value := range []string{
		"http://material.example.com",
		"https://user:pass@material.example.com",
		"https://material.example.com?token=secret",
		"https://material.example.com#fragment",
	} {
		_, err := NormalizeHTTPSBaseURL(value)
		assert.Error(t, err, value)
	}
}

func TestSignMaterialURLMatchesVerifiedSignatureVector(t *testing.T) {
	now, err := time.Parse(time.RFC3339, "2026-07-29T12:34:56+08:00")
	require.NoError(t, err)

	signedURL, err := SignMaterialURL(
		"POST",
		"https://material.example.com",
		"/api/openapi-maas/exp/aicc/v2/asset",
		"access",
		"secret",
		now,
		[]byte{0x00, 0x01, 0x02, 0x03},
	)
	require.NoError(t, err)
	parsed, err := url.Parse(signedURL)
	require.NoError(t, err)

	assert.Equal(t, "/api/openapi-maas/exp/aicc/v2/asset", parsed.Path)
	assert.Equal(t, "2026-07-29T12:34:56Z", parsed.Query().Get("Timestamp"))
	assert.Equal(t, "00010203", parsed.Query().Get("SignatureNonce"))
	assert.Equal(t, "895aa59e37700ff31f640a4806eb9eacc79b30e1b5c929e6df0e01a1208e853c", parsed.Query().Get("Signature"))
}
