package common

import (
	"testing"

	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestRelayInfoGetFinalRequestRelayFormatPrefersExplicitFinal(t *testing.T) {
	info := &RelayInfo{
		RelayFormat:             types.RelayFormatOpenAI,
		RequestConversionChain:  []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatClaude},
		FinalRequestRelayFormat: types.RelayFormatOpenAIResponses,
	}

	require.Equal(t, types.RelayFormat(types.RelayFormatOpenAIResponses), info.GetFinalRequestRelayFormat())
}

func TestRelayInfoGetFinalRequestRelayFormatFallsBackToConversionChain(t *testing.T) {
	info := &RelayInfo{
		RelayFormat:            types.RelayFormatOpenAI,
		RequestConversionChain: []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatClaude},
	}

	require.Equal(t, types.RelayFormat(types.RelayFormatClaude), info.GetFinalRequestRelayFormat())
}

func TestRelayInfoGetFinalRequestRelayFormatFallsBackToRelayFormat(t *testing.T) {
	info := &RelayInfo{
		RelayFormat: types.RelayFormatGemini,
	}

	require.Equal(t, types.RelayFormat(types.RelayFormatGemini), info.GetFinalRequestRelayFormat())
}

func TestRelayInfoGetFinalRequestRelayFormatNilReceiver(t *testing.T) {
	var info *RelayInfo
	require.Equal(t, types.RelayFormat(""), info.GetFinalRequestRelayFormat())
}

func TestRelayInfoTracksUpstreamStatusPerAttempt(t *testing.T) {
	info := &RelayInfo{}

	info.SetUpstreamStatusCode(524)
	require.Equal(t, 524, info.GetUpstreamStatusCode())

	info.ResetAttemptState()
	require.Zero(t, info.GetUpstreamStatusCode())
}

func TestRelayInfoMarksPayloadStartedOnce(t *testing.T) {
	info := &RelayInfo{}
	require.False(t, info.HasPayloadStarted())

	info.MarkPayloadStarted()
	first := info.PayloadStartedAt()
	require.True(t, info.HasPayloadStarted())
	require.False(t, first.IsZero())

	info.MarkPayloadStarted()
	require.Equal(t, first, info.PayloadStartedAt())
}
