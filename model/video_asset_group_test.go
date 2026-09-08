package model

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func resetVideoAssetGroupTestTables(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.AutoMigrate(&VideoAssetGroup{}, &VideoAsset{}))
	require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&VideoAsset{}).Error)
	require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&VideoAssetGroup{}).Error)
	t.Cleanup(func() {
		require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&VideoAsset{}).Error)
		require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&VideoAssetGroup{}).Error)
	})
}

func TestVideoAssetGroupTokenIsolationAndDeleteContract(t *testing.T) {
	resetVideoAssetGroupTestTables(t)

	groupA := &VideoAssetGroup{
		PublicGroupID: "group-token-a",
		UserID:        1,
		TokenID:       101,
		ChannelID:     1001,
		Provider:      VideoAssetProviderTurboVideo,
		Name:          "campaign-a",
	}
	groupB := &VideoAssetGroup{
		PublicGroupID: "group-token-b",
		UserID:        1,
		TokenID:       202,
		ChannelID:     1002,
		Provider:      VideoAssetProviderVVDance,
		Name:          "campaign-b",
		ProjectName:   "project-b",
		Status:        VideoAssetGroupStatusActive,
	}
	require.NoError(t, InsertVideoAssetGroup(groupA))
	require.NoError(t, InsertVideoAssetGroup(groupB))
	assert.Equal(t, VideoAssetGroupTypeAIGC, groupA.GroupType)
	assert.Equal(t, VideoAssetDefaultProjectName, groupA.ProjectName)
	assert.Equal(t, VideoAssetGroupStatusCreating, groupA.Status)

	_, found, err := GetVideoAssetGroupByTokenAndPublicID(groupB.TokenID, groupA.PublicGroupID)
	require.NoError(t, err)
	assert.False(t, found, "其它 Token 即使知道公开 ID 也不能读取素材组")

	groups, total, err := ListVideoAssetGroups(VideoAssetGroupListQuery{
		TokenID:     groupA.TokenID,
		ProjectName: VideoAssetDefaultProjectName,
		Name:        "campaign",
		Limit:       20,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, groups, 1)
	assert.Equal(t, groupA.PublicGroupID, groups[0].PublicGroupID)

	updatedName := "updated-campaign"
	updatedStatus := VideoAssetGroupStatusActive
	updated, err := UpdateVideoAssetGroup(groupB.TokenID, groupA.PublicGroupID, VideoAssetGroupUpdate{
		Name:   &updatedName,
		Status: &updatedStatus,
	})
	require.NoError(t, err)
	assert.False(t, updated, "其它 Token 不能修改素材组")

	updated, err = UpdateVideoAssetGroup(groupA.TokenID, groupA.PublicGroupID, VideoAssetGroupUpdate{
		Name:   &updatedName,
		Status: &updatedStatus,
	})
	require.NoError(t, err)
	assert.True(t, updated)

	asset := &VideoAsset{
		PublicAssetID: "asset-token-a",
		UserID:        groupA.UserID,
		TokenID:       groupA.TokenID,
		GroupID:       groupA.ID,
		ChannelID:     groupA.ChannelID,
		Provider:      groupA.Provider,
		Model:         "seedance-test",
		AssetType:     "image",
		Status:        "completed",
		DisplayName:   "cover",
	}
	require.NoError(t, InsertVideoAsset(asset))
	assert.Equal(t, VideoAssetDefaultProjectName, asset.ProjectName)

	assetCount, err := CountActiveVideoAssetsInGroup(groupA.TokenID, groupA.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), assetCount)

	_, claimed, err := ClaimVideoAssetGroupDeletion(groupA.TokenID, groupA.PublicGroupID)
	assert.False(t, claimed)
	assert.True(t, errors.Is(err, ErrVideoAssetGroupNotEmpty))

	deleted, err := MarkVideoAssetDeleted(groupB.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	assert.False(t, deleted, "其它 Token 不能删除素材")

	deleted, err = MarkVideoAssetDeleted(groupA.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	assert.True(t, deleted)
	deleted, err = MarkVideoAssetDeleted(groupA.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	assert.False(t, deleted, "重复删除应可与首次删除区分，供上层实现幂等响应")

	_, claimed, err = ClaimVideoAssetGroupDeletion(groupB.TokenID, groupA.PublicGroupID)
	require.NoError(t, err)
	assert.False(t, claimed)
	claimedGroup, claimed, err := ClaimVideoAssetGroupDeletion(groupA.TokenID, groupA.PublicGroupID)
	require.NoError(t, err)
	require.True(t, claimed)
	require.Equal(t, VideoAssetGroupStatusActive, claimedGroup.Status)
	deleted, err = CompleteVideoAssetGroupDeletion(groupA.TokenID, groupA.PublicGroupID)
	require.NoError(t, err)
	assert.True(t, deleted)

	_, found, err = GetVideoAssetGroupByTokenAndPublicID(groupA.TokenID, groupA.PublicGroupID)
	require.NoError(t, err)
	assert.False(t, found)
}

func TestVideoAssetGroupAssetListAndUpdateAreTokenScoped(t *testing.T) {
	resetVideoAssetGroupTestTables(t)

	group := &VideoAssetGroup{
		PublicGroupID: "group-list",
		UserID:        2,
		TokenID:       303,
		ChannelID:     2001,
		Provider:      VideoAssetProviderVVDance,
		Name:          "list-group",
		Status:        VideoAssetGroupStatusActive,
	}
	require.NoError(t, InsertVideoAssetGroup(group))

	assets := []*VideoAsset{
		{
			PublicAssetID: "asset-list-image",
			UserID:        group.UserID,
			TokenID:       group.TokenID,
			GroupID:       group.ID,
			ProjectName:   group.ProjectName,
			ChannelID:     group.ChannelID,
			Provider:      group.Provider,
			Model:         "seedance-test",
			AssetType:     "image",
			Status:        "completed",
			DisplayName:   "hero-image",
		},
		{
			PublicAssetID: "asset-list-video",
			UserID:        group.UserID,
			TokenID:       group.TokenID,
			GroupID:       group.ID,
			ProjectName:   group.ProjectName,
			ChannelID:     group.ChannelID,
			Provider:      group.Provider,
			Model:         "seedance-test",
			AssetType:     "video",
			Status:        "pending",
			DisplayName:   "hero-video",
		},
	}
	for _, asset := range assets {
		require.NoError(t, InsertVideoAsset(asset))
	}

	rows, total, err := ListVideoAssetsByTokenAndGroup(VideoAssetGroupAssetListQuery{
		TokenID:     group.TokenID,
		GroupID:     group.ID,
		ProjectName: group.ProjectName,
		Name:        "hero",
		AssetType:   "image",
		Status:      "completed",
		Limit:       20,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, rows, 1)
	assert.Equal(t, assets[0].PublicAssetID, rows[0].PublicAssetID)

	rows, total, err = ListVideoAssetsByTokenAndGroup(VideoAssetGroupAssetListQuery{
		TokenID: group.TokenID + 1,
		GroupID: group.ID,
		Limit:   20,
	})
	require.NoError(t, err)
	assert.Zero(t, total)
	assert.Empty(t, rows)

	newName := "renamed-image"
	failedStatus := "failed"
	errorMessage := "upstream rejected"
	updated, err := UpdateVideoAssetByTokenAndPublicID(group.TokenID+1, assets[0].PublicAssetID, VideoAssetUpdate{
		DisplayName: &newName,
	})
	require.NoError(t, err)
	assert.False(t, updated)

	updated, err = UpdateVideoAssetByTokenAndPublicID(group.TokenID, assets[0].PublicAssetID, VideoAssetUpdate{
		DisplayName: &newName,
		Status:      &failedStatus,
		Error:       &errorMessage,
	})
	require.NoError(t, err)
	assert.True(t, updated)

	stored, found, err := GetVideoAssetByTokenAndPublicID(group.TokenID, assets[0].PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, newName, stored.DisplayName)
	assert.Equal(t, failedStatus, stored.Status)
	assert.Equal(t, errorMessage, stored.Error)
}

func TestUpdateVideoAssetTreatsAlreadyConvergedStateAsSuccess(t *testing.T) {
	resetVideoAssetGroupTestTables(t)
	asset := &VideoAsset{
		PublicAssetID:    "asset-converged-state",
		UserID:           7,
		TokenID:          701,
		ChannelID:        7001,
		Provider:         VideoAssetProviderSeedanceBearer,
		Status:           VideoAssetStatusCompleted,
		UpstreamAssetID:  "asset-upstream-converged",
		UpstreamAssetURL: VideoAssetURLPrefix + "asset-upstream-converged",
	}
	require.NoError(t, InsertVideoAsset(asset))

	targetStatus := VideoAssetStatusCompleted
	targetUpstreamAssetID := "asset-upstream-converged"
	previousStatus := VideoAssetStatusRepairing
	updated, err := UpdateVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID, VideoAssetUpdate{
		Status:          &targetStatus,
		UpstreamAssetID: &targetUpstreamAssetID,
		RequireStatus:   &previousStatus,
	})

	require.NoError(t, err)
	assert.True(t, updated, "并发流程已经收敛到相同的状态和上游素材时，应按幂等成功处理")
}

func TestListVideoAssetsByTokenAndGroupIncludesUngroupedAssets(t *testing.T) {
	resetVideoAssetGroupTestTables(t)
	group := &VideoAssetGroup{
		PublicGroupID: "group-filtered",
		UserID:        2,
		TokenID:       304,
		ChannelID:     2002,
		Provider:      VideoAssetProviderTurboVideo,
		Name:          "filtered-group",
		Status:        VideoAssetGroupStatusActive,
	}
	require.NoError(t, InsertVideoAssetGroup(group))
	grouped := &VideoAsset{
		PublicAssetID: "asset-grouped",
		UserID:        group.UserID,
		TokenID:       group.TokenID,
		GroupID:       group.ID,
		ChannelID:     group.ChannelID,
		Provider:      group.Provider,
		AssetType:     "Image",
		Status:        VideoAssetStatusCompleted,
	}
	ungrouped := &VideoAsset{
		PublicAssetID: "asset-ungrouped",
		UserID:        group.UserID,
		TokenID:       group.TokenID,
		ChannelID:     group.ChannelID,
		Provider:      group.Provider,
		AssetType:     "Image",
		Status:        VideoAssetStatusCompleted,
	}
	require.NoError(t, InsertVideoAssetForActiveGroup(group, grouped))
	require.NoError(t, InsertVideoAsset(ungrouped))

	assets, total, err := ListVideoAssetsByTokenAndGroup(VideoAssetGroupAssetListQuery{
		TokenID:     group.TokenID,
		ProjectName: VideoAssetDefaultProjectName,
		GroupType:   VideoAssetGroupTypeAIGC,
		Limit:       20,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	assert.Len(t, assets, 2)

	assets, total, err = ListVideoAssetsByTokenAndGroup(VideoAssetGroupAssetListQuery{
		TokenID:     group.TokenID,
		GroupIDs:    []int{group.ID},
		ProjectName: VideoAssetDefaultProjectName,
		GroupType:   VideoAssetGroupTypeAIGC,
		Limit:       20,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, assets, 1)
	assert.Equal(t, grouped.PublicAssetID, assets[0].PublicAssetID)
}

func TestVideoMaterialIdempotencyKeysAreUniquePerTokenAndResourceType(t *testing.T) {
	resetVideoAssetGroupTestTables(t)

	key := "request-20260720"
	fingerprint := strings.Repeat("a", 64)
	group := &VideoAssetGroup{
		PublicGroupID:      "group-idempotent-first",
		UserID:             1,
		TokenID:            701,
		IdempotencyKey:     &key,
		RequestFingerprint: fingerprint,
		ChannelID:          9001,
		Provider:           VideoAssetProviderTurboVideo,
		Status:             VideoAssetGroupStatusActive,
	}
	require.NoError(t, InsertVideoAssetGroup(group))

	duplicateGroup := *group
	duplicateGroup.ID = 0
	duplicateGroup.PublicGroupID = "group-idempotent-duplicate"
	require.Error(t, InsertVideoAssetGroup(&duplicateGroup), "同一 Token 的并发重复创建必须由唯一索引拦截")

	otherTokenGroup := duplicateGroup
	otherTokenGroup.ID = 0
	otherTokenGroup.PublicGroupID = "group-idempotent-other-token"
	otherTokenGroup.TokenID = 702
	require.NoError(t, InsertVideoAssetGroup(&otherTokenGroup), "不同 Token 可以复用同一个幂等键")

	storedGroup, found, err := GetVideoAssetGroupByTokenAndIdempotencyKey(group.TokenID, key)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, group.PublicGroupID, storedGroup.PublicGroupID)

	asset := &VideoAsset{
		PublicAssetID:      "asset-idempotent-first",
		UserID:             group.UserID,
		TokenID:            group.TokenID,
		IdempotencyKey:     &key,
		RequestFingerprint: fingerprint,
		GroupID:            group.ID,
		ChannelID:          group.ChannelID,
		Provider:           group.Provider,
		Status:             "completed",
	}
	require.NoError(t, InsertVideoAsset(asset), "素材表和素材组表可以独立复用幂等键")

	duplicateAsset := *asset
	duplicateAsset.ID = 0
	duplicateAsset.PublicAssetID = "asset-idempotent-duplicate"
	require.Error(t, InsertVideoAsset(&duplicateAsset), "同一 Token 的并发重复素材创建必须由唯一索引拦截")

	storedAsset, found, err := GetVideoAssetByTokenAndIdempotencyKey(asset.TokenID, key)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, asset.PublicAssetID, storedAsset.PublicAssetID)
}

func TestVideoAssetGroupCreateDeleteStateMachine(t *testing.T) {
	resetVideoAssetGroupTestTables(t)

	group := &VideoAssetGroup{
		PublicGroupID: "group-state-machine",
		UserID:        5,
		TokenID:       505,
		ChannelID:     5001,
		Provider:      VideoAssetProviderVVDance,
		Name:          "state-machine",
		ProjectName:   "project-owned",
		Status:        VideoAssetGroupStatusActive,
	}
	require.NoError(t, InsertVideoAssetGroup(group))
	asset := &VideoAsset{
		PublicAssetID: "asset-state-machine",
		UserID:        group.UserID,
		TokenID:       group.TokenID,
		GroupID:       group.ID,
		ProjectName:   "caller-controlled",
		ChannelID:     group.ChannelID,
		Provider:      group.Provider,
		Status:        "pending",
	}
	require.NoError(t, InsertVideoAssetForActiveGroup(group, asset))
	assert.Equal(t, group.ProjectName, asset.ProjectName, "素材项目必须继承锁内素材组")

	_, claimed, err := ClaimVideoAssetGroupDeletion(group.TokenID, group.PublicGroupID)
	assert.False(t, claimed)
	assert.ErrorIs(t, err, ErrVideoAssetGroupNotEmpty)

	deleted, err := MarkVideoAssetDeleted(group.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, deleted)
	claimedGroup, claimed, err := ClaimVideoAssetGroupDeletion(group.TokenID, group.PublicGroupID)
	require.NoError(t, err)
	require.True(t, claimed)
	require.Equal(t, VideoAssetGroupStatusActive, claimedGroup.Status)

	secondGroup, secondClaim, err := ClaimVideoAssetGroupDeletion(group.TokenID, group.PublicGroupID)
	require.NoError(t, err)
	require.False(t, secondClaim, "并发删除不能重复声明上游操作")
	require.Equal(t, VideoAssetGroupStatusDeleting, secondGroup.Status)

	lateAsset := &VideoAsset{
		PublicAssetID: "asset-too-late",
		UserID:        group.UserID,
		TokenID:       group.TokenID,
		GroupID:       group.ID,
		ChannelID:     group.ChannelID,
		Provider:      group.Provider,
		Status:        "pending",
	}
	assert.ErrorIs(t, InsertVideoAssetForActiveGroup(group, lateAsset), ErrVideoAssetGroupNotActive)
}

func TestVideoAssetGroupCascadeDeletionFreezesStableAssetsAndPreservesInflightBindings(t *testing.T) {
	resetVideoAssetGroupTestTables(t)

	group := &VideoAssetGroup{
		PublicGroupID: "group-cascade-delete", UserID: 7, TokenID: 707, ChannelID: 7001,
		Provider: VideoAssetProviderTurboVideo, Name: "cascade", Status: VideoAssetGroupStatusActive,
	}
	require.NoError(t, InsertVideoAssetGroup(group))
	completed := &VideoAsset{
		PublicAssetID: "asset-cascade-completed", UserID: group.UserID, TokenID: group.TokenID,
		GroupID: group.ID, ChannelID: group.ChannelID, Provider: group.Provider,
		Status: VideoAssetStatusCompleted, UpstreamAssetID: "upstream-completed",
	}
	pending := &VideoAsset{
		PublicAssetID: "asset-cascade-pending", UserID: group.UserID, TokenID: group.TokenID,
		GroupID: group.ID, ChannelID: group.ChannelID, Provider: group.Provider, Status: "pending",
	}
	require.NoError(t, InsertVideoAssetForActiveGroup(group, completed))
	require.NoError(t, InsertVideoAssetForActiveGroup(group, pending))

	claimedGroup, claimed, err := ClaimVideoAssetGroupCascadeDeletion(group.TokenID, group.PublicGroupID, "request-cascade-delete")
	require.NoError(t, err)
	require.True(t, claimed)
	require.Equal(t, VideoAssetGroupStatusActive, claimedGroup.Status)

	storedGroup, found, err := GetVideoAssetGroupByTokenAndPublicID(group.TokenID, group.PublicGroupID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, VideoAssetGroupStatusDeleting, storedGroup.Status)
	assert.Positive(t, storedGroup.CascadeDeleteAt)
	assert.Equal(t, "request-cascade-delete", storedGroup.DeleteRequestID)
	assert.True(t, HasDueVideoAssetGroupCascadeDeletions(common.GetTimestamp()))

	storedCompleted, found, err := GetVideoAssetByTokenAndPublicID(group.TokenID, completed.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, VideoAssetStatusDeleting, storedCompleted.Status)
	storedPending, found, err := GetVideoAssetByTokenAndPublicID(group.TokenID, pending.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "pending", storedPending.Status, "在途创建必须能够继续保存上游素材 ID")

	_, claimed, err = ClaimVideoAssetGroupCascadeDeletion(group.TokenID, group.PublicGroupID, "request-repeat")
	require.NoError(t, err)
	assert.False(t, claimed, "重复删除不能重置后台清理状态")
	lateAsset := &VideoAsset{
		PublicAssetID: "asset-cascade-too-late", UserID: group.UserID, TokenID: group.TokenID,
		GroupID: group.ID, ChannelID: group.ChannelID, Provider: group.Provider, Status: "pending",
	}
	assert.ErrorIs(t, InsertVideoAssetForActiveGroup(group, lateAsset), ErrVideoAssetGroupNotActive)
}

func TestVideoAssetGroupDeleteFailureRestoresPreviousStatus(t *testing.T) {
	resetVideoAssetGroupTestTables(t)

	group := &VideoAssetGroup{
		PublicGroupID: "group-failed-delete",
		UserID:        8,
		TokenID:       808,
		ChannelID:     8001,
		Provider:      VideoAssetProviderTurboVideo,
		Name:          "failed-delete",
		Status:        VideoAssetGroupStatusFailed,
	}
	require.NoError(t, InsertVideoAssetGroup(group))

	claimedGroup, claimed, err := ClaimVideoAssetGroupDeletion(group.TokenID, group.PublicGroupID)
	require.NoError(t, err)
	require.True(t, claimed)
	assert.Equal(t, VideoAssetGroupStatusFailed, claimedGroup.Status)

	restored, err := RestoreVideoAssetGroupAfterDeleteFailure(group.TokenID, group.PublicGroupID, claimedGroup.Status, "upstream rejected")
	require.NoError(t, err)
	require.True(t, restored)

	stored, found, err := GetVideoAssetGroupByTokenAndPublicID(group.TokenID, group.PublicGroupID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, VideoAssetGroupStatusFailed, stored.Status)
	assert.Equal(t, "upstream rejected", stored.Error)
}

func TestVideoAssetListWithoutGroupFilterUsesProjectAndPublicGroupOrder(t *testing.T) {
	resetVideoAssetGroupTestTables(t)

	groups := []*VideoAssetGroup{
		{
			PublicGroupID: "group-z",
			UserID:        6,
			TokenID:       606,
			ChannelID:     6001,
			Provider:      VideoAssetProviderTurboVideo,
			Name:          "z",
			Status:        VideoAssetGroupStatusActive,
		},
		{
			PublicGroupID: "group-a",
			UserID:        6,
			TokenID:       606,
			ChannelID:     6001,
			Provider:      VideoAssetProviderTurboVideo,
			Name:          "a",
			Status:        VideoAssetGroupStatusActive,
		},
		{
			PublicGroupID: "group-other-project",
			UserID:        6,
			TokenID:       606,
			ChannelID:     6001,
			Provider:      VideoAssetProviderTurboVideo,
			Name:          "other",
			ProjectName:   "other-project",
			Status:        VideoAssetGroupStatusActive,
		},
	}
	for _, group := range groups {
		require.NoError(t, InsertVideoAssetGroup(group))
		require.NoError(t, InsertVideoAsset(&VideoAsset{
			PublicAssetID: "asset-" + group.PublicGroupID,
			UserID:        group.UserID,
			TokenID:       group.TokenID,
			GroupID:       group.ID,
			ProjectName:   group.ProjectName,
			ChannelID:     group.ChannelID,
			Provider:      group.Provider,
			AssetType:     "Image",
			Status:        "completed",
			DisplayName:   group.Name,
		}))
	}

	assets, total, err := ListVideoAssetsByTokenAndGroup(VideoAssetGroupAssetListQuery{
		TokenID:     groups[0].TokenID,
		ProjectName: VideoAssetDefaultProjectName,
		GroupType:   VideoAssetGroupTypeAIGC,
		SortBy:      "GroupId",
		SortOrder:   "Asc",
		Limit:       20,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	require.Len(t, assets, 2)
	assert.Equal(t, "asset-group-a", assets[0].PublicAssetID)
	assert.Equal(t, "asset-group-z", assets[1].PublicAssetID)
}

func TestVideoAssetDeleteStateMachinePreventsLateStatusOverwrite(t *testing.T) {
	resetVideoAssetGroupTestTables(t)

	group := &VideoAssetGroup{
		PublicGroupID: "group-asset-delete",
		UserID:        7,
		TokenID:       707,
		ChannelID:     7001,
		Provider:      VideoAssetProviderTurboVideo,
		Name:          "delete",
		Status:        VideoAssetGroupStatusActive,
	}
	require.NoError(t, InsertVideoAssetGroup(group))
	asset := &VideoAsset{
		PublicAssetID:   "asset-delete-state",
		UserID:          group.UserID,
		TokenID:         group.TokenID,
		GroupID:         group.ID,
		ChannelID:       group.ChannelID,
		Provider:        group.Provider,
		Status:          "completed",
		UpstreamAssetID: "upstream-delete-state",
	}
	require.NoError(t, InsertVideoAssetForActiveGroup(group, asset))

	claimedAsset, claimed, err := ClaimVideoAssetDeletion(group.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, claimed)
	assert.Equal(t, "completed", claimedAsset.Status)

	current, secondClaim, err := ClaimVideoAssetDeletion(group.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	assert.False(t, secondClaim)
	require.NotNil(t, current)
	assert.Equal(t, VideoAssetStatusDeleting, current.Status)

	stale := "stale"
	updated, err := UpdateVideoAssetByTokenAndPublicID(group.TokenID, asset.PublicAssetID, VideoAssetUpdate{
		Status:        &stale,
		RequireStatus: common.GetPointer("completed"),
	})
	require.NoError(t, err)
	assert.False(t, updated, "删除声明后，迟到的状态刷新不能覆盖 deleting")

	restored, err := RestoreVideoAssetAfterDeleteFailure(group.TokenID, asset.PublicAssetID, claimedAsset.Status, "upstream rejected")
	require.NoError(t, err)
	require.True(t, restored)
	_, claimed, err = ClaimVideoAssetDeletion(group.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, claimed)
	deleted, err := CompleteVideoAssetDeletion(group.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	assert.True(t, deleted)
	_, found, err := GetVideoAssetByTokenAndPublicID(group.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	assert.False(t, found)
}

func TestVideoAssetDeleteStateMachineAllowsUngroupedFailedAsset(t *testing.T) {
	resetVideoAssetGroupTestTables(t)

	asset := &VideoAsset{
		PublicAssetID: "asset-ungrouped-failed",
		UserID:        7,
		TokenID:       708,
		GroupID:       0,
		ChannelID:     7002,
		Provider:      VideoAssetProviderVVDance,
		Status:        "failed",
		Error:         "InvalidSource: source URL is not reachable",
	}
	require.NoError(t, InsertVideoAsset(asset))

	claimedAsset, claimed, err := ClaimVideoAssetDeletion(asset.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, claimed)
	assert.Equal(t, "failed", claimedAsset.Status)

	deleted, err := CompleteVideoAssetDeletion(asset.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	assert.True(t, deleted)
	_, found, err := GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	assert.False(t, found)
}

func TestRebindActiveVideoAssetGroupUsesExpectedBindingAndRejectsStaleAssetInsert(t *testing.T) {
	resetVideoAssetGroupTestTables(t)
	group := &VideoAssetGroup{
		PublicGroupID: "group-rebind", UserID: 7, TokenID: 709, ChannelID: 7001,
		Provider: VideoAssetProviderTurboVideo, UpstreamGroupID: "upstream-old",
		Name: "campaign", Status: VideoAssetGroupStatusActive,
	}
	require.NoError(t, InsertVideoAssetGroup(group))

	reboundGroup, rebound, err := RebindActiveVideoAssetGroup(group.TokenID, group.PublicGroupID, VideoAssetGroupBinding{
		ChannelID: group.ChannelID, Provider: group.Provider, UpstreamGroupID: group.UpstreamGroupID,
	}, VideoAssetGroupBinding{ChannelID: 7002, Provider: VideoAssetProviderVVDance})
	require.NoError(t, err)
	require.True(t, rebound)
	require.NotNil(t, reboundGroup)
	assert.Equal(t, 7002, reboundGroup.ChannelID)
	assert.Equal(t, VideoAssetProviderVVDance, reboundGroup.Provider)
	assert.Empty(t, reboundGroup.UpstreamGroupID)

	current, rebound, err := RebindActiveVideoAssetGroup(group.TokenID, group.PublicGroupID, VideoAssetGroupBinding{
		ChannelID: group.ChannelID, Provider: group.Provider, UpstreamGroupID: group.UpstreamGroupID,
	}, VideoAssetGroupBinding{ChannelID: 7003, Provider: VideoAssetProviderTurboVideo, UpstreamGroupID: "upstream-new"})
	require.NoError(t, err)
	assert.False(t, rebound, "过期调用不能覆盖已经成功的换绑")
	require.NotNil(t, current)
	assert.Equal(t, 7002, current.ChannelID)
	assert.Equal(t, VideoAssetProviderVVDance, current.Provider)

	staleAsset := &VideoAsset{
		PublicAssetID: "asset-stale-binding", UserID: 7, TokenID: group.TokenID, GroupID: group.ID,
		ChannelID: group.ChannelID, Provider: group.Provider, Status: VideoAssetStatusCompleted,
	}
	err = InsertVideoAssetForActiveGroup(group, staleAsset)
	require.ErrorIs(t, err, ErrVideoAssetGroupBindingChanged)
	_, found, err := GetVideoAssetByTokenAndPublicID(group.TokenID, staleAsset.PublicAssetID)
	require.NoError(t, err)
	assert.False(t, found)

	currentAsset := &VideoAsset{
		PublicAssetID: "asset-current-binding", UserID: 7, TokenID: group.TokenID, GroupID: group.ID,
		ChannelID: current.ChannelID, Provider: current.Provider, Status: VideoAssetStatusCompleted,
	}
	require.NoError(t, InsertVideoAssetForActiveGroup(current, currentAsset))
}

func TestNewVideoAssetGroupIDUsesPublicContract(t *testing.T) {
	first := NewVideoAssetGroupID()
	second := NewVideoAssetGroupID()

	pattern := regexp.MustCompile(`^group-[0-9]{14}-[a-z0-9]{5}$`)
	assert.Regexp(t, pattern, first)
	assert.Regexp(t, pattern, second)
	assert.NotEqual(t, first, second)
}
