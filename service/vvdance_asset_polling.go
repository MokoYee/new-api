package service

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
)

const (
	vvdanceAssetPollInterval  = 15 * time.Second
	vvdanceAssetPollLeaseTTL  = 2 * time.Minute
	vvdanceAssetPollBatchSize = 100
)

type vvdanceAssetPollHandler struct{}

type VVDanceAssetPollSummary struct {
	Pending  int `json:"pending"`
	Updated  int `json:"updated"`
	Deferred int `json:"deferred"`
	Errors   int `json:"errors"`
}

func (vvdanceAssetPollHandler) Type() string { return model.SystemTaskTypeVVDanceAssetPoll }

func (vvdanceAssetPollHandler) Enabled() bool {
	return model.HasDueVVDanceVideoAssets(common.GetTimestamp())
}

func (vvdanceAssetPollHandler) Interval() time.Duration { return vvdanceAssetPollInterval }

func (vvdanceAssetPollHandler) NewPayload() any { return nil }

func (vvdanceAssetPollHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	summary, err := RunVVDanceAssetPollingOnce(ctx, runnerID+":"+task.TaskID)
	status := model.SystemTaskStatusSucceeded
	errorMessage := ""
	if err != nil {
		status = model.SystemTaskStatusFailed
		errorMessage = err.Error()
	}
	if finishErr := model.FinishSystemTask(task.TaskID, runnerID, status, summary, errorMessage); finishErr != nil {
		logger.LogWarn(ctx, fmt.Sprintf("asset polling task result persistence failed: %v", finishErr))
	}
}

// RegisterVVDanceAssetPollingTask 将素材续跑任务注册到现有的分布式系统任务框架。
func RegisterVVDanceAssetPollingTask() {
	RegisterSystemTaskHandler(vvdanceAssetPollHandler{})
}

func RunVVDanceAssetPollingOnce(ctx context.Context, owner string) (VVDanceAssetPollSummary, error) {
	// 系统任务租约限制整轮执行，每个 channel 再加独立租约，避免多实例同时扫描同一上游素材库。
	summary := VVDanceAssetPollSummary{}
	assets, err := model.GetDueVVDanceVideoAssets(ctx, common.GetTimestamp(), vvdanceAssetPollBatchSize)
	if err != nil {
		return summary, err
	}
	summary.Pending = len(assets)
	byChannel := make(map[int][]*model.VideoAsset)
	for _, asset := range assets {
		byChannel[asset.ChannelID] = append(byChannel[asset.ChannelID], asset)
	}
	channelIDs := make([]int, 0, len(byChannel))
	for channelID := range byChannel {
		channelIDs = append(channelIDs, channelID)
	}
	sort.Ints(channelIDs)

	for _, channelID := range channelIDs {
		if ctx.Err() != nil {
			return summary, ctx.Err()
		}
		leaseName := fmt.Sprintf("asset-poll-channel-%d", channelID)
		locked, lockErr := model.AcquireNamedLease(ctx, leaseName, owner, vvdanceAssetPollLeaseTTL)
		if lockErr != nil {
			summary.Errors++
			logger.LogWarn(ctx, fmt.Sprintf("asset polling lease failed channel_id=%d err=%v", channelID, lockErr))
			continue
		}
		if !locked {
			summary.Deferred += len(byChannel[channelID])
			continue
		}

		channel, channelErr := model.GetChannelById(channelID, true)
		var client *vvdanceAssetClient
		matches := make(map[string]vvdanceMatchedAsset)
		if channelErr == nil && channel.Status != common.ChannelStatusEnabled {
			channelErr = fmt.Errorf("asset channel is disabled")
		}
		if channelErr == nil {
			client, channelErr = newVVDanceAssetClient(channel)
		}
		if channelErr == nil {
			recordIDs := make(map[string]struct{}, len(byChannel[channelID]))
			for _, asset := range byChannel[channelID] {
				recordIDs[asset.UpstreamRecordID] = struct{}{}
			}
			matches, channelErr = client.findByRecordIDs(ctx, recordIDs)
		}
		if channelErr != nil && ctx.Err() == nil {
			logger.LogWarn(ctx, fmt.Sprintf("asset polling channel fetch failed channel_id=%d err=%v", channelID, channelErr))
		}
		for _, asset := range byChannel[channelID] {
			if ctx.Err() != nil {
				break
			}
			if channelErr != nil {
				summary.Errors++
				summary.Deferred++
				_ = model.RescheduleVVDanceVideoAsset(asset.ID, common.GetTimestamp()+vvdanceAssetBackoffSeconds(asset.PollAttempts), "asset channel unavailable")
				continue
			}
			match, found := matches[asset.UpstreamRecordID]
			if !found {
				summary.Deferred++
				_ = model.RescheduleVVDanceVideoAsset(asset.ID, common.GetTimestamp()+vvdanceAssetBackoffSeconds(asset.PollAttempts), "")
				continue
			}
			_, pollErr := applyVVDanceAssetPollResult(asset, &match.asset, match.raw)
			if pollErr != nil {
				summary.Errors++
				summary.Deferred++
				_ = model.RescheduleVVDanceVideoAsset(asset.ID, common.GetTimestamp()+vvdanceAssetBackoffSeconds(asset.PollAttempts), "asset polling failed")
				logger.LogWarn(ctx, fmt.Sprintf("asset polling failed channel_id=%d public_asset_id=%s attempt=%d err=%v", channelID, asset.PublicAssetID, asset.PollAttempts, pollErr))
				continue
			}
			if asset.Status == "pending" {
				summary.Deferred++
				_ = model.RescheduleVVDanceVideoAsset(asset.ID, common.GetTimestamp()+vvdanceAssetBackoffSeconds(asset.PollAttempts), "")
				continue
			}
			summary.Updated++
		}
		if releaseErr := model.ReleaseNamedLease(ctx, leaseName, owner); releaseErr != nil {
			logger.LogWarn(ctx, fmt.Sprintf("asset polling lease release failed channel_id=%d err=%v", channelID, releaseErr))
		}
	}
	return summary, nil
}

func vvdanceAssetBackoffSeconds(attempts int) int64 {
	if attempts < 0 {
		attempts = 0
	}
	if attempts > 6 {
		attempts = 6
	}
	seconds := int64(5 * (1 << attempts))
	if seconds > 300 {
		return 300
	}
	return seconds
}
