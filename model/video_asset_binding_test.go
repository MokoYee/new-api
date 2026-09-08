package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestVideoAssetBindingUsesScopedLeaseAndPreservesCandidate(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&VideoAssetBinding{}))
	require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&VideoAssetBinding{}).Error)
	t.Cleanup(func() {
		_ = DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&VideoAssetBinding{}).Error
	})

	binding := &VideoAssetBinding{
		SourceAssetID:   "asset-source",
		TargetTokenID:   902,
		LibraryKey:      "library-b",
		TargetChannelID: 102,
		Provider:        VideoAssetProviderSeedanceBearer,
	}
	require.NoError(t, InsertVideoAssetBinding(binding))

	now := time.Now().Unix()
	claimed, ok, err := ClaimVideoAssetBinding(binding.ID, 102, VideoAssetProviderSeedanceBearer, "owner-a", now+30)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, VideoAssetBindingStatusCreating, claimed.Status)
	started, err := MarkVideoAssetBindingCreateStarted(binding.ID, "owner-a")
	require.NoError(t, err)
	require.True(t, started)

	secondClaim, ok, err := ClaimVideoAssetBinding(binding.ID, 102, VideoAssetProviderSeedanceBearer, "owner-b", now+31)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Nil(t, secondClaim)

	saved, err := SaveVideoAssetBindingCandidate(binding.ID, "owner-a", "group-target", "asset-target", "asset://asset-target", "{}", "", "", now+5)
	require.NoError(t, err)
	require.True(t, saved)

	completed, err := CompleteVideoAssetBinding(binding.ID, "owner-a", "group-target", "asset-target", "asset://asset-target", `{"status":"Active"}`, "", "")
	require.NoError(t, err)
	require.True(t, completed)
	loaded, found, err := GetVideoAssetBinding("asset-source", 902, "library-b")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, VideoAssetBindingStatusActive, loaded.Status)
	assert.Equal(t, "asset-target", loaded.UpstreamAssetID)
	assert.Zero(t, loaded.BindingLeaseUntil)
	assert.NotZero(t, loaded.LastVerifiedAt)

	updated, err := UpdateVideoAssetBindingVerification(
		loaded.ID, 103, VideoAssetProviderSeedanceBearer, "asset-target", "group-target", "asset-target",
		"asset://asset-target", VideoAssetBindingStatusActive, `{"status":"Active"}`, "", "", 0,
	)
	require.NoError(t, err)
	require.True(t, updated)

	marked, err := MarkVideoAssetBindingStale(loaded.ID, "asset-target", "NotFound", "asset missing")
	require.NoError(t, err)
	require.True(t, marked)
	stale, found, err := GetVideoAssetBinding("asset-source", 902, "library-b")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, VideoAssetBindingStatusStale, stale.Status)

	unknownBinding := &VideoAssetBinding{
		SourceAssetID:   "asset-source-unknown",
		TargetTokenID:   903,
		LibraryKey:      "library-b",
		TargetChannelID: 102,
		Provider:        VideoAssetProviderSeedanceBearer,
	}
	require.NoError(t, InsertVideoAssetBinding(unknownBinding))
	claimed, ok, err = ClaimVideoAssetBinding(unknownBinding.ID, 102, VideoAssetProviderSeedanceBearer, "owner-c", now+30)
	require.NoError(t, err)
	require.True(t, ok)
	started, err = MarkVideoAssetBindingCreateStarted(unknownBinding.ID, "owner-c")
	require.NoError(t, err)
	require.True(t, started)
	require.NoError(t, DB.Model(&VideoAssetBinding{}).Where("id = ?", unknownBinding.ID).Update("binding_lease_until", now-1).Error)
	_, ok, err = ClaimVideoAssetBinding(unknownBinding.ID, 102, VideoAssetProviderSeedanceBearer, "owner-d", now+31)
	require.NoError(t, err)
	assert.False(t, ok)
	unknown, found, err := GetVideoAssetBinding("asset-source-unknown", 903, "library-b")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, VideoAssetBindingStatusUnknown, unknown.Status)
}
