package tokenaudit

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/klauspost/compress/zstd"
)

const (
	ContextKeyCallID                  = "token_audit_call_id"
	contextKeyCall                    = "token_audit_call"
	defaultQueueEvents                = 100000
	defaultQueueBytes                 = 512 << 20
	defaultActiveMaxBytes             = 512 << 20
	defaultMaxEventBytes              = 128 << 20
	defaultMaxBodyBytes               = 32 << 20
	defaultBatchEvents                = 256
	defaultBatchBytes                 = 8 << 20
	defaultBatchLinger                = 20 * time.Millisecond
	defaultWorkers                    = 4
	defaultRequestTimeout             = 3 * time.Second
	defaultConnectTimeout             = 500 * time.Millisecond
	defaultShutdownTimeout            = 5 * time.Second
	estimatedEventOverhead            = 4096
	largeBodyGrowthThreshold          = 1 << 20
	maxInitialBodyCapacity            = largeBodyGrowthThreshold
	releasedReservation               = int64(-1)
	auditBatchIDHeader                = "X-Token-Audit-Batch-ID"
	auditGatewayRequestIDsHeader      = "X-Token-Audit-Gateway-Request-IDs"
	auditGatewayRequestIDCountHeader  = "X-Token-Audit-Gateway-Request-ID-Count"
	maxGatewayRequestIDsHeaderBytes   = 2048
	maxGatewayRequestIDDiagnosticSize = 128
)

type callContextKey struct{}

// Config controls the optional token audit sender. Invalid or incomplete
// configuration is intentionally treated as disabled configuration.
type Config struct {
	Endpoint          string
	Enabled           bool
	AllowInsecureHTTP bool
	SourceID          string
	InstanceID        string
	AuthToken         string
	Workers           int
	QueueEvents       int
	QueueBytes        int64
	ActiveMaxBytes    int64
	MaxEventBytes     int
	MaxBodyBytes      int
	BatchEvents       int
	BatchBytes        int
	BatchLinger       time.Duration
	RequestTimeout    time.Duration
	ConnectTimeout    time.Duration
	ShutdownTimeout   time.Duration
	Compression       string
}

// ConfigFromEnv reads TOKEN_AUDIT_* without ever returning an error. The audit
// system is optional and must not prevent NewAPI from starting.
func ConfigFromEnv() Config {
	endpoint := strings.TrimSpace(os.Getenv("TOKEN_AUDIT_ENDPOINT"))
	enabled := false
	if raw, ok := os.LookupEnv("TOKEN_AUDIT_ENABLED"); ok {
		parsed, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			enabled = false
		} else {
			enabled = parsed
		}
	}

	return Config{
		Endpoint:          endpoint,
		Enabled:           enabled,
		AllowInsecureHTTP: envBool("TOKEN_AUDIT_ALLOW_INSECURE_HTTP", false),
		SourceID:          strings.TrimSpace(os.Getenv("TOKEN_AUDIT_SOURCE_ID")),
		InstanceID:        strings.TrimSpace(os.Getenv("TOKEN_AUDIT_INSTANCE_ID")),
		AuthToken:         os.Getenv("TOKEN_AUDIT_AUTH_TOKEN"),
		Workers:           envInt("TOKEN_AUDIT_WORKERS", defaultWorkers),
		QueueEvents:       envInt("TOKEN_AUDIT_QUEUE_MAX_EVENTS", defaultQueueEvents),
		QueueBytes:        envInt64("TOKEN_AUDIT_QUEUE_MAX_BYTES", defaultQueueBytes),
		ActiveMaxBytes:    envInt64("TOKEN_AUDIT_ACTIVE_MAX_BYTES", defaultActiveMaxBytes),
		MaxEventBytes:     envInt("TOKEN_AUDIT_MAX_EVENT_BYTES", defaultMaxEventBytes),
		MaxBodyBytes:      envInt("TOKEN_AUDIT_MAX_BODY_BYTES", defaultMaxBodyBytes),
		BatchEvents:       envInt("TOKEN_AUDIT_BATCH_MAX_EVENTS", defaultBatchEvents),
		BatchBytes:        envInt("TOKEN_AUDIT_BATCH_MAX_BYTES", defaultBatchBytes),
		BatchLinger:       envDuration("TOKEN_AUDIT_BATCH_LINGER_MS", defaultBatchLinger),
		RequestTimeout:    envDuration("TOKEN_AUDIT_REQUEST_TIMEOUT_MS", defaultRequestTimeout),
		ConnectTimeout:    envDuration("TOKEN_AUDIT_CONNECT_TIMEOUT_MS", defaultConnectTimeout),
		ShutdownTimeout:   envSeconds("TOKEN_AUDIT_SHUTDOWN_TIMEOUT_SECONDS", defaultShutdownTimeout),
		Compression:       strings.ToLower(strings.TrimSpace(os.Getenv("TOKEN_AUDIT_COMPRESSION"))),
	}
}

func envBool(name string, fallback bool) bool {
	raw, ok := os.LookupEnv(name)
	if !ok {
		return fallback
	}
	value, err := strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		return fallback
	}
	return value
}

func envInt(name string, fallback int) int {
	value, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name)))
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func envInt64(name string, fallback int64) int64 {
	value, err := strconv.ParseInt(strings.TrimSpace(os.Getenv(name)), 10, 64)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func envDuration(name string, fallback time.Duration) time.Duration {
	value, err := strconv.ParseInt(strings.TrimSpace(os.Getenv(name)), 10, 64)
	if err != nil || value <= 0 {
		return fallback
	}
	return time.Duration(value) * time.Millisecond
}

func envSeconds(name string, fallback time.Duration) time.Duration {
	value, err := strconv.ParseInt(strings.TrimSpace(os.Getenv(name)), 10, 64)
	if err != nil || value <= 0 {
		return fallback
	}
	return time.Duration(value) * time.Second
}

// Event is one evidence record. Client calls and upstream exchanges remain flat
// records linked by CallID. Sequence fields restore order even when multiple
// sender workers reorder delivery.
type Event struct {
	SchemaVersion      string    `json:"schema_version"`
	EventType          string    `json:"event_type"`
	EventID            string    `json:"event_id"`
	CallID             string    `json:"call_id"`
	ExchangeID         string    `json:"exchange_id,omitempty"`
	SourceID           string    `json:"source_id,omitempty"`
	InstanceID         string    `json:"instance_id,omitempty"`
	GatewayRequestID   string    `json:"gateway_request_id,omitempty"`
	InstanceSequence   uint64    `json:"instance_sequence"`
	CallSequence       uint64    `json:"call_sequence"`
	ExchangeSequence   uint64    `json:"exchange_sequence,omitempty"`
	CapturedAtUnixNano int64     `json:"captured_at_unix_nano"`
	StartedAt          time.Time `json:"started_at"`
	FinishedAt         time.Time `json:"finished_at"`
	Request            Request   `json:"request"`
	Response           Response  `json:"response"`
	Identity           Identity  `json:"identity"`
	Client             Client    `json:"client"`
	Upstream           *Upstream `json:"upstream,omitempty"`
	Error              string    `json:"error,omitempty"`
}

type PayloadDescriptor struct {
	ID            string `json:"id,omitempty"`
	HashAlgorithm string `json:"hash_algorithm,omitempty"`
	Hash          string `json:"hash,omitempty"`
	ObservedSize  int64  `json:"observed_size"`
	CapturedSize  int64  `json:"captured_size"`
	Complete      bool   `json:"complete"`
}

type Request struct {
	Method        string              `json:"method"`
	Path          string              `json:"path"`
	Query         string              `json:"query,omitempty"`
	Headers       map[string][]string `json:"headers,omitempty"`
	Body          []byte              `json:"body,omitempty"`
	BodyEncoding  string              `json:"body_encoding,omitempty"`
	BodyTruncated bool                `json:"body_truncated,omitempty"`
	Payload       PayloadDescriptor   `json:"payload"`
}

type Response struct {
	Status        int                 `json:"status"`
	Headers       map[string][]string `json:"headers,omitempty"`
	Body          []byte              `json:"body,omitempty"`
	BodyEncoding  string              `json:"body_encoding,omitempty"`
	BodyTruncated bool                `json:"body_truncated,omitempty"`
	Payload       PayloadDescriptor   `json:"payload"`
}

type Identity struct {
	UserID    int    `json:"user_id,omitempty"`
	TokenID   int    `json:"token_id,omitempty"`
	TokenName string `json:"token_name,omitempty"`
	Group     string `json:"group,omitempty"`
}

type Client struct {
	RemoteAddr string `json:"remote_addr,omitempty"`
	UserAgent  string `json:"user_agent,omitempty"`
}

type Upstream struct {
	Provider    string `json:"provider,omitempty"`
	ChannelID   int    `json:"channel_id,omitempty"`
	ChannelType int    `json:"channel_type,omitempty"`
	ChannelName string `json:"channel_name,omitempty"`
	Target      string `json:"target,omitempty"`
}

type UpstreamMetadata struct {
	Provider    string
	ChannelID   int
	ChannelType int
	ChannelName string
}

type CallMetadata struct {
	UserID    int
	TokenID   int
	TokenName string
	Group     string
}

var defaultManager atomic.Pointer[Manager]

func SetDefaultManager(manager *Manager) { defaultManager.Store(manager) }
func DefaultManager() *Manager           { return defaultManager.Load() }

type queuedEvent struct {
	event         *Event
	reservedBytes int64
}

type Manager struct {
	config Config
	url    *url.URL
	queue  chan queuedEvent
	client *http.Client

	mu          sync.Mutex
	queuedBytes int64
	closed      bool
	wg          sync.WaitGroup

	activeBytes           atomic.Int64
	activeCaptures        atomic.Int64
	instanceSequence      atomic.Uint64
	transportBatches      atomic.Uint64
	transport2xx          atomic.Uint64
	transport4xx          atomic.Uint64
	transport5xx          atomic.Uint64
	transportTimeout      atomic.Uint64
	transportNetwork      atomic.Uint64
	transportEncode       atomic.Uint64
	workerInFlightBatches atomic.Int64
	workerInFlightBytes   atomic.Int64
	sendCtx               context.Context
	sendCancel            context.CancelFunc
	closeOnce             sync.Once
	closeDone             chan struct{}
}

func NewFromEnv() *Manager { return New(ConfigFromEnv()) }

func New(config Config) *Manager {
	sendCtx, sendCancel := context.WithCancel(context.Background())
	m := &Manager{
		config:     normalizeConfig(config),
		sendCtx:    sendCtx,
		sendCancel: sendCancel,
		closeDone:  make(chan struct{}),
	}
	parsed, err := parseEndpoint(m.config.Endpoint, m.config.AllowInsecureHTTP)
	if !m.config.Enabled || err != nil {
		return m
	}
	m.url = parsed
	m.queue = make(chan queuedEvent, m.config.QueueEvents)
	m.client = newHTTPClient(m.config)
	m.wg.Add(m.config.Workers)
	for range m.config.Workers {
		go m.worker()
	}
	return m
}

func normalizeConfig(config Config) Config {
	if config.Workers <= 0 {
		config.Workers = defaultWorkers
	}
	if config.QueueEvents <= 0 {
		config.QueueEvents = defaultQueueEvents
	}
	if config.QueueBytes <= 0 {
		config.QueueBytes = defaultQueueBytes
	}
	if config.ActiveMaxBytes <= 0 {
		config.ActiveMaxBytes = defaultActiveMaxBytes
	}
	if config.MaxEventBytes <= 0 {
		config.MaxEventBytes = defaultMaxEventBytes
	}
	if config.MaxBodyBytes <= 0 {
		config.MaxBodyBytes = defaultMaxBodyBytes
	}
	if config.BatchEvents <= 0 {
		config.BatchEvents = defaultBatchEvents
	}
	if config.BatchBytes <= 0 {
		config.BatchBytes = defaultBatchBytes
	}
	if config.BatchLinger <= 0 {
		config.BatchLinger = defaultBatchLinger
	}
	if config.RequestTimeout <= 0 {
		config.RequestTimeout = defaultRequestTimeout
	}
	if config.ConnectTimeout <= 0 {
		config.ConnectTimeout = defaultConnectTimeout
	}
	if config.ShutdownTimeout <= 0 {
		config.ShutdownTimeout = defaultShutdownTimeout
	}
	if config.Compression == "" {
		config.Compression = "zstd"
	}
	if config.Compression != "zstd" && config.Compression != "gzip" && config.Compression != "none" {
		config.Compression = "none"
	}
	return config
}

func parseEndpoint(raw string, allowInsecureHTTP bool) (*url.URL, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("empty audit endpoint")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return nil, errors.New("invalid audit endpoint")
	}
	if parsed.Scheme == "http" && allowInsecureHTTP {
		return parsed, nil
	}
	if parsed.Scheme != "https" {
		return nil, errors.New("token audit endpoint must use https")
	}
	return parsed, nil
}

func newHTTPClient(config Config) *http.Client {
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: config.ConnectTimeout, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          config.Workers * 2,
		MaxIdleConnsPerHost:   config.Workers,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   config.ConnectTimeout,
		ResponseHeaderTimeout: config.RequestTimeout,
		ExpectContinueTimeout: time.Second,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
	return &http.Client{Transport: transport, Timeout: config.RequestTimeout}
}

func (m *Manager) Enabled() bool { return m != nil && m.url != nil && m.queue != nil }

type TransportStats struct {
	BatchesAttempted uint64 `json:"batches_attempted"`
	HTTP2xx          uint64 `json:"http_2xx"`
	HTTP4xx          uint64 `json:"http_4xx"`
	HTTP5xx          uint64 `json:"http_5xx"`
	Timeouts         uint64 `json:"timeouts"`
	NetworkErrors    uint64 `json:"network_errors"`
	EncodeErrors     uint64 `json:"encode_errors"`
}

// TransportStats returns best-effort in-process counters for the asynchronous
// audit sender. It never participates in the request path or delivery retry.
func (m *Manager) TransportStats() TransportStats {
	if m == nil {
		return TransportStats{}
	}
	return TransportStats{
		BatchesAttempted: m.transportBatches.Load(),
		HTTP2xx:          m.transport2xx.Load(),
		HTTP4xx:          m.transport4xx.Load(),
		HTTP5xx:          m.transport5xx.Load(),
		Timeouts:         m.transportTimeout.Load(),
		NetworkErrors:    m.transportNetwork.Load(),
		EncodeErrors:     m.transportEncode.Load(),
	}
}

type RuntimeStats struct {
	ActiveCaptures        int64 `json:"active_captures"`
	ActiveBytes           int64 `json:"active_bytes"`
	QueueDepth            int   `json:"queue_depth"`
	QueueBytes            int64 `json:"queue_bytes"`
	QueueCapacity         int   `json:"queue_capacity"`
	WorkerInFlightBatches int64 `json:"worker_in_flight_batches"`
	WorkerInFlightBytes   int64 `json:"worker_in_flight_bytes"`
}

// RuntimeStats returns a best-effort lifecycle snapshot for in-process
// diagnostics. It does not expose body content or credentials.
func (m *Manager) RuntimeStats() RuntimeStats {
	if m == nil {
		return RuntimeStats{}
	}
	m.mu.Lock()
	stats := RuntimeStats{
		QueueDepth:    len(m.queue),
		QueueBytes:    m.queuedBytes,
		QueueCapacity: cap(m.queue),
	}
	m.mu.Unlock()
	stats.ActiveCaptures = m.activeCaptures.Load()
	stats.ActiveBytes = m.activeBytes.Load()
	stats.WorkerInFlightBatches = m.workerInFlightBatches.Load()
	stats.WorkerInFlightBytes = m.workerInFlightBytes.Load()
	return stats
}

func gatewayRequestID(c *gin.Context) string {
	if c == nil {
		return ""
	}
	return strings.TrimSpace(c.GetString(common.RequestIdKey))
}

func (m *Manager) canStartCapture() bool {
	if !m.Enabled() {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.closed && m.queuedBytes < m.config.QueueBytes && len(m.queue) < cap(m.queue)
}

func (m *Manager) reserveActiveExact(size int64) bool {
	if size <= 0 {
		return true
	}
	for {
		current := m.activeBytes.Load()
		if current > m.config.ActiveMaxBytes-size {
			return false
		}
		if m.activeBytes.CompareAndSwap(current, current+size) {
			return true
		}
	}
}

func (m *Manager) reserveActiveUpTo(size int64) int64 {
	if size <= 0 {
		return 0
	}
	for {
		current := m.activeBytes.Load()
		available := m.config.ActiveMaxBytes - current
		if available <= 0 {
			return 0
		}
		reserved := size
		if reserved > available {
			reserved = available
		}
		if m.activeBytes.CompareAndSwap(current, current+reserved) {
			return reserved
		}
	}
}

type activeReservation struct {
	manager *Manager
	bytes   atomic.Int64
}

func (m *Manager) newActiveReservation() *activeReservation {
	if !m.canStartCapture() || !m.reserveActiveExact(estimatedEventOverhead) {
		return nil
	}
	reservation := &activeReservation{manager: m}
	reservation.bytes.Store(estimatedEventOverhead)
	m.activeCaptures.Add(1)
	return reservation
}

func (r *activeReservation) reserveUpTo(size int) int {
	if r == nil || r.manager == nil || size <= 0 || r.bytes.Load() == releasedReservation {
		return 0
	}
	reserved := r.manager.reserveActiveUpTo(int64(size))
	if !r.accountReserved(reserved) {
		return 0
	}
	return int(reserved)
}

// accountReserved closes the race between reserving global active bytes and
// attaching those bytes to this reservation. A concurrent release marks the
// local counter with a sentinel, so late accounting rolls the global bytes
// back instead of leaking capacity.
func (r *activeReservation) accountReserved(reserved int64) bool {
	if r == nil || r.manager == nil || reserved <= 0 {
		return false
	}
	for {
		current := r.bytes.Load()
		if current == releasedReservation {
			r.manager.activeBytes.Add(-reserved)
			return false
		}
		if r.bytes.CompareAndSwap(current, current+reserved) {
			return true
		}
	}
}

func (r *activeReservation) release() {
	if r == nil || r.manager == nil {
		return
	}
	reserved := r.bytes.Swap(releasedReservation)
	if reserved > 0 {
		r.manager.activeBytes.Add(-reserved)
		r.manager.activeCaptures.Add(-1)
	}
}

func (m *Manager) Submit(event *Event) bool { return m.submitReserved(event, nil) }

func (m *Manager) submitReserved(event *Event, reservation *activeReservation) bool {
	if reservation != nil {
		defer reservation.release()
	}
	if m == nil || event == nil || !m.Enabled() {
		return false
	}
	if event.InstanceSequence == 0 {
		event.InstanceSequence = m.instanceSequence.Add(1)
	}
	if event.CapturedAtUnixNano == 0 {
		event.CapturedAtUnixNano = time.Now().UnixNano()
	}
	reservedBytes := estimateEventBytes(event)
	if reservedBytes > int64(m.config.MaxEventBytes) {
		return false
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.queuedBytes+reservedBytes > m.config.QueueBytes {
		return false
	}
	select {
	case m.queue <- queuedEvent{event: event, reservedBytes: reservedBytes}:
		m.queuedBytes += reservedBytes
		return true
	default:
		return false
	}
}

func estimateEventBytes(event *Event) int64 {
	if event == nil {
		return 0
	}
	size := estimatedEventOverhead + cap(event.Request.Body) + cap(event.Response.Body)
	for name, values := range event.Request.Headers {
		size += len(name)
		for _, value := range values {
			size += len(value)
		}
	}
	for name, values := range event.Response.Headers {
		size += len(name)
		for _, value := range values {
			size += len(value)
		}
	}
	return int64(size)
}

func (m *Manager) worker() {
	defer m.wg.Done()
	batch := make([]queuedEvent, 0, m.config.BatchEvents)
	batchBytes := 0
	for {
		first, ok := <-m.queue
		if !ok {
			return
		}
		batch = append(batch, first)
		batchBytes += int(first.reservedBytes)
		timer := time.NewTimer(m.config.BatchLinger)
	collect:
		for len(batch) < m.config.BatchEvents && batchBytes < m.config.BatchBytes {
			select {
			case item, open := <-m.queue:
				if !open {
					stopTimer(timer)
					m.sendAndRelease(batch)
					return
				}
				batch = append(batch, item)
				batchBytes += int(item.reservedBytes)
			case <-timer.C:
				break collect
			}
		}
		stopTimer(timer)
		m.sendAndRelease(batch)
		batch = batch[:0]
		batchBytes = 0
	}
}

func stopTimer(timer *time.Timer) {
	if timer == nil || timer.Stop() {
		return
	}
	select {
	case <-timer.C:
	default:
	}
}

func (m *Manager) sendAndRelease(batch []queuedEvent) {
	var batchBytes int64
	for _, item := range batch {
		batchBytes += item.reservedBytes
	}
	m.workerInFlightBatches.Add(1)
	m.workerInFlightBytes.Add(batchBytes)
	defer func() {
		m.workerInFlightBatches.Add(-1)
		m.workerInFlightBytes.Add(-batchBytes)
		m.release(batch)
		clearQueuedEvents(batch)
		_ = recover()
	}()
	m.send(batch)
}

func clearQueuedEvents(batch []queuedEvent) {
	for index := range batch {
		batch[index] = queuedEvent{}
	}
}

func (m *Manager) release(batch []queuedEvent) {
	var released int64
	for _, item := range batch {
		released += item.reservedBytes
	}
	m.mu.Lock()
	m.queuedBytes -= released
	m.mu.Unlock()
}

func (m *Manager) send(batch []queuedEvent) {
	if len(batch) == 0 {
		return
	}
	m.transportBatches.Add(1)

	var encoded bytes.Buffer
	var writer io.Writer = &encoded
	var closer io.Closer
	closerClosed := false
	defer func() {
		if closer != nil && !closerClosed {
			_ = closer.Close()
		}
	}()
	contentEncoding := ""
	switch m.config.Compression {
	case "gzip":
		compressor := gzip.NewWriter(&encoded)
		writer = compressor
		closer = compressor
		contentEncoding = "gzip"
	case "zstd":
		compressor, err := zstd.NewWriter(&encoded, zstd.WithEncoderConcurrency(1))
		if err != nil {
			m.transportEncode.Add(1)
			return
		}
		writer = compressor
		closer = compressor
		contentEncoding = "zstd"
	}

	written := false
	gatewayRequestIDs := make([]string, 0, len(batch))
	for _, item := range batch {
		payload, err := common.Marshal(item.event)
		if err != nil || len(payload) > m.config.MaxEventBytes {
			m.transportEncode.Add(1)
			continue
		}
		if _, err := writer.Write(payload); err != nil {
			m.transportEncode.Add(1)
			return
		}
		if _, err := writer.Write([]byte{'\n'}); err != nil {
			m.transportEncode.Add(1)
			return
		}
		gatewayRequestIDs = append(gatewayRequestIDs, strings.TrimSpace(item.event.GatewayRequestID))
		written = true
	}
	if closer != nil {
		err := closer.Close()
		closerClosed = true
		if err != nil {
			m.transportEncode.Add(1)
			return
		}
	}
	if !written {
		return
	}

	batchID := common.NewRequestId()
	request, err := http.NewRequestWithContext(m.sendCtx, http.MethodPost, m.url.String(), bytes.NewReader(encoded.Bytes()))
	if err != nil {
		m.transportEncode.Add(1)
		return
	}
	request.Header.Set("Content-Type", "application/x-ndjson")
	request.Header.Set(auditBatchIDHeader, batchID)
	seenGatewayRequestIDs := make(map[string]struct{}, len(gatewayRequestIDs))
	diagnosticGatewayRequestIDs := make([]string, 0, len(gatewayRequestIDs))
	diagnosticHeaderBytes := 0
	for _, requestID := range gatewayRequestIDs {
		if requestID == "" || len(requestID) > maxGatewayRequestIDDiagnosticSize || strings.ContainsRune(requestID, ',') {
			continue
		}
		valid := true
		for _, char := range requestID {
			if char < 0x20 || char == 0x7f {
				valid = false
				break
			}
		}
		if !valid {
			continue
		}
		if _, exists := seenGatewayRequestIDs[requestID]; exists {
			continue
		}
		seenGatewayRequestIDs[requestID] = struct{}{}
		additionalBytes := len(requestID)
		if len(diagnosticGatewayRequestIDs) > 0 {
			additionalBytes++
		}
		if diagnosticHeaderBytes+additionalBytes <= maxGatewayRequestIDsHeaderBytes {
			diagnosticGatewayRequestIDs = append(diagnosticGatewayRequestIDs, requestID)
			diagnosticHeaderBytes += additionalBytes
		}
	}
	if len(diagnosticGatewayRequestIDs) > 0 {
		request.Header.Set(auditGatewayRequestIDsHeader, strings.Join(diagnosticGatewayRequestIDs, ","))
		request.Header.Set(auditGatewayRequestIDCountHeader, strconv.Itoa(len(seenGatewayRequestIDs)))
	}
	if contentEncoding != "" {
		request.Header.Set("Content-Encoding", contentEncoding)
	}
	if m.config.SourceID != "" {
		request.Header.Set("X-Token-Audit-Source-ID", m.config.SourceID)
	}
	if m.config.InstanceID != "" {
		request.Header.Set("X-Token-Audit-Instance-ID", m.config.InstanceID)
	}
	if m.config.AuthToken != "" {
		request.Header.Set("Authorization", "Bearer "+m.config.AuthToken)
	}
	response, err := m.client.Do(request)
	if err != nil {
		var networkErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &networkErr) && networkErr.Timeout()) {
			m.transportTimeout.Add(1)
		} else {
			m.transportNetwork.Add(1)
		}
		return
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)
	switch {
	case response.StatusCode >= 200 && response.StatusCode < 300:
		m.transport2xx.Add(1)
	case response.StatusCode >= 400 && response.StatusCode < 500:
		m.transport4xx.Add(1)
	case response.StatusCode >= 500:
		m.transport5xx.Add(1)
	}
}

func (m *Manager) ShutdownTimeout() time.Duration {
	if m == nil {
		return defaultShutdownTimeout
	}
	return m.config.ShutdownTimeout
}

func (m *Manager) closeIdleConnections() {
	if m != nil && m.client != nil {
		m.client.CloseIdleConnections()
	}
}

func (m *Manager) Close(ctx context.Context) error {
	if m == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		if m.queue != nil {
			close(m.queue)
		}
		m.mu.Unlock()
		go func() {
			m.wg.Wait()
			close(m.closeDone)
		}()
	})

	select {
	case <-m.closeDone:
		m.sendCancel()
		m.closeIdleConnections()
		return nil
	case <-ctx.Done():
		m.sendCancel()
		m.closeIdleConnections()
		return ctx.Err()
	}
}

// BeginCall installs pending capture before relay middleware can transform the
// logical client request. Submission requires later identity attachment.
func (m *Manager) BeginCall(c *gin.Context) *Call {
	if m == nil || c == nil || c.Request == nil || !m.Enabled() {
		return nil
	}
	if current := CurrentCall(c); current != nil {
		return current
	}
	reservation := m.newActiveReservation()
	if reservation == nil {
		return nil
	}

	now := time.Now().UTC()
	call := &Call{
		manager:     m,
		context:     c,
		reservation: reservation,
		event: Event{
			SchemaVersion:    "1",
			EventType:        "token_call",
			EventID:          common.NewRequestId(),
			CallID:           common.NewRequestId(),
			SourceID:         m.config.SourceID,
			InstanceID:       m.config.InstanceID,
			GatewayRequestID: gatewayRequestID(c),
			InstanceSequence: m.instanceSequence.Add(1),
			CallSequence:     1,
			StartedAt:        now,
			Request: Request{
				Method:  c.Request.Method,
				Path:    c.Request.URL.Path,
				Query:   safeQuery(c.Request.URL),
				Headers: safeRequestHeaders(c.Request.Header),
			},
			Client: Client{
				RemoteAddr: c.Request.RemoteAddr,
				UserAgent:  c.Request.UserAgent(),
			},
		},
	}
	call.callSequence.Store(1)
	body := c.Request.Body
	knownEmpty := body == nil || body == http.NoBody
	if body == nil {
		body = http.NoBody
	}
	call.requestCapture = newBodyCapture(reservation, m.config.MaxBodyBytes, knownEmpty, c.Request.ContentLength)
	call.requestBody = &captureReadCloser{ReadCloser: body, capture: call.requestCapture}
	c.Request.Body = call.requestBody
	call.responseCapture = newBodyCapture(reservation, m.config.MaxBodyBytes, false, 0)
	call.responseWriter = &captureResponseWriter{ResponseWriter: c.Writer, capture: call.responseCapture}
	c.Writer = call.responseWriter
	setCurrentCall(c, call)
	return call
}

// AttachCallIdentity activates a pending call after successful authentication.
// If no outer boundary exists, it creates a late fail-open fallback capture.
func (m *Manager) AttachCallIdentity(c *gin.Context, metadata CallMetadata) *Call {
	if m == nil || c == nil || !m.Enabled() {
		return nil
	}
	call := CurrentCall(c)
	if call == nil {
		call = m.BeginCall(c)
	}
	if call == nil {
		return nil
	}
	call.attachIdentity(metadata)
	setCurrentCall(c, call)
	return call
}

func (m *Manager) StartCall(c *gin.Context, metadata CallMetadata) *Call {
	call := m.BeginCall(c)
	if call == nil {
		return nil
	}
	call.attachIdentity(metadata)
	return call
}

func setCurrentCall(c *gin.Context, call *Call) {
	if c == nil || call == nil {
		return
	}
	c.Set(contextKeyCall, call)
	c.Set(ContextKeyCallID, call.ID())
	if c.Request != nil {
		ctx := context.WithValue(c.Request.Context(), callContextKey{}, call)
		c.Request = c.Request.WithContext(ctx)
	}
}

func CurrentCall(c *gin.Context) *Call {
	if c == nil {
		return nil
	}
	if value, exists := c.Get(contextKeyCall); exists {
		if call, ok := value.(*Call); ok {
			return call
		}
	}
	if c.Request == nil {
		return nil
	}
	call, _ := c.Request.Context().Value(callContextKey{}).(*Call)
	if call != nil {
		c.Set(contextKeyCall, call)
		c.Set(ContextKeyCallID, call.ID())
	}
	return call
}

type Call struct {
	manager         *Manager
	context         *gin.Context
	reservation     *activeReservation
	event           Event
	requestBody     *captureReadCloser
	requestCapture  *bodyCapture
	responseWriter  *captureResponseWriter
	responseCapture *bodyCapture
	once            sync.Once

	identityMu       sync.RWMutex
	authenticated    bool
	callSequence     atomic.Uint64
	exchangeSequence atomic.Uint64
}

func (c *Call) attachIdentity(metadata CallMetadata) {
	if c == nil {
		return
	}
	c.identityMu.Lock()
	c.event.Identity = Identity{UserID: metadata.UserID, TokenID: metadata.TokenID, TokenName: metadata.TokenName, Group: metadata.Group}
	c.authenticated = true
	c.identityMu.Unlock()
}

func (c *Call) identity() (Identity, bool) {
	if c == nil {
		return Identity{}, false
	}
	c.identityMu.RLock()
	defer c.identityMu.RUnlock()
	return c.event.Identity, c.authenticated
}

func (c *Call) nextCallSequence() uint64 { return c.callSequence.Add(1) }

func (c *Call) ID() string {
	if c == nil {
		return ""
	}
	return c.event.CallID
}

func (c *Call) MarkResponseIncomplete() {
	if c == nil || c.responseCapture == nil {
		return
	}
	c.responseCapture.markIncomplete()
}

func (c *Call) Finish() {
	if c == nil {
		return
	}
	c.once.Do(func() {
		identity, authenticated := c.identity()
		if !authenticated || c.context == nil {
			c.reservation.release()
			return
		}
		c.event.Identity = identity
		c.event.FinishedAt = time.Now().UTC()
		c.event.CapturedAtUnixNano = c.event.FinishedAt.UnixNano()
		c.event.Request.Body, c.event.Request.Payload, c.event.Request.BodyTruncated = c.requestCapture.snapshot(false)
		c.event.Request.BodyEncoding = bodyEncoding(c.event.Request.Body)
		c.responseCapture.markComplete()
		c.event.Response.Status = c.responseWriter.Status()
		c.event.Response.Headers = safeResponseHeaders(c.responseWriter.Header())
		c.event.Response.Body, c.event.Response.Payload, c.event.Response.BodyTruncated = c.responseCapture.snapshot(false)
		c.event.Response.BodyEncoding = bodyEncoding(c.event.Response.Body)
		c.manager.submitReserved(&c.event, c.reservation)
	})
}

func (m *Manager) StartUpstreamExchange(c *gin.Context, request *http.Request, metadata UpstreamMetadata) *Exchange {
	exchange := m.startUpstreamExchange(c, request, metadata)
	if exchange == nil {
		return nil
	}
	knownEmpty := request.Body == nil || request.Body == http.NoBody
	exchange.requestCapture = newBodyCapture(exchange.reservation, m.config.MaxBodyBytes, knownEmpty, request.ContentLength)
	if request.Body != nil {
		exchange.requestBody = &captureReadCloser{ReadCloser: request.Body, capture: exchange.requestCapture}
		request.Body = exchange.requestBody
	}
	return exchange
}

func (m *Manager) startUpstreamExchange(c *gin.Context, request *http.Request, metadata UpstreamMetadata) *Exchange {
	if m == nil || c == nil || request == nil || request.URL == nil || !m.Enabled() {
		return nil
	}
	call := CurrentCall(c)
	if call == nil {
		return nil
	}
	identity, authenticated := call.identity()
	if !authenticated {
		return nil
	}
	reservation := m.newActiveReservation()
	if reservation == nil {
		return nil
	}
	now := time.Now().UTC()
	return &Exchange{
		manager:     m,
		reservation: reservation,
		event: Event{
			SchemaVersion:    "1",
			EventType:        "upstream_exchange",
			EventID:          common.NewRequestId(),
			CallID:           call.ID(),
			ExchangeID:       common.NewRequestId(),
			SourceID:         m.config.SourceID,
			InstanceID:       m.config.InstanceID,
			GatewayRequestID: gatewayRequestID(c),
			InstanceSequence: m.instanceSequence.Add(1),
			CallSequence:     call.nextCallSequence(),
			ExchangeSequence: call.exchangeSequence.Add(1),
			StartedAt:        now,
			Identity:         identity,
			Request: Request{
				Method:  request.Method,
				Path:    request.URL.Path,
				Query:   safeQuery(request.URL),
				Headers: safeRequestHeaders(request.Header),
			},
			Upstream: &Upstream{
				Provider:    metadata.Provider,
				ChannelID:   metadata.ChannelID,
				ChannelType: metadata.ChannelType,
				ChannelName: metadata.ChannelName,
				Target:      safeTarget(request.URL),
			},
		},
	}
}

type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// DoRequestWithClient captures exactly one upstream HTTP exchange and never retries.
func DoRequestWithClient(c *gin.Context, client HTTPDoer, request *http.Request, metadata UpstreamMetadata) (*http.Response, error) {
	if client == nil {
		return nil, errors.New("nil HTTP client")
	}
	var exchange *Exchange
	if manager := DefaultManager(); manager != nil {
		exchange = manager.StartUpstreamExchange(c, request, metadata)
	}
	response, err := client.Do(request)
	if err != nil || response == nil {
		if exchange != nil {
			exchange.FinishError()
		}
		return response, err
	}
	if exchange != nil {
		exchange.AttachResponse(response)
	}
	return response, nil
}

func (e *Exchange) AttachResponse(response *http.Response) {
	if e == nil || response == nil {
		return
	}
	e.event.Response.Status = response.StatusCode
	e.event.Response.Headers = safeResponseHeaders(response.Header)
	knownEmpty := response.Body == nil || response.Body == http.NoBody
	e.responseCapture = newBodyCapture(e.reservation, e.manager.config.MaxBodyBytes, knownEmpty, response.ContentLength)
	if response.Body == nil {
		e.finish()
		return
	}
	body := &captureReadCloser{ReadCloser: response.Body, capture: e.responseCapture, finish: e.finish}
	e.responseBody = body
	response.Body = body
	if knownEmpty {
		e.finish()
	}
}

func (e *Exchange) FinishError() {
	if e == nil {
		return
	}
	e.event.Error = "upstream request failed"
	e.finish()
}

type Exchange struct {
	manager         *Manager
	reservation     *activeReservation
	event           Event
	requestBody     *captureReadCloser
	requestCapture  *bodyCapture
	responseBody    *captureReadCloser
	responseCapture *bodyCapture
	once            sync.Once
}

func (e *Exchange) finish() {
	if e == nil {
		return
	}
	e.once.Do(func() {
		e.event.FinishedAt = time.Now().UTC()
		e.event.CapturedAtUnixNano = e.event.FinishedAt.UnixNano()
		if e.requestCapture != nil {
			e.event.Request.Body, e.event.Request.Payload, e.event.Request.BodyTruncated = e.requestCapture.snapshot(false)
			e.event.Request.BodyEncoding = bodyEncoding(e.event.Request.Body)
		}
		if e.responseCapture != nil {
			e.event.Response.Body, e.event.Response.Payload, e.event.Response.BodyTruncated = e.responseCapture.snapshot(false)
			e.event.Response.BodyEncoding = bodyEncoding(e.event.Response.Body)
		}
		e.manager.submitReserved(&e.event, e.reservation)
	})
}

type bodyCapture struct {
	mu          sync.Mutex
	reservation *activeReservation
	maxBytes    int
	body        []byte
	hasher      hash.Hash
	observed    int64
	truncated   bool
	incomplete  bool
	complete    bool
}

func newBodyCapture(reservation *activeReservation, maxBytes int, complete bool, expectedBytes int64) *bodyCapture {
	capture := &bodyCapture{reservation: reservation, maxBytes: maxBytes, hasher: sha256.New(), complete: complete}
	if capture.complete {
		return capture
	}
	if initialCapacity := bodyCapacityHint(expectedBytes, maxBytes); initialCapacity > 0 {
		if reserved := reservation.reserveUpTo(initialCapacity); reserved > 0 {
			capture.body = make([]byte, 0, reserved)
		}
	}
	return capture
}

func bodyCapacityHint(expectedBytes int64, maxBytes int) int {
	if maxBytes <= 0 || expectedBytes <= 0 {
		return 0
	}
	if expectedBytes > int64(maxInitialBodyCapacity) {
		expectedBytes = int64(maxInitialBodyCapacity)
	}
	if expectedBytes > int64(maxBytes) {
		expectedBytes = int64(maxBytes)
	}
	return int(expectedBytes)
}

func nextBodyCapacity(currentCapacity, minimumCapacity, maxBytes int) int {
	targetCapacity := currentCapacity * 2
	if currentCapacity >= largeBodyGrowthThreshold {
		targetCapacity = currentCapacity + currentCapacity/4
	}
	if targetCapacity < minimumCapacity {
		targetCapacity = minimumCapacity
	}
	if targetCapacity > maxBytes {
		targetCapacity = maxBytes
	}
	return targetCapacity
}

func (b *bodyCapture) observe(data []byte) {
	if b == nil || len(data) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	_, _ = b.hasher.Write(data)
	b.observed += int64(len(data))

	wanted := len(data)
	if remaining := b.maxBytes - len(b.body); wanted > remaining {
		wanted = remaining
		b.truncated = true
	}
	if wanted <= 0 {
		b.truncated = true
		return
	}

	available := cap(b.body) - len(b.body)
	if available < wanted {
		targetCapacity := nextBodyCapacity(cap(b.body), len(b.body)+wanted, b.maxBytes)
		reserved := b.reservation.reserveUpTo(targetCapacity - cap(b.body))
		if reserved > 0 {
			grown := make([]byte, len(b.body), cap(b.body)+reserved)
			copy(grown, b.body)
			b.body = grown
		}
	}

	captured := min(wanted, cap(b.body)-len(b.body))
	if captured > 0 {
		b.body = append(b.body, data[:captured]...)
	}
	if captured < len(data) {
		b.truncated = true
	}
}

func (b *bodyCapture) markIncomplete() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.incomplete = true
	b.mu.Unlock()
}

func (b *bodyCapture) markComplete() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if !b.incomplete {
		b.complete = true
	}
	b.mu.Unlock()
}

func (b *bodyCapture) snapshot(markComplete bool) ([]byte, PayloadDescriptor, bool) {
	if b == nil {
		return nil, PayloadDescriptor{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if markComplete {
		b.complete = true
	}
	capturedSize := int64(len(b.body))
	complete := b.complete && !b.incomplete && !b.truncated && capturedSize == b.observed
	descriptor := PayloadDescriptor{ObservedSize: b.observed, CapturedSize: capturedSize, Complete: complete}
	if complete {
		digest := hex.EncodeToString(b.hasher.Sum(nil))
		descriptor.ID = "sha256:" + digest
		descriptor.HashAlgorithm = "sha256"
		descriptor.Hash = digest
	}
	return b.body, descriptor, b.truncated
}

type captureReadCloser struct {
	io.ReadCloser
	capture *bodyCapture
	finish  func()
}

func (r *captureReadCloser) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if n > 0 {
		r.capture.observe(p[:n])
	}
	if err == io.EOF {
		r.capture.markComplete()
		if r.finish != nil {
			r.finish()
		}
	}
	return n, err
}

func (r *captureReadCloser) Close() error {
	err := r.ReadCloser.Close()
	if r.finish != nil {
		r.finish()
	}
	return err
}

type captureResponseWriter struct {
	gin.ResponseWriter
	capture *bodyCapture
}

func (w *captureResponseWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	if n > 0 {
		w.capture.observe(data[:n])
	}
	if err != nil || n != len(data) {
		w.capture.markIncomplete()
	}
	return n, err
}

func (w *captureResponseWriter) WriteString(value string) (int, error) {
	n, err := w.ResponseWriter.WriteString(value)
	if n > 0 {
		w.capture.observe([]byte(value[:n]))
	}
	if err != nil || n != len(value) {
		w.capture.markIncomplete()
	}
	return n, err
}

func (w *captureResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func bodyEncoding(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	return "base64"
}

func safeTarget(target *url.URL) string {
	if target == nil {
		return ""
	}
	return target.Scheme + "://" + target.Host + target.EscapedPath()
}

var excludedQueryParameters = map[string]struct{}{
	"access-key": {}, "access_key": {}, "access-token": {}, "access_token": {},
	"api-key": {}, "api_key": {}, "apikey": {}, "authorization": {},
	"credential": {}, "key": {}, "secret": {}, "secret-key": {}, "secret_key": {},
	"security-token": {}, "security_token": {}, "session-token": {}, "session_token": {},
	"signature": {}, "token": {},
	"x-amz-credential": {}, "x-amz-security-token": {}, "x-amz-signature": {},
	"x-goog-api-key": {}, "x-goog-credential": {}, "x-goog-signature": {},
}

func safeQuery(target *url.URL) string {
	if target == nil || target.RawQuery == "" {
		return ""
	}
	segments := strings.Split(target.RawQuery, "&")
	kept := make([]string, 0, len(segments))
	for _, segment := range segments {
		rawKey, _, _ := strings.Cut(segment, "=")
		key, err := url.QueryUnescape(rawKey)
		if err != nil {
			key = rawKey
		}
		if _, excluded := excludedQueryParameters[strings.ToLower(key)]; excluded {
			continue
		}
		kept = append(kept, segment)
	}
	return strings.Join(kept, "&")
}

var excludedRequestHeaders = map[string]struct{}{
	"Access-Token": {}, "Api-Key": {}, "Authentication": {}, "Authorization": {},
	"Cookie": {}, "Mj-Api-Secret": {}, "Proxy-Authorization": {},
	"Sec-Websocket-Protocol": {}, "X-Access-Token": {}, "X-Amz-Credential": {},
	"X-Amz-Security-Token": {}, "X-Amz-Signature": {}, "X-Api-Key": {},
	"X-Auth-Token": {}, "X-Goog-Api-Key": {},
}

var excludedResponseHeaders = map[string]struct{}{
	"Authentication-Info": {}, "Proxy-Authenticate": {}, "Proxy-Authentication-Info": {},
	"Set-Cookie": {}, "Www-Authenticate": {},
}

func safeRequestHeaders(headers http.Header) map[string][]string {
	return safeHeaders(headers, excludedRequestHeaders)
}

func safeResponseHeaders(headers http.Header) map[string][]string {
	return safeHeaders(headers, excludedResponseHeaders)
}

func safeHeaders(headers http.Header, excluded map[string]struct{}) map[string][]string {
	result := make(map[string][]string, len(headers))
	for name, values := range headers {
		canonicalName := http.CanonicalHeaderKey(name)
		if _, skip := excluded[canonicalName]; skip {
			continue
		}
		result[canonicalName] = append([]string(nil), values...)
	}
	return result
}

var _ io.ReadCloser = (*captureReadCloser)(nil)
var _ gin.ResponseWriter = (*captureResponseWriter)(nil)
