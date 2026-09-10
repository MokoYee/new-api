package model

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// UsageStatsUserOption 仅包含统计筛选所需的标识，不复用携带账户资料的 User。
type UsageStatsUserOption struct {
	ID          int    `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

func SearchUsageStatsUserOptions(ctx context.Context, keyword string) ([]UsageStatsUserOption, error) {
	keyword = strings.TrimSpace(keyword)
	if utf8.RuneCountInString(keyword) > 128 {
		return nil, fmt.Errorf("keyword must not exceed 128 characters")
	}
	options := make([]UsageStatsUserOption, 0)
	if keyword == "" {
		return options, nil
	}
	// 前缀搜索使用用户名索引；历史统计允许选择已删除账户，不扫描日志或计算总数。
	pattern := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(keyword) + "%"
	err := DB.WithContext(ctx).Unscoped().Model(&User{}).
		Select("id", "username", "display_name").
		Where("username LIKE ? ESCAPE '!'", pattern).
		Order("username").Limit(20).Find(&options).Error
	return options, err
}
