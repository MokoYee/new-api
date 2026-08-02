package service

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

type RetryParam struct {
	Ctx                          *gin.Context
	TokenGroup                   string
	ModelName                    string
	RequestPath                  string
	Retry                        *int
	AttemptedChannelIDsThisRound map[int]struct{}
	ExcludedChannelIDs           map[int]struct{}
	ChannelAttemptCounts         map[int]int
	AttemptCount                 int
	RetryRound                   int
	LastChannelID                int
	resetNextTry                 bool
}

type retryChannelSelector func(group string, model string, requestPath string, attempted map[int]struct{}, avoidChannelID int) (*model.Channel, error)

func (p *RetryParam) GetRetry() int {
	if p.Retry == nil {
		return 0
	}
	return *p.Retry
}

func (p *RetryParam) SetRetry(retry int) {
	p.Retry = &retry
}

func (p *RetryParam) IncreaseRetry() {
	if p.resetNextTry {
		p.resetNextTry = false
		return
	}
	if p.Retry == nil {
		p.Retry = new(int)
	}
	*p.Retry++
}

func (p *RetryParam) ResetRetryNextTry() {
	p.resetNextTry = true
}

func (p *RetryParam) RecordAttempt(channelID int) {
	if channelID == 0 {
		return
	}
	if p.AttemptedChannelIDsThisRound == nil {
		p.AttemptedChannelIDsThisRound = make(map[int]struct{})
	}
	if p.ChannelAttemptCounts == nil {
		p.ChannelAttemptCounts = make(map[int]int)
	}
	p.AttemptedChannelIDsThisRound[channelID] = struct{}{}
	p.ChannelAttemptCounts[channelID]++
	p.AttemptCount++
	p.LastChannelID = channelID
}

func (p *RetryParam) ExcludeChannel(channelID int) {
	if channelID == 0 {
		return
	}
	if p.ExcludedChannelIDs == nil {
		p.ExcludedChannelIDs = make(map[int]struct{})
	}
	p.ExcludedChannelIDs[channelID] = struct{}{}
}

func (p *RetryParam) StartNextRound() {
	p.RetryRound++
	p.AttemptedChannelIDsThisRound = make(map[int]struct{})
}

func (p *RetryParam) selectionExclusions() map[int]struct{} {
	if len(p.ExcludedChannelIDs) == 0 {
		return p.AttemptedChannelIDsThisRound
	}
	excluded := make(map[int]struct{}, len(p.ExcludedChannelIDs)+len(p.AttemptedChannelIDsThisRound))
	for channelID := range p.ExcludedChannelIDs {
		excluded[channelID] = struct{}{}
	}
	for channelID := range p.AttemptedChannelIDsThisRound {
		excluded[channelID] = struct{}{}
	}
	return excluded
}

// CacheGetRandomSatisfiedChannel selects without replacement inside a request
// round. Once every currently visible candidate has been attempted, it opens a
// new round and allows candidates to be reused.
func CacheGetRandomSatisfiedChannel(param *RetryParam) (*model.Channel, string, error) {
	if !operation_setting.GetRetryPolicySetting().SafetyEnabled {
		return cacheGetRandomSatisfiedChannelLegacy(param)
	}
	return cacheGetRandomSatisfiedChannelByRound(param)
}

func cacheGetRandomSatisfiedChannelByRound(param *RetryParam) (*model.Channel, string, error) {
	userGroup := common.GetContextKeyString(param.Ctx, constant.ContextKeyUserGroup)
	groups := []string{param.TokenGroup}
	if param.TokenGroup == "auto" {
		groups = GetRequestAutoGroups(param.Ctx, userGroup)
		if len(groups) == 0 {
			return nil, param.TokenGroup, errors.New("auto groups is not enabled")
		}
		crossGroupRetry := common.GetContextKeyBool(param.Ctx, constant.ContextKeyTokenCrossGroupRetry)
		currentGroup := common.GetContextKeyString(param.Ctx, constant.ContextKeyAutoGroup)
		if currentGroup != "" {
			groups = moveGroupFirst(groups, currentGroup)
		}
		if !crossGroupRetry && len(groups) > 1 {
			groups = groups[:1]
		}
	}

	channel, selectGroup, err := selectRetryChannelForGroups(param, groups, model.GetRandomSatisfiedChannelForRetry)
	if channel != nil && param.TokenGroup == "auto" {
		common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroup, selectGroup)
	}
	return channel, selectGroup, err
}

func cacheGetRandomSatisfiedChannelLegacy(param *RetryParam) (*model.Channel, string, error) {
	var channel *model.Channel
	var err error
	selectGroup := param.TokenGroup
	userGroup := common.GetContextKeyString(param.Ctx, constant.ContextKeyUserGroup)

	if param.TokenGroup == "auto" {
		autoGroups := GetRequestAutoGroups(param.Ctx, userGroup)
		if len(autoGroups) == 0 {
			return nil, selectGroup, errors.New("auto groups is not enabled")
		}

		// startGroupIndex: the group index to start searching from
		// startGroupIndex: 开始搜索的分组索引
		startGroupIndex := 0
		crossGroupRetry := common.GetContextKeyBool(param.Ctx, constant.ContextKeyTokenCrossGroupRetry)

		if lastGroupIndex, exists := common.GetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex); exists {
			if idx, ok := lastGroupIndex.(int); ok {
				startGroupIndex = idx
			}
		}

		for i := startGroupIndex; i < len(autoGroups); i++ {
			autoGroup := autoGroups[i]
			priorityRetry := param.GetRetry()
			if i > startGroupIndex {
				priorityRetry = 0
			}
			logger.LogDebug(param.Ctx, "Auto selecting group: %s, priorityRetry: %d", autoGroup, priorityRetry)

			channel, _ = model.GetRandomSatisfiedChannel(autoGroup, param.ModelName, priorityRetry, param.RequestPath)
			if channel == nil {
				logger.LogDebug(param.Ctx, "No available channel in group %s for model %s at priorityRetry %d, trying next group", autoGroup, param.ModelName, priorityRetry)
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i+1)
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupRetryIndex, 0)
				param.SetRetry(0)
				continue
			}
			common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroup, autoGroup)
			selectGroup = autoGroup
			logger.LogDebug(param.Ctx, "Auto selected group: %s", autoGroup)

			if crossGroupRetry && priorityRetry >= common.RetryTimes {
				logger.LogDebug(param.Ctx, "Current group %s retries exhausted (priorityRetry=%d >= RetryTimes=%d), preparing switch to next group for next retry", autoGroup, priorityRetry, common.RetryTimes)
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i+1)
				param.SetRetry(0)
				param.ResetRetryNextTry()
			} else {
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i)
			}
			break
		}
	} else {
		channel, err = model.GetRandomSatisfiedChannel(param.TokenGroup, param.ModelName, param.GetRetry(), param.RequestPath)
		if err != nil {
			return nil, param.TokenGroup, err
		}
	}
	return channel, selectGroup, nil
}

func selectRetryChannelForGroups(param *RetryParam, groups []string, selector retryChannelSelector) (*model.Channel, string, error) {
	selectGroup := param.TokenGroup
	for pass := 0; pass < 2; pass++ {
		for _, group := range groups {
			logger.LogDebug(param.Ctx, "retry round %d selecting group %s", param.RetryRound, group)
			channel, err := selector(
				group,
				param.ModelName,
				param.RequestPath,
				param.selectionExclusions(),
				param.LastChannelID,
			)
			if err != nil {
				return nil, group, err
			}
			if channel == nil {
				continue
			}
			selectGroup = group
			return channel, selectGroup, nil
		}
		if len(param.AttemptedChannelIDsThisRound) == 0 {
			break
		}
		param.StartNextRound()
	}
	return nil, selectGroup, nil
}

func moveGroupFirst(groups []string, preferred string) []string {
	result := make([]string, 0, len(groups))
	for _, group := range groups {
		if group == preferred {
			result = append(result, group)
			break
		}
	}
	for _, group := range groups {
		if group != preferred {
			result = append(result, group)
		}
	}
	return result
}
