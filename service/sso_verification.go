package service

import (
	"encoding/hex"
	"encoding/json"
	"github.com/QuantumNous/new-api/common"
)

// VerificationScopeSSOClientManage 将应用信任配置变更与现有安全验证体系对接。
const VerificationScopeSSOClientManage = "sso.client.manage"

// SSOClientVerificationContext 绑定客户端、操作和完整请求正文摘要，防止验证后替换回调地址。
type SSOClientVerificationContext struct {
	ClientID    string `json:"client_id"`
	Action      string `json:"action"`
	PayloadHash string `json:"payload_hash"`
}

func normalizeSSOVerificationContext(raw json.RawMessage, fields map[string]json.RawMessage) (SSOClientVerificationContext, error) {
	var context SSOClientVerificationContext
	if len(fields) != 3 || common.Unmarshal(raw, &context) != nil || len(context.ClientID) > 64 {
		return context, ErrVerificationContextInvalid
	}
	decoded, err := hex.DecodeString(context.PayloadHash)
	if err != nil || len(decoded) != 32 || hex.EncodeToString(decoded) != context.PayloadHash {
		return context, ErrVerificationContextInvalid
	}
	switch context.Action {
	case "create":
		if context.ClientID != "" {
			return context, ErrVerificationContextInvalid
		}
	case "update", "rotate":
		if context.ClientID == "" {
			return context, ErrVerificationContextInvalid
		}
	default:
		return context, ErrVerificationContextInvalid
	}
	return context, nil
}
