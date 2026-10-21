// Package tripo 定义 Tripo 公开协议与计费用量契约，不包含凭证、传输或扣费逻辑。
package tripo

import (
	"slices"

	"github.com/QuantumNous/new-api/pkg/jsplugin"
)

const (
	TextToModelPath      = "/v3/generation/text-to-model"
	ImageToModelPath     = "/v3/generation/image-to-model"
	MultiviewToModelPath = "/v3/generation/multiview-to-model"
	ImageToSplatPath     = "/v3/generation/image-to-splat"
	// SplatModel 仅用于平台选渠道和定价，上游 Splat 接口没有 model 字段。
	SplatModel = "tripo-splat"
)

// IsGenerationPath 仅接受本次已实现的四条生成接口。
func IsGenerationPath(path string) bool {
	switch path {
	case TextToModelPath, ImageToModelPath, MultiviewToModelPath, ImageToSplatPath:
		return true
	}
	return false
}

// Models 返回用于模型发现的已知版本，不限制渠道自定义的上游模型 ID。
// 返回独立副本，调用方不能修改共享模型元数据。
func Models() []string {
	return []string{"v3.1-20260211", "v3.0-20250812", "v2.5-20250123", "P1-20260311", "P2-20260801", SplatModel}
}

// IsModel 仅识别已知版本，用于参数差异校验和未绑定渠道时的计费元数据，不能作为模型准入白名单。
func IsModel(name string) bool { return slices.Contains(Models(), name) }

// UsageSchema 以生成次数和实际生效的生成选项定义平台美元定价。
// 每个请求生成一个模型；上游成本单位不参与平台报价或终态扣费。
func UsageSchema() map[string]jsplugin.UsageFieldSchema {
	return map[string]jsplugin.UsageFieldSchema{
		"generation_count": {Type: "number", Unit: "count", UnitLabel: jsplugin.LocalizedText{"en": "generation", "zh": "次"}, Description: jsplugin.LocalizedText{"en": "3D generation unit price", "zh": "3D 生成单价"}},
		"action": {Type: "enum", Enum: []string{"text_to_model", "image_to_model", "multiview_to_model", "image_to_splat"}, Description: jsplugin.LocalizedText{"en": "Generation type", "zh": "生成类型"}, EnumLabels: map[string]jsplugin.LocalizedText{
			"text_to_model":      {"en": "Text to 3D", "zh": "文本生成 3D"},
			"image_to_model":     {"en": "Image to 3D", "zh": "图片生成 3D"},
			"multiview_to_model": {"en": "Multiview to 3D", "zh": "多视图生成 3D"},
			"image_to_splat":     {"en": "Image to Gaussian Splat", "zh": "图片生成 Gaussian Splat"},
		}},
		"texture_quality": {Type: "enum", Enum: []string{"none", "fast", "standard", "detailed", "extreme"}, Description: jsplugin.LocalizedText{"en": "Texture quality", "zh": "贴图质量"}, EnumLabels: map[string]jsplugin.LocalizedText{
			"none":     {"en": "No texture", "zh": "无贴图"},
			"fast":     {"en": "Fast", "zh": "快速"},
			"standard": {"en": "Standard", "zh": "标准"},
			"detailed": {"en": "Detailed", "zh": "高清"},
			"extreme":  {"en": "Extreme", "zh": "超清"},
		}},
		"geometry_quality": {Type: "enum", Enum: []string{"standard", "detailed"}, Description: jsplugin.LocalizedText{"en": "Geometry quality", "zh": "几何精度"}, EnumLabels: map[string]jsplugin.LocalizedText{
			"standard": {"en": "Standard", "zh": "标准"},
			"detailed": {"en": "Detailed", "zh": "超清"},
		}},
		"topology": {Type: "enum", Enum: []string{"standard", "quad", "smart_low_poly", "smart_low_poly_quad", "parts"}, Description: jsplugin.LocalizedText{"en": "Mesh topology", "zh": "网格拓扑"}, EnumLabels: map[string]jsplugin.LocalizedText{
			"standard":            {"en": "Standard", "zh": "标准"},
			"quad":                {"en": "Quad mesh", "zh": "四边面网格"},
			"smart_low_poly":      {"en": "Smart low poly", "zh": "智能低模"},
			"smart_low_poly_quad": {"en": "Smart low poly with quad mesh", "zh": "智能低模四边面"},
			"parts":               {"en": "Generate parts", "zh": "分部件生成"},
		}},
	}
}
