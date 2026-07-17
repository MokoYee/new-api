package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVVDanceAssetResponseHidesUpstreamIdentity(t *testing.T) {
	item := vvdanceAssetToDTO(&model.VideoAsset{
		PublicAssetID:    "asset-public",
		Status:           "completed",
		UpstreamRecordID: "record-secret",
		UpstreamAssetID:  "asset-upstream-secret",
		UpstreamAssetURL: "asset://asset-upstream-secret",
	})

	require.NotNil(t, item.AssetID)
	require.NotNil(t, item.AssetURL)
	assert.Equal(t, "asset-public", item.ID)
	assert.Equal(t, "asset-public", *item.AssetID)
	assert.Equal(t, "asset://asset-public", *item.AssetURL)
	assert.NotContains(t, *item.AssetID, "upstream")
	assert.NotContains(t, *item.AssetURL, "upstream")
}
