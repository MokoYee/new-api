package vvdance

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	materialSignatureAlgorithm = "HMAC-SHA256"
	materialSignedHeaders      = "content-type;host;x-content-sha256;x-date"
)

type SignedMaterialHeaders struct {
	Authorization string
	ContentSHA256 string
	Date          string
}

func SignMaterialRequest(method string, target *url.URL, body []byte, credentials Credentials, region, service string, now time.Time) (SignedMaterialHeaders, error) {
	if target == nil || target.Host == "" {
		return SignedMaterialHeaders{}, fmt.Errorf("material request URL is invalid")
	}
	if strings.TrimSpace(credentials.APIKey) == "" || strings.TrimSpace(credentials.APISecret) == "" {
		return SignedMaterialHeaders{}, fmt.Errorf("material credentials are required")
	}
	region = strings.TrimSpace(region)
	service = strings.TrimSpace(service)
	if region == "" || service == "" {
		return SignedMaterialHeaders{}, fmt.Errorf("material signing scope is incomplete")
	}

	payloadHash := materialSHA256Hex(body)
	now = now.UTC()
	xDate := now.Format("20060102T150405Z")
	shortDate := now.Format("20060102")
	canonicalURI := target.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalHeaders := "content-type:application/json\n" +
		"host:" + strings.ToLower(target.Host) + "\n" +
		"x-content-sha256:" + payloadHash + "\n" +
		"x-date:" + xDate + "\n"
	canonicalRequest := strings.Join([]string{
		strings.ToUpper(strings.TrimSpace(method)),
		canonicalURI,
		materialCanonicalQuery(target.Query()),
		canonicalHeaders,
		materialSignedHeaders,
		payloadHash,
	}, "\n")
	credentialScope := shortDate + "/" + region + "/" + service + "/request"
	stringToSign := strings.Join([]string{
		materialSignatureAlgorithm,
		xDate,
		credentialScope,
		materialSHA256Hex([]byte(canonicalRequest)),
	}, "\n")

	dateKey := materialHMACSHA256([]byte(credentials.APISecret), shortDate)
	regionKey := materialHMACSHA256(dateKey, region)
	serviceKey := materialHMACSHA256(regionKey, service)
	signingKey := materialHMACSHA256(serviceKey, "request")
	signature := hex.EncodeToString(materialHMACSHA256(signingKey, stringToSign))
	return SignedMaterialHeaders{
		Authorization: materialSignatureAlgorithm +
			" Credential=" + credentials.APIKey + "/" + credentialScope +
			", SignedHeaders=" + materialSignedHeaders +
			", Signature=" + signature,
		ContentSHA256: payloadHash,
		Date:          xDate,
	}, nil
}

func ApplyMaterialHeaders(req *http.Request, headers SignedMaterialHeaders) {
	if req == nil {
		return
	}
	req.Header.Set("Authorization", headers.Authorization)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Content-Sha256", headers.ContentSHA256)
	req.Header.Set("X-Date", headers.Date)
}

func materialCanonicalQuery(values url.Values) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(values))
	for _, key := range keys {
		items := append([]string(nil), values[key]...)
		sort.Strings(items)
		for _, value := range items {
			parts = append(parts, materialEscapeQuery(key)+"="+materialEscapeQuery(value))
		}
	}
	return strings.Join(parts, "&")
}

func materialEscapeQuery(value string) string {
	return strings.ReplaceAll(url.QueryEscape(value), "+", "%20")
}

func materialSHA256Hex(value []byte) string {
	digest := sha256.Sum256(value)
	return hex.EncodeToString(digest[:])
}

func materialHMACSHA256(key []byte, value string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(value))
	return mac.Sum(nil)
}
