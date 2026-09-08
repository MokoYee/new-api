package seedancebearer

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
)

type videoTaskErrorEnvelope struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// confirmedMissingVideoAssetBindings 仅识别 Bearer Seedance 明确返回的素材不存在错误，
// 并要求错误正文精确点名本次请求中已登记的上游素材 ID。
func confirmedMissingVideoAssetBindings(taskErr *dto.TaskError, bindings map[string]string) map[string]string {
	if taskErr == nil || taskErr.StatusCode != http.StatusBadRequest || taskErr.Code != "fail_to_fetch_task" {
		return nil
	}
	var envelope videoTaskErrorEnvelope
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
	return taskcommon.MatchVideoAssetBindings(message, bindings)
}
