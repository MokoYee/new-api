package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMaterialLibraryRejectsIncompatibleIdentity(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&MaterialLibrary{}))
	identity := strings.Repeat("a", 63) + "1"
	require.NoError(t, DB.Where("identity_hash = ?", identity).Delete(&MaterialLibrary{}).Error)
	t.Cleanup(func() { _ = DB.Where("identity_hash = ?", identity).Delete(&MaterialLibrary{}).Error })
	first, err := EnsureMaterialLibrary(identity, strings.Repeat("b", 64), VideoAssetProviderTurboVideo, 91001)
	require.NoError(t, err)
	require.NotNil(t, first)

	reused, err := EnsureMaterialLibrary(identity, strings.Repeat("b", 64), VideoAssetProviderTurboVideo, 91001)
	require.NoError(t, err)
	assert.Equal(t, first.ID, reused.ID)
	assert.Equal(t, 91001, reused.ChannelID)

	_, err = EnsureMaterialLibrary(identity, strings.Repeat("c", 64), VideoAssetProviderTurboVideo, 91001)
	assert.ErrorIs(t, err, ErrMaterialLibraryConflict)
	_, err = EnsureMaterialLibrary(identity, strings.Repeat("b", 64), VideoAssetProviderTurboVideo, 91002)
	assert.ErrorIs(t, err, ErrMaterialLibraryConflict)
}

func TestVideoAssetGroupMaterialBindingLeasePreventsDuplicateCreate(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&VideoAssetGroupMaterialBinding{}))
	binding := &VideoAssetGroupMaterialBinding{
		GroupID: 91021, LibraryKey: strings.Repeat("1", 64), MaterialLibraryID: 91022,
		ChannelID: 91023, Provider: VideoAssetProviderTurboVideo, Status: VideoAssetGroupBindingStatusCreating,
	}
	require.NoError(t, InsertVideoAssetGroupMaterialBinding(binding))
	t.Cleanup(func() { _ = DB.Delete(&VideoAssetGroupMaterialBinding{}, binding.ID).Error })

	claimed, ok, err := ClaimVideoAssetGroupMaterialBinding(binding.ID, binding.ChannelID, binding.MaterialLibraryID, binding.Provider, "owner-a", 4102444800)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotNil(t, claimed)
	_, ok, err = ClaimVideoAssetGroupMaterialBinding(binding.ID, binding.ChannelID, binding.MaterialLibraryID, binding.Provider, "owner-b", 4102444800)
	require.NoError(t, err)
	assert.False(t, ok)
	require.NoError(t, DB.Session(&gorm.Session{}).Model(&VideoAssetGroupMaterialBinding{}).Where("id = ?", binding.ID).Update("lease_until", 0).Error)
}
