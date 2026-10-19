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

	"github.com/QuantumNous/new-api/common"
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
	limit            int
	mu               sync.Mutex
	preview          []byte
	structuredBody   []byte
	structuredTooBig bool
	total            int64
	expected         int64
	complete         bool
	once             sync.Once
	finish           func(preview, structuredBody []byte, total int64, complete, structuredComplete bool, readErr error)
}

// TaskUpstreamCall 为需要自定义传输的任务适配器记录明文协议阶段。
// 典型场景是线上发送密文，但排障日志必须保留加密前请求和解密后响应。
type TaskUpstreamCall struct {
	enabled     bool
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
	if c == nil || c.Request == nil || (!relayconstant.IsOfficialVideoTaskCollectionPath(c.Request.URL.Path) && !relayconstant.IsMiniMaxVideoTaskCollectionPath(c.Request.URL.Path)) {
		return TaskUpstreamCall{}
	}
	stage = strings.TrimSpace(stage)
	attemptKey := videoUpstreamAttemptContextKey + "_" + stage
	attempt := c.GetInt(attemptKey) + 1
	c.Set(attemptKey, attempt)
	call := TaskUpstreamCall{
		enabled:   true,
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
	logger.LogInfo(c, fmt.Sprintf(
		"video_upstream_request stage=%q attempt=%d channel_id=%d channel_name=%q provider=%q method=%q target=%q body=%s",
		call.stage, call.attempt, call.channelID, call.channelName, call.provider, call.method, call.target,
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
		"video_upstream_response stage=%q attempt=%d duration_ms=%d channel_id=%d channel_name=%q provider=%q method=%q target=%q status_code=%d body=%s",
		call.stage, call.attempt, time.Since(call.startedAt).Milliseconds(), call.channelID, call.channelName, call.provider,
		call.method, call.target, statusCode, logger.FormatPayloadForLog(videoUpstreamBodyPreview(body, int64(len(body)), true)),
	)
	if requestErr != nil {
		message += fmt.Sprintf(" error=%q", requestErr.Error())
	}
	if statusCode >= http.StatusBadRequest || requestErr != nil {
		logger.LogWarn(c, message)
		return
	}
	logger.LogInfo(c, message)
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
	if n > 0 && !b.structuredTooBig {
		remaining := common.StructuredJSONLogInputLimit - len(b.structuredBody)
		if n > remaining {
			b.structuredBody = append(b.structuredBody, data[:remaining]...)
			b.structuredTooBig = true
		} else {
			b.structuredBody = append(b.structuredBody, data[:n]...)
		}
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
		structuredBody := append([]byte(nil), b.structuredBody...)
		total := b.total
		complete := b.complete
		structuredComplete := complete && !b.structuredTooBig && int64(len(structuredBody)) == total &&
			(readErr == nil || errors.Is(readErr, io.EOF))
		b.mu.Unlock()
		if b.finish != nil {
			b.finish(preview, structuredBody, total, complete, structuredComplete, readErr)
		}
	})
}

func logVideoUpstreamRequest(c *gin.Context, info *relaycommon.RelayInfo, provider string, attempt int, target string, preview []byte, total int64, complete bool, readErr error, filterFlag *bool) {
	message := fmt.Sprintf(
		"video_upstream_request stage=%q attempt=%d channel_id=%d channel_name=%q provider=%q method=%q target=%q body=%s",
		"submit", attempt, info.ChannelId, c.GetString("channel_name"), provider,
		c.Request.Method, relaycommon.SanitizeURLForLog(target), logger.FormatPayloadForLog(videoUpstreamBodyPreview(preview, total, complete)),
	)
	if filterFlag != nil {
		message += fmt.Sprintf(" filter_flag=%t", *filterFlag)
	}
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		message += fmt.Sprintf(" read_error=%q", readErr.Error())
		logger.LogWarn(c, message)
		return
	}
	logger.LogInfo(c, message)
}

func logVideoUpstreamResponse(c *gin.Context, info *relaycommon.RelayInfo, provider string, attempt int, target string, startedAt time.Time, statusCode int, preview []byte, total int64, complete bool, readErr error) {
	message := fmt.Sprintf(
		"video_upstream_response stage=%q attempt=%d duration_ms=%d channel_id=%d channel_name=%q provider=%q method=%q target=%q status_code=%d body=%s",
		"submit", attempt, time.Since(startedAt).Milliseconds(), info.ChannelId, c.GetString("channel_name"), provider,
		c.Request.Method, relaycommon.SanitizeURLForLog(target), statusCode, logger.FormatPayloadForLog(videoUpstreamBodyPreview(preview, total, complete)),
	)
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		message += fmt.Sprintf(" read_error=%q", readErr.Error())
	}
	if statusCode >= http.StatusBadRequest || (readErr != nil && !errors.Is(readErr, io.EOF)) {
		logger.LogWarn(c, message)
		return
	}
	logger.LogInfo(c, message)
}

func videoUpstreamBodyPreview(preview []byte, total int64, complete bool) string {
	if complete && total == int64(len(preview)) && total > int64(videoUpstreamLogBodyLimit) {
		return string(common.TruncateJSONTextFieldsForLog(preview, videoUpstreamLogBodyLimit))
	}
	body := string(bytes.ToValidUTF8(preview, []byte("?")))
	if complete && total <= int64(videoUpstreamLogBodyLimit) {
		return body
	}
	if complete {
		return fmt.Sprintf("%s... [truncated, original_length=%d, limit=%d]", body, total, videoUpstreamLogBodyLimit)
	}
	return fmt.Sprintf("%s... [incomplete, captured_length=%d, limit=%d]", body, total, videoUpstreamLogBodyLimit)
}
