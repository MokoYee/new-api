package tripo

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	protocol "github.com/QuantumNous/new-api/pkg/tripo"
)

// Request 使用指针保留客户端显式传入的零种子、false 开关与缺省值的区别。
// 不提供 Extra 透传，避免 file_token、任务引用或未校验计费字段绕过入口校验。
type Request struct {
	Model              string            `json:"model,omitempty"`
	Prompt             *string           `json:"prompt,omitempty"`
	NegativePrompt     *string           `json:"negative_prompt,omitempty"`
	Input              *string           `json:"input,omitempty"`
	Inputs             []json.RawMessage `json:"inputs,omitempty"`
	ImageSeed          *int64            `json:"image_seed,omitempty"`
	ModelSeed          *int64            `json:"model_seed,omitempty"`
	TextureSeed        *int64            `json:"texture_seed,omitempty"`
	FaceLimit          *int64            `json:"face_limit,omitempty"`
	Texture            *bool             `json:"texture,omitempty"`
	PBR                *bool             `json:"pbr,omitempty"`
	TextureQuality     *string           `json:"texture_quality,omitempty"`
	GeometryQuality    *string           `json:"geometry_quality,omitempty"`
	TextureVersion     *string           `json:"texture_version,omitempty"`
	Delight            *bool             `json:"delight,omitempty"`
	TextureAlignment   *string           `json:"texture_alignment,omitempty"`
	Orientation        *string           `json:"orientation,omitempty"`
	AutoSize           *bool             `json:"auto_size,omitempty"`
	Quad               *bool             `json:"quad,omitempty"`
	SmartLowPoly       *bool             `json:"smart_low_poly,omitempty"`
	GenerateParts      *bool             `json:"generate_parts,omitempty"`
	Compress           *string           `json:"compress,omitempty"`
	ExportUV           *bool             `json:"export_uv,omitempty"`
	ExportOrientation  *string           `json:"export_orientation,omitempty"`
	EnableImageAutofix *bool             `json:"enable_image_autofix,omitempty"`
}

func (r *Request) validate(path string) error {
	if !protocol.IsGenerationPath(path) {
		return fmt.Errorf("unsupported generation path")
	}
	// 模型版本由渠道配置决定；本地快照列表只描述已知能力，不能阻止上游发布新版本。
	if strings.TrimSpace(r.Model) == "" || strings.TrimSpace(r.Model) != r.Model {
		return fmt.Errorf("model must be non-empty without surrounding whitespace")
	}
	if path == protocol.ImageToSplatPath {
		if r.Model != protocol.SplatModel {
			return fmt.Errorf("image-to-splat requires model %s", protocol.SplatModel)
		}
		// Splat 只支持 input/model_seed，拒绝网格选项，避免预扣与真实操作不一致。
		copy := *r
		copy.Model = ""
		copy.Input = nil
		copy.ModelSeed = nil
		extra, err := common.Marshal(copy)
		if err != nil || string(extra) != "{}" {
			return fmt.Errorf("image-to-splat only supports input and model_seed")
		}
	} else if r.Model == protocol.SplatModel {
		return fmt.Errorf("tripo-splat requires image-to-splat")
	}
	switch path {
	case protocol.TextToModelPath:
		if r.Prompt == nil || strings.TrimSpace(*r.Prompt) == "" || utf8.RuneCountInString(*r.Prompt) > 1024 {
			return fmt.Errorf("prompt must contain 1 to 1024 characters")
		}
		if r.Input != nil || len(r.Inputs) > 0 {
			return fmt.Errorf("text-to-model does not accept image inputs")
		}
	case protocol.ImageToModelPath, protocol.ImageToSplatPath:
		if r.Input == nil || !onlineURL(*r.Input) {
			return fmt.Errorf("input must be an absolute HTTP(S) image URL")
		}
		if len(r.Inputs) > 0 {
			return fmt.Errorf("use input for single-image generation")
		}
	case protocol.MultiviewToModelPath:
		if r.Input != nil {
			return fmt.Errorf("use inputs for multiview generation")
		}
		if err := validateViews(r.Inputs); err != nil {
			return err
		}
	}
	if path != protocol.TextToModelPath && (r.Prompt != nil || r.NegativePrompt != nil || r.ImageSeed != nil) {
		return fmt.Errorf("prompt, negative_prompt and image_seed require text-to-model")
	}
	if r.NegativePrompt != nil && utf8.RuneCountInString(*r.NegativePrompt) > 255 {
		return fmt.Errorf("negative_prompt exceeds 255 characters")
	}
	for _, e := range []struct {
		name    string
		value   *string
		allowed []string
	}{
		{"texture_quality", r.TextureQuality, []string{"fast", "standard", "detailed", "extreme"}},
		{"geometry_quality", r.GeometryQuality, []string{"standard", "detailed"}},
		{"texture_version", r.TextureVersion, []string{"v3.5-20260815", "v3.0-20250812", "v2.5-20250123"}},
		{"texture_alignment", r.TextureAlignment, []string{"original_image", "geometry"}},
		{"orientation", r.Orientation, []string{"default", "align_image"}},
		{"compress", r.Compress, []string{"geometry"}},
		{"export_orientation", r.ExportOrientation, []string{"+x", "-x", "-y", "+y"}},
	} {
		if e.value != nil && !slices.Contains(e.allowed, *e.value) {
			return fmt.Errorf("invalid %s", e.name)
		}
	}
	if r.TextureQuality != nil && *r.TextureQuality == "fast" && (r.TextureVersion == nil || *r.TextureVersion != "v3.5-20260815") {
		return fmt.Errorf("fast texture requires texture_version v3.5-20260815")
	}
	texture := r.textured()
	if enabled(r.GenerateParts) && texture {
		return fmt.Errorf("generate_parts requires texture=false and pbr=false")
	}
	knownModel := protocol.IsModel(r.Model)
	isP := knownModel && strings.HasPrefix(r.Model, "P")
	if isP && (r.GeometryQuality != nil || enabled(r.SmartLowPoly) || enabled(r.GenerateParts) || r.Compress != nil) {
		return fmt.Errorf("P series does not support H-series geometry options")
	}
	if r.Model == "P1-20260311" && enabled(r.Quad) {
		return fmt.Errorf("quad requires P2 or H series")
	}
	if r.Model == "v2.5-20250123" && (r.GeometryQuality != nil || enabled(r.Quad) || enabled(r.SmartLowPoly) || enabled(r.GenerateParts) || r.Compress != nil) {
		return fmt.Errorf("geometry options require v3 or P series")
	}
	if r.FaceLimit != nil && *r.FaceLimit <= 0 {
		return fmt.Errorf("face_limit must be positive")
	}
	// 未知型号不套用 H/P 系列的面数上限，具体能力交给上游校验。
	if r.FaceLimit != nil && knownModel {
		low, high := int64(1), int64(1500000)
		switch r.Model {
		case "P1-20260311":
			low, high = 50, 20000
		case "P2-20260801":
			low, high = 48, 50000
			if enabled(r.Quad) {
				high = 25000
			}
		default:
			if r.Model == "v2.5-20250123" {
				high = 500000
			} else if r.Model == "v3.0-20250812" {
				high = 1000000
			}
			if r.GeometryQuality != nil && *r.GeometryQuality == "detailed" {
				high = 2000000
			}
			if enabled(r.Quad) && (!enabled(r.GenerateParts) || enabled(r.SmartLowPoly)) {
				high = 150000
			}
			if enabled(r.SmartLowPoly) {
				low, high = 500, 20000
				if enabled(r.Quad) {
					high = 10000
				}
			}
		}
		if *r.FaceLimit < low || *r.FaceLimit > high {
			return fmt.Errorf("face_limit must be between %d and %d", low, high)
		}
	}
	return nil
}

// onlineURL 只允许在线地址；不在网关下载输入，也不会把渠道密钥发往图片主机。
func onlineURL(value string) bool {
	u, err := url.Parse(value)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.Fragment == "" && strings.TrimSpace(value) == value
}

// validateViews 保持官方两种 URL 多视图表示，拒绝混合表示和私有上游素材引用。
func validateViews(inputs []json.RawMessage) error {
	if len(inputs) < 2 || len(inputs) > 4 {
		return fmt.Errorf("inputs requires 2 to 4 views including front")
	}
	var first string
	positional := common.Unmarshal(inputs[0], &first) == nil
	seen := map[string]bool{}
	count := 0
	for i, raw := range inputs {
		if positional {
			var value string
			if common.Unmarshal(raw, &value) != nil || (value != "" && !onlineURL(value)) {
				return fmt.Errorf("positional inputs must contain HTTP(S) URLs or empty strings")
			}
			if len(inputs) != 4 || (i == 0 && value == "") {
				return fmt.Errorf("positional inputs requires four slots and a front image")
			}
			if value != "" {
				count++
			}
			continue
		}
		// 动态键是协议定义的视角标签，不承载领域状态。
		var view map[string]json.RawMessage
		if common.Unmarshal(raw, &view) != nil || len(view) != 1 {
			return fmt.Errorf("each view must have exactly one view key")
		}
		for key, value := range view {
			if !slices.Contains([]string{"front", "left", "back", "right"}, key) || seen[key] {
				return fmt.Errorf("invalid or repeated view key")
			}
			seen[key] = true
			var address string
			if common.Unmarshal(value, &address) != nil {
				var nested struct {
					URL string `json:"url"`
				}
				if common.DecodeJsonStrict(strings.NewReader(string(value)), &nested) != nil {
					return fmt.Errorf("view only supports URL inputs")
				}
				address = nested.URL
			}
			if !onlineURL(address) {
				return fmt.Errorf("view must be an absolute HTTP(S) image URL")
			}
			count++
		}
	}
	if count < 2 || (!positional && !seen["front"]) {
		return fmt.Errorf("inputs requires front and at least one other image")
	}
	return nil
}

func enabled(v *bool) bool        { return v != nil && *v }
func (r *Request) textured() bool { return r.PBR == nil || *r.PBR || r.Texture == nil || *r.Texture }

// billingFacts 只提供平台报价条件，不包含上游成本或价格。
// 按实际生效选项归一化，避免为被上游忽略的选项收取附加费用。
func (r *Request) billingFacts(path, action string) map[string]any {
	textureQuality, geometryQuality, topology := "none", "standard", "standard"
	if path != protocol.ImageToSplatPath {
		if r.textured() {
			textureQuality = "standard"
			if r.TextureQuality != nil && r.Model != "v2.5-20250123" {
				textureQuality = *r.TextureQuality
			}
		}
		if r.GeometryQuality != nil {
			geometryQuality = *r.GeometryQuality
		}
		switch {
		case enabled(r.SmartLowPoly) && enabled(r.Quad):
			topology = "smart_low_poly_quad"
		case enabled(r.SmartLowPoly):
			topology = "smart_low_poly"
		case enabled(r.GenerateParts):
			topology = "parts"
		case enabled(r.Quad):
			topology = "quad"
		}
	}
	return map[string]any{
		"generation_count": float64(1),
		"action":           action,
		"texture_quality":  textureQuality,
		"geometry_quality": geometryQuality,
		"topology":         topology,
	}
}
