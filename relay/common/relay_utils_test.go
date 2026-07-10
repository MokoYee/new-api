package common

import (
	"testing"

	"github.com/stretchr/testify/require"
)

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
	require.Equal(t, 108900, completionTokens)
	require.Equal(t, 108900, totalTokens)
}

func TestExtractTaskUsageTokensFromWrappedTaskResponse(t *testing.T) {
	body := []byte(`{
		"code": "success",
		"data": {
			"data": {
				"task": {
					"usage": {
						"completion_tokens": 108900,
						"total_tokens": 108900
					}
				}
			}
		}
	}`)

	completionTokens, totalTokens := ExtractTaskUsageTokens(body)
	require.Equal(t, 108900, completionTokens)
	require.Equal(t, 108900, totalTokens)
}
