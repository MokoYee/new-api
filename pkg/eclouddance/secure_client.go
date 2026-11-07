package eclouddance

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"golang.org/x/sync/singleflight"
)

const (
	secureSDKVersion       = "0.1.0"
	maxSecureResponseBytes = 8 << 20
	publicKeyCacheTTL      = 30 * time.Minute
	publicKeyCacheLimit    = 128
)

type encryptedMessage struct {
	Nonce      []byte `json:"nonce"`
	MAC        []byte `json:"mac"`
	Key        []byte `json:"key"`
	Ciphertext []byte `json:"ciphertext"`
}

type publicKeyCacheEntry struct {
	key       *rsa.PublicKey
	expiresAt time.Time
	loadedAt  time.Time
}

var remotePublicKeys = struct {
	sync.Mutex
	entries map[string]publicKeyCacheEntry
	loads   singleflight.Group
}{entries: make(map[string]publicKeyCacheEntry)}

type SecureClient struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
}

// Do 发送移动云加密请求，并把解密后的 JSON 恢复为普通 HTTP 响应供适配器解析。
// 每次业务请求使用独立 AES Key；解密失败不会自动重放写请求。
func (c *SecureClient) Do(ctx context.Context, method, target string, plaintext []byte) (*http.Response, error) {
	if c == nil || c.HTTPClient == nil {
		return nil, fmt.Errorf("secure HTTP client is required")
	}
	baseURL, err := NormalizeHTTPSBaseURL(c.BaseURL)
	if err != nil {
		return nil, err
	}
	apiKey := strings.TrimSpace(c.APIKey)
	if apiKey == "" {
		return nil, fmt.Errorf("video API key is required")
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, err
	}
	requestTarget, err := url.Parse(strings.TrimSpace(target))
	if err != nil || !strings.EqualFold(requestTarget.Scheme, base.Scheme) || !strings.EqualFold(requestTarget.Host, base.Host) {
		return nil, fmt.Errorf("secure request target must use the configured video API origin")
	}
	publicKey, cacheKey, err := loadServerPublicKey(ctx, c.HTTPClient, baseURL, apiKey)
	if err != nil {
		return nil, err
	}
	envelope, responseKey, err := encryptRequest(plaintext, publicKey)
	if err != nil {
		return nil, err
	}
	encryptedBody, err := common.Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("marshal encrypted request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(encryptedBody))
	if err != nil {
		return nil, err
	}
	setVideoHeaders(req, apiKey)
	req.Header.Set("X-AICC-Encryption-Enable", "true")
	req.Header.Set("X-AICC-Encryption-SDK", "aicc")
	req.Header.Set("X-AICC-Encryption-Version", secureSDKVersion)
	resp, err := secureHTTPClient(c.HTTPClient).Do(req)
	if err != nil {
		return nil, err
	}
	rawResponse, readErr := readLimited(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		return nil, readErr
	}
	decrypted, decryptErr := decryptResponse(rawResponse, responseKey)
	if decryptErr != nil {
		var jsonValue any
		if resp.StatusCode >= http.StatusBadRequest && common.Unmarshal(rawResponse, &jsonValue) == nil {
			decrypted = rawResponse
		} else {
			invalidateServerPublicKey(cacheKey)
			return nil, fmt.Errorf("decrypt upstream response: %w", decryptErr)
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(decrypted))
	resp.ContentLength = int64(len(decrypted))
	resp.Header.Del("Content-Encoding")
	resp.Header.Set("Content-Length", fmt.Sprintf("%d", len(decrypted)))
	return resp, nil
}

func loadServerPublicKey(ctx context.Context, client *http.Client, baseURL, apiKey string) (*rsa.PublicKey, string, error) {
	digest := sha256.Sum256([]byte(baseURL + "\x00" + apiKey))
	cacheKey := hex.EncodeToString(digest[:])
	now := time.Now()
	remotePublicKeys.Lock()
	entry, found := remotePublicKeys.entries[cacheKey]
	remotePublicKeys.Unlock()
	if found && now.Before(entry.expiresAt) && entry.key != nil {
		return entry.key, cacheKey, nil
	}

	value, err, _ := remotePublicKeys.loads.Do(cacheKey, func() (any, error) {
		now := time.Now()
		remotePublicKeys.Lock()
		entry, found := remotePublicKeys.entries[cacheKey]
		remotePublicKeys.Unlock()
		if found && now.Before(entry.expiresAt) && entry.key != nil {
			return entry.key, nil
		}
		key, err := fetchServerPublicKey(ctx, client, baseURL, apiKey)
		if err != nil {
			return nil, err
		}
		remotePublicKeys.Lock()
		defer remotePublicKeys.Unlock()
		for key, cached := range remotePublicKeys.entries {
			if now.After(cached.expiresAt) {
				delete(remotePublicKeys.entries, key)
			}
		}
		if len(remotePublicKeys.entries) >= publicKeyCacheLimit {
			oldestKey := ""
			var oldest time.Time
			for key, cached := range remotePublicKeys.entries {
				if oldestKey == "" || cached.loadedAt.Before(oldest) {
					oldestKey = key
					oldest = cached.loadedAt
				}
			}
			delete(remotePublicKeys.entries, oldestKey)
		}
		remotePublicKeys.entries[cacheKey] = publicKeyCacheEntry{key: key, loadedAt: now, expiresAt: now.Add(publicKeyCacheTTL)}
		return key, nil
	})
	if err != nil {
		return nil, cacheKey, err
	}
	key, ok := value.(*rsa.PublicKey)
	if !ok || key == nil {
		return nil, cacheKey, fmt.Errorf("remote authentication returned an invalid public key")
	}
	return key, cacheKey, nil
}

func fetchServerPublicKey(ctx context.Context, client *http.Client, baseURL, apiKey string) (*rsa.PublicKey, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, 8)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("generate authentication nonce: %w", err)
	}
	body, err := common.Marshal(struct {
		Nonce string `json:"Nonce"`
	}{Nonce: hex.EncodeToString(nonce)})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, parsed.Scheme+"://"+parsed.Host+"/v1/security/token", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	setVideoHeaders(req, apiKey)
	req.Header.Set("timestamp", fmt.Sprintf("%d", time.Now().Unix()))
	resp, err := secureHTTPClient(client).Do(req)
	if err != nil {
		return nil, fmt.Errorf("remote authentication request: %w", err)
	}
	responseBody, readErr := readLimited(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		return nil, readErr
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("remote authentication returned HTTP %d", resp.StatusCode)
	}
	publicKeyPEM, err := extractServerPublicKey(responseBody)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode([]byte(publicKeyPEM))
	if block == nil || block.Type != "PUBLIC KEY" {
		return nil, fmt.Errorf("remote authentication returned an invalid public key")
	}
	parsedKey, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse remote public key: %w", err)
	}
	publicKey, ok := parsedKey.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("remote authentication key is not RSA")
	}
	return publicKey, nil
}

func extractServerPublicKey(body []byte) (string, error) {
	var response struct {
		Result         json.RawMessage `json:"Result"`
		ResponseResult json.RawMessage `json:"ResponseResult"`
	}
	if err := common.Unmarshal(body, &response); err != nil {
		return "", fmt.Errorf("parse remote authentication response: %w", err)
	}
	container := response.Result
	if len(container) == 0 || bytes.Equal(container, []byte("null")) {
		container = response.ResponseResult
	}
	if len(container) == 0 || bytes.Equal(container, []byte("null")) {
		container = body
	}
	var entries map[string]json.RawMessage
	if err := common.Unmarshal(container, &entries); err != nil {
		return "", fmt.Errorf("parse remote authentication result: %w", err)
	}
	for _, raw := range entries {
		var entry struct {
			KeyInfo struct {
				PublicKey string `json:"pub_key_info"`
			} `json:"key_info"`
		}
		if common.Unmarshal(raw, &entry) == nil && strings.TrimSpace(entry.KeyInfo.PublicKey) != "" {
			return entry.KeyInfo.PublicKey, nil
		}
	}
	return "", fmt.Errorf("remote authentication response is missing the public key")
}

func encryptRequest(plaintext []byte, publicKey *rsa.PublicKey) (encryptedMessage, []byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return encryptedMessage{}, nil, fmt.Errorf("generate AES key: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return encryptedMessage{}, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return encryptedMessage{}, nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return encryptedMessage{}, nil, fmt.Errorf("generate AES nonce: %w", err)
	}
	sealed := gcm.Seal(nil, nonce, plaintext, nil)
	tagSize := gcm.Overhead()
	encryptedKey, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, publicKey, key, nil)
	if err != nil {
		return encryptedMessage{}, nil, fmt.Errorf("encrypt AES key: %w", err)
	}
	return encryptedMessage{
		Nonce:      nonce,
		MAC:        sealed[len(sealed)-tagSize:],
		Key:        encryptedKey,
		Ciphertext: sealed[:len(sealed)-tagSize],
	}, key, nil
}

func decryptResponse(body, key []byte) ([]byte, error) {
	var envelope encryptedMessage
	if err := common.Unmarshal(body, &envelope); err != nil {
		return nil, err
	}
	if len(envelope.Nonce) == 0 || len(envelope.MAC) == 0 {
		return nil, errors.New("response is not encrypted")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(envelope.Nonce) != gcm.NonceSize() {
		return nil, fmt.Errorf("response nonce has invalid length %d", len(envelope.Nonce))
	}
	if len(envelope.MAC) != gcm.Overhead() {
		return nil, fmt.Errorf("response MAC has invalid length %d", len(envelope.MAC))
	}
	sealed := make([]byte, 0, len(envelope.Ciphertext)+len(envelope.MAC))
	sealed = append(sealed, envelope.Ciphertext...)
	sealed = append(sealed, envelope.MAC...)
	return gcm.Open(nil, envelope.Nonce, sealed, nil)
}

func setVideoHeaders(req *http.Request, apiKey string) {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("service-version", "v1")
	req.Header.Set("User-Agent", "new-api-eclouddance/1.0")
}

// secureHTTPClient 禁止认证和密文请求跟随重定向，避免 Bearer 凭证离开配置的上游。
func secureHTTPClient(client *http.Client) *http.Client {
	cloned := *client
	cloned.CheckRedirect = func(*http.Request, []*http.Request) error {
		return errors.New("redirects are not allowed for secure video requests")
	}
	return &cloned
}

func readLimited(reader io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(reader, maxSecureResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxSecureResponseBytes {
		return nil, fmt.Errorf("upstream response exceeds %d bytes", maxSecureResponseBytes)
	}
	return body, nil
}

func invalidateServerPublicKey(cacheKey string) {
	remotePublicKeys.Lock()
	delete(remotePublicKeys.entries, cacheKey)
	remotePublicKeys.Unlock()
}
