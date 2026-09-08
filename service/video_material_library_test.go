package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCrossChannelTaskReusesSharedMaterialLibraryBinding(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			createCalls.Add(1)
			_, _ = w.Write([]byte(`{"id":"target-upstream","status":"Active"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/target-upstream":
			_, _ = w.Write([]byte(`{"id":"target-upstream","status":"Active"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/upstream-shared":
			_, _ = w.Write([]byte(`{"id":"upstream-shared","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	insertUnifiedTurboChannel(t, 92001, server.URL, "default", false)
	insertUnifiedTurboChannel(t, 92002, server.URL, "default", false)
	asset := &model.VideoAsset{
		PublicAssetID: "asset-cross-channel", UserID: 7, TokenID: 92003, ChannelID: 92001,
		Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image", Status: model.VideoAssetStatusCompleted,
		SourceURL: "https://source.example.com/reference.png", UpstreamAssetID: "upstream-shared", UpstreamAssetURL: "asset://upstream-shared",
	}
	require.NoError(t, model.InsertVideoAsset(asset))

	replacements, materialErr := ReuploadUnifiedVideoAssetsForTask(
		context.Background(), 7, asset.TokenID, 92002, []*model.VideoAsset{asset}, "request-cross-channel",
	)

	require.Nil(t, materialErr)
	assert.Equal(t, map[string]string{asset.PublicAssetID: "asset://upstream-shared"}, replacements)
	assert.Zero(t, createCalls.Load())

	replacements, materialErr = ReuploadUnifiedVideoAssetsForTask(
		context.Background(), 7, asset.TokenID, 92002, []*model.VideoAsset{asset}, "request-target-cache",
	)
	require.Nil(t, materialErr)
	assert.Equal(t, map[string]string{asset.PublicAssetID: "asset://upstream-shared"}, replacements)
	assert.Zero(t, createCalls.Load())
	sourceChannel, err := model.GetChannelById(92001, true)
	require.NoError(t, err)
	targetChannel, err := model.GetChannelById(92002, true)
	require.NoError(t, err)
	sourceLibrary, err := resolveVideoMaterialLibrary(sourceChannel, turboVideoMaterialAdapter{})
	require.NoError(t, err)
	targetLibrary, err := resolveVideoMaterialLibrary(targetChannel, turboVideoMaterialAdapter{})
	require.NoError(t, err)
	assert.Equal(t, sourceLibrary.key, targetLibrary.key)
	assert.Equal(t, sourceLibrary.record.ID, targetLibrary.record.ID)
}

func TestChannelsShareMaterialLibraryWhenPhysicalIdentityMatches(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	insertUnifiedTurboChannel(t, 92005, server.URL, "default", false)
	insertUnifiedTurboChannel(t, 92006, server.URL, "default", false)
	first, err := model.GetChannelById(92005, true)
	require.NoError(t, err)
	second, err := model.GetChannelById(92006, true)
	require.NoError(t, err)
	firstLibrary, err := resolveVideoMaterialLibrary(first, turboVideoMaterialAdapter{})
	require.NoError(t, err)
	secondLibrary, err := resolveVideoMaterialLibrary(second, turboVideoMaterialAdapter{})
	require.NoError(t, err)
	assert.Equal(t, firstLibrary.key, secondLibrary.key)
	assert.Equal(t, firstLibrary.record.ID, secondLibrary.record.ID)
	channelIDs, err := model.ListMaterialLibraryChannelIDs(firstLibrary.record.ID, firstLibrary.record.Provider, 92007)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int{92005, 92006, 92007}, channelIDs)
}

func TestMaterialCreateSelectionDeduplicatesChannelsSharingPhysicalLibrary(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	t.Cleanup(server.Close)
	insertUnifiedTurboChannel(t, 92010, server.URL, "default", false)
	insertUnifiedTurboChannel(t, 92011, server.URL, "default", false)
	ctx := newUnifiedVideoMaterialTestContext(t, 92012, "default")

	candidates, materialErr := selectUnifiedVideoMaterialCreateCandidates(ctx, "")

	require.Nil(t, materialErr)
	require.Len(t, candidates, 1)
	assert.Equal(t, 92010, candidates[0].channel.Id)
}

func TestChannelsKeepSeparateMaterialLibrariesWhenPhysicalIdentityDiffers(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	firstServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	secondServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	t.Cleanup(firstServer.Close)
	t.Cleanup(secondServer.Close)
	insertUnifiedTurboChannel(t, 92008, firstServer.URL, "default", false)
	insertUnifiedTurboChannel(t, 92009, secondServer.URL, "default", false)
	first, err := model.GetChannelById(92008, true)
	require.NoError(t, err)
	second, err := model.GetChannelById(92009, true)
	require.NoError(t, err)
	firstLibrary, err := resolveVideoMaterialLibrary(first, turboVideoMaterialAdapter{})
	require.NoError(t, err)
	secondLibrary, err := resolveVideoMaterialLibrary(second, turboVideoMaterialAdapter{})
	require.NoError(t, err)
	assert.NotEqual(t, firstLibrary.key, secondLibrary.key)
}

type capacityBindingTestAdapter struct {
	deleted atomic.Int32
}

func (a *capacityBindingTestAdapter) Provider() string                     { return model.VideoAssetProviderTurboVideo }
func (a *capacityBindingTestAdapter) ValidateChannel(*model.Channel) error { return nil }
func (a *capacityBindingTestAdapter) MaterialLibraryIdentity(*model.Channel) (string, error) {
	return strings.Repeat("9", 64), nil
}
func (a *capacityBindingTestAdapter) CreateGroup(context.Context, *model.Channel, videoMaterialGroupInput) (string, *videoMaterialAdapterError) {
	return "", nil
}
func (a *capacityBindingTestAdapter) DeleteGroup(context.Context, *model.Channel, string) *videoMaterialAdapterError {
	return nil
}
func (a *capacityBindingTestAdapter) CreateAsset(context.Context, *model.Channel, videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	return nil, nil
}
func (a *capacityBindingTestAdapter) RefreshAsset(context.Context, *model.Channel, *model.VideoAsset) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	return nil, nil
}
func (a *capacityBindingTestAdapter) DeleteAsset(_ context.Context, _ *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError {
	if asset != nil && asset.UpstreamAssetID == "cache-upstream" {
		a.deleted.Add(1)
	}
	return nil
}

func TestCapacityCleanupDeletesSharedUpstreamOnceAndStalesAllReferences(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SystemTaskLock{}))
	channel := &model.Channel{Id: 92011, Key: "key", Name: "capacity", Group: "default"}
	require.NoError(t, model.DB.Create(channel).Error)
	adapter := &capacityBindingTestAdapter{}
	library, err := resolveVideoMaterialLibrary(channel, adapter)
	require.NoError(t, err)
	asset := &model.VideoAsset{
		PublicAssetID: "asset-capacity-source", UserID: 7, TokenID: 92012, ChannelID: 92013,
		Provider: model.VideoAssetProviderSeedanceBearer, Status: model.VideoAssetStatusCompleted,
		UpstreamAssetID: "source-upstream", UpstreamAssetURL: "asset://source-upstream",
	}
	require.NoError(t, model.InsertVideoAsset(asset))
	sharedPrimary := &model.VideoAsset{
		PublicAssetID: "asset-capacity-primary", UserID: 8, TokenID: 92015, ChannelID: channel.Id,
		Provider: adapter.Provider(), Status: model.VideoAssetStatusCompleted,
		UpstreamAssetID: "cache-upstream", UpstreamAssetURL: "asset://cache-upstream", LastUsedAt: 1,
	}
	require.NoError(t, model.InsertVideoAsset(sharedPrimary))
	binding := &model.VideoAssetBinding{
		SourceAssetID: asset.PublicAssetID, TargetTokenID: 92014, LibraryKey: library.key,
		MaterialLibraryID: library.record.ID, TargetChannelID: channel.Id, Provider: adapter.Provider(),
		UpstreamAssetID: "cache-upstream", UpstreamAssetURL: "asset://cache-upstream",
		Status: model.VideoAssetBindingStatusActive, LastUsedAt: 1,
	}
	require.NoError(t, model.InsertVideoAssetBinding(binding))

	reclaimed := reclaimVideoMaterialLibraryCapacity(context.Background(), channel, adapter)

	require.True(t, reclaimed)
	assert.EqualValues(t, 1, adapter.deleted.Load())
	storedAsset, found, err := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, model.VideoAssetStatusCompleted, storedAsset.Status)
	storedPrimary, found, err := model.GetVideoAssetByTokenAndPublicID(sharedPrimary.TokenID, sharedPrimary.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, model.VideoAssetStatusStale, storedPrimary.Status)
	storedBinding, found, err := model.GetVideoAssetBinding(asset.PublicAssetID, binding.TargetTokenID, library.key)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, model.VideoAssetBindingStatusStale, storedBinding.Status)
	assert.Empty(t, storedBinding.UpstreamAssetID)
}

func TestRepairTaskAssetBindingRecreatesSnapshotWithoutReplacingPrimary(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets" {
			createCalls.Add(1)
			_, _ = w.Write([]byte(`{"id":"cache-repaired","status":"Active"}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	insertUnifiedTurboChannel(t, 92021, server.URL, "default", false)
	channel, err := model.GetChannelById(92021, true)
	require.NoError(t, err)
	library, err := resolveVideoMaterialLibrary(channel, turboVideoMaterialAdapter{})
	require.NoError(t, err)
	asset := &model.VideoAsset{
		PublicAssetID: "asset-binding-repair", UserID: 7, TokenID: 92022, ChannelID: 92023,
		Provider: model.VideoAssetProviderSeedanceBearer, AssetType: "Image", Status: model.VideoAssetStatusCompleted,
		SourceURL: "https://cdn.example.com/source.png", UpstreamAssetID: "primary-upstream",
		UpstreamAssetURL: "asset://primary-upstream",
	}
	require.NoError(t, model.InsertVideoAsset(asset))
	binding := &model.VideoAssetBinding{
		SourceAssetID: asset.PublicAssetID, TargetTokenID: 92024, LibraryKey: library.key,
		MaterialLibraryID: library.record.ID, TargetChannelID: channel.Id, Provider: model.VideoAssetProviderTurboVideo,
		UpstreamAssetID: "cache-missing", UpstreamAssetURL: "asset://cache-missing", Status: model.VideoAssetBindingStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetBinding(binding))

	repaired, repairErr := RepairUnifiedVideoAssetBindingsForTask(
		context.Background(), asset.UserID, binding.TargetTokenID, channel.Id,
		map[string]string{asset.PublicAssetID: binding.UpstreamAssetID}, "request-binding-repair",
	)

	require.Nil(t, repairErr)
	require.True(t, repaired)
	assert.EqualValues(t, 1, createCalls.Load())
	storedAsset, found, err := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "primary-upstream", storedAsset.UpstreamAssetID)
	storedBinding, found, err := model.GetVideoAssetBinding(asset.PublicAssetID, binding.TargetTokenID, library.key)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, model.VideoAssetBindingStatusActive, storedBinding.Status)
	assert.Equal(t, "cache-repaired", storedBinding.UpstreamAssetID)
}
