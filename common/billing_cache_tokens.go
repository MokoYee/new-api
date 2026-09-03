package common

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
)

type BillingCacheTokenSource string

const (
	BillingCacheTokenSourceNone   BillingCacheTokenSource = ""
	BillingCacheTokenSourceRead   BillingCacheTokenSource = "cache_read_tokens"
	BillingCacheTokenSourceLegacy BillingCacheTokenSource = "cache_tokens"
)

type BillingCacheReadTokensResult struct {
	Value         int64
	Source        BillingCacheTokenSource
	HasCacheField bool
	InvalidJSON   bool
	InvalidValue  bool
	Overflow      bool
}

type billingCacheTokenParseStatus uint8

const (
	billingCacheTokenAbsent billingCacheTokenParseStatus = iota
	billingCacheTokenValid
	billingCacheTokenInvalid
	billingCacheTokenOverflow
)

// ParseBillingCacheReadTokens extracts cache-read usage from a log's other JSON.
// cache_read_tokens takes precedence, with cache_tokens retained as a legacy fallback.
func ParseBillingCacheReadTokens(otherJSON string) BillingCacheReadTokensResult {
	var other map[string]json.RawMessage
	if err := UnmarshalJsonStr(otherJSON, &other); err != nil {
		return BillingCacheReadTokensResult{InvalidJSON: true}
	}

	result := BillingCacheReadTokensResult{Source: BillingCacheTokenSourceNone}
	fields := []struct {
		name   string
		source BillingCacheTokenSource
	}{
		{name: "cache_read_tokens", source: BillingCacheTokenSourceRead},
		{name: "cache_tokens", source: BillingCacheTokenSourceLegacy},
	}

	for _, field := range fields {
		raw, ok := other[field.name]
		if !ok {
			continue
		}
		result.HasCacheField = true

		value, status := parseBillingCacheToken(raw)
		switch status {
		case billingCacheTokenValid:
			result.Value = value
			result.Source = field.source
			return result
		case billingCacheTokenInvalid:
			result.InvalidValue = true
		case billingCacheTokenOverflow:
			result.Overflow = true
		}
	}

	return result
}

func parseBillingCacheToken(raw json.RawMessage) (int64, billingCacheTokenParseStatus) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return 0, billingCacheTokenAbsent
	}
	if len(trimmed) == 0 {
		return 0, billingCacheTokenInvalid
	}

	var digits string
	if trimmed[0] == '"' {
		if err := Unmarshal(trimmed, &digits); err != nil {
			return 0, billingCacheTokenInvalid
		}
	} else {
		digits = string(trimmed)
	}

	if digits == "" {
		return 0, billingCacheTokenInvalid
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, billingCacheTokenInvalid
		}
	}

	value, err := strconv.ParseUint(digits, 10, 64)
	if err != nil || value > math.MaxInt64 {
		return 0, billingCacheTokenOverflow
	}
	return int64(value), billingCacheTokenValid
}
