package model

import (
	"maps"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func resetVideoAssetRepairTestTable(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.AutoMigrate(&VideoAsset{}))
	require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&VideoAsset{}).Error)
	t.Cleanup(func() {
		require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&VideoAsset{}).Error)
	})
}

func insertVideoAssetRepairFixture(t *testing.T) *VideoAsset {
	t.Helper()
	asset := &VideoAsset{
		PublicAssetID:    "asset-repair-public",
		UserID:           7,
		TokenID:          801,
		GroupID:          901,
		ChannelID:        1001,
		Provider:         VideoAssetProviderTurboVideo,
		AssetType:        "Image",
		Status:           VideoAssetStatusCompleted,
		DisplayName:      "reference",
		SourceURL:        "https://cdn.example.com/reference.png",
		UpstreamAssetID:  "upstream-old",
		UpstreamAssetURL: "asset://upstream-old",
		BindingVersion:   3,
	}
	require.NoError(t, InsertVideoAsset(asset))
	return asset
}

func getVideoAssetRepairFixture(t *testing.T, id int) *VideoAsset {
	t.Helper()
	var asset VideoAsset
	require.NoError(t, DB.First(&asset, "id = ?", id).Error)
	return &asset
}

func TestClaimVideoAssetRepairLeaseLifecycle(t *testing.T) {
	resetVideoAssetRepairTestTable(t)
	asset := insertVideoAssetRepairFixture(t)
	now := common.GetTimestamp()

	claimedAsset, claimed, err := ClaimVideoAssetRepair(
		asset.TokenID,
		asset.PublicAssetID,
		asset.ChannelID,
		asset.Provider,
		asset.UpstreamAssetID,
		asset.BindingVersion,
		"worker-a",
		now+60,
	)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NotNil(t, claimedAsset)
	assert.Equal(t, VideoAssetStatusRepairing, claimedAsset.Status)
	assert.Equal(t, "worker-a", claimedAsset.RepairLeaseOwner)
	assert.Equal(t, now+60, claimedAsset.RepairLeaseUntil)

	current, claimed, err := ClaimVideoAssetRepair(
		asset.TokenID,
		asset.PublicAssetID,
		asset.ChannelID,
		asset.Provider,
		asset.UpstreamAssetID,
		asset.BindingVersion,
		"worker-b",
		now+120,
	)
	require.NoError(t, err)
	assert.False(t, claimed, "未过期租约不能被其它实例接管")
	require.NotNil(t, current)
	assert.Equal(t, "worker-a", current.RepairLeaseOwner)

	require.NoError(t, DB.Model(&VideoAsset{}).Where("id = ?", asset.ID).Update("repair_lease_until", now-1).Error)
	claimedAsset, claimed, err = ClaimVideoAssetRepair(
		asset.TokenID,
		asset.PublicAssetID,
		asset.ChannelID,
		asset.Provider,
		asset.UpstreamAssetID,
		asset.BindingVersion,
		"worker-b",
		now+120,
	)
	require.NoError(t, err)
	require.True(t, claimed, "过期租约必须允许其它实例接管")
	require.NotNil(t, claimedAsset)
	assert.Equal(t, "worker-b", claimedAsset.RepairLeaseOwner)
	assert.Equal(t, now+120, claimedAsset.RepairLeaseUntil)
	assert.Equal(t, asset.BindingVersion, claimedAsset.BindingVersion)
	assert.Equal(t, asset.UpstreamAssetID, claimedAsset.UpstreamAssetID)
}

func TestSaveVideoAssetRepairCandidateRequiresCurrentLeaseAndVersion(t *testing.T) {
	resetVideoAssetRepairTestTable(t)
	asset := insertVideoAssetRepairFixture(t)
	now := common.GetTimestamp()

	_, claimed, err := ClaimVideoAssetRepair(
		asset.TokenID,
		asset.PublicAssetID,
		asset.ChannelID,
		asset.Provider,
		asset.UpstreamAssetID,
		asset.BindingVersion,
		"worker-a",
		now+60,
	)
	require.NoError(t, err)
	require.True(t, claimed)
	marked, err := MarkVideoAssetRepairCreateStarted(asset.TokenID, asset.PublicAssetID, "worker-a", asset.BindingVersion)
	require.NoError(t, err)
	require.True(t, marked)

	saved, err := SaveVideoAssetRepairCandidate(
		asset.TokenID,
		asset.PublicAssetID,
		"worker-b",
		asset.BindingVersion,
		"record-new",
		"upstream-new",
		"asset://upstream-new",
	)
	require.NoError(t, err)
	assert.False(t, saved, "旧租约持有者不能保存候选映射")

	saved, err = SaveVideoAssetRepairCandidate(
		asset.TokenID,
		asset.PublicAssetID,
		"worker-a",
		asset.BindingVersion-1,
		"record-new",
		"upstream-new",
		"asset://upstream-new",
	)
	require.NoError(t, err)
	assert.False(t, saved, "旧 binding_version 不能保存候选映射")

	stored := getVideoAssetRepairFixture(t, asset.ID)
	assert.Empty(t, stored.RepairUpstreamRecordID)
	assert.Empty(t, stored.RepairUpstreamAssetID)
	assert.Empty(t, stored.RepairUpstreamAssetURL)

	saved, err = SaveVideoAssetRepairCandidate(
		asset.TokenID,
		asset.PublicAssetID,
		"worker-a",
		asset.BindingVersion,
		" record-new ",
		" asset://upstream-new ",
		" asset://upstream-new ",
	)
	require.NoError(t, err)
	require.True(t, saved)

	stored = getVideoAssetRepairFixture(t, asset.ID)
	assert.Equal(t, "record-new", stored.RepairUpstreamRecordID)
	assert.Equal(t, "upstream-new", stored.RepairUpstreamAssetID)
	assert.Equal(t, "asset://upstream-new", stored.RepairUpstreamAssetURL)
	assert.Equal(t, "upstream-old", stored.UpstreamAssetID, "候选素材尚未完成时不能提前替换正式映射")
}

func TestSaveVideoAssetRepairCandidateNoopPreservesCAS(t *testing.T) {
	for _, test := range []struct {
		name       string
		changes    map[string]any
		wrongToken bool
		writeErr   error
		wantSaved  bool
	}{
		{name: "same_candidate", wantSaved: true},
		{name: "lease_taken_over", changes: map[string]any{"repair_lease_owner": "next-worker"}},
		{name: "binding_changed", changes: map[string]any{"binding_version": int64(4)}},
		{name: "already_completed", changes: map[string]any{"status": VideoAssetStatusCompleted}},
		{name: "deleted", changes: map[string]any{"deleted_at": int64(1)}},
		{name: "creation_not_started", changes: map[string]any{"repair_create_started_at": int64(0)}},
		{name: "other_token", wrongToken: true},
		{name: "storage_failure", writeErr: gorm.ErrInvalidTransaction},
	} {
		t.Run(test.name, func(t *testing.T) {
			resetVideoAssetRepairTestTable(t)
			asset := insertVideoAssetRepairFixture(t)
			updates := map[string]any{
				"status": VideoAssetStatusRepairing, "repair_lease_owner": "worker-a",
				"repair_lease_until": common.GetTimestamp() + 60, "repair_create_started_at": common.GetTimestamp(),
				"repair_upstream_record_id": "record-new", "repair_upstream_asset_id": "upstream-new",
				"repair_upstream_asset_url": "asset://upstream-new",
			}
			maps.Copy(updates, test.changes)
			require.NoError(t, DB.Model(&VideoAsset{}).Where("id = ?", asset.ID).Updates(updates).Error)

			// WARNING: SQLite 会报告匹配行数。显式模拟 MySQL 无实际变更时的零行返回，
			// 不依赖执行速度或跨秒时机，确保测试覆盖线上误判以及真实 CAS 失败。
			const callbackName = "test:repair_candidate_zero_affected_rows"
			require.NoError(t, DB.Callback().Update().After("gorm:update").Register(callbackName, func(tx *gorm.DB) {
				if tx.Statement.Table == "video_assets" {
					tx.RowsAffected = 0
					if test.writeErr != nil {
						tx.AddError(test.writeErr)
					}
				}
			}))
			t.Cleanup(func() { require.NoError(t, DB.Callback().Update().Remove(callbackName)) })
			tokenID := asset.TokenID
			if test.wrongToken {
				tokenID++
			}
			saved, err := SaveVideoAssetRepairCandidate(tokenID, asset.PublicAssetID, "worker-a", asset.BindingVersion,
				" record-new ", " asset://upstream-new ", " asset://upstream-new ")
			if test.writeErr != nil {
				require.ErrorIs(t, err, test.writeErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, test.wantSaved, saved)
			stored := getVideoAssetRepairFixture(t, asset.ID)
			assert.Equal(t, asset.UpstreamAssetID, stored.UpstreamAssetID, "保存候选不能提前切换主绑定")
			assert.Equal(t, "upstream-new", stored.RepairUpstreamAssetID)
			assert.Equal(t, updates["status"], stored.Status, "旧请求不能覆盖终态")
			assert.Equal(t, updates["repair_lease_owner"], stored.RepairLeaseOwner, "旧请求不能覆盖新租约")
		})
	}
}

func TestCompleteVideoAssetRepairSwitchesBindingWithCAS(t *testing.T) {
	resetVideoAssetRepairTestTable(t)
	asset := insertVideoAssetRepairFixture(t)
	now := common.GetTimestamp()

	_, claimed, err := ClaimVideoAssetRepair(
		asset.TokenID,
		asset.PublicAssetID,
		asset.ChannelID,
		asset.Provider,
		asset.UpstreamAssetID,
		asset.BindingVersion,
		"worker-a",
		now+60,
	)
	require.NoError(t, err)
	require.True(t, claimed)
	marked, err := MarkVideoAssetRepairCreateStarted(asset.TokenID, asset.PublicAssetID, "worker-a", asset.BindingVersion)
	require.NoError(t, err)
	require.True(t, marked)
	saved, err := SaveVideoAssetRepairCandidate(
		asset.TokenID,
		asset.PublicAssetID,
		"worker-a",
		asset.BindingVersion,
		"record-new",
		"upstream-new",
		"asset://upstream-new",
	)
	require.NoError(t, err)
	require.True(t, saved)
	expired, err := ExpireVideoAssetRepairLease(asset.TokenID, asset.PublicAssetID, "worker-b", asset.BindingVersion)
	require.NoError(t, err)
	require.False(t, expired)
	expired, err = ExpireVideoAssetRepairLease(asset.TokenID, asset.PublicAssetID, "worker-a", asset.BindingVersion)
	require.NoError(t, err)
	require.True(t, expired)
	storedAfterExpiry := getVideoAssetRepairFixture(t, asset.ID)
	require.Zero(t, storedAfterExpiry.RepairLeaseUntil)
	require.Equal(t, "upstream-new", storedAfterExpiry.RepairUpstreamAssetID)

	binding := VideoAssetRepairBinding{
		UpstreamRecordID: "record-new",
		UpstreamAssetID:  "upstream-new",
		UpstreamAssetURL: "asset://upstream-new",
		Status:           VideoAssetStatusCompleted,
		RawResponse:      `{"id":"upstream-new","status":"completed"}`,
	}
	completed, err := CompleteVideoAssetRepair(
		asset.TokenID,
		asset.PublicAssetID,
		"worker-b",
		asset.BindingVersion,
		binding,
	)
	require.NoError(t, err)
	assert.False(t, completed, "非当前租约持有者不能切换正式映射")

	completed, err = CompleteVideoAssetRepair(
		asset.TokenID,
		asset.PublicAssetID,
		"worker-a",
		asset.BindingVersion-1,
		binding,
	)
	require.NoError(t, err)
	assert.False(t, completed, "旧 binding_version 不能切换正式映射")

	stored := getVideoAssetRepairFixture(t, asset.ID)
	assert.Equal(t, VideoAssetStatusRepairing, stored.Status)
	assert.Equal(t, "upstream-old", stored.UpstreamAssetID)
	assert.Equal(t, "worker-a", stored.RepairLeaseOwner)
	assert.Equal(t, "upstream-new", stored.RepairUpstreamAssetID)

	completed, err = CompleteVideoAssetRepair(
		asset.TokenID,
		asset.PublicAssetID,
		"worker-a",
		asset.BindingVersion,
		binding,
	)
	require.NoError(t, err)
	require.True(t, completed)

	stored = getVideoAssetRepairFixture(t, asset.ID)
	assert.Equal(t, "asset-repair-public", stored.PublicAssetID, "素材修复只能替换内部上游绑定")
	assert.Equal(t, VideoAssetStatusCompleted, stored.Status)
	assert.Equal(t, "record-new", stored.UpstreamRecordID)
	assert.Equal(t, "upstream-new", stored.UpstreamAssetID)
	assert.Equal(t, "asset://upstream-new", stored.UpstreamAssetURL)
	assert.Equal(t, asset.BindingVersion+1, stored.BindingVersion)
	assert.Empty(t, stored.RepairLeaseOwner)
	assert.Zero(t, stored.RepairLeaseUntil)
	assert.Empty(t, stored.RepairUpstreamRecordID)
	assert.Empty(t, stored.RepairUpstreamAssetID)
	assert.Empty(t, stored.RepairUpstreamAssetURL)
	assert.NotZero(t, stored.LastRepairedAt)
	assert.Equal(t, binding.RawResponse, stored.RawResponse)

	completed, err = CompleteVideoAssetRepair(
		asset.TokenID,
		asset.PublicAssetID,
		"worker-a",
		asset.BindingVersion,
		VideoAssetRepairBinding{
			UpstreamAssetID:  "upstream-stale-write",
			UpstreamAssetURL: "asset://upstream-stale-write",
		},
	)
	require.NoError(t, err)
	assert.False(t, completed, "完成后的旧租约和旧版本不能覆盖新映射")

	stored = getVideoAssetRepairFixture(t, asset.ID)
	assert.Equal(t, "upstream-new", stored.UpstreamAssetID)
	assert.Equal(t, asset.BindingVersion+1, stored.BindingVersion)
}

func TestExpiredVideoAssetRepairAfterCreateStartedBecomesUnknown(t *testing.T) {
	resetVideoAssetRepairTestTable(t)
	asset := insertVideoAssetRepairFixture(t)
	now := common.GetTimestamp()

	_, claimed, err := ClaimVideoAssetRepair(
		asset.TokenID,
		asset.PublicAssetID,
		asset.ChannelID,
		asset.Provider,
		asset.UpstreamAssetID,
		asset.BindingVersion,
		"worker-a",
		now+60,
	)
	require.NoError(t, err)
	require.True(t, claimed)
	marked, err := MarkVideoAssetRepairCreateStarted(asset.TokenID, asset.PublicAssetID, "worker-a", asset.BindingVersion)
	require.NoError(t, err)
	require.True(t, marked)
	require.NoError(t, DB.Model(&VideoAsset{}).Where("id = ?", asset.ID).Update("repair_lease_until", now-1).Error)

	current, claimed, err := ClaimVideoAssetRepair(
		asset.TokenID,
		asset.PublicAssetID,
		asset.ChannelID,
		asset.Provider,
		asset.UpstreamAssetID,
		asset.BindingVersion,
		"worker-b",
		now+120,
	)
	require.NoError(t, err)
	require.False(t, claimed, "CreateAsset 结果不明时禁止过期接管并重复 POST")
	require.NotNil(t, current)
	assert.Equal(t, VideoAssetStatusRepairUnknown, current.Status)
	assert.Empty(t, current.RepairLeaseOwner)
	assert.Zero(t, current.RepairLeaseUntil)
}
