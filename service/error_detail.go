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
	// 多读 1 字节，使 truncateBytes 能判断是否发生截断，无需额外探测长度。
	data, err := io.ReadAll(io.LimitReader(storage, int64(capBytes)+1))
	// Always reset the offset so we don't perturb any downstream body reuse.
	_, _ = storage.Seek(0, io.SeekStart)
	if err != nil {
		return "", false
	}
	return truncateBytes(data, capBytes), true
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
