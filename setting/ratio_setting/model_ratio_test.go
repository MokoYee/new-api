package ratio_setting

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGpt5CompletionRatioFallbackAllowsConfiguredOverride(t *testing.T) {
	originalRatios := completionRatioMap.ReadAll()
	completionRatioMap.Clear()
	t.Cleanup(func() {
		completionRatioMap.Clear()
		completionRatioMap.AddAll(originalRatios)
	})

	ratio, locked := getHardcodedCompletionModelRatio("gpt-5.6-terra")
	assert.Equal(t, 6.0, ratio)
	assert.False(t, locked)
	assert.Equal(t, 6.0, GetCompletionRatio("gpt-5.6-terra"))

	completionRatioMap.Set("gpt-5.6-terra", 12)
	assert.Equal(t, 12.0, GetCompletionRatio("gpt-5.6-terra"))
	assert.Equal(t, CompletionRatioInfo{Ratio: 12, Locked: false}, GetCompletionRatioInfo("gpt-5.6-terra"))
}

func TestGpt5ExplicitCompletionRatiosRemainLocked(t *testing.T) {
	testCases := []struct {
		model string
		ratio float64
	}{
		{model: "gpt-5.5", ratio: 6},
		{model: "gpt-5.4", ratio: 6},
		{model: "gpt-5.4-nano", ratio: 6.25},
	}

	for _, testCase := range testCases {
		t.Run(testCase.model, func(t *testing.T) {
			ratio, locked := getHardcodedCompletionModelRatio(testCase.model)
			assert.Equal(t, testCase.ratio, ratio)
			assert.True(t, locked)
		})
	}
}
