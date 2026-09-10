package dto

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"strings"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// MaxImageN caps the image generation count. Without this bound a huge or
// wrapped-negative n overflows quota calculation into a negative charge.
const MaxImageN = 128

// MaxSequentialImageCount 是上游组图模式允许的最大生成数量，未指定 max_images 时也使用该值。
const MaxSequentialImageCount = 15

const DefaultSequentialImageCount = MaxSequentialImageCount

// TieredImageLargePixelThreshold 是 Seedream 5.0 Pro 的输出价格分档边界。
// 常量与图片请求契约放在一起，确保预扣估算和响应结算采用同一口径。
const TieredImageLargePixelThreshold int64 = 2_610_000

type SequentialImageGenerationOptions struct {
	MaxImages *uint `json:"max_images,omitempty"`
}

type ImageRequest struct {
	Model                            string                            `json:"model"`
	Prompt                           string                            `json:"prompt" binding:"required"`
	N                                *uint                             `json:"n,omitempty"`
	Size                             string                            `json:"size,omitempty"`
	Quality                          string                            `json:"quality,omitempty"`
	ResponseFormat                   string                            `json:"response_format,omitempty"`
	Style                            json.RawMessage                   `json:"style,omitempty"`
	User                             json.RawMessage                   `json:"user,omitempty"`
	ExtraFields                      json.RawMessage                   `json:"extra_fields,omitempty"`
	Background                       json.RawMessage                   `json:"background,omitempty"`
	Moderation                       json.RawMessage                   `json:"moderation,omitempty"`
	OutputFormat                     json.RawMessage                   `json:"output_format,omitempty"`
	OutputCompression                json.RawMessage                   `json:"output_compression,omitempty"`
	PartialImages                    json.RawMessage                   `json:"partial_images,omitempty"`
	SequentialImageGeneration        *string                           `json:"sequential_image_generation,omitempty"`
	SequentialImageGenerationOptions *SequentialImageGenerationOptions `json:"sequential_image_generation_options,omitempty"`
	Stream                           *bool                             `json:"stream,omitempty"`
	Images                           json.RawMessage                   `json:"images,omitempty"`
	Mask                             json.RawMessage                   `json:"mask,omitempty"`
	InputFidelity                    json.RawMessage                   `json:"input_fidelity,omitempty"`
	Watermark                        *bool                             `json:"watermark,omitempty"`
	// zhipu 4v
	WatermarkEnabled json.RawMessage `json:"watermark_enabled,omitempty"`
	UserId           json.RawMessage `json:"user_id,omitempty"`
	Image            json.RawMessage `json:"image,omitempty"`
	// 用匿名参数接收额外参数
	Extra map[string]json.RawMessage `json:"-"`
}

func (i *ImageRequest) UnmarshalJSON(data []byte) error {
	// 先解析成 map[string]interface{}
	var rawMap map[string]json.RawMessage
	if err := kitutil.Unmarshal(data, &rawMap); err != nil {
		return err
	}

	// 用 struct tag 获取所有已定义字段名
	knownFields := GetJSONFieldNames(reflect.TypeFor[ImageRequest]())

	// 再正常解析已定义字段
	type Alias ImageRequest
	var known Alias
	if err := kitutil.Unmarshal(data, &known); err != nil {
		return err
	}
	*i = ImageRequest(known)

	// 提取多余字段
	i.Extra = make(map[string]json.RawMessage)
	for k, v := range rawMap {
		if _, ok := knownFields[k]; !ok {
			i.Extra[k] = v
		}
	}
	return nil
}

// 序列化时需要重新把字段平铺
func (r ImageRequest) MarshalJSON() ([]byte, error) {
	// 将已定义字段转为 map
	type Alias ImageRequest
	alias := Alias(r)
	base, err := kitutil.Marshal(alias)
	if err != nil {
		return nil, err
	}

	var baseMap map[string]json.RawMessage
	if err := kitutil.Unmarshal(base, &baseMap); err != nil {
		return nil, err
	}

	// 不能合并ExtraFields！！！！！！！！
	// 合并 ExtraFields
	//for k, v := range r.Extra {
	//	if _, exists := baseMap[k]; !exists {
	//		baseMap[k] = v
	//	}
	//}

	return kitutil.Marshal(baseMap)
}

func GetJSONFieldNames(t reflect.Type) map[string]struct{} {
	fields := make(map[string]struct{})
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)

		// 跳过匿名字段（例如 ExtraFields）
		if field.Anonymous {
			continue
		}

		tag := field.Tag.Get("json")
		if tag == "-" || tag == "" {
			continue
		}

		// 取逗号前字段名（排除 omitempty 等）
		name := tag
		if commaIdx := indexComma(tag); commaIdx != -1 {
			name = tag[:commaIdx]
		}
		fields[name] = struct{}{}
	}
	return fields
}

func indexComma(s string) int {
	for i := 0; i < len(s); i++ {
		if s[i] == ',' {
			return i
		}
	}
	return -1
}

func (i *ImageRequest) GetTokenCountMeta() *types.TokenCountMeta {
	var sizeRatio = 1.0
	var qualityRatio = 1.0

	if strings.HasPrefix(i.Model, "dall-e") {
		// Size
		if i.Size == "256x256" {
			sizeRatio = 0.4
		} else if i.Size == "512x512" {
			sizeRatio = 0.45
		} else if i.Size == "1024x1024" {
			sizeRatio = 1
		} else if i.Size == "1024x1792" || i.Size == "1792x1024" {
			sizeRatio = 2
		}

		if i.Model == "dall-e-3" && i.Quality == "hd" {
			qualityRatio = 2.0
			if i.Size == "1024x1792" || i.Size == "1792x1024" {
				qualityRatio = 1.5
			}
		}
	}

	outputCount := i.EstimatedOutputImageCount()
	legacyOutputCount := 1
	if i.N != nil && *i.N > 0 {
		if *i.N > MaxImageN {
			legacyOutputCount = MaxImageN
		} else {
			legacyOutputCount = int(*i.N)
		}
	}
	inputCount := i.InputImageCount()
	if inputCount > MaxImageN {
		inputCount = MaxImageN
	}
	largeOutputCount := outputCount
	if large, known := IsLargeImageSize(i.Size); known && !large {
		largeOutputCount = 0
	}

	// Keep n separate from ImagePriceRatio so size/quality and count remain
	// independent billing dimensions. Fixed-price pre-consume stores this on
	// PriceData, and image settlement reuses or replaces the same "n" ratio.
	return &types.TokenCountMeta{
		CombineText:     i.Prompt,
		MaxTokens:       1584,
		ImagePriceRatio: sizeRatio * qualityRatio,
		BillingRatios:   map[string]float64{"n": float64(legacyOutputCount)},
		ImageBilling: &types.ImageBillingMeta{
			InputCount:       inputCount,
			OutputCount:      outputCount,
			LargeOutputCount: largeOutputCount,
		},
	}
}

// EstimatedOutputImageCount 返回预扣阶段需要保留额度的最大输出张数。
func (i *ImageRequest) EstimatedOutputImageCount() int {
	if i.SequentialImageGeneration != nil && strings.EqualFold(strings.TrimSpace(*i.SequentialImageGeneration), "auto") {
		if maxImages := i.SequentialImageGenerationOptions; maxImages != nil && maxImages.MaxImages != nil {
			if *maxImages.MaxImages > MaxSequentialImageCount {
				return MaxSequentialImageCount
			}
			if *maxImages.MaxImages > 0 {
				return int(*maxImages.MaxImages)
			}
		}
		return DefaultSequentialImageCount
	}
	if i.N != nil && *i.N > 0 {
		if *i.N > MaxImageN {
			return MaxImageN
		}
		return int(*i.N)
	}
	return 1
}

// InputImageCount 返回标准 OpenAI 图片请求携带的参考图片数。
// `image` 优先于旧的 `images` 别名，避免同一请求被重复计数。
func (i *ImageRequest) InputImageCount() int {
	if count := countImageJSONValues(i.Image); count > 0 {
		return count
	}
	return countImageJSONValues(i.Images)
}

func countImageJSONValues(raw json.RawMessage) int {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0
	}
	if trimmed[0] != '[' {
		return 1
	}
	var images []json.RawMessage
	if err := kitutil.Unmarshal(trimmed, &images); err != nil {
		// 请求校验器负责处理非法 JSON；合法但非常规的值保守按一张输入图计费。
		return 1
	}
	return len(images)
}

// IsLargeImageSize 解析明确的 WIDTHxHEIGHT 或分辨率档位，供预扣与结算共用。
func IsLargeImageSize(size string) (large bool, known bool) {
	normalized := strings.ToLower(strings.TrimSpace(size))
	switch normalized {
	case "1k", "1.5k":
		return false, true
	case "2k", "3k", "4k":
		return true, true
	}
	normalized = strings.ReplaceAll(normalized, "×", "x")
	parts := strings.Split(normalized, "x")
	if len(parts) != 2 {
		return false, false
	}
	width, widthErr := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
	height, heightErr := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
	if widthErr != nil || heightErr != nil || width <= 0 || height <= 0 {
		return false, false
	}
	return width > TieredImageLargePixelThreshold/height, true
}

func (i *ImageRequest) IsStream(c *http.Request) bool {
	return i.Stream != nil && *i.Stream
}

func (i *ImageRequest) SetModelName(modelName string) {
	if modelName != "" {
		i.Model = modelName
	}
}

type ImageResponse struct {
	Data     []ImageData     `json:"data"`
	Created  int64           `json:"created"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}
type ImageData struct {
	Url           string `json:"url"`
	B64Json       string `json:"b64_json"`
	RevisedPrompt string `json:"revised_prompt"`
}
