package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/require"
)

func TestRetryCandidatesUsePriorityWaterfallWithoutReplacement(t *testing.T) {
	candidates := []retryChannelCandidate{
		{ChannelID: 1, Priority: 10, Weight: 99},
		{ChannelID: 2, Priority: 10, Weight: 1},
		{ChannelID: 3, Priority: 5, Weight: 100},
	}

	require.ElementsMatch(t, []int{1, 2}, retryCandidateIDs(
		retryCandidatesAtHighestPriority(candidates, nil, 0),
	))
	require.Equal(t, []int{2}, retryCandidateIDs(
		retryCandidatesAtHighestPriority(candidates, map[int]struct{}{1: {}}, 1),
	))
	require.Equal(t, []int{3}, retryCandidateIDs(
		retryCandidatesAtHighestPriority(candidates, map[int]struct{}{1: {}, 2: {}}, 2),
	))
}

func TestRetryCandidatesAvoidImmediateRepeatWhenAlternativeExists(t *testing.T) {
	candidates := []retryChannelCandidate{
		{ChannelID: 1, Priority: 10, Weight: 99},
		{ChannelID: 2, Priority: 10, Weight: 1},
	}

	filtered := retryCandidatesAtHighestPriority(candidates, nil, 1)
	require.Equal(t, []int{2}, retryCandidateIDs(filtered))
}

func TestRetryCandidatesAllowOnlyChannelToRepeat(t *testing.T) {
	candidates := []retryChannelCandidate{{ChannelID: 1, Priority: 10, Weight: 100}}

	filtered := retryCandidatesAtHighestPriority(candidates, nil, 1)
	require.Equal(t, []int{1}, retryCandidateIDs(filtered))
}

func retryCandidateIDs(candidates []retryChannelCandidate) []int {
	ids := make([]int, 0, len(candidates))
	for _, candidate := range candidates {
		ids = append(ids, candidate.ChannelID)
	}
	return ids
}

func TestGetRandomSatisfiedChannelForRetryUsesCacheRoundState(t *testing.T) {
	oldMemoryCacheEnabled := common.MemoryCacheEnabled
	channelSyncLock.Lock()
	oldGroups := group2model2channels
	oldChannels := channelsIDM
	oldAdvanced := channel2advancedCustomConfig
	priorityHigh, priorityLow := int64(10), int64(5)
	weight := uint(100)
	group2model2channels = map[string]map[string][]int{
		"default": {"test-model": {1, 2}},
	}
	channelsIDM = map[int]*Channel{
		1: {Id: 1, Priority: &priorityHigh, Weight: &weight},
		2: {Id: 2, Priority: &priorityLow, Weight: &weight},
	}
	channel2advancedCustomConfig = map[int]*dto.AdvancedCustomConfig{}
	channelSyncLock.Unlock()
	common.MemoryCacheEnabled = true
	t.Cleanup(func() {
		common.MemoryCacheEnabled = oldMemoryCacheEnabled
		channelSyncLock.Lock()
		group2model2channels = oldGroups
		channelsIDM = oldChannels
		channel2advancedCustomConfig = oldAdvanced
		channelSyncLock.Unlock()
	})

	channel, err := GetRandomSatisfiedChannelForRetry("default", "test-model", "", nil, 0)
	require.NoError(t, err)
	require.Equal(t, 1, channel.Id)

	channel, err = GetRandomSatisfiedChannelForRetry("default", "test-model", "", map[int]struct{}{1: {}}, 1)
	require.NoError(t, err)
	require.Equal(t, 2, channel.Id)

	channel, err = GetRandomSatisfiedChannelForRetry("default", "test-model", "", map[int]struct{}{1: {}, 2: {}}, 2)
	require.NoError(t, err)
	require.Nil(t, channel)

	channel, err = GetRandomSatisfiedChannelForRetry("default", "test-model", "", nil, 2)
	require.NoError(t, err)
	require.Equal(t, 1, channel.Id)
}
