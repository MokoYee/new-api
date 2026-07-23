package model

import "math/rand"

type retryChannelCandidate struct {
	ChannelID int
	Priority  int64
	Weight    int
}

func retryCandidatesAtHighestPriority(candidates []retryChannelCandidate, attempted map[int]struct{}, avoidChannelID int) []retryChannelCandidate {
	maxPrioritySet := false
	var maxPriority int64
	for _, candidate := range candidates {
		if _, excluded := attempted[candidate.ChannelID]; excluded {
			continue
		}
		if !maxPrioritySet || candidate.Priority > maxPriority {
			maxPriority = candidate.Priority
			maxPrioritySet = true
		}
	}
	if !maxPrioritySet {
		return nil
	}

	result := make([]retryChannelCandidate, 0)
	for _, candidate := range candidates {
		if candidate.Priority != maxPriority {
			continue
		}
		if _, excluded := attempted[candidate.ChannelID]; excluded {
			continue
		}
		result = append(result, candidate)
	}

	if len(result) <= 1 || avoidChannelID == 0 {
		return result
	}
	withoutImmediateRepeat := make([]retryChannelCandidate, 0, len(result)-1)
	for _, candidate := range result {
		if candidate.ChannelID != avoidChannelID {
			withoutImmediateRepeat = append(withoutImmediateRepeat, candidate)
		}
	}
	if len(withoutImmediateRepeat) > 0 {
		return withoutImmediateRepeat
	}
	return result
}

func chooseWeightedRetryCandidate(candidates []retryChannelCandidate) (int, bool) {
	if len(candidates) == 0 {
		return 0, false
	}
	totalWeight := 0
	for _, candidate := range candidates {
		if candidate.Weight > 0 {
			totalWeight += candidate.Weight
		}
	}
	if totalWeight == 0 {
		return candidates[rand.Intn(len(candidates))].ChannelID, true
	}

	randomWeight := rand.Intn(totalWeight)
	for _, candidate := range candidates {
		if candidate.Weight <= 0 {
			continue
		}
		randomWeight -= candidate.Weight
		if randomWeight < 0 {
			return candidate.ChannelID, true
		}
	}
	return candidates[len(candidates)-1].ChannelID, true
}
