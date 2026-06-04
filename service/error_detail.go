package service

import (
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
const errorDetailDefaultMaxBytes = 32 * 1024

// errorDetailMaxBytes returns the per-field byte cap for captured error detail,
// falling back to a sane default if misconfigured.
func errorDetailMaxBytes() int {
	n := constant.ErrorLogDetailMaxBytes
	if n <= 0 {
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

// TruncateForErrorDetail truncates a raw upstream response body to the
// configured byte cap. Used by RelayErrorHandler when stashing the body.
func TruncateForErrorDetail(b []byte) string {
	return truncateBytes(b, errorDetailMaxBytes())
}

// ReadRequestBodyForErrorDetail re-reads the cached request body (bounded by the
// configured cap) without disturbing downstream readers. It deliberately uses
// io.LimitReader rather than BodyStorage.Bytes() so a disk-backed body is never
// fully materialized into the heap.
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
