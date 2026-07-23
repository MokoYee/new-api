package taskcommon

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

type arkVideoTaskErrorEnvelope struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// ConfirmedArkMissingVideoAssetBindings 识别方舟兼容任务接口明确返回的素材缺失。
// 调用该函数代表适配器确认其上游遵循该错误契约；其它适配器不得直接复用猜测。
func ConfirmedArkMissingVideoAssetBindings(taskErr *dto.TaskError, bindings map[string]string) map[string]string {
	if taskErr == nil || taskErr.StatusCode != http.StatusBadRequest || taskErr.Code != "fail_to_fetch_task" || len(bindings) == 0 {
		return nil
	}
	var envelope arkVideoTaskErrorEnvelope
	if err := common.Unmarshal([]byte(strings.TrimSpace(taskErr.Message)), &envelope); err != nil {
		return nil
	}
	code := strings.ToLower(strings.TrimSpace(envelope.Error.Code))
	message := strings.ToLower(strings.TrimSpace(envelope.Error.Message))
	missingAsset := strings.Contains(message, "specified asset") && strings.Contains(message, "not found")
	invalidSID := strings.Contains(message, "sid[") && strings.Contains(message, "] is invalid")
	if !strings.HasPrefix(code, "invalidparameter") || (!missingAsset && !invalidSID) {
		return nil
	}
	matched := make(map[string]string)
	for publicAssetID, upstreamAssetID := range bindings {
		upstreamAssetID = model.NormalizeVideoAssetID(upstreamAssetID)
		if upstreamAssetID != "" && containsExactVideoAssetID(message, strings.ToLower(upstreamAssetID)) {
			matched[publicAssetID] = upstreamAssetID
		}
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
