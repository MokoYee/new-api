package service

import (
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"
)

// BuildAPIModelPricing 以当前令牌可用分组计算售价，不修改共享定价缓存。
// WARNING: 分组为 auto 时分别列出候选组，不承诺一个尚未选定的成交价。
func BuildAPIModelPricing(price model.Pricing, userGroup string, groups []string) *dto.APIModelPricing {
	result := &dto.APIModelPricing{ModelName: price.ModelName, Status: "available", PricingVariants: []dto.APIPriceVariant{}}
	for _, group := range groups {
		if !slices.Contains(price.EnableGroup, group) && !slices.Contains(price.EnableGroup, "all") {
			continue
		}
		ratio := ratio_setting.GetGroupRatio(group)
		if special, ok := ratio_setting.GetGroupGroupRatio(userGroup, group); ok {
			ratio = special
		}
		if !validAPIPublicPrice(ratio) {
			result.Status = "unavailable"
			continue
		}
		providers := price.BillingPluginVariants
		if len(providers) == 0 {
			providers = []model.PricingPluginVariant{{BillingMode: price.BillingMode, BillingExpr: price.BillingExpr, BillingUsageSchema: price.BillingUsageSchema}}
		}
		for _, provider := range providers {
			base := dto.APIPriceVariant{Group: group, Provider: provider.PluginKey, Currency: "USD"}
			if provider.BillingMode != "tiered_expr" {
				if price.QuotaType == 1 {
					base.Key = "request"
					base.Unit = "request"
					base.EffectivePrice = price.ModelPrice * ratio
					if validAPIPublicPrice(base.EffectivePrice) {
						result.PricingVariants = append(result.PricingVariants, base)
					} else {
						result.Status = "unavailable"
					}
				} else if common.QuotaPerUnit > 0 {
					input := price.ModelRatio * 1e6 / common.QuotaPerUnit
					fields := map[string]float64{"input_tokens": input, "output_tokens": input * price.CompletionRatio}
					for name, value := range map[string]*float64{"cache_read_tokens": price.CacheRatio, "cache_creation_tokens": price.CreateCacheRatio, "image_tokens": price.ImageRatio, "audio_input_tokens": price.AudioRatio} {
						if value != nil {
							fields[name] = input * *value
						}
					}
					if price.AudioCompletionRatio != nil {
						// 音频输出倍率相对于音频输入价，需与音频输入倍率相乘。
						audioRatio := ratio_setting.GetAudioRatio(price.ModelName)
						if price.AudioRatio != nil {
							audioRatio = *price.AudioRatio
						}
						fields["audio_output_tokens"] = input * audioRatio * *price.AudioCompletionRatio
					}
					names := make([]string, 0, len(fields))
					for name := range fields {
						names = append(names, name)
					}
					slices.Sort(names)
					for _, name := range names {
						item := base
						item.Key = name
						item.UsageField = name
						item.Unit = "million_tokens"
						item.EffectivePrice = fields[name] * ratio
						if validAPIPublicPrice(item.EffectivePrice) {
							result.PricingVariants = append(result.PricingVariants, item)
						} else {
							result.Status = "unavailable"
						}
					}
				}
				continue
			}
			_, body := billingexpr.ParseExprVersion(strings.TrimSpace(provider.BillingExpr))
			tree, err := parser.Parse(body)
			var variants []dto.APIPriceVariant
			if err == nil {
				variants, err = apiExpressionPriceVariants(tree.Node, base, provider.BillingUsageSchema, ratio)
			}
			if err != nil || len(variants) == 0 {
				result.Status = "unavailable"
				continue
			}
			result.PricingVariants = append(result.PricingVariants, variants...)
		}
	}
	if len(result.PricingVariants) == 0 {
		result.Status = "unavailable"
	}
	// 任一供应商或分组不能可靠展开时，不发布一份看似完整的价格表。
	if result.Status == "unavailable" {
		result.PricingVariants = []dto.APIPriceVariant{}
		return result
	}
	units := make(map[string]bool)
	for _, variant := range result.PricingVariants {
		units[variant.Unit] = true
	}
	result.PricingPolicyName = "mixed"
	if len(units) == 1 {
		for unit := range units {
			result.PricingPolicyName = "per_" + unit
		}
	}
	return result
}

// apiExpressionPriceVariants 枚举配置中明确的定价维度，再静态解析每个分支的单价。
// WARNING: 不采样猜测非线性价格；任一条件无法表达时整份价格标记不可用。
func apiExpressionPriceVariants(node ast.Node, base dto.APIPriceVariant, schema map[string]jsplugin.UsageFieldSchema, ratio float64) ([]dto.APIPriceVariant, error) {
	domains := make(map[string][]string)
	if resolutions := schema["resolution"].Enum; len(resolutions) > 0 {
		domains["resolution"] = slices.Clone(resolutions)
	}
	var tierResolutions []string
	var nativeResolution, nativeDuration bool
	ast.Find(node, func(current ast.Node) bool {
		if binary, ok := current.(*ast.BinaryNode); ok && (binary.Operator == "==" || binary.Operator == "!=") {
			for _, pair := range [][2]ast.Node{{binary.Left, binary.Right}, {binary.Right, binary.Left}} {
				field, ok := apiPriceDimension(pair[0])
				value, literal := pair[1].(*ast.StringNode)
				if ok && field == "resolution" && literal && len(schema[field].Enum) == 0 && !slices.Contains(domains[field], value.Value) {
					domains[field] = append(domains[field], value.Value)
				}
			}
		}
		if field, ok := apiPriceDimension(current); ok {
			if current.(*ast.CallNode).Callee.String() == "param" {
				nativeResolution = nativeResolution || field == "resolution"
				nativeDuration = nativeDuration || field == "duration"
			}
			// 只展开实际引用的其他枚举，避免未使用的 video_input 覆盖原生输入视频条件。
			if values := schema[field].Enum; len(values) > 0 {
				if _, exists := domains[field]; !exists {
					domains[field] = slices.Clone(values)
				}
			}
			switch field {
			case "input_has_video", "with_reference", "generate_audio":
				domains[field] = []string{"false", "true"}
			}
		}
		if call, ok := current.(*ast.CallNode); ok && call.Callee.String() == "tier" && len(call.Arguments) == 2 {
			if label, ok := call.Arguments[0].(*ast.StringNode); ok && isAPIResolutionLabel(label.Value) && !slices.Contains(tierResolutions, label.Value) {
				tierResolutions = append(tierResolutions, label.Value)
			}
		}
		return false
	})
	// 只对按 duration 计费的原生视频应用小写规则，其他请求参数保持原有精确匹配。
	nativeResolution = nativeResolution && nativeDuration
	if len(schema["resolution"].Enum) == 0 {
		for _, resolution := range tierResolutions {
			if !slices.Contains(domains["resolution"], resolution) {
				domains["resolution"] = append(domains["resolution"], resolution)
			}
		}
		if len(domains["resolution"]) > 0 {
			// 缺少能力枚举时保留默认分支，不能把“非 720p”猜成“1080p”。
			domains["resolution"] = append(domains["resolution"], "")
		}
	}
	names := make([]string, 0, len(domains))
	for name := range domains {
		names = append(names, name)
	}
	slices.Sort(names)
	contexts := []map[string]string{{}}
	for _, name := range names {
		// 价格接口不能因枚举笛卡尔积无限放大响应和计算量。
		if len(contexts) > 256/len(domains[name]) {
			return nil, fmt.Errorf("too many pricing variants")
		}
		next := make([]map[string]string, 0, len(contexts)*len(domains[name]))
		for _, context := range contexts {
			for _, value := range domains[name] {
				copy := maps.Clone(context)
				copy[name] = value
				next = append(next, copy)
			}
		}
		contexts = next
	}
	var variants []dto.APIPriceVariant
	for _, context := range contexts {
		priceNode, label, err := apiPriceLeaf(node, context, nativeResolution)
		if err != nil {
			return nil, err
		}
		item := base
		for _, name := range names {
			value := context[name]
			switch name {
			case "resolution":
				item.Resolution = value
				if nativeResolution {
					// 原生视频计费使用小写分辨率；只转换返回值，不修改共享元数据或插件用量。
					item.Resolution = strings.ToLower(strings.TrimSpace(value))
				}
				if value == "" {
					if isAPIResolutionLabel(label) {
						item.Resolution = label
					} else {
						item.Resolution = "default"
						item.ExcludedResolutions = slices.Clone(domains[name][:len(domains[name])-1])
					}
				}
			case "input_has_video", "with_reference", "video_input":
				flag := value == "true" || value == "video"
				if value != "true" && value != "false" && value != "none" && value != "video" {
					return nil, fmt.Errorf("unknown reference input")
				}
				item.WithReference = &flag
			case "generate_audio":
				if value != "true" && value != "false" {
					return nil, fmt.Errorf("unknown audio flag")
				}
				flag := value == "true"
				item.GenerateAudio = &flag
			default:
				item.Conditions = append(item.Conditions, dto.APIPriceCondition{Field: name, Value: value})
			}
		}
		terms, err := apiLinearPriceTerms(priceNode)
		if err != nil {
			return nil, err
		}
		if len(terms) > 1 && terms[""] == 0 {
			delete(terms, "")
		}
		fields := make([]string, 0, len(terms))
		for field := range terms {
			fields = append(fields, field)
		}
		slices.Sort(fields)
		for _, field := range fields {
			variant := item
			variant.EffectivePrice = terms[field] * ratio
			variant.Unit = "million_tokens"
			variant.UsageField = apiPublicUsageField(field)
			switch {
			case field == "":
				variant.Unit = "request"
				if schema == nil {
					variant.EffectivePrice /= 1e6
				}
			case field == "duration":
				variant.Unit = "second"
				variant.EffectivePrice /= 1e6
			case strings.HasPrefix(field, "u:"):
				usage := strings.TrimPrefix(field, "u:")
				definition, ok := schema[usage]
				if !ok || definition.Unit == "" {
					return nil, fmt.Errorf("unknown usage unit")
				}
				variant.UsageField = usage
				variant.Unit = definition.Unit
				if definition.Unit == "token" {
					variant.Unit = "million_tokens"
					variant.EffectivePrice *= 1e6
				}
			}
			if !validAPIPublicPrice(variant.EffectivePrice) {
				return nil, fmt.Errorf("invalid price")
			}
			variant.Key = variant.Resolution
			if variant.Key == "" {
				variant.Key = "base"
			}
			if variant.WithReference == nil && (variant.Resolution != "" || variant.Unit == "second") {
				noReference := false
				variant.WithReference = &noReference
			}
			if variant.WithReference != nil {
				if *variant.WithReference {
					variant.Key += "_with_ref"
				} else {
					variant.Key += "_no_ref"
				}
			}
			if variant.GenerateAudio != nil {
				if *variant.GenerateAudio {
					variant.Key += "_with_audio"
				} else {
					variant.Key += "_no_audio"
				}
			}
			for _, condition := range variant.Conditions {
				variant.Key += "_" + condition.Field + "_" + condition.Value
			}
			if len(fields) > 1 || (variant.Resolution == "" && variant.WithReference == nil && variant.GenerateAudio == nil) {
				variant.Key += "_" + variant.UsageField
			}
			// 默认分支可能与已列出的分辨率相同；冲突价格不能静默丢弃。
			index := slices.IndexFunc(variants, func(previous dto.APIPriceVariant) bool { return previous.Key == variant.Key })
			if index < 0 {
				variants = append(variants, variant)
			} else if !reflect.DeepEqual(variants[index], variant) {
				return nil, fmt.Errorf("conflicting pricing variants")
			}
		}
	}
	return variants, nil
}

// apiPriceDimension 只识别请求参数或声明用量中的单个维度。
func apiPriceDimension(node ast.Node) (string, bool) {
	call, ok := node.(*ast.CallNode)
	if !ok || (call.Callee.String() != "param" && call.Callee.String() != "u") || len(call.Arguments) != 1 {
		return "", false
	}
	name, ok := call.Arguments[0].(*ast.StringNode)
	if !ok {
		return "", false
	}
	return name.Value, true
}

// apiPriceLeaf 仅解释离散条件，不执行时间、请求头或动态用量范围规则。
func apiPriceLeaf(node ast.Node, context map[string]string, normalizeResolution bool) (ast.Node, string, error) {
	if branch, ok := node.(*ast.ConditionalNode); ok {
		value, err := apiPriceConditionValue(branch.Cond, context, normalizeResolution)
		condition, boolean := value.(bool)
		if err != nil || !boolean {
			return nil, "", fmt.Errorf("unsupported pricing condition")
		}
		if condition {
			return apiPriceLeaf(branch.Exp1, context, normalizeResolution)
		}
		return apiPriceLeaf(branch.Exp2, context, normalizeResolution)
	}
	if call, ok := node.(*ast.CallNode); ok && call.Callee.String() == "tier" && len(call.Arguments) == 2 {
		if label, ok := call.Arguments[0].(*ast.StringNode); ok {
			return call.Arguments[1], label.Value, nil
		}
		return nil, "", fmt.Errorf("invalid pricing tier")
	}
	return node, "", nil
}

// apiPriceConditionValue 保留字符串与布尔的类型区别，不能把字符串 true 当成布尔 true。
func apiPriceConditionValue(node ast.Node, context map[string]string, normalizeResolution bool) (any, error) {
	if field, ok := apiPriceDimension(node); ok {
		if value, exists := context[field]; exists {
			call := node.(*ast.CallNode)
			if normalizeResolution && call.Callee.String() == "param" && field == "resolution" {
				return strings.ToLower(strings.TrimSpace(value)), nil
			}
			if call.Callee.String() == "param" && (field == "input_has_video" || field == "with_reference" || field == "generate_audio") {
				return value == "true", nil
			}
			return value, nil
		}
	}
	switch value := node.(type) {
	case *ast.StringNode:
		return value.Value, nil
	case *ast.BoolNode:
		return value.Value, nil
	case *ast.UnaryNode:
		inner, err := apiPriceConditionValue(value.Node, context, normalizeResolution)
		if flag, ok := inner.(bool); err == nil && value.Operator == "!" && ok {
			return !flag, nil
		}
	case *ast.BinaryNode:
		left, leftErr := apiPriceConditionValue(value.Left, context, normalizeResolution)
		right, rightErr := apiPriceConditionValue(value.Right, context, normalizeResolution)
		if leftErr != nil || rightErr != nil {
			break
		}
		switch value.Operator {
		case "==":
			return left == right, nil
		case "!=":
			return left != right, nil
		case "&&", "||":
			leftFlag, leftOK := left.(bool)
			rightFlag, rightOK := right.(bool)
			if leftOK && rightOK {
				if value.Operator == "&&" {
					return leftFlag && rightFlag, nil
				}
				return leftFlag || rightFlag, nil
			}
		}
	}
	return nil, fmt.Errorf("unsupported pricing condition")
}

// isAPIResolutionLabel 与原生视频价格编辑器保持一致，只将明确分辨率档位作为默认行名称。
func isAPIResolutionLabel(label string) bool {
	if len(label) < 2 || (label[len(label)-1] != 'p' && label[len(label)-1] != 'k') {
		return false
	}
	value, err := strconv.Atoi(label[:len(label)-1])
	return err == nil && value > 0
}

func apiPublicUsageField(name string) string {
	switch name {
	case "":
		return "request"
	case "p":
		return "input_tokens"
	case "c":
		return "output_tokens"
	case "cr":
		return "cache_read_tokens"
	case "cc":
		return "cache_creation_tokens"
	case "cc1h":
		return "cache_creation_1h_tokens"
	case "img":
		return "image_input_tokens"
	case "img_cr":
		return "image_cache_read_tokens"
	case "img_o":
		return "image_output_tokens"
	case "ai":
		return "audio_input_tokens"
	case "ao":
		return "audio_output_tokens"
	case "duration":
		return "seconds"
	default:
		return name
	}
}

// apiLinearPriceTerms 解析“常数 + 用量 × 单价”，不通过采样猜测表达式。
func apiLinearPriceTerms(node ast.Node) (map[string]float64, error) {
	switch value := node.(type) {
	case *ast.IntegerNode:
		return map[string]float64{"": float64(value.Value)}, nil
	case *ast.FloatNode:
		return map[string]float64{"": value.Value}, nil
	case *ast.IdentifierNode:
		if slices.Contains([]string{"p", "c", "cr", "cc", "cc1h", "img", "img_cr", "img_o", "ai", "ao"}, value.Value) {
			return map[string]float64{value.Value: 1}, nil
		}
	case *ast.CallNode:
		if value.Callee.String() == "param" && len(value.Arguments) == 1 {
			if name, ok := value.Arguments[0].(*ast.StringNode); ok && name.Value == "duration" {
				return map[string]float64{"duration": 1}, nil
			}
		}
		if value.Callee.String() == "u" && len(value.Arguments) == 1 {
			if name, ok := value.Arguments[0].(*ast.StringNode); ok {
				return map[string]float64{"u:" + name.Value: 1}, nil
			}
		}
		if value.Callee.String() == "fixed" && len(value.Arguments) == 1 {
			terms, err := apiLinearPriceTerms(value.Arguments[0])
			if err != nil || len(terms) != 1 {
				return nil, fmt.Errorf("invalid fixed price")
			}
			for name, price := range terms {
				if name != "" && name != "duration" {
					return nil, fmt.Errorf("invalid fixed price")
				}
				terms[name] = price * 1e6
			}
			return terms, nil
		}
	case *ast.BinaryNode:
		left, err := apiLinearPriceTerms(value.Left)
		if err != nil {
			return nil, err
		}
		right, err := apiLinearPriceTerms(value.Right)
		if err != nil {
			return nil, err
		}
		switch value.Operator {
		case "+":
			for key, price := range right {
				left[key] += price
			}
			return left, nil
		case "*", "/":
			factor, rightConstant := right[""]
			if len(right) == 1 && rightConstant && (value.Operator != "/" || factor != 0) {
				if value.Operator == "/" {
					factor = 1 / factor
				}
				for key := range left {
					left[key] *= factor
				}
				return left, nil
			}
			factor, leftConstant := left[""]
			if value.Operator == "*" && len(left) == 1 && leftConstant {
				for key := range right {
					right[key] *= factor
				}
				return right, nil
			}
		}
	}
	return nil, fmt.Errorf("expression is not a linear price")
}

func validAPIPublicPrice(value float64) bool {
	return value >= 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}
