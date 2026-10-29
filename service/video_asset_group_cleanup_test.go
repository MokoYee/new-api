package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnifiedVideoAssetGroupCascadeDeletionReturnsBeforeUpstreamCleanup(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var (
		mu    sync.Mutex
		calls []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)
	insertUnifiedTurboChannel(t, 2101, server.URL, "default", false)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 2101).Update("status", common.ChannelStatusManuallyDisabled).Error)

	group := &model.VideoAssetGroup{
		PublicGroupID: "group-async-delete", UserID: 7, TokenID: 8101, ChannelID: 2101,
		Provider: model.VideoAssetProviderTurboVideo, UpstreamGroupID: "upstream-group",
		Name: "async-delete", Status: model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	for index, upstreamID := range []string{"upstream-asset-a", "upstream-asset-b"} {
		asset := &model.VideoAsset{
			PublicAssetID: "asset-async-delete-" + string(rune('a'+index)), UserID: group.UserID,
			TokenID: group.TokenID, GroupID: group.ID, ChannelID: group.ChannelID,
			Provider: group.Provider, Status: model.VideoAssetStatusCompleted,
			UpstreamAssetID: upstreamID, UpstreamAssetURL: model.VideoAssetURLPrefix + upstreamID,
		}
		require.NoError(t, model.InsertVideoAssetForActiveGroup(group, asset))
	}
	ctx := newUnifiedVideoMaterialTestContext(t, group.TokenID, "default")
	ctx.Set(common.RequestIdKey, "request-async-delete")

	require.Nil(t, RequestUnifiedVideoAssetGroupCascadeDeletion(ctx, group.PublicGroupID, ""))
	mu.Lock()
	assert.Empty(t, calls, "客户响应前不能等待任何上游删除")
	mu.Unlock()

	storedGroup, found, err := model.GetVideoAssetGroupByTokenAndPublicID(group.TokenID, group.PublicGroupID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, model.VideoAssetGroupStatusDeleting, storedGroup.Status)
	assert.Equal(t, "request-async-delete", storedGroup.DeleteRequestID)
	_, materialErr := GetUnifiedVideoAssetGroup(ctx, group.PublicGroupID, "")
	require.NotNil(t, materialErr)
	assert.Equal(t, http.StatusNotFound, materialErr.StatusCode)
	_, materialErr = GetUnifiedVideoAssetForUnifiedAPI(ctx, "asset-async-delete-a", "")
	require.NotNil(t, materialErr)
	assert.Equal(t, http.StatusNotFound, materialErr.StatusCode)

	summary, err := RunVideoAssetGroupCleanupOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, summary.GroupsCompleted)
	assert.Equal(t, 2, summary.AssetsDeleted)
	_, found, err = model.GetVideoAssetGroupByTokenAndPublicID(group.TokenID, group.PublicGroupID)
	require.NoError(t, err)
	assert.False(t, found)
	mu.Lock()
	assert.Equal(t, []string{
		"DELETE /api/v1/assets/upstream-asset-a",
		"DELETE /api/v1/assets/upstream-asset-b",
		"DELETE /api/v1/groups/upstream-group",
	}, calls)
	mu.Unlock()
	require.Nil(t, RequestUnifiedVideoAssetGroupCascadeDeletion(ctx, group.PublicGroupID, ""), "已删除素材组必须幂等返回成功")
}

func TestUnifiedVideoAssetGroupCascadeDeletionWaitsForInflightAssetBinding(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)
	insertUnifiedTurboChannel(t, 2102, server.URL, "default", false)
	group := &model.VideoAssetGroup{
		PublicGroupID: "group-inflight-delete", UserID: 7, TokenID: 8102, ChannelID: 2102,
		Provider: model.VideoAssetProviderTurboVideo, UpstreamGroupID: "upstream-inflight-group",
		Name: "inflight", Status: model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	asset := &model.VideoAsset{
		PublicAssetID: "asset-inflight-delete", UserID: group.UserID, TokenID: group.TokenID,
		GroupID: group.ID, ChannelID: group.ChannelID, Provider: group.Provider, Status: "pending",
	}
	require.NoError(t, model.InsertVideoAssetForActiveGroup(group, asset))
	ctx := newUnifiedVideoMaterialTestContext(t, group.TokenID, "default")

	require.Nil(t, RequestUnifiedVideoAssetGroupCascadeDeletion(ctx, group.PublicGroupID, ""))
	// 在途素材虽然保留 pending 以接收上游 ID，客户详情也必须立即隐藏。
	_, materialErr := GetUnifiedVideoAssetForUnifiedAPI(ctx, asset.PublicAssetID, "")
	require.NotNil(t, materialErr)
	assert.Equal(t, http.StatusNotFound, materialErr.StatusCode)
	summary, err := RunVideoAssetGroupCleanupOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, summary.GroupsDeferred)
	assert.Zero(t, calls)

	updated, err := model.UpdateVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID, model.VideoAssetUpdate{
		Status:           common.GetPointer(model.VideoAssetStatusCompleted),
		UpstreamAssetID:  common.GetPointer("upstream-inflight-asset"),
		UpstreamAssetURL: common.GetPointer("asset://upstream-inflight-asset"),
		RequireStatus:    common.GetPointer("pending"),
	})
	require.NoError(t, err)
	require.True(t, updated)
	require.NoError(t, model.ScheduleVideoAssetGroupCascadeDeletion(group.ID, 0, common.GetTimestamp(), ""))

	summary, err = RunVideoAssetGroupCleanupOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, summary.GroupsCompleted)
	assert.Equal(t, 1, summary.AssetsDeleted)
	assert.Equal(t, 2, calls, "应先删除刚完成的素材，再删除上游素材组")
}

func TestUnifiedVideoAssetGroupCascadeDeletionIgnoresUpstreamErrors(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	assetDeleteCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/assets/upstream-retry-asset" {
			assetDeleteCalls++
		}
		http.Error(w, `{"error":"temporarily unavailable"}`, http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	insertUnifiedTurboChannel(t, 2103, server.URL, "default", false)

	group := &model.VideoAssetGroup{
		PublicGroupID: "group-retry-delete", UserID: 7, TokenID: 8103, ChannelID: 2103,
		Provider: model.VideoAssetProviderTurboVideo, UpstreamGroupID: "upstream-retry-group",
		Name: "retry", Status: model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))
	asset := &model.VideoAsset{
		PublicAssetID: "asset-retry-delete", UserID: group.UserID, TokenID: group.TokenID,
		GroupID: group.ID, ChannelID: group.ChannelID, Provider: group.Provider,
		Status: model.VideoAssetStatusCompleted, UpstreamAssetID: "upstream-retry-asset",
	}
	require.NoError(t, model.InsertVideoAssetForActiveGroup(group, asset))
	ctx := newUnifiedVideoMaterialTestContext(t, group.TokenID, "default")

	legacyErr := DeleteUnifiedVideoAssetGroup(ctx, group.PublicGroupID, "")
	require.NotNil(t, legacyErr)
	assert.Equal(t, "asset_group_not_empty", legacyErr.Code, "专属兼容接口继续要求先删除组内素材")
	require.Nil(t, RequestUnifiedVideoAssetGroupCascadeDeletion(ctx, group.PublicGroupID, ""))
	summary, err := RunVideoAssetGroupCleanupOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, summary.GroupsCompleted)
	assert.Equal(t, 1, summary.AssetsDeleted)
	assert.Zero(t, summary.GroupsDeferred)
	_, found, err := model.GetVideoAssetGroupByTokenAndPublicID(group.TokenID, group.PublicGroupID)
	require.NoError(t, err)
	assert.False(t, found)
	_, found, err = model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	assert.False(t, found)

	summary, err = RunVideoAssetGroupCleanupOnce(context.Background())
	require.NoError(t, err)
	assert.Zero(t, summary.GroupsScanned)
	assert.Equal(t, 1, assetDeleteCalls, "上游失败后不再反复删除")
}
