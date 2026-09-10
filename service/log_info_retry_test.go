package service

import (
	"net/http/httptest"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGenerateTextOtherInfoIncludesRecoveredRetrySummary(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	c.Set("use_channel", []string{"111", "148", "111"})
	info := &relaycommon.RelayInfo{
		StartTime:   time.Now().Add(-time.Second),
		RetryIndex:  2,
		ChannelMeta: &relaycommon.ChannelMeta{},
	}

	other := GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 0, 0, 1)
	adminInfo := other.Snapshot()["admin_info"].(map[string]interface{})
	retryInfo := adminInfo["retry"].(map[string]interface{})

	require.Equal(t, "recovered_success", retryInfo["outcome"])
	require.Equal(t, 3, retryInfo["attempt_count"])
	require.Equal(t, 2, retryInfo["retry_count"])
	require.Equal(t, 111, retryInfo["initial_channel_id"])
	require.Equal(t, 111, retryInfo["final_channel_id"])
	require.Equal(t, 0, retryInfo["same_channel_repeat_count"])
	require.Equal(t, []string{"111", "148", "111"}, retryInfo["route"])
}
