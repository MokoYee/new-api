package model

import (
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
)

func TestUpdateOptionMapUpdatesErrorLogSettings(t *testing.T) {
	oldMap := common.OptionMap
	oldErrorLogEnabled := constant.ErrorLogEnabled
	oldDetailEnabled := constant.ErrorLogDetailEnabled
	oldMaxBytes := constant.ErrorLogDetailMaxBytes
	t.Cleanup(func() {
		common.OptionMap = oldMap
		constant.ErrorLogEnabled = oldErrorLogEnabled
		constant.ErrorLogDetailEnabled = oldDetailEnabled
		constant.ErrorLogDetailMaxBytes = oldMaxBytes
	})
	common.OptionMap = map[string]string{}

	require.NoError(t, updateOptionMap("ErrorLogEnabled", "true"))
	require.NoError(t, updateOptionMap("ErrorLogDetailEnabled", "true"))
	require.NoError(t, updateOptionMap("ErrorLogDetailMaxBytes", "65536"))

	require.True(t, constant.ErrorLogEnabled)
	require.True(t, constant.ErrorLogDetailEnabled)
	require.Equal(t, 65536, constant.ErrorLogDetailMaxBytes)
	require.Equal(t, strconv.FormatBool(true), common.OptionMap["ErrorLogEnabled"])
	require.Equal(t, "65536", common.OptionMap["ErrorLogDetailMaxBytes"])
}

func TestUpdateOptionMapUpdatesTurnstileKeyLookupEnabled(t *testing.T) {
	oldMap := common.OptionMap
	oldEnabled := common.TurnstileKeyLookupEnabled
	t.Cleanup(func() {
		common.OptionMap = oldMap
		common.TurnstileKeyLookupEnabled = oldEnabled
	})
	common.OptionMap = map[string]string{}
	common.TurnstileKeyLookupEnabled = false

	require.NoError(t, updateOptionMap("TurnstileKeyLookupEnabled", "true"))

	require.True(t, common.TurnstileKeyLookupEnabled)
	require.Equal(t, strconv.FormatBool(true), common.OptionMap["TurnstileKeyLookupEnabled"])
}

func TestUpdateOptionMapRejectsInvalidErrorLogDetailMaxBytes(t *testing.T) {
	oldMap := common.OptionMap
	oldMaxBytes := constant.ErrorLogDetailMaxBytes
	t.Cleanup(func() {
		common.OptionMap = oldMap
		constant.ErrorLogDetailMaxBytes = oldMaxBytes
	})
	common.OptionMap = map[string]string{}
	constant.ErrorLogDetailMaxBytes = 32768

	err := updateOptionMap("ErrorLogDetailMaxBytes", "1023")

	require.Error(t, err)
	require.Equal(t, 32768, constant.ErrorLogDetailMaxBytes)
	require.Equal(t, "32768", common.OptionMap["ErrorLogDetailMaxBytes"])
}

func TestValidateOptionValueRejectsInvalidErrorLogDetailMaxBytesBeforePersist(t *testing.T) {
	require.Error(t, validateOptionValue("ErrorLogDetailMaxBytes", "1023"))
	require.Error(t, validateOptionValue("ErrorLogDetailMaxBytes", "1048577"))
	require.Error(t, validateOptionValue("ErrorLogDetailMaxBytes", "not-a-number"))
	require.NoError(t, validateOptionValue("ErrorLogDetailMaxBytes", "1024"))
	require.NoError(t, validateOptionValue("ErrorLogDetailMaxBytes", "1048576"))
}
