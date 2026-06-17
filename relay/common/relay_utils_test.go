package common

import "testing"

func TestExtractTaskUsageTokensFromNestedTaskResponse(t *testing.T) {
	body := []byte(`{
		"code": "success",
		"data": {
			"data": {
				"usage": {
					"completion_tokens": 108900,
					"total_tokens": 108900
				}
			}
		}
	}`)

	completionTokens, totalTokens := ExtractTaskUsageTokens(body)
	if completionTokens != 108900 {
		t.Fatalf("completion tokens = %d", completionTokens)
	}
	if totalTokens != 108900 {
		t.Fatalf("total tokens = %d", totalTokens)
	}
}
