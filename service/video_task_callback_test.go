package service

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeVideoTaskCallbackURLAllowsOptionalEmptyValue(t *testing.T) {
	value, err := NormalizeVideoTaskCallbackURL("  ")
	require.NoError(t, err)
	assert.Empty(t, value)
}

func TestNormalizeVideoTaskCallbackURLRejectsUnsafeValues(t *testing.T) {
	for _, value := range []string{
		"http://example.com/callback",
		"https://user:pass@example.com/callback",
		"https://example.com/callback#fragment",
		"https://127.0.0.1/callback",
		"https://example.com/" + strings.Repeat("a", 2048),
	} {
		_, err := NormalizeVideoTaskCallbackURL(value)
		require.Error(t, err, value)
	}
}

func TestDeliverTaskCallbackRetriesAtMostThreeTimes(t *testing.T) {
	truncate(t)
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		if requests.Add(1) < model.TaskCallbackMaxAttempts {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	task := &model.Task{
		TaskID:                "cgt-callback-retry",
		Status:                model.TaskStatusSuccess,
		CallbackURL:           server.URL,
		CallbackPendingStatus: "succeeded",
	}
	require.NoError(t, model.DB.Create(task).Error)

	originalBuilder := BuildTaskCallbackPayloadFunc
	originalClient := httpClient
	originalProtectedClient := ssrfProtectedHTTPClient
	BuildTaskCallbackPayloadFunc = func(*model.Task) (string, []byte, error) {
		return "succeeded", []byte(`{"id":"cgt-callback-retry","status":"succeeded"}`), nil
	}
	httpClient = server.Client()
	ssrfProtectedHTTPClient = server.Client()
	parsedServerURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	fetchSetting := system_setting.GetFetchSetting()
	originalFetchSetting := *fetchSetting
	fetchSetting.AllowPrivateIp = true
	fetchSetting.AllowedPorts = []string{parsedServerURL.Port()}
	t.Cleanup(func() {
		BuildTaskCallbackPayloadFunc = originalBuilder
		httpClient = originalClient
		ssrfProtectedHTTPClient = originalProtectedClient
		*fetchSetting = originalFetchSetting
	})

	deliverTaskCallback(nil, task)

	assert.Equal(t, int32(model.TaskCallbackMaxAttempts), requests.Load())
	var reloaded model.Task
	require.NoError(t, model.DB.First(&reloaded, task.ID).Error)
	assert.Equal(t, "succeeded", reloaded.CallbackLastStatus)
	assert.Empty(t, reloaded.CallbackPendingStatus)
	assert.Zero(t, reloaded.CallbackAttempts)
}
