package service

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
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
	Stream          bool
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
		if rule.Stream != nil && *rule.Stream != input.Stream {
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

func applyPromptFingerprintJSON(format types.RelayFormat, body []byte, fingerprint string) ([]byte, bool, error) {
	var payload map[string]any
	if err := common.Unmarshal(body, &payload); err != nil {
		return nil, false, err
	}

	applied := false
	switch format {
	case types.RelayFormatOpenAI:
		messages, _ := payload["messages"].([]any)
		applied = prependPromptFingerprintToMessages(messages, fingerprint, "system", "developer") ||
			prependPromptFingerprintToMessages(messages, fingerprint, "user")
	case types.RelayFormatOpenAIResponses:
		if instructions, ok := payload["instructions"]; ok {
			payload["instructions"], applied = prependPromptFingerprintToText(instructions, fingerprint)
		}
		if !applied {
			if input, ok := payload["input"]; ok {
				payload["input"], applied = prependPromptFingerprintToText(input, fingerprint)
			}
		}
	case types.RelayFormatClaude:
		if system, ok := payload["system"]; ok {
			payload["system"], applied = prependPromptFingerprintToText(system, fingerprint)
		}
		if !applied {
			messages, _ := payload["messages"].([]any)
			applied = prependPromptFingerprintToMessages(messages, fingerprint, "user")
		}
	case types.RelayFormatGemini:
		key := "systemInstruction"
		if _, ok := payload["system_instruction"]; ok {
			key = "system_instruction"
		}
		if instruction, ok := payload[key]; ok {
			payload[key], applied = prependPromptFingerprintToText(instruction, fingerprint)
		}
		if !applied {
			contents, _ := payload["contents"].([]any)
			// Gemini treats an omitted content role as user input.
			applied = prependPromptFingerprintToMessages(contents, fingerprint, "user", "")
		}
	default:
		return nil, false, fmt.Errorf("unsupported upstream cache control format: %s", format)
	}

	if !applied {
		return body, false, nil
	}
	updated, err := common.Marshal(payload)
	return updated, true, err
}

func prependPromptFingerprintToMessages(messages []any, fingerprint string, roles ...string) bool {
	for _, item := range messages {
		message, ok := item.(map[string]any)
		if !ok || !containsString(roles, common.Interface2String(message["role"])) {
			continue
		}
		content, exists := message["content"]
		if !exists {
			content = message["parts"]
		}
		updated, applied := prependPromptFingerprintToText(content, fingerprint)
		if !applied {
			continue
		}
		if _, exists := message["content"]; exists {
			message["content"] = updated
		} else {
			message["parts"] = updated
		}
		return true
	}
	return false
}

func prependPromptFingerprintToText(value any, fingerprint string) (any, bool) {
	switch content := value.(type) {
	case string:
		if content == "" {
			return value, false
		}
		return fingerprint + content, true
	case []any:
		for index, item := range content {
			updated, applied := prependPromptFingerprintToText(item, fingerprint)
			if applied {
				content[index] = updated
				return content, true
			}
		}
	case map[string]any:
		if blockType, ok := content["type"].(string); ok && !containsString([]string{"message", "text", "input_text", "output_text"}, blockType) {
			return value, false
		}
		if text, ok := content["text"].(string); ok && text != "" {
			content["text"] = fingerprint + text
			return content, true
		}
		for _, key := range []string{"content", "parts"} {
			nested, exists := content[key]
			if !exists {
				continue
			}
			updated, applied := prependPromptFingerprintToText(nested, fingerprint)
			if applied {
				content[key] = updated
				return content, true
			}
		}
	}
	return value, false
}
