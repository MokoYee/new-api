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
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type secureTestServer struct {
	server            *httptest.Server
	privateKey        *rsa.PrivateKey
	authenticationHit atomic.Int32
}

func newSecureTestServer(t *testing.T, businessHandler func(http.ResponseWriter, *http.Request, []byte, []byte)) *secureTestServer {
	t.Helper()
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	publicKeyDER, err := x509.MarshalPKIXPublicKey(&privateKey.PublicKey)
	require.NoError(t, err)
	publicKeyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicKeyDER}))

	fixture := &secureTestServer{privateKey: privateKey}
	fixture.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer video-key", r.Header.Get("Authorization"))
		assert.Equal(t, "v1", r.Header.Get("service-version"))
		if r.URL.Path == "/v1/security/token" {
			fixture.authenticationHit.Add(1)
			assert.NotEmpty(t, r.Header.Get("timestamp"))
			body, marshalErr := common.Marshal(map[string]any{
				"Result": map[string]any{
					"server": map[string]any{
						"key_info": map[string]string{"pub_key_info": publicKeyPEM},
					},
				},
			})
			require.NoError(t, marshalErr)
			_, _ = w.Write(body)
			return
		}

		rawEnvelope, readErr := io.ReadAll(r.Body)
		require.NoError(t, readErr)
		var envelope encryptedMessage
		require.NoError(t, common.Unmarshal(rawEnvelope, &envelope))
		key, decryptErr := rsa.DecryptOAEP(sha256.New(), rand.Reader, privateKey, envelope.Key, nil)
		require.NoError(t, decryptErr)
		plaintext, decryptErr := decryptTestPayload(envelope, key)
		require.NoError(t, decryptErr)
		businessHandler(w, r, plaintext, key)
	}))
	t.Cleanup(func() {
		fixture.server.Close()
		remotePublicKeys.Lock()
		remotePublicKeys.entries = make(map[string]publicKeyCacheEntry)
		remotePublicKeys.Unlock()
	})
	return fixture
}

func decryptTestPayload(envelope encryptedMessage, key []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	sealed := append(append([]byte(nil), envelope.Ciphertext...), envelope.MAC...)
	return gcm.Open(nil, envelope.Nonce, sealed, nil)
}

func encryptTestPayload(t *testing.T, plaintext, key []byte) []byte {
	t.Helper()
	block, err := aes.NewCipher(key)
	require.NoError(t, err)
	gcm, err := cipher.NewGCM(block)
	require.NoError(t, err)
	nonce := make([]byte, gcm.NonceSize())
	_, err = rand.Read(nonce)
	require.NoError(t, err)
	sealed := gcm.Seal(nil, nonce, plaintext, nil)
	tagSize := gcm.Overhead()
	body, err := common.Marshal(encryptedMessage{
		Nonce:      nonce,
		MAC:        sealed[len(sealed)-tagSize:],
		Ciphertext: sealed[:len(sealed)-tagSize],
	})
	require.NoError(t, err)
	return body
}

func TestSecureClientEncryptsRequestsDecryptsResponsesAndCachesPublicKey(t *testing.T) {
	fixture := newSecureTestServer(t, func(w http.ResponseWriter, r *http.Request, plaintext, key []byte) {
		assert.Equal(t, "/api/v3/contents/generations/tasks", r.URL.Path)
		assert.Equal(t, []byte(`{"model":"ep-test"}`), plaintext)
		assert.Equal(t, "true", r.Header.Get("X-AICC-Encryption-Enable"))
		_, _ = w.Write(encryptTestPayload(t, []byte(`{"id":"task-upstream"}`), key))
	})
	client := &SecureClient{
		BaseURL:    fixture.server.URL + "/api/v3",
		APIKey:     "video-key",
		HTTPClient: fixture.server.Client(),
	}

	for range 2 {
		resp, err := client.Do(context.Background(), http.MethodPost, fixture.server.URL+"/api/v3/contents/generations/tasks", []byte(`{"model":"ep-test"}`))
		require.NoError(t, err)
		responseBody, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		assert.JSONEq(t, `{"id":"task-upstream"}`, string(responseBody))
	}
	assert.EqualValues(t, 1, fixture.authenticationHit.Load())
}

func TestSecureClientRejectsRedirectAndPlaintextSuccess(t *testing.T) {
	t.Run("redirect", func(t *testing.T) {
		fixture := newSecureTestServer(t, func(w http.ResponseWriter, _ *http.Request, _, _ []byte) {
			http.Redirect(w, httptest.NewRequest(http.MethodGet, "/redirected", nil), "/redirected", http.StatusFound)
		})
		client := &SecureClient{BaseURL: fixture.server.URL + "/api/v3", APIKey: "video-key", HTTPClient: fixture.server.Client()}

		_, err := client.Do(context.Background(), http.MethodPost, fixture.server.URL+"/api/v3/task", []byte(`{}`))
		assert.ErrorContains(t, err, "redirects are not allowed")
	})

	t.Run("plaintext success", func(t *testing.T) {
		fixture := newSecureTestServer(t, func(w http.ResponseWriter, _ *http.Request, _, _ []byte) {
			_, _ = w.Write([]byte(`{"id":"unencrypted"}`))
		})
		client := &SecureClient{BaseURL: fixture.server.URL + "/api/v3", APIKey: "video-key", HTTPClient: fixture.server.Client()}

		_, err := client.Do(context.Background(), http.MethodPost, fixture.server.URL+"/api/v3/task", []byte(`{}`))
		assert.ErrorContains(t, err, "response is not encrypted")
	})
}

func TestSecureClientPreservesPlaintextUpstreamError(t *testing.T) {
	fixture := newSecureTestServer(t, func(w http.ResponseWriter, _ *http.Request, _, _ []byte) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"InvalidParameter","message":"invalid asset"}}`))
	})
	client := &SecureClient{BaseURL: fixture.server.URL + "/api/v3", APIKey: "video-key", HTTPClient: fixture.server.Client()}

	resp, err := client.Do(context.Background(), http.MethodPost, fixture.server.URL+"/api/v3/task", []byte(`{}`))
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.True(t, bytes.Contains(body, []byte("InvalidParameter")))
	assert.False(t, strings.Contains(string(body), hex.EncodeToString(fixture.privateKey.D.Bytes())))
}

func TestDecryptResponseRejectsMalformedNonceAndMAC(t *testing.T) {
	key := bytes.Repeat([]byte{1}, 32)
	_, err := decryptResponse([]byte(`{"nonce":"AQ==","mac":"AQ==","ciphertext":""}`), key)
	assert.Error(t, err)
}
