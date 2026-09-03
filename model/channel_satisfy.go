package model

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

// HasAbilityForGroupsModel 判断模型是否在指定分组中配置过渠道能力。
// 它保留禁用渠道，用于区分“模型不存在”和“模型存在但渠道暂不可用”。
func HasAbilityForGroupsModel(groups []string, modelName string) (bool, error) {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" || len(groups) == 0 {
		return false, nil
	}
	uniqueGroups := make([]string, 0, len(groups))
	seenGroups := make(map[string]struct{}, len(groups))
	for _, group := range groups {
		group = strings.TrimSpace(group)
		if group == "" {
			continue
		}
		if _, exists := seenGroups[group]; exists {
			continue
		}
		seenGroups[group] = struct{}{}
		uniqueGroups = append(uniqueGroups, group)
	}
	if len(uniqueGroups) == 0 {
		return false, nil
	}
	models := []string{modelName}
	if normalized := ratio_setting.FormatMatchingModelName(modelName); normalized != "" && normalized != modelName {
		models = append(models, normalized)
	}
	var count int64
	err := DB.Model(&Ability{}).
		Where(map[string]any{"group": uniqueGroups, "model": models}).
		Count(&count).Error
	return count > 0, err
}

func HasEnabledChannelTypeForGroupModel(group string, modelName string, channelType int) (bool, error) {
	ids, err := GetEnabledChannelIDsForGroupModel(group, modelName)
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		channel, err := GetChannelById(id, false)
		if err != nil {
			return false, err
		}
		if channel.Type == channelType && channel.Status == common.ChannelStatusEnabled {
			return true, nil
		}
	}
	return false, nil
}

func IsChannelEnabledForGroupModel(group string, modelName string, channelID int) bool {
	if group == "" || modelName == "" || channelID <= 0 {
		return false
	}
	if !common.MemoryCacheEnabled {
		return isChannelEnabledForGroupModelDB(group, modelName, channelID)
	}

	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	if group2model2channels == nil {
		return false
	}

	if isChannelIDInList(group2model2channels[group][modelName], channelID) {
		return true
	}
	normalized := ratio_setting.FormatMatchingModelName(modelName)
	if normalized != "" && normalized != modelName {
		return isChannelIDInList(group2model2channels[group][normalized], channelID)
	}
	return false
}

func IsChannelEnabledForAnyGroupModel(groups []string, modelName string, channelID int) bool {
	if len(groups) == 0 {
		return false
	}
	for _, g := range groups {
		if IsChannelEnabledForGroupModel(g, modelName, channelID) {
			return true
		}
	}
	return false
}

func GetEnabledChannelIDsForGroupModel(group string, modelName string) ([]int, error) {
	if group == "" || modelName == "" {
		return nil, nil
	}
	if common.MemoryCacheEnabled {
		channelSyncLock.RLock()
		defer channelSyncLock.RUnlock()
		var ids []int
		if group2model2channels != nil {
			ids = append(ids, group2model2channels[group][modelName]...)
			normalized := ratio_setting.FormatMatchingModelName(modelName)
			if normalized != "" && normalized != modelName {
				ids = append(ids, group2model2channels[group][normalized]...)
			}
		}
		return uniqueChannelIDs(ids), nil
	}
	return getEnabledChannelIDsForGroupModelDB(group, modelName)
}

func getEnabledChannelIDsForGroupModelDB(group string, modelName string) ([]int, error) {
	var ids []int
	err := DB.Model(&Ability{}).
		Where(map[string]any{
			"group":   group,
			"model":   modelName,
			"enabled": true,
		}).
		Pluck("channel_id", &ids).Error
	if err != nil {
		return nil, err
	}
	normalized := ratio_setting.FormatMatchingModelName(modelName)
	if normalized != "" && normalized != modelName {
		var normalizedIDs []int
		err = DB.Model(&Ability{}).
			Where(map[string]any{
				"group":   group,
				"model":   normalized,
				"enabled": true,
			}).
			Pluck("channel_id", &normalizedIDs).Error
		if err != nil {
			return nil, err
		}
		ids = append(ids, normalizedIDs...)
	}
	return uniqueChannelIDs(ids), nil
}

func isChannelEnabledForGroupModelDB(group string, modelName string, channelID int) bool {
	var count int64
	err := DB.Model(&Ability{}).
		Where(map[string]any{
			"group":      group,
			"model":      modelName,
			"channel_id": channelID,
			"enabled":    true,
		}).
		Count(&count).Error
	if err == nil && count > 0 {
		return true
	}
	normalized := ratio_setting.FormatMatchingModelName(modelName)
	if normalized == "" || normalized == modelName {
		return false
	}
	count = 0
	err = DB.Model(&Ability{}).
		Where(map[string]any{
			"group":      group,
			"model":      normalized,
			"channel_id": channelID,
			"enabled":    true,
		}).
		Count(&count).Error
	return err == nil && count > 0
}

func isChannelIDInList(list []int, channelID int) bool {
	for _, id := range list {
		if id == channelID {
			return true
		}
	}
	return false
}

func uniqueChannelIDs(ids []int) []int {
	if len(ids) == 0 {
		return nil
	}
	seen := map[int]struct{}{}
	unique := make([]int, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	return unique
}
