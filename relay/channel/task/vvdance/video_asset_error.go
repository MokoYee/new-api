package vvdance

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
)

type vvdanceVideoTaskErrorEnvelope struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// confirmedMissingVideoAssetBindings 识别 VVDance 本地素材层及其底层 Ark 的素材失效响应。
func confirmedMissingVideoAssetBindings(taskErr *dto.TaskError, bindings map[string]string) map[string]string {
	if taskErr == nil || taskErr.StatusCode != http.StatusBadRequest || taskErr.Code != "fail_to_fetch_task" {
		return nil
	}
	var envelope vvdanceVideoTaskErrorEnvelope
	if err := common.Unmarshal([]byte(strings.TrimSpace(taskErr.Message)), &envelope); err != nil {
		return nil
	}
	code := strings.ToLower(strings.TrimSpace(envelope.Error.Code))
	message := strings.ToLower(strings.TrimSpace(envelope.Error.Message))
	localAssetMissing := code == "local_asset_not_found" &&
		strings.Contains(message, "referenced local asset is missing")
	arkAssetMissing := strings.HasPrefix(code, "invalidparameter") &&
		((strings.Contains(message, "specified asset") && strings.Contains(message, "not found")) ||
			(strings.Contains(message, "sid[") && strings.Contains(message, "] is invalid")))
	if !localAssetMissing && !arkAssetMissing {
		return nil
	}
	return taskcommon.MatchVideoAssetBindings(message, bindings)
}
