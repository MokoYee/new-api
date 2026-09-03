package common

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseBillingCacheReadTokens(t *testing.T) {
	tests := []struct {
		name          string
		otherJSON     string
		wantValue     int64
		wantSource    BillingCacheTokenSource
		wantField     bool
		wantJSONError bool
		wantInvalid   bool
		wantOverflow  bool
	}{
		{name: "empty object", otherJSON: `{}`},
		{name: "null object", otherJSON: `null`},
		{name: "empty JSON", otherJSON: ``, wantJSONError: true},
		{name: "invalid JSON", otherJSON: `{`, wantJSONError: true},
		{name: "legacy number", otherJSON: `{"cache_tokens":123}`, wantValue: 123, wantSource: BillingCacheTokenSourceLegacy, wantField: true},
		{name: "read number", otherJSON: `{"cache_read_tokens":123}`, wantValue: 123, wantSource: BillingCacheTokenSourceRead, wantField: true},
		{name: "read preferred", otherJSON: `{"cache_read_tokens":123,"cache_tokens":456}`, wantValue: 123, wantSource: BillingCacheTokenSourceRead, wantField: true},
		{name: "zero read preferred", otherJSON: `{"cache_read_tokens":0,"cache_tokens":456}`, wantSource: BillingCacheTokenSourceRead, wantField: true},
		{name: "null read", otherJSON: `{"cache_read_tokens":null}`, wantField: true},
		{name: "null read falls back", otherJSON: `{"cache_read_tokens":null,"cache_tokens":456}`, wantValue: 456, wantSource: BillingCacheTokenSourceLegacy, wantField: true},
		{name: "invalid read falls back", otherJSON: `{"cache_read_tokens":"bad","cache_tokens":456}`, wantValue: 456, wantSource: BillingCacheTokenSourceLegacy, wantField: true, wantInvalid: true},
		{name: "overflow read falls back", otherJSON: `{"cache_read_tokens":9223372036854775808,"cache_tokens":456}`, wantValue: 456, wantSource: BillingCacheTokenSourceLegacy, wantField: true, wantOverflow: true},
		{name: "read digit string", otherJSON: `{"cache_read_tokens":"123"}`, wantValue: 123, wantSource: BillingCacheTokenSourceRead, wantField: true},
		{name: "read empty string", otherJSON: `{"cache_read_tokens":""}`, wantField: true, wantInvalid: true},
		{name: "read string leading space", otherJSON: `{"cache_read_tokens":" 123"}`, wantField: true, wantInvalid: true},
		{name: "read string plus sign", otherJSON: `{"cache_read_tokens":"+123"}`, wantField: true, wantInvalid: true},
		{name: "read string negative", otherJSON: `{"cache_read_tokens":"-1"}`, wantField: true, wantInvalid: true},
		{name: "read string decimal", otherJSON: `{"cache_read_tokens":"1.5"}`, wantField: true, wantInvalid: true},
		{name: "read string exponent", otherJSON: `{"cache_read_tokens":"1e3"}`, wantField: true, wantInvalid: true},
		{name: "read negative number", otherJSON: `{"cache_read_tokens":-1}`, wantField: true, wantInvalid: true},
		{name: "read decimal number", otherJSON: `{"cache_read_tokens":1.5}`, wantField: true, wantInvalid: true},
		{name: "read exponent number", otherJSON: `{"cache_read_tokens":1e3}`, wantField: true, wantInvalid: true},
		{name: "read boolean", otherJSON: `{"cache_read_tokens":true}`, wantField: true, wantInvalid: true},
		{name: "read array", otherJSON: `{"cache_read_tokens":[]}`, wantField: true, wantInvalid: true},
		{name: "read object", otherJSON: `{"cache_read_tokens":{}}`, wantField: true, wantInvalid: true},
		{name: "max int64", otherJSON: `{"cache_read_tokens":9223372036854775807}`, wantValue: math.MaxInt64, wantSource: BillingCacheTokenSourceRead, wantField: true},
		{name: "number overflow", otherJSON: `{"cache_read_tokens":9223372036854775808}`, wantField: true, wantOverflow: true},
		{name: "string overflow", otherJSON: `{"cache_read_tokens":"9223372036854775808"}`, wantField: true, wantOverflow: true},
		{name: "uint64 overflow", otherJSON: `{"cache_read_tokens":18446744073709551616}`, wantField: true, wantOverflow: true},
		{name: "creation tokens ignored", otherJSON: `{"cache_creation_tokens":100}`},
		{name: "write tokens ignored", otherJSON: `{"cache_write_tokens":100}`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := ParseBillingCacheReadTokens(test.otherJSON)
			assert.Equal(t, test.wantValue, result.Value)
			assert.Equal(t, test.wantSource, result.Source)
			assert.Equal(t, test.wantField, result.HasCacheField)
			assert.Equal(t, test.wantJSONError, result.InvalidJSON)
			assert.Equal(t, test.wantInvalid, result.InvalidValue)
			assert.Equal(t, test.wantOverflow, result.Overflow)
		})
	}
}
