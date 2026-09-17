package service

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
)

const (
	seedancePublicAssetValidationTTL     = 30 * 24 * time.Hour
	seedancePublicAssetInvalidCacheTTL   = 5 * time.Minute
	seedancePublicAssetErrorCacheTTL     = 30 * time.Second
	seedancePublicAssetVerificationLease = 30 * time.Second
	seedancePublicAssetUpstreamTimeout   = 15 * time.Second
	seedancePublicAssetVerificationWait  = 10 * time.Second
	seedancePublicAssetVerificationPoll  = 100 * time.Millisecond
)

// ValidateSeedancePublicAssetsForTask 验证并缓存任务中未登记的官方公共素材。
// 用户私有素材一旦在平台登记，就不能通过上游 ID 重新进入公共素材路径。
func ValidateSeedancePublicAssetsForTask(ctx context.Context, channel *model.Channel, assetIDs []string, requestID string) *UnifiedVideoMaterialError {
	return ValidateSeedancePublicAssetsForTaskWithParams(ctx, channel, assetIDs, nil, requestID)
}

// ValidateSeedancePublicAssetsForTaskWithParams 在验证公共素材时保留原始请求参数路径，
// 使任务端点能够返回与官方创建任务一致的参数错误，而不改变素材查询接口的错误契约。
func ValidateSeedancePublicAssetsForTaskWithParams(ctx context.Context, channel *model.Channel, assetIDs []string, assetParams map[string]string, requestID string) *UnifiedVideoMaterialError {
	if channel == nil || channel.Id <= 0 || len(assetIDs) == 0 || len(assetIDs) > maxUnifiedVideoAssetRepairsPerTask {
		return invalidUnifiedVideoMaterialRequest(fmt.Errorf("invalid public asset validation request"))
	}
	// 公共素材验证属于任务内的独立查询阶段，复用上游日志并关联原任务请求 ID。
	ctx = withUnifiedVideoMaterialUpstreamStage(ctx, "VerifyPublicAsset")
	if requestID = strings.TrimSpace(requestID); requestID != "" {
		ctx = context.WithValue(ctx, common.RequestIdKey, requestID)
	}
	adapter := videoMaterialAdapterForChannel(channel)
	verifier, supported := adapter.(videoMaterialPublicAssetVerifier)
	if adapter == nil || !supported {
		return newUnifiedVideoMaterialError(
			"public_asset_not_supported",
			"The selected video channel does not support official public assets.",
			http.StatusBadRequest,
			nil,
		)
	}
	library, err := resolveVideoMaterialLibrary(channel, adapter)
	if err != nil || library == nil || library.record == nil {
		return unifiedVideoMaterialStorageError(
			"public_asset_library_unavailable",
			"The official public asset could not be verified. Please try again later.",
			err,
		)
	}

	uniqueIDs := make([]string, 0, len(assetIDs))
	seen := make(map[string]struct{}, len(assetIDs))
	for _, value := range assetIDs {
		assetID := model.NormalizeSeedancePublicAssetID(value)
		if assetID == "" {
			return newUnifiedVideoMaterialError("invalid_request", "The official public asset ID is invalid.", http.StatusBadRequest, nil)
		}
		if _, exists := seen[assetID]; exists {
			continue
		}
		seen[assetID] = struct{}{}
		uniqueIDs = append(uniqueIDs, assetID)
	}
	sort.Strings(uniqueIDs)
	for _, assetID := range uniqueIDs {
		if validationErr := validateSeedancePublicAssetForTask(ctx, channel, adapter, verifier, library, assetID, assetParams, requestID); validationErr != nil {
			return validationErr
		}
	}
	return nil
}

func validateSeedancePublicAssetForTask(
	ctx context.Context,
	channel *model.Channel,
	adapter videoMaterialAdapter,
	verifier videoMaterialPublicAssetVerifier,
	library *resolvedVideoMaterialLibrary,
	assetID string,
	assetParams map[string]string,
	requestID string,
) *UnifiedVideoMaterialError {
	assetParam := ""
	if assetParams != nil {
		assetParam = strings.TrimSpace(assetParams[assetID])
	}
	now := common.GetTimestamp()
	cached, found, err := model.GetSeedancePublicAsset(library.record.ID, assetID)
	if err != nil {
		return unifiedVideoMaterialStorageError("public_asset_lookup_failed", "The official public asset could not be queried. Please try again later.", err)
	}
	if found {
		if cacheErr, handled := seedancePublicAssetCacheResult(ctx, library.record.ID, assetID, cached, now, assetParam, requestID); handled {
			return cacheErr
		}
	}

	private, err := model.IsKnownPrivateVideoAssetID(assetID)
	if err != nil {
		return unifiedVideoMaterialStorageError("public_asset_private_check_failed", "The official public asset could not be verified. Please try again later.", err)
	}
	if private {
		logger.LogInfo(ctx, fmt.Sprintf(
			"seedance_public_asset_rejected request_id=%q channel_id=%d asset_id=%q reason=%q",
			requestID, channel.Id, assetID, "known_private_asset",
		))
		return seedancePublicAssetTaskNotFoundError(assetID, assetParam, requestID, nil)
	}

	owner := strings.TrimSpace(requestID)
	if owner == "" {
		owner = "public-asset-verification"
	}
	owner += ":" + strings.ToLower(common.GetRandomString(12))
	if len(owner) > 128 {
		owner = owner[len(owner)-128:]
	}
	deadline := time.Now().Add(seedancePublicAssetVerificationWait)
	current := cached
	for {
		now = common.GetTimestamp()
		if cacheErr, handled := seedancePublicAssetCacheResult(ctx, library.record.ID, assetID, current, now, assetParam, requestID); handled {
			return cacheErr
		}
		if current != nil && current.Status == model.SeedancePublicAssetStatusVerifying && current.VerificationLeaseUntil > now {
			if waitErr := waitForSeedancePublicAssetVerification(ctx, deadline); waitErr != nil {
				return waitErr
			}
			current, found, err = model.GetSeedancePublicAsset(library.record.ID, assetID)
			if err != nil {
				return unifiedVideoMaterialStorageError("public_asset_lookup_failed", "The official public asset could not be queried. Please try again later.", err)
			}
			if !found {
				current = nil
			}
			continue
		}
		claimedAsset, claimed, claimErr := model.ClaimSeedancePublicAssetVerification(
			library.record.ID,
			adapter.Provider(),
			assetID,
			owner,
			now+int64(seedancePublicAssetVerificationLease/time.Second),
		)
		if claimErr != nil {
			return unifiedVideoMaterialStorageError("public_asset_claim_failed", "The official public asset could not be verified. Please try again later.", claimErr)
		}
		if claimed {
			return verifyAndPersistSeedancePublicAsset(ctx, channel, verifier, claimedAsset, assetID, assetParam, owner, requestID)
		}
		current = claimedAsset
	}
}

func seedancePublicAssetCacheResult(ctx context.Context, materialLibraryID int, assetID string, asset *model.SeedancePublicAsset, now int64, assetParam, requestID string) (*UnifiedVideoMaterialError, bool) {
	if asset == nil || asset.ValidationExpiresAt <= now {
		return nil, false
	}
	var cacheErr *UnifiedVideoMaterialError
	switch asset.Status {
	case model.SeedancePublicAssetStatusActive:
		if asset.LastUsedAt < now-86400 {
			if err := model.TouchSeedancePublicAsset(asset.ID, now); err != nil {
				logger.LogWarn(ctx, fmt.Sprintf("seedance public asset touch failed material_library_id=%d asset_id=%q error=%q", materialLibraryID, assetID, err.Error()))
			}
		}
	case model.SeedancePublicAssetStatusInvalid:
		cacheErr = seedancePublicAssetTaskNotFoundError(assetID, assetParam, requestID, nil)
	case model.SeedancePublicAssetStatusError:
		cacheErr = newUnifiedVideoMaterialError("public_asset_verification_failed", "The official public asset could not be verified. Please try again later.", http.StatusBadGateway, nil)
	default:
		return nil, false
	}
	logger.LogInfo(ctx, fmt.Sprintf(
		"seedance_public_asset_cache_hit request_id=%q material_library_id=%d asset_id=%q status=%q validation_expires_at=%d",
		requestID, materialLibraryID, assetID, asset.Status, asset.ValidationExpiresAt,
	))
	return cacheErr, true
}

func waitForSeedancePublicAssetVerification(ctx context.Context, deadline time.Time) *UnifiedVideoMaterialError {
	if time.Now().After(deadline) {
		return newUnifiedVideoMaterialError("public_asset_verification_in_progress", "The official public asset is being verified. Please retry shortly.", http.StatusConflict, nil)
	}
	timer := time.NewTimer(seedancePublicAssetVerificationPoll)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return newUnifiedVideoMaterialError("public_asset_verification_cancelled", "The official public asset verification was cancelled.", http.StatusRequestTimeout, ctx.Err())
	case <-timer.C:
		return nil
	}
}

func verifyAndPersistSeedancePublicAsset(
	ctx context.Context,
	channel *model.Channel,
	verifier videoMaterialPublicAssetVerifier,
	record *model.SeedancePublicAsset,
	assetID string,
	assetParam string,
	owner string,
	requestID string,
) *UnifiedVideoMaterialError {
	if record == nil || record.ID <= 0 {
		return unifiedVideoMaterialStorageError("public_asset_claim_failed", "The official public asset could not be verified. Please try again later.", fmt.Errorf("public asset verification claim is missing"))
	}
	verifyCtx, cancel := context.WithTimeout(ctx, seedancePublicAssetUpstreamTimeout)
	binding, adapterErr := verifier.VerifyPublicAsset(verifyCtx, channel, assetID)
	cancel()
	if adapterErr != nil {
		confirmedInvalid := adapterErr.NotFound || (!adapterErr.OutcomeUnknown && adapterErr.StatusCode >= http.StatusBadRequest && adapterErr.StatusCode < http.StatusInternalServerError)
		status := model.SeedancePublicAssetStatusError
		retryAt := common.GetTimestamp() + int64(seedancePublicAssetErrorCacheTTL/time.Second)
		if confirmedInvalid {
			status = model.SeedancePublicAssetStatusInvalid
			retryAt = common.GetTimestamp() + int64(seedancePublicAssetInvalidCacheTTL/time.Second)
		}
		saved, err := model.FailSeedancePublicAssetVerification(record.ID, owner, status, retryAt)
		if err != nil || !saved {
			if err == nil {
				err = fmt.Errorf("public asset verification lease changed")
			}
			return unifiedVideoMaterialStorageError("public_asset_state_save_failed", "The official public asset could not be verified. Please try again later.", err)
		}
		if confirmedInvalid {
			return seedancePublicAssetTaskNotFoundError(assetID, assetParam, requestID, adapterErr)
		}
		return newUnifiedVideoMaterialError("public_asset_verification_failed", "The official public asset could not be verified. Please try again later.", http.StatusBadGateway, adapterErr)
	}
	if binding == nil || model.NormalizeSeedancePublicAssetID(binding.UpstreamAssetID) != assetID || binding.Status != model.VideoAssetStatusCompleted {
		saved, err := model.FailSeedancePublicAssetVerification(
			record.ID,
			owner,
			model.SeedancePublicAssetStatusError,
			common.GetTimestamp()+int64(seedancePublicAssetErrorCacheTTL/time.Second),
		)
		if err != nil || !saved {
			if err == nil {
				err = fmt.Errorf("public asset verification lease changed")
			}
			return unifiedVideoMaterialStorageError("public_asset_state_save_failed", "The official public asset could not be verified. Please try again later.", err)
		}
		return newUnifiedVideoMaterialError("public_asset_verification_failed", "The upstream did not confirm an active official public asset.", http.StatusBadGateway, nil)
	}
	completed, err := model.CompleteSeedancePublicAssetVerification(
		record.ID,
		owner,
		binding.UpstreamGroupID,
		common.GetTimestamp()+int64(seedancePublicAssetValidationTTL/time.Second),
	)
	if err != nil || !completed {
		if err == nil {
			err = fmt.Errorf("public asset verification lease changed")
		}
		return unifiedVideoMaterialStorageError("public_asset_state_save_failed", "The official public asset could not be verified. Please try again later.", err)
	}
	logger.LogInfo(ctx, fmt.Sprintf(
		"seedance_public_asset_verified request_id=%q channel_id=%d provider=%q material_library_id=%d asset_id=%q valid_days=30",
		strings.TrimSpace(requestID), channel.Id, record.Provider, record.MaterialLibraryID, assetID,
	))
	return nil
}

func seedancePublicAssetTaskNotFoundError(assetID, assetParam, requestID string, cause error) *UnifiedVideoMaterialError {
	assetID = model.NormalizeSeedancePublicAssetID(assetID)
	assetParam = strings.TrimSpace(assetParam)
	if assetParam == "" {
		assetParam = "content[0].image_url.url"
	}
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		requestID = common.NewRequestId()
	}
	materialErr := newUnifiedVideoMaterialError(
		"asset_not_found",
		fmt.Sprintf("The parameter `%s` specified in the request is not valid: The specified asset %s is not found. Request id: %s", assetParam, assetID, requestID),
		http.StatusBadRequest,
		cause,
	)
	materialErr.arkParam = assetParam
	return materialErr
}
