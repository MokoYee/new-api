package service

import (
	"fmt"
	"io"
	"net/textproto"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"github.com/gin-gonic/gin"
)

// sensitiveHeadersLower mirrors the credential subset of the (unexported)
// passthroughSkipHeaderNamesLower in relay/channel/api_request.go. These header
// values are replaced with a placeholder before being written to the error log.
var sensitiveHeadersLower = map[string]struct{}{
	"authorization":       {},
	"x-api-key":           {},
	"x-goog-api-key":      {},
	"cookie":              {},
	"proxy-authorization": {},
	"api-key":             {}, // azure
}

const errorDetailTruncMarker = "...[truncated]"
const errorDetailJSONTruncMarker = "...[truncated %d bytes]..."
const errorDetailDefaultMaxBytes = 32 * 1024
const errorDetailMaxConfiguredBytes = 1024 * 1024
const errorDetailMinStringPreviewBytes = 64
const errorDetailMaxJSONPreviewPasses = 8
const errorDetailMaxJSONPreviewDepth = 32

// errorDetailMaxBytes returns the per-field byte cap for captured error detail,
// falling back to a sane default if misconfigured.
func errorDetailMaxBytes() int {
	n := constant.ErrorLogDetailMaxBytes
	if n <= 0 {
		n = errorDetailDefaultMaxBytes
	}
	if n > errorDetailMaxConfiguredBytes {
		n = errorDetailDefaultMaxBytes
	}
	return n
}

func truncateBytes(b []byte, capBytes int) string {
	if len(b) <= capBytes {
		return string(b)
	}
	// 回退到最近的合法 UTF-8 边界，避免在多字节字符中间切断产生非法序列（最多回退 3 字节）。
	cut := capBytes
	for cut > 0 && !utf8.Valid(b[:cut]) {
		cut--
	}
	return string(b[:cut]) + errorDetailTruncMarker
}

func truncateString(s string, capBytes int) string {
	if len(s) <= capBytes {
		return s
	}
	cut := capBytes
	for cut > 0 && !utf8.ValidString(s[:cut]) {
		cut--
	}
	return s[:cut] + errorDetailTruncMarker
}

func splitHeadTailBudget(capBytes int) (int, int) {
	if capBytes <= 1 {
		return 0, 1
	}
	headBytes := capBytes / 4
	tailBytes := capBytes - headBytes
	return headBytes, tailBytes
}

func validUTF8Prefix(b []byte) string {
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return string(b)
}

func validUTF8Suffix(b []byte, maxBytes int) string {
	if len(b) <= maxBytes {
		for len(b) > 0 && !utf8.Valid(b) {
			b = b[1:]
		}
		return string(b)
	}
	start := len(b) - maxBytes
	for start < len(b) && !utf8.Valid(b[start:]) {
		start++
	}
	return string(b[start:])
}

func readRequestBodyHeadTail(storage common.BodyStorage, capBytes int) (string, error) {
	size := storage.Size()
	if size <= int64(capBytes) {
		if _, err := storage.Seek(0, io.SeekStart); err != nil {
			return "", err
		}
		data, err := io.ReadAll(storage)
		if err != nil {
			return "", err
		}
		return string(data), nil
	}

	headBytes, tailBytes := splitHeadTailBudget(capBytes)
	head := []byte(nil)
	if headBytes > 0 {
		if _, err := storage.Seek(0, io.SeekStart); err != nil {
			return "", err
		}
		var err error
		head, err = io.ReadAll(io.LimitReader(storage, int64(headBytes)))
		if err != nil {
			return "", err
		}
	}

	// 多读最多 3 字节，便于从 tail 起点回退/前进到合法 UTF-8 边界。
	tailReadBytes := tailBytes + 3
	if int64(tailReadBytes) > size {
		tailReadBytes = int(size)
	}
	if _, err := storage.Seek(-int64(tailReadBytes), io.SeekEnd); err != nil {
		return "", err
	}
	tail, err := io.ReadAll(storage)
	if err != nil {
		return "", err
	}

	return validUTF8Prefix(head) + errorDetailTruncMarker + validUTF8Suffix(tail, tailBytes), nil
}

func structuredRequestBodyMaxBytes(capBytes int) int64 {
	const minReadBytes = 1024 * 1024
	const maxReadBytes = 8 * 1024 * 1024
	readBytes := capBytes * 256
	if readBytes < minReadBytes {
		readBytes = minReadBytes
	}
	if readBytes > maxReadBytes {
		readBytes = maxReadBytes
	}
	return int64(readBytes)
}

func minJSONStringPreviewBytes(capBytes int) int {
	if capBytes < 512 {
		n := capBytes / 8
		if n < 8 {
			return 8
		}
		return n
	}
	return errorDetailMinStringPreviewBytes
}

func initialJSONStringPreviewBytes(capBytes int) int {
	n := capBytes / 16
	if n < errorDetailMinStringPreviewBytes {
		return errorDetailMinStringPreviewBytes
	}
	if n > 4096 {
		return 4096
	}
	return n
}

func truncateJSONPreviewString(value string, keepBytes int) string {
	if len(value) <= keepBytes {
		return value
	}
	if keepBytes <= 0 {
		return errorDetailTruncMarker
	}
	headBytes := keepBytes / 2
	tailBytes := keepBytes - headBytes
	head := validUTF8Prefix([]byte(value[:min(headBytes, len(value))]))
	tail := validUTF8Suffix([]byte(value), tailBytes)
	omitted := len(value) - len(head) - len(tail)
	if omitted < 0 {
		omitted = 0
	}
	return head + fmt.Sprintf(errorDetailJSONTruncMarker, omitted) + tail
}

func previewJSONValue(value any, stringLimit int, arrayEdge int, depth int) any {
	if depth > errorDetailMaxJSONPreviewDepth {
		return errorDetailTruncMarker
	}
	switch typed := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(typed))
		for key, item := range typed {
			result[key] = previewJSONValue(item, stringLimit, arrayEdge, depth+1)
		}
		return result
	case []any:
		if len(typed) == 0 {
			return typed
		}
		if arrayEdge < 1 {
			arrayEdge = 1
		}
		if len(typed) <= arrayEdge*2+1 {
			result := make([]any, 0, len(typed))
			for _, item := range typed {
				result = append(result, previewJSONValue(item, stringLimit, arrayEdge, depth+1))
			}
			return result
		}
		result := make([]any, 0, arrayEdge*2+1)
		for i := 0; i < arrayEdge; i++ {
			result = append(result, previewJSONValue(typed[i], stringLimit, arrayEdge, depth+1))
		}
		result = append(result, map[string]any{
			"_omitted_items": len(typed) - arrayEdge*2,
		})
		for i := len(typed) - arrayEdge; i < len(typed); i++ {
			result = append(result, previewJSONValue(typed[i], stringLimit, arrayEdge, depth+1))
		}
		return result
	case string:
		return truncateJSONPreviewString(typed, stringLimit)
	default:
		return typed
	}
}

func buildJSONRequestBodyPreview(data []byte, capBytes int) (string, bool) {
	var parsed any
	if err := common.Unmarshal(data, &parsed); err != nil {
		return "", false
	}
	switch parsed.(type) {
	case map[string]any, []any:
	default:
		return "", false
	}

	initialStringLimit := initialJSONStringPreviewBytes(capBytes)
	minStringLimit := minJSONStringPreviewBytes(capBytes)
	for pass := 0; pass < errorDetailMaxJSONPreviewPasses; pass++ {
		stringLimit := initialStringLimit >> pass
		if stringLimit < minStringLimit {
			stringLimit = minStringLimit
		}
		arrayEdge := 3
		if pass >= 2 {
			arrayEdge = 2
		}
		if pass >= 4 {
			arrayEdge = 1
		}

		preview := previewJSONValue(parsed, stringLimit, arrayEdge, 0)
		previewBytes, err := common.Marshal(preview)
		if err != nil {
			return "", false
		}
		if len(previewBytes) <= capBytes {
			return string(previewBytes), true
		}
		if stringLimit == minStringLimit && arrayEdge == 1 {
			return truncateBytes(previewBytes, capBytes), true
		}
	}
	return "", false
}

// TruncateForErrorDetail truncates a raw upstream response body to the
// configured byte cap. Used by RelayErrorHandler when stashing the body.
func TruncateForErrorDetail(b []byte) string {
	return truncateBytes(b, errorDetailMaxBytes())
}

// ReadRequestBodyForErrorDetail re-reads the cached request body without
// disturbing downstream readers. Small JSON bodies are parsed into a structured
// preview so long fields can be shortened in place; larger or non-JSON bodies
// fall back to bounded head/tail capture.
func ReadRequestBodyForErrorDetail(c *gin.Context) (string, bool) {
	if c == nil {
		return "", false
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage == nil {
		return "", false
	}
	if _, err := storage.Seek(0, io.SeekStart); err != nil {
		return "", false
	}
	capBytes := errorDetailMaxBytes()
	if storage.Size() <= structuredRequestBodyMaxBytes(capBytes) {
		data, err := io.ReadAll(storage)
		_, _ = storage.Seek(0, io.SeekStart)
		if err == nil {
			if preview, ok := buildJSONRequestBodyPreview(data, capBytes); ok {
				return preview, true
			}
		}
	}
	body, err := readRequestBodyHeadTail(storage, capBytes)
	// Always reset the offset so we don't perturb any downstream body reuse.
	_, _ = storage.Seek(0, io.SeekStart)
	if err != nil {
		return "", false
	}
	return body, true
}

// SanitizeRequestHeadersForErrorDetail returns the client request headers with
// credential headers masked and values bounded by the configured cap.
func SanitizeRequestHeadersForErrorDetail(c *gin.Context) map[string]string {
	out := make(map[string]string)
	if c == nil || c.Request == nil {
		return out
	}
	capBytes := errorDetailMaxBytes()
	for name, vals := range c.Request.Header {
		canonical := textproto.CanonicalMIMEHeaderKey(name)
		if _, ok := sensitiveHeadersLower[strings.ToLower(name)]; ok {
			out[canonical] = "***"
			continue
		}
		out[canonical] = truncateString(strings.Join(vals, ", "), capBytes)
	}
	return out
}
