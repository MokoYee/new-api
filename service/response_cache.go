package service

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
)

const (
	responseCacheCaptureContextKey = "response_cache_capture"
	responseCacheHitContextKey     = "response_cache_hit"
)

type responseCacheEntry struct {
	StatusCode        int               `json:"status_code"`
	ContentType       string            `json:"content_type"`
	Body              []byte            `json:"body"`
	Usage             dto.Usage         `json:"usage"`
	ChannelId         int               `json:"channel_id"`
	ChannelType       int               `json:"channel_type"`
	ApiType           int               `json:"api_type"`
	UpstreamModelName string            `json:"upstream_model_name"`
	FinalFormat       types.RelayFormat `json:"final_format"`
	IsStream          bool              `json:"is_stream"`
	CreatedAt         int64             `json:"created_at"`
}

type ResponseCacheCapture struct {
	rule     operation_setting.ResponseCacheRule
	key      string
	body     bytes.Buffer
	usage    *dto.Usage
	overflow bool
	status   int
	writer   *responseCacheWriter
}

type responseCacheWriter struct {
	gin.ResponseWriter
	capture *ResponseCacheCapture
}

type ResponseCacheStats struct {
	Enabled      bool             `json:"enabled"`
	RedisEnabled bool             `json:"redis_enabled"`
	Hits         int64            `json:"hits"`
	Misses       int64            `json:"misses"`
	Writes       int64            `json:"writes"`
	Errors       int64            `json:"errors"`
	Skips        map[string]int64 `json:"skips"`
}

var responseCacheHits atomic.Int64
var responseCacheMisses atomic.Int64
var responseCacheWrites atomic.Int64
var responseCacheErrors atomic.Int64
var responseCacheSkipOverflow atomic.Int64
var responseCacheSkipMissingUsage atomic.Int64
var responseCacheSkipEmptyBody atomic.Int64
var responseCacheSkipBadStatus atomic.Int64
var responseCacheSkipUnsupportedContent atomic.Int64

func (w *responseCacheWriter) WriteHeader(code int) {
	if w.capture.status == 0 {
		w.capture.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *responseCacheWriter) Write(data []byte) (int, error) {
	if w.capture.status == 0 {
		w.capture.status = http.StatusOK
	}
	if !w.capture.overflow {
		maxSize := w.capture.rule.MaxResponseBytes
		if maxSize <= 0 || w.capture.body.Len()+len(data) > maxSize {
			w.capture.overflow = true
			w.capture.body.Reset()
		} else {
			_, _ = w.capture.body.Write(data)
		}
	}
	return w.ResponseWriter.Write(data)
}

func (w *responseCacheWriter) WriteString(data string) (int, error) {
	return w.Write([]byte(data))
}

func responseCacheAvailable() bool {
	setting := operation_setting.GetResponseCacheSetting()
	return setting != nil && setting.Enabled && common.RedisEnabled && common.RDB != nil
}

func ResponseCacheAvailable() bool {
	return responseCacheAvailable()
}

func isResponseCacheFormatSupported(format types.RelayFormat) bool {
	switch format {
	case types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses, types.RelayFormatClaude, types.RelayFormatGemini:
		return true
	default:
		return false
	}
}

func isSafeResponseCacheRequest(body []byte) bool {
	var payload map[string]any
	if err := common.Unmarshal(body, &payload); err != nil {
		return false
	}
	for _, key := range []string{"tools", "functions", "web_search_options", "audio", "modalities", "mcp_servers"} {
		value, ok := payload[key]
		if !ok || value == nil {
			continue
		}
		switch typed := value.(type) {
		case []any:
			if len(typed) > 0 {
				return false
			}
		case map[string]any:
			if len(typed) > 0 {
				return false
			}
		case string:
			if typed != "" {
				return false
			}
		default:
			return false
		}
	}
	return !containsNonCacheableContent(payload)
}

func containsNonCacheableContent(value any) bool {
	switch typed := value.(type) {
	case map[string]any:
		if contentType, ok := typed["type"].(string); ok {
			switch strings.ToLower(contentType) {
			case "image", "image_url", "input_image", "input_audio", "audio", "video", "file", "input_file", "computer_screenshot":
				return true
			}
		}
		for key, child := range typed {
			switch strings.ToLower(key) {
			case "image_url", "input_image", "input_audio", "file_id", "file_data", "inline_data", "inlinedata", "video_url":
				return true
			}
			if containsNonCacheableContent(child) {
				return true
			}
		}
	case []any:
		for _, child := range typed {
			if containsNonCacheableContent(child) {
				return true
			}
		}
	}
	return false
}

func BeginResponseCache(c *gin.Context, info *relaycommon.RelayInfo, format types.RelayFormat, body []byte) (*ResponseCacheCapture, bool, error) {
	if !responseCacheAvailable() || c == nil || info == nil || !isResponseCacheFormatSupported(format) || !isSafeResponseCacheRequest(body) {
		return nil, false, nil
	}
	rule, ok := MatchResponseCacheRule(ResponseCacheMatchInput{
		UserId:          info.UserId,
		TokenId:         info.TokenId,
		Group:           info.UsingGroup,
		Model:           info.OriginModelName,
		Path:            c.Request.URL.Path,
		Stream:          info.IsStream,
		RequestBytes:    len(body),
		EstimatedTokens: info.GetEstimatePromptTokens(),
	})
	if !ok {
		return nil, false, nil
	}
	key, err := BuildResponseCacheKey(rule, ResponseCacheKeyInput{
		UserId: info.UserId, TokenId: info.TokenId, Group: info.UsingGroup,
		Format: format, Path: c.Request.URL.RequestURI(), Model: info.OriginModelName,
		Stream: info.IsStream,
		SemanticHeaders: map[string]string{
			"anthropic-version": c.GetHeader("Anthropic-Version"),
			"anthropic-beta":    c.GetHeader("Anthropic-Beta"),
			"openai-beta":       c.GetHeader("OpenAI-Beta"),
		},
		Body: body,
	})
	if err != nil {
		responseCacheErrors.Add(1)
		return nil, false, err
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 500*time.Millisecond)
	defer cancel()
	raw, err := common.RDB.Get(ctx, key).Bytes()
	if err == nil {
		var entry responseCacheEntry
		if err := common.Unmarshal(raw, &entry); err != nil {
			responseCacheErrors.Add(1)
			responseCacheMisses.Add(1)
			_, _ = common.RDB.Unlink(ctx, key).Result()
			return beginResponseCacheCapture(c, rule, key), false, nil
		}
		if err := serveResponseCacheHit(c, info, entry); err != nil {
			responseCacheErrors.Add(1)
			if !c.Writer.Written() {
				responseCacheMisses.Add(1)
				_, _ = common.RDB.Unlink(ctx, key).Result()
				return beginResponseCacheCapture(c, rule, key), false, nil
			}
			return nil, true, err
		}
		responseCacheHits.Add(1)
		return nil, true, nil
	}
	if !errors.Is(err, redis.Nil) {
		responseCacheErrors.Add(1)
		return nil, false, err
	}
	responseCacheMisses.Add(1)
	return beginResponseCacheCapture(c, rule, key), false, nil
}

func beginResponseCacheCapture(c *gin.Context, rule operation_setting.ResponseCacheRule, key string) *ResponseCacheCapture {
	capture := &ResponseCacheCapture{rule: rule, key: key}
	capture.writer = &responseCacheWriter{ResponseWriter: c.Writer, capture: capture}
	c.Writer = capture.writer
	c.Set(responseCacheCaptureContextKey, capture)
	return capture
}

func CaptureResponseCacheUsage(c *gin.Context, usage *dto.Usage) {
	if c == nil || usage == nil {
		return
	}
	value, ok := c.Get(responseCacheCaptureContextKey)
	if !ok {
		return
	}
	capture, ok := value.(*ResponseCacheCapture)
	if !ok || capture == nil {
		return
	}
	copyUsage := *usage
	if usage.BillingUsage != nil {
		billingCopy := *usage.BillingUsage
		copyUsage.BillingUsage = &billingCopy
	}
	capture.usage = &copyUsage
}

func FinalizeResponseCache(c *gin.Context, info *relaycommon.RelayInfo, capture *ResponseCacheCapture) error {
	if capture == nil || c == nil || info == nil {
		return nil
	}
	if capture.writer != nil {
		c.Writer = capture.writer.ResponseWriter
	}
	contentType := c.Writer.Header().Get("Content-Type")
	if capture.overflow {
		responseCacheSkipOverflow.Add(1)
		return nil
	}
	if capture.usage == nil {
		responseCacheSkipMissingUsage.Add(1)
		return nil
	}
	if capture.body.Len() == 0 {
		responseCacheSkipEmptyBody.Add(1)
		return nil
	}
	if capture.status < 200 || capture.status >= 300 {
		responseCacheSkipBadStatus.Add(1)
		return nil
	}
	if !isCacheableResponseContent(capture.body.Bytes(), contentType) {
		responseCacheSkipUnsupportedContent.Add(1)
		return nil
	}
	entry := responseCacheEntry{
		StatusCode: capture.status, ContentType: contentType,
		Body: append([]byte(nil), capture.body.Bytes()...), Usage: *capture.usage,
		IsStream: info.IsStream, FinalFormat: info.GetFinalRequestRelayFormat(), CreatedAt: time.Now().Unix(),
	}
	if info.ChannelMeta != nil {
		entry.ChannelId = info.ChannelId
		entry.ChannelType = info.ChannelType
		entry.ApiType = info.ApiType
		entry.UpstreamModelName = info.UpstreamModelName
	}
	raw, err := common.Marshal(entry)
	if err != nil {
		responseCacheErrors.Add(1)
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	if err := common.RDB.Set(ctx, capture.key, raw, time.Duration(capture.rule.TTLSeconds)*time.Second).Err(); err != nil {
		responseCacheErrors.Add(1)
		return err
	}
	responseCacheWrites.Add(1)
	return nil
}

func AbortResponseCache(c *gin.Context, capture *ResponseCacheCapture) {
	if c != nil && capture != nil && capture.writer != nil {
		c.Writer = capture.writer.ResponseWriter
	}
}

func serveResponseCacheHit(c *gin.Context, info *relaycommon.RelayInfo, entry responseCacheEntry) error {
	if entry.StatusCode < 200 || entry.StatusCode >= 300 || !isCacheableResponseContent(entry.Body, entry.ContentType) {
		return errors.New("invalid response cache entry")
	}
	body, err := rewriteCachedResponse(entry.Body, entry.ContentType)
	if err != nil {
		return err
	}

	info.ChannelMeta = &relaycommon.ChannelMeta{
		ChannelId: entry.ChannelId, ChannelType: entry.ChannelType, ApiType: entry.ApiType,
		UpstreamModelName: entry.UpstreamModelName,
	}
	info.FinalRequestRelayFormat = entry.FinalFormat
	info.IsStream = entry.IsStream
	info.FirstResponseTime = time.Now()
	c.Set(responseCacheHitContextKey, true)
	if entry.ChannelId > 0 {
		c.Set("use_channel", []string{strconv.Itoa(entry.ChannelId)})
	}
	PostTextConsumeQuota(c, info, &entry.Usage, nil)
	if entry.ContentType != "" {
		c.Header("Content-Type", entry.ContentType)
	}
	c.Status(entry.StatusCode)
	_, err = c.Writer.Write(body)
	return err
}

func isCacheableResponseContent(body []byte, contentType string) bool {
	normalized := strings.ToLower(contentType)
	if strings.Contains(normalized, "text/event-stream") {
		return true
	}
	if normalized != "" && !strings.Contains(normalized, "application/json") && !strings.Contains(normalized, "+json") {
		return false
	}
	var value any
	return common.Unmarshal(body, &value) == nil
}

func IsResponseCacheHit(c *gin.Context) bool {
	return c != nil && c.GetBool(responseCacheHitContextKey)
}

func rewriteCachedResponse(body []byte, contentType string) ([]byte, error) {
	idMap := map[string]string{}
	rewrite := func(payload []byte) ([]byte, error) {
		var value any
		if err := common.Unmarshal(payload, &value); err != nil {
			return nil, err
		}
		rewriteCachedIdentity(value, idMap, time.Now().Unix())
		return common.Marshal(value)
	}
	if !strings.Contains(contentType, "text/event-stream") {
		return rewrite(body)
	}
	lines := strings.Split(string(body), "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		updated, err := rewrite([]byte(data))
		if err != nil {
			return nil, err
		}
		lines[i] = "data: " + string(updated)
	}
	return []byte(strings.Join(lines, "\n")), nil
}

func rewriteCachedIdentity(value any, ids map[string]string, now int64) {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if key == "id" {
				if old, ok := child.(string); ok && old != "" {
					replacement, exists := ids[old]
					if !exists {
						prefix := "resp_"
						for _, candidate := range []string{"chatcmpl-", "msg_", "resp_", "call_"} {
							if strings.HasPrefix(old, candidate) {
								prefix = candidate
								break
							}
						}
						replacement = prefix + strings.ReplaceAll(uuid.NewString(), "-", "")
						ids[old] = replacement
					}
					typed[key] = replacement
				}
			} else if key == "created" || key == "created_at" {
				typed[key] = now
			}
			rewriteCachedIdentity(typed[key], ids, now)
		}
	case []any:
		for _, child := range typed {
			rewriteCachedIdentity(child, ids, now)
		}
	}
}

func GetResponseCacheStats() ResponseCacheStats {
	setting := operation_setting.GetResponseCacheSetting()
	return ResponseCacheStats{
		Enabled: setting != nil && setting.Enabled, RedisEnabled: common.RedisEnabled && common.RDB != nil,
		Hits: responseCacheHits.Load(), Misses: responseCacheMisses.Load(), Writes: responseCacheWrites.Load(), Errors: responseCacheErrors.Load(),
		Skips: map[string]int64{
			"overflow":            responseCacheSkipOverflow.Load(),
			"missing_usage":       responseCacheSkipMissingUsage.Load(),
			"empty_body":          responseCacheSkipEmptyBody.Load(),
			"bad_status":          responseCacheSkipBadStatus.Load(),
			"unsupported_content": responseCacheSkipUnsupportedContent.Load(),
		},
	}
}

func ClearResponseCache() (int64, error) {
	if common.RDB == nil {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var cursor uint64
	var deleted int64
	for {
		keys, next, err := common.RDB.Scan(ctx, cursor, "newapi:response-cache:v1:*", 500).Result()
		if err != nil {
			return deleted, err
		}
		if len(keys) > 0 {
			count, err := common.RDB.Unlink(ctx, keys...).Result()
			if err != nil {
				return deleted, err
			}
			deleted += count
		}
		cursor = next
		if cursor == 0 {
			return deleted, nil
		}
	}
}
