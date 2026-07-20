package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestGetVideoAssetEnforcesTokenOwnership(t *testing.T) {
	setupVideoAssetResolveTestDB(t)

	assets := []*model.VideoAsset{
		{
			PublicAssetID:    "asset-unified-other-token",
			UserID:           7,
			TokenID:          9,
			GroupID:          99,
			ChannelID:        10,
			Provider:         model.VideoAssetProviderVVDance,
			Status:           "completed",
			UpstreamAssetURL: "asset://upstream-unified-secret",
		},
		{
			PublicAssetID:    "asset-turbo-other-token",
			UserID:           7,
			TokenID:          9,
			ChannelID:        10,
			Provider:         model.VideoAssetProviderTurboVideo,
			Status:           "completed",
			UpstreamAssetURL: "asset://upstream-turbo-secret",
		},
		{
			PublicAssetID:    "asset-legacy-other-token",
			UserID:           7,
			TokenID:          9,
			ChannelID:        10,
			Provider:         service.VideoAssetAdapterXingyunTC,
			Status:           "completed",
			UpstreamAssetURL: "asset://upstream-legacy",
		},
	}
	for _, asset := range assets {
		require.NoError(t, model.InsertVideoAsset(asset))
	}

	tests := []struct {
		name       string
		assetID    string
		wantStatus int
	}{
		{name: "unified asset", assetID: "asset-unified-other-token", wantStatus: http.StatusNotFound},
		{name: "turbo asset", assetID: "asset-turbo-other-token", wantStatus: http.StatusNotFound},
		{name: "legacy non turbo asset", assetID: "asset-legacy-other-token", wantStatus: http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/video/assets/"+tt.assetID, nil)
			c.Params = gin.Params{{Key: "asset_id", Value: tt.assetID}}
			c.Set("id", 7)
			c.Set("token_id", 8)

			GetVideoAsset(c)

			assert.Equal(t, tt.wantStatus, recorder.Code)
			if tt.wantStatus == http.StatusOK {
				assert.Equal(t, tt.assetID, gjson.GetBytes(recorder.Body.Bytes(), "id").String())
				return
			}
			assert.Equal(t, "asset not found", gjson.GetBytes(recorder.Body.Bytes(), "error.message").String())
			assert.NotContains(t, recorder.Body.String(), "upstream-")
		})
	}
}
