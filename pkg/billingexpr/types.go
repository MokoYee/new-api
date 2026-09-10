package billingexpr

import (
	"crypto/sha256"
	"fmt"

	"github.com/QuantumNous/new-api/common"
)

type RequestInput struct {
	Headers map[string]string
	Body    []byte
	Usage   map[string]any
}

// TokenParams holds all token dimensions passed into an Expr evaluation.
// Fields beyond P and C are optional — when absent they default to 0,
// which means cache-unaware expressions keep working unchanged.
type TokenParams struct {
	P           float64 // prompt tokens (text) — auto-excludes sub-categories priced separately
	C           float64 // completion tokens (text) — auto-excludes sub-categories priced separately
	Len         float64 // total input context length for tier conditions (non-Claude: raw prompt_tokens; Claude: text + cache read + cache creation)
	CR          float64 // cache read (hit) tokens
	CC          float64 // cache creation tokens (5-min TTL for Claude, generic for others)
	CC1h        float64 // cache creation tokens — 1-hour TTL (Claude only)
	Img         float64 // image input tokens
	ImgO        float64 // image output tokens
	AI          float64 // audio input tokens
	AO          float64 // audio output tokens
	InImg       float64 // 输入图片张数
	OutImg      float64 // 成功输出图片张数
	OutImgLarge float64 // 实际像素数超过 2,610,000 的成功输出图片张数
}

// RequestRuleTrace describes one request-dependent multiplier detected at compile time.
type RequestRuleTrace struct {
	Cond       string  `json:"cond"`
	Multiplier float64 `json:"multiplier"`
	Matched    bool    `json:"matched"`
}

// TraceResult holds side-channel info captured while an expression runs.
type TraceResult struct {
	MatchedTier  string             `json:"matched_tier"`
	RequestRules []RequestRuleTrace `json:"request_rules,omitempty"`
	Cost         float64            `json:"cost"`
}

// BillingSnapshot captures billing state at pre-consume time. Expression and
// request fields stay frozen; group-dependent fields are refreshed before an
// auto-group retry and settlement. It is fully serializable and contains no
// compiled program pointers.
type BillingSnapshot struct {
	BillingMode                string  `json:"billing_mode"`
	ModelName                  string  `json:"model_name"`
	ExprString                 string  `json:"expr_string"`
	ExprHash                   string  `json:"expr_hash"`
	GroupRatio                 float64 `json:"group_ratio"`
	EstimatedPromptTokens      int     `json:"estimated_prompt_tokens"`
	EstimatedCompletionTokens  int     `json:"estimated_completion_tokens"`
	EstimatedInputImages       int     `json:"estimated_input_images,omitempty"`
	EstimatedOutputImages      int     `json:"estimated_output_images,omitempty"`
	EstimatedLargeOutputImages int     `json:"estimated_large_output_images,omitempty"`
	EstimatedQuotaBeforeGroup  float64 `json:"estimated_quota_before_group"`
	EstimatedQuotaAfterGroup   int     `json:"estimated_quota_after_group"`
	EstimatedTier              string  `json:"estimated_tier"`
	QuotaPerUnit               float64 `json:"quota_per_unit"`
	ExprVersion                int     `json:"expr_version"`
	// TaskUsageBilling 表示表达式结果已经是任务用量单位，不再按百万 Token 换算。
	TaskUsageBilling bool `json:"task_usage_billing,omitempty"`
	// UsageFacts 保存插件任务估算时使用的结构化用量事实，供结算审计复用。
	UsageFacts map[string]any `json:"usage_facts,omitempty"`
}

// TieredResult holds everything needed after running tiered settlement.
type TieredResult struct {
	ActualQuotaBeforeGroup float64            `json:"actual_quota_before_group"`
	ActualQuotaAfterGroup  int                `json:"actual_quota_after_group"`
	MatchedTier            string             `json:"matched_tier"`
	RequestRules           []RequestRuleTrace `json:"request_rules,omitempty"`
	CrossedTier            bool               `json:"crossed_tier"`
	// Clamp records a single-request saturation event during quota conversion so the
	// caller can surface it on the consume log for admin auditing. Nil when no
	// clamping occurred. Not serialized: the marker is attached separately via
	// the shared quota-saturation audit path.
	Clamp *common.QuotaClamp `json:"-"`
}

// ExprHashString returns the SHA-256 hex digest of an expression string.
func ExprHashString(expr string) string {
	h := sha256.Sum256([]byte(expr))
	return fmt.Sprintf("%x", h)
}
