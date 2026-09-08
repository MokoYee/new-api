package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestVideoAssetFallbackGroupUsesScopedLeaseAndIsReusable(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&VideoAssetFallbackGroup{}))
	require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&VideoAssetFallbackGroup{}).Error)
	t.Cleanup(func() {
		_ = DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&VideoAssetFallbackGroup{}).Error
	})

	group := &VideoAssetFallbackGroup{
		TokenID:    901,
		Provider:   VideoAssetProviderSeedanceBearer,
		LibraryKey: "library-a",
		ChannelID:  101,
	}
	require.NoError(t, InsertVideoAssetFallbackGroup(group))
	duplicate := &VideoAssetFallbackGroup{
		TokenID: 901, Provider: VideoAssetProviderSeedanceBearer, LibraryKey: "library-a", ChannelID: 102,
	}
	assert.Error(t, InsertVideoAssetFallbackGroup(duplicate))

	now := time.Now().Unix()
	claimed, ok, err := ClaimVideoAssetFallbackGroupCreation(group.ID, "owner-a", now+30)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, group.ID, claimed.ID)

	secondClaim, ok, err := ClaimVideoAssetFallbackGroupCreation(group.ID, "owner-b", now+31)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Nil(t, secondClaim)

	completed, err := CompleteVideoAssetFallbackGroupCreation(group.ID, "owner-a", 101, "group-upstream")
	require.NoError(t, err)
	require.True(t, completed)
	loaded, found, err := GetVideoAssetFallbackGroup(901, VideoAssetProviderSeedanceBearer, "library-a")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, VideoAssetFallbackGroupStatusActive, loaded.Status)
	assert.Equal(t, "group-upstream", loaded.UpstreamGroupID)

	activeClaim, ok, err := ClaimVideoAssetFallbackGroupCreation(group.ID, "owner-c", now+30)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Nil(t, activeClaim)
}
