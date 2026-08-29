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

type taskVideoAssetTransferResult struct {
	publicAssetID string
	asset         *model.VideoAsset
}

// ReuploadUnifiedVideoAssetsForTask 将同一用户其他 Token 的素材临时重传到目标渠道。
// 该流程不写入原素材绑定，也不产生新的公开素材 ID；返回值只用于当前任务请求改写。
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

	transferContext := WithUnifiedVideoMaterialUpstreamLogging(ctx, "TaskAssetTransfer")
	requestID = strings.TrimSpace(requestID)
	results := make(map[string]string, len(uniqueSources))
	completed := make([]taskVideoAssetTransferResult, 0, len(uniqueSources))
	var resultMu sync.Mutex
	var firstErr *UnifiedVideoMaterialError
	var group errgroup.Group
	group.SetLimit(taskVideoAssetTransferConcurrency)
	for _, source := range uniqueSources {
		source := source
		group.Go(func() error {
			binding, probe, transferErr := transferOneUnifiedVideoAssetForTask(transferContext, targetChannel, targetAdapter, source, tokenID, requestID)
			if transferErr != nil {
				resultMu.Lock()
				if firstErr == nil {
					firstErr = transferErr
				}
				if probe != nil {
					completed = append(completed, taskVideoAssetTransferResult{
						publicAssetID: model.NormalizeVideoAssetID(source.PublicAssetID), asset: probe,
					})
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
				if probe != nil {
					completed = append(completed, taskVideoAssetTransferResult{
						publicAssetID: publicAssetID, asset: probe,
					})
				}
				resultMu.Unlock()
				return nil
			}
			resultMu.Lock()
			results[publicAssetID] = upstreamURL
			completed = append(completed, taskVideoAssetTransferResult{publicAssetID: publicAssetID, asset: probe})
			resultMu.Unlock()
			return nil
		})
	}
	_ = group.Wait()
	if firstErr != nil {
		cleanupTaskVideoAssetTransfers(transferContext, targetChannel, targetAdapter, completed, requestID)
		return nil, firstErr
	}
	return results, nil
}

func transferOneUnifiedVideoAssetForTask(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, source *model.VideoAsset, targetTokenID int, requestID string) (*videoMaterialAssetBinding, *model.VideoAsset, *UnifiedVideoMaterialError) {
	logTaskVideoAssetTransfer(ctx, requestID, source, targetTokenID, channel, "started", "", "")
	if !strings.EqualFold(strings.TrimSpace(source.Status), model.VideoAssetStatusCompleted) {
		return nil, nil, newUnifiedVideoMaterialError("asset_not_ready", "The source asset is not completed and cannot be transferred.", http.StatusConflict, nil)
	}
	sourceURL, err := validateUnifiedVideoMaterialURL(source.SourceURL)
	if err != nil {
		return nil, nil, newUnifiedVideoMaterialError("asset_reupload_required", "The source asset URL is unavailable. Please upload the asset again.", http.StatusConflict, err)
	}
	input := videoMaterialAssetInput{
		Name:      source.DisplayName,
		URL:       sourceURL,
		AssetType: source.AssetType,
	}
	var fallbackGroupErr *UnifiedVideoMaterialError
	input, fallbackGroupErr = ensureVideoMaterialFallbackAssetGroup(ctx, adapter, channel, targetTokenID, input)
	if fallbackGroupErr != nil {
		return nil, nil, fallbackGroupErr
	}
	binding, adapterErr := createVideoMaterialAssetWithRetry(ctx, adapter, channel, input)
	if adapterErr != nil && isTaskVideoAssetTransferRateLimit(adapterErr) {
		logTaskVideoAssetTransfer(ctx, requestID, source, targetTokenID, channel, "retry", adapterErr.UpstreamCode, "rate_limited")
		if retryErr := waitTaskVideoAssetTransferRetry(ctx); retryErr != nil {
			return nil, nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset channel is busy. Please retry the video task later.", http.StatusConflict, retryErr)
		}
		binding, adapterErr = createVideoMaterialAssetWithRetry(withUnifiedVideoMaterialReplayLogging(ctx), adapter, channel, input)
	}
	if adapterErr != nil {
		logTaskVideoAssetTransfer(ctx, requestID, source, targetTokenID, channel, "failed", adapterErr.UpstreamCode, adapterErr.Error())
		if adapterErr.OutcomeUnknown {
			return nil, nil, newUnifiedVideoMaterialError("asset_repair_result_unknown", "The target asset transfer result is unknown. Please retry the video task later.", http.StatusBadGateway, adapterErr)
		}
		return nil, nil, unifiedVideoMaterialUpstreamError("asset_repair_failed", "The source asset could not be transferred to the target channel.", adapterErr)
	}
	if binding == nil || model.NormalizeVideoAssetID(binding.UpstreamAssetID) == "" {
		logTaskVideoAssetTransfer(ctx, requestID, source, targetTokenID, channel, "failed", "", "upstream_asset_id_missing")
		return nil, nil, newUnifiedVideoMaterialError("asset_repair_result_unknown", "The transferred asset identity is unknown. Please retry the video task later.", http.StatusBadGateway, nil)
	}

	probe := *source
	probe.ChannelID = channel.Id
	probe.Provider = adapter.Provider()
	probe.UpstreamRecordID = binding.UpstreamRecordID
	probe.UpstreamAssetID = binding.UpstreamAssetID
	probe.UpstreamAssetURL = binding.UpstreamAssetURL
	probe.Status = "pending"
	completedBinding, waitErr := waitForTaskVideoAssetBinding(ctx, channel, adapter, &probe, binding)
	if waitErr != nil {
		transferResult := "in_progress"
		if waitErr.Code != "asset_repair_in_progress" {
			transferResult = "failed"
		}
		logTaskVideoAssetTransfer(ctx, requestID, source, targetTokenID, channel, transferResult, "", waitErr.Code)
		return nil, &probe, waitErr
	}
	probe.UpstreamRecordID = completedBinding.UpstreamRecordID
	probe.UpstreamAssetID = completedBinding.UpstreamAssetID
	probe.UpstreamAssetURL = completedBinding.UpstreamAssetURL
	probe.Status = model.VideoAssetStatusCompleted
	logTaskVideoAssetTransfer(ctx, requestID, source, targetTokenID, channel, "completed", completedBinding.UpstreamAssetID, "")
	return completedBinding, &probe, nil
}

func waitForTaskVideoAssetBinding(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, probe *model.VideoAsset, binding *videoMaterialAssetBinding) (*videoMaterialAssetBinding, *UnifiedVideoMaterialError) {
	deadline := time.Now().Add(taskVideoAssetTransferPollTimeout)
	for {
		if taskVideoAssetBindingReady(binding) {
			return binding, nil
		}
		if taskVideoAssetBindingFailed(binding) {
			return nil, newUnifiedVideoMaterialError("asset_reupload_required", "The transferred asset is unavailable. Please retry the video task later.", http.StatusConflict, nil)
		}
		if !time.Now().Before(deadline) {
			return nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The transferred asset is still processing. Please retry the video task later.", http.StatusConflict, nil)
		}
		refreshed, adapterErr := adapter.RefreshAsset(ctx, channel, probe)
		if adapterErr != nil {
			if adapterErr.OutcomeUnknown {
				return nil, newUnifiedVideoMaterialError("asset_repair_result_unknown", "The transferred asset status is unknown. Please retry the video task later.", http.StatusBadGateway, adapterErr)
			}
			return nil, unifiedVideoMaterialUpstreamError("asset_repair_check_failed", "The transferred asset status could not be confirmed.", adapterErr)
		}
		if refreshed != nil {
			binding = refreshed
			probe.UpstreamRecordID = binding.UpstreamRecordID
			probe.UpstreamAssetID = binding.UpstreamAssetID
			probe.UpstreamAssetURL = binding.UpstreamAssetURL
			probe.Status = binding.Status
		}
		select {
		case <-ctx.Done():
			return nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The transferred asset is still processing. Please retry the video task later.", http.StatusConflict, ctx.Err())
		case <-time.After(taskVideoAssetTransferPollInterval):
		}
	}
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

func cleanupTaskVideoAssetTransfers(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, completed []taskVideoAssetTransferResult, requestID string) {
	for _, result := range completed {
		if result.asset == nil {
			continue
		}
		if adapterErr := adapter.DeleteAsset(ctx, channel, result.asset); adapterErr != nil {
			logger.LogWarn(ctx, fmt.Sprintf(
				"task video asset transfer cleanup failed request_id=%q public_asset_id=%q channel_id=%d error=%q",
				requestID, result.publicAssetID, channel.Id, adapterErr.Error(),
			))
		}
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
