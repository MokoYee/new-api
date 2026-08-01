package byteplusdance

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

const DefaultMaterialRegion = "ap-southeast-1"

type Credentials struct {
	VideoAPIKey       string
	MaterialAccessKey string
	MaterialSecretKey string
}

var regionPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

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

func NormalizeHTTPSOrigin(value string) (string, error) {
	normalized, err := NormalizeHTTPSBaseURL(value)
	if err != nil {
		return "", err
	}
	parsed, err := url.Parse(normalized)
	if err != nil || (parsed.EscapedPath() != "" && parsed.EscapedPath() != "/") {
		return "", fmt.Errorf("base URL must be an HTTPS origin without a path")
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

func NormalizeRegion(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if !regionPattern.MatchString(value) {
		return "", fmt.Errorf("material region is invalid")
	}
	return value, nil
}

// NormalizeProjectName 校验渠道内部的 BytePlus 素材项目名，禁止客户请求决定上游项目。
func NormalizeProjectName(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("material project name is required")
	}
	if utf8.RuneCountInString(value) > 255 || strings.ContainsAny(value, "\r\n") {
		return "", fmt.Errorf("material project name must contain 1 to 255 characters without line breaks")
	}
	return value, nil
}
