package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestClaimVideoAssetCapacityResourceRejectsHotReference(t *testing.T) {
	resetVideoAssetRepairTestTable(t)
	require.NoError(t, DB.AutoMigrate(&VideoAssetBinding{}))
	asset := &VideoAsset{
		PublicAssetID: "asset-capacity-candidate", UserID: 1, TokenID: 1, ChannelID: 10,
		Provider: VideoAssetProviderBytePlusDance, Status: VideoAssetStatusCompleted,
		UpstreamAssetID: "asset-upstream", UpstreamAssetURL: "asset://asset-upstream", LastUsedAt: 1,
	}
	require.NoError(t, DB.Create(asset).Error)
	binding := &VideoAssetBinding{
		SourceAssetID: asset.PublicAssetID, TargetTokenID: 2, LibraryKey: "capacity-library",
		MaterialLibraryID: 1, TargetChannelID: asset.ChannelID, Provider: asset.Provider,
		UpstreamAssetID: asset.UpstreamAssetID, Status: VideoAssetBindingStatusActive,
		LastUsedAt: common.GetTimestamp(),
	}
	require.NoError(t, InsertVideoAssetBinding(binding))

	_, claimed, err := ClaimVideoAssetCapacityResource(
		t.Context(), binding.LibraryKey, []int{asset.ChannelID}, asset.Provider,
		asset.UpstreamAssetID, common.GetTimestamp()-120,
	)
	require.NoError(t, err)
	assert.False(t, claimed)
	var current VideoAsset
	require.NoError(t, DB.First(&current, asset.ID).Error)
	assert.Equal(t, VideoAssetStatusCompleted, current.Status)
	var currentBinding VideoAssetBinding
	require.NoError(t, DB.First(&currentBinding, binding.ID).Error)
	assert.Equal(t, VideoAssetBindingStatusActive, currentBinding.Status)
}

func TestCapacityResourceReclaimsAllColdReferences(t *testing.T) {
	resetVideoAssetRepairTestTable(t)
	require.NoError(t, DB.AutoMigrate(&VideoAssetBinding{}))
	require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&VideoAssetBinding{}).Error)
	t.Cleanup(func() {
		require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&VideoAssetBinding{}).Error)
	})

	const (
		channelID = 101
		library   = "capacity-multi-reference-library"
		upstream  = "asset-shared-upstream"
	)
	primaries := []*VideoAsset{
		{
			PublicAssetID: "asset-primary-shared-a", UserID: 1, TokenID: 1, ChannelID: channelID,
			Provider: VideoAssetProviderBytePlusDance, Status: VideoAssetStatusCompleted,
			UpstreamAssetID: upstream, UpstreamAssetURL: VideoAssetURLPrefix + upstream, CreatedAt: 1, LastUsedAt: 1,
		},
		{
			PublicAssetID: "asset-primary-shared-b", UserID: 2, TokenID: 2, ChannelID: channelID,
			Provider: VideoAssetProviderBytePlusDance, Status: VideoAssetStatusCompleted,
			UpstreamAssetID: upstream, UpstreamAssetURL: VideoAssetURLPrefix + upstream, CreatedAt: 2, LastUsedAt: 2,
		},
	}
	for _, primary := range primaries {
		require.NoError(t, DB.Create(primary).Error)
	}
	cacheBinding := &VideoAssetBinding{
		SourceAssetID: "asset-cache-shared", TargetTokenID: 2, LibraryKey: library,
		MaterialLibraryID: 1, TargetChannelID: channelID, Provider: VideoAssetProviderBytePlusDance,
		UpstreamAssetID: upstream, UpstreamAssetURL: VideoAssetURLPrefix + upstream,
		Status: VideoAssetBindingStatusActive, LastUsedAt: 1,
	}
	require.NoError(t, InsertVideoAssetBinding(cacheBinding))

	protectedAfter := common.GetTimestamp() - 120
	_, found, err := FindOldestEvictableVideoAssetBinding(
		t.Context(), library, []int{channelID}, VideoAssetProviderBytePlusDance, protectedAfter,
	)
	require.NoError(t, err)
	require.True(t, found)

	claim, claimed, err := ClaimVideoAssetCapacityResource(
		t.Context(), library, []int{channelID}, VideoAssetProviderBytePlusDance, upstream, protectedAfter,
	)
	require.NoError(t, err)
	require.True(t, claimed)
	assert.Len(t, claim.PrimaryAssetIDs, 2)
	assert.Len(t, claim.CachedBindingIDs, 1)
	require.NoError(t, CompleteVideoAssetCapacityResource(claim))

	var storedPrimaries []VideoAsset
	require.NoError(t, DB.Where("id IN ?", claim.PrimaryAssetIDs).Find(&storedPrimaries).Error)
	for _, primary := range storedPrimaries {
		assert.Equal(t, VideoAssetStatusStale, primary.Status)
	}
	var storedBinding VideoAssetBinding
	require.NoError(t, DB.First(&storedBinding, cacheBinding.ID).Error)
	assert.Equal(t, VideoAssetBindingStatusStale, storedBinding.Status)
	assert.Empty(t, storedBinding.UpstreamAssetID)
}

func TestCapacityResourceUnknownDeleteBlocksAutomaticRetry(t *testing.T) {
	resetVideoAssetRepairTestTable(t)
	require.NoError(t, DB.AutoMigrate(&VideoAssetBinding{}))
	require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&VideoAssetBinding{}).Error)

	const (
		channelID = 102
		library   = "capacity-unknown-library"
		upstream  = "asset-unknown-upstream"
	)
	asset := &VideoAsset{
		PublicAssetID: "asset-capacity-unknown", UserID: 1, TokenID: 1, ChannelID: channelID,
		Provider: VideoAssetProviderBytePlusDance, Status: VideoAssetStatusCompleted,
		UpstreamAssetID: upstream, UpstreamAssetURL: VideoAssetURLPrefix + upstream, LastUsedAt: 1,
	}
	require.NoError(t, DB.Create(asset).Error)
	binding := &VideoAssetBinding{
		SourceAssetID: asset.PublicAssetID, TargetTokenID: 2, LibraryKey: library,
		MaterialLibraryID: 1, TargetChannelID: channelID, Provider: asset.Provider,
		UpstreamAssetID: upstream, UpstreamAssetURL: VideoAssetURLPrefix + upstream,
		Status: VideoAssetBindingStatusActive, LastUsedAt: 1,
	}
	require.NoError(t, InsertVideoAssetBinding(binding))
	protectedAfter := common.GetTimestamp() - 120
	claim, claimed, err := ClaimVideoAssetCapacityResource(
		t.Context(), library, []int{channelID}, asset.Provider, upstream, protectedAfter,
	)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, RestoreVideoAssetCapacityResource(claim, "upstream outcome unknown", true))

	var storedAsset VideoAsset
	require.NoError(t, DB.First(&storedAsset, asset.ID).Error)
	assert.Equal(t, VideoAssetStatusDeleting, storedAsset.Status)
	var storedBinding VideoAssetBinding
	require.NoError(t, DB.First(&storedBinding, binding.ID).Error)
	assert.Equal(t, VideoAssetBindingStatusUnknown, storedBinding.Status)

	_, claimed, err = ClaimVideoAssetCapacityResource(
		t.Context(), library, []int{channelID}, asset.Provider, upstream, protectedAfter,
	)
	require.NoError(t, err)
	assert.False(t, claimed)
}

func TestCapacityCandidatesDoNotCrossChannelLibraryVersions(t *testing.T) {
	resetVideoAssetRepairTestTable(t)
	require.NoError(t, DB.AutoMigrate(&VideoAssetBinding{}))
	require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&VideoAssetBinding{}).Error)

	const (
		channelID      = 103
		currentLibrary = "capacity-current-library"
		oldLibrary     = "capacity-old-library"
	)
	asset := &VideoAsset{
		PublicAssetID: "asset-old-library", UserID: 1, TokenID: 1, ChannelID: channelID,
		Provider: VideoAssetProviderBytePlusDance, Status: VideoAssetStatusCompleted,
		MaterialLibraryKey: oldLibrary, UpstreamAssetID: "asset-old-library-upstream",
		UpstreamAssetURL: "asset://asset-old-library-upstream", LastUsedAt: 1,
	}
	require.NoError(t, DB.Create(asset).Error)
	require.NoError(t, InsertVideoAssetBinding(&VideoAssetBinding{
		SourceAssetID: asset.PublicAssetID, TargetTokenID: asset.TokenID, LibraryKey: oldLibrary,
		MaterialLibraryID: 1, TargetChannelID: channelID, Provider: asset.Provider,
		UpstreamAssetID: asset.UpstreamAssetID, Status: VideoAssetBindingStatusActive, LastUsedAt: 1,
	}))
	protectedAfter := common.GetTimestamp() - 120

	_, found, err := FindOldestEvictableVideoAssetForChannels(
		t.Context(), currentLibrary, []int{channelID}, asset.Provider, protectedAfter,
	)
	require.NoError(t, err)
	assert.False(t, found)
	_, found, err = FindOldestEvictableVideoAssetBinding(
		t.Context(), currentLibrary, []int{channelID}, asset.Provider, protectedAfter,
	)
	require.NoError(t, err)
	assert.False(t, found)
}

func TestTouchVideoAssetRejectsCapacityClaim(t *testing.T) {
	resetVideoAssetRepairTestTable(t)
	asset := &VideoAsset{
		PublicAssetID: "asset-capacity-claimed", UserID: 1, TokenID: 1, ChannelID: 104,
		Provider: VideoAssetProviderBytePlusDance, Status: VideoAssetStatusDeleting,
		UpstreamAssetID: "asset-capacity-claimed-upstream",
	}
	require.NoError(t, DB.Create(asset).Error)

	assert.ErrorIs(t, TouchVideoAsset(asset.ID), ErrVideoAssetNotReady)
	assert.ErrorIs(t, TouchVideoAssets([]int{asset.ID, asset.ID}), ErrVideoAssetNotReady)
}
