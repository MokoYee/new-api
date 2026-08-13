package service

import (
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
)

const VolcArkTaskRetention = 7 * 24 * time.Hour

// FindVisibleVolcArkTask 只实现严格 Ark 协议的任务可见性。
// 页面、统一视频协议、后台轮询和计费链路继续直接读取 tasks 表。
func FindVisibleVolcArkTask(userID int, tokenID int, taskID string, now time.Time) (*model.Task, bool, error) {
	task, exists, err := model.GetByTaskId(userID, strings.TrimSpace(taskID))
	if err != nil || !exists || task == nil {
		return nil, false, err
	}
	if tokenID <= 0 || task.PrivateData.TokenId != tokenID ||
		task.PrivateData.VolcArkContext == nil || !strings.HasPrefix(task.TaskID, "cgt-") {
		return nil, false, nil
	}

	createdAt := task.CreatedAt
	if createdAt == 0 {
		createdAt = task.SubmitTime
	}
	if createdAt <= 0 || createdAt < now.Add(-VolcArkTaskRetention).Unix() {
		return nil, false, nil
	}
	deleted, err := model.IsVolcArkTaskDeleted(tokenID, task.ID)
	if err != nil || deleted {
		return nil, false, err
	}
	return task, true, nil
}
