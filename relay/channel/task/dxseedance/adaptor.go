package dxseedance

import (
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel/task/seedancebearer"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

const taskPath = "/v1/seedance/v3/contents/generations/tasks"

// TaskAdaptor 仅替换 DX 的私有任务路径，复用 Bearer Seedance 的公开契约和计费转换。
type TaskAdaptor struct{ seedancebearer.TaskAdaptor }

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	a.TaskAdaptor = *seedancebearer.NewTaskAdaptor(taskPath)
	a.TaskAdaptor.Init(info)
}

// DX 的素材不存在样本尚不足以确认自动重传条件，保持未知结果不重放。
func (*TaskAdaptor) ConfirmedMissingVideoAssetBindings(*dto.TaskError, map[string]string) map[string]string {
	return nil
}

func (*TaskAdaptor) GetChannelName() string { return "DX Seedance" }
