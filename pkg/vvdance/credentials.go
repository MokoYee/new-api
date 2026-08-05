package vvdance

import (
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
