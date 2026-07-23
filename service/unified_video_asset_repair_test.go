package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func insertUnifiedTurboRepairFixture(t *testing.T, channelID, tokenID int, sourceURL string) (*model.VideoAssetGroup, *model.VideoAsset) {
	t.Helper()
	group := &model.VideoAssetGroup{
		PublicGroupID:   "group-repair",
		UserID:          7,
		TokenID:         tokenID,
		ChannelID:       channelID,
		Provider:        model.VideoAssetProviderTurboVideo,
		UpstreamGroupID: "upstream-group",
		Name:            "repair-group",
		Status:          model.VideoAssetGroupStatusActive,
	}
	require.NoError(t, model.InsertVideoAssetGroup(group))

	asset := &model.VideoAsset{
		PublicAssetID:    "asset-public",
		UserID:           7,
		TokenID:          tokenID,
		GroupID:          group.ID,
		ChannelID:        channelID,
		Provider:         model.VideoAssetProviderTurboVideo,
		AssetType:        "Image",
		Status:           model.VideoAssetStatusCompleted,
		DisplayName:      "reference",
		SourceURL:        sourceURL,
		UpstreamAssetID:  "asset-old",
		UpstreamAssetURL: "asset://asset-old",
	}
	require.NoError(t, model.InsertVideoAssetForActiveGroup(group, asset))
	return group, asset
}

func prepareExpiredUnifiedTurboRepairCandidate(t *testing.T, asset *model.VideoAsset, candidateID string) {
	t.Helper()
	leaseOwner := "previous-worker"
	leaseUntil := time.Now().Unix() + 60
	_, claimed, err := model.ClaimVideoAssetRepair(
		asset.TokenID,
		asset.PublicAssetID,
		asset.ChannelID,
		asset.Provider,
		asset.UpstreamAssetID,
		asset.BindingVersion,
		leaseOwner,
		leaseUntil,
	)
	require.NoError(t, err)
	require.True(t, claimed)
	marked, err := model.MarkVideoAssetRepairCreateStarted(asset.TokenID, asset.PublicAssetID, leaseOwner, asset.BindingVersion)
	require.NoError(t, err)
	require.True(t, marked)
	saved, err := model.SaveVideoAssetRepairCandidate(asset.TokenID, asset.PublicAssetID, leaseOwner, asset.BindingVersion, "record-new", candidateID, "asset://"+candidateID)
	require.NoError(t, err)
	require.True(t, saved)
	expired, err := model.ExpireVideoAssetRepairLease(asset.TokenID, asset.PublicAssetID, leaseOwner, asset.BindingVersion)
	require.NoError(t, err)
	require.True(t, expired)
}

func TestRepairUnifiedTurboVideoAssetRecreatesPollsAndSwitchesBinding(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 91
		tokenID   = 901
	)
	var createCalls atomic.Int32
	var oldLookupCalls atomic.Int32
	var newLookupCalls atomic.Int32
	var createBody atomic.Value
	createBody.Store("")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-old":
			oldLookupCalls.Add(1)
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			createCalls.Add(1)
			body, _ := io.ReadAll(r.Body)
			createBody.Store(string(body))
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Processing"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-new":
			newLookupCalls.Add(1)
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-success")

	require.Nil(t, repairErr)
	require.True(t, repaired)
	require.Equal(t, int32(1), createCalls.Load())
	require.Equal(t, int32(1), oldLookupCalls.Load())
	require.Equal(t, int32(1), newLookupCalls.Load())
	require.JSONEq(t, `{
		"group_id":"upstream-group",
		"asset_type":"Image",
		"url":"https://cdn.example.com/reference.png",
		"name":"reference"
	}`, createBody.Load().(string))

	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, asset.PublicAssetID, stored.PublicAssetID)
	require.Equal(t, "asset-new", stored.UpstreamAssetID)
	require.Equal(t, "asset://asset-new", stored.UpstreamAssetURL)
	require.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
	require.Equal(t, int64(1), stored.BindingVersion)
	require.Empty(t, stored.RepairLeaseOwner)
	require.Empty(t, stored.RepairUpstreamAssetID)
}

func TestRepairUnifiedTurboVideoAssetFallsBackWhenUpstreamGroupWasRemoved(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 96
		tokenID   = 906
	)
	var createCalls atomic.Int32
	var groupCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-old":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			call := createCalls.Add(1)
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			if call == 1 {
				require.Contains(t, string(body), `"group_id":"upstream-group"`)
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"group not owned: ownership: not found"}`))
				return
			}
			require.Contains(t, string(body), `"group_id":"upstream-group-rebuilt"`)
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Active"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/groups":
			groupCalls.Add(1)
			_, _ = w.Write([]byte(`{"id":"upstream-group-rebuilt"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-missing-group")

	require.Nil(t, repairErr)
	require.True(t, repaired)
	require.Equal(t, int32(2), createCalls.Load())
	require.Equal(t, int32(1), groupCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "asset-new", stored.UpstreamAssetID)
	require.Equal(t, int64(1), stored.BindingVersion)
	storedGroup, found, err := model.GetVideoAssetGroupByTokenAndPublicID(tokenID, "group-repair")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "upstream-group-rebuilt", storedGroup.UpstreamGroupID)
}

func TestRepairUnifiedTurboVideoAssetRetriesLegacyGroupFailureOnce(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 99
		tokenID   = 909
	)
	var createCalls atomic.Int32
	var groupCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-old":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			call := createCalls.Add(1)
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			if call == 1 {
				require.Contains(t, string(body), `"group_id":"upstream-group"`)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"group_id and url are required"}`))
				return
			}
			require.Contains(t, string(body), `"group_id":"upstream-group-rebuilt"`)
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Active"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/groups":
			groupCalls.Add(1)
			_, _ = w.Write([]byte(`{"id":"upstream-group-rebuilt"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")
	require.NoError(t, model.DB.Model(&model.VideoAsset{}).Where("id = ?", asset.ID).Updates(map[string]any{
		"status": model.VideoAssetStatusRepairFailed,
		"error":  legacyTurboGroupRepairFailure,
	}).Error)

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-legacy-group-failure")

	require.Nil(t, repairErr)
	require.True(t, repaired)
	require.Equal(t, int32(2), createCalls.Load())
	require.Equal(t, int32(1), groupCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
	require.Equal(t, "asset-new", stored.UpstreamAssetID)
	require.Equal(t, int64(1), stored.BindingVersion)
}

func TestRepairUnifiedTurboVideoAssetDoesNotRepeatFailedLegacyRetry(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 100
		tokenID   = 910
	)
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-old":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"InvalidParameter.DownloadFailed"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")
	require.NoError(t, model.DB.Model(&model.VideoAsset{}).Where("id = ?", asset.ID).Updates(map[string]any{
		"status": model.VideoAssetStatusRepairFailed,
		"error":  legacyTurboGroupRepairFailure,
	}).Error)
	expected := map[string]string{asset.PublicAssetID: asset.UpstreamAssetID}

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, expected, "request-legacy-retry-failed-1")
	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_reupload_required", repairErr.Code)
	firstCallCount := upstreamCalls.Load()
	require.Equal(t, int32(2), firstCallCount)

	repaired, repairErr = RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, expected, "request-legacy-retry-failed-2")
	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_reupload_required", repairErr.Code)
	require.Equal(t, firstCallCount, upstreamCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusRepairFailed, stored.Status)
	require.Equal(t, legacyTurboGroupRepairRetryFailure, stored.Error)
}

func TestRepairUnifiedTurboVideoAssetSupportsTokenMappedLegacyAsset(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 98
		tokenID   = 908
	)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-legacy-old":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			createCalls.Add(1)
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.NotContains(t, string(body), "group_id")
			_, _ = w.Write([]byte(`{"id":"asset-legacy-new","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	asset := &model.VideoAsset{
		PublicAssetID:    "asset-legacy-public",
		UserID:           7,
		TokenID:          tokenID,
		ChannelID:        channelID,
		Provider:         model.VideoAssetProviderTurboVideo,
		AssetType:        "Image",
		Status:           model.VideoAssetStatusCompleted,
		DisplayName:      "legacy-reference",
		SourceURL:        "https://cdn.example.com/legacy-reference.png",
		UpstreamAssetID:  "asset-legacy-old",
		UpstreamAssetURL: "asset://asset-legacy-old",
	}
	require.NoError(t, model.InsertVideoAsset(asset))

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-legacy-asset")

	require.Nil(t, repairErr)
	require.True(t, repaired)
	require.Equal(t, int32(1), createCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "asset-legacy-new", stored.UpstreamAssetID)
	require.Equal(t, int64(1), stored.BindingVersion)
}

func TestRepairUnifiedTurboVideoAssetUsesTaskFailureWhenLookupStillActive(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 95
		tokenID   = 905
	)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-old":
			_, _ = w.Write([]byte(`{"id":"asset-old","status":"Active"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			createCalls.Add(1)
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-stale-active")

	require.Nil(t, repairErr)
	require.True(t, repaired)
	require.Equal(t, int32(1), createCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "asset-new", stored.UpstreamAssetID)
	require.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
}

func TestRepairUnifiedTurboVideoAssetLookupServerErrorDoesNotCreate(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 96
		tokenID   = 906
	)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			createCalls.Add(1)
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-check-unknown")

	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_repair_check_failed", repairErr.Code)
	require.Zero(t, createCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusCompleted, stored.Status)
}

func TestRepairUnifiedTurboVideoAssetFailedCandidateReleasesLease(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 97
		tokenID   = 907
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-old":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Failed"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-candidate-failed")

	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_reupload_required", repairErr.Code)
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusRepairFailed, stored.Status)
	require.Empty(t, stored.RepairLeaseOwner)
	require.Zero(t, stored.RepairLeaseUntil)
	require.Empty(t, stored.RepairUpstreamAssetID)
}

func TestRepairUnifiedTurboVideoAssetCandidateLookupFailureReleasesLease(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 99
		tokenID   = 909
	)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			createCalls.Add(1)
		}
		http.Error(w, "temporary upstream error", http.StatusInternalServerError)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")
	prepareExpiredUnifiedTurboRepairCandidate(t, asset, "asset-new")

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-candidate-lookup-failed")

	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_repair_in_progress", repairErr.Code)
	require.Zero(t, createCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusRepairing, stored.Status)
	require.Zero(t, stored.RepairLeaseUntil)
	require.Equal(t, "asset-new", stored.RepairUpstreamAssetID)
}

func TestRepairUnifiedTurboVideoAssetMissingCandidateDoesNotCreateAgain(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 100
		tokenID   = 910
	)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			createCalls.Add(1)
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")
	prepareExpiredUnifiedTurboRepairCandidate(t, asset, "asset-new")

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-candidate-missing")

	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_reupload_required", repairErr.Code)
	require.Zero(t, createCalls.Load(), "已经明确失效的候选素材不能再次触发 CreateAsset")
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusRepairFailed, stored.Status)
	require.Empty(t, stored.RepairLeaseOwner)
	require.Zero(t, stored.RepairLeaseUntil)
	require.Empty(t, stored.RepairUpstreamAssetID)

	repaired, repairErr = RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-candidate-missing-again")
	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_reupload_required", repairErr.Code)
	require.Zero(t, createCalls.Load(), "恢复候选明确失效后，后续请求也不能再次触发 CreateAsset")
}

func TestRepairUnifiedTurboVideoAssetWithoutSourceURLDoesNotCreate(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 92
		tokenID   = 902
	)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets" {
			createCalls.Add(1)
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "")

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-no-source")

	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_reupload_required", repairErr.Code)
	require.Zero(t, createCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusRepairFailed, stored.Status)
	require.Empty(t, stored.RepairLeaseOwner)

	repaired, repairErr = RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, map[string]string{
		asset.PublicAssetID: asset.UpstreamAssetID,
	}, "request-repair-no-source-again")
	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_reupload_required", repairErr.Code)
	require.Zero(t, createCalls.Load(), "源地址不可用后，后续请求不能再次触发 CreateAsset")
}

func TestRepairUnifiedTurboVideoAssetUnknownCreateResultIsNotRetried(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 93
		tokenID   = 903
	)
	var createCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets" {
			createCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"code":"InternalError"}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")
	expected := map[string]string{asset.PublicAssetID: asset.UpstreamAssetID}

	repaired, repairErr := RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, expected, "request-repair-unknown-1")
	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_repair_result_unknown", repairErr.Code)
	require.Equal(t, int32(1), createCalls.Load())

	repaired, repairErr = RepairUnifiedTurboVideoAssets(context.Background(), tokenID, channelID, expected, "request-repair-unknown-2")
	require.False(t, repaired)
	require.NotNil(t, repairErr)
	require.Equal(t, "asset_reupload_required", repairErr.Code)
	require.Equal(t, int32(1), createCalls.Load(), "结果未知后不能再次提交 CreateAsset")

	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, model.VideoAssetStatusRepairUnknown, stored.Status)
}

func TestConcurrentRepairUnifiedTurboVideoAssetCreatesOnce(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	const (
		channelID = 94
		tokenID   = 904
	)
	var createCalls atomic.Int32
	createStarted := make(chan struct{})
	releaseCreate := make(chan struct{})
	var releaseCreateOnce sync.Once
	t.Cleanup(func() { releaseCreateOnce.Do(func() { close(releaseCreate) }) })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/assets/asset-old":
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
			if createCalls.Add(1) == 1 {
				close(createStarted)
				<-releaseCreate
			}
			_, _ = w.Write([]byte(`{"id":"asset-new","status":"Active"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, channelID, server.URL, "default", false)
	_, asset := insertUnifiedTurboRepairFixture(t, channelID, tokenID, "https://cdn.example.com/reference.png")
	expected := map[string]string{asset.PublicAssetID: asset.UpstreamAssetID}

	type repairResult struct {
		repaired bool
		err      *UnifiedVideoMaterialError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	results := make(chan repairResult, 2)
	go func() {
		repaired, repairErr := RepairUnifiedTurboVideoAssets(ctx, tokenID, channelID, expected, "request-concurrent-1")
		results <- repairResult{repaired: repaired, err: repairErr}
	}()
	select {
	case <-createStarted:
	case <-ctx.Done():
		t.Fatal("first repair did not reach CreateAsset")
	}
	secondStarted := make(chan struct{})
	go func() {
		close(secondStarted)
		repaired, repairErr := RepairUnifiedTurboVideoAssets(ctx, tokenID, channelID, expected, "request-concurrent-2")
		results <- repairResult{repaired: repaired, err: repairErr}
	}()
	<-secondStarted
	releaseCreateOnce.Do(func() { close(releaseCreate) })

	for range 2 {
		result := <-results
		require.Nil(t, result.err)
		require.True(t, result.repaired)
	}
	require.Equal(t, int32(1), createCalls.Load())
	stored, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, asset.PublicAssetID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "asset-new", stored.UpstreamAssetID)
	require.Equal(t, int64(1), stored.BindingVersion)
}
