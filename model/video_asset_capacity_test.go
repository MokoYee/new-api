package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaimVideoAssetCapacityEvictionRejectsChangedBinding(t *testing.T) {
	resetVideoAssetRepairTestTable(t)
	asset := &VideoAsset{
		PublicAssetID: "asset-capacity-candidate",
		UserID:        1, TokenID: 1, ChannelID: 10,
		Provider: VideoAssetProviderBytePlusDance, Status: VideoAssetStatusCompleted,
		UpstreamAssetID: "asset-upstream-old", UpstreamAssetURL: "asset://asset-upstream-old",
	}
	require.NoError(t, DB.Create(asset).Error)

	candidate, found, err := FindOldestEvictableVideoAsset(t.Context(), asset.ChannelID, asset.Provider)
	require.NoError(t, err)
	require.True(t, found)
	require.NoError(t, DB.Model(&VideoAsset{}).Where("id = ?", asset.ID).Updates(map[string]any{
		"channel_id":        11,
		"upstream_asset_id": "asset-upstream-new",
		"binding_version":   1,
	}).Error)

	claimed, err := ClaimVideoAssetCapacityEviction(candidate)
	require.NoError(t, err)
	assert.False(t, claimed)
	var current VideoAsset
	require.NoError(t, DB.First(&current, asset.ID).Error)
	assert.Equal(t, VideoAssetStatusCompleted, current.Status)
	assert.Equal(t, "asset-upstream-new", current.UpstreamAssetID)
}
