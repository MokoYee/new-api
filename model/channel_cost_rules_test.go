package model

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnsureDefaultCostRatioForCreate(t *testing.T) {
	t.Run("adds default and preserves model rules and unknown settings", func(t *testing.T) {
		channel := Channel{
			OtherSettings: `{"custom":{"enabled":true},"cost_rules":{"model_ratios":[{"model":"gpt-4.1","ratio":0.4}]}}`,
		}

		require.NoError(t, channel.ensureDefaultCostRatioForCreate())

		settings := dto.ChannelOtherSettings{}
		require.NoError(t, common.UnmarshalJsonStr(channel.OtherSettings, &settings))
		require.NotNil(t, settings.CostRules)
		require.NotNil(t, settings.CostRules.DefaultRatio)
		assert.Equal(t, 1.0, *settings.CostRules.DefaultRatio)
		require.Len(t, settings.CostRules.ModelRatios, 1)
		assert.Equal(t, 0.4, settings.CostRules.ModelRatios[0].Ratio)

		rawSettings := make(map[string]json.RawMessage)
		require.NoError(t, common.UnmarshalJsonStr(channel.OtherSettings, &rawSettings))
		assert.JSONEq(t, `{"enabled":true}`, string(rawSettings["custom"]))
	})

	t.Run("keeps explicit default ratio", func(t *testing.T) {
		channel := Channel{OtherSettings: `{"cost_rules":{"default_ratio":0}}`}

		require.NoError(t, channel.ensureDefaultCostRatioForCreate())

		settings := dto.ChannelOtherSettings{}
		require.NoError(t, common.UnmarshalJsonStr(channel.OtherSettings, &settings))
		require.NotNil(t, settings.CostRules)
		require.NotNil(t, settings.CostRules.DefaultRatio)
		assert.Equal(t, 0.0, *settings.CostRules.DefaultRatio)
	})
}
