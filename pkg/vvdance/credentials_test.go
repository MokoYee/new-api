package vvdance

import (
	"testing"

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

func TestSignUsesFinalBodyBytes(t *testing.T) {
	signature := Sign("secret", "post", "/api/open/v1/local-assets", "1784170000000", []byte(`{"kind":"image"}`))
	assert.Equal(t, "237a98aab365b0753bea8c674f429a87ad0d551e09846fdb3c70e9f2c49b0a3c", signature)
}
