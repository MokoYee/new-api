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
type unifiedVideoMaterialResponseMetadataContextKey struct{}

type unifiedVideoMaterialLogState struct {
	mu      sync.Mutex
	stage   string
	attempt int
}

type unifiedVideoMaterialResponseMetadataState struct {
	mu     sync.RWMutex
	region string
}

type unifiedVideoMaterialUpstreamCall struct {
	enabled     bool
	channel     *model.Channel
	stage       string
	attemptText string
	method      string
	target      string
	channelID   int
	channelName string
	provider    string
	startedAt   time.Time
	httpTrace   *videoMaterialHTTPTrace
}

// WithUnifiedVideoMaterialUpstreamLogging 为统一素材请求启用上游阶段日志。
// 状态仅存在于当前请求上下文中，不会跨请求共享。
func WithUnifiedVideoMaterialUpstreamLogging(ctx context.Context, stage string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Value(unifiedVideoMaterialResponseMetadataContextKey{}).(*unifiedVideoMaterialResponseMetadataState); !ok {
		ctx = context.WithValue(ctx, unifiedVideoMaterialResponseMetadataContextKey{}, &unifiedVideoMaterialResponseMetadataState{})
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
		channel:     channel,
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
		"material_upstream_request stage=%q attempt=%s channel_id=%d channel_name=%q provider=%q method=%q target=%q body=%s",
		call.stage, call.attemptText, call.channelID, call.channelName, call.provider, call.method, call.target,
		logger.FormatPayloadForLog(unifiedVideoUpstreamBodyPreview(body)),
	))
	return call
}

func (call unifiedVideoMaterialUpstreamCall) finish(ctx context.Context, statusCode int, body []byte, requestErr error) {
	if region := recordUnifiedVideoMaterialUpstreamRegion(ctx, body); region != "" && call.channel != nil {
		persistUnifiedVideoMaterialUpstreamRegion(ctx, call.channel, call.provider, region)
	}
	if !call.enabled {
		return
	}
	message := fmt.Sprintf(
		"material_upstream_response stage=%q attempt=%s duration_ms=%d channel_id=%d channel_name=%q provider=%q method=%q target=%q status_code=%d body=%s",
		call.stage, call.attemptText, time.Since(call.startedAt).Milliseconds(), call.channelID, call.channelName, call.provider,
		call.method, call.target, statusCode, logger.FormatPayloadForLog(unifiedVideoUpstreamBodyPreview(body)),
	)
	if call.httpTrace != nil {
		message += call.httpTrace.logFields()
	}
	if requestErr != nil {
		message += fmt.Sprintf(" error=%q", requestErr.Error())
	}
	if statusCode >= http.StatusBadRequest || requestErr != nil {
		logger.LogWarn(ctx, message)
		return
	}
	logger.LogInfo(ctx, message)
}

func recordUnifiedVideoMaterialUpstreamRegion(ctx context.Context, body []byte) string {
	if ctx == nil || len(body) == 0 {
		return ""
	}
	state, ok := ctx.Value(unifiedVideoMaterialResponseMetadataContextKey{}).(*unifiedVideoMaterialResponseMetadataState)
	if !ok || state == nil {
		return ""
	}
	var envelope struct {
		ResponseMetadata struct {
			Region string `json:"Region"`
		} `json:"ResponseMetadata"`
	}
	if common.Unmarshal(body, &envelope) != nil {
		return ""
	}
	region := strings.TrimSpace(envelope.ResponseMetadata.Region)
	if !setUnifiedVideoMaterialResponseRegion(ctx, region) {
		return ""
	}
	return region
}

func setUnifiedVideoMaterialResponseRegion(ctx context.Context, region string) bool {
	if ctx == nil {
		return false
	}
	region = strings.TrimSpace(region)
	if region == "" || len(region) > 64 || strings.IndexFunc(region, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return false
	}
	state, ok := ctx.Value(unifiedVideoMaterialResponseMetadataContextKey{}).(*unifiedVideoMaterialResponseMetadataState)
	if !ok || state == nil {
		return false
	}
	state.mu.Lock()
	state.region = region
	state.mu.Unlock()
	return true
}

func persistUnifiedVideoMaterialUpstreamRegion(ctx context.Context, channel *model.Channel, provider, region string) {
	adapter := videoMaterialAdapterForChannel(channel)
	if adapter == nil || strings.TrimSpace(adapter.Provider()) != strings.TrimSpace(provider) {
		return
	}
	library, err := resolveVideoMaterialLibrary(channel, adapter)
	if err == nil && library != nil && library.record != nil {
		if _, initialized := videoMaterialLibraryRegionCache.Load(library.key); initialized {
			return
		}
		_, err = model.InitializeMaterialLibraryRegion(library.record.ID, region)
		if err == nil {
			videoMaterialLibraryRegionCache.Store(library.key, region)
		}
	}
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf(
			"material region projection initialization failed channel_id=%d provider=%q error=%q",
			channel.Id, adapter.Provider(), err.Error(),
		))
	}
}

// UnifiedVideoMaterialUpstreamRegion 返回当前统一素材请求最后一次上游响应中的区域。
// 没有上游调用或上游未返回 Region 时返回空字符串，由协议层决定兼容回退值。
func UnifiedVideoMaterialUpstreamRegion(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	state, ok := ctx.Value(unifiedVideoMaterialResponseMetadataContextKey{}).(*unifiedVideoMaterialResponseMetadataState)
	if !ok || state == nil {
		return ""
	}
	state.mu.RLock()
	defer state.mu.RUnlock()
	return state.region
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
