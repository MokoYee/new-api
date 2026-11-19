package dto

import (
	"encoding/json"
	"net/http"
	"strings"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
)

type EmbeddingOptions struct {
	Seed             int      `json:"seed,omitempty"`
	Temperature      *float64 `json:"temperature,omitempty"`
	TopK             int      `json:"top_k,omitempty"`
	TopP             *float64 `json:"top_p,omitempty"`
	FrequencyPenalty *float64 `json:"frequency_penalty,omitempty"`
	PresencePenalty  *float64 `json:"presence_penalty,omitempty"`
	NumPredict       int      `json:"num_predict,omitempty"`
	NumCtx           int      `json:"num_ctx,omitempty"`
}

// EmbeddingParameters 描述多模态 Embedding 适配器共用的原生参数。
type EmbeddingParameters struct {
	Dimension    *int     `json:"dimension,omitempty"`
	EnableFusion *bool    `json:"enable_fusion,omitempty"`
	FPS          *float64 `json:"fps,omitempty"`
	Instruct     *string  `json:"instruct,omitempty"`
	OutputType   *string  `json:"output_type,omitempty"`
}

type EmbeddingRequest struct {
	Model          string `json:"model"`
	Input          any    `json:"input"`
	EncodingFormat string `json:"encoding_format,omitempty"`
	Dimensions     *int   `json:"dimensions,omitempty"`
	// Dimension 是原生多模态 Embedding API 使用的单数参数，与 Dimensions
	// 并存以兼容 OpenAI 风格调用方和原生协议调用方。
	Dimension        *int                 `json:"dimension,omitempty"`
	EnableFusion     *bool                `json:"enable_fusion,omitempty"`
	Parameters       *EmbeddingParameters `json:"parameters,omitempty"`
	User             string               `json:"user,omitempty"`
	Seed             *float64             `json:"seed,omitempty"`
	Temperature      *float64             `json:"temperature,omitempty"`
	TopP             *float64             `json:"top_p,omitempty"`
	FrequencyPenalty *float64             `json:"frequency_penalty,omitempty"`
	PresencePenalty  *float64             `json:"presence_penalty,omitempty"`
}

func (r *EmbeddingRequest) GetTokenCountMeta() *types.TokenCountMeta {
	texts := r.ParseInput()
	var files []*types.FileMeta
	// Chat-style parts count like chat message content: text parts as text,
	// image and video parts as files.
	items, _ := r.Input.([]any)
	for _, item := range items {
		if _, ok := item.(map[string]any); !ok {
			continue
		}
		part, err := kitutil.Any2Type[MediaContent](item)
		if err != nil {
			continue
		}
		switch part.Type {
		case ContentTypeText:
			texts = append(texts, part.Text)
		case ContentTypeImageURL:
			if source := part.ToFileSource(); source != nil {
				files = append(files, &types.FileMeta{FileType: types.FileTypeImage, Source: source, Detail: part.GetImageMedia().Detail})
			}
		case ContentTypeVideoUrl:
			if source := part.ToFileSource(); source != nil {
				files = append(files, &types.FileMeta{FileType: types.FileTypeVideo, Source: source})
			}
		}
	}

	return &types.TokenCountMeta{
		CombineText: strings.Join(texts, "\n"),
		Files:       files,
	}
}

func (r *EmbeddingRequest) IsStream(c *http.Request) bool {
	return false
}

func (r *EmbeddingRequest) SetModelName(modelName string) {
	if modelName != "" {
		r.Model = modelName
	}
}

func (r *EmbeddingRequest) ParseInput() []string {
	if r.Input == nil {
		return make([]string, 0)
	}
	var input []string
	switch r.Input.(type) {
	case string:
		input = []string{r.Input.(string)}
	case []any:
		input = make([]string, 0, len(r.Input.([]any)))
		for _, item := range r.Input.([]any) {
			if str, ok := item.(string); ok {
				input = append(input, str)
			}
		}
	default:
		// 多模态 Embedding 的文本位于 input.contents[].text，提取文本用于
		// 预估输入 Token；图片和视频 Token 由上游 usage 在结算时提供。
		raw, err := kitutil.Marshal(r.Input)
		if err != nil {
			return input
		}
		var multimodalInput struct {
			Contents []json.RawMessage `json:"contents"`
		}
		if err := kitutil.Unmarshal(raw, &multimodalInput); err != nil {
			return input
		}
		for _, content := range multimodalInput.Contents {
			var text string
			if err := kitutil.Unmarshal(content, &text); err == nil {
				if text != "" {
					input = append(input, text)
				}
				continue
			}
			var textContent struct {
				Text string `json:"text"`
			}
			if err := kitutil.Unmarshal(content, &textContent); err == nil && textContent.Text != "" {
				input = append(input, textContent.Text)
			}
		}
	}
	return input
}

type EmbeddingResponseItem struct {
	Object    string    `json:"object"`
	Index     int       `json:"index"`
	Embedding []float64 `json:"embedding"`
}

type EmbeddingResponse struct {
	Object string                  `json:"object"`
	Data   []EmbeddingResponseItem `json:"data"`
	Model  string                  `json:"model"`
	Usage  `json:"usage"`
}
