package service

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

const videoTaskCallbackURLLimit = 2048

// NormalizeVideoTaskCallbackURL 校验 Ark 任务回调地址并返回规范化 URL。
// Ark 允许 HTTP/HTTPS 域名回调，但不接受 IP 字面量；后续请求仍必须通过
// SSRF 防护客户端发送，避免把任务结果发送到内网或其它不透明目标。
func NormalizeVideoTaskCallbackURL(value string) (string, error) {
	return normalizeVideoCallbackURL(value, false, true)
}

// normalizeVideoCallbackURL 复用不同 Ark 能力的回调地址校验规则。
// 真人认证会话的 CallbackURL 是上游接口字段，保留其历史 HTTPS/IP 兼容性；
// 统一视频任务的 callback_url 使用 NormalizeVideoTaskCallbackURL 的更严格规则。
func normalizeVideoCallbackURL(value string, requireHTTPS, rejectIPLiteral bool) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if len(value) > videoTaskCallbackURLLimit {
		return "", fmt.Errorf("callback_url cannot exceed %d bytes", videoTaskCallbackURLLimit)
	}
	schemeDescription := "public HTTP or HTTPS domain"
	if requireHTTPS {
		schemeDescription = "public HTTPS URL"
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" ||
		(!strings.EqualFold(parsed.Scheme, "https") && (requireHTTPS || !strings.EqualFold(parsed.Scheme, "http"))) {
		return "", fmt.Errorf("callback_url must be a %s without user info or fragment", schemeDescription)
	}
	if rejectIPLiteral && net.ParseIP(parsed.Hostname()) != nil {
		return "", fmt.Errorf("callback_url must use a domain name instead of an IP address")
	}
	if err := ValidateSSRFProtectedFetchURL(value); err != nil {
		return "", fmt.Errorf("callback_url must be publicly accessible: %w", err)
	}
	return parsed.String(), nil
}
