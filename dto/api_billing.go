package dto

// APITaskBilling 是授权查询可见的最终扣费；未结算时整个扩展保持为空。
type APITaskBilling struct {
	Quota        *int     `json:"quota,omitempty"`
	CostUSD      *float64 `json:"cost_usd,omitempty"`
	QuotaPerUnit *float64 `json:"quota_per_unit,omitempty"`
}

// APIModelPricing 是显式授权用户可见的售价，所有价格均为美元。
// 定价规则只在服务端解析，客户端只读取结构化条件和生效单价。
type APIModelPricing struct {
	ModelName         string            `json:"model_name"`
	PricingPolicyName string            `json:"pricing_policy_name"`
	Status            string            `json:"pricing_status"`
	PricingVariants   []APIPriceVariant `json:"pricing_variants"`
}

// APIPriceCondition 表示额外的枚举条件，不向客户端透传表达式语法。
type APIPriceCondition struct {
	Field string `json:"field"`
	Value string `json:"value"`
}

// APIPriceVariant 区分分组、计费项及请求条件，零单价也必须明确返回。
type APIPriceVariant struct {
	Key                 string              `json:"key"`
	Group               string              `json:"group"`
	Provider            string              `json:"provider,omitempty"`
	Resolution          string              `json:"resolution,omitempty"`
	WithReference       *bool               `json:"with_reference,omitempty"`
	GenerateAudio       *bool               `json:"generate_audio,omitempty"`
	ExcludedResolutions []string            `json:"excluded_resolutions,omitempty"`
	Conditions          []APIPriceCondition `json:"conditions,omitempty"`
	UsageField          string              `json:"usage_field,omitempty"`
	Unit                string              `json:"unit"`
	Currency            string              `json:"currency"`
	EffectivePrice      float64             `json:"effective_price"`
}
