package dto

import (
	"encoding/json"
	"fmt"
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
const MaxSequentialImageCount = 15
const DefaultSequentialImageCount = MaxSequentialImageCount
const TieredImageLargePixelThreshold int64 = 2_610_000

type SequentialImageGenerationOptions struct {
	MaxImages *uint `json:"max_images,omitempty"`
}

// ImageBillingParameters contains only the provider scalars parsed by request
// validation. Keep this separate from the complete provider request payload.
type ImageBillingParameters struct {
	N            *uint `json:"n,omitempty"`
	PromptExtend *bool `json:"prompt_extend,omitempty"`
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
	// WARNING：新增参数必须显式声明，否则落入 Extra 后会在转发序列化时丢失；保留原始 JSON 也能保留显式零值。
	Complexity         json.RawMessage `json:"complexity,omitempty"`
	Markup             json.RawMessage `json:"markup,omitempty"`
	Svg                json.RawMessage `json:"svg,omitempty"`
	FrameCount         json.RawMessage `json:"frame_count,omitempty"`
	FrameDurationMs    json.RawMessage `json:"frame_duration_ms,omitempty"`
	Watermark          *bool           `json:"watermark,omitempty"`
	LayerDecomposition *bool           `json:"layer_decomposition,omitempty"`
	// zhipu 4v
	WatermarkEnabled json.RawMessage `json:"watermark_enabled,omitempty"`
	UserId           json.RawMessage `json:"user_id,omitempty"`
	Image            json.RawMessage `json:"image,omitempty"`
	// 用匿名参数接收额外参数
	Extra             map[string]json.RawMessage `json:"-"`
	BillingParameters *ImageBillingParameters    `json:"-"`
}

// ImageCount resolves the validated request quantity. Top-level zero retains
// its legacy default of one; an explicit provider count must be positive.
func (i *ImageRequest) ImageCount(useProviderParameters bool) (int, error) {
	n := uint(1)
	if i.N != nil && *i.N != 0 {
		n = *i.N
	}
	if n > MaxImageN {
		return 0, fmt.Errorf("n must be an integer between 1 and %d", MaxImageN)
	}
	if parameters := i.BillingParameters; parameters != nil && parameters.N != nil {
		if *parameters.N > MaxImageN || useProviderParameters && *parameters.N == 0 {
			return 0, fmt.Errorf("parameters.n must be an integer between 1 and %d", MaxImageN)
		}
		if useProviderParameters {
			n = *parameters.N
		}
	}
	return int(n), nil
}

func (i *ImageRequest) EstimatedOutputImageCount() int {
	if i.SequentialImageGeneration != nil && strings.EqualFold(strings.TrimSpace(*i.SequentialImageGeneration), "auto") {
		if options := i.SequentialImageGenerationOptions; options != nil && options.MaxImages != nil {
			if *options.MaxImages > MaxSequentialImageCount {
				return MaxSequentialImageCount
			}
			if *options.MaxImages > 0 {
				return int(*options.MaxImages)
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

func (i *ImageRequest) InputImageCount() int {
	if count := countImageJSONValues(i.Image); count > 0 {
		return count
	}
	return countImageJSONValues(i.Images)
}

func countImageJSONValues(raw json.RawMessage) int {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0
	}
	if !strings.HasPrefix(trimmed, "[") {
		return 1
	}
	var images []json.RawMessage
	if err := kitutil.Unmarshal([]byte(trimmed), &images); err != nil {
		return 1
	}
	return len(images)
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
	imageN := uint(1)
	if i.N != nil && *i.N > 0 {
		imageN = *i.N
	}
	billingRatios := map[string]float64{"n": float64(imageN)}
	outputCount := i.EstimatedOutputImageCount()
	inputCount := min(i.InputImageCount(), MaxImageN)
	largeCount := outputCount
	if large, known := IsLargeImageSize(i.Size); known && !large {
		largeCount = 0
	}

	// Keep n separate from ImagePriceRatio so size/quality and count remain
	// independent billing dimensions. Fixed-price pre-consume stores this on
	// PriceData, and image settlement reuses or replaces the same "n" ratio.
	return &types.TokenCountMeta{
		CombineText:     i.Prompt,
		MaxTokens:       1584,
		ImagePriceRatio: i.legacyDallePriceRatio(),
		BillingRatios:   billingRatios,
		ImageBilling:    &types.ImageBillingMeta{InputCount: inputCount, OutputCount: outputCount, LargeOutputCount: largeCount},
	}
}

// IsLargeImageSize returns the billing tier for a known resolution or pixel
// size. Unknown formats stay unclassified so callers can apply their safer
// fallback instead of guessing from an arbitrary string.
func IsLargeImageSize(size string) (large bool, known bool) {
	normalized := strings.ToLower(strings.TrimSpace(size))
	switch normalized {
	case "1k", "1.5k":
		return false, true
	case "2k", "3k", "4k":
		return true, true
	}
	normalized = strings.ReplaceAll(normalized, "×", "x")
	widthText, heightText, ok := strings.Cut(normalized, "x")
	if !ok || strings.Contains(heightText, "x") {
		return false, false
	}
	width, widthErr := strconv.ParseInt(strings.TrimSpace(widthText), 10, 64)
	height, heightErr := strconv.ParseInt(strings.TrimSpace(heightText), 10, 64)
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
