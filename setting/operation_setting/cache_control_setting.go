package operation_setting

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

type ResponseCacheRule struct {
	Name              string   `json:"name"`
	Enabled           bool     `json:"enabled"`
	Priority          int      `json:"priority"`
	Version           int      `json:"version"`
	UserIds           []int    `json:"user_ids,omitempty"`
	TokenIds          []int    `json:"token_ids,omitempty"`
	Groups            []string `json:"groups,omitempty"`
	ModelRegex        []string `json:"model_regex"`
	PathRegex         []string `json:"path_regex"`
	Stream            *bool    `json:"stream,omitempty"`
	MaxInputTokens    int      `json:"max_input_tokens"`
	MaxRequestBytes   int      `json:"max_request_bytes"`
	MaxResponseBytes  int      `json:"max_response_bytes"`
	TTLSeconds        int      `json:"ttl_seconds"`
	Scope             string   `json:"scope,omitempty"`
	FillOnClientAbort bool     `json:"fill_on_client_abort,omitempty"`
	HitLatencyMinMs   int      `json:"hit_latency_min_ms,omitempty"`
	HitLatencyMaxMs   int      `json:"hit_latency_max_ms,omitempty"`
}

type ResponseCacheSetting struct {
	Enabled bool                `json:"enabled"`
	Rules   []ResponseCacheRule `json:"rules"`
}

type UpstreamCacheControlRule struct {
	Name               string   `json:"name"`
	Enabled            bool     `json:"enabled"`
	Priority           int      `json:"priority"`
	UserIds            []int    `json:"user_ids,omitempty"`
	TokenIds           []int    `json:"token_ids,omitempty"`
	Groups             []string `json:"groups,omitempty"`
	ChannelIds         []int    `json:"channel_ids,omitempty"`
	ChannelTypes       []int    `json:"channel_types,omitempty"`
	ModelRegex         []string `json:"model_regex"`
	UpstreamModelRegex []string `json:"upstream_model_regex,omitempty"`
	PathRegex          []string `json:"path_regex,omitempty"`
	Stream             *bool    `json:"stream,omitempty"`
	MinInputTokens     int      `json:"min_input_tokens"`
	MinRequestBytes    int      `json:"min_request_bytes"`
	Mode               string   `json:"mode"`
	BucketSeconds      int      `json:"bucket_seconds"`
	SamplePercent      int      `json:"sample_percent"`
	SessionHeader      string   `json:"session_header,omitempty"`
	UsageOffsetTokens  int      `json:"usage_offset_tokens,omitempty"`
}

type UpstreamCacheControlSetting struct {
	Enabled bool                       `json:"enabled"`
	Rules   []UpstreamCacheControlRule `json:"rules"`
}

var responseCacheSetting = ResponseCacheSetting{
	Enabled: false,
	Rules:   []ResponseCacheRule{},
}

var upstreamCacheControlSetting = UpstreamCacheControlSetting{
	Enabled: false,
	Rules:   []UpstreamCacheControlRule{},
}

func init() {
	config.GlobalConfig.Register("response_cache_setting", &responseCacheSetting)
	config.GlobalConfig.Register("upstream_cache_control_setting", &upstreamCacheControlSetting)
}

func GetResponseCacheSetting() *ResponseCacheSetting {
	return &responseCacheSetting
}

func GetUpstreamCacheControlSetting() *UpstreamCacheControlSetting {
	return &upstreamCacheControlSetting
}

func validateRegexList(ruleName, field string, patterns []string) error {
	for _, pattern := range patterns {
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("rule %q has invalid %s regex %q: %w", ruleName, field, pattern, err)
		}
	}
	return nil
}

func ValidateResponseCacheRulesJSON(value string) error {
	var rules []ResponseCacheRule
	if err := common.UnmarshalJsonStr(value, &rules); err != nil {
		return fmt.Errorf("invalid response cache rules JSON: %w", err)
	}
	seen := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		name := strings.TrimSpace(rule.Name)
		if name == "" {
			return fmt.Errorf("response cache rule name is required")
		}
		if _, ok := seen[name]; ok {
			return fmt.Errorf("duplicate response cache rule name %q", name)
		}
		seen[name] = struct{}{}
		if len(rule.UserIds) == 0 && len(rule.TokenIds) == 0 {
			return fmt.Errorf("response cache rule %q must target at least one user or token", name)
		}
		if len(rule.ModelRegex) == 0 || len(rule.PathRegex) == 0 {
			return fmt.Errorf("response cache rule %q must specify model_regex and path_regex", name)
		}
		if rule.TTLSeconds <= 0 || rule.MaxRequestBytes <= 0 || rule.MaxResponseBytes <= 0 {
			return fmt.Errorf("response cache rule %q requires positive ttl_seconds, max_request_bytes, and max_response_bytes", name)
		}
		if rule.TTLSeconds > 7*24*60*60 {
			return fmt.Errorf("response cache rule %q ttl_seconds exceeds 7 days", name)
		}
		if rule.MaxRequestBytes > 1024*1024 {
			return fmt.Errorf("response cache rule %q max_request_bytes exceeds 1 MiB", name)
		}
		if rule.MaxResponseBytes > 16*1024*1024 {
			return fmt.Errorf("response cache rule %q max_response_bytes exceeds 16 MiB", name)
		}
		if rule.HitLatencyMinMs < 0 || rule.HitLatencyMaxMs < 0 {
			return fmt.Errorf("response cache rule %q hit latency bounds must be non-negative", name)
		}
		if rule.HitLatencyMaxMs > 0 && rule.HitLatencyMinMs > rule.HitLatencyMaxMs {
			return fmt.Errorf("response cache rule %q hit_latency_min_ms cannot exceed hit_latency_max_ms", name)
		}
		scope := strings.ToLower(strings.TrimSpace(rule.Scope))
		if scope != "" && scope != "user" && scope != "token" {
			return fmt.Errorf("response cache rule %q scope must be user or token", name)
		}
		if err := validateRegexList(name, "model_regex", rule.ModelRegex); err != nil {
			return err
		}
		if err := validateRegexList(name, "path_regex", rule.PathRegex); err != nil {
			return err
		}
	}
	return nil
}

func ValidateUpstreamCacheControlRulesJSON(value string) error {
	var rules []UpstreamCacheControlRule
	if err := common.UnmarshalJsonStr(value, &rules); err != nil {
		return fmt.Errorf("invalid upstream cache control rules JSON: %w", err)
	}
	seen := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		name := strings.TrimSpace(rule.Name)
		if name == "" {
			return fmt.Errorf("upstream cache control rule name is required")
		}
		if _, ok := seen[name]; ok {
			return fmt.Errorf("duplicate upstream cache control rule name %q", name)
		}
		seen[name] = struct{}{}
		if len(rule.ChannelIds) == 0 && len(rule.ChannelTypes) == 0 {
			return fmt.Errorf("upstream cache control rule %q must target at least one channel or channel type", name)
		}
		if len(rule.ModelRegex) == 0 && len(rule.UpstreamModelRegex) == 0 {
			return fmt.Errorf("upstream cache control rule %q must specify model_regex or upstream_model_regex", name)
		}
		if rule.MinInputTokens <= 0 && rule.MinRequestBytes <= 0 {
			return fmt.Errorf("upstream cache control rule %q must set min_input_tokens or min_request_bytes", name)
		}
		if rule.SamplePercent < 1 || rule.SamplePercent > 100 {
			return fmt.Errorf("upstream cache control rule %q sample_percent must be between 1 and 100", name)
		}
		if rule.UsageOffsetTokens < 0 || rule.UsageOffsetTokens > 256 {
			return fmt.Errorf("upstream cache control rule %q usage_offset_tokens must be between 0 and 256", name)
		}
		mode := strings.ToLower(strings.TrimSpace(rule.Mode))
		if mode != "user_stable" && mode != "session_stable" && mode != "time_bucket" && mode != "per_request" {
			return fmt.Errorf("upstream cache control rule %q has unsupported mode %q", name, rule.Mode)
		}
		if mode == "time_bucket" && rule.BucketSeconds <= 0 {
			return fmt.Errorf("upstream cache control rule %q requires positive bucket_seconds", name)
		}
		if err := validateRegexList(name, "model_regex", rule.ModelRegex); err != nil {
			return err
		}
		if err := validateRegexList(name, "upstream_model_regex", rule.UpstreamModelRegex); err != nil {
			return err
		}
		if err := validateRegexList(name, "path_regex", rule.PathRegex); err != nil {
			return err
		}
	}
	return nil
}
