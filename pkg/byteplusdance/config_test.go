package byteplusdance

import (
	"net/http"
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

func TestNormalizeBytePlusEndpoints(t *testing.T) {
	assert.Equal(t, "ap-southeast-1", DefaultMaterialRegion)

	baseURL, err := NormalizeHTTPSBaseURL(" https://ark.ap-southeast.bytepluses.com/api/v3/ ")
	require.NoError(t, err)
	assert.Equal(t, "https://ark.ap-southeast.bytepluses.com/api/v3", baseURL)

	origin, err := NormalizeHTTPSOrigin("https://ark.ap-southeast-1.byteplusapi.com/")
	require.NoError(t, err)
	assert.Equal(t, "https://ark.ap-southeast-1.byteplusapi.com", origin)

	_, err = NormalizeHTTPSOrigin("https://ark.ap-southeast-1.byteplusapi.com/api")
	assert.ErrorContains(t, err, "without a path")
	_, err = NormalizeRegion("ap-southeast-1")
	require.NoError(t, err)
	_, err = NormalizeRegion("invalid_region")
	assert.Error(t, err)
}

func TestNormalizeProjectName(t *testing.T) {
	projectName, err := NormalizeProjectName(" production ")
	require.NoError(t, err)
	assert.Equal(t, "production", projectName)

	_, err = NormalizeProjectName("")
	require.ErrorContains(t, err, "required")

	_, err = NormalizeProjectName("invalid\nproject")
	require.ErrorContains(t, err, "line breaks")
}

func TestSignMaterialRequestMatchesReferenceVector(t *testing.T) {
	target, err := url.Parse("https://ark.ap-southeast-1.byteplusapi.com/?Action=CreateAsset&Version=2024-01-01")
	require.NoError(t, err)
	body := []byte(`{"GroupId":"group-test","ProjectName":"default"}`)
	now := time.Date(2026, time.July, 31, 1, 2, 3, 0, time.UTC)

	headers, err := SignMaterialRequest(http.MethodPost, target, body, Credentials{
		MaterialAccessKey: "access-key",
		MaterialSecretKey: "secret-key",
	}, "ap-southeast-1", "ark", now)
	require.NoError(t, err)
	assert.Equal(t, "20260731T010203Z", headers.Date)
	assert.Equal(t, "df1be21bde063e7aef90dd7e7e27cf9f9d97ff6b4d9f28f94fe604c0697586da", headers.ContentSHA256)
	assert.Equal(t,
		"HMAC-SHA256 Credential=access-key/20260731/ap-southeast-1/ark/request, SignedHeaders=content-type;host;x-content-sha256;x-date, Signature=515a599b6ef92fe60b234d47d5d600bda3ac1c04f1079356ed334c2042df4404",
		headers.Authorization,
	)
}
