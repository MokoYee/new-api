package controller

import (
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
)

func TestPublicTaskPlatformHidesSeedanceAdapterType(t *testing.T) {
	tests := []struct {
		name        string
		channelType int
	}{
		{name: "official", channelType: constant.ChannelTypeDoubaoVideo},
		{name: "compatible", channelType: constant.ChannelTypeTurboVideo},
		{name: "domestic adapter", channelType: constant.ChannelTypeVVDance},
		{name: "cloud adapter", channelType: constant.ChannelTypeECloudDance},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			platform := constant.TaskPlatform(strconv.Itoa(testCase.channelType))
			assert.Equal(t, string(constant.EndpointTypeSeedance), publicTaskPlatform(platform))
		})
	}
}

func TestPublicTaskPlatformPreservesOtherPlatforms(t *testing.T) {
	assert.Equal(t, "suno", publicTaskPlatform(constant.TaskPlatformSuno))
	assert.Equal(t, "50", publicTaskPlatform(constant.TaskPlatform("50")))
}
