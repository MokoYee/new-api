package sophnet

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/seedancebearer"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

const taskPath = "/api/open-apis/projects/easyllms/videogenerator/volces/tasks/"

type taskErrorEnvelope struct {
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Param   string `json:"param,omitempty"`
		Type    string `json:"type,omitempty"`
	} `json:"error"`
}

// TaskAdaptor 将 Sophnet 的私有路径和异常响应接入统一任务、计费及退款生命周期。
type TaskAdaptor struct{ seedancebearer.TaskAdaptor }

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	a.TaskAdaptor = *seedancebearer.NewTaskAdaptor(taskPath)
	a.TaskAdaptor.Init(info)
}

// DoRequest 保留真实 HTTP 状态，只为缺失的错误对象补充稳定协议。
// WARNING: 空 404 不能证明隐私拒绝，500 不能证明模型非法，均不得据此重传素材。
func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (*http.Response, error) {
	response, err := channel.DoTaskApiRequest(a, c, info, body)
	if err != nil || response == nil || response.Body == nil || response.StatusCode < http.StatusBadRequest {
		return response, err
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, (8<<20)+1))
	_ = response.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("read upstream error response: %w", err)
	}
	if len(data) > 8<<20 {
		return nil, fmt.Errorf("upstream error response exceeds size limit")
	}
	var envelope taskErrorEnvelope
	if common.Unmarshal(data, &envelope) != nil || envelope.Error == nil ||
		strings.TrimSpace(envelope.Error.Message) == "" ||
		response.StatusCode >= http.StatusInternalServerError {
		normalized := struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}{}
		normalized.Error.Code = "upstream_task_error"
		normalized.Error.Message = "The upstream video task request failed."
		data, err = common.Marshal(normalized)
		if err != nil {
			return nil, fmt.Errorf("normalize upstream task error: %w", err)
		}
	} else if strings.TrimSpace(envelope.Error.Code) == "" {
		// 上游包装体会丢失错误码；补稳定码但保留原因，供只读查询确认素材状态。
		envelope.Error.Code = "upstream_task_error"
		data, err = common.Marshal(envelope)
		if err != nil {
			return nil, fmt.Errorf("normalize upstream task error: %w", err)
		}
	}
	response.Body = io.NopCloser(bytes.NewReader(data))
	response.ContentLength = int64(len(data))
	return response, nil
}

// FetchTask 只有成功查询中的明确终态才能进入结算或退款，查询异常保留现有任务状态。
// WARNING: 查询的空 404 或 5xx 不能证明生成任务已经失败，不能沿用通用 Bearer 的失败态转换。
func (a *TaskAdaptor) FetchTask(baseURL, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), baseURL, key, body, proxy)
}

func (a *TaskAdaptor) FetchTaskWithContext(ctx context.Context, baseURL, key string, body map[string]any, proxy string) (*http.Response, error) {
	response, err := a.TaskAdaptor.FetchTaskWithContext(ctx, baseURL, key, body, proxy)
	if err != nil || response == nil || (response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices) {
		return response, err
	}
	if response.Body != nil {
		_ = response.Body.Close()
	}
	return nil, fmt.Errorf("upstream task query returned HTTP %d", response.StatusCode)
}

// ParseTaskResult 要求查询明确返回任务状态，避免把接口错误对象当作生成失败并触发退款。
// WARNING: 成功 HTTP 响应中的缺失或未知状态同样不能证明任务终态。
func (a *TaskAdaptor) ParseTaskResult(body []byte) (*relaycommon.TaskInfo, error) {
	var detail struct {
		Status string `json:"status"`
	}
	if err := common.Unmarshal(body, &detail); err != nil {
		return nil, fmt.Errorf("invalid upstream task response: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(detail.Status)) {
	case "pending", "queued", "processing", "running", "succeeded", "failed", "cancelled", "canceled", "expired":
		return a.TaskAdaptor.ParseTaskResult(body)
	default:
		return nil, fmt.Errorf("upstream task response is missing a recognized status")
	}
}

var assetParameterPattern = regexp.MustCompile(`^content\[[0-9]+\]\.(image_url|video_url|audio_url)\.url$`)
var wrappedAssetErrorPattern = regexp.MustCompile(`^素材不存在或无权访问 \(request id: [A-Za-z0-9_-]+\)$`)

// TaskSubmitOutcomeUnknown 阻止网络失败、残缺成功体和服务端错误落入普通任务重试。
// WARNING: HTTP 500 的 error=null 无法证明任务未受理，不能依赖管理员的通用重试配置重放。
func (*TaskAdaptor) TaskSubmitOutcomeUnknown(taskErr *dto.TaskError) bool {
	if taskErr == nil || taskErr.LocalError {
		return false
	}
	switch taskErr.Code {
	case "do_request_failed", "invalid_response", "read_response_body_failed":
		return true
	case "fail_to_fetch_task":
		// 非预期的 2xx 也可能已经受理，不能因共享提交层仅接受 200 而再次创建任务。
		return (taskErr.StatusCode >= http.StatusOK && taskErr.StatusCode < http.StatusMultipleChoices) ||
			taskErr.StatusCode == http.StatusNotFound || taskErr.StatusCode >= http.StatusInternalServerError || taskErr.StatusCode == http.StatusRequestTimeout ||
			(taskErr.StatusCode >= http.StatusMultipleChoices && taskErr.StatusCode < http.StatusBadRequest)
	default:
		return false
	}
}

// ConfirmedMissingVideoAssetBindings 仅接受 20260924 报告的精确拒绝协议，并匹配本次私有绑定。
// 统一层负责租约、补传和最多一次任务重放，适配器不能从模糊文案推断失效素材。
func (*TaskAdaptor) ConfirmedMissingVideoAssetBindings(taskErr *dto.TaskError, bindings map[string]string) map[string]string {
	assetID := missingVideoAssetID(taskErr)
	if assetID == "" {
		return nil
	}
	matched := make(map[string]string)
	for publicID, upstreamID := range bindings {
		if id := model.NormalizeVideoAssetID(upstreamID); id != "" && id == assetID {
			matched[publicID] = id
		}
	}
	if len(matched) == 0 {
		return nil
	}
	return matched
}

// RequiresVideoAssetLookup 只接受实测的拒绝形态；隐藏 Ark ID 和无权限歧义均不能直接触发重传。
func (*TaskAdaptor) RequiresVideoAssetLookup(taskErr *dto.TaskError) bool {
	if missingVideoAssetID(taskErr) != "" {
		return true
	}
	if taskErr == nil || taskErr.StatusCode != http.StatusBadRequest || taskErr.Code != "fail_to_fetch_task" {
		return false
	}
	var envelope taskErrorEnvelope
	return common.UnmarshalJsonStr(taskErr.Message, &envelope) == nil && envelope.Error != nil &&
		(envelope.Error.Code == "" || envelope.Error.Code == "upstream_task_error") &&
		envelope.Error.Type == "new_api_error" && wrappedAssetErrorPattern.MatchString(envelope.Error.Message)
}

// missingVideoAssetID 从精确 Ark 拒绝协议提取点名的 ID，不能假定它等于 Sophnet 的 hb 私有绑定。
func missingVideoAssetID(taskErr *dto.TaskError) string {
	if taskErr == nil || taskErr.StatusCode != http.StatusBadRequest || taskErr.Code != "fail_to_fetch_task" {
		return ""
	}
	var envelope taskErrorEnvelope
	if common.UnmarshalJsonStr(taskErr.Message, &envelope) != nil || envelope.Error == nil || envelope.Error.Code != "InvalidParameter" ||
		envelope.Error.Type != "BadRequest" || !assetParameterPattern.MatchString(envelope.Error.Param) {
		return ""
	}
	prefix := "The parameter `" + envelope.Error.Param + "` specified in the request is not valid: The specified asset "
	remainder, ok := strings.CutPrefix(envelope.Error.Message, prefix)
	if !ok {
		return ""
	}
	assetID, requestID, ok := strings.Cut(remainder, " is not found. Request id: ")
	if !ok || strings.TrimSpace(requestID) == "" || strings.TrimSpace(assetID) == "" {
		return ""
	}
	return assetID
}

func (*TaskAdaptor) MatchesTaskModel(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	return strings.HasPrefix(name, "sophvideo-") || strings.HasPrefix(name, "doubao-seedance-")
}

func (*TaskAdaptor) GetModelList() []string { return []string{"sophvideo-2.0"} }
func (*TaskAdaptor) GetChannelName() string { return "Sophnet Seedance" }
