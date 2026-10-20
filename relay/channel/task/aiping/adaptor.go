package aiping

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	taskdto "github.com/QuantumNous/new-api/dto"
	aipingpkg "github.com/QuantumNous/new-api/pkg/aiping"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/seedancebearer"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// TaskAdaptor 只覆盖 AI-Ping 的地址和错误封装，状态、ID 与计费转换复用 Seedance 契约。
type TaskAdaptor struct {
	seedancebearer.TaskAdaptor
	initErr error
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	a.TaskAdaptor = *seedancebearer.NewTaskAdaptor(aipingpkg.TaskPath)
	if info == nil || info.ChannelMeta == nil {
		a.initErr = fmt.Errorf("channel metadata is required")
		return
	}
	base, err := aipingpkg.NormalizeBaseURL(info.ChannelBaseUrl)
	a.initErr = err
	if err != nil {
		return
	}
	copyInfo, meta := *info, *info.ChannelMeta
	meta.ChannelBaseUrl = base
	copyInfo.ChannelMeta = &meta
	a.TaskAdaptor.Init(&copyInfo)
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *taskdto.TaskError {
	if a.initErr != nil {
		return &taskdto.TaskError{Code: "invalid_channel_credentials", Message: a.initErr.Error(), StatusCode: http.StatusInternalServerError, LocalError: true}
	}
	return a.TaskAdaptor.ValidateRequestAndSetAction(c, info)
}

func (a *TaskAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if a.initErr != nil {
		return "", a.initErr
	}
	return a.TaskAdaptor.BuildRequestURL(info)
}

func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (*http.Response, error) {
	response, err := channel.DoTaskApiRequest(a, c, info, body)
	if err != nil || response == nil || response.Body == nil || response.StatusCode < http.StatusBadRequest {
		return response, err
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, (8<<20)+1))
	_ = response.Body.Close()
	if err != nil || len(data) > 8<<20 {
		if err != nil {
			return nil, fmt.Errorf("read upstream error response: %w", err)
		}
		return nil, fmt.Errorf("upstream error response exceeds size limit")
	}
	data, err = aipingpkg.NormalizeTaskError(data, response.StatusCode)
	if err != nil {
		return nil, err
	}
	response.Body = io.NopCloser(bytes.NewReader(data))
	response.ContentLength = int64(len(data))
	return response, nil
}

func (a *TaskAdaptor) FetchTask(baseURL, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), baseURL, key, body, proxy)
}

func (a *TaskAdaptor) FetchTaskWithContext(ctx context.Context, baseURL, key string, body map[string]any, proxy string) (*http.Response, error) {
	base, err := aipingpkg.NormalizeBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	return a.TaskAdaptor.FetchTaskWithContext(ctx, base, key, body, proxy)
}

func (a *TaskAdaptor) ParseTaskResult(body []byte) (*relaycommon.TaskInfo, error) {
	normalized, err := aipingpkg.NormalizeTaskError(body, http.StatusBadRequest)
	if err != nil {
		return nil, err
	}
	return a.TaskAdaptor.ParseTaskResult(normalized)
}

// ConfirmedMissingVideoAssetBindings 暂不声明提交后重传能力；403 可能是权限不足。
func (*TaskAdaptor) ConfirmedMissingVideoAssetBindings(*taskdto.TaskError, map[string]string) map[string]string {
	return nil
}

func (*TaskAdaptor) MatchesTaskModel(name string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), "doubao-seedance-")
}

func (*TaskAdaptor) GetModelList() []string {
	return []string{"Doubao-Seedance-2.0", "Doubao-Seedance-2.0-fast", "Doubao-Seedance-2.0-mini", "Doubao-Seedance-2.5"}
}

func (*TaskAdaptor) GetChannelName() string { return "AI-Ping" }
