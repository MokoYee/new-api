/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
package service

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"golang.org/x/sync/errgroup"
)

const (
	taskVideoAssetTransferConcurrency  = 4
	taskVideoAssetTransferPollTimeout  = 15 * time.Second
	taskVideoAssetTransferPollInterval = 300 * time.Millisecond
	taskVideoAssetTransferRetryDelay   = 500 * time.Millisecond
)

// ReuploadUnifiedVideoAssetsForTask 将同一用户其他 Token 的素材按需绑定到目标渠道。
// 源素材仍由原 Token 持有，目标上游绑定保存到内部缓存，避免每次任务重复上传。
func ReuploadUnifiedVideoAssetsForTask(ctx context.Context, userID, tokenID, targetChannelID int, sources []*model.VideoAsset, requestID string) (map[string]string, *UnifiedVideoMaterialError) {
	if ctx == nil {
		ctx = context.Background()
	}
	if userID <= 0 || tokenID <= 0 || targetChannelID <= 0 || len(sources) == 0 || len(sources) > maxUnifiedVideoAssetRepairsPerTask {
		return nil, invalidUnifiedVideoMaterialRequest(fmt.Errorf("invalid task asset transfer request"))
	}
	uniqueSources := make([]*model.VideoAsset, 0, len(sources))
	seen := make(map[string]struct{}, len(sources))
	for _, source := range sources {
		if source == nil {
			return nil, invalidUnifiedVideoMaterialRequest(fmt.Errorf("task asset transfer source is missing"))
		}
		publicAssetID := model.NormalizeVideoAssetID(source.PublicAssetID)
		if publicAssetID == "" || source.UserID != userID || !IsUnifiedVideoMaterialProvider(source.Provider) {
			return nil, newUnifiedVideoMaterialError("asset_not_found", "The asset does not exist or is not accessible.", http.StatusNotFound, nil)
		}
		if _, exists := seen[publicAssetID]; exists {
			continue
		}
		seen[publicAssetID] = struct{}{}
		uniqueSources = append(uniqueSources, source)
	}
	if len(uniqueSources) == 0 {
		return nil, invalidUnifiedVideoMaterialRequest(fmt.Errorf("task asset transfer source is empty"))
	}
	targetChannel, err := model.GetChannelById(targetChannelID, true)
	if err != nil || targetChannel == nil || targetChannel.Status != common.ChannelStatusEnabled || targetChannel.ChannelInfo.IsMultiKey {
		return nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, err)
	}
	targetAdapter := videoMaterialAdapterForChannel(targetChannel)
	if targetAdapter == nil {
		return nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, nil)
	}
	if err := targetAdapter.ValidateChannel(targetChannel); err != nil {
		return nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, err)
	}
	libraryKey, err := targetAdapter.MaterialLibraryIdentity(targetChannel)
	if err != nil {
		return nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, err)
	}

	transferContext := WithUnifiedVideoMaterialUpstreamLogging(ctx, "TaskAssetTransfer")
	requestID = strings.TrimSpace(requestID)
	results := make(map[string]string, len(uniqueSources))
	var resultMu sync.Mutex
	var firstErr *UnifiedVideoMaterialError
	var group errgroup.Group
	group.SetLimit(taskVideoAssetTransferConcurrency)
	for _, source := range uniqueSources {
		source := source
		group.Go(func() error {
			binding, _, transferErr := transferOneUnifiedVideoAssetForTask(transferContext, targetChannel, targetAdapter, source, tokenID, libraryKey, requestID)
			if transferErr != nil {
				resultMu.Lock()
				if firstErr == nil {
					firstErr = transferErr
				}
				resultMu.Unlock()
				return nil
			}
			publicAssetID := model.NormalizeVideoAssetID(source.PublicAssetID)
			upstreamURL := taskVideoAssetUpstreamURL(binding)
			if upstreamURL == "" {
				resultMu.Lock()
				if firstErr == nil {
					firstErr = newUnifiedVideoMaterialError("asset_repair_result_unknown", "The transferred asset identity is unknown. Please retry the video task later.", http.StatusBadGateway, nil)
				}
				resultMu.Unlock()
				return nil
			}
			resultMu.Lock()
			results[publicAssetID] = upstreamURL
			resultMu.Unlock()
			return nil
		})
	}
	_ = group.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return results, nil
}

func transferOneUnifiedVideoAssetForTask(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, source *model.VideoAsset, targetTokenID int, libraryKey, requestID string) (*videoMaterialAssetBinding, *model.VideoAsset, *UnifiedVideoMaterialError) {
	logTaskVideoAssetTransfer(ctx, requestID, source, targetTokenID, channel, "started", "", "")
	if !strings.EqualFold(strings.TrimSpace(source.Status), model.VideoAssetStatusCompleted) {
		return nil, nil, newUnifiedVideoMaterialError("asset_not_ready", "The source asset is not completed and cannot be transferred.", http.StatusConflict, nil)
	}
	sourceURL, err := validateUnifiedVideoMaterialURL(source.SourceURL)
	if err != nil {
		return nil, nil, newUnifiedVideoMaterialError("asset_reupload_required", "The source asset URL is unavailable. Please upload the asset again.", http.StatusConflict, err)
	}
	binding, probe, transferErr := getOrCreateTaskVideoAssetBinding(ctx, channel, adapter, source, targetTokenID, libraryKey, videoMaterialAssetInput{
		Name:      source.DisplayName,
		URL:       sourceURL,
		AssetType: source.AssetType,
	}, requestID)
	if transferErr != nil {
		result := "failed"
		if transferErr.Code == "asset_repair_in_progress" {
			result = "in_progress"
		}
		logTaskVideoAssetTransfer(ctx, requestID, source, targetTokenID, channel, result, "", transferErr.Code)
		return nil, probe, transferErr
	}
	logTaskVideoAssetTransfer(ctx, requestID, source, targetTokenID, channel, "completed", binding.UpstreamAssetID, "")
	return binding, probe, nil
}

func getOrCreateTaskVideoAssetBinding(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, source *model.VideoAsset, targetTokenID int, libraryKey string, input videoMaterialAssetInput, requestID string) (*videoMaterialAssetBinding, *model.VideoAsset, *UnifiedVideoMaterialError) {
	publicAssetID := model.NormalizeVideoAssetID(source.PublicAssetID)
	cached, found, err := model.GetVideoAssetBinding(publicAssetID, targetTokenID, libraryKey)
	var bindingErr *UnifiedVideoMaterialError
	if err != nil {
		return nil, nil, unifiedVideoMaterialStorageError("asset_binding_lookup_failed", "The target asset binding could not be queried. Please try again later.", err)
	}
	if !found {
		cached = &model.VideoAssetBinding{
			SourceAssetID:   publicAssetID,
			TargetTokenID:   targetTokenID,
			LibraryKey:      libraryKey,
			TargetChannelID: channel.Id,
			Provider:        adapter.Provider(),
			Status:          model.VideoAssetBindingStatusCreating,
		}
		if insertErr := model.InsertVideoAssetBinding(cached); insertErr != nil {
			cached, found, err = model.GetVideoAssetBinding(publicAssetID, targetTokenID, libraryKey)
			if err != nil {
				return nil, nil, unifiedVideoMaterialStorageError("asset_binding_lookup_failed", "The target asset binding could not be queried. Please try again later.", err)
			}
			if !found || cached == nil {
				return nil, nil, unifiedVideoMaterialStorageError("asset_binding_create_failed", "The target asset binding could not be saved. Please try again later.", insertErr)
			}
		}
	}

	owner := strings.TrimSpace(requestID)
	if owner == "" {
		owner = "task-asset-binding"
	}
	owner += ":" + strings.ToLower(common.GetRandomString(12))
	if len(owner) > 128 {
		owner = owner[len(owner)-128:]
	}
	deadline := time.Now().Add(taskVideoAssetTransferPollTimeout)
	for {
		if cached.Status == model.VideoAssetBindingStatusUnknown {
			return nil, nil, newUnifiedVideoMaterialError("asset_repair_result_unknown", "The target asset transfer result is unknown. Please retry the video task later.", http.StatusBadGateway, nil)
		}
		if cached.Status == model.VideoAssetBindingStatusActive && model.IsVideoAssetBindingCandidate(cached) {
			probe := taskVideoAssetBindingProbe(source, targetTokenID, channel, adapter.Provider(), taskVideoAssetBindingFromModel(cached))
			refreshed, adapterErr := adapter.RefreshAsset(ctx, channel, probe)
			if adapterErr != nil {
				if !adapterErr.NotFound {
					return nil, probe, taskVideoAssetTransferAdapterError(adapterErr)
				}
				if _, staleErr := model.MarkVideoAssetBindingStale(cached.ID, cached.UpstreamAssetID, adapterErr.UpstreamCode, adapterErr.UpstreamMessage); staleErr != nil {
					return nil, probe, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be updated. Please try again later.", staleErr)
				}
				cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, libraryKey)
				if bindingErr != nil {
					return nil, nil, bindingErr
				}
				continue
			}
			if refreshed == nil || model.NormalizeVideoAssetID(refreshed.UpstreamAssetID) == "" {
				return nil, probe, newUnifiedVideoMaterialError("asset_repair_result_unknown", "The target asset binding result is unknown. Please retry the video task later.", http.StatusBadGateway, nil)
			}
			refreshed = mergeTaskVideoAssetBinding(cached, refreshed)
			if taskVideoAssetBindingFailed(refreshed) {
				if _, staleErr := model.MarkVideoAssetBindingStale(cached.ID, cached.UpstreamAssetID, refreshed.ErrorCode, refreshed.Error); staleErr != nil {
					return nil, probe, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be updated. Please try again later.", staleErr)
				}
				cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, libraryKey)
				if bindingErr != nil {
					return nil, nil, bindingErr
				}
				continue
			}
			if taskVideoAssetBindingReady(refreshed) {
				updated, updateErr := model.UpdateVideoAssetBindingVerification(cached.ID, channel.Id, adapter.Provider(), cached.UpstreamAssetID, refreshed.UpstreamRecordID, refreshed.UpstreamAssetID, refreshed.UpstreamAssetURL, model.VideoAssetBindingStatusActive, refreshed.RawResponse, refreshed.ErrorCode, refreshed.Error, 0)
				if updateErr != nil {
					return nil, probe, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be updated. Please try again later.", updateErr)
				}
				if updated {
					return refreshed, probe, nil
				}
				cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, libraryKey)
				if bindingErr != nil {
					return nil, nil, bindingErr
				}
				continue
			}
			updated, updateErr := model.UpdateVideoAssetBindingVerification(cached.ID, channel.Id, adapter.Provider(), cached.UpstreamAssetID, refreshed.UpstreamRecordID, refreshed.UpstreamAssetID, refreshed.UpstreamAssetURL, model.VideoAssetBindingStatusPending, refreshed.RawResponse, refreshed.ErrorCode, refreshed.Error, refreshed.NextPollAt)
			if updateErr != nil {
				return nil, probe, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be updated. Please try again later.", updateErr)
			}
			if !updated {
				cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, libraryKey)
				if bindingErr != nil {
					return nil, nil, bindingErr
				}
				continue
			}
			cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, libraryKey)
			if bindingErr != nil {
				return nil, nil, bindingErr
			}
			continue
		}

		claimed, claimedOK, claimErr := model.ClaimVideoAssetBinding(cached.ID, channel.Id, adapter.Provider(), owner, common.GetTimestamp()+int64(unifiedVideoAssetRepairLeaseDuration/time.Second))
		if claimErr != nil {
			return nil, nil, unifiedVideoMaterialStorageError("asset_binding_claim_failed", "The target asset binding could not be claimed. Please try again later.", claimErr)
		}
		if claimedOK {
			if model.IsVideoAssetBindingCandidate(claimed) {
				binding := taskVideoAssetBindingFromModel(claimed)
				candidateProbe := taskVideoAssetBindingProbe(source, targetTokenID, channel, adapter.Provider(), binding)
				completed, recreate, waitErr := waitAndPersistTaskVideoAssetBinding(ctx, channel, adapter, claimed, owner, source, targetTokenID, binding)
				if waitErr != nil {
					return nil, candidateProbe, waitErr
				}
				if recreate {
					cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, libraryKey)
					if bindingErr != nil {
						return nil, nil, bindingErr
					}
					continue
				}
				return completed, taskVideoAssetBindingProbe(source, targetTokenID, channel, adapter.Provider(), completed), nil
			}

			resolvedInput, fallbackErr := ensureVideoMaterialFallbackAssetGroup(ctx, adapter, channel, targetTokenID, input)
			if fallbackErr != nil {
				_, _ = model.ReleaseVideoAssetBindingLease(claimed.ID, owner)
				return nil, nil, fallbackErr
			}
			started, startErr := model.MarkVideoAssetBindingCreateStarted(claimed.ID, owner)
			if startErr != nil {
				return nil, nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", startErr)
			}
			if !started {
				_, _ = model.ReleaseVideoAssetBindingLease(claimed.ID, owner)
				return nil, nil, newUnifiedVideoMaterialError("asset_repair_result_unknown", "The target asset transfer result is unknown. Please retry the video task later.", http.StatusBadGateway, nil)
			}
			created, adapterErr := createVideoMaterialAssetWithRetry(ctx, adapter, channel, resolvedInput)
			if adapterErr != nil && isTaskVideoAssetTransferRateLimit(adapterErr) {
				logTaskVideoAssetTransfer(ctx, requestID, source, targetTokenID, channel, "retry", adapterErr.UpstreamCode, "rate_limited")
				if retryErr := waitTaskVideoAssetTransferRetry(ctx); retryErr != nil {
					_, _ = model.ReleaseVideoAssetBindingLease(claimed.ID, owner)
					return nil, nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset channel is busy. Please retry the video task later.", http.StatusConflict, retryErr)
				}
				created, adapterErr = createVideoMaterialAssetWithRetry(withUnifiedVideoMaterialReplayLogging(ctx), adapter, channel, resolvedInput)
			}
			if adapterErr != nil {
				status := model.VideoAssetBindingStatusFailed
				clearCandidate := true
				if adapterErr.OutcomeUnknown {
					status = model.VideoAssetBindingStatusUnknown
					clearCandidate = false
				}
				if _, saveErr := model.FailVideoAssetBinding(claimed.ID, owner, status, adapterErr.UpstreamCode, adapterErr.Error(), clearCandidate); saveErr != nil {
					return nil, nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", saveErr)
				}
				return nil, nil, taskVideoAssetTransferAdapterError(adapterErr)
			}
			if created == nil || model.NormalizeVideoAssetID(created.UpstreamAssetID) == "" {
				_, _ = model.FailVideoAssetBinding(claimed.ID, owner, model.VideoAssetBindingStatusUnknown, "", "upstream asset identity is missing", false)
				return nil, nil, newUnifiedVideoMaterialError("asset_repair_result_unknown", "The target asset transfer result is unknown. Please retry the video task later.", http.StatusBadGateway, nil)
			}
			created = mergeTaskVideoAssetBinding(claimed, created)
			saved, saveErr := model.SaveVideoAssetBindingCandidate(claimed.ID, owner, created.UpstreamRecordID, created.UpstreamAssetID, created.UpstreamAssetURL, created.RawResponse, created.ErrorCode, created.Error, created.NextPollAt)
			if saveErr != nil {
				return nil, nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", saveErr)
			}
			if !saved {
				return nil, nil, newUnifiedVideoMaterialError("asset_repair_result_unknown", "The target asset transfer result is unknown. Please retry the video task later.", http.StatusBadGateway, nil)
			}
			completed, recreate, waitErr := waitAndPersistTaskVideoAssetBinding(ctx, channel, adapter, claimed, owner, source, targetTokenID, created)
			if waitErr != nil {
				return nil, taskVideoAssetBindingProbe(source, targetTokenID, channel, adapter.Provider(), created), waitErr
			}
			if recreate {
				cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, libraryKey)
				if bindingErr != nil {
					return nil, nil, bindingErr
				}
				continue
			}
			return completed, taskVideoAssetBindingProbe(source, targetTokenID, channel, adapter.Provider(), completed), nil
		}

		if !time.Now().Before(deadline) {
			return nil, nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset is still being restored. Please retry the video task later.", http.StatusConflict, nil)
		}
		timer := time.NewTimer(taskVideoAssetTransferPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset is still being restored. Please retry the video task later.", http.StatusConflict, ctx.Err())
		case <-timer.C:
		}
		cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, libraryKey)
		if bindingErr != nil {
			return nil, nil, bindingErr
		}
	}
}

func reloadVideoAssetBinding(publicAssetID string, targetTokenID int, libraryKey string) (*model.VideoAssetBinding, *UnifiedVideoMaterialError) {
	binding, found, err := model.GetVideoAssetBinding(publicAssetID, targetTokenID, libraryKey)
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_binding_lookup_failed", "The target asset binding could not be queried. Please try again later.", err)
	}
	if !found || binding == nil {
		return nil, unifiedVideoMaterialStorageError("asset_binding_lookup_failed", "The target asset binding could not be queried. Please try again later.", fmt.Errorf("target asset binding disappeared"))
	}
	return binding, nil
}

func taskVideoAssetBindingFromModel(binding *model.VideoAssetBinding) *videoMaterialAssetBinding {
	if binding == nil {
		return nil
	}
	return &videoMaterialAssetBinding{
		UpstreamRecordID: binding.UpstreamRecordID,
		UpstreamAssetID:  binding.UpstreamAssetID,
		UpstreamAssetURL: binding.UpstreamAssetURL,
		Status:           binding.Status,
		RawResponse:      binding.RawResponse,
		ErrorCode:        binding.ErrorCode,
		Error:            binding.Error,
		NextPollAt:       binding.NextPollAt,
	}
}

func mergeTaskVideoAssetBinding(cached *model.VideoAssetBinding, binding *videoMaterialAssetBinding) *videoMaterialAssetBinding {
	if binding == nil {
		return nil
	}
	merged := *binding
	if strings.TrimSpace(merged.UpstreamRecordID) == "" && cached != nil {
		merged.UpstreamRecordID = cached.UpstreamRecordID
	}
	if strings.TrimSpace(merged.UpstreamAssetURL) == "" && model.NormalizeVideoAssetID(merged.UpstreamAssetID) != "" {
		merged.UpstreamAssetURL = model.VideoAssetURLPrefix + model.NormalizeVideoAssetID(merged.UpstreamAssetID)
	}
	return &merged
}

func taskVideoAssetBindingProbe(source *model.VideoAsset, targetTokenID int, channel *model.Channel, provider string, binding *videoMaterialAssetBinding) *model.VideoAsset {
	if source == nil || channel == nil || binding == nil {
		return nil
	}
	probe := *source
	probe.TokenID = targetTokenID
	probe.ChannelID = channel.Id
	probe.Provider = provider
	probe.UpstreamRecordID = binding.UpstreamRecordID
	probe.UpstreamAssetID = binding.UpstreamAssetID
	probe.UpstreamAssetURL = binding.UpstreamAssetURL
	probe.Status = binding.Status
	return &probe
}

func waitAndPersistTaskVideoAssetBinding(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, cached *model.VideoAssetBinding, owner string, source *model.VideoAsset, targetTokenID int, binding *videoMaterialAssetBinding) (*videoMaterialAssetBinding, bool, *UnifiedVideoMaterialError) {
	deadline := time.Now().Add(taskVideoAssetTransferPollTimeout)
	binding = mergeTaskVideoAssetBinding(cached, binding)
	for {
		if taskVideoAssetBindingReady(binding) {
			saved, err := model.CompleteVideoAssetBinding(cached.ID, owner, binding.UpstreamRecordID, binding.UpstreamAssetID, binding.UpstreamAssetURL, binding.RawResponse, binding.ErrorCode, binding.Error)
			if err != nil {
				return nil, false, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", err)
			}
			if !saved {
				return nil, false, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", fmt.Errorf("target asset binding completion CAS was not applied"))
			}
			binding.Status = model.VideoAssetBindingStatusActive
			return binding, false, nil
		}
		if taskVideoAssetBindingFailed(binding) {
			saved, err := model.FailVideoAssetBinding(cached.ID, owner, model.VideoAssetBindingStatusFailed, binding.ErrorCode, binding.Error, true)
			if err != nil {
				return nil, false, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", err)
			}
			if !saved {
				return nil, false, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", fmt.Errorf("target asset binding failure CAS was not applied"))
			}
			return nil, true, nil
		}
		if !time.Now().Before(deadline) {
			_, _ = model.ReleaseVideoAssetBindingLease(cached.ID, owner)
			return nil, false, newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset is still being restored. Please retry the video task later.", http.StatusConflict, nil)
		}

		probe := taskVideoAssetBindingProbe(source, targetTokenID, channel, adapter.Provider(), binding)
		refreshed, adapterErr := adapter.RefreshAsset(ctx, channel, probe)
		if adapterErr != nil {
			if adapterErr.NotFound {
				saved, saveErr := model.FailVideoAssetBinding(cached.ID, owner, model.VideoAssetBindingStatusFailed, adapterErr.UpstreamCode, adapterErr.UpstreamMessage, true)
				if saveErr != nil {
					return nil, false, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", saveErr)
				}
				if !saved {
					return nil, false, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", fmt.Errorf("target asset binding missing-state CAS was not applied"))
				}
				return nil, true, nil
			}
			_, _ = model.ReleaseVideoAssetBindingLease(cached.ID, owner)
			return nil, false, taskVideoAssetTransferAdapterError(adapterErr)
		}
		if refreshed != nil {
			binding = mergeTaskVideoAssetBinding(cached, refreshed)
			saved, saveErr := model.SaveVideoAssetBindingCandidate(cached.ID, owner, binding.UpstreamRecordID, binding.UpstreamAssetID, binding.UpstreamAssetURL, binding.RawResponse, binding.ErrorCode, binding.Error, binding.NextPollAt)
			if saveErr != nil {
				return nil, false, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", saveErr)
			}
			if !saved {
				return nil, false, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", fmt.Errorf("target asset binding candidate CAS was not applied"))
			}
		}
		timer := time.NewTimer(taskVideoAssetTransferPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			_, _ = model.ReleaseVideoAssetBindingLease(cached.ID, owner)
			return nil, false, newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset is still being restored. Please retry the video task later.", http.StatusConflict, ctx.Err())
		case <-timer.C:
		}
	}
}

func taskVideoAssetTransferAdapterError(adapterErr *videoMaterialAdapterError) *UnifiedVideoMaterialError {
	if adapterErr == nil {
		return newUnifiedVideoMaterialError("asset_repair_result_unknown", "The target asset transfer result is unknown. Please retry the video task later.", http.StatusBadGateway, nil)
	}
	if adapterErr.OutcomeUnknown {
		return newUnifiedVideoMaterialError("asset_repair_result_unknown", "The target asset transfer result is unknown. Please retry the video task later.", http.StatusBadGateway, adapterErr)
	}
	return unifiedVideoMaterialUpstreamError("asset_repair_failed", "The source asset could not be transferred to the target channel.", adapterErr)
}

func taskVideoAssetBindingReady(binding *videoMaterialAssetBinding) bool {
	if binding == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(binding.Status)) {
	case model.VideoAssetStatusCompleted, "active", "success", "succeeded":
		return model.NormalizeVideoAssetID(binding.UpstreamAssetID) != ""
	default:
		return false
	}
}

func taskVideoAssetBindingFailed(binding *videoMaterialAssetBinding) bool {
	if binding == nil {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(binding.Status)) {
	case "failed", model.VideoAssetStatusStale, model.VideoAssetStatusRepairFailed, model.VideoAssetStatusDeleted:
		return true
	default:
		return false
	}
}

func taskVideoAssetUpstreamURL(binding *videoMaterialAssetBinding) string {
	if binding == nil {
		return ""
	}
	if upstreamAssetID := model.NormalizeVideoAssetID(binding.UpstreamAssetID); upstreamAssetID != "" {
		return model.VideoAssetURLPrefix + upstreamAssetID
	}
	return ""
}

func isTaskVideoAssetTransferRateLimit(err *videoMaterialAdapterError) bool {
	if err == nil || err.OutcomeUnknown {
		return false
	}
	if err.StatusCode == http.StatusTooManyRequests {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(err.UpstreamCode)) {
	case "quotawriteqpmexceeded", "ratelimitexceeded", "toomanyrequests":
		return true
	default:
		return false
	}
}

func waitTaskVideoAssetTransferRetry(ctx context.Context) error {
	timer := time.NewTimer(taskVideoAssetTransferRetryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func logTaskVideoAssetTransfer(ctx context.Context, requestID string, source *model.VideoAsset, targetTokenID int, channel *model.Channel, result, upstreamAssetID, reason string) {
	if source == nil || channel == nil {
		return
	}
	logger.LogInfo(ctx, fmt.Sprintf(
		"video_asset_transfer request_id=%q source_token_id=%d target_token_id=%d public_asset_id=%q source_channel_id=%d target_channel_id=%d result=%q upstream_asset_id=%q reason=%q",
		requestID, source.TokenID, targetTokenID, model.NormalizeVideoAssetID(source.PublicAssetID), source.ChannelID, channel.Id, result, model.NormalizeVideoAssetID(upstreamAssetID), reason,
	))
}
