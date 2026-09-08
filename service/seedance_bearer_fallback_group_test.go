package service

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnifiedSeedanceBearerUngroupedAssetsReuseTokenScopedFallbackGroup(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const tokenID = 1806
	var groupCalls atomic.Int32
	var assetCalls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			groupCalls.Add(1)
			assert.JSONEq(t, `{"Name":"material","GroupType":"AIGC","ProjectName":"default"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"group-shared-fallback"}}`)
		case "CreateAsset":
			call := assetCalls.Add(1)
			assert.Contains(t, string(body), `"GroupId":"group-shared-fallback"`)
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, fmt.Sprintf(`{"ResponseMetadata":{},"Result":{"Id":"asset-upstream-%d"}}`, call))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useSeedanceBearerMaterialTestClient(t, server)
	insertUnifiedSeedanceBearerChannel(t, 186, server.URL, "default")

	for index := 1; index <= 2; index++ {
		ctx := newUnifiedVideoMaterialTestContext(t, tokenID, "default")
		record, materialErr := CreateUnifiedVideoAsset(ctx, dto.VolcArkCreateAssetRequest{
			Name:      fmt.Sprintf("reference-%d", index),
			URL:       fmt.Sprintf("https://cdn.example.com/reference-%d.png", index),
			AssetType: "Image",
		})
		require.Nil(t, materialErr)
		require.NotNil(t, record)
		assert.Zero(t, record.Asset.GroupID)
		assert.Equal(t, "group-shared-fallback", record.Asset.UpstreamRecordID)
		assert.Equal(t, model.VideoAssetProviderSeedanceBearer, record.Asset.Provider)
	}

	assert.EqualValues(t, 1, groupCalls.Load())
	assert.EqualValues(t, 2, assetCalls.Load())
	var fallbackCount int64
	require.NoError(t, model.DB.Model(&model.VideoAssetFallbackGroup{}).
		Where("token_id = ? and provider = ?", tokenID, model.VideoAssetProviderSeedanceBearer).
		Count(&fallbackCount).Error)
	assert.Equal(t, int64(1), fallbackCount)
}
