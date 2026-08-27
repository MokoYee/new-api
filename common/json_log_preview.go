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
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"
)

// StructuredJSONLogInputLimit 限制结构化日志预览器为解析而额外保留的输入大小。
// 请求本身仍使用 MaxRequestBodyMB 控制；超过该值时日志回退到字节预览，避免排障逻辑放大内存占用。
const StructuredJSONLogInputLimit = 1 << 20

type jsonLogTextField struct {
	container map[string]any
	key       string
	value     string
}

// TruncateJSONTextFieldsForLog 只截断 content 中 type=text 对象的 text 字段。
// 其它字段和数组项保持完整，并始终返回合法 JSON；非 JSON 输入沿用字节预览语义。
func TruncateJSONTextFieldsForLog(body []byte, limit int) []byte {
	if len(body) == 0 || limit <= 0 {
		return body
	}
	if len(body) > StructuredJSONLogInputLimit {
		return truncateJSONLogBytes(body, limit)
	}

	var payload any
	if err := Unmarshal(body, &payload); err != nil {
		return truncateJSONLogBytes(body, limit)
	}
	canonical, err := Marshal(payload)
	if err != nil || len(canonical) <= limit {
		if err != nil {
			return truncateJSONLogBytes(body, limit)
		}
		return canonical
	}

	fields := make([]jsonLogTextField, 0)
	collectJSONLogTextFields(payload, false, &fields)
	if len(fields) == 0 {
		// 没有可以安全缩短的 text 字段时，不破坏其它 JSON 字段。
		return canonical
	}

	marker := make([]string, len(fields))
	for index, field := range fields {
		marker[index] = fmt.Sprintf("... [text truncated, original_length=%d]", utf8.RuneCountInString(field.value))
		field.container[field.key] = marker[index]
	}

	// 先给每个 text 放置最短标记，再按原字段顺序尽可能恢复前缀。
	// 这样素材、参数和后续 content 项始终保留，只有 text 尾部被削减。
	for index, field := range fields {
		original := field.value
		field.container[field.key] = original
		full := marshalJSONLogValue(payload)
		if len(full) <= limit {
			continue
		}

		field.container[field.key] = marker[index]
		runeCount := utf8.RuneCountInString(original)
		low, high := 0, runeCount
		best := marker[index]
		for low <= high {
			middle := low + (high-low)/2
			candidate := truncateJSONLogTextValue(original, middle, marker[index])
			field.container[field.key] = candidate
			if result := marshalJSONLogValue(payload); len(result) <= limit {
				best = candidate
				low = middle + 1
			} else {
				high = middle - 1
			}
		}
		field.container[field.key] = best
	}

	return marshalJSONLogValue(payload)
}

func collectJSONLogTextFields(value any, withinContent bool, fields *[]jsonLogTextField) {
	switch typed := value.(type) {
	case map[string]any:
		if withinContent {
			contentType, _ := typed["type"].(string)
			text, ok := typed["text"].(string)
			if strings.EqualFold(strings.TrimSpace(contentType), "text") && ok && text != "" {
				*fields = append(*fields, jsonLogTextField{container: typed, key: "text", value: text})
			}
		}
		for key, child := range typed {
			if key == "content" {
				collectJSONLogTextFields(child, true, fields)
				continue
			}
			collectJSONLogTextFields(child, withinContent, fields)
		}
	case []any:
		for _, child := range typed {
			collectJSONLogTextFields(child, withinContent, fields)
		}
	}
}

func truncateJSONLogTextValue(value string, runeCount int, marker string) string {
	runes := []rune(value)
	if runeCount >= len(runes) {
		return value
	}
	if runeCount < 0 {
		runeCount = 0
	}
	return string(runes[:runeCount]) + marker
}

func marshalJSONLogValue(value any) []byte {
	result, err := Marshal(value)
	if err != nil {
		return nil
	}
	return result
}

func truncateJSONLogBytes(body []byte, limit int) []byte {
	if len(body) <= limit {
		return body
	}
	return []byte(fmt.Sprintf(
		"%s... [truncated, original_length=%d, limit=%d]",
		bytes.ToValidUTF8(body[:limit], []byte("?")), len(body), limit,
	))
}
