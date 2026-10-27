package service

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/model"
)

// refreshUnifiedVideoMaterialAssetWithRetry 在上游素材写入后的最终一致性窗口内确认素材。
// 已经拿到上游素材 ID 后只执行查询重试，绝不再次调用 CreateAsset。
func refreshUnifiedVideoMaterialAssetWithRetry(ctx context.Context, adapter videoMaterialAdapter, channel *model.Channel, asset *model.VideoAsset, initialWait bool) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	if ctx == nil {
		ctx = context.Background()
	}
	if initialWait {
		if err := waitUnifiedVideoMaterialAssetRefresh(ctx, videoMaterialAssetInitialVerifyDelay); err != nil {
			return nil, &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusRequestTimeout, OutcomeUnknown: true}
		}
	}
	var lastErr *videoMaterialAdapterError
	for attempt := range videoMaterialAssetRefreshAttempts {
		binding, adapterErr := adapter.RefreshAsset(ctx, channel, asset)
		if adapterErr == nil {
			if binding == nil {
				lastErr = &videoMaterialAdapterError{Cause: fmt.Errorf("upstream asset detail is empty"), StatusCode: http.StatusBadGateway}
			} else {
				return binding, nil
			}
		} else {
			lastErr = adapterErr
		}
		if attempt == videoMaterialAssetRefreshAttempts-1 {
			break
		}
		// 失败后依次等待 1 秒、2 秒，避免同步任务提交过度等待。
		retryDelay := time.Duration(attempt+1) * videoMaterialAssetRetryBaseDelay
		if err := waitUnifiedVideoMaterialAssetRefresh(ctx, retryDelay); err != nil {
			if lastErr == nil {
				lastErr = &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusRequestTimeout, OutcomeUnknown: true}
			}
			break
		}
	}
	return nil, lastErr
}

func waitUnifiedVideoMaterialAssetRefresh(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
