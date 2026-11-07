package eclouddance

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

type Credentials struct {
	VideoAPIKey       string
	MaterialAccessKey string
	MaterialSecretKey string
}

var materialPoolIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// ParseCredentials 解析渠道密钥字段中的三段凭证，避免把素材 SK 放入会返回前端的 setting。
func ParseCredentials(value string) (Credentials, error) {
	if strings.ContainsAny(value, "\r\n") || strings.Count(value, "|") != 2 {
		return Credentials{}, fmt.Errorf("credentials must use video-api-key|material-access-key|material-secret-key format")
	}
	parts := strings.Split(value, "|")
	credentials := Credentials{
		VideoAPIKey:       strings.TrimSpace(parts[0]),
		MaterialAccessKey: strings.TrimSpace(parts[1]),
		MaterialSecretKey: strings.TrimSpace(parts[2]),
	}
	if credentials.VideoAPIKey == "" || credentials.MaterialAccessKey == "" || credentials.MaterialSecretKey == "" {
		return Credentials{}, fmt.Errorf("video API key, material access key, and material secret key are required")
	}
	return credentials, nil
}

func ValidateMaterialPoolID(value string) error {
	if !materialPoolIDPattern.MatchString(strings.TrimSpace(value)) {
		return fmt.Errorf("material pool-id must contain 1 to 128 letters, numbers, dots, underscores, or hyphens")
	}
	return nil
}

// NormalizeHTTPSBaseURL 只接受不携带认证信息、查询参数或片段的 HTTPS 地址。
func NormalizeHTTPSBaseURL(value string) (string, error) {
	value = strings.TrimSpace(value)
	parsed, err := url.Parse(value)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Hostname() == "" {
		return "", fmt.Errorf("base URL must be a valid HTTPS URL")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("base URL must not contain user info, query, or fragment")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

// NormalizeHTTPSOrigin 校验不带路径的 HTTPS Origin，避免素材签名路径与实际请求路径不一致。
func NormalizeHTTPSOrigin(value string) (string, error) {
	normalized, err := NormalizeHTTPSBaseURL(value)
	if err != nil {
		return "", err
	}
	parsed, err := url.Parse(normalized)
	if err != nil {
		return "", fmt.Errorf("base URL must be a valid HTTPS origin")
	}
	if parsed.EscapedPath() != "" && parsed.EscapedPath() != "/" {
		return "", fmt.Errorf("base URL must be an HTTPS origin without a path")
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}
