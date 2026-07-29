package channel

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	common2 "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
)

const (
	videoUpstreamLogBodyLimit      = 16 * 1024
	videoUpstreamAttemptContextKey = "video_upstream_attempt"
)

type videoUpstreamCapturedBody struct {
	io.ReadCloser
	limit    int
	mu       sync.Mutex
	preview  []byte
	total    int64
	expected int64
	complete bool
	once     sync.Once
	finish   func(preview []byte, total int64, complete bool, readErr error)
}

// TaskUpstreamCall 为需要自定义传输的任务适配器记录明文协议阶段。
// 典型场景是线上发送密文，但排障日志必须保留加密前请求和解密后响应。
type TaskUpstreamCall struct {
	enabled     bool
	requestID   string
	stage       string
	attempt     int
	method      string
	target      string
	channelID   int
	channelName string
	provider    string
	startedAt   time.Time
}

// BeginTaskUpstreamCall 开始一段自定义任务上游调用日志。
// 调用方不得把认证查询参数或密钥放入 target/body。
func BeginTaskUpstreamCall(c *gin.Context, info *relaycommon.RelayInfo, provider, stage, method, target string, body []byte) TaskUpstreamCall {
	if c == nil || c.Request == nil || !relayconstant.IsOfficialVideoTaskCollectionPath(c.Request.URL.Path) {
		return TaskUpstreamCall{}
	}
	stage = strings.TrimSpace(stage)
	attemptKey := videoUpstreamAttemptContextKey + "_" + stage
	attempt := c.GetInt(attemptKey) + 1
	c.Set(attemptKey, attempt)
	call := TaskUpstreamCall{
		enabled:   true,
		requestID: c.GetString(common2.RequestIdKey),
		stage:     stage,
		attempt:   attempt,
		method:    method,
		target:    relaycommon.SanitizeURLForLog(target),
		provider:  provider,
		startedAt: time.Now(),
	}
	if info != nil {
		call.channelID = info.ChannelId
	}
	call.channelName = c.GetString("channel_name")
	logger.LogInfo(c.Request.Context(), fmt.Sprintf(
		"video_upstream_request request_id=%q stage=%q attempt=%d method=%q target=%q channel_id=%d channel_name=%q provider=%q body=%s",
		call.requestID, call.stage, call.attempt, call.method, call.target, call.channelID, call.channelName, call.provider,
		logger.FormatPayloadForLog(videoUpstreamBodyPreview(body, int64(len(body)), true)),
	))
	return call
}

// Finish 完成自定义任务上游日志；body 必须是解密并规范化后的响应。
func (call TaskUpstreamCall) Finish(c *gin.Context, statusCode int, body []byte, requestErr error) {
	if !call.enabled || c == nil || c.Request == nil {
		return
	}
	message := fmt.Sprintf(
		"video_upstream_response request_id=%q stage=%q attempt=%d method=%q target=%q status_code=%d duration_ms=%d channel_id=%d channel_name=%q provider=%q body=%s",
		call.requestID, call.stage, call.attempt, call.method, call.target, statusCode, time.Since(call.startedAt).Milliseconds(),
		call.channelID, call.channelName, call.provider, logger.FormatPayloadForLog(videoUpstreamBodyPreview(body, int64(len(body)), true)),
	)
	if requestErr != nil {
		message += fmt.Sprintf(" error=%q", requestErr.Error())
	}
	if statusCode >= http.StatusBadRequest || requestErr != nil {
		logger.LogWarn(c.Request.Context(), message)
		return
	}
	logger.LogInfo(c.Request.Context(), message)
}

func (b *videoUpstreamCapturedBody) Read(data []byte) (int, error) {
	n, err := b.ReadCloser.Read(data)
	b.mu.Lock()
	b.total += int64(n)
	if n > 0 && len(b.preview) < b.limit {
		remaining := b.limit - len(b.preview)
		if n < remaining {
			remaining = n
		}
		b.preview = append(b.preview, data[:remaining]...)
	}
	if b.expected > 0 && b.total >= b.expected {
		b.complete = true
	}
	if errors.Is(err, io.EOF) {
		b.complete = true
	}
	shouldFinish := b.complete || err != nil
	b.mu.Unlock()

	if shouldFinish {
		b.finishOnce(err)
	}
	return n, err
}

func (b *videoUpstreamCapturedBody) Close() error {
	err := b.ReadCloser.Close()
	b.mu.Lock()
	if b.expected > 0 && b.total >= b.expected {
		b.complete = true
	}
	b.mu.Unlock()
	b.finishOnce(err)
	return err
}

func (b *videoUpstreamCapturedBody) finishOnce(readErr error) {
	b.once.Do(func() {
		b.mu.Lock()
		preview := append([]byte(nil), b.preview...)
		total := b.total
		complete := b.complete
		b.mu.Unlock()
		if b.finish != nil {
			b.finish(preview, total, complete, readErr)
		}
	})
}

func logVideoUpstreamRequest(c *gin.Context, info *relaycommon.RelayInfo, provider string, attempt int, target string, preview []byte, total int64, complete bool, readErr error) {
	message := fmt.Sprintf(
		"video_upstream_request request_id=%q stage=%q attempt=%d method=%q target=%q channel_id=%d channel_name=%q provider=%q body=%s",
		c.GetString(common2.RequestIdKey), "submit", attempt, c.Request.Method, relaycommon.SanitizeURLForLog(target), info.ChannelId,
		c.GetString("channel_name"), provider, logger.FormatPayloadForLog(videoUpstreamBodyPreview(preview, total, complete)),
	)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		message += fmt.Sprintf(" read_error=%q", readErr.Error())
		logger.LogWarn(c.Request.Context(), message)
		return
	}
	logger.LogInfo(c.Request.Context(), message)
}

func logVideoUpstreamResponse(c *gin.Context, info *relaycommon.RelayInfo, provider string, attempt int, target string, startedAt time.Time, statusCode int, preview []byte, total int64, complete bool, readErr error) {
	message := fmt.Sprintf(
		"video_upstream_response request_id=%q stage=%q attempt=%d method=%q target=%q status_code=%d duration_ms=%d channel_id=%d channel_name=%q provider=%q body=%s",
		c.GetString(common2.RequestIdKey), "submit", attempt, c.Request.Method, relaycommon.SanitizeURLForLog(target), statusCode, time.Since(startedAt).Milliseconds(), info.ChannelId,
		c.GetString("channel_name"), provider, logger.FormatPayloadForLog(videoUpstreamBodyPreview(preview, total, complete)),
	)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		message += fmt.Sprintf(" read_error=%q", readErr.Error())
	}
	if statusCode >= http.StatusBadRequest || (readErr != nil && !errors.Is(readErr, io.EOF)) {
		logger.LogWarn(c.Request.Context(), message)
		return
	}
	logger.LogInfo(c.Request.Context(), message)
}

func videoUpstreamBodyPreview(preview []byte, total int64, complete bool) string {
	body := string(bytes.ToValidUTF8(preview, []byte("?")))
	if complete && total <= int64(videoUpstreamLogBodyLimit) {
		return body
	}
	if complete {
		return fmt.Sprintf("%s... [truncated, original_length=%d, limit=%d]", body, total, videoUpstreamLogBodyLimit)
	}
	return fmt.Sprintf("%s... [incomplete, captured_length=%d, limit=%d]", body, total, videoUpstreamLogBodyLimit)
}
