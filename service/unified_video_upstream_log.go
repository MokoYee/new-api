package service

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

const unifiedVideoUpstreamLogBodyLimit = 16 * 1024

type unifiedVideoMaterialLogContextKey struct{}
type unifiedVideoMaterialReplayLogContextKey struct{}

type unifiedVideoMaterialLogState struct {
	mu      sync.Mutex
	stage   string
	attempt int
}

type unifiedVideoMaterialUpstreamCall struct {
	enabled     bool
	requestID   string
	stage       string
	attemptText string
	method      string
	target      string
	channelID   int
	channelName string
	provider    string
	startedAt   time.Time
}

// WithUnifiedVideoMaterialUpstreamLogging 为统一素材请求启用上游阶段日志。
// 状态仅存在于当前请求上下文中，不会跨请求共享。
func WithUnifiedVideoMaterialUpstreamLogging(ctx context.Context, stage string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Value(unifiedVideoMaterialLogContextKey{}).(*unifiedVideoMaterialLogState); ok {
		return ctx
	}
	return context.WithValue(ctx, unifiedVideoMaterialLogContextKey{}, &unifiedVideoMaterialLogState{stage: strings.TrimSpace(stage)})
}

// withUnifiedVideoMaterialUpstreamStage 为同一客户请求中的内部子流程建立独立计数，
// 避免容量清理的查询、删除把 CreateAsset 的重放编号冲乱。
func withUnifiedVideoMaterialUpstreamStage(ctx context.Context, stage string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, unifiedVideoMaterialLogContextKey{}, &unifiedVideoMaterialLogState{stage: strings.TrimSpace(stage)})
}

func withUnifiedVideoMaterialReplayLogging(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, unifiedVideoMaterialReplayLogContextKey{}, true)
}

func beginUnifiedVideoMaterialUpstreamCall(ctx context.Context, channel *model.Channel, provider, method, target string, body []byte) unifiedVideoMaterialUpstreamCall {
	if ctx == nil {
		return unifiedVideoMaterialUpstreamCall{}
	}
	state, ok := ctx.Value(unifiedVideoMaterialLogContextKey{}).(*unifiedVideoMaterialLogState)
	if !ok || state == nil {
		return unifiedVideoMaterialUpstreamCall{}
	}
	state.mu.Lock()
	state.attempt++
	attempt := state.attempt
	stage := state.stage
	state.mu.Unlock()

	call := unifiedVideoMaterialUpstreamCall{
		enabled:     true,
		requestID:   requestIDFromContext(ctx),
		stage:       stage,
		attemptText: fmt.Sprintf("%d", attempt),
		method:      method,
		target:      relaycommon.SanitizeURLForLog(target),
		provider:    provider,
		startedAt:   time.Now(),
	}
	if replay, _ := ctx.Value(unifiedVideoMaterialReplayLogContextKey{}).(bool); replay {
		call.attemptText = "2/2"
	}
	if channel != nil {
		call.channelID = channel.Id
		call.channelName = channel.Name
	}
	logger.LogInfo(ctx, fmt.Sprintf(
		"video_material_upstream_request request_id=%q stage=%q attempt=%s method=%q target=%q channel_id=%d channel_name=%q provider=%q body=%s",
		call.requestID, call.stage, call.attemptText, call.method, call.target, call.channelID, call.channelName, call.provider,
		logger.FormatPayloadForLog(unifiedVideoUpstreamBodyPreview(body)),
	))
	return call
}

func (call unifiedVideoMaterialUpstreamCall) finish(ctx context.Context, statusCode int, body []byte, requestErr error) {
	if !call.enabled {
		return
	}
	message := fmt.Sprintf(
		"video_material_upstream_response request_id=%q stage=%q attempt=%s method=%q target=%q status_code=%d duration_ms=%d channel_id=%d channel_name=%q provider=%q body=%s",
		call.requestID, call.stage, call.attemptText, call.method, call.target, statusCode, time.Since(call.startedAt).Milliseconds(),
		call.channelID, call.channelName, call.provider, logger.FormatPayloadForLog(unifiedVideoUpstreamBodyPreview(body)),
	)
	if requestErr != nil {
		message += fmt.Sprintf(" error=%q", requestErr.Error())
	}
	if statusCode >= http.StatusBadRequest || requestErr != nil {
		logger.LogWarn(ctx, message)
		return
	}
	logger.LogInfo(ctx, message)
}

func requestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	requestID, _ := ctx.Value(common.RequestIdKey).(string)
	return requestID
}

func unifiedVideoUpstreamBodyPreview(body []byte) string {
	if len(body) <= unifiedVideoUpstreamLogBodyLimit {
		return string(bytes.ToValidUTF8(body, []byte("?")))
	}
	return fmt.Sprintf(
		"%s... [truncated, original_length=%d, limit=%d]",
		bytes.ToValidUTF8(body[:unifiedVideoUpstreamLogBodyLimit], []byte("?")), len(body), unifiedVideoUpstreamLogBodyLimit,
	)
}
