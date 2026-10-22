package ali

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

func oaiImage2AliImageRequest(info *relaycommon.RelayInfo, request dto.ImageRequest, isSync bool) (*AliImageRequest, error) {
	var imageRequest AliImageRequest
	imageRequest.Model = request.Model
	imageRequest.ResponseFormat = request.ResponseFormat
	imageRequest.Parameters = AliImageParameters{
		Size:      strings.ReplaceAll(request.Size, "x", "*"),
		Watermark: request.Watermark,
	}
	if request.Extra != nil {
		if val, ok := request.Extra["parameters"]; ok {
			imageRequest.Parameters = AliImageParameters{}
			err := common.Unmarshal(val, &imageRequest.Parameters)
			if err != nil {
				return nil, fmt.Errorf("invalid parameters field: %w", err)
			}
			// Direct adaptor callers can bypass ingress validation. Reuse the
			// decoded provider scalars and the same quantity validation below.
			if request.BillingParameters == nil {
				request.BillingParameters = &dto.ImageBillingParameters{
					N: imageRequest.Parameters.N, PromptExtend: imageRequest.Parameters.PromptExtend,
				}
			}
		}
		if val, ok := request.Extra["input"]; ok {
			err := common.Unmarshal(val, &imageRequest.Input)
			if err != nil {
				return nil, fmt.Errorf("invalid input field: %w", err)
			}
		}
	}
	openAIImages, err := parseOpenAIImageInputs(request.Image)
	if err != nil {
		return nil, invalidOpenAIImageInput(err)
	}
	if len(openAIImages) > 0 {
		upstreamModel := info.UpstreamModelName
		if upstreamModel == "" {
			upstreamModel = request.Model
		}
		imageLimit := qwenImageMaxInputCount(upstreamModel)
		if imageLimit == 0 {
			return nil, invalidOpenAIImageInput(errors.New("image input is only supported for Qwen Image 3.0 and 2.1 models"))
		}
		if !isSync {
			return nil, invalidOpenAIImageInput(errors.New("Qwen Image input images require synchronous generation"))
		}
		if len(openAIImages) > imageLimit {
			return nil, invalidOpenAIImageInput(fmt.Errorf("model %s accepts at most %d input images", upstreamModel, imageLimit))
		}
		if imageRequest.Input != nil {
			return nil, invalidOpenAIImageInput(errors.New("image and input cannot both be specified"))
		}

		content := make([]AliMediaContent, 0, len(openAIImages)+1)
		for _, image := range openAIImages {
			content = append(content, AliMediaContent{Image: image})
		}
		content = append(content, AliMediaContent{Text: request.Prompt})
		imageRequest.Input = AliImageInput{
			Messages: []AliMessage{{Role: "user", Content: content}},
		}
	}

	count, err := request.ImageCount(true)
	if err != nil {
		return nil, err
	}
	imageRequest.Parameters.N = common.GetPointer(uint(count))
	if request.BillingParameters != nil {
		imageRequest.Parameters.PromptExtend = request.BillingParameters.PromptExtend
	}
	if info.TieredBillingSnapshot == nil {
		info.PriceData.AddOtherRatio("n", float64(count))
		if strings.Contains(request.Model, "z-image") && imageRequest.Parameters.PromptExtendValue() {
			info.PriceData.AddOtherRatio("prompt_extend", common.ZImagePromptExtendMultiplier)
		}
	}

	// 同步图片模型和异步图片模型请求格式不一样
	if isSync {
		if imageRequest.Input == nil {
			imageRequest.Input = AliImageInput{
				Messages: []AliMessage{
					{
						Role: "user",
						Content: []AliMediaContent{
							{
								Text: request.Prompt,
							},
						},
					},
				},
			}
		}
	} else {
		if imageRequest.Input == nil {
			imageRequest.Input = AliImageInput{
				Prompt: request.Prompt,
			}
		}
	}

	return &imageRequest, nil
}

// parseOpenAIImageInputs 解析 OpenAI 兼容协议的 image 字段，保留单图或多图顺序。
func parseOpenAIImageInputs(raw []byte) ([]string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, nil
	}

	if strings.HasPrefix(trimmed, `"`) {
		var image string
		if err := common.Unmarshal([]byte(trimmed), &image); err != nil {
			return nil, fmt.Errorf("invalid image field: %w", err)
		}
		image = strings.TrimSpace(image)
		if image == "" {
			return nil, errors.New("image must not be empty")
		}
		return []string{image}, nil
	}

	if strings.HasPrefix(trimmed, "[") {
		var images []string
		if err := common.Unmarshal([]byte(trimmed), &images); err != nil {
			return nil, fmt.Errorf("invalid image array: %w", err)
		}
		if len(images) == 0 {
			return nil, errors.New("image array must contain at least one image")
		}
		for index := range images {
			images[index] = strings.TrimSpace(images[index])
			if images[index] == "" {
				return nil, fmt.Errorf("image[%d] must not be empty", index)
			}
		}
		return images, nil
	}

	return nil, errors.New("image must be a URL or Base64 string, or an array of them")
}

func qwenImageMaxInputCount(modelName string) int {
	modelName = strings.ToLower(strings.TrimSpace(modelName))
	switch {
	case strings.Contains(modelName, "qwen-image-3.0"):
		return 3
	case strings.Contains(modelName, "qwen-image-2.1"):
		return 10
	default:
		return 0
	}
}

func invalidOpenAIImageInput(err error) error {
	return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}

func getImageBase64sFromForm(c *gin.Context, fieldName string) ([]string, error) {
	mf := c.Request.MultipartForm
	if mf == nil {
		if _, err := c.MultipartForm(); err != nil {
			return nil, fmt.Errorf("failed to parse image edit form request: %w", err)
		}
		mf = c.Request.MultipartForm
	}

	var imageFiles []*multipart.FileHeader
	var exists bool

	// First check for standard "image" field
	if imageFiles, exists = mf.File["image"]; !exists || len(imageFiles) == 0 {
		// If not found, check for "image[]" field
		if imageFiles, exists = mf.File["image[]"]; !exists || len(imageFiles) == 0 {
			// If still not found, iterate through all fields to find any that start with "image["
			foundArrayImages := false
			for fieldName, files := range mf.File {
				if strings.HasPrefix(fieldName, "image[") && len(files) > 0 {
					foundArrayImages = true
					imageFiles = append(imageFiles, files...)
				}
			}

			// If no image fields found at all
			if !foundArrayImages && (len(imageFiles) == 0) {
				return nil, errors.New("image is required")
			}
		}
	}

	if len(imageFiles) == 0 {
		return nil, errors.New("image is required")
	}

	//if len(imageFiles) > 1 {
	//	return nil, errors.New("only one image is supported for qwen edit")
	//}

	// 获取base64编码的图片
	var imageBase64s []string
	for _, file := range imageFiles {
		image, err := file.Open()
		if err != nil {
			return nil, errors.New("failed to open image file")
		}

		// 读取文件内容
		imageData, err := io.ReadAll(image)
		if err != nil {
			return nil, errors.New("failed to read image file")
		}

		// 获取MIME类型
		mimeType := http.DetectContentType(imageData)

		// 编码为base64
		base64Data := base64.StdEncoding.EncodeToString(imageData)

		// 构造data URL格式
		dataURL := fmt.Sprintf("data:%s;base64,%s", mimeType, base64Data)
		imageBase64s = append(imageBase64s, dataURL)
		image.Close()
	}
	return imageBase64s, nil
}

func oaiFormEdit2AliImageEdit(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (*AliImageRequest, error) {
	count, err := request.ImageCount(true)
	if err != nil {
		return nil, err
	}
	var imageRequest AliImageRequest
	imageRequest.Model = request.Model
	imageRequest.ResponseFormat = request.ResponseFormat

	imageBase64s, err := getImageBase64sFromForm(c, "image")
	if err != nil {
		return nil, fmt.Errorf("get image base64s from form failed: %w", err)
	}
	//dto.MediaContent{}
	mediaContents := make([]AliMediaContent, len(imageBase64s))
	for i, b64 := range imageBase64s {
		mediaContents[i] = AliMediaContent{
			Image: b64,
		}
	}
	mediaContents = append(mediaContents, AliMediaContent{
		Text: request.Prompt,
	})
	imageRequest.Input = AliImageInput{
		Messages: []AliMessage{
			{
				Role:    "user",
				Content: mediaContents,
			},
		},
	}
	imageRequest.Parameters = AliImageParameters{
		N:         common.GetPointer(uint(count)),
		Watermark: request.Watermark,
	}
	if request.BillingParameters != nil {
		imageRequest.Parameters.PromptExtend = request.BillingParameters.PromptExtend
	}
	return &imageRequest, nil
}

func updateTask(info *relaycommon.RelayInfo, taskID string) (*AliResponse, error, []byte) {
	url := fmt.Sprintf("%s/api/v1/tasks/%s", info.ChannelBaseUrl, taskID)

	var aliResponse AliResponse

	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return &aliResponse, err, nil
	}

	req.Header.Set("Authorization", "Bearer "+info.ApiKey)

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		common.SysLog("updateTask client.Do err: " + err.Error())
		return &aliResponse, err, nil
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(resp.Body)

	var response AliResponse
	err = common.Unmarshal(responseBody, &response)
	if err != nil {
		common.SysLog("updateTask NewDecoder err: " + err.Error())
		return &aliResponse, err, nil
	}

	return &response, nil, responseBody
}

func asyncTaskWait(c *gin.Context, info *relaycommon.RelayInfo, taskID string) (*AliResponse, []byte, error) {
	waitSeconds := 10
	step := 0
	maxStep := 20

	var taskResponse AliResponse
	var responseBody []byte

	time.Sleep(time.Duration(5) * time.Second)

	for {
		logger.LogDebug(c, "asyncTaskWait step %d/%d, wait %d seconds", step, maxStep, waitSeconds)
		step++
		rsp, err, body := updateTask(info, taskID)
		responseBody = body
		if err != nil {
			logger.LogWarn(c, "asyncTaskWait UpdateTask err: "+err.Error())
			time.Sleep(time.Duration(waitSeconds) * time.Second)
			continue
		}

		if rsp.Output.TaskStatus == "" {
			return &taskResponse, responseBody, nil
		}

		switch rsp.Output.TaskStatus {
		case "FAILED":
			fallthrough
		case "CANCELED":
			fallthrough
		case "SUCCEEDED":
			fallthrough
		case "UNKNOWN":
			return rsp, responseBody, nil
		}
		if step >= maxStep {
			break
		}
		time.Sleep(time.Duration(waitSeconds) * time.Second)
	}

	return nil, nil, fmt.Errorf("aliAsyncTaskWait timeout")
}

func responseAli2OpenAIImage(c *gin.Context, response *AliResponse, originBody []byte, info *relaycommon.RelayInfo, responseFormat string) *dto.ImageResponse {
	imageResponse := dto.ImageResponse{
		Created: info.StartTime.Unix(),
	}

	if len(response.Output.Results) > 0 {
		imageResponse.Data = response.Output.ResultToOpenAIImageDate(c, responseFormat)
	} else if len(response.Output.Choices) > 0 {
		imageResponse.Data = response.Output.ChoicesToOpenAIImageDate(c, responseFormat)
	}

	imageResponse.Metadata = originBody
	return &imageResponse
}

// buildAliImageUsage 将阿里图片响应中的实际用量转换为平台统一结算口径。
// 上游既未返回已知档位也未返回有效尺寸时按高档结算，避免响应字段缺失造成少计费。
func buildAliImageUsage(info *relaycommon.RelayInfo, aliUsage AliUsage, fallbackOutputCount int) *dto.Usage {
	usage := &dto.Usage{
		PromptTokens:     aliUsage.InputTokens,
		CompletionTokens: aliUsage.OutputTokens,
		TotalTokens:      aliUsage.TotalTokens,
	}
	if info == nil || info.TieredBillingSnapshot == nil {
		return usage
	}
	usedVars := billingexpr.UsedVars(info.TieredBillingSnapshot.ExprString)
	if !usedVars["in_img"] && !usedVars["out_img"] && !usedVars["out_img_large"] {
		return usage
	}

	inputCount := min(max(info.TieredBillingSnapshot.EstimatedInputImages, 0), dto.MaxImageN)
	if aliUsage.InputImageCount != nil {
		inputCount = min(max(*aliUsage.InputImageCount, 0), dto.MaxImageN)
	}

	outputCount := min(max(fallbackOutputCount, 0), dto.MaxImageN)
	if aliUsage.ImageCount > 0 {
		outputCount = min(aliUsage.ImageCount, dto.MaxImageN)
	}
	if aliUsage.OutputImageCount != nil {
		// 官方字段是权威口径，明确返回 0 时不能按响应图片或预估数量收费。
		outputCount = min(max(*aliUsage.OutputImageCount, 0), dto.MaxImageN)
	}

	details := &dto.ImageBillingUsage{
		InputCount:       inputCount,
		OutputCount:      outputCount,
		LargeOutputCount: outputCount,
	}
	if outputCount > 0 {
		tierKnown := false
		normalizedType := strings.ToLower(strings.TrimSpace(aliUsage.OutputImageType))
		switch {
		case strings.HasSuffix(normalizedType, "_1k"), strings.HasSuffix(normalizedType, "_1.5k"):
			details.LargeOutputCount = 0
			tierKnown = true
		case strings.HasSuffix(normalizedType, "_2k"), strings.HasSuffix(normalizedType, "_3k"), strings.HasSuffix(normalizedType, "_4k"):
			tierKnown = true
		}

		if aliUsage.OutputWidth != nil && aliUsage.OutputHeight != nil &&
			*aliUsage.OutputWidth > 0 && *aliUsage.OutputHeight > 0 {
			size := fmt.Sprintf("%dx%d", *aliUsage.OutputWidth, *aliUsage.OutputHeight)
			large, known := dto.IsLargeImageSize(size)
			if known && large {
				// 档位和像素冲突时按高档处理，避免异常上游数据造成少计费。
				details.LargeOutputCount = outputCount
			} else if known && !tierKnown {
				details.LargeOutputCount = 0
			}
			for range outputCount {
				details.OutputSizes = append(details.OutputSizes, size)
			}
		}
	}
	usage.ImageBilling = details
	return usage
}

func aliImageHandler(a *Adaptor, c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*types.NewAPIError, *dto.Usage) {
	responseFormat := ""
	if imageReq, ok := info.Request.(*dto.ImageRequest); ok {
		responseFormat = imageReq.ResponseFormat
	}

	var aliTaskResponse AliResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError), nil
	}
	service.CloseResponseBodyGracefully(resp)
	err = common.Unmarshal(responseBody, &aliTaskResponse)
	if err != nil {
		return types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError), nil
	}

	if aliTaskResponse.Message != "" {
		logger.LogError(c, "ali_async_task_failed: "+aliTaskResponse.Message)
		return types.NewError(errors.New(aliTaskResponse.Message), types.ErrorCodeBadResponse), nil
	}

	var (
		aliResponse    *AliResponse
		originRespBody []byte
	)

	if a.IsSyncImageModel {
		aliResponse = &aliTaskResponse
		originRespBody = responseBody
	} else {
		// 异步图片模型需要轮询任务结果
		aliResponse, originRespBody, err = asyncTaskWait(c, info, aliTaskResponse.Output.TaskId)
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponse), nil
		}
		if aliResponse.Output.TaskStatus != "SUCCEEDED" {
			return types.WithOpenAIError(types.OpenAIError{
				Message: aliResponse.Output.Message,
				Type:    "ali_error",
				Param:   "",
				Code:    aliResponse.Output.Code,
			}, resp.StatusCode), nil
		}
	}

	if a.IsSyncImageModel {
		logger.LogDebug(c, "ali_sync_image_result: %s", originRespBody)
	} else {
		logger.LogDebug(c, "ali_async_image_result: %s", originRespBody)
	}

	imageResponses := responseAli2OpenAIImage(c, aliResponse, originRespBody, info, responseFormat)
	count := int64(aliResponse.Usage.ImageCount)
	if count < 0 || count > dto.MaxImageN {
		logger.LogWarn(c, "invalid Ali image usage count %d; falling back to response images or requested quantity", count)
		count = 0
	}
	if count == 0 {
		count = int64(len(imageResponses.Data))
	}
	if count > dto.MaxImageN {
		logger.LogWarn(c, "invalid Ali response image count %d; retaining requested quantity", count)
	} else if count > 0 {
		info.UpdateImageCount(count)
	}
	jsonResponse, err := common.Marshal(imageResponses)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody), nil
	}
	service.IOCopyBytesGracefully(c, resp, jsonResponse)

	return nil, buildAliImageUsage(info, aliResponse.Usage, len(imageResponses.Data))
}
