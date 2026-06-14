package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

func TestExtractSeedanceAssetUrls(t *testing.T) {
	body := []byte(`{
		"status": "completed",
		"task_id": "task-1",
		"result": {
			"items": [
				{"asset_url": "Asset://asset-a"},
				{"asset_url": "Asset://asset-b"},
				{"asset_url": "Asset://asset-a"}
			]
		}
	}`)

	require.Equal(t, []string{"Asset://asset-a", "Asset://asset-b"}, ExtractSeedanceAssetUrls(body))
	require.Equal(t, "task-1", SeedanceAssetTaskID(body))
	require.Equal(t, "completed", SeedanceAssetStatus(body))
	require.Zero(t, SeedanceAssetCode(body))
}

func TestSeedanceAssetClientUploadSync(t *testing.T) {
	var gotPath string
	var gotToken string
	var gotTrackID string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotToken = r.Header.Get("X-Access-Token")
		gotTrackID = r.Header.Get("X-Track-Id")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","result":{"items":[{"asset_url":"Asset://asset-test"}]}}`))
	}))
	defer server.Close()

	client := &SeedanceAssetClient{
		BaseURL:     server.URL,
		AccessToken: "asset-token",
		HTTPClient:  server.Client(),
		Timeout:     5 * time.Second,
	}

	resp, err := client.UploadSync(context.Background(), dto.SeedanceAssetRequest{
		Images:    []string{"https://example.com/a.jpg"},
		AssetType: "Image",
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.HTTPStatus)
	require.Equal(t, "/api/asset/upload/sync", gotPath)
	require.Equal(t, "asset-token", gotToken)
	require.Len(t, gotTrackID, 32)
	require.Equal(t, []string{"Asset://asset-test"}, ExtractSeedanceAssetUrls(resp.Body))
}

func TestNewSeedanceAssetClientFromEnv(t *testing.T) {
	t.Setenv("SEEDANCE_ASSET_ACCESS_TOKEN", "env-token")
	t.Setenv("SEEDANCE_ASSET_BASE_URL", "https://asset.example.com/")
	t.Setenv("SEEDANCE_ASSET_TIMEOUT_SECONDS", "7")
	defer os.Unsetenv("ZLHUB_ASSET_AUTH")
	defer os.Unsetenv("ZLHUB_ASSET_TOKEN")

	client, err := NewSeedanceAssetClientFromEnv()
	require.NoError(t, err)
	require.Equal(t, "env-token", client.AccessToken)
	require.Equal(t, "https://asset.example.com", client.BaseURL)
	require.Equal(t, 7*time.Second, client.Timeout)
}
