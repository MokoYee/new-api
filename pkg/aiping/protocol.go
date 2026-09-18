package aiping

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/seedancebearer"
)

const (
	TaskPath    = "/api/v1/multimodal/sd/videos/contents/generations/tasks"
	AssetPath   = "/api/v1/multimodal/sd/assets"
	VisualPath  = "/api/v1/multimodal/sd/visual"
	ProjectName = "default"
)

// NormalizeBaseURL 统一接受站点地址或文档中的 /api/v1 地址，避免拼接重复前缀。
func NormalizeBaseURL(value string) (string, error) {
	base, err := seedancebearer.NormalizeHTTPSBaseURL(value)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(base, "/api/v1"), nil
}

type upstreamError struct {
	Code    int    `json:"code"`
	Message string `json:"msg"`
}

type taskError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Type    string `json:"type"`
}

// NormalizeTaskError 将 AI-Ping 的数字错误封装转换为任务层已有的 error 对象。
// 不根据含混的 403 推断素材丢失，也不据此触发重传。
func NormalizeTaskError(body []byte, statusCode int) ([]byte, error) {
	var envelope upstreamError
	if err := common.Unmarshal(body, &envelope); err != nil {
		return body, nil
	}
	if envelope.Code == 0 || envelope.Code == http.StatusOK || envelope.Message == "" {
		return body, nil
	}
	if statusCode < http.StatusBadRequest {
		statusCode = http.StatusBadGateway
	}
	return common.Marshal(struct {
		Status string    `json:"status"`
		Error  taskError `json:"error"`
	}{Status: "failed", Error: taskError{Code: fmt.Sprintf("HTTP_%d", envelope.Code), Message: envelope.Message, Type: http.StatusText(statusCode)}})
}
