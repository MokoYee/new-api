package seedancebearer

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	DefaultProjectName    = "default"
	DefaultMaterialRegion = "cn-beijing"
)

var regionPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// NormalizeAPIKey 校验并规范化 Bearer Seedance 单凭证。
// 素材与视频任务共用同一凭证，因此禁止将多 Key 编码进有状态渠道。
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

// NormalizeHTTPSBaseURL 校验 Bearer Seedance 视频或素材接入地址。
// 允许部署路径前缀，例如官方地址中的 /seedance，但不允许查询参数或用户信息。
func NormalizeHTTPSBaseURL(value string) (string, error) {
	value = strings.TrimRight(strings.TrimSpace(value), "/")
	parsed, err := url.Parse(value)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Hostname() == "" {
		return "", fmt.Errorf("base URL must be a valid HTTPS URL")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("base URL must not contain user info, query, or fragment")
	}
	return parsed.String(), nil
}

// NormalizeProjectName 校验渠道固定的素材项目名，禁止由客户请求切换上游命名空间。
func NormalizeProjectName(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		value = DefaultProjectName
	}
	if utf8.RuneCountInString(value) > 255 || strings.ContainsAny(value, "\r\n") {
		return "", fmt.Errorf("material project name must contain 1 to 255 characters without line breaks")
	}
	return value, nil
}

// NormalizeRegion 校验并规范化统一素材路由使用的 Region，留空时使用北京区域。
func NormalizeRegion(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return DefaultMaterialRegion, nil
	}
	if !regionPattern.MatchString(value) {
		return "", fmt.Errorf("material region is invalid")
	}
	return value, nil
}
