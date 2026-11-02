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
	claimed, ok, err := ClaimVideoAssetBinding(binding.ID, 102, VideoAssetProviderSeedanceBearer, "owner-a", now+30, binding.BindingVersion)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, VideoAssetBindingStatusCreating, claimed.Status)
	for _, owner := range []string{"owner-b", "owner-a", "owner-a"} {
		renewed, err := RenewVideoAssetBindingLease(binding.ID, owner, now+60)
		require.NoError(t, err)
		assert.Equal(t, owner == "owner-a", renewed, "只能由当前持有者续租；重复续租仍应成功")
	}
	started, err := MarkVideoAssetBindingCreateStarted(binding.ID, "owner-a")
	require.NoError(t, err)
	require.True(t, started)

	secondClaim, ok, err := ClaimVideoAssetBinding(binding.ID, 102, VideoAssetProviderSeedanceBearer, "owner-b", now+31, claimed.BindingVersion)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Nil(t, secondClaim)

	saved, err := SaveVideoAssetBindingCandidate(binding.ID, "owner-a", "group-target", "asset-target", "asset://asset-target", "{}", "", "", now+5)
	require.NoError(t, err)
	require.True(t, saved)

	// 错误候选或旧版本不能确认；观察者和原持有者重复确认同一结果应幂等。
	for _, stale := range []struct {
		assetID string
		version int64
	}{{"asset-obsolete", claimed.BindingVersion}, {"asset-target", claimed.BindingVersion - 1}} {
		completed, err := CompleteVideoAssetBinding(binding.ID, "owner-a", "", stale.assetID, "", "", "", "", stale.version)
		require.NoError(t, err)
		assert.False(t, completed)
	}
	completed, err := CompleteVideoAssetBinding(binding.ID, "owner-a", "group-target", "asset-target", "asset://asset-target", `{"status":"Active"}`, "", "", claimed.BindingVersion)
	require.NoError(t, err)
	require.True(t, completed)
	completed, err = CompleteVideoAssetBinding(binding.ID, "owner-a", "group-target", "asset-target", "asset://asset-target", `{"status":"Active"}`, "", "", claimed.BindingVersion)
	require.NoError(t, err)
	require.True(t, completed, "原持有者迟到确认仍应成功")
	loaded, found, err := GetVideoAssetBinding("asset-source", 902, "library-b")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, VideoAssetBindingStatusActive, loaded.Status)
	assert.Equal(t, "asset-target", loaded.UpstreamAssetID)
	assert.Zero(t, loaded.BindingLeaseUntil)
	assert.NotZero(t, loaded.LastVerifiedAt)

	updated, err := UpdateVideoAssetBindingVerification(
		loaded.ID, 103, VideoAssetProviderSeedanceBearer, "asset-target", "group-target", "asset-target",
		"asset://asset-target", VideoAssetBindingStatusActive, `{"status":"Active"}`, "", "", 0, loaded.BindingVersion,
	)
	require.NoError(t, err)
	require.True(t, updated)

	marked, err := MarkVideoAssetBindingStale(loaded.ID, "asset-target", "NotFound", "asset missing", loaded.BindingVersion+1)
	require.NoError(t, err)
	require.True(t, marked)
	stale, found, err := GetVideoAssetBinding("asset-source", 902, "library-b")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, VideoAssetBindingStatusStale, stale.Status)
	// WARNING: 读取可重试状态后，另一请求可能已经创建并确认失败；旧请求不能覆盖这个新终态。
	_, ok, err = ClaimVideoAssetBinding(stale.ID, 103, VideoAssetProviderSeedanceBearer, "owner-recovery", now+60, stale.BindingVersion)
	require.NoError(t, err)
	require.True(t, ok)
	failed, err := FailVideoAssetBinding(stale.ID, "owner-recovery", VideoAssetBindingStatusFailed, "InvalidParameter", "invalid source", true)
	require.NoError(t, err)
	require.True(t, failed)
	_, ok, err = ClaimVideoAssetBinding(stale.ID, 103, VideoAssetProviderSeedanceBearer, "owner-stale-reader", now+60, stale.BindingVersion)
	require.NoError(t, err)
	assert.False(t, ok, "旧版本读取结果不能重新抢占失败终态")
	terminal, found, err := GetVideoAssetBinding(stale.SourceAssetID, stale.TargetTokenID, stale.LibraryKey)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, VideoAssetBindingStatusFailed, terminal.Status)
	assert.Equal(t, "InvalidParameter", terminal.ErrorCode)

	unknownBinding := &VideoAssetBinding{
		SourceAssetID:   "asset-source-unknown",
		TargetTokenID:   903,
		LibraryKey:      "library-b",
		TargetChannelID: 102,
		Provider:        VideoAssetProviderSeedanceBearer,
	}
	require.NoError(t, InsertVideoAssetBinding(unknownBinding))
	claimed, ok, err = ClaimVideoAssetBinding(unknownBinding.ID, 102, VideoAssetProviderSeedanceBearer, "owner-c", now+30, unknownBinding.BindingVersion)
	require.NoError(t, err)
	require.True(t, ok)
	started, err = MarkVideoAssetBindingCreateStarted(unknownBinding.ID, "owner-c")
	require.NoError(t, err)
	require.True(t, started)
	require.NoError(t, DB.Model(&VideoAssetBinding{}).Where("id = ?", unknownBinding.ID).Update("binding_lease_until", now-1).Error)
	renewed, err := RenewVideoAssetBindingLease(unknownBinding.ID, "owner-c", now+60)
	require.NoError(t, err)
	assert.False(t, renewed, "过期持有者不能通过续租恢复写入权限")
	_, ok, err = ClaimVideoAssetBinding(unknownBinding.ID, 102, VideoAssetProviderSeedanceBearer, "owner-d", now+31, claimed.BindingVersion)
	require.NoError(t, err)
	assert.False(t, ok)
	unknown, found, err := GetVideoAssetBinding("asset-source-unknown", 903, "library-b")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, VideoAssetBindingStatusUnknown, unknown.Status)
}
