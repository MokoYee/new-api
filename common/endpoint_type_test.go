package common

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
)

func TestGetEndpointTypesByChannelTypeGenericVideo(t *testing.T) {
	got := GetEndpointTypesByChannelType(constant.ChannelTypeGenericVideo, "dreamina-seedance-2-0-260128")

	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, got)
}

func TestGetEndpointTypesByChannelTypeSeedanceChannels(t *testing.T) {
	testCases := []struct {
		name        string
		channelType int
	}{
		{name: "doubao video", channelType: constant.ChannelTypeDoubaoVideo},
		{name: "turbo video", channelType: constant.ChannelTypeTurboVideo},
		{name: "vvdance", channelType: constant.ChannelTypeVVDance},
		{name: "ecloud dance", channelType: constant.ChannelTypeECloudDance},
		{name: "byteplus dance", channelType: constant.ChannelTypeBytePlusDance},
		{name: "hc atom", channelType: constant.ChannelTypeHCAtom},
		{name: "seedanceBearer seedance", channelType: constant.ChannelTypeSeedanceBearer},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			got := GetEndpointTypesByChannelType(testCase.channelType, "dreamina-seedance-2-0-260128")

			require.Equal(t, []constant.EndpointType{constant.EndpointTypeSeedance}, got)
		})
	}
}

func TestGetDefaultEndpointInfoSeedance(t *testing.T) {
	info, ok := GetDefaultEndpointInfo(constant.EndpointTypeSeedance)

	require.True(t, ok)
	require.Equal(t, EndpointInfo{Path: "/api/v3/contents/generations/tasks", Method: "POST"}, info)
}
