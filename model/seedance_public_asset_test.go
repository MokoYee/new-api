package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func useSeedancePublicAssetTestDB(t *testing.T) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&VideoAsset{}, &VideoAssetBinding{}, &SeedancePublicAsset{}))
	previous := DB
	DB = db
	t.Cleanup(func() { DB = previous })
}

func TestSeedancePublicAssetVerificationLeaseAndExpiry(t *testing.T) {
	useSeedancePublicAssetTestDB(t)
	now := common.GetTimestamp()

	claimedAsset, claimed, err := ClaimSeedancePublicAssetVerification(10, VideoAssetProviderVVDance, "asset-20260903000100-public", "worker-a", now+30)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NotNil(t, claimedAsset)

	current, claimed, err := ClaimSeedancePublicAssetVerification(10, VideoAssetProviderVVDance, claimedAsset.UpstreamAssetID, "worker-b", now+30)
	require.NoError(t, err)
	assert.False(t, claimed)
	assert.Equal(t, "worker-a", current.VerificationLeaseOwner)

	completed, err := CompleteSeedancePublicAssetVerification(claimedAsset.ID, "worker-a", "group-official", now+2592000)
	require.NoError(t, err)
	require.True(t, completed)

	current, claimed, err = ClaimSeedancePublicAssetVerification(10, VideoAssetProviderVVDance, claimedAsset.UpstreamAssetID, "worker-b", now+30)
	require.NoError(t, err)
	assert.False(t, claimed)
	assert.Equal(t, SeedancePublicAssetStatusActive, current.Status)
	assert.Equal(t, now+2592000, current.ValidationExpiresAt)

	require.NoError(t, DB.Model(&SeedancePublicAsset{}).Where("id = ?", claimedAsset.ID).
		Updates(map[string]any{"validation_expires_at": now - 1, "verification_lease_until": 0}).Error)
	current, claimed, err = ClaimSeedancePublicAssetVerification(10, VideoAssetProviderVVDance, claimedAsset.UpstreamAssetID, "worker-b", now+30)
	require.NoError(t, err)
	assert.True(t, claimed)
	assert.Equal(t, SeedancePublicAssetStatusVerifying, current.Status)
	assert.Equal(t, "worker-b", current.VerificationLeaseOwner)
}

func TestKnownPrivateVideoAssetIDsCannotBecomePublic(t *testing.T) {
	useSeedancePublicAssetTestDB(t)
	primary := &VideoAsset{
		PublicAssetID: "asset-private-public-id", UserID: 1, TokenID: 2, Model: "seedance-test",
		ChannelID: 3, Provider: VideoAssetProviderVVDance, Status: VideoAssetStatusCompleted,
		UpstreamAssetID: "asset-private-upstream-id",
	}
	require.NoError(t, DB.Create(primary).Error)
	binding := &VideoAssetBinding{
		SourceAssetID: "asset-private-public-id", TargetTokenID: 4, LibraryKey: "library-private",
		MaterialLibraryID: 5, TargetChannelID: 6, Provider: VideoAssetProviderVVDance,
		UpstreamAssetID: "asset-private-binding-id", Status: VideoAssetBindingStatusActive,
	}
	require.NoError(t, DB.Create(binding).Error)

	for _, assetID := range []string{primary.PublicAssetID, primary.UpstreamAssetID, binding.UpstreamAssetID} {
		private, err := IsKnownPrivateVideoAssetID(assetID)
		require.NoError(t, err)
		assert.True(t, private, assetID)
	}
	private, err := IsKnownPrivateVideoAssetID("asset-official-unknown")
	require.NoError(t, err)
	assert.False(t, private)
}
