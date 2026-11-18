package common

import "strings"

// TokenMarketGroupPrefix 是需要在普通用户分组视图中默认隐藏的分组前缀。
const TokenMarketGroupPrefix = "tm-"

// IsTokenMarketGroup 判断分组是否属于 Token 市场内部使用分组。
func IsTokenMarketGroup(groupName string) bool {
	return strings.HasPrefix(groupName, TokenMarketGroupPrefix)
}
