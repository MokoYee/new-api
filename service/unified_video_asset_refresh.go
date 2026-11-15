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
	var uncertainErr *videoMaterialAdapterError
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
			if adapterErr.QueryRetriesExhausted {
				return nil, adapterErr
			}
		}
		if lastErr != nil && (!lastErr.NotFound || lastErr.OutcomeUnknown) {
			uncertainErr = lastErr
		}
		if attempt == videoMaterialAssetRefreshAttempts-1 {
			break
		}
		// 失败后依次等待 1 秒、2 秒，避免同步任务提交过度等待。
		retryDelay := time.Duration(attempt+1) * videoMaterialAssetRetryBaseDelay
		if err := waitUnifiedVideoMaterialAssetRefresh(ctx, retryDelay); err != nil {
			// 确认窗口被取消不等于三次确认缺失，不能用之前的 404 淘汰有效绑定。
			return nil, &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusRequestTimeout, OutcomeUnknown: true}
		}
	}
	// 只有整轮查询都明确不存在，才允许淘汰旧绑定。最后一次 404 不能掩盖
	// 前面的超时或 5xx，否则跨实例暂时不一致会触发多余的重传。
	if lastErr != nil && lastErr.NotFound && uncertainErr != nil {
		return nil, uncertainErr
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
