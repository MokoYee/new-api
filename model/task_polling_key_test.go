package model

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
)

func TestInitTaskUsesAdaptorPollingKey(t *testing.T) {
	task := InitTask(constant.TaskPlatform("10021"), &relaycommon.RelayInfo{
		UserId:      7,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeVVDance, ApiKey: "api-key|api-secret"},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			PublicTaskID: "task-public",
			PollingKey:   "api-key",
		},
	})

	assert.Equal(t, "api-key", task.PrivateData.Key)
	assert.NotContains(t, task.PrivateData.Key, "api-secret")
}
