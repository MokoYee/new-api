package turbovideo

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/genericvideo"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type TaskAdaptor struct {
	taskcommon.BaseBilling
	generic        genericvideo.TaskAdaptor
	ChannelType    int
	apiKey         string
	baseURL        string
	billingRequest turboBillingRequest
}

type turboBillingContent struct {
	Type string `json:"type"`
}

type turboBillingRequest struct {
	Content    []turboBillingContent `json:"content"`
	Resolution string                `json:"resolution,omitempty"`
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	a.ChannelType = info.ChannelType
	a.baseURL = strings.TrimRight(info.ChannelBaseUrl, "/")
	a.apiKey = info.ApiKey
	a.billingRequest = turboBillingRequest{}
	a.generic.Init(info)
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	var req relaycommon.TaskSubmitReq
	if err := common.UnmarshalBodyReusable(c, &req); err != nil {
		return &dto.TaskError{
			Code:       "invalid_request",
			Message:    err.Error(),
			StatusCode: http.StatusBadRequest,
			LocalError: true,
			Error:      err,
		}
	}
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}
	var billingRequest turboBillingRequest
	if err := common.UnmarshalBodyReusable(c, &billingRequest); err != nil {
		return &dto.TaskError{
			Code:       "invalid_request",
			Message:    err.Error(),
			StatusCode: http.StatusBadRequest,
			LocalError: true,
			Error:      err,
		}
	}
	info.Action = constant.TaskActionGenerate
	c.Set("task_request", req)
	a.billingRequest = billingRequest
	return nil
}

func (a *TaskAdaptor) EstimateBilling(_ *gin.Context, info *relaycommon.RelayInfo) map[string]float64 {
	hasVideo := false
	for _, content := range a.billingRequest.Content {
		if strings.EqualFold(strings.TrimSpace(content.Type), "video_url") {
			hasVideo = true
			break
		}
	}
	resolution := strings.ToLower(strings.TrimSpace(a.billingRequest.Resolution))
	if info.TaskRelayInfo != nil {
		info.TaskRelayInfo.BillingResolution = resolution
		info.TaskRelayInfo.BillingInputHasVideo = &hasVideo
	}

	profile, ok := turboPricingProfileForModel(info.UpstreamModelName)
	if !ok {
		return nil
	}
	return map[string]float64{
		"turbo_tier": profile.ratio(resolution, hasVideo),
	}
}

type turboPricingProfile struct {
	standardWithoutVideo float64
	standardWithVideo    float64
	highWithoutVideo     float64
	highWithVideo        float64
	ultraWithoutVideo    float64
	ultraWithVideo       float64
}

func (p turboPricingProfile) ratio(resolution string, hasVideo bool) float64 {
	switch resolution {
	case "1080p":
		if p.highWithoutVideo > 0 && p.highWithVideo > 0 {
			if hasVideo {
				return p.highWithVideo
			}
			return p.highWithoutVideo
		}
	case "4k":
		if p.ultraWithoutVideo > 0 && p.ultraWithVideo > 0 {
			if hasVideo {
				return p.ultraWithVideo
			}
			return p.ultraWithoutVideo
		}
	}
	if hasVideo {
		return p.standardWithVideo
	}
	return p.standardWithoutVideo
}

// turboPricingProfileForModel 以后台当前配置的“包含视频输入”价格为基准，
// 只计算 BytePlus 官方 Dreamina Seedance 2.0 档位之间的相对倍率。
func turboPricingProfileForModel(modelName string) (turboPricingProfile, bool) {
	switch strings.ToLower(strings.TrimSpace(modelName)) {
	case "dreamina-seedance-2-0", "dreamina-seedance-2-0-260128":
		return turboPricingProfile{
			standardWithoutVideo: 7.0 / 4.3,
			standardWithVideo:    1,
			highWithoutVideo:     7.7 / 4.3,
			highWithVideo:        4.7 / 4.3,
			ultraWithoutVideo:    4.0 / 4.3,
			ultraWithVideo:       2.4 / 4.3,
		}, true
	case "dreamina-seedance-2-0-fast", "dreamina-seedance-2-0-fast-260128":
		return turboPricingProfile{
			standardWithoutVideo: 5.6 / 3.3,
			standardWithVideo:    1,
		}, true
	case "dreamina-seedance-2-0-mini", "dreamina-seedance-2-0-mini-260615":
		return turboPricingProfile{
			standardWithoutVideo: 3.5 / 2.1,
			standardWithVideo:    1,
		}, true
	default:
		return turboPricingProfile{}, false
	}
}

func (a *TaskAdaptor) BuildRequestURL(_ *relaycommon.RelayInfo) (string, error) {
	if a.baseURL == "" {
		return "", fmt.Errorf("base_url is required")
	}
	return a.baseURL + submitPath, nil
}

func (a *TaskAdaptor) BuildRequestHeader(c *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	contentType := c.GetHeader("Content-Type")
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/json"
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	return nil
}

func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	return a.generic.BuildRequestBody(c, info)
}

func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, requestBody)
}

func (a *TaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	return a.generic.DoResponse(c, resp, info)
}

func (a *TaskAdaptor) ConfirmedMissingVideoAssetBindings(taskErr *dto.TaskError, bindings map[string]string) map[string]string {
	return confirmedMissingVideoAssetBindings(taskErr, bindings)
}

func (a *TaskAdaptor) FetchTask(baseUrl, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID, ok := body["task_id"].(string)
	if !ok || strings.TrimSpace(taskID) == "" {
		return nil, fmt.Errorf("invalid task_id")
	}
	baseUrl = strings.TrimRight(baseUrl, "/")
	if baseUrl == "" {
		return nil, fmt.Errorf("base_url is required")
	}
	uri := baseUrl + fmt.Sprintf(fetchPath, taskID)
	req, err := http.NewRequest(http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)

	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}
	if client == nil {
		client = http.DefaultClient
	}
	return client.Do(req)
}

func (a *TaskAdaptor) ParseTaskResult(respBody []byte) (*relaycommon.TaskInfo, error) {
	return a.generic.ParseTaskResult(respBody)
}

func (a *TaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	return a.generic.ConvertToOpenAIVideo(task)
}

func (a *TaskAdaptor) GetModelList() []string {
	return ModelList
}

func (a *TaskAdaptor) GetChannelName() string {
	return ChannelName
}
