package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

// BuildTaskPluginView converts a persisted task into the deliberately narrow
// public shape permitted at JavaScript plugin boundaries.
func BuildTaskPluginView(task *model.Task) (dto.TaskView, error) {
	createdAt := task.CreatedAt
	if createdAt == 0 {
		createdAt = task.SubmitTime
	}
	view := dto.TaskView{
		TaskID:     task.TaskID,
		Platform:   string(task.Platform),
		Status:     string(task.Status),
		Progress:   task.Progress,
		FailReason: task.FailReason,
		CreatedAt:  createdAt,
		UpdatedAt:  task.UpdatedAt,
		FinishedAt: task.FinishTime,
	}
	if len(task.Data) > 0 {
		if err := common.Unmarshal(task.Data, &view.Data); err != nil {
			return dto.TaskView{}, err
		}
		view.Data = replacePrivateTaskID(view.Data, task.PrivateData.UpstreamTaskID, task.TaskID)
	}
	return view, nil
}

// BuildTaskPluginState 解码任务插件保存的私有状态，供同一插件的原生呈现器使用。
// 状态只在插件运行边界内使用，不加入公开 TaskView，避免把渠道凭据或轮询状态泄露给客户端。
func BuildTaskPluginState(task *model.Task) (any, error) {
	if task == nil {
		return nil, nil
	}
	if len(task.PrivateData.PluginState) > 0 {
		var state any
		if err := common.Unmarshal(task.PrivateData.PluginState, &state); err != nil {
			return nil, err
		}
		return state, nil
	}
	// 兼容早于渠道路由状态持久化的 AIHub 任务。新任务优先使用插件
	// 自己保存的状态；历史任务从创建时绑定的渠道读取路由，避免把
	// h3-global 结果错误地重新包装成本站 access 链接。
	if task.PrivateData.Execution == nil || task.PrivateData.Execution.TaskPlugin == nil ||
		task.PrivateData.Execution.TaskPlugin.Key != "aihub" || task.ChannelId <= 0 {
		return nil, nil
	}
	channel, err := model.CacheGetChannel(task.ChannelId)
	if err != nil || channel == nil {
		return nil, nil
	}
	channelName := channel.GetSetting().AIHubChannel
	if channelName == "" {
		channelName = "h3-global"
	}
	return map[string]any{"channel": channelName}, nil
}

// replacePrivateTaskID rewrites exact private IDs only in known task-ID fields.
// Map keys and opaque strings, including URLs containing the ID, are preserved.
func replacePrivateTaskID(value any, privateTaskID, publicTaskID string) any {
	if privateTaskID == "" || privateTaskID == publicTaskID {
		return value
	}
	switch typed := value.(type) {
	case []any:
		replaced := make([]any, len(typed))
		for index, item := range typed {
			replaced[index] = replacePrivateTaskID(item, privateTaskID, publicTaskID)
		}
		return replaced
	case map[string]any:
		replaced := make(map[string]any, len(typed))
		for key, item := range typed {
			if (key == "id" || key == "task_id" || key == "taskId") && item == privateTaskID {
				replaced[key] = publicTaskID
				continue
			}
			replaced[key] = replacePrivateTaskID(item, privateTaskID, publicTaskID)
		}
		return replaced
	default:
		return value
	}
}
