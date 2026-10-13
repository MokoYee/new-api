package common

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
)

func TestTaskPluginChannelHasNoOrdinaryAPIType(t *testing.T) {
	for _, channelType := range []int{constant.ChannelTypeTaskPlugin, constant.ChannelTypeVolcSeedAudio} {
		apiType, ok := ChannelType2APIType(channelType)
		assert.Equal(t, -1, apiType)
		assert.False(t, ok)
	}
}
