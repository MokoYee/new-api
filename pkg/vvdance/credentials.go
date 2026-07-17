package vvdance

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

type Credentials struct {
	APIKey    string
	APISecret string
}

func ParseCredentials(value string) (Credentials, error) {
	if strings.ContainsAny(value, "\r\n") {
		return Credentials{}, fmt.Errorf("credentials must contain exactly one key pair")
	}
	parts := strings.Split(value, "|")
	if len(parts) != 2 {
		return Credentials{}, fmt.Errorf("credentials must use API_KEY|API_SECRET format")
	}
	credentials := Credentials{
		APIKey:    strings.TrimSpace(parts[0]),
		APISecret: strings.TrimSpace(parts[1]),
	}
	if credentials.APIKey == "" || credentials.APISecret == "" {
		return Credentials{}, fmt.Errorf("API key and API secret are required")
	}
	return credentials, nil
}

func Sign(apiSecret, method, path, timestamp string, body []byte) string {
	bodyDigest := sha256.Sum256(body)
	canonical := strings.ToUpper(method) + "\n" + path + "\n" + timestamp + "\n" + hex.EncodeToString(bodyDigest[:])
	mac := hmac.New(sha256.New, []byte(apiSecret))
	_, _ = mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}
