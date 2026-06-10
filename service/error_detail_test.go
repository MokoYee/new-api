package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// withErrorLogDetail toggles both gate flags for the duration of a test.
func withErrorLogDetail(t *testing.T, enabled bool, maxBytes int) {
	t.Helper()
	oldErr, oldDetail, oldMax := constant.ErrorLogEnabled, constant.ErrorLogDetailEnabled, constant.ErrorLogDetailMaxBytes
	constant.ErrorLogEnabled = enabled
	constant.ErrorLogDetailEnabled = enabled
	constant.ErrorLogDetailMaxBytes = maxBytes
	t.Cleanup(func() {
		constant.ErrorLogEnabled = oldErr
		constant.ErrorLogDetailEnabled = oldDetail
		constant.ErrorLogDetailMaxBytes = oldMax
	})
}

func TestTruncateForErrorDetailUnderCap(t *testing.T) {
	withErrorLogDetail(t, true, 1024)
	out := TruncateForErrorDetail([]byte("hello"))
	require.Equal(t, "hello", out)
}

func TestTruncateForErrorDetailOverCapAppendsMarker(t *testing.T) {
	withErrorLogDetail(t, true, 4)
	out := TruncateForErrorDetail([]byte("abcdefgh"))
	require.Equal(t, "abcd"+errorDetailTruncMarker, out)
}

func TestTruncateForErrorDetailBacksOffToUTF8Boundary(t *testing.T) {
	withErrorLogDetail(t, true, 4)
	// "中文" => each rune is 3 bytes (e4 b8 ad / e6 96 87). Cap=4 falls mid second rune
	// => must back off to 3 (end of first rune), never emitting invalid UTF-8.
	out := TruncateForErrorDetail([]byte("中文"))
	require.True(t, utf8.ValidString(out), "truncated output must be valid UTF-8: %q", out)
	require.Equal(t, "中"+errorDetailTruncMarker, out)
}

func TestErrorDetailMaxBytesFallback(t *testing.T) {
	oldMax := constant.ErrorLogDetailMaxBytes
	t.Cleanup(func() { constant.ErrorLogDetailMaxBytes = oldMax })
	constant.ErrorLogDetailMaxBytes = 0
	require.Equal(t, errorDetailDefaultMaxBytes, errorDetailMaxBytes())
	constant.ErrorLogDetailMaxBytes = -5
	require.Equal(t, errorDetailDefaultMaxBytes, errorDetailMaxBytes())
	constant.ErrorLogDetailMaxBytes = errorDetailMaxConfiguredBytes + 1
	require.Equal(t, errorDetailDefaultMaxBytes, errorDetailMaxBytes())
}

func TestSanitizeRequestHeadersMasksCredentials(t *testing.T) {
	withErrorLogDetail(t, true, 1024)
	gin.SetMode(gin.TestMode)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer sk-secret-123")
	req.Header.Set("X-Api-Key", "secret-key")
	req.Header.Set("X-Goog-Api-Key", "goog-secret")
	req.Header.Set("Cookie", "session=abc")
	req.Header.Set("X-Test-Trace", "abc123")
	c := &gin.Context{Request: req}

	headers := SanitizeRequestHeadersForErrorDetail(c)
	require.Equal(t, "***", headers["Authorization"])
	require.Equal(t, "***", headers["X-Api-Key"])
	require.Equal(t, "***", headers["X-Goog-Api-Key"])
	require.Equal(t, "***", headers["Cookie"])
	require.Equal(t, "abc123", headers["X-Test-Trace"])
}

func TestReadRequestBodyForErrorDetailBoundedAndReseekable(t *testing.T) {
	withErrorLogDetail(t, true, 4)
	gin.SetMode(gin.TestMode)
	body := "0123456789"
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	c := &gin.Context{Request: req}

	got, ok := ReadRequestBodyForErrorDetail(c)
	require.True(t, ok)
	require.Contains(t, got, "0")
	require.Contains(t, got, "789")
	require.Contains(t, got, errorDetailTruncMarker)

	// Offset must be reset so downstream readers still see the full body.
	storage, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	_, _ = storage.Seek(0, io.SeekStart)
	full, err := io.ReadAll(storage)
	require.NoError(t, err)
	require.Equal(t, body, string(full))
}

func TestReadRequestBodyForErrorDetailKeepsHeadAndTailWhenTruncated(t *testing.T) {
	withErrorLogDetail(t, true, 20)
	gin.SetMode(gin.TestMode)
	body := "HEAD-" + strings.Repeat("M", 80) + "-TAIL-END"
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	c := &gin.Context{Request: req}

	got, ok := ReadRequestBodyForErrorDetail(c)
	require.True(t, ok)
	require.Contains(t, got, "HEAD-")
	require.Contains(t, got, "-TAIL-END")
	require.Contains(t, got, errorDetailTruncMarker)
	require.NotContains(t, got, strings.Repeat("M", 40))
}

func TestReadRequestBodyForErrorDetailPreservesJSONStructureAndTruncatesLongFields(t *testing.T) {
	withErrorLogDetail(t, true, 1024)
	gin.SetMode(gin.TestMode)
	longContent := "BEGIN-" + strings.Repeat("用户输入", 200) + "-END"
	body := `{"model":"gpt-test","messages":[{"role":"user","content":"` + longContent + `"}],"stream":true,"stream_options":{"include_usage":true}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	c := &gin.Context{Request: req}

	got, ok := ReadRequestBodyForErrorDetail(c)
	require.True(t, ok)
	require.True(t, utf8.ValidString(got), "request_body preview must be valid UTF-8: %q", got)
	require.Contains(t, got, `"model":"gpt-test"`)
	require.Contains(t, got, `"messages"`)
	require.Contains(t, got, `"stream_options"`)
	require.Contains(t, got, "BEGIN-")
	require.Contains(t, got, "-END")
	require.Contains(t, got, "...[truncated ")
	require.LessOrEqual(t, len(got), 1024+len(errorDetailTruncMarker))
}

func TestReadRequestBodyForErrorDetailTruncatesLongJSONArray(t *testing.T) {
	withErrorLogDetail(t, true, 512)
	gin.SetMode(gin.TestMode)
	items := make([]string, 0, 20)
	for i := 0; i < 20; i++ {
		items = append(items, `{"role":"user","content":"item-`+strconv.Itoa(i)+`"}`)
	}
	body := `{"messages":[` + strings.Join(items, ",") + `],"model":"gpt-test"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	c := &gin.Context{Request: req}

	got, ok := ReadRequestBodyForErrorDetail(c)
	require.True(t, ok)
	require.Contains(t, got, `"_omitted_items"`)
	require.Contains(t, got, "item-0")
	require.Contains(t, got, "item-19")
}

func TestReadRequestBodyForErrorDetailCapsNestedJSONDepth(t *testing.T) {
	withErrorLogDetail(t, true, 4096)
	gin.SetMode(gin.TestMode)
	body := strings.Repeat(`{"a":`, errorDetailMaxJSONPreviewDepth+8) + `"leaf"` + strings.Repeat(`}`, errorDetailMaxJSONPreviewDepth+8)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	c := &gin.Context{Request: req}

	got, ok := ReadRequestBodyForErrorDetail(c)
	require.True(t, ok)
	require.True(t, utf8.ValidString(got), "request_body preview must be valid UTF-8: %q", got)
	require.Contains(t, got, errorDetailTruncMarker)
}

func TestReadRequestBodyForErrorDetailKeepsHeadUTF8Valid(t *testing.T) {
	withErrorLogDetail(t, true, 8)
	gin.SetMode(gin.TestMode)
	// cap=8 => head budget is 2 bytes. The first rune "中" is 3 bytes, so the
	// head cut lands in the middle of a rune and must be dropped/backed off.
	body := "中文" + strings.Repeat("M", 20) + "尾部"
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	c := &gin.Context{Request: req}

	got, ok := ReadRequestBodyForErrorDetail(c)
	require.True(t, ok)
	require.True(t, utf8.ValidString(got), "request_body preview must be valid UTF-8: %q", got)
	require.Contains(t, got, "尾部")
}

func TestReadRequestBodyForErrorDetailTinyCapHonorsTailPriority(t *testing.T) {
	withErrorLogDetail(t, true, 1)
	gin.SetMode(gin.TestMode)
	body := "abcdef"
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	c := &gin.Context{Request: req}

	got, ok := ReadRequestBodyForErrorDetail(c)
	require.True(t, ok)
	require.Equal(t, errorDetailTruncMarker+"f", got)
}

func TestRelayErrorHandlerStashesResponseBodyFor4xx(t *testing.T) {
	withErrorLogDetail(t, true, 1024)
	body := `{"error":{"message":"bad request param","type":"invalid_request_error"}}`
	resp := &http.Response{
		StatusCode: http.StatusBadRequest,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
	newAPIError := RelayErrorHandler(context.Background(), resp, false)
	require.NotNil(t, newAPIError)
	require.Equal(t, body, newAPIError.GetResponseBody())
	require.Equal(t, http.StatusBadRequest, newAPIError.GetUpstreamStatusCode())
}

func TestRelayErrorHandlerDoesNotStashFor5xx(t *testing.T) {
	withErrorLogDetail(t, true, 1024)
	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"oops"}}`)),
	}
	newAPIError := RelayErrorHandler(context.Background(), resp, false)
	require.NotNil(t, newAPIError)
	require.Empty(t, newAPIError.GetResponseBody())
	require.Equal(t, 0, newAPIError.GetUpstreamStatusCode())
}

func TestRelayErrorHandlerDoesNotStashWhenDisabled(t *testing.T) {
	withErrorLogDetail(t, false, 1024)
	resp := &http.Response{
		StatusCode: http.StatusBadRequest,
		Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"bad"}}`)),
	}
	newAPIError := RelayErrorHandler(context.Background(), resp, false)
	require.NotNil(t, newAPIError)
	require.Empty(t, newAPIError.GetResponseBody())
	require.Equal(t, 0, newAPIError.GetUpstreamStatusCode())
}
