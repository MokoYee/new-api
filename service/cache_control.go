package service

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
)

type ResponseCacheMatchInput struct {
	UserId          int
	TokenId         int
	Group           string
	Model           string
	Path            string
	Stream          bool
	RequestBytes    int
	EstimatedTokens int
}

type ResponseCacheKeyInput struct {
	UserId          int
	TokenId         int
	Group           string
	Format          types.RelayFormat
	Path            string
	Model           string
	Stream          bool
	SemanticHeaders map[string]string
	Body            []byte
}

type UpstreamCacheControlMatchInput struct {
	UserId          int
	TokenId         int
	Group           string
	ChannelId       int
	ChannelType     int
	Model           string
	UpstreamModel   string
	Path            string
	RequestBytes    int
	EstimatedTokens int
}

func containsInt(values []int, value int) bool {
	if len(values) == 0 {
		return true
	}
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func containsString(values []string, value string) bool {
	if len(values) == 0 {
		return true
	}
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func matchesAnyRegex(patterns []string, value string) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, pattern := range patterns {
		matched, err := regexp.MatchString(pattern, value)
		if err == nil && matched {
			return true
		}
	}
	return false
}

func MatchResponseCacheRule(input ResponseCacheMatchInput) (operation_setting.ResponseCacheRule, bool) {
	setting := operation_setting.GetResponseCacheSetting()
	if setting == nil || !setting.Enabled || len(setting.Rules) == 0 {
		return operation_setting.ResponseCacheRule{}, false
	}

	rules := append([]operation_setting.ResponseCacheRule(nil), setting.Rules...)
	sort.SliceStable(rules, func(i, j int) bool { return rules[i].Priority > rules[j].Priority })
	for _, rule := range rules {
		if !rule.Enabled || rule.TTLSeconds <= 0 || rule.MaxResponseBytes <= 0 {
			continue
		}
		if !containsInt(rule.UserIds, input.UserId) || !containsInt(rule.TokenIds, input.TokenId) || !containsString(rule.Groups, input.Group) {
			continue
		}
		if !matchesAnyRegex(rule.ModelRegex, input.Model) || !matchesAnyRegex(rule.PathRegex, input.Path) {
			continue
		}
		if rule.Stream != nil && *rule.Stream != input.Stream {
			continue
		}
		if rule.MaxInputTokens > 0 && input.EstimatedTokens > rule.MaxInputTokens {
			continue
		}
		if rule.MaxRequestBytes > 0 && input.RequestBytes > rule.MaxRequestBytes {
			continue
		}
		return rule, true
	}
	return operation_setting.ResponseCacheRule{}, false
}

func BuildResponseCacheKey(rule operation_setting.ResponseCacheRule, input ResponseCacheKeyInput) (string, error) {
	var body any
	if err := common.Unmarshal(input.Body, &body); err != nil {
		return "", err
	}
	canonicalBody, err := common.Marshal(body)
	if err != nil {
		return "", err
	}

	tokenScope := 0
	if strings.EqualFold(rule.Scope, "token") {
		tokenScope = input.TokenId
	}
	canonical := struct {
		UserId          int               `json:"user_id"`
		TokenId         int               `json:"token_id,omitempty"`
		Group           string            `json:"group"`
		Format          types.RelayFormat `json:"format"`
		Path            string            `json:"path"`
		Model           string            `json:"model"`
		Stream          bool              `json:"stream"`
		SemanticHeaders map[string]string `json:"semantic_headers,omitempty"`
		Body            []byte            `json:"body"`
	}{input.UserId, tokenScope, input.Group, input.Format, input.Path, input.Model, input.Stream, input.SemanticHeaders, canonicalBody}
	data, err := common.Marshal(canonical)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(data)
	version := rule.Version
	if version <= 0 {
		version = 1
	}
	return fmt.Sprintf("newapi:response-cache:v1:%x:%d:%x", sha256.Sum256([]byte(rule.Name)), version, digest), nil
}

func MatchUpstreamCacheControlRule(input UpstreamCacheControlMatchInput) (operation_setting.UpstreamCacheControlRule, bool) {
	setting := operation_setting.GetUpstreamCacheControlSetting()
	if setting == nil || !setting.Enabled || len(setting.Rules) == 0 {
		return operation_setting.UpstreamCacheControlRule{}, false
	}
	rules := append([]operation_setting.UpstreamCacheControlRule(nil), setting.Rules...)
	sort.SliceStable(rules, func(i, j int) bool { return rules[i].Priority > rules[j].Priority })
	for _, rule := range rules {
		if !rule.Enabled || rule.SamplePercent <= 0 {
			continue
		}
		if !containsInt(rule.UserIds, input.UserId) || !containsInt(rule.TokenIds, input.TokenId) || !containsString(rule.Groups, input.Group) {
			continue
		}
		if !containsInt(rule.ChannelIds, input.ChannelId) || !containsInt(rule.ChannelTypes, input.ChannelType) {
			continue
		}
		if !matchesAnyRegex(rule.ModelRegex, input.Model) || !matchesAnyRegex(rule.UpstreamModelRegex, input.UpstreamModel) || !matchesAnyRegex(rule.PathRegex, input.Path) {
			continue
		}
		if rule.MinInputTokens > 0 && input.EstimatedTokens < rule.MinInputTokens {
			continue
		}
		if rule.MinRequestBytes > 0 && input.RequestBytes < rule.MinRequestBytes {
			continue
		}
		return rule, true
	}
	return operation_setting.UpstreamCacheControlRule{}, false
}

func injectUpstreamCacheSaltJSON(format types.RelayFormat, body []byte, salt string) ([]byte, error) {
	var payload map[string]any
	if err := common.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	marker := `<platform_cache_partition v="1">` + salt + `</platform_cache_partition>`

	switch format {
	case types.RelayFormatOpenAI:
		messages, _ := payload["messages"].([]any)
		system := map[string]any{"role": "system", "content": marker}
		if len(messages) > 0 {
			if first, ok := messages[0].(map[string]any); ok {
				role, _ := first["role"].(string)
				content, contentIsString := first["content"].(string)
				if (role == "system" || role == "developer") && contentIsString {
					first["content"] = marker + "\n" + content
					payload["messages"] = messages
					break
				}
			}
		}
		payload["messages"] = append([]any{system}, messages...)
	case types.RelayFormatOpenAIResponses:
		if instructions, ok := payload["instructions"].(string); ok {
			payload["instructions"] = marker + "\n" + instructions
		} else {
			payload["instructions"] = marker
		}
	case types.RelayFormatClaude:
		switch system := payload["system"].(type) {
		case string:
			payload["system"] = marker + "\n" + system
		case []any:
			payload["system"] = append([]any{map[string]any{"type": "text", "text": marker}}, system...)
		default:
			payload["system"] = marker
		}
	case types.RelayFormatGemini:
		key := "systemInstruction"
		if _, ok := payload["system_instruction"]; ok {
			key = "system_instruction"
		}
		instruction, _ := payload[key].(map[string]any)
		if instruction == nil {
			instruction = map[string]any{}
		}
		parts, _ := instruction["parts"].([]any)
		instruction["parts"] = append([]any{map[string]any{"text": marker}}, parts...)
		payload[key] = instruction
	default:
		return nil, fmt.Errorf("unsupported upstream cache control format: %s", format)
	}

	return common.Marshal(payload)
}
