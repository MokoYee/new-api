package service

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// usageStatsResourceLease 为日报和当日统计续约同一资源锁。
// 配置 Redis 时要求 Redis 与主库租约同时有效，避免滚动升级期间与旧实例并行。
type usageStatsResourceLease struct {
	owner     string
	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once
	errMu     sync.Mutex
	err       error
}

func tryAcquireUsageStatsResourceLease(parent context.Context, owner string) (*usageStatsResourceLease, bool, error) {
	locked, err := acquireUsageStatsLock(parent, owner)
	if err != nil || !locked {
		return nil, locked, err
	}
	ctx, cancel := context.WithCancel(parent)
	lease := &usageStatsResourceLease{
		owner:  owner,
		ctx:    ctx,
		cancel: cancel,
		done:   make(chan struct{}),
	}
	go lease.heartbeat()
	return lease, true, nil
}

func (lease *usageStatsResourceLease) heartbeat() {
	defer close(lease.done)
	interval := usageStatsLockTTL / 3
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-lease.ctx.Done():
			return
		case <-ticker.C:
			locked, err := refreshUsageStatsLock(lease.ctx, lease.owner)
			if lease.ctx.Err() != nil {
				return
			}
			if err == nil && !locked {
				err = fmt.Errorf("usage stats resource lease lost")
			}
			if err != nil {
				lease.errMu.Lock()
				lease.err = err
				lease.errMu.Unlock()
				lease.cancel()
				return
			}
		}
	}
}

func (lease *usageStatsResourceLease) Context() context.Context {
	return lease.ctx
}

func (lease *usageStatsResourceLease) Close() error {
	lease.closeOnce.Do(func() {
		lease.cancel()
		<-lease.done
		releaseUsageStatsLock(context.Background(), lease.owner)
	})
	lease.errMu.Lock()
	defer lease.errMu.Unlock()
	return lease.err
}
