package taskcommon

import (
	"strings"

	"github.com/QuantumNous/new-api/model"
)

// MatchVideoAssetBindings 只返回错误消息中精确出现的已登记上游素材。
// 错误协议由各供应商适配器判断，本函数不推断任何供应商语义。
func MatchVideoAssetBindings(message string, bindings map[string]string) map[string]string {
	message = strings.ToLower(strings.TrimSpace(message))
	if message == "" || len(bindings) == 0 {
		return nil
	}
	matched := make(map[string]string)
	for publicAssetID, upstreamAssetID := range bindings {
		upstreamAssetID = model.NormalizeVideoAssetID(upstreamAssetID)
		if upstreamAssetID != "" && containsExactVideoAssetID(message, strings.ToLower(upstreamAssetID)) {
			matched[publicAssetID] = upstreamAssetID
		}
	}
	if len(matched) == 0 {
		return nil
	}
	return matched
}

func containsExactVideoAssetID(message, assetID string) bool {
	for offset := 0; offset < len(message); {
		index := strings.Index(message[offset:], assetID)
		if index < 0 {
			return false
		}
		index += offset
		end := index + len(assetID)
		beforeDelimited := index == 0 || !isVideoAssetIDByte(message[index-1])
		afterDelimited := end == len(message) || !isVideoAssetIDByte(message[end])
		if beforeDelimited && afterDelimited {
			return true
		}
		offset = index + 1
	}
	return false
}

func isVideoAssetIDByte(value byte) bool {
	return value >= 'a' && value <= 'z' || value >= '0' && value <= '9' || value == '-' || value == '_'
}
