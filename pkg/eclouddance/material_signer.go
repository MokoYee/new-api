package eclouddance

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	materialSignatureMethod  = "HmacSHA256"
	materialSignatureVersion = "V2.0"
	materialAPIVersion       = "2016-12-05"
)

var beijingLocation = time.FixedZone("CST", 8*60*60)

// SignMaterialURL 按移动云素材接口规则生成一次性签名 URL。
// now 和 nonce 由调用方传入，便于对签名契约做确定性测试。
func SignMaterialURL(method, baseURL, requestPath, accessKey, secretKey string, now time.Time, nonce []byte) (string, error) {
	baseURL, err := NormalizeHTTPSOrigin(baseURL)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(accessKey) == "" || strings.TrimSpace(secretKey) == "" {
		return "", fmt.Errorf("material credentials are required")
	}
	if !strings.HasPrefix(requestPath, "/") || len(nonce) == 0 {
		return "", fmt.Errorf("material request path and nonce are required")
	}
	params := map[string]string{
		"AccessKey":        strings.TrimSpace(accessKey),
		"Timestamp":        now.In(beijingLocation).Format("2006-01-02T15:04:05Z"),
		"SignatureMethod":  materialSignatureMethod,
		"SignatureVersion": materialSignatureVersion,
		"SignatureNonce":   hex.EncodeToString(nonce),
		"Version":          materialAPIVersion,
	}
	canonicalizedQuery := canonicalQuery(params)
	digest := sha256.Sum256([]byte(canonicalizedQuery))
	stringToSign := strings.ToUpper(strings.TrimSpace(method)) + "\n" + percentEncode(requestPath) + "\n" + hex.EncodeToString(digest[:])
	mac := hmac.New(sha256.New, []byte("BC_SIGNATURE&"+strings.TrimSpace(secretKey)))
	if _, err := mac.Write([]byte(stringToSign)); err != nil {
		return "", fmt.Errorf("sign material request: %w", err)
	}
	params["Signature"] = hex.EncodeToString(mac.Sum(nil))
	return baseURL + requestPath + "?" + canonicalQuery(params), nil
}

func canonicalQuery(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, percentEncode(key)+"="+percentEncode(params[key]))
	}
	return strings.Join(parts, "&")
}

func percentEncode(value string) string {
	encoded := url.QueryEscape(value)
	encoded = strings.ReplaceAll(encoded, "+", "%20")
	encoded = strings.ReplaceAll(encoded, "*", "%2A")
	return strings.ReplaceAll(encoded, "%7E", "~")
}
