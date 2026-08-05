package vvdance

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseCredentials(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		want    Credentials
		wantErr bool
	}{
		{name: "valid", value: " api-key | api-secret ", want: Credentials{APIKey: "api-key", APISecret: "api-secret"}},
		{name: "missing separator", value: "api-key", wantErr: true},
		{name: "empty key", value: "|api-secret", wantErr: true},
		{name: "empty secret", value: "api-key|", wantErr: true},
		{name: "multiple pairs", value: "api-key|api-secret|extra", wantErr: true},
		{name: "newline", value: "api-key|api-secret\nother", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseCredentials(tt.value)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestSignMaterialRequestMatchesVVDanceArkReferenceVector(t *testing.T) {
	target, err := url.Parse("https://vvdance.yongmuai.com/?Action=CreateAsset&Version=2024-01-01")
	require.NoError(t, err)
	body := []byte(`{"GroupId":"group-test","ProjectName":"default"}`)
	now := time.Date(2026, time.August, 5, 8, 31, 46, 0, time.UTC)

	headers, err := SignMaterialRequest(http.MethodPost, target, body, Credentials{
		APIKey: "access-key", APISecret: "secret-key",
	}, "cn-beijing", "ark", now)

	require.NoError(t, err)
	assert.Equal(t, "20260805T083146Z", headers.Date)
	assert.Equal(t, "df1be21bde063e7aef90dd7e7e27cf9f9d97ff6b4d9f28f94fe604c0697586da", headers.ContentSHA256)
	assert.Equal(t,
		"HMAC-SHA256 Credential=access-key/20260805/cn-beijing/ark/request, SignedHeaders=content-type;host;x-content-sha256;x-date, Signature=c04c85ade370e76ba44c3d5740cc3062b29b014b1d78db30838324643d293589",
		headers.Authorization,
	)
}
