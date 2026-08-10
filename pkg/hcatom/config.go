package hcatom

import (
	"fmt"
	"net/url"
	"strings"
)

// NormalizeAPIKey 校验并规范化 HC Atom 单凭证。
// 素材和任务都绑定同一凭证，禁止把多 Key 编码混入有状态渠道。
func NormalizeAPIKey(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("API key is required")
	}
	if strings.ContainsAny(value, "|\r\n") {
		return "", fmt.Errorf("API key cannot contain separators or line breaks")
	}
	return value, nil
}

// NormalizeHTTPSOrigin 校验 HC Atom 接入域名。
// 该渠道的视频和素材接口共用同一域名，因此不接受路径、查询参数或用户信息。
func NormalizeHTTPSOrigin(value string) (string, error) {
	value = strings.TrimRight(strings.TrimSpace(value), "/")
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.EscapedPath() != "" && parsed.EscapedPath() != "/") {
		return "", fmt.Errorf("base URL must be an HTTPS origin")
	}
	return value, nil
}
