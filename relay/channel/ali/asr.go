package ali

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const ASRStreamingModel = "qwen-audio-3.0-asr-flash-streaming"
const ASRPath = "/api-ws/v1/inference"
const asrFrameLimit = 1 << 20
const asrWriteTimeout = 10 * time.Second

type ASRHeader struct {
	Action    string `json:"action"`
	TaskID    string `json:"task_id"`
	Streaming string `json:"streaming"`
	Event     string `json:"event"`
}

// ASRRequest 只读取路由和协议边界字段，原始报文中的热词、上下文等参数原样发送。
type ASRRequest struct {
	Header  ASRHeader `json:"header"`
	Payload struct {
		Model      string `json:"model"`
		TaskGroup  string `json:"task_group"`
		Task       string `json:"task"`
		Function   string `json:"function"`
		Parameters struct {
			Format     string `json:"format"`
			SampleRate int    `json:"sample_rate"`
		} `json:"parameters"`
	} `json:"payload"`
}

func ParseASRRequest(data []byte) (*ASRRequest, error) {
	var request ASRRequest
	if err := common.Unmarshal(data, &request); err != nil {
		return nil, errors.New("invalid run-task JSON")
	}
	if request.Header.Action != "run-task" || request.Header.Streaming != "duplex" {
		return nil, errors.New("expected run-task with duplex streaming")
	}
	if _, err := uuid.Parse(request.Header.TaskID); err != nil {
		return nil, errors.New("task_id must be a UUID")
	}
	if request.Payload.Model == "" || request.Payload.TaskGroup != "audio" || request.Payload.Task != "asr" || request.Payload.Function != "recognition" {
		return nil, errors.New("expected audio/asr/recognition with a model")
	}
	if !slices.Contains([]string{"pcm", "wav", "mp3", "opus", "speex", "aac", "amr"}, request.Payload.Parameters.Format) || request.Payload.Parameters.SampleRate <= 0 {
		return nil, errors.New("invalid audio format or sample_rate")
	}
	return &request, nil
}

type ASRFrame struct {
	Type int
	Data []byte
	Err  error
}

// ReadASRFrames 使用单读取协程和有界队列，关闭连接后由调用方等待退出。
func ReadASRFrames(ctx context.Context, conn *websocket.Conn) (<-chan ASRFrame, <-chan struct{}) {
	frames := make(chan ASRFrame, 1)
	done := make(chan struct{})
	conn.SetReadLimit(asrFrameLimit)
	go func() {
		defer close(done)
		defer close(frames)
		for {
			_ = conn.SetReadDeadline(time.Now().Add(time.Duration(max(constant.StreamingTimeout, 30)) * time.Second))
			typ, data, err := conn.ReadMessage()
			select {
			case frames <- ASRFrame{Type: typ, Data: data, Err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return frames, done
}

func WriteASRFrame(conn *websocket.Conn, typ int, data []byte) error {
	if err := conn.SetWriteDeadline(time.Now().Add(asrWriteTimeout)); err != nil {
		return err
	}
	return conn.WriteMessage(typ, data)
}

type ASRResult struct {
	Duration          int64
	UsageReported     bool
	FinalSentences    int64
	FinalCharacters   int64
	UpstreamErrorCode string
	Finished          bool
	Failed            bool
	ClientGone        bool
	QuotaExhausted    bool
	Err               error
}

// RelayASRTask 原样转发官方控制事件和二进制音频；只旁读累计用量，不接入视频任务轮询。
func (a *Adaptor) RelayASRTask(ctx context.Context, info *relaycommon.RelayInfo, request *ASRRequest, data []byte, client *websocket.Conn, input <-chan ASRFrame, headers http.Header, reserve func(int64) error) (result ASRResult) {
	target, err := url.Parse(strings.TrimRight(info.ChannelBaseUrl, "/"))
	if err != nil || target.Host == "" || target.User != nil || target.RawQuery != "" || target.Fragment != "" {
		result.Err = errors.New("invalid ASR channel base URL")
		return
	}
	switch target.Scheme {
	case "https":
		target.Scheme = "wss"
	case "http":
		target.Scheme = "ws"
	case "wss", "ws":
	default:
		result.Err = errors.New("invalid ASR channel URL scheme")
		return
	}
	if target.Path != "" && target.Path != ASRPath {
		result.Err = errors.New("ASR channel base URL must be an origin or the inference endpoint")
		return
	}
	target.Path = ASRPath
	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = asrWriteTimeout
	if info.ChannelSetting.Proxy != "" {
		proxyURL, proxyErr := common.ParseProxyURLStrict(info.ChannelSetting.Proxy)
		if proxyErr != nil {
			result.Err = proxyErr
			return
		}
		dialer.Proxy = http.ProxyURL(proxyURL)
	}
	upstream, response, err := dialer.DialContext(ctx, target.String(), headers)
	if err != nil {
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
		result.Err = fmt.Errorf("ASR upstream connection failed: %w", err)
		return
	}
	taskCtx, cancel := context.WithCancel(ctx)
	output, stopped := ReadASRFrames(taskCtx, upstream)
	defer func() { cancel(); _ = upstream.Close(); <-stopped }()
	if info.UpstreamModelName != request.Payload.Model {
		data, err = sjson.SetBytes(data, "payload.model", info.UpstreamModelName)
		if err != nil {
			result.Err = err
			return
		}
	}
	if err = WriteASRFrame(upstream, websocket.TextMessage, data); err != nil {
		result.Err = err
		return
	}
	started, finishing := false, false
	var lastFinalSentenceID int64
	for {
		select {
		case <-ctx.Done():
			result.ClientGone = errors.Is(ctx.Err(), context.Canceled)
			result.Err = ctx.Err()
			return
		case frame, ok := <-input:
			if !ok || frame.Err != nil {
				result.ClientGone = true
				result.Err = frame.Err
				return
			}
			if frame.Type == websocket.BinaryMessage {
				if !started || finishing {
					result.Err = errors.New("audio must be sent between task-started and finish-task")
					return
				}
			} else if frame.Type == websocket.TextMessage {
				var command struct {
					Header ASRHeader `json:"header"`
				}
				if common.Unmarshal(frame.Data, &command) != nil || command.Header.TaskID != request.Header.TaskID ||
					!started || finishing || !slices.Contains([]string{"continue-task", "finish-task"}, command.Header.Action) {
					result.Err = errors.New("invalid ASR task command")
					return
				}
				finishing = command.Header.Action == "finish-task"
			} else {
				result.Err = errors.New("unsupported WebSocket message")
				return
			}
			if err = WriteASRFrame(upstream, frame.Type, frame.Data); err != nil {
				result.Err = err
				return
			}
		case frame, ok := <-output:
			if !ok || frame.Err != nil {
				result.Err = errors.New("ASR upstream stream interrupted")
				return
			}
			var event struct {
				Header  ASRHeader `json:"header"`
				Payload struct {
					Usage *struct {
						Duration int64 `json:"duration"`
					} `json:"usage"`
				} `json:"payload"`
			}
			if frame.Type != websocket.TextMessage || common.Unmarshal(frame.Data, &event) != nil || event.Header.TaskID != request.Header.TaskID {
				result.Err = errors.New("invalid ASR upstream event")
				return
			}
			info.SetFirstResponseTime()
			if event.Header.Event == "result-generated" {
				// 官方句序号递增，只统计最终句；不保留正文，避免中间修订或重发重复计数。
				sentence := gjson.GetBytes(frame.Data, "payload.output.sentence")
				id := sentence.Get("sentence_id").Int()
				if sentence.Get("sentence_end").Bool() && !sentence.Get("heartbeat").Bool() && id > lastFinalSentenceID {
					lastFinalSentenceID = id
					result.FinalSentences++
					result.FinalCharacters += int64(utf8.RuneCountInString(sentence.Get("text").String()))
				}
			}
			if event.Header.Event == "task-failed" {
				// 只记录有界错误码；错误正文可能含请求内容，不进入摘要日志。
				result.UpstreamErrorCode = gjson.GetBytes(frame.Data, "header.error_code").String()
				if len(result.UpstreamErrorCode) > 128 {
					result.UpstreamErrorCode = "invalid_error_code"
				}
			}
			if event.Payload.Usage != nil {
				seconds := event.Payload.Usage.Duration
				if seconds < 0 || seconds > int64(common.MaxQuota)/1000*60 {
					result.Err = errors.New("invalid ASR usage duration")
					return
				}
				result.UsageReported = true
				// 上游提供累计秒数；重复或乱序用量不能重复扣费。
				if seconds > result.Duration {
					result.Duration = seconds
					if err = reserve(seconds); err != nil {
						result.QuotaExhausted = true
						result.Err = err
						return
					}
				}
			}
			started = started || event.Header.Event == "task-started"
			if err = WriteASRFrame(client, frame.Type, frame.Data); err != nil {
				result.ClientGone = true
				result.Err = err
				return
			}
			if event.Header.Event == "task-finished" {
				result.Finished = true
				return
			}
			if event.Header.Event == "task-failed" {
				result.Failed = true
				return
			}
		}
	}
}

// ASRHeaders 使用渠道密钥，并沿用管理员配置的请求头覆盖规则。
func (a *Adaptor) ASRHeaders(c *gin.Context, info *relaycommon.RelayInfo) (http.Header, error) {
	headers := http.Header{"Authorization": []string{"Bearer " + info.ApiKey}}
	overrides, err := channel.ResolveHeaderOverride(info, c)
	if err != nil {
		return nil, err
	}
	for key, value := range overrides {
		headers.Set(key, value)
	}
	return headers, nil
}
