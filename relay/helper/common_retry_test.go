package helper

import (
	"net/http/httptest"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestPayloadMarkerIgnoresPingAndMarksBusinessData(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{}
	relaycommon.SetRelayInfo(c, info)

	require.NoError(t, PingData(c))
	require.False(t, info.HasPayloadStarted())

	require.NoError(t, StringData(c, `{"id":"chunk"}`))
	require.True(t, info.HasPayloadStarted())
}
