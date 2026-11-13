package service

import (
	"fmt"
	"net/http"
	"strings"
)

// videoMaterialAssetFailureClassifier 由适配器识别详情中的明确业务拒绝。
// WARNING：HTTP 200 的 Failed 不等于服务器故障，未知错误仍须保留原有恢复策略。
type videoMaterialAssetFailureClassifier interface {
	classifyAssetFailure(code, message string) *videoMaterialAdapterError
}

// classifySeedanceMaterialModeration 仅识别已知审核错误族，禁止根据敏感字样猜测错误性质。
// 素材查询的传输状态仍是 200；400 仅表示该素材不能用于本次视频提交。
func classifySeedanceMaterialModeration(code, message string) *videoMaterialAdapterError {
	code = strings.TrimSpace(code)
	family, _, _ := strings.Cut(code, ".")
	switch family {
	case "InputImageSensitiveContentDetected", "InputTextSensitiveContentDetected",
		"InputVideoSensitiveContentDetected", "InputAudioSensitiveContentDetected":
	default:
		return nil
	}
	code, message = VideoMaterialPublicErrorText(code, message, code, "The input asset was rejected by content moderation.")
	return &videoMaterialAdapterError{
		Cause: fmt.Errorf("%s", message), StatusCode: http.StatusBadRequest,
		UpstreamCode: code, UpstreamMessage: message,
	}
}

func (mlsvnexVideoMaterialAdapter) classifyAssetFailure(code, message string) *videoMaterialAdapterError {
	return classifySeedanceMaterialModeration(code, message)
}

func (bytePlusDanceVideoMaterialAdapter) classifyAssetFailure(code, message string) *videoMaterialAdapterError {
	return classifySeedanceMaterialModeration(code, message)
}

func (seedanceBearerVideoMaterialAdapter) classifyAssetFailure(code, message string) *videoMaterialAdapterError {
	return classifySeedanceMaterialModeration(code, message)
}

func (dxSeedanceVideoMaterialAdapter) classifyAssetFailure(code, message string) *videoMaterialAdapterError {
	return classifySeedanceMaterialModeration(code, message)
}

func (sophnetVideoMaterialAdapter) classifyAssetFailure(code, message string) *videoMaterialAdapterError {
	return classifySeedanceMaterialModeration(code, message)
}

func (vvdanceVideoMaterialAdapter) classifyAssetFailure(code, message string) *videoMaterialAdapterError {
	return classifySeedanceMaterialModeration(code, message)
}

func (aipingVideoMaterialAdapter) classifyAssetFailure(code, message string) *videoMaterialAdapterError {
	return classifySeedanceMaterialModeration(code, message)
}

func (ecloudDanceVideoMaterialAdapter) classifyAssetFailure(code, message string) *videoMaterialAdapterError {
	return classifySeedanceMaterialModeration(code, message)
}

func (turboVideoMaterialAdapter) classifyAssetFailure(code, message string) *videoMaterialAdapterError {
	return classifySeedanceMaterialModeration(code, message)
}
