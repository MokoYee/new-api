package service

import (
	"crypto/tls"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"sync"
	"time"
)

// videoMaterialHTTPTrace 随单次上游尝试记录网络阶段，不保存请求头、签名和素材内容。
// WARNING: 回调可能并发执行，甚至晚于请求返回；所有诊断字段都必须通过同一把锁读写。
type videoMaterialHTTPTrace struct {
	mu                  sync.Mutex
	startedAt           time.Time
	acquireStartedAt    time.Time
	connAcquisitions    int
	connReused          bool
	connWasIdle         bool
	connIdleMS          int64
	connWaitMS          int64
	remoteAddr          string
	tlsALPN             string
	dnsDoneMS           int64
	connectDoneMS       int64
	tlsDoneMS           int64
	wroteHeaders        bool
	writeAttempts       int
	wroteRequest        bool
	writeFailed         bool
	firstResponseByteMS int64
	deadlineRemainingMS int64
}

// traceRequest 将诊断结果追加到既有响应日志，沿用同一个请求 ID、阶段和尝试序号。
// 仅观察连接事件，不调整连接池、截止时间或重试策略，也不据此判断上游是否已完成写入。
func (call *unifiedVideoMaterialUpstreamCall) traceRequest(req *http.Request) *http.Request {
	if !call.enabled {
		return req
	}
	trace := &videoMaterialHTTPTrace{
		startedAt: time.Now(), connWaitMS: -1, dnsDoneMS: -1, connectDoneMS: -1,
		tlsDoneMS: -1, firstResponseByteMS: -1, deadlineRemainingMS: -1,
	}
	if deadline, ok := req.Context().Deadline(); ok {
		trace.deadlineRemainingMS = max(0, time.Until(deadline).Milliseconds())
	}
	call.httpTrace = trace
	hooks := &httptrace.ClientTrace{
		GetConn: func(string) {
			trace.mu.Lock()
			trace.acquireStartedAt = time.Now()
			trace.mu.Unlock()
		},
		GotConn: func(info httptrace.GotConnInfo) {
			trace.mu.Lock()
			defer trace.mu.Unlock()
			trace.connAcquisitions++
			trace.connReused, trace.connWasIdle = info.Reused, info.WasIdle
			trace.connIdleMS = info.IdleTime.Milliseconds()
			if !trace.acquireStartedAt.IsZero() {
				trace.connWaitMS = time.Since(trace.acquireStartedAt).Milliseconds()
			}
			if info.Conn != nil {
				trace.remoteAddr = info.Conn.RemoteAddr().String()
				if conn, ok := info.Conn.(*tls.Conn); ok {
					trace.tlsALPN = conn.ConnectionState().NegotiatedProtocol
				}
			}
		},
		DNSDone: func(httptrace.DNSDoneInfo) {
			trace.mu.Lock()
			trace.dnsDoneMS = time.Since(trace.startedAt).Milliseconds()
			trace.mu.Unlock()
		},
		ConnectDone: func(_, _ string, _ error) {
			trace.mu.Lock()
			trace.connectDoneMS = time.Since(trace.startedAt).Milliseconds()
			trace.mu.Unlock()
		},
		TLSHandshakeDone: func(state tls.ConnectionState, _ error) {
			trace.mu.Lock()
			trace.tlsDoneMS = time.Since(trace.startedAt).Milliseconds()
			trace.tlsALPN = state.NegotiatedProtocol
			trace.mu.Unlock()
		},
		WroteHeaders: func() {
			trace.mu.Lock()
			trace.wroteHeaders = true
			trace.mu.Unlock()
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			trace.mu.Lock()
			trace.writeAttempts++
			trace.wroteRequest, trace.writeFailed = info.Err == nil, info.Err != nil
			trace.mu.Unlock()
		},
		GotFirstResponseByte: func() {
			trace.mu.Lock()
			trace.firstResponseByteMS = time.Since(trace.startedAt).Milliseconds()
			trace.mu.Unlock()
		},
	}
	return req.WithContext(httptrace.WithClientTrace(req.Context(), hooks))
}

// logFields 的阶段时间均为距本次尝试开始的毫秒数，-1 表示没有观察到该事件。
func (trace *videoMaterialHTTPTrace) logFields() string {
	trace.mu.Lock()
	defer trace.mu.Unlock()
	return fmt.Sprintf(
		" conn_acquisitions=%d conn_reused=%t conn_was_idle=%t conn_idle_ms=%d conn_wait_ms=%d remote_addr=%q tls_alpn=%q dns_done_ms=%d connect_done_ms=%d tls_done_ms=%d wrote_headers=%t write_attempts=%d wrote_request=%t write_failed=%t first_response_byte_ms=%d deadline_remaining_ms=%d",
		trace.connAcquisitions, trace.connReused, trace.connWasIdle, trace.connIdleMS, trace.connWaitMS,
		trace.remoteAddr, trace.tlsALPN, trace.dnsDoneMS, trace.connectDoneMS, trace.tlsDoneMS,
		trace.wroteHeaders, trace.writeAttempts, trace.wroteRequest, trace.writeFailed,
		trace.firstResponseByteMS, trace.deadlineRemainingMS,
	)
}
