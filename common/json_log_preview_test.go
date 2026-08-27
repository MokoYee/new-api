/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
package common

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTruncateJSONTextFieldsForLogPreservesTrailingContentItems(t *testing.T) {
	text := strings.Repeat("电影级分镜与英文对白。", 2000)
	body, err := Marshal(map[string]any{
		"model": "doubao-seedance-2-5",
		"content": []any{
			map[string]any{"type": "text", "text": text},
			map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": "asset://asset-after-text"},
				"role":      "reference_image",
			},
		},
		"resolution": "1080p",
		"duration":   10,
	})
	require.NoError(t, err)

	preview := TruncateJSONTextFieldsForLog(body, 4096)
	require.LessOrEqual(t, len(preview), 4096)
	var decoded map[string]any
	require.NoError(t, Unmarshal(preview, &decoded))

	content, ok := decoded["content"].([]any)
	require.True(t, ok)
	require.Len(t, content, 2)
	textItem, ok := content[0].(map[string]any)
	require.True(t, ok)
	truncatedText, ok := textItem["text"].(string)
	require.True(t, ok)
	assert.True(t, strings.HasPrefix(truncatedText, "电影级分镜与英文对白。"))
	assert.Contains(t, truncatedText, "text truncated")
	assert.Equal(t, "asset://asset-after-text", content[1].(map[string]any)["image_url"].(map[string]any)["url"])
	assert.Equal(t, "1080p", decoded["resolution"])
	assert.Equal(t, float64(10), decoded["duration"])
}

func TestTruncateJSONTextFieldsForLogTruncatesOnlyTextFields(t *testing.T) {
	firstText := strings.Repeat("first ", 1000)
	secondText := strings.Repeat("second ", 1000)
	body, err := Marshal(map[string]any{
		"content": []any{
			map[string]any{"type": "text", "text": firstText},
			map[string]any{"type": "text", "text": secondText},
		},
		"metadata": map[string]any{
			"text": "this field is not a content text item",
		},
	})
	require.NoError(t, err)

	preview := TruncateJSONTextFieldsForLog(body, 2048)
	var decoded map[string]any
	require.NoError(t, Unmarshal(preview, &decoded))
	assert.Equal(t, "this field is not a content text item", decoded["metadata"].(map[string]any)["text"])
	content := decoded["content"].([]any)
	assert.Contains(t, content[0].(map[string]any)["text"], "text truncated")
	assert.Contains(t, content[1].(map[string]any)["text"], "text truncated")
}

func TestTruncateJSONTextFieldsForLogKeepsValidNonTextJSONWhenNoTextCanBeTrimmed(t *testing.T) {
	body, err := Marshal(map[string]any{
		"content": []any{map[string]any{
			"type": "image_url",
			"image_url": map[string]any{
				"url": "https://example.com/" + strings.Repeat("a", 3000),
			},
		}},
	})
	require.NoError(t, err)

	preview := TruncateJSONTextFieldsForLog(body, 128)
	assert.Greater(t, len(preview), 128)
	var decoded map[string]any
	require.NoError(t, Unmarshal(preview, &decoded))
}
