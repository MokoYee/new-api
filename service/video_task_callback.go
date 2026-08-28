package service

import (
	"fmt"
	"net/url"
	"strings"
)

const videoTaskCallbackURLLimit = 2048

// NormalizeVideoTaskCallbackURL 校验 Ark 任务回调地址并返回规范化 URL。
// 回调地址来自客户端，后续请求必须通过 SSRF 防护客户端发送；这里先拒绝
// 非 HTTPS、带用户信息或 fragment 的地址，避免把任务结果发送到不透明目标。
func NormalizeVideoTaskCallbackURL(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if len(value) > videoTaskCallbackURLLimit {
		return "", fmt.Errorf("callback_url cannot exceed %d bytes", videoTaskCallbackURLLimit)
	}
	parsed, err := url.Parse(value)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" {
		return "", fmt.Errorf("callback_url must be a public HTTPS URL without user info or fragment")
	}
	if err := ValidateSSRFProtectedFetchURL(value); err != nil {
		return "", fmt.Errorf("callback_url must be publicly accessible: %w", err)
	}
	return parsed.String(), nil
}
