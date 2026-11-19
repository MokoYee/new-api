package ali

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

const (
	aliQwen3VLEmbeddingModel = "qwen3-vl-embedding"
	aliQwen3VLMaxContents    = 20
	aliQwen3VLMaxImages      = 10
	aliQwen3VLMaxVideos      = 1
)

type aliMultimodalEmbeddingContent struct {
	Text  string `json:"text,omitempty"`
	Image string `json:"image,omitempty"`
	Video string `json:"video,omitempty"`
}

type aliMultimodalEmbeddingInput struct {
	Contents []aliMultimodalEmbeddingContent `json:"contents"`
}

type aliMultimodalEmbeddingRawInput struct {
	Contents []json.RawMessage `json:"contents"`
}

type aliMultimodalEmbeddingParameters struct {
	Dimension    *int     `json:"dimension,omitempty"`
	EnableFusion *bool    `json:"enable_fusion,omitempty"`
	FPS          *float64 `json:"fps,omitempty"`
	Instruct     *string  `json:"instruct,omitempty"`
	OutputType   *string  `json:"output_type,omitempty"`
}

type aliMultimodalEmbeddingRequest struct {
	Model      string                            `json:"model"`
	Input      aliMultimodalEmbeddingInput       `json:"input"`
	Parameters *aliMultimodalEmbeddingParameters `json:"parameters,omitempty"`
}

type aliMultimodalEmbedding struct {
	Embedding []float64 `json:"embedding"`
	Index     int       `json:"index"`
	Type      string    `json:"type"`
}

type aliMultimodalEmbeddingUsage struct {
	InputTokens        *int                   `json:"input_tokens"`
	ImageTokens        *int                   `json:"image_tokens"`
	TotalTokens        *int                   `json:"total_tokens"`
	InputTokensDetails *dto.InputTokenDetails `json:"input_tokens_details,omitempty"`
}

type aliMultimodalEmbeddingResponse struct {
	Output struct {
		Embeddings []aliMultimodalEmbedding `json:"embeddings"`
	} `json:"output"`
	Usage     aliMultimodalEmbeddingUsage `json:"usage"`
	Code      string                      `json:"code"`
	Message   string                      `json:"message"`
	RequestID string                      `json:"request_id"`
}

func isAliMultimodalEmbeddingModel(modelName string) bool {
	return isMultimodalEmbeddingModel(modelName)
}

func convertAliMultimodalEmbeddingRequest(request dto.EmbeddingRequest, upstreamModel string) (*aliMultimodalEmbeddingRequest, error) {
	contents, err := parseAliMultimodalEmbeddingContents(request.Input)
	if err != nil {
		return nil, err
	}

	dimension := request.Dimension
	if request.Parameters != nil && request.Parameters.Dimension != nil {
		dimension = request.Parameters.Dimension
	}
	if dimension == nil {
		dimension = request.Dimensions
	}
	enableFusion := request.EnableFusion
	if request.Parameters != nil && request.Parameters.EnableFusion != nil {
		enableFusion = request.Parameters.EnableFusion
	}
	parameters := &aliMultimodalEmbeddingParameters{
		Dimension:    dimension,
		EnableFusion: enableFusion,
	}
	if request.Parameters != nil {
		parameters.FPS = request.Parameters.FPS
		parameters.Instruct = request.Parameters.Instruct
		parameters.OutputType = request.Parameters.OutputType
	}
	if parameters.Dimension == nil && parameters.EnableFusion == nil && parameters.FPS == nil && parameters.Instruct == nil && parameters.OutputType == nil {
		parameters = nil
	}

	return &aliMultimodalEmbeddingRequest{
		Model:      upstreamModel,
		Input:      aliMultimodalEmbeddingInput{Contents: contents},
		Parameters: parameters,
	}, nil
}

func parseAliMultimodalEmbeddingContents(input any) ([]aliMultimodalEmbeddingContent, error) {
	if input == nil {
		return nil, fmt.Errorf("%s requires input.contents", aliQwen3VLEmbeddingModel)
	}

	// 原生调用方可以直接传入文档定义的 {contents:[...]} 结构；通过统一
	// JSON 编解码器处理，也能兼容 Gin 解析出的 map 值。
	raw, err := common.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("marshal multimodal embedding input: %w", err)
	}
	var nativeInput aliMultimodalEmbeddingRawInput
	if err := common.Unmarshal(raw, &nativeInput); err == nil && nativeInput.Contents != nil {
		if len(nativeInput.Contents) == 0 {
			return nil, fmt.Errorf("%s requires at least one input content", aliQwen3VLEmbeddingModel)
		}
		if len(nativeInput.Contents) > aliQwen3VLMaxContents {
			return nil, fmt.Errorf("%s accepts at most %d input contents", aliQwen3VLEmbeddingModel, aliQwen3VLMaxContents)
		}
		contents := make([]aliMultimodalEmbeddingContent, 0, len(nativeInput.Contents))
		imageCount, videoCount := 0, 0
		for index, rawContent := range nativeInput.Contents {
			var text string
			if err := common.Unmarshal(rawContent, &text); err == nil {
				if text == "" {
					return nil, fmt.Errorf("%s input.contents[%d] must not be empty", aliQwen3VLEmbeddingModel, index)
				}
				contents = append(contents, aliMultimodalEmbeddingContent{Text: text})
				continue
			}
			var fields map[string]json.RawMessage
			if err := common.Unmarshal(rawContent, &fields); err != nil {
				return nil, fmt.Errorf("%s input.contents[%d] must be a string or modality object: %w", aliQwen3VLEmbeddingModel, index, err)
			}
			if len(fields) != 1 {
				return nil, fmt.Errorf("%s input.contents[%d] must contain exactly one modality", aliQwen3VLEmbeddingModel, index)
			}
			content := aliMultimodalEmbeddingContent{}
			for modality, rawValue := range fields {
				var value string
				if err := common.Unmarshal(rawValue, &value); err != nil || value == "" {
					return nil, fmt.Errorf("%s input.contents[%d].%s must be a non-empty string", aliQwen3VLEmbeddingModel, index, modality)
				}
				switch modality {
				case "text":
					content.Text = value
				case "image":
					content.Image = value
					imageCount++
				case "video":
					content.Video = value
					videoCount++
				default:
					return nil, fmt.Errorf("%s does not support input.contents[%d].%s", aliQwen3VLEmbeddingModel, index, modality)
				}
			}
			contents = append(contents, content)
		}
		if imageCount > aliQwen3VLMaxImages {
			return nil, fmt.Errorf("%s accepts at most %d images per request", aliQwen3VLEmbeddingModel, aliQwen3VLMaxImages)
		}
		if videoCount > aliQwen3VLMaxVideos {
			return nil, fmt.Errorf("%s accepts at most %d video per request", aliQwen3VLEmbeddingModel, aliQwen3VLMaxVideos)
		}
		return contents, nil
	}

	// 文本-only 请求继续兼容 OpenAI embedding 的 string/string[] 形状；多模态
	// 请求应使用 input.contents 明确表达素材类型。
	var textInput string
	if err := common.Unmarshal(raw, &textInput); err == nil && textInput != "" {
		return []aliMultimodalEmbeddingContent{{Text: textInput}}, nil
	}
	var textInputs []string
	if err := common.Unmarshal(raw, &textInputs); err == nil && len(textInputs) > 0 {
		if len(textInputs) > aliQwen3VLMaxContents {
			return nil, fmt.Errorf("%s accepts at most %d input contents", aliQwen3VLEmbeddingModel, aliQwen3VLMaxContents)
		}
		contents := make([]aliMultimodalEmbeddingContent, 0, len(textInputs))
		for index, textInput := range textInputs {
			if textInput == "" {
				return nil, fmt.Errorf("%s input[%d] must not be empty", aliQwen3VLEmbeddingModel, index)
			}
			contents = append(contents, aliMultimodalEmbeddingContent{Text: textInput})
		}
		return contents, nil
	}

	// 兼容统一 OpenAI DTO 解析出的混合数组，例如
	// [{"type":"text","text":"..."},{"type":"image_url",...}]。
	var items []any
	if err := common.Unmarshal(raw, &items); err == nil && len(items) > 0 {
		contents := make([]aliMultimodalEmbeddingContent, 0, len(items))
		imageCount, videoCount := 0, 0
		for index, item := range items {
			part, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%s input[%d] must be a modality object", aliQwen3VLEmbeddingModel, index)
			}
			partType, _ := part["type"].(string)
			content := aliMultimodalEmbeddingContent{}
			switch partType {
			case "text":
				content.Text, _ = part["text"].(string)
				if content.Text == "" {
					return nil, fmt.Errorf("%s input[%d].text must be a non-empty string", aliQwen3VLEmbeddingModel, index)
				}
			case "image_url":
				url, err := parseURLField(part, "image_url")
				if err != nil {
					return nil, err
				}
				content.Image = url
				imageCount++
			case "video_url":
				url, err := parseURLField(part, "video_url")
				if err != nil {
					return nil, err
				}
				content.Video = url
				videoCount++
			default:
				return nil, fmt.Errorf("%s does not support input[%d].type=%s", aliQwen3VLEmbeddingModel, index, partType)
			}
			contents = append(contents, content)
		}
		if len(contents) > aliQwen3VLMaxContents {
			return nil, fmt.Errorf("%s accepts at most %d input contents", aliQwen3VLEmbeddingModel, aliQwen3VLMaxContents)
		}
		if imageCount > aliQwen3VLMaxImages {
			return nil, fmt.Errorf("%s accepts at most %d images per request", aliQwen3VLEmbeddingModel, aliQwen3VLMaxImages)
		}
		if videoCount > aliQwen3VLMaxVideos {
			return nil, fmt.Errorf("%s accepts at most %d video per request", aliQwen3VLEmbeddingModel, aliQwen3VLMaxVideos)
		}
		return contents, nil
	}

	return nil, fmt.Errorf("%s input must be a string, string array, or object with contents", aliQwen3VLEmbeddingModel)
}

func aliMultimodalEmbeddingUsageToOpenAI(usage aliMultimodalEmbeddingUsage) (dto.Usage, error) {
	if usage.InputTokens == nil || usage.ImageTokens == nil {
		return dto.Usage{}, fmt.Errorf("%s response is missing input_tokens or image_tokens", aliQwen3VLEmbeddingModel)
	}
	if *usage.InputTokens < 0 || *usage.ImageTokens < 0 {
		return dto.Usage{}, fmt.Errorf("%s returned negative usage token counts", aliQwen3VLEmbeddingModel)
	}
	maxInt := int(^uint(0) >> 1)
	if *usage.InputTokens > maxInt-*usage.ImageTokens {
		return dto.Usage{}, fmt.Errorf("%s usage token count overflow", aliQwen3VLEmbeddingModel)
	}
	promptTokens := *usage.InputTokens + *usage.ImageTokens
	if usage.TotalTokens != nil {
		if *usage.TotalTokens < 0 || *usage.TotalTokens != promptTokens {
			return dto.Usage{}, fmt.Errorf("%s returned inconsistent total_tokens: got %d, expected %d", aliQwen3VLEmbeddingModel, *usage.TotalTokens, promptTokens)
		}
	}
	return dto.Usage{
		PromptTokens: promptTokens,
		TotalTokens:  promptTokens,
		PromptTokensDetails: dto.InputTokenDetails{
			TextTokens:  *usage.InputTokens,
			ImageTokens: *usage.ImageTokens,
		},
	}, nil
}

// convertAliMultimodalEmbeddingUsage 统一处理百炼多模态 Embedding 的两种
// 用量结构。新模型分别返回 input_tokens/image_tokens，旧模型可能把视觉
// 拆分放在 input_tokens_details 中。输出 token 只属于响应元数据，不参与
// Embedding 输入计费。
func convertAliMultimodalEmbeddingUsage(raw aliMultimodalEmbeddingUsage, estimate int) (dto.Usage, error) {
	if raw.InputTokens != nil && raw.ImageTokens != nil {
		return aliMultimodalEmbeddingUsageToOpenAI(raw)
	}

	if raw.InputTokensDetails != nil && raw.InputTokens != nil {
		if *raw.InputTokens < 0 {
			return dto.Usage{}, fmt.Errorf("%s returned negative input token count", aliQwen3VLEmbeddingModel)
		}
		if raw.TotalTokens != nil && *raw.TotalTokens < *raw.InputTokens {
			return dto.Usage{}, fmt.Errorf("%s returned inconsistent total_tokens: got %d, expected at least %d", aliQwen3VLEmbeddingModel, *raw.TotalTokens, *raw.InputTokens)
		}
		return dto.Usage{
			PromptTokens:        *raw.InputTokens,
			TotalTokens:         *raw.InputTokens,
			PromptTokensDetails: raw.InputTokensDetails.Clone(),
		}, nil
	}

	if raw.InputTokens != nil {
		if *raw.InputTokens < 0 {
			return dto.Usage{}, fmt.Errorf("%s returned negative input token count", aliQwen3VLEmbeddingModel)
		}
		return dto.Usage{PromptTokens: *raw.InputTokens, TotalTokens: *raw.InputTokens}, nil
	}

	if raw.ImageTokens != nil {
		return dto.Usage{}, fmt.Errorf("%s response is missing input_tokens", aliQwen3VLEmbeddingModel)
	}

	if estimate < 0 {
		estimate = 0
	}
	return dto.Usage{PromptTokens: estimate, TotalTokens: estimate}, nil
}

func aliMultimodalEmbeddingHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	service.CloseResponseBodyGracefully(resp)

	var aliResponse aliMultimodalEmbeddingResponse
	if err := common.Unmarshal(responseBody, &aliResponse); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if aliResponse.Code != "" {
		statusCode := resp.StatusCode
		if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
			statusCode = http.StatusInternalServerError
		}
		return nil, types.WithOpenAIError(types.OpenAIError{
			Message: aliResponse.Message,
			Type:    aliResponse.Code,
			Param:   aliResponse.RequestID,
			Code:    aliResponse.Code,
		}, statusCode)
	}

	usage, err := convertAliMultimodalEmbeddingUsage(aliResponse.Usage, info.GetEstimatePromptTokens())
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}
	openAIResponse := dto.OpenAIEmbeddingResponse{
		Object: "list",
		Model:  info.UpstreamModelName,
		Usage:  usage,
		Data:   make([]dto.OpenAIEmbeddingResponseItem, 0, len(aliResponse.Output.Embeddings)),
	}
	for _, embedding := range aliResponse.Output.Embeddings {
		openAIResponse.Data = append(openAIResponse.Data, dto.OpenAIEmbeddingResponseItem{
			Object:    "embedding",
			Index:     embedding.Index,
			Embedding: embedding.Embedding,
		})
	}

	jsonResponse, err := common.Marshal(openAIResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(resp.StatusCode)
	if _, err := c.Writer.Write(jsonResponse); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	return &usage, nil
}
