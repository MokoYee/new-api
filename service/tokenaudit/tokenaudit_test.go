package tokenaudit

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type collectedRequest struct {
	body            []byte
	contentEncoding string
	headers         http.Header
	err             error
}

type partialHTTPWriter struct {
	header http.Header
	status int
	limit  int
}

func (w *partialHTTPWriter) Header() http.Header {
	return w.header
}

func (w *partialHTTPWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n := min(w.limit, len(data))
	return n, errors.New("partial write")
}

func (w *partialHTTPWriter) WriteHeader(status int) {
	w.status = status
}

func testConfig(endpoint string) Config {
	return Config{
		Endpoint:          endpoint,
		Enabled:           true,
		AllowInsecureHTTP: true,
		SourceID:          "test-source",
		InstanceID:        "test-instance",
		Workers:           1,
		QueueEvents:       16,
		QueueBytes:        4 << 20,
		ActiveMaxBytes:    4 << 20,
		MaxEventBytes:     2 << 20,
		MaxBodyBytes:      1 << 20,
		BatchEvents:       1,
		BatchBytes:        1 << 20,
		BatchLinger:       5 * time.Millisecond,
		RequestTimeout:    time.Second,
		ConnectTimeout:    time.Second,
		ShutdownTimeout:   time.Second,
		Compression:       "none",
	}
}

func newCollectorServer() (*httptest.Server, <-chan collectedRequest, *atomic.Int32) {
	received := make(chan collectedRequest, 16)
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		count.Add(1)
		body, err := io.ReadAll(request.Body)
		received <- collectedRequest{
			body:            body,
			contentEncoding: request.Header.Get("Content-Encoding"),
			headers:         request.Header.Clone(),
			err:             err,
		}
		writer.WriteHeader(http.StatusAccepted)
	}))
	return server, received, &count
}

func waitForCollectedRequest(t *testing.T, received <-chan collectedRequest) collectedRequest {
	t.Helper()
	select {
	case request := <-received:
		require.NoError(t, request.err)
		return request
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for token audit request")
		return collectedRequest{}
	}
}

func decodeBatch(t *testing.T, request collectedRequest) []Event {
	t.Helper()
	var raw []byte
	switch request.contentEncoding {
	case "":
		raw = request.body
	case "gzip":
		reader, err := gzip.NewReader(bytes.NewReader(request.body))
		require.NoError(t, err)
		raw, err = io.ReadAll(reader)
		require.NoError(t, err)
		require.NoError(t, reader.Close())
	case "zstd":
		reader, err := zstd.NewReader(bytes.NewReader(request.body))
		require.NoError(t, err)
		raw, err = io.ReadAll(reader)
		require.NoError(t, err)
		reader.Close()
	default:
		t.Fatalf("unexpected content encoding %q", request.contentEncoding)
	}

	lines := bytes.Split(bytes.TrimSpace(raw), []byte{'\n'})
	events := make([]Event, 0, len(lines))
	for _, line := range lines {
		if len(line) == 0 {
			continue
		}
		var event Event
		require.NoError(t, common.Unmarshal(line, &event))
		events = append(events, event)
	}
	return events
}

func closeManager(t *testing.T, manager *Manager) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, manager.Close(ctx))
}

func waitForEvents(t *testing.T, received <-chan collectedRequest, count int) []Event {
	t.Helper()
	events := make([]Event, 0, count)
	for len(events) < count {
		events = append(events, decodeBatch(t, waitForCollectedRequest(t, received))...)
	}
	return events
}

type recordingDoer struct {
	count atomic.Int32
	do    func(*http.Request) (*http.Response, error)
}

func (d *recordingDoer) Do(request *http.Request) (*http.Response, error) {
	d.count.Add(1)
	return d.do(request)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

type deadlineHTTPWriter struct {
	header   http.Header
	status   int
	deadline time.Time
}

func (w *deadlineHTTPWriter) Header() http.Header { return w.header }
func (w *deadlineHTTPWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return len(data), nil
}
func (w *deadlineHTTPWriter) WriteHeader(status int) { w.status = status }
func (w *deadlineHTTPWriter) SetWriteDeadline(deadline time.Time) error {
	w.deadline = deadline
	return nil
}

func TestInvalidConfigurationIsDisabled(t *testing.T) {
	t.Setenv("TOKEN_AUDIT_ENDPOINT", "not-a-url")
	t.Setenv("TOKEN_AUDIT_ENABLED", "true")
	manager := NewFromEnv()
	require.NotNil(t, manager)
	assert.False(t, manager.Enabled())
	require.NoError(t, manager.Close(context.Background()))
}

func TestAuditRequiresExplicitEnableEnvironmentFlag(t *testing.T) {
	t.Setenv("TOKEN_AUDIT_ENDPOINT", "https://audit.example.test/ingest")
	previous, existed := os.LookupEnv("TOKEN_AUDIT_ENABLED")
	require.NoError(t, os.Unsetenv("TOKEN_AUDIT_ENABLED"))
	t.Cleanup(func() {
		if existed {
			require.NoError(t, os.Setenv("TOKEN_AUDIT_ENABLED", previous))
			return
		}
		require.NoError(t, os.Unsetenv("TOKEN_AUDIT_ENABLED"))
	})

	config := ConfigFromEnv()
	assert.False(t, config.Enabled)
	manager := New(config)
	assert.False(t, manager.Enabled())
	require.NoError(t, manager.Close(context.Background()))
}

func TestAuditCanBeExplicitlyEnabledFromEnvironment(t *testing.T) {
	t.Setenv("TOKEN_AUDIT_ENDPOINT", "https://audit.example.test/ingest")
	t.Setenv("TOKEN_AUDIT_ENABLED", "true")

	config := ConfigFromEnv()
	assert.True(t, config.Enabled)
	manager := New(config)
	assert.True(t, manager.Enabled())
	require.NoError(t, manager.Close(context.Background()))
}

func TestInvalidEnabledEnvironmentValueDisablesAudit(t *testing.T) {
	t.Setenv("TOKEN_AUDIT_ENDPOINT", "https://audit.example.test/ingest")
	t.Setenv("TOKEN_AUDIT_ENABLED", "definitely-not-a-boolean")
	manager := NewFromEnv()
	require.NotNil(t, manager)
	assert.False(t, manager.Enabled())
	require.NoError(t, manager.Close(context.Background()))
}

func TestCompressionDefaultsToZstd(t *testing.T) {
	config := normalizeConfig(Config{})
	assert.Equal(t, "zstd", config.Compression)
}

func TestSubmitDropsImmediatelyWhenQueueLimitsAreReached(t *testing.T) {
	parsed, err := url.Parse("http://127.0.0.1:1/audit")
	require.NoError(t, err)

	t.Run("event count", func(t *testing.T) {
		config := normalizeConfig(Config{
			Enabled:           true,
			AllowInsecureHTTP: true,
			QueueEvents:       1,
			QueueBytes:        1 << 20,
			MaxEventBytes:     1 << 20,
		})
		manager := &Manager{config: config, url: parsed, queue: make(chan queuedEvent, 1)}
		event := &Event{EventID: "one"}
		require.True(t, manager.Submit(event))

		started := time.Now()
		assert.False(t, manager.Submit(&Event{EventID: "two"}))
		assert.Less(t, time.Since(started), 50*time.Millisecond)
	})

	t.Run("reserved bytes", func(t *testing.T) {
		event := &Event{EventID: "one", Request: Request{Body: []byte("payload")}}
		reserved := estimateEventBytes(event)
		config := normalizeConfig(Config{
			Enabled:           true,
			AllowInsecureHTTP: true,
			QueueEvents:       2,
			QueueBytes:        reserved,
			MaxEventBytes:     1 << 20,
		})
		manager := &Manager{config: config, url: parsed, queue: make(chan queuedEvent, 2)}
		require.True(t, manager.Submit(event))
		assert.False(t, manager.Submit(&Event{EventID: "two"}))
	})
}

func TestHangingCollectorDoesNotBlockSubmitAndTimesOutWithoutRetry(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		count.Add(1)
		started <- struct{}{}
		<-release
	}))
	defer server.Close()

	config := testConfig(server.URL)
	config.RequestTimeout = 60 * time.Millisecond
	config.ConnectTimeout = 60 * time.Millisecond
	manager := New(config)

	submitStarted := time.Now()
	require.True(t, manager.Submit(&Event{EventID: "hanging", EventType: "token_call"}))
	assert.Less(t, time.Since(submitStarted), 50*time.Millisecond)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("collector request did not start")
	}

	closeStarted := time.Now()
	closeManager(t, manager)
	assert.Less(t, time.Since(closeStarted), 500*time.Millisecond)
	assert.Equal(t, int32(1), count.Load())
	assert.Equal(t, uint64(1), manager.TransportStats().Timeouts)
	close(release)
}

func TestFailedCollectorResponseIsNotRetried(t *testing.T) {
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		count.Add(1)
		writer.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	manager := New(testConfig(server.URL))
	require.True(t, manager.Submit(&Event{EventID: "failed", EventType: "token_call"}))
	closeManager(t, manager)
	assert.Equal(t, int32(1), count.Load())
	assert.Equal(t, uint64(1), manager.TransportStats().HTTP5xx)
}

func TestAuditBatchIDAndGatewayRequestIDAreCaptured(t *testing.T) {
	server, received, _ := newCollectorServer()
	defer server.Close()
	manager := New(testConfig(server.URL))

	gin.SetMode(gin.TestMode)
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	context.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"test"}`))
	context.Set(common.RequestIdKey, "gateway-request-123")
	call := manager.StartCall(context, CallMetadata{TokenID: 7})
	require.NotNil(t, call)
	call.Finish()

	receivedRequest := waitForCollectedRequest(t, received)
	assert.NotEmpty(t, receivedRequest.headers.Get(auditBatchIDHeader))
	assert.Equal(t, "gateway-request-123", receivedRequest.headers.Get(auditGatewayRequestIDsHeader))
	assert.Equal(t, "1", receivedRequest.headers.Get(auditGatewayRequestIDCountHeader))
	events := decodeBatch(t, receivedRequest)
	require.Len(t, events, 1)
	assert.Equal(t, "gateway-request-123", events[0].GatewayRequestID)
	closeManager(t, manager)
	assert.Equal(t, uint64(1), manager.TransportStats().BatchesAttempted)
	assert.Equal(t, uint64(1), manager.TransportStats().HTTP2xx)
}

func TestGatewayRequestIDDiagnosticHeaderIsBounded(t *testing.T) {
	server, received, _ := newCollectorServer()
	defer server.Close()

	config := testConfig(server.URL)
	config.QueueEvents = 128
	config.BatchEvents = 100
	config.BatchLinger = time.Second
	manager := New(config)
	for index := range 100 {
		require.True(t, manager.Submit(&Event{
			EventID:          "event-" + strconv.Itoa(index),
			EventType:        "token_call",
			GatewayRequestID: "gateway-request-long-diagnostic-" + strconv.Itoa(index),
		}))
	}

	receivedRequest := waitForCollectedRequest(t, received)
	closeManager(t, manager)
	header := receivedRequest.headers.Get(auditGatewayRequestIDsHeader)
	assert.LessOrEqual(t, len(header), maxGatewayRequestIDsHeaderBytes)
	assert.Equal(t, "100", receivedRequest.headers.Get(auditGatewayRequestIDCountHeader))
	assert.Less(t, len(strings.Split(header, ",")), 100)
	require.Len(t, decodeBatch(t, receivedRequest), 100)
}

func TestMultipleEventsAreSentInOneJSONLBatch(t *testing.T) {
	server, received, count := newCollectorServer()
	defer server.Close()

	config := testConfig(server.URL)
	config.BatchEvents = 3
	config.BatchLinger = time.Second
	manager := New(config)
	for _, id := range []string{"one", "two", "three"} {
		require.True(t, manager.Submit(&Event{SchemaVersion: "1", EventID: id, EventType: "token_call"}))
	}

	request := waitForCollectedRequest(t, received)
	events := decodeBatch(t, request)
	closeManager(t, manager)
	require.Len(t, events, 3)
	assert.Equal(t, []string{"one", "two", "three"}, []string{events[0].EventID, events[1].EventID, events[2].EventID})
	assert.Equal(t, int32(1), count.Load())
}

func TestBatchCompression(t *testing.T) {
	for _, compression := range []string{"gzip", "zstd"} {
		t.Run(compression, func(t *testing.T) {
			server, received, _ := newCollectorServer()
			defer server.Close()

			config := testConfig(server.URL)
			config.Compression = compression
			manager := New(config)
			require.True(t, manager.Submit(&Event{
				SchemaVersion: "1",
				EventID:       compression,
				EventType:     "token_call",
				Request:       Request{Body: []byte("raw request")},
			}))

			request := waitForCollectedRequest(t, received)
			closeManager(t, manager)
			assert.Equal(t, compression, request.contentEncoding)
			events := decodeBatch(t, request)
			require.Len(t, events, 1)
			assert.Equal(t, []byte("raw request"), events[0].Request.Body)
		})
	}
}

func TestStartCallCapturesRawBodiesAssociationFieldsAndTruncation(t *testing.T) {
	server, received, _ := newCollectorServer()
	defer server.Close()

	config := testConfig(server.URL)
	config.MaxBodyBytes = 4
	manager := New(config)

	gin.SetMode(gin.TestMode)
	contextWriter := httptest.NewRecorder()
	ginContext, _ := gin.CreateTestContext(contextWriter)
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions?session_id=session-1&conversation_id=conversation-1&API_KEY=secret&token=secret-2", strings.NewReader("abcdef"))
	request.Header.Set("Authorization", "Bearer must-not-be-recorded")
	request.Header.Set("Api-Key", "azure-secret")
	request.Header.Set("Cookie", "session=secret")
	request.Header.Add("X-Session-Id", "session-header-1")
	request.Header.Add("X-Session-Id", "session-header-2")
	request.Header.Set("Content-Type", "application/json")
	ginContext.Request = request

	call := manager.StartCall(ginContext, CallMetadata{UserID: 12, TokenID: 34, TokenName: "customer-token", Group: "default"})
	require.NotNil(t, call)
	_, err := io.ReadAll(ginContext.Request.Body)
	require.NoError(t, err)
	_, err = ginContext.Writer.Write([]byte("uvwxyz"))
	require.NoError(t, err)
	call.Finish()

	requestEvent := waitForCollectedRequest(t, received)
	closeManager(t, manager)
	events := decodeBatch(t, requestEvent)
	require.Len(t, events, 1)
	event := events[0]
	assert.Equal(t, "token_call", event.EventType)
	assert.Equal(t, 12, event.Identity.UserID)
	assert.Equal(t, 34, event.Identity.TokenID)
	assert.Equal(t, []byte("abcd"), event.Request.Body)
	assert.True(t, event.Request.BodyTruncated)
	assert.Equal(t, []byte("uvwx"), event.Response.Body)
	assert.True(t, event.Response.BodyTruncated)
	assert.Equal(t, []string{"session-header-1", "session-header-2"}, event.Request.Headers["X-Session-Id"])
	assert.NotContains(t, event.Request.Headers, "Authorization")
	assert.NotContains(t, event.Request.Headers, "Api-Key")
	assert.NotContains(t, event.Request.Headers, "Cookie")
	assert.Contains(t, event.Request.Query, "session_id=session-1")
	assert.Contains(t, event.Request.Query, "conversation_id=conversation-1")
	assert.NotContains(t, strings.ToLower(event.Request.Query), "api_key")
	assert.NotContains(t, strings.ToLower(event.Request.Query), "token=")
}

func TestUpstreamExchangeCapturesBothDirectionsAndPreservesCallID(t *testing.T) {
	server, received, _ := newCollectorServer()
	defer server.Close()
	manager := New(testConfig(server.URL))

	gin.SetMode(gin.TestMode)
	ginContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	ginContext.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("client request"))
	call := manager.StartCall(ginContext, CallMetadata{UserID: 12, TokenID: 34})
	require.NotNil(t, call)

	request := httptest.NewRequest(http.MethodPost, "https://upstream.example.test/v1/messages?session_id=raw-session&key=secret", strings.NewReader("upstream request"))
	request.Header.Set("Authorization", "Bearer upstream-secret")
	request.Header.Add("X-Conversation-Id", "conversation-123")
	exchange := manager.StartUpstreamExchange(ginContext, request, UpstreamMetadata{
		Provider:    "Claude",
		ChannelID:   56,
		ChannelType: 14,
		ChannelName: "production-claude",
	})
	require.NotNil(t, exchange)
	requestBody, err := io.ReadAll(request.Body)
	require.NoError(t, err)
	assert.Equal(t, []byte("upstream request"), requestBody)

	response := &http.Response{
		StatusCode:    http.StatusOK,
		Header:        http.Header{"Content-Type": []string{"application/json"}},
		Body:          io.NopCloser(strings.NewReader("upstream response")),
		ContentLength: int64(len("upstream response")),
	}
	exchange.AttachResponse(response)
	responseBody, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	assert.Equal(t, []byte("upstream response"), responseBody)

	collected := waitForCollectedRequest(t, received)
	closeManager(t, manager)
	events := decodeBatch(t, collected)
	require.Len(t, events, 1)
	event := events[0]
	assert.Equal(t, "upstream_exchange", event.EventType)
	assert.Equal(t, call.ID(), event.CallID)
	assert.NotEmpty(t, event.ExchangeID)
	assert.Equal(t, []byte("upstream request"), event.Request.Body)
	assert.Equal(t, []byte("upstream response"), event.Response.Body)
	assert.Equal(t, "session_id=raw-session", event.Request.Query)
	assert.Equal(t, []string{"conversation-123"}, event.Request.Headers["X-Conversation-Id"])
	assert.NotContains(t, event.Request.Headers, "Authorization")
	require.NotNil(t, event.Upstream)
	assert.Equal(t, "Claude", event.Upstream.Provider)
	assert.Equal(t, 56, event.Upstream.ChannelID)
	assert.Equal(t, 14, event.Upstream.ChannelType)
	assert.Equal(t, "production-claude", event.Upstream.ChannelName)
	assert.Equal(t, "https://upstream.example.test/v1/messages", event.Upstream.Target)
}

func TestUnlinkedUpstreamEvidenceIsNotCollected(t *testing.T) {
	server, _, count := newCollectorServer()
	defer server.Close()
	manager := New(testConfig(server.URL))

	gin.SetMode(gin.TestMode)
	ginContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	request := httptest.NewRequest(http.MethodPost, "https://upstream.example.test/v1/messages", strings.NewReader("body"))
	assert.Nil(t, manager.StartUpstreamExchange(ginContext, request, UpstreamMetadata{}))
	closeManager(t, manager)
	assert.Equal(t, int32(0), count.Load())
}

func TestResponseCaptureRecordsOnlyBytesAcceptedByWriter(t *testing.T) {
	server, received, _ := newCollectorServer()
	defer server.Close()
	manager := New(testConfig(server.URL))

	gin.SetMode(gin.TestMode)
	underlying := &partialHTTPWriter{header: make(http.Header), limit: 3}
	ginContext, _ := gin.CreateTestContext(underlying)
	ginContext.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("request"))
	call := manager.StartCall(ginContext, CallMetadata{})
	require.NotNil(t, call)
	_, err := io.ReadAll(ginContext.Request.Body)
	require.NoError(t, err)
	n, err := ginContext.Writer.Write([]byte("abcdef"))
	assert.Equal(t, 3, n)
	require.Error(t, err)
	call.Finish()

	collected := waitForCollectedRequest(t, received)
	closeManager(t, manager)
	events := decodeBatch(t, collected)
	require.Len(t, events, 1)
	assert.Equal(t, []byte("abc"), events[0].Response.Body)
	assert.False(t, events[0].Response.Payload.Complete)
	assert.Empty(t, events[0].Response.Payload.ID)
	assert.Empty(t, events[0].Response.Payload.Hash)
}

func TestCloseIsIdempotentAndSubmitAfterCloseDrops(t *testing.T) {
	server, _, _ := newCollectorServer()
	defer server.Close()
	manager := New(testConfig(server.URL))

	closeManager(t, manager)
	closeManager(t, manager)
	assert.False(t, manager.Submit(&Event{EventID: "after-close"}))
}

func TestHTTPAuditEndpointRequiresExplicitOptIn(t *testing.T) {
	server, _, _ := newCollectorServer()
	defer server.Close()

	config := testConfig(server.URL)
	config.AllowInsecureHTTP = false
	manager := New(config)
	assert.False(t, manager.Enabled())
	require.NoError(t, manager.Close(context.Background()))
}

func TestHTTPAuditEndpointAllowedOnlyWithTestOptIn(t *testing.T) {
	server, _, _ := newCollectorServer()
	defer server.Close()

	config := testConfig(server.URL)
	config.AllowInsecureHTTP = true
	manager := New(config)
	assert.True(t, manager.Enabled())
	closeManager(t, manager)
}

func TestAuditEnvironmentIncludesTransportAndActiveMemoryControls(t *testing.T) {
	t.Setenv("TOKEN_AUDIT_ENDPOINT", "http://127.0.0.1:1/audit")
	t.Setenv("TOKEN_AUDIT_ENABLED", "true")
	t.Setenv("TOKEN_AUDIT_ALLOW_INSECURE_HTTP", "true")
	t.Setenv("TOKEN_AUDIT_ACTIVE_MAX_BYTES", "12345")

	manager := NewFromEnv()
	require.True(t, manager.Enabled())
	assert.True(t, manager.config.AllowInsecureHTTP)
	assert.Equal(t, int64(12345), manager.config.ActiveMaxBytes)
	closeManager(t, manager)
}

func TestPendingCallWithoutAuthenticationIsDiscarded(t *testing.T) {
	server, _, count := newCollectorServer()
	defer server.Close()
	manager := New(testConfig(server.URL))

	gin.SetMode(gin.TestMode)
	ginContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	ginContext.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("client prompt"))
	call := manager.BeginCall(ginContext)
	require.NotNil(t, call)
	_, err := io.ReadAll(ginContext.Request.Body)
	require.NoError(t, err)
	_, err = ginContext.Writer.Write([]byte("unauthorized"))
	require.NoError(t, err)
	call.Finish()

	closeManager(t, manager)
	assert.Equal(t, int32(0), count.Load())
	assert.Zero(t, manager.activeBytes.Load())
}

func TestPendingCallIsSubmittedAfterIdentityAttachment(t *testing.T) {
	server, received, _ := newCollectorServer()
	defer server.Close()
	manager := New(testConfig(server.URL))

	gin.SetMode(gin.TestMode)
	ginContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	ginContext.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("original prompt"))
	call := manager.BeginCall(ginContext)
	require.NotNil(t, call)
	manager.AttachCallIdentity(ginContext, CallMetadata{UserID: 7, TokenID: 9, TokenName: "audit-token", Group: "paid"})
	_, err := io.ReadAll(ginContext.Request.Body)
	require.NoError(t, err)
	_, err = ginContext.Writer.Write([]byte("final response"))
	require.NoError(t, err)
	call.Finish()

	events := decodeBatch(t, waitForCollectedRequest(t, received))
	closeManager(t, manager)
	require.Len(t, events, 1)
	assert.Equal(t, []byte("original prompt"), events[0].Request.Body)
	assert.Equal(t, []byte("final response"), events[0].Response.Body)
	assert.Equal(t, 7, events[0].Identity.UserID)
	assert.Equal(t, 9, events[0].Identity.TokenID)
}

func TestActiveMemoryLimitTruncatesCaptureAndIsReleased(t *testing.T) {
	server, received, _ := newCollectorServer()
	defer server.Close()
	config := testConfig(server.URL)
	config.ActiveMaxBytes = estimatedEventOverhead + 3
	config.MaxBodyBytes = 64
	manager := New(config)

	gin.SetMode(gin.TestMode)
	ginContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	ginContext.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("abcdef"))
	call := manager.StartCall(ginContext, CallMetadata{TokenID: 1})
	require.NotNil(t, call)
	_, err := io.ReadAll(ginContext.Request.Body)
	require.NoError(t, err)
	assert.Equal(t, int64(estimatedEventOverhead+3), manager.activeBytes.Load())
	call.Finish()
	assert.Zero(t, manager.activeBytes.Load())

	events := decodeBatch(t, waitForCollectedRequest(t, received))
	closeManager(t, manager)
	require.Len(t, events, 1)
	assert.Equal(t, []byte("abc"), events[0].Request.Body)
	assert.True(t, events[0].Request.BodyTruncated)
}

func TestSaturatedQueuePreventsNewCaptureWithoutBlocking(t *testing.T) {
	parsed, err := url.Parse("http://127.0.0.1:1/audit")
	require.NoError(t, err)
	config := normalizeConfig(Config{
		Enabled: true, AllowInsecureHTTP: true, QueueEvents: 1,
		QueueBytes: 1 << 20, ActiveMaxBytes: 1 << 20, MaxEventBytes: 1 << 20,
	})
	manager := &Manager{config: config, url: parsed, queue: make(chan queuedEvent, 1)}
	require.True(t, manager.Submit(&Event{EventID: "fills-queue"}))

	gin.SetMode(gin.TestMode)
	ginContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	ginContext.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("body"))
	started := time.Now()
	assert.Nil(t, manager.BeginCall(ginContext))
	assert.Less(t, time.Since(started), 50*time.Millisecond)
	assert.Zero(t, manager.activeBytes.Load())
}

func TestCompleteIdenticalBodiesHaveStablePayloadID(t *testing.T) {
	server, received, _ := newCollectorServer()
	defer server.Close()
	config := testConfig(server.URL)
	config.BatchEvents = 2
	config.BatchLinger = time.Second
	manager := New(config)

	gin.SetMode(gin.TestMode)
	for range 2 {
		ginContext, _ := gin.CreateTestContext(httptest.NewRecorder())
		ginContext.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("same complete payload"))
		call := manager.StartCall(ginContext, CallMetadata{TokenID: 1})
		require.NotNil(t, call)
		_, err := io.ReadAll(ginContext.Request.Body)
		require.NoError(t, err)
		call.Finish()
	}

	events := waitForEvents(t, received, 2)
	closeManager(t, manager)
	require.Len(t, events, 2)
	require.NotEmpty(t, events[0].Request.Payload.ID)
	assert.Equal(t, events[0].Request.Payload.ID, events[1].Request.Payload.ID)
	assert.Equal(t, "sha256", events[0].Request.Payload.HashAlgorithm)
	assert.True(t, events[0].Request.Payload.Complete)
	assert.True(t, events[1].Request.Payload.Complete)
}

func TestIncompleteOrTruncatedBodyHasNoCompletePayloadID(t *testing.T) {
	t.Run("truncated", func(t *testing.T) {
		server, received, _ := newCollectorServer()
		defer server.Close()
		config := testConfig(server.URL)
		config.MaxBodyBytes = 4
		manager := New(config)

		gin.SetMode(gin.TestMode)
		ginContext, _ := gin.CreateTestContext(httptest.NewRecorder())
		ginContext.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("abcdef"))
		call := manager.StartCall(ginContext, CallMetadata{TokenID: 1})
		require.NotNil(t, call)
		_, err := io.ReadAll(ginContext.Request.Body)
		require.NoError(t, err)
		call.Finish()

		event := decodeBatch(t, waitForCollectedRequest(t, received))[0]
		closeManager(t, manager)
		assert.True(t, event.Request.BodyTruncated)
		assert.False(t, event.Request.Payload.Complete)
		assert.Empty(t, event.Request.Payload.ID)
		assert.Empty(t, event.Request.Payload.Hash)
	})

	t.Run("not read to EOF", func(t *testing.T) {
		server, received, _ := newCollectorServer()
		defer server.Close()
		manager := New(testConfig(server.URL))

		gin.SetMode(gin.TestMode)
		ginContext, _ := gin.CreateTestContext(httptest.NewRecorder())
		ginContext.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("abcdef"))
		call := manager.StartCall(ginContext, CallMetadata{TokenID: 1})
		require.NotNil(t, call)
		buffer := make([]byte, 2)
		_, err := ginContext.Request.Body.Read(buffer)
		require.NoError(t, err)
		call.Finish()

		event := decodeBatch(t, waitForCollectedRequest(t, received))[0]
		closeManager(t, manager)
		assert.False(t, event.Request.BodyTruncated)
		assert.False(t, event.Request.Payload.Complete)
		assert.Empty(t, event.Request.Payload.ID)
		assert.Empty(t, event.Request.Payload.Hash)
	})
}

func TestSafeQueryPreservesRawOrderAndEscaping(t *testing.T) {
	target, err := url.Parse("https://example.test/path?b=two%20words&session_id=s%2F1&API_KEY=secret&a=1+2&authorization=signature&empty=&x=%2B")
	require.NoError(t, err)
	assert.Equal(t, "b=two%20words&session_id=s%2F1&a=1+2&empty=&x=%2B", safeQuery(target))
}

func TestCredentialMetadataIsRemovedWithoutChangingAllowedFields(t *testing.T) {
	requestHeaders := http.Header{
		"authorization":     []string{"Bearer secret"},
		"x-api-key":         []string{"secret-key"},
		"Cookie":            []string{"secret-cookie"},
		"X-Conversation-Id": []string{"conversation-1", "conversation-2"},
		"Content-Type":      []string{"application/json"},
	}
	safeRequest := safeRequestHeaders(requestHeaders)
	assert.NotContains(t, safeRequest, "Authorization")
	assert.NotContains(t, safeRequest, "X-Api-Key")
	assert.NotContains(t, safeRequest, "Cookie")
	assert.Equal(t, []string{"conversation-1", "conversation-2"}, safeRequest["X-Conversation-Id"])
	assert.Equal(t, []string{"application/json"}, safeRequest["Content-Type"])

	responseHeaders := http.Header{
		"Set-Cookie":       []string{"secret=1"},
		"WWW-Authenticate": []string{"Bearer secret"},
		"Content-Type":     []string{"application/json"},
	}
	safeResponse := safeResponseHeaders(responseHeaders)
	assert.NotContains(t, safeResponse, "Set-Cookie")
	assert.NotContains(t, safeResponse, "Www-Authenticate")
	assert.Equal(t, []string{"application/json"}, safeResponse["Content-Type"])
}

func TestSequenceFieldsAreNonZeroAndRestoreLogicalOrder(t *testing.T) {
	server, received, _ := newCollectorServer()
	defer server.Close()
	config := testConfig(server.URL)
	config.BatchEvents = 3
	config.BatchLinger = time.Second
	manager := New(config)

	gin.SetMode(gin.TestMode)
	ginContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	ginContext.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ginContext.Set(common.RequestIdKey, "gateway-sequence-request")
	call := manager.StartCall(ginContext, CallMetadata{TokenID: 1})
	require.NotNil(t, call)
	for range 2 {
		request := httptest.NewRequest(http.MethodPost, "https://upstream.example.test/v1/messages", nil)
		exchange := manager.StartUpstreamExchange(ginContext, request, UpstreamMetadata{Provider: "test"})
		require.NotNil(t, exchange)
		exchange.AttachResponse(&http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody})
	}
	call.Finish()

	events := waitForEvents(t, received, 3)
	closeManager(t, manager)
	require.Len(t, events, 3)
	for _, event := range events {
		assert.Equal(t, call.ID(), event.CallID)
		assert.Equal(t, "gateway-sequence-request", event.GatewayRequestID)
		assert.NotZero(t, event.InstanceSequence)
		assert.NotZero(t, event.CallSequence)
		assert.NotZero(t, event.CapturedAtUnixNano)
	}
	sort.Slice(events, func(i, j int) bool { return events[i].CallSequence < events[j].CallSequence })
	assert.Equal(t, []uint64{1, 2, 3}, []uint64{
		events[0].CallSequence, events[1].CallSequence, events[2].CallSequence,
	})
	assert.Equal(t, "token_call", events[0].EventType)
	assert.Equal(t, uint64(1), events[1].ExchangeSequence)
	assert.Equal(t, uint64(2), events[2].ExchangeSequence)

	instanceSequences := make([]uint64, 0, len(events))
	for _, event := range events {
		instanceSequences = append(instanceSequences, event.InstanceSequence)
	}
	sort.Slice(instanceSequences, func(i, j int) bool { return instanceSequences[i] < instanceSequences[j] })
	assert.Equal(t, []uint64{1, 2, 3}, instanceSequences)
}

func TestShutdownDeadlineCancelsActiveCollectorRequest(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	config := testConfig("https://audit.example.test/ingest")
	config.RequestTimeout = 10 * time.Second
	manager := New(config)
	manager.client.Transport = roundTripFunc(func(request *http.Request) (*http.Response, error) {
		close(started)
		<-request.Context().Done()
		close(canceled)
		return nil, request.Context().Err()
	})

	require.True(t, manager.Submit(&Event{EventID: "blocked", EventType: "token_call"}))
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("collector request did not start")
	}

	shutdownContext, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, manager.Close(shutdownContext), context.Canceled)
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("collector request was not canceled by shutdown")
	}
	closeManager(t, manager)
}

func TestResponseControllerTraversesAuditWriterUnwrap(t *testing.T) {
	server, received, _ := newCollectorServer()
	defer server.Close()
	manager := New(testConfig(server.URL))

	gin.SetMode(gin.TestMode)
	underlying := &deadlineHTTPWriter{header: make(http.Header)}
	ginContext, _ := gin.CreateTestContext(underlying)
	ginContext.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	call := manager.StartCall(ginContext, CallMetadata{TokenID: 1})
	require.NotNil(t, call)
	deadline := time.Now().Add(time.Minute).Round(0)
	require.NoError(t, http.NewResponseController(ginContext.Writer).SetWriteDeadline(deadline))
	assert.Equal(t, deadline, underlying.deadline)
	call.Finish()

	waitForCollectedRequest(t, received)
	closeManager(t, manager)
}

func TestDoRequestWithClientCapturesOneAttemptAndPreservesBusinessBodies(t *testing.T) {
	t.Run("success with unusual content lengths", func(t *testing.T) {
		server, received, _ := newCollectorServer()
		defer server.Close()
		manager := New(testConfig(server.URL))
		previous := DefaultManager()
		SetDefaultManager(manager)
		defer SetDefaultManager(previous)

		gin.SetMode(gin.TestMode)
		ginContext, _ := gin.CreateTestContext(httptest.NewRecorder())
		ginContext.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("client"))
		call := manager.StartCall(ginContext, CallMetadata{TokenID: 1})
		require.NotNil(t, call)

		var businessRequestBody []byte
		doer := &recordingDoer{do: func(request *http.Request) (*http.Response, error) {
			var err error
			businessRequestBody, err = io.ReadAll(request.Body)
			require.NoError(t, err)
			return &http.Response{
				StatusCode:    http.StatusOK,
				Header:        http.Header{"Content-Type": []string{"application/json"}},
				Body:          io.NopCloser(strings.NewReader("upstream response")),
				ContentLength: -1,
			}, nil
		}}
		request := httptest.NewRequest(http.MethodPost, "https://upstream.example.test/v1/messages", strings.NewReader("upstream request"))
		request.ContentLength = 0
		response, err := DoRequestWithClient(ginContext, doer, request, UpstreamMetadata{Provider: "test"})
		require.NoError(t, err)
		require.NotNil(t, response)
		responseBody, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		require.NoError(t, response.Body.Close())
		assert.Equal(t, []byte("upstream request"), businessRequestBody)
		assert.Equal(t, []byte("upstream response"), responseBody)
		assert.Equal(t, int32(1), doer.count.Load())

		event := decodeBatch(t, waitForCollectedRequest(t, received))[0]
		assert.Equal(t, "upstream_exchange", event.EventType)
		assert.Equal(t, []byte("upstream request"), event.Request.Body)
		assert.Equal(t, []byte("upstream response"), event.Response.Body)
		assert.True(t, event.Request.Payload.Complete)
		assert.True(t, event.Response.Payload.Complete)
		call.Finish()
		closeManager(t, manager)
	})

	t.Run("error is not retried", func(t *testing.T) {
		server, received, _ := newCollectorServer()
		defer server.Close()
		manager := New(testConfig(server.URL))
		previous := DefaultManager()
		SetDefaultManager(manager)
		defer SetDefaultManager(previous)

		gin.SetMode(gin.TestMode)
		ginContext, _ := gin.CreateTestContext(httptest.NewRecorder())
		ginContext.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		call := manager.StartCall(ginContext, CallMetadata{TokenID: 1})
		require.NotNil(t, call)

		expected := errors.New("upstream unavailable")
		doer := &recordingDoer{do: func(*http.Request) (*http.Response, error) { return nil, expected }}
		request := httptest.NewRequest(http.MethodPost, "https://upstream.example.test/v1/messages", strings.NewReader("request"))
		response, err := DoRequestWithClient(ginContext, doer, request, UpstreamMetadata{Provider: "test"})
		assert.Nil(t, response)
		require.ErrorIs(t, err, expected)
		assert.Equal(t, int32(1), doer.count.Load())

		event := decodeBatch(t, waitForCollectedRequest(t, received))[0]
		assert.Equal(t, "upstream_exchange", event.EventType)
		assert.Equal(t, "upstream request failed", event.Error)
		call.Finish()
		closeManager(t, manager)
	})
}

func TestConcurrentCloseIsSafeAndIdempotent(t *testing.T) {
	server, _, _ := newCollectorServer()
	defer server.Close()
	manager := New(testConfig(server.URL))

	const callers = 16
	errorsSeen := make(chan error, callers)
	var waitGroup sync.WaitGroup
	waitGroup.Add(callers)
	for range callers {
		go func() {
			defer waitGroup.Done()
			errorsSeen <- manager.Close(context.Background())
		}()
	}
	waitGroup.Wait()
	close(errorsSeen)
	for err := range errorsSeen {
		require.NoError(t, err)
	}
	assert.False(t, manager.Submit(&Event{EventID: "after-concurrent-close"}))
}

func TestActiveMemoryAccountingUsesSliceCapacityAndReleasesIt(t *testing.T) {
	parsed, err := url.Parse("http://127.0.0.1:1/audit")
	require.NoError(t, err)
	config := normalizeConfig(Config{
		Enabled: true, AllowInsecureHTTP: true, QueueEvents: 1,
		QueueBytes: 1 << 20, ActiveMaxBytes: estimatedEventOverhead + 64,
		MaxEventBytes: 1 << 20, MaxBodyBytes: 64,
	})
	manager := &Manager{config: config, url: parsed, queue: make(chan queuedEvent, 1)}
	reservation := manager.newActiveReservation()
	require.NotNil(t, reservation)
	capture := newBodyCapture(reservation, config.MaxBodyBytes, false, 0)
	capture.observe([]byte("a"))
	capture.observe([]byte("bc"))

	assert.Equal(t, 3, len(capture.body))
	assert.Equal(t, int64(estimatedEventOverhead+cap(capture.body)), manager.activeBytes.Load())
	reservation.release()
	assert.Zero(t, manager.activeBytes.Load())
}

func TestBatchSlotsAreClearedAfterSendAndQueueBytesAreReleased(t *testing.T) {
	parsed, err := url.Parse("http://127.0.0.1:1/audit")
	require.NoError(t, err)
	config := normalizeConfig(Config{
		Enabled: true, AllowInsecureHTTP: true, QueueEvents: 2,
		QueueBytes: 1 << 20, MaxEventBytes: 1 << 20, BatchEvents: 2,
		BatchBytes: 1 << 20, Compression: "none",
	})
	manager := &Manager{config: config, url: parsed, queue: make(chan queuedEvent, 2)}
	manager.sendCtx, manager.sendCancel = context.WithCancel(context.Background())
	defer manager.sendCancel()
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	manager.client = &http.Client{Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		close(started)
		<-release
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}

	event := &Event{EventID: "batch-event", EventType: "token_call", Request: Request{Body: []byte("payload")}}
	reserved := estimateEventBytes(event)
	manager.queuedBytes = reserved
	batch := []queuedEvent{{event: event, reservedBytes: reserved}, {event: &Event{EventID: "empty"}}}

	go func() {
		defer close(done)
		manager.sendAndRelease(batch)
	}()
	<-started
	inFlight := manager.RuntimeStats()
	assert.Equal(t, int64(1), inFlight.WorkerInFlightBatches)
	assert.Equal(t, reserved, inFlight.WorkerInFlightBytes)
	assert.Equal(t, reserved, inFlight.QueueBytes)
	close(release)
	<-done

	assert.Len(t, batch, 2)
	assert.Equal(t, queuedEvent{}, batch[0])
	assert.Equal(t, queuedEvent{}, batch[1])
	assert.Zero(t, manager.queuedBytes)
	stats := manager.RuntimeStats()
	assert.Zero(t, stats.WorkerInFlightBatches)
	assert.Zero(t, stats.WorkerInFlightBytes)
}

func TestRuntimeStatsReportsActiveAndQueueLifecycle(t *testing.T) {
	parsed, err := url.Parse("http://127.0.0.1:1/audit")
	require.NoError(t, err)
	config := normalizeConfig(Config{
		Enabled: true, AllowInsecureHTTP: true, QueueEvents: 2,
		QueueBytes: 1 << 20, MaxEventBytes: 1 << 20,
	})
	manager := &Manager{config: config, url: parsed, queue: make(chan queuedEvent, 2)}
	manager.sendCtx, manager.sendCancel = context.WithCancel(context.Background())
	event := &Event{EventID: "queued", EventType: "token_call", Request: Request{Body: []byte("payload")}}
	require.True(t, manager.Submit(event))

	stats := manager.RuntimeStats()
	assert.Zero(t, stats.ActiveCaptures)
	assert.Zero(t, stats.ActiveBytes)
	assert.Equal(t, 1, stats.QueueDepth)
	assert.Equal(t, estimateEventBytes(event), stats.QueueBytes)
	assert.Equal(t, 2, stats.QueueCapacity)
}

func TestBodyCaptureUsesSlowerGrowthForLargeBodies(t *testing.T) {
	assert.Equal(t, 8, nextBodyCapacity(4, 5, 64))
	assert.Equal(t, 17<<20+17<<20/4, nextBodyCapacity(17<<20, 17<<20+1, 32<<20))

	largeCapacity := 1 << 20
	targetCapacity := largeCapacity + largeCapacity/4
	parsed, err := url.Parse("http://127.0.0.1:1/audit")
	require.NoError(t, err)
	config := normalizeConfig(Config{
		Enabled: true, AllowInsecureHTTP: true, QueueEvents: 1,
		QueueBytes: 1 << 20, ActiveMaxBytes: int64(estimatedEventOverhead + targetCapacity),
		MaxEventBytes: 1 << 20, MaxBodyBytes: 2 << 20,
	})
	manager := &Manager{config: config, url: parsed, queue: make(chan queuedEvent, 1)}
	reservation := manager.newActiveReservation()
	require.NotNil(t, reservation)
	capture := newBodyCapture(reservation, config.MaxBodyBytes, false, int64(largeCapacity))
	require.Equal(t, largeCapacity, cap(capture.body))

	capture.observe(make([]byte, largeCapacity))
	capture.observe([]byte("x"))

	assert.Equal(t, targetCapacity, cap(capture.body))
	assert.Equal(t, largeCapacity+1, len(capture.body))
	assert.Equal(t, int64(estimatedEventOverhead+targetCapacity), manager.activeBytes.Load())
	reservation.release()
	assert.Zero(t, manager.activeBytes.Load())
	assert.Zero(t, manager.activeCaptures.Load())
}

func TestContentLengthIsOnlyACapacityHint(t *testing.T) {
	t.Run("exact and zero hints", func(t *testing.T) {
		parsed, err := url.Parse("http://127.0.0.1:1/audit")
		require.NoError(t, err)
		config := normalizeConfig(Config{
			Enabled: true, AllowInsecureHTTP: true, QueueEvents: 1,
			QueueBytes: 1 << 20, ActiveMaxBytes: estimatedEventOverhead + 16,
			MaxEventBytes: 1 << 20, MaxBodyBytes: 16,
		})
		manager := &Manager{config: config, url: parsed, queue: make(chan queuedEvent, 1)}
		reservation := manager.newActiveReservation()
		require.NotNil(t, reservation)

		exact := newBodyCapture(reservation, config.MaxBodyBytes, false, 8)
		assert.Equal(t, 8, cap(exact.body))
		assert.Equal(t, int64(estimatedEventOverhead+8), manager.activeBytes.Load())

		withoutHint := newBodyCapture(reservation, config.MaxBodyBytes, false, 0)
		assert.Zero(t, cap(withoutHint.body))
		withoutHint.observe([]byte("abc"))
		assert.Equal(t, 3, cap(withoutHint.body))

		reservation.release()
		assert.Zero(t, manager.activeBytes.Load())
	})

	t.Run("hint is capped by body limit", func(t *testing.T) {
		parsed, err := url.Parse("http://127.0.0.1:1/audit")
		require.NoError(t, err)
		config := normalizeConfig(Config{
			Enabled: true, AllowInsecureHTTP: true, QueueEvents: 1,
			QueueBytes: 1 << 20, ActiveMaxBytes: estimatedEventOverhead + 8,
			MaxEventBytes: 1 << 20, MaxBodyBytes: 8,
		})
		manager := &Manager{config: config, url: parsed, queue: make(chan queuedEvent, 1)}
		reservation := manager.newActiveReservation()
		require.NotNil(t, reservation)

		capture := newBodyCapture(reservation, config.MaxBodyBytes, false, 16)
		assert.Equal(t, 8, cap(capture.body))

		capture.observe([]byte("123456789"))
		body, descriptor, truncated := capture.snapshot(false)
		assert.Equal(t, []byte("12345678"), body)
		assert.True(t, truncated)
		assert.False(t, descriptor.Complete)
	})

	t.Run("large hint is capped before body bytes are observed", func(t *testing.T) {
		parsed, err := url.Parse("http://127.0.0.1:1/audit")
		require.NoError(t, err)
		config := normalizeConfig(Config{
			Enabled: true, AllowInsecureHTTP: true, QueueEvents: 1,
			QueueBytes: 1 << 20, ActiveMaxBytes: int64(estimatedEventOverhead + maxInitialBodyCapacity),
			MaxEventBytes: 1 << 20, MaxBodyBytes: 2 << 20,
		})
		manager := &Manager{config: config, url: parsed, queue: make(chan queuedEvent, 1)}
		reservation := manager.newActiveReservation()
		require.NotNil(t, reservation)

		capture := newBodyCapture(reservation, config.MaxBodyBytes, false, int64(1)<<62)
		assert.Equal(t, maxInitialBodyCapacity, cap(capture.body))
		assert.Equal(t, int64(estimatedEventOverhead+maxInitialBodyCapacity), manager.activeBytes.Load())

		reservation.release()
		assert.Zero(t, manager.activeBytes.Load())
	})

	t.Run("actual data may exceed the hint", func(t *testing.T) {
		parsed, err := url.Parse("http://127.0.0.1:1/audit")
		require.NoError(t, err)
		config := normalizeConfig(Config{
			Enabled: true, AllowInsecureHTTP: true, QueueEvents: 1,
			QueueBytes: 1 << 20, ActiveMaxBytes: estimatedEventOverhead + 8,
			MaxEventBytes: 1 << 20, MaxBodyBytes: 8,
		})
		manager := &Manager{config: config, url: parsed, queue: make(chan queuedEvent, 1)}
		reservation := manager.newActiveReservation()
		require.NotNil(t, reservation)

		capture := newBodyCapture(reservation, config.MaxBodyBytes, false, 3)
		capture.observe([]byte("abcdef"))
		capture.markComplete()
		body, descriptor, truncated := capture.snapshot(false)
		assert.Equal(t, []byte("abcdef"), body)
		assert.False(t, truncated)
		assert.True(t, descriptor.Complete)
	})

	t.Run("partial active budget still fails open", func(t *testing.T) {
		parsed, err := url.Parse("http://127.0.0.1:1/audit")
		require.NoError(t, err)
		config := normalizeConfig(Config{
			Enabled: true, AllowInsecureHTTP: true, QueueEvents: 1,
			QueueBytes: 1 << 20, ActiveMaxBytes: estimatedEventOverhead + 3,
			MaxEventBytes: 1 << 20, MaxBodyBytes: 16,
		})
		manager := &Manager{config: config, url: parsed, queue: make(chan queuedEvent, 1)}
		reservation := manager.newActiveReservation()
		require.NotNil(t, reservation)

		capture := newBodyCapture(reservation, config.MaxBodyBytes, false, 8)
		assert.Equal(t, 3, cap(capture.body))
		capture.observe([]byte("12345678"))
		body, descriptor, truncated := capture.snapshot(false)
		assert.Equal(t, []byte("123"), body)
		assert.True(t, truncated)
		assert.False(t, descriptor.Complete)
		assert.Equal(t, int64(8), descriptor.ObservedSize)
		assert.Equal(t, int64(3), descriptor.CapturedSize)
	})
}

func TestContentLengthPreallocationCoversClientAndUpstreamCaptures(t *testing.T) {
	server, received, _ := newCollectorServer()
	defer server.Close()
	manager := New(testConfig(server.URL))

	gin.SetMode(gin.TestMode)
	ginContext, _ := gin.CreateTestContext(httptest.NewRecorder())
	ginContext.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader("client-body"))
	call := manager.StartCall(ginContext, CallMetadata{TokenID: 1})
	require.NotNil(t, call)
	assert.Equal(t, len("client-body"), cap(call.requestCapture.body))
	assert.Zero(t, cap(call.responseCapture.body))

	request := httptest.NewRequest(http.MethodPost, "https://upstream.example.test/v1/messages", strings.NewReader("upstream"))
	request.ContentLength = int64(len("upstream"))
	exchange := manager.StartUpstreamExchange(ginContext, request, UpstreamMetadata{Provider: "test"})
	require.NotNil(t, exchange)
	assert.Equal(t, len("upstream"), cap(exchange.requestCapture.body))

	response := &http.Response{
		StatusCode:    http.StatusOK,
		Header:        make(http.Header),
		Body:          io.NopCloser(strings.NewReader("response")),
		ContentLength: int64(len("response")),
	}
	exchange.AttachResponse(response)
	assert.Equal(t, len("response"), cap(exchange.responseCapture.body))
	_, err := io.ReadAll(response.Body)
	require.NoError(t, err)

	call.Finish()
	waitForEvents(t, received, 2)
	closeManager(t, manager)
	assert.Zero(t, manager.activeBytes.Load())
	assert.Zero(t, manager.activeCaptures.Load())
}

func TestActiveReservationRollsBackGlobalBytesAccountedAfterRelease(t *testing.T) {
	parsed, err := url.Parse("http://127.0.0.1:1/audit")
	require.NoError(t, err)
	config := normalizeConfig(Config{
		Enabled: true, AllowInsecureHTTP: true, QueueEvents: 1,
		QueueBytes: 1 << 20, ActiveMaxBytes: estimatedEventOverhead + 64,
		MaxEventBytes: 1 << 20, MaxBodyBytes: 64,
	})
	manager := &Manager{config: config, url: parsed, queue: make(chan queuedEvent, 1)}
	reservation := manager.newActiveReservation()
	require.NotNil(t, reservation)

	lateBytes := manager.reserveActiveUpTo(16)
	require.Equal(t, int64(16), lateBytes)
	reservation.release()
	assert.Equal(t, lateBytes, manager.activeBytes.Load())
	assert.Zero(t, manager.activeCaptures.Load())

	assert.False(t, reservation.accountReserved(lateBytes))
	assert.Zero(t, manager.activeBytes.Load())
	assert.Zero(t, manager.activeCaptures.Load())
}
