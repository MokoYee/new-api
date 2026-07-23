package service

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestRetryParamTracksAttemptsByRound(t *testing.T) {
	param := &RetryParam{}

	param.RecordAttempt(10)
	param.RecordAttempt(20)
	require.Equal(t, map[int]struct{}{10: {}, 20: {}}, param.AttemptedChannelIDsThisRound)
	require.Equal(t, map[int]int{10: 1, 20: 1}, param.ChannelAttemptCounts)
	require.Equal(t, 20, param.LastChannelID)
	require.Zero(t, param.RetryRound)

	param.StartNextRound()
	require.Empty(t, param.AttemptedChannelIDsThisRound)
	require.Equal(t, map[int]int{10: 1, 20: 1}, param.ChannelAttemptCounts)
	require.Equal(t, 20, param.LastChannelID)
	require.Equal(t, 1, param.RetryRound)

	param.RecordAttempt(10)
	require.Equal(t, 2, param.ChannelAttemptCounts[10])
}

func TestSelectRetryChannelNeverReusesExcludedChannelAcrossRounds(t *testing.T) {
	param := &RetryParam{TokenGroup: "default", ModelName: "test-model"}
	param.ExcludeChannel(1)

	selector := func(_ string, _ string, _ string, excluded map[int]struct{}, _ int) (*model.Channel, error) {
		if _, isExcluded := excluded[1]; isExcluded {
			return nil, nil
		}
		return &model.Channel{Id: 1}, nil
	}

	channel, group, err := selectRetryChannelForGroups(param, []string{"default"}, selector)
	require.NoError(t, err)
	require.Nil(t, channel)
	require.Equal(t, "default", group)
	require.Zero(t, param.RetryRound)
}

func TestSelectRetryChannelStartsNextRoundWhenCandidatesAreExhausted(t *testing.T) {
	param := &RetryParam{
		TokenGroup:                   "default",
		ModelName:                    "test-model",
		AttemptedChannelIDsThisRound: map[int]struct{}{1: {}},
		LastChannelID:                1,
	}
	selector := func(_ string, _ string, _ string, attempted map[int]struct{}, _ int) (*model.Channel, error) {
		if _, alreadyAttempted := attempted[1]; alreadyAttempted {
			return nil, nil
		}
		return &model.Channel{Id: 1}, nil
	}

	channel, group, err := selectRetryChannelForGroups(param, []string{"default"}, selector)
	require.NoError(t, err)
	require.Equal(t, "default", group)
	require.Equal(t, 1, channel.Id)
	require.Equal(t, 1, param.RetryRound)
	require.Empty(t, param.AttemptedChannelIDsThisRound)
}

func TestSelectRetryChannelReturnsNilWithoutInventingAnotherRound(t *testing.T) {
	param := &RetryParam{TokenGroup: "default", ModelName: "test-model"}
	selector := func(_ string, _ string, _ string, _ map[int]struct{}, _ int) (*model.Channel, error) {
		return nil, nil
	}

	channel, group, err := selectRetryChannelForGroups(param, []string{"default"}, selector)
	require.NoError(t, err)
	require.Nil(t, channel)
	require.Equal(t, "default", group)
	require.Zero(t, param.RetryRound)
}

func TestSelectRetryChannelPreservesGroupOrderAndErrors(t *testing.T) {
	param := &RetryParam{TokenGroup: "auto", ModelName: "test-model"}
	visited := make([]string, 0, 2)
	selector := func(group string, _ string, _ string, _ map[int]struct{}, _ int) (*model.Channel, error) {
		visited = append(visited, group)
		if group == "vip" {
			return nil, errors.New("selection failed")
		}
		return nil, nil
	}

	channel, group, err := selectRetryChannelForGroups(param, []string{"default", "vip"}, selector)
	require.Error(t, err)
	require.Nil(t, channel)
	require.Equal(t, "vip", group)
	require.Equal(t, []string{"default", "vip"}, visited)
}

func TestMoveGroupFirstUsesActualAutoGroup(t *testing.T) {
	require.Equal(t, []string{"vip", "default", "backup"}, moveGroupFirst(
		[]string{"default", "vip", "backup"},
		"vip",
	))
}
