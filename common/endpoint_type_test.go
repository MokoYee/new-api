package common

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
)

func TestGetEndpointTypesByChannelTypeGenericVideo(t *testing.T) {
	got := GetEndpointTypesByChannelType(constant.ChannelTypeGenericVideo, "dreamina-seedance-2-0-260128")
	if len(got) != 1 || got[0] != constant.EndpointTypeOpenAIVideo {
		t.Fatalf("endpoint types = %#v, want openai-video only", got)
	}
}
