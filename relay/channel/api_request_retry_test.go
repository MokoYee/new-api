package channel

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	rootcommon "github.com/QuantumNous/new-api/common"
	rootconstant "github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/tokenaudit"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestDoRequestCapturesOriginalUpstreamStatusCode(t *testing.T) {
	service.InitHttpClient()
	disabledManager := tokenaudit.New(tokenaudit.Config{
		Endpoint: "https://audit.example.test/ingest",
		Enabled:  false,
	})
	previousManager := tokenaudit.DefaultManager()
	tokenaudit.SetDefaultManager(disabledManager)
	t.Cleanup(func() {
		tokenaudit.SetDefaultManager(previousManager)
		require.NoError(t, disabledManager.Close(context.Background()))
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(524)
	}))
	t.Cleanup(server.Close)

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "http://client.test/v1/chat/completions", strings.NewReader("{}"))
	req, err := http.NewRequest(http.MethodPost, server.URL, strings.NewReader("{}"))
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}

	resp, err := DoRequest(c, req, info)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, 524, info.GetUpstreamStatusCode())
}

func TestDoRequestSubmitsSharedHTTPAuditExchange(t *testing.T) {
	for _, testCase := range []struct {
		name        string
		model       string
		channelType int
		provider    string
	}{
		{name: "gpt-via-openai", model: "gpt-4o", channelType: rootconstant.ChannelTypeOpenAI, provider: "OpenAI"},
		{name: "qwen-via-openai", model: "qwen-plus", channelType: rootconstant.ChannelTypeOpenAI, provider: "OpenAI"},
		{name: "kimi-via-openai", model: "kimi-k2.5", channelType: rootconstant.ChannelTypeOpenAI, provider: "OpenAI"},
		{name: "qwen-via-ali", model: "qwen-plus", channelType: rootconstant.ChannelTypeAli, provider: "Ali"},
		{name: "kimi-via-moonshot", model: "kimi-k2.5", channelType: rootconstant.ChannelTypeMoonshot, provider: "Moonshot"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			clientRequest := `{"model":"` + testCase.model + `","messages":[{"role":"user","content":"hello"}]}`
			upstreamRequest := `{"model":"` + testCase.model + `","messages":[{"role":"system","content":"upstream-converted"},{"role":"user","content":"hello"}]}`
			service.InitHttpClient()
			type auditResult struct {
				event tokenaudit.Event
				err   error
			}
			received := make(chan auditResult, 4)
			auditServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				scanner := bufio.NewScanner(r.Body)
				for scanner.Scan() {
					var event tokenaudit.Event
					err := rootcommon.Unmarshal(scanner.Bytes(), &event)
					received <- auditResult{event: event, err: err}
				}
				if err := scanner.Err(); err != nil {
					received <- auditResult{err: err}
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			t.Cleanup(auditServer.Close)

			manager := tokenaudit.New(tokenaudit.Config{
				Endpoint:          auditServer.URL,
				Enabled:           true,
				AllowInsecureHTTP: true,
				Workers:           1,
				QueueEvents:       8,
				QueueBytes:        1 << 20,
				ActiveMaxBytes:    1 << 20,
				MaxEventBytes:     1 << 20,
				MaxBodyBytes:      1 << 20,
				BatchEvents:       8,
				BatchBytes:        1 << 20,
				BatchLinger:       time.Millisecond,
				RequestTimeout:    time.Second,
				ConnectTimeout:    time.Second,
				ShutdownTimeout:   time.Second,
				Compression:       "none",
			})
			previousManager := tokenaudit.DefaultManager()
			tokenaudit.SetDefaultManager(manager)
			t.Cleanup(func() { tokenaudit.SetDefaultManager(previousManager) })

			upstreamServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.Equal(t, []byte(upstreamRequest), body)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"result":"ok"}`)
			}))
			t.Cleanup(upstreamServer.Close)

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions?session_id=session-1", strings.NewReader(clientRequest))
			c.Set("channel_name", "primary-"+testCase.name)
			call := manager.StartCall(c, tokenaudit.CallMetadata{UserID: 11, TokenID: 22, TokenName: "customer", Group: "default"})
			require.NotNil(t, call)
			_, err := io.ReadAll(c.Request.Body)
			require.NoError(t, err)

			req, err := http.NewRequest(http.MethodPost, upstreamServer.URL+"/v1/chat/completions", strings.NewReader(upstreamRequest))
			require.NoError(t, err)
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType: testCase.channelType,
				ChannelId:   77,
			}}
			resp, err := DoRequest(c, req, info)
			require.NoError(t, err)
			responseBody, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			require.JSONEq(t, `{"result":"ok"}`, string(responseBody))
			call.Finish()

			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			require.NoError(t, manager.Close(closeCtx))

			events := make(map[string]tokenaudit.Event, 2)
			for range 2 {
				select {
				case result := <-received:
					require.NoError(t, result.err)
					events[result.event.EventType] = result.event
				case <-time.After(2 * time.Second):
					t.Fatal("timed out waiting for token audit events")
				}
			}
			callEvent, ok := events["token_call"]
			require.True(t, ok)
			require.Equal(t, []byte(clientRequest), callEvent.Request.Body)
			require.Equal(t, "session_id=session-1", callEvent.Request.Query)
			require.Equal(t, 22, callEvent.Identity.TokenID)

			exchangeEvent, ok := events["upstream_exchange"]
			require.True(t, ok)
			require.Equal(t, call.ID(), exchangeEvent.CallID)
			require.Equal(t, []byte(upstreamRequest), exchangeEvent.Request.Body)
			require.JSONEq(t, `{"result":"ok"}`, string(exchangeEvent.Response.Body))
			require.NotNil(t, exchangeEvent.Upstream)
			require.Equal(t, testCase.provider, exchangeEvent.Upstream.Provider)
			require.Equal(t, 77, exchangeEvent.Upstream.ChannelID)
			require.Equal(t, "primary-"+testCase.name, exchangeEvent.Upstream.ChannelName)
		})
	}
}

func TestUpstreamAuditMetadataCoreProviders(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("channel_name", "primary")

	for _, testCase := range []struct {
		name         string
		channelType  int
		providerName string
	}{
		{name: "openai", channelType: rootconstant.ChannelTypeOpenAI, providerName: "OpenAI"},
		{name: "qwen-via-ali", channelType: rootconstant.ChannelTypeAli, providerName: "Ali"},
		{name: "kimi-via-moonshot", channelType: rootconstant.ChannelTypeMoonshot, providerName: "Moonshot"},
		{name: "claude", channelType: rootconstant.ChannelTypeAnthropic, providerName: "Anthropic"},
		{name: "gemini", channelType: rootconstant.ChannelTypeGemini, providerName: "Gemini"},
		{name: "vertex", channelType: rootconstant.ChannelTypeVertexAi, providerName: "VertexAI"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			metadata := upstreamAuditMetadata(c, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType: testCase.channelType,
				ChannelId:   77,
			}})
			require.Equal(t, testCase.providerName, metadata.Provider)
			require.Equal(t, testCase.channelType, metadata.ChannelType)
			require.Equal(t, 77, metadata.ChannelID)
			require.Equal(t, "primary", metadata.ChannelName)
		})
	}
}

func TestDoRequestCancelsUpstreamWhenSafetyEnabled(t *testing.T) {
	service.InitHttpClient()
	setting := operation_setting.GetRetryPolicySetting()
	oldEnabled := setting.SafetyEnabled
	setting.SafetyEnabled = true
	t.Cleanup(func() { setting.SafetyEnabled = oldEnabled })

	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	t.Cleanup(server.Close)

	downstreamCtx, cancel := context.WithCancel(context.Background())
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "http://client.test/v1/chat/completions", strings.NewReader("{}"))
	c.Request = c.Request.WithContext(downstreamCtx)
	req, err := http.NewRequest(http.MethodPost, server.URL, strings.NewReader("{}"))
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}

	done := make(chan error, 1)
	go func() {
		_, requestErr := DoRequest(c, req, info)
		done <- requestErr
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream request did not start")
	}
	cancel()

	select {
	case requestErr := <-done:
		require.Error(t, requestErr)
	case <-time.After(2 * time.Second):
		t.Fatal("upstream request was not cancelled with the downstream context")
	}
}
