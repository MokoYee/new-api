package ali

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
)

// ============================
// Request / Response structures
// ============================

// AliVideoRequest 阿里通义万相视频生成请求
type AliVideoRequest struct {
	Model      string              `json:"model"`
	Input      AliVideoInput       `json:"input"`
	Parameters *AliVideoParameters `json:"parameters,omitempty"`
}

// AliVideoMedia describes media inputs used by Ali video protocols.
type AliVideoMedia struct {
	Type           string `json:"type"`
	URL            string `json:"url"`
	ReferenceVoice string `json:"reference_voice,omitempty"`
}

// AliVideoInput 视频输入参数
type AliVideoInput struct {
	Prompt         string          `json:"prompt,omitempty"`          // 文本提示词
	ImgURL         string          `json:"img_url,omitempty"`         // 首帧图像URL或Base64（图生视频）
	FirstFrameURL  string          `json:"first_frame_url,omitempty"` // 首帧图片URL（首尾帧生视频）
	LastFrameURL   string          `json:"last_frame_url,omitempty"`  // 尾帧图片URL（首尾帧生视频）
	AudioURL       string          `json:"audio_url,omitempty"`       // 音频URL（wan2.5支持）
	Media          []AliVideoMedia `json:"media,omitempty"`           // 媒体列表（wan2.7-i2v新协议）
	NegativePrompt string          `json:"negative_prompt,omitempty"` // 反向提示词
	Template       string          `json:"template,omitempty"`        // 视频特效模板
}

// AliVideoParameters 视频参数
type AliVideoParameters struct {
	Resolution   string `json:"resolution,omitempty"`    // 分辨率: 480P/720P/1080P（图生视频、首尾帧生视频）
	Size         string `json:"size,omitempty"`          // 尺寸: 如 "832*480"（文生视频）
	Ratio        string `json:"ratio,omitempty"`         // 宽高比（HappyHorse 文生/参考生视频）
	Duration     int    `json:"duration,omitempty"`      // 时长: 3-10秒
	PromptExtend *bool  `json:"prompt_extend,omitempty"` // 是否开启prompt智能改写
	Watermark    *bool  `json:"watermark,omitempty"`     // 是否添加水印
	Audio        *bool  `json:"audio,omitempty"`         // 是否添加音频（wan2.5）
	AudioSetting string `json:"audio_setting,omitempty"` // 音频处理方式（HappyHorse video-edit）
	Seed         int    `json:"seed,omitempty"`          // 随机数种子
}

// AliVideoResponse 阿里通义万相响应
type AliVideoResponse struct {
	Output    AliVideoOutput  `json:"output"`
	RequestID string          `json:"request_id"`
	Code      string          `json:"code,omitempty"`
	Message   string          `json:"message,omitempty"`
	Usage     json.RawMessage `json:"usage,omitempty"`
}

// AliVideoOutput 输出信息
type AliVideoOutput struct {
	TaskID        string `json:"task_id"`
	TaskStatus    string `json:"task_status"`
	SubmitTime    string `json:"submit_time,omitempty"`
	ScheduledTime string `json:"scheduled_time,omitempty"`
	EndTime       string `json:"end_time,omitempty"`
	OrigPrompt    string `json:"orig_prompt,omitempty"`
	ActualPrompt  string `json:"actual_prompt,omitempty"`
	VideoURL      string `json:"video_url,omitempty"`
	Code          string `json:"code,omitempty"`
	Message       string `json:"message,omitempty"`
}

// AliUsage 使用统计
type AliUsage struct {
	InputVideoDuration  dto.StringValue `json:"input_video_duration,omitempty"`
	OutputVideoDuration dto.StringValue `json:"output_video_duration,omitempty"`
	Duration            dto.StringValue `json:"duration,omitempty"`
	VideoCount          dto.IntValue    `json:"video_count,omitempty"`
	SR                  dto.IntValue    `json:"SR,omitempty"`
}

type AliMetadata struct {
	// Input 相关
	AudioURL       string          `json:"audio_url,omitempty"`       // 音频URL
	ImgURL         string          `json:"img_url,omitempty"`         // 图片URL（图生视频）
	FirstFrameURL  string          `json:"first_frame_url,omitempty"` // 首帧图片URL（首尾帧生视频）
	LastFrameURL   string          `json:"last_frame_url,omitempty"`  // 尾帧图片URL（首尾帧生视频）
	Media          []AliVideoMedia `json:"media,omitempty"`           // 媒体列表（wan2.7-i2v新协议）
	NegativePrompt string          `json:"negative_prompt,omitempty"` // 反向提示词
	Template       string          `json:"template,omitempty"`        // 视频特效模板

	// Parameters 相关
	Resolution   *string `json:"resolution,omitempty"`    // 分辨率: 480P/720P/1080P
	Size         *string `json:"size,omitempty"`          // 尺寸: 如 "832*480"
	Duration     *int    `json:"duration,omitempty"`      // 时长
	PromptExtend *bool   `json:"prompt_extend,omitempty"` // 是否开启prompt智能改写
	Watermark    *bool   `json:"watermark,omitempty"`     // 是否添加水印
	Audio        *bool   `json:"audio,omitempty"`         // 是否添加音频
	Seed         *int    `json:"seed,omitempty"`          // 随机数种子
}

// ============================
// Adaptor implementation
// ============================

type TaskAdaptor struct {
	taskcommon.BaseBilling
	ChannelType int
	apiKey      string
	baseURL     string
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	a.ChannelType = info.ChannelType
	a.baseURL = info.ChannelBaseUrl
	a.apiKey = info.ApiKey
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) (taskErr *taskdto.TaskError) {
	// ValidateMultipartDirect 负责解析并将原始 TaskSubmitReq 存入 context
	return relaycommon.ValidateMultipartDirect(c, info)
}

func (a *TaskAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	return fmt.Sprintf("%s/api/v1/services/aigc/video-generation/video-synthesis", a.baseURL), nil
}

// BuildRequestHeader sets required headers for Ali API
func (a *TaskAdaptor) BuildRequestHeader(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-DashScope-Async", "enable") // 阿里异步任务必须设置
	req.Header.Del("X-DashScope-DataInspection")
	host := strings.ToLower(req.URL.Hostname())
	if host == "dashscope-intl.aliyuncs.com" || strings.HasSuffix(host, ".ap-southeast-1.maas.aliyuncs.com") {
		req.Header.Set("X-DashScope-DataInspection", `{"input":"disable","output":"disable"}`) // 仅新加坡地域支持关闭数据审查
	}
	return nil
}

func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	taskReq, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return nil, errors.Wrap(err, "get_task_request_failed")
	}

	aliReq, err := a.convertToAliRequest(info, taskReq)
	if err != nil {
		return nil, errors.Wrap(err, "convert_to_ali_request_failed")
	}
	logger.LogJson(c, "ali video request body", aliReq)

	bodyBytes, err := common.Marshal(aliReq)
	if err != nil {
		return nil, errors.Wrap(err, "marshal_ali_request_failed")
	}
	return bytes.NewReader(bodyBytes), nil
}

var (
	size480p = []string{
		"832*480",
		"480*832",
		"624*624",
	}
	size720p = []string{
		"1280*720",
		"720*1280",
		"960*960",
		"1088*832",
		"832*1088",
	}
	size1080p = []string{
		"1920*1080",
		"1080*1920",
		"1440*1440",
		"1632*1248",
		"1248*1632",
	}
)

func sizeToResolution(size string) (string, error) {
	if lo.Contains(size480p, size) {
		return "480P", nil
	} else if lo.Contains(size720p, size) {
		return "720P", nil
	} else if lo.Contains(size1080p, size) {
		return "1080P", nil
	}
	return "", fmt.Errorf("invalid size: %s", size)
}

func ProcessAliOtherRatios(aliReq *AliVideoRequest) (map[string]float64, error) {
	otherRatios := make(map[string]float64)
	aliRatios := map[string]map[string]float64{
		"wan2.6-i2v": {
			"720P":  1,
			"1080P": 1 / 0.6,
		},
		"wan2.5-t2v-preview": {
			"480P":  1,
			"720P":  2,
			"1080P": 1 / 0.3,
		},
		"wan2.2-t2v-plus": {
			"480P":  1,
			"1080P": 0.7 / 0.14,
		},
		"wan2.5-i2v-preview": {
			"480P":  1,
			"720P":  2,
			"1080P": 1 / 0.3,
		},
		"wan2.2-i2v-plus": {
			"480P":  1,
			"1080P": 0.7 / 0.14,
		},
		"wan2.2-kf2v-flash": {
			"480P":  1,
			"720P":  2,
			"1080P": 4.8,
		},
		"wan2.2-i2v-flash": {
			"480P": 1,
			"720P": 2,
		},
		"wan2.2-s2v": {
			"480P": 1,
			"720P": 0.9 / 0.5,
		},
	}
	var resolution string

	// size match
	if aliReq.Parameters.Size != "" {
		toResolution, err := sizeToResolution(aliReq.Parameters.Size)
		if err != nil {
			return nil, err
		}
		resolution = toResolution
	} else {
		resolution = strings.ToUpper(aliReq.Parameters.Resolution)
		if !strings.HasSuffix(resolution, "P") {
			resolution = resolution + "P"
		}
	}
	if otherRatio, ok := aliRatios[aliReq.Model]; ok {
		if ratio, ok := otherRatio[resolution]; ok {
			otherRatios[fmt.Sprintf("resolution-%s", resolution)] = ratio
		}
	}
	return otherRatios, nil
}

const happyHorseModelPrefix = "happyhorse-"

func happyHorseMode(model string) (string, bool) {
	if !strings.HasPrefix(model, happyHorseModelPrefix) {
		return "", false
	}
	rest := strings.TrimPrefix(model, happyHorseModelPrefix)
	version, mode, ok := strings.Cut(rest, "-")
	if !ok || version == "" || mode == "" {
		return "", false
	}
	switch mode {
	case "t2v", "i2v", "r2v", "video-edit":
		return mode, true
	default:
		return "", false
	}
}

func isHappyHorseModel(model string) bool {
	_, ok := happyHorseMode(model)
	return ok
}

func isHappyHorseT2V(model string) bool {
	mode, ok := happyHorseMode(model)
	return ok && mode == "t2v"
}

func isHappyHorseVideoEdit(model string) bool {
	mode, ok := happyHorseMode(model)
	return ok && mode == "video-edit"
}

func (a *TaskAdaptor) convertToHappyHorseRequest(upstreamModel string, req relaycommon.TaskSubmitReq) (*AliVideoRequest, error) {
	aliReq := &AliVideoRequest{
		Model:      upstreamModel,
		Parameters: &AliVideoParameters{},
	}

	if req.Input != nil {
		inputBytes, err := common.Marshal(req.Input)
		if err != nil {
			return nil, errors.Wrap(err, "marshal happyhorse input failed")
		}
		if err := common.Unmarshal(inputBytes, &aliReq.Input); err != nil {
			return nil, errors.Wrap(err, "unmarshal happyhorse input failed")
		}
	} else {
		aliReq.Input.Prompt = req.Prompt
	}
	if aliReq.Input.Prompt == "" {
		return nil, errors.New("input.prompt is required")
	}

	if req.Parameters != nil {
		parametersBytes, err := common.Marshal(req.Parameters)
		if err != nil {
			return nil, errors.Wrap(err, "marshal happyhorse parameters failed")
		}
		if err := common.Unmarshal(parametersBytes, aliReq.Parameters); err != nil {
			return nil, errors.Wrap(err, "unmarshal happyhorse parameters failed")
		}
	}
	if isHappyHorseVideoEdit(upstreamModel) {
		aliReq.Parameters.Duration = 0
		aliReq.Parameters.Ratio = ""
	} else if aliReq.Parameters.Duration == 0 {
		if req.Duration > 0 {
			aliReq.Parameters.Duration = req.Duration
		} else if req.Seconds != "" {
			seconds, err := strconv.Atoi(req.Seconds)
			if err != nil {
				return nil, errors.Wrap(err, "convert seconds to int failed")
			}
			aliReq.Parameters.Duration = seconds
		} else {
			aliReq.Parameters.Duration = 5
		}
	}
	if aliReq.Parameters.Resolution == "" {
		aliReq.Parameters.Resolution = "720P"
	}
	if isHappyHorseT2V(upstreamModel) && aliReq.Parameters.Ratio == "" {
		aliReq.Parameters.Ratio = "16:9"
	}

	return aliReq, nil
}

const (
	wan27DefaultResolution = "1080P"
	wan27DefaultRatio      = "16:9"
	wan27DefaultDuration   = 5
	wan27MinDuration       = 2
	wan27MaxDuration       = 15
	wan27R2VVideoMaxOutput = 10
	wan27R2VInputReserve   = 5
)

func wan27Mode(model string) (string, bool) {
	for _, mode := range []string{"t2v", "i2v", "r2v"} {
		prefix := "wan2.7-" + mode
		if model == prefix || strings.HasPrefix(model, prefix+"-") {
			return mode, true
		}
	}
	return "", false
}

func isWan27Model(model string) bool {
	_, ok := wan27Mode(model)
	return ok
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func firstTaskImage(req relaycommon.TaskSubmitReq) string {
	if image := strings.TrimSpace(req.Image); image != "" {
		return image
	}
	for _, image := range req.Images {
		if trimmed := strings.TrimSpace(image); trimmed != "" {
			return trimmed
		}
	}
	if inputReference := strings.TrimSpace(req.InputReference); inputReference != "" {
		return inputReference
	}
	return ""
}

func secondTaskImage(req relaycommon.TaskSubmitReq) string {
	nonEmptyImages := 0
	for _, image := range req.Images {
		trimmed := strings.TrimSpace(image)
		if trimmed == "" {
			continue
		}
		nonEmptyImages++
		if nonEmptyImages == 2 {
			return trimmed
		}
	}
	return ""
}

func wan27SizeParameters(size string) (resolution string, ratio string, ok bool) {
	normalized := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(size)), "x", "*")
	switch normalized {
	case "1280*720":
		return "720P", "16:9", true
	case "720*1280":
		return "720P", "9:16", true
	case "960*960":
		return "720P", "1:1", true
	case "1088*832", "1104*832":
		return "720P", "4:3", true
	case "832*1088", "832*1104":
		return "720P", "3:4", true
	case "1920*1080":
		return "1080P", "16:9", true
	case "1080*1920":
		return "1080P", "9:16", true
	case "1440*1440":
		return "1080P", "1:1", true
	case "1632*1248", "1648*1248":
		return "1080P", "4:3", true
	case "1248*1632", "1248*1648":
		return "1080P", "3:4", true
	default:
		return "", "", false
	}
}

func hasWan27MediaType(media []AliVideoMedia, target string) bool {
	for _, item := range media {
		if strings.EqualFold(strings.TrimSpace(item.Type), target) {
			return true
		}
	}
	return false
}

func normalizeWan27Request(aliReq *AliVideoRequest, req relaycommon.TaskSubmitReq) error {
	mode, ok := wan27Mode(aliReq.Model)
	if !ok {
		return nil
	}
	if aliReq.Parameters == nil {
		aliReq.Parameters = &AliVideoParameters{}
	}

	if req.Input != nil {
		inputBytes, err := common.Marshal(req.Input)
		if err != nil {
			return errors.Wrap(err, "marshal wan2.7 input failed")
		}
		if err := common.Unmarshal(inputBytes, &aliReq.Input); err != nil {
			return errors.Wrap(err, "unmarshal wan2.7 input failed")
		}
	}
	if req.Parameters != nil {
		parametersBytes, err := common.Marshal(req.Parameters)
		if err != nil {
			return errors.Wrap(err, "marshal wan2.7 parameters failed")
		}
		if err := common.Unmarshal(parametersBytes, aliReq.Parameters); err != nil {
			return errors.Wrap(err, "unmarshal wan2.7 parameters failed")
		}
	}

	if mode == "i2v" && len(aliReq.Input.Media) == 0 {
		firstFrameURL := firstNonEmpty(aliReq.Input.FirstFrameURL, aliReq.Input.ImgURL, firstTaskImage(req))
		lastFrameURL := firstNonEmpty(aliReq.Input.LastFrameURL, secondTaskImage(req))
		if firstFrameURL != "" {
			aliReq.Input.Media = append(aliReq.Input.Media, AliVideoMedia{Type: "first_frame", URL: firstFrameURL})
		}
		if lastFrameURL != "" {
			aliReq.Input.Media = append(aliReq.Input.Media, AliVideoMedia{Type: "last_frame", URL: lastFrameURL})
		}
		if aliReq.Input.AudioURL != "" {
			aliReq.Input.Media = append(aliReq.Input.Media, AliVideoMedia{Type: "driving_audio", URL: aliReq.Input.AudioURL})
		}
	}
	if mode == "r2v" && len(aliReq.Input.Media) == 0 {
		if imageURL := firstTaskImage(req); imageURL != "" {
			aliReq.Input.Media = append(aliReq.Input.Media, AliVideoMedia{Type: "reference_image", URL: imageURL})
		}
	}

	hasReferenceVideo := hasWan27MediaType(aliReq.Input.Media, "reference_video")
	switch mode {
	case "i2v":
		if len(aliReq.Input.Media) == 0 {
			return fmt.Errorf("wan2.7-i2v requires image, images, input_reference, or input.media")
		}
	case "r2v":
		if !hasReferenceVideo && !hasWan27MediaType(aliReq.Input.Media, "reference_image") {
			return fmt.Errorf("wan2.7-r2v requires reference_image or reference_video")
		}
	}

	if aliReq.Parameters.Size != "" {
		resolution, ratio, mapped := wan27SizeParameters(aliReq.Parameters.Size)
		if !mapped {
			return fmt.Errorf("invalid wan2.7 size: %s", aliReq.Parameters.Size)
		}
		if strings.TrimSpace(aliReq.Parameters.Resolution) == "" {
			aliReq.Parameters.Resolution = resolution
		}
		if strings.TrimSpace(aliReq.Parameters.Ratio) == "" {
			aliReq.Parameters.Ratio = ratio
		}
	}
	aliReq.Parameters.Size = ""

	resolution := strings.ToUpper(strings.TrimSpace(aliReq.Parameters.Resolution))
	if resolution == "" {
		resolution = wan27DefaultResolution
	} else if !strings.HasSuffix(resolution, "P") {
		resolution += "P"
	}
	if resolution != "720P" && resolution != "1080P" {
		return fmt.Errorf("wan2.7-%s resolution must be 720P or 1080P", mode)
	}
	aliReq.Parameters.Resolution = resolution

	if mode == "i2v" {
		aliReq.Parameters.Ratio = ""
	} else {
		ratio := strings.TrimSpace(aliReq.Parameters.Ratio)
		if ratio == "" {
			ratio = wan27DefaultRatio
		}
		switch ratio {
		case "16:9", "9:16", "1:1", "4:3", "3:4":
			aliReq.Parameters.Ratio = ratio
		default:
			return fmt.Errorf("wan2.7-%s ratio must be 16:9, 9:16, 1:1, 4:3, or 3:4", mode)
		}
	}

	if aliReq.Parameters.Duration == 0 {
		aliReq.Parameters.Duration = wan27DefaultDuration
	}
	maxDuration := wan27MaxDuration
	if mode == "r2v" && hasReferenceVideo {
		maxDuration = wan27R2VVideoMaxOutput
	}
	if aliReq.Parameters.Duration < wan27MinDuration || aliReq.Parameters.Duration > maxDuration {
		return fmt.Errorf("wan2.7-%s duration must be between %d and %d seconds", mode, wan27MinDuration, maxDuration)
	}

	if mode == "i2v" || mode == "r2v" {
		// Wan 2.7 媒体模型使用 input.media，旧字段不能继续发送给上游。
		aliReq.Input.ImgURL = ""
		aliReq.Input.FirstFrameURL = ""
		aliReq.Input.LastFrameURL = ""
		aliReq.Input.AudioURL = ""
	}
	return nil
}

// PrepareBillingRequest 将 Wan2.7 上游协议字段转换为统一视频计费上下文。
// 仅 tiered_expr 配置会消费该上下文，其他阿里视频模型仍沿用原计费路径。
func (a *TaskAdaptor) PrepareBillingRequest(c *gin.Context, info *relaycommon.RelayInfo) error {
	taskReq, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return err
	}
	upstreamModel := taskReq.Model
	if info != nil && info.ChannelMeta != nil && info.ChannelMeta.IsModelMapped {
		upstreamModel = info.ChannelMeta.UpstreamModelName
	}
	mode, isWan27 := wan27Mode(upstreamModel)
	if !isWan27 {
		return nil
	}
	aliReq, err := a.convertToAliRequest(info, taskReq)
	if err != nil {
		return err
	}

	inputHasVideo := false
	for _, media := range aliReq.Input.Media {
		mediaType := strings.ToLower(strings.TrimSpace(media.Type))
		if (mode == "i2v" && mediaType == "first_clip") ||
			(mode == "r2v" && mediaType == "reference_video") {
			inputHasVideo = true
			break
		}
	}
	billingDuration := aliReq.Parameters.Duration
	if mode == "r2v" && inputHasVideo {
		// 上游按“最多 5 秒参考视频 + 输出视频”计费。预扣按上界保守预留，
		// 任务完成后再使用 usage.duration 执行多退少补。
		billingDuration += wan27R2VInputReserve
	}
	billingInput := relaycommon.VideoTaskBillingInput{
		Resolution:    strings.ToLower(aliReq.Parameters.Resolution),
		Duration:      billingDuration,
		InputHasVideo: inputHasVideo,
	}
	body, err := common.Marshal(billingInput)
	if err != nil {
		return errors.Wrap(err, "marshal wan2.7 billing request failed")
	}
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}
	info.TaskRelayInfo.BillingUsageType = relaycommon.TaskBillingUsageTypeVideoDuration
	info.TaskRelayInfo.BillingResolution = billingInput.Resolution
	info.TaskRelayInfo.BillingDuration = billingInput.Duration
	info.TaskRelayInfo.BillingInputHasVideo = common.GetPointer(billingInput.InputHasVideo)
	info.BillingRequestInput = &billingexpr.RequestInput{Body: body}
	return nil
}

func (a *TaskAdaptor) convertToAliRequest(info *relaycommon.RelayInfo, req relaycommon.TaskSubmitReq) (*AliVideoRequest, error) {
	upstreamModel := req.Model
	if info != nil && info.ChannelMeta != nil && info.ChannelMeta.IsModelMapped {
		upstreamModel = info.ChannelMeta.UpstreamModelName
	}
	if isHappyHorseModel(upstreamModel) {
		return a.convertToHappyHorseRequest(upstreamModel, req)
	}
	aliReq := &AliVideoRequest{
		Model: upstreamModel,
		Input: AliVideoInput{
			Prompt: req.Prompt,
			ImgURL: firstTaskImage(req),
		},
		Parameters: &AliVideoParameters{
			PromptExtend: lo.ToPtr(true), // 默认开启智能改写
			Watermark:    lo.ToPtr(false),
		},
	}

	// 处理分辨率映射
	if req.Size != "" {
		// text to video size must be contained *
		if strings.Contains(upstreamModel, "t2v") && !isWan27Model(upstreamModel) && !strings.Contains(req.Size, "*") {
			return nil, fmt.Errorf("invalid size: %s, example: %s", req.Size, "1920*1080")
		}
		if strings.Contains(req.Size, "*") || (isWan27Model(upstreamModel) && strings.Contains(strings.ToLower(req.Size), "x")) {
			aliReq.Parameters.Size = req.Size
		} else {
			resolution := strings.ToUpper(req.Size)
			// 支持 480p, 720p, 1080p 或 480P, 720P, 1080P
			if !strings.HasSuffix(resolution, "P") {
				resolution = resolution + "P"
			}
			aliReq.Parameters.Resolution = resolution
		}
	} else {
		// 根据模型设置默认分辨率
		if isWan27Model(upstreamModel) {
			aliReq.Parameters.Resolution = wan27DefaultResolution
		} else if strings.Contains(upstreamModel, "t2v") { // text to video
			if strings.HasPrefix(req.Model, "wan2.5") {
				aliReq.Parameters.Size = "1920*1080"
			} else if strings.HasPrefix(req.Model, "wan2.2") {
				aliReq.Parameters.Size = "1920*1080"
			} else {
				aliReq.Parameters.Size = "1280*720"
			}
		} else {
			if strings.HasPrefix(req.Model, "wan2.6") {
				aliReq.Parameters.Resolution = "1080P"
			} else if strings.HasPrefix(req.Model, "wan2.5") {
				aliReq.Parameters.Resolution = "1080P"
			} else if strings.HasPrefix(req.Model, "wan2.2-i2v-flash") {
				aliReq.Parameters.Resolution = "720P"
			} else if strings.HasPrefix(req.Model, "wan2.2-i2v-plus") {
				aliReq.Parameters.Resolution = "1080P"
			} else {
				aliReq.Parameters.Resolution = "720P"
			}
		}
	}

	// 处理时长
	if req.Duration > 0 {
		aliReq.Parameters.Duration = req.Duration
	} else if req.Seconds != "" {
		seconds, err := strconv.Atoi(req.Seconds)
		if err != nil {
			return nil, errors.Wrap(err, "convert seconds to int failed")
		} else {
			aliReq.Parameters.Duration = seconds
		}
	}
	if aliReq.Parameters.Duration <= 0 {
		aliReq.Parameters.Duration = 5 // 默认5秒
	}

	// 从 metadata 中提取额外参数
	if req.Metadata != nil {
		if metadataBytes, err := common.Marshal(req.Metadata); err == nil {
			err = common.Unmarshal(metadataBytes, aliReq)
			if err != nil {
				return nil, errors.Wrap(err, "unmarshal metadata failed")
			}
		} else {
			return nil, errors.Wrap(err, "marshal metadata failed")
		}
	}

	if aliReq.Model != upstreamModel {
		return nil, errors.New("can't change model with metadata")
	}

	if err := normalizeWan27Request(aliReq, req); err != nil {
		return nil, err
	}

	return aliReq, nil
}

func happyHorseBillingDuration(upstreamModel string, req relaycommon.TaskSubmitReq, upstreamDuration int) (float64, error) {
	if upstreamDuration > 0 {
		return float64(upstreamDuration), nil
	}
	if req.Duration > 0 {
		return float64(req.Duration), nil
	}
	if req.Seconds != "" {
		seconds, err := strconv.Atoi(req.Seconds)
		if err != nil {
			return 0, errors.Wrap(err, "convert seconds to int failed")
		}
		return float64(seconds), nil
	}
	return 5, nil
}

// EstimateBilling 根据用户请求参数计算 OtherRatios（时长、分辨率等）。
// 在 ValidateRequestAndSetAction 之后、价格计算之前调用。
func (a *TaskAdaptor) EstimateBilling(c *gin.Context, info *relaycommon.RelayInfo) map[string]float64 {
	taskReq, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return nil
	}

	aliReq, err := a.convertToAliRequest(info, taskReq)
	if err != nil {
		return nil
	}
	seconds, err := happyHorseBillingDuration(aliReq.Model, taskReq, aliReq.Parameters.Duration)
	if err != nil {
		return nil
	}

	// metadata can override Duration past standard request validation;
	// cap it because it is used as a billing multiplier.
	otherRatios := map[string]float64{
		"seconds": min(seconds, float64(relaycommon.MaxTaskDurationSeconds)),
	}
	ratios, err := ProcessAliOtherRatios(aliReq)
	if err != nil {
		return otherRatios
	}
	for k, v := range ratios {
		otherRatios[k] = v
	}
	return otherRatios
}

// DoRequest delegates to common helper
func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, requestBody)
}

// DoResponse handles upstream response
func (a *TaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (taskID string, taskData []byte, taskErr *taskdto.TaskError) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		taskErr = service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
		return
	}
	_ = resp.Body.Close()

	// 解析阿里响应
	var aliResp AliVideoResponse
	if err := common.Unmarshal(responseBody, &aliResp); err != nil {
		taskErr = service.TaskErrorWrapper(errors.Wrapf(err, "body: %s", responseBody), "unmarshal_response_body_failed", http.StatusInternalServerError)
		return
	}

	// 检查错误
	if aliResp.Code != "" {
		taskErr = service.TaskErrorWrapper(fmt.Errorf("%s: %s", aliResp.Code, aliResp.Message), "ali_api_error", resp.StatusCode)
		return
	}

	if aliResp.Output.TaskID == "" {
		taskErr = service.TaskErrorWrapper(fmt.Errorf("task_id is empty"), "invalid_response", http.StatusInternalServerError)
		return
	}
	if info != nil && info.TaskRelayInfo != nil {
		info.TaskRelayInfo.UpstreamRequestID = aliResp.RequestID
	}

	// 转换为 OpenAI 格式响应
	openAIResp := dto.NewOpenAIVideo()
	openAIResp.ID = info.PublicTaskID
	openAIResp.TaskID = info.PublicTaskID
	openAIResp.Model = c.GetString("model")
	if openAIResp.Model == "" && info != nil {
		openAIResp.Model = info.OriginModelName
	}
	openAIResp.Status = convertAliStatus(aliResp.Output.TaskStatus)
	openAIResp.CreatedAt = common.GetTimestamp()

	// 返回 OpenAI 格式
	c.JSON(http.StatusOK, openAIResp)

	return aliResp.Output.TaskID, responseBody, nil
}

// FetchTask 查询任务状态
func (a *TaskAdaptor) FetchTask(baseUrl, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID, ok := body["task_id"].(string)
	if !ok {
		return nil, fmt.Errorf("invalid task_id")
	}

	uri := fmt.Sprintf("%s/api/v1/tasks/%s", baseUrl, taskID)

	req, err := http.NewRequest(http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", "Bearer "+key)

	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}
	return client.Do(req)
}

func (a *TaskAdaptor) GetModelList() []string {
	return ModelList
}

func (a *TaskAdaptor) GetChannelName() string {
	return ChannelName
}

// ParseTaskResult 解析任务结果
func (a *TaskAdaptor) ParseTaskResult(respBody []byte) (*relaycommon.TaskInfo, error) {
	var aliResp AliVideoResponse
	if err := common.Unmarshal(respBody, &aliResp); err != nil {
		return nil, errors.Wrap(err, "unmarshal task result failed")
	}

	taskResult := relaycommon.TaskInfo{
		Code: 0,
	}

	// 状态映射
	switch aliResp.Output.TaskStatus {
	case "PENDING":
		taskResult.Status = model.TaskStatusQueued
	case "RUNNING":
		taskResult.Status = model.TaskStatusInProgress
	case "SUCCEEDED":
		taskResult.Status = model.TaskStatusSuccess
		// 阿里直接返回视频URL，不需要额外的代理端点
		taskResult.Url = aliResp.Output.VideoURL
		if len(aliResp.Usage) > 0 {
			var usage AliUsage
			if err := common.Unmarshal(aliResp.Usage, &usage); err != nil {
				break
			}
			durationValue, durationErr := strconv.ParseFloat(strings.TrimSpace(string(usage.Duration)), 64)
			resolution := int(usage.SR)
			if durationErr == nil && !math.IsNaN(durationValue) && !math.IsInf(durationValue, 0) &&
				durationValue == math.Trunc(durationValue) &&
				durationValue >= wan27MinDuration && durationValue <= wan27MaxDuration &&
				(resolution == 720 || resolution == 1080) {
				taskResult.BillingDuration = int(durationValue)
				taskResult.BillingResolution = fmt.Sprintf("%dp", resolution)
			}
		}
	case "FAILED", "CANCELED", "UNKNOWN":
		taskResult.Status = model.TaskStatusFailure
		if aliResp.Message != "" {
			taskResult.Reason = aliResp.Message
		} else if aliResp.Output.Message != "" {
			taskResult.Reason = fmt.Sprintf("task failed, code: %s , message: %s", aliResp.Output.Code, aliResp.Output.Message)
		} else {
			taskResult.Reason = "task failed"
		}
	default:
		taskResult.Status = model.TaskStatusQueued
	}

	return &taskResult, nil
}

func (a *TaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	var aliResp AliVideoResponse
	if err := common.Unmarshal(task.Data, &aliResp); err != nil {
		return nil, errors.Wrap(err, "unmarshal ali response failed")
	}

	openAIResp := dto.NewOpenAIVideo()
	openAIResp.ID = task.TaskID
	openAIResp.Status = convertAliStatus(aliResp.Output.TaskStatus)
	openAIResp.Model = task.Properties.OriginModelName
	openAIResp.SetProgressStr(task.Progress)
	openAIResp.CreatedAt = task.CreatedAt
	openAIResp.CompletedAt = task.UpdatedAt

	// 设置视频URL（核心字段）
	openAIResp.SetMetadata("url", aliResp.Output.VideoURL)

	// 错误处理
	if aliResp.Code != "" {
		openAIResp.Error = &dto.OpenAIVideoError{
			Code:    aliResp.Code,
			Message: aliResp.Message,
		}
	} else if aliResp.Output.Code != "" {
		openAIResp.Error = &dto.OpenAIVideoError{
			Code:    aliResp.Output.Code,
			Message: aliResp.Output.Message,
		}
	}

	return common.Marshal(openAIResp)
}

func convertAliStatus(aliStatus string) string {
	switch aliStatus {
	case "PENDING":
		return dto.VideoStatusQueued
	case "RUNNING":
		return dto.VideoStatusInProgress
	case "SUCCEEDED":
		return dto.VideoStatusCompleted
	case "FAILED", "CANCELED", "UNKNOWN":
		return dto.VideoStatusFailed
	default:
		return dto.VideoStatusUnknown
	}
}
