package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func resetLegacyVideoAssetScopeTestTable(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.AutoMigrate(&VideoAsset{}))
	require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&VideoAsset{}).Error)
	t.Cleanup(func() {
		require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&VideoAsset{}).Error)
	})
}

func TestLegacyTurboVideoAssetFacadeOnlyHandlesHistoricalRows(t *testing.T) {
	resetLegacyVideoAssetScopeTestTable(t)

	assets := []*VideoAsset{
		{
			PublicAssetID:   "asset-turbo-zero",
			UserID:          1,
			TokenID:         101,
			GroupID:         0,
			Model:           "seedance-test",
			ChannelID:       1001,
			Provider:        VideoAssetProviderTurboVideo,
			Status:          "completed",
			UpstreamAssetID: "upstream-turbo-zero",
		},
		{
			PublicAssetID:   "asset-turbo-null",
			UserID:          1,
			TokenID:         101,
			GroupID:         0,
			Model:           "seedance-test",
			ChannelID:       1001,
			Provider:        VideoAssetProviderTurboVideo,
			Status:          "completed",
			UpstreamAssetID: "upstream-turbo-null",
		},
		{
			PublicAssetID:   "asset-turbo-unified",
			UserID:          1,
			TokenID:         101,
			GroupID:         9001,
			Model:           "seedance-test",
			ChannelID:       1001,
			Provider:        VideoAssetProviderTurboVideo,
			Status:          "completed",
			UpstreamAssetID: "upstream-turbo-unified",
		},
	}
	for _, asset := range assets {
		require.NoError(t, InsertVideoAsset(asset))
	}
	require.NoError(t, DB.Model(&VideoAsset{}).Where("id = ?", assets[1].ID).UpdateColumn("group_id", nil).Error)

	for _, publicAssetID := range []string{assets[0].PublicAssetID, assets[1].PublicAssetID} {
		asset, found, err := GetTurboVideoAssetByTokenAndPublicID(101, publicAssetID)
		require.NoError(t, err)
		require.True(t, found)
		assert.Equal(t, publicAssetID, asset.PublicAssetID)
	}
	_, found, err := GetTurboVideoAssetByTokenAndPublicID(101, assets[2].PublicAssetID)
	require.NoError(t, err)
	assert.False(t, found, "统一协议素材不能从旧 TurboVideo 门面读取")

	mappings, err := GetTurboVideoAssetsByUpstreamIDs(101, 1001, []string{
		assets[0].UpstreamAssetID,
		assets[1].UpstreamAssetID,
		assets[2].UpstreamAssetID,
	})
	require.NoError(t, err)
	require.Len(t, mappings, 2)
	assert.ElementsMatch(t, []string{assets[0].PublicAssetID, assets[1].PublicAssetID}, []string{
		mappings[0].PublicAssetID,
		mappings[1].PublicAssetID,
	})

	update := TurboVideoAssetMappingUpdate{
		UpstreamAssetID:  assets[1].UpstreamAssetID,
		UpstreamAssetURL: VideoAssetURLPrefix + assets[1].UpstreamAssetID,
		Status:           "refreshed",
		DisplayName:      "historical-null",
	}
	require.NoError(t, UpdateTurboVideoAssetMapping(assets[1].ID, update))
	assert.ErrorIs(t, UpdateTurboVideoAssetMapping(assets[2].ID, update), gorm.ErrRecordNotFound)

	for _, publicAssetID := range []string{assets[0].PublicAssetID, assets[1].PublicAssetID, assets[2].PublicAssetID} {
		require.NoError(t, MarkTurboVideoAssetDeleted(101, publicAssetID))
	}
	var stored []*VideoAsset
	require.NoError(t, DB.Where("id IN ?", []int{assets[0].ID, assets[1].ID, assets[2].ID}).Order("id").Find(&stored).Error)
	require.Len(t, stored, 3)
	assert.NotZero(t, stored[0].DeletedAt)
	assert.NotZero(t, stored[1].DeletedAt)
	assert.Zero(t, stored[2].DeletedAt, "旧 TurboVideo 删除不能修改统一协议素材")
	assert.Equal(t, "completed", stored[2].Status)
}

func TestLegacyVVDanceAssetFacadeOnlyHandlesHistoricalRows(t *testing.T) {
	resetLegacyVideoAssetScopeTestTable(t)

	assets := []*VideoAsset{
		{
			PublicAssetID: "asset-vvdance-zero",
			UserID:        2,
			TokenID:       202,
			GroupID:       0,
			Model:         "seedance-test",
			ChannelID:     2002,
			Provider:      VideoAssetProviderVVDance,
			Status:        "completed",
			DisplayName:   "historical-zero",
		},
		{
			PublicAssetID: "asset-vvdance-null",
			UserID:        2,
			TokenID:       202,
			GroupID:       0,
			Model:         "seedance-test",
			ChannelID:     2002,
			Provider:      VideoAssetProviderVVDance,
			Status:        "completed",
			DisplayName:   "historical-null",
		},
		{
			PublicAssetID: "asset-vvdance-unified",
			UserID:        2,
			TokenID:       202,
			GroupID:       9002,
			Model:         "seedance-test",
			ChannelID:     2002,
			Provider:      VideoAssetProviderVVDance,
			Status:        "completed",
			DisplayName:   "unified",
		},
	}
	for _, asset := range assets {
		require.NoError(t, InsertVideoAsset(asset))
	}
	require.NoError(t, DB.Model(&VideoAsset{}).Where("id = ?", assets[1].ID).UpdateColumn("group_id", nil).Error)

	listed, total, err := ListVideoAssets(VideoAssetListQuery{
		TokenID:   202,
		ChannelID: 2002,
		Limit:     20,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	require.Len(t, listed, 2)
	assert.ElementsMatch(t, []string{assets[0].PublicAssetID, assets[1].PublicAssetID}, []string{
		listed[0].PublicAssetID,
		listed[1].PublicAssetID,
	})

	fetched, err := GetVideoAssetsByTokenAndPublicIDs(202, []string{
		assets[0].PublicAssetID,
		assets[1].PublicAssetID,
		assets[2].PublicAssetID,
	})
	require.NoError(t, err)
	require.Len(t, fetched, 2)
	assert.ElementsMatch(t, []string{assets[0].PublicAssetID, assets[1].PublicAssetID}, []string{
		fetched[0].PublicAssetID,
		fetched[1].PublicAssetID,
	})

	require.NoError(t, MarkVVDanceVideoAssetsDeleted(202, []string{
		assets[0].PublicAssetID,
		assets[1].PublicAssetID,
		assets[2].PublicAssetID,
	}))
	var stored []*VideoAsset
	require.NoError(t, DB.Where("id IN ?", []int{assets[0].ID, assets[1].ID, assets[2].ID}).Order("id").Find(&stored).Error)
	require.Len(t, stored, 3)
	assert.NotZero(t, stored[0].DeletedAt)
	assert.NotZero(t, stored[1].DeletedAt)
	assert.Zero(t, stored[2].DeletedAt, "旧 VVDance 删除不能修改统一协议素材")
	assert.Equal(t, "completed", stored[2].Status)
}
