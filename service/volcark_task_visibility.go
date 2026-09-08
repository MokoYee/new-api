package service

import (
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

const VolcArkTaskRetention = 7 * 24 * time.Hour

// FindVisibleVolcArkTask 只实现严格 Ark 协议的任务可见性。
// 页面、统一视频协议、后台轮询和计费链路继续直接读取 tasks 表。
func FindVisibleVolcArkTask(userID int, tokenID int, taskID string, now time.Time) (*model.Task, bool, error) {
	tasks, err := model.GetByTaskIdCandidates(userID, strings.TrimSpace(taskID))
	if err != nil {
		return nil, false, err
	}
	seedanceBearerPlatform := constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSeedanceBearer))
	for _, task := range tasks {
		if task == nil || tokenID <= 0 || task.PrivateData.TokenId != tokenID || task.PrivateData.VolcArkContext == nil {
			continue
		}
		platformID := strings.HasPrefix(task.TaskID, "cgt-")
		seedanceBearerUpstreamID := task.Platform == seedanceBearerPlatform && strings.TrimSpace(task.PrivateData.UpstreamTaskID) == task.TaskID
		if !platformID && !seedanceBearerUpstreamID {
			continue
		}
		createdAt := task.CreatedAt
		if createdAt == 0 {
			createdAt = task.SubmitTime
		}
		if createdAt <= 0 || createdAt < now.Add(-VolcArkTaskRetention).Unix() {
			continue
		}
		deleted, deleteErr := model.IsVolcArkTaskDeleted(tokenID, task.ID)
		if deleteErr != nil {
			return nil, false, deleteErr
		}
		if !deleted {
			return task, true, nil
		}
	}
	return nil, false, nil
}
