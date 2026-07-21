package channel

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	common2 "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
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
