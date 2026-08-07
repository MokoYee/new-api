package service

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
)

const taskRefundStatsRepairStartupDelay = 2 * time.Minute

var taskRefundStatsRepairTerminal atomic.Bool

type taskRefundStatsRepairPayload struct {
	NotBefore int64 `json:"not_before"`
}

type taskRefundStatsRepairHandler struct{}

func (taskRefundStatsRepairHandler) Type() string {
	return model.SystemTaskTypeTaskRefundStatsRepairV1
}

func (taskRefundStatsRepairHandler) Enabled() bool {
	if !common.IsMasterNode || taskRefundStatsRepairTerminal.Load() {
		return false
	}
	latest, err := model.GetLatestSystemTask(model.SystemTaskTypeTaskRefundStatsRepairV1)
	if err != nil {
		logger.LogWarn(context.Background(), "query task refund statistics repair status failed: "+err.Error())
		return false
	}
	if latest == nil {
		return true
	}
	if latest.Status == model.SystemTaskStatusSucceeded || latest.Status == model.SystemTaskStatusFailed {
		taskRefundStatsRepairTerminal.Store(true)
		return false
	}
	return true
}

func (taskRefundStatsRepairHandler) Interval() time.Duration {
	return time.Minute
}

func (taskRefundStatsRepairHandler) NewPayload() any {
	return taskRefundStatsRepairPayload{
		NotBefore: common.GetTimestamp() + int64(taskRefundStatsRepairStartupDelay/time.Second),
	}
}

func (taskRefundStatsRepairHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	payload := taskRefundStatsRepairPayload{}
	if err := task.DecodePayload(&payload); err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	if wait := time.Until(time.Unix(payload.NotBefore, 0)); wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}

	plan, err := model.BuildTaskRefundStatsRepairPlan(ctx)
	if err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	result, err := model.CompleteTaskRefundStatsRepair(task.TaskID, runnerID, plan)
	if err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	taskRefundStatsRepairTerminal.Store(true)
	logger.LogInfo(ctx, "task refund statistics repair completed: "+common.MapToJsonStr(map[string]interface{}{
		"cutoff_log_id":        result.CutoffLogID,
		"candidate_log_count":  result.CandidateLogCount,
		"affected_users":       result.AffectedUsers,
		"affected_channels":    result.AffectedChannels,
		"user_refund_quota":    result.UserRefundQuota,
		"channel_refund_quota": result.ChannelRefundQuota,
	}))
}

func init() {
	RegisterSystemTaskHandler(taskRefundStatsRepairHandler{})
}
