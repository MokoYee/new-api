package middleware

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/gin-gonic/gin"
)

const videoProxyLogBodyLimit = 16 * 1024

type videoProxyLogEntry struct {
	Type             string `json:"type"`
	Mode             string `json:"mode"`
	RequestID        string `json:"request_id,omitempty"`
	Method           string `json:"method"`
	Path             string `json:"path"`
	URI              string `json:"uri"`
	Model            string `json:"model,omitempty"`
	UserID           int    `json:"user_id,omitempty"`
	TokenID          int    `json:"token_id,omitempty"`
	ChannelID        int    `json:"channel_id,omitempty"`
	ChannelName      string `json:"channel_name,omitempty"`
	StatusCode       int    `json:"status_code"`
	DurationMs       int64  `json:"duration_ms"`
	RequestBody      string `json:"request_body,omitempty"`
	RequestBodyError string `json:"request_body_error,omitempty"`
	ResponseBody     string `json:"response_body,omitempty"`
}

type videoProxyLogResponseWriter struct {
	gin.ResponseWriter
	body      bytes.Buffer
	totalSize int
}

func (w *videoProxyLogResponseWriter) Write(data []byte) (int, error) {
	w.totalSize += len(data)
	if w.body.Len() < videoProxyLogBodyLimit {
		remaining := videoProxyLogBodyLimit - w.body.Len()
		if len(data) > remaining {
			_, _ = w.body.Write(data[:remaining])
		} else {
			_, _ = w.body.Write(data)
		}
	}
	return w.ResponseWriter.Write(data)
}

func (w *videoProxyLogResponseWriter) WriteString(data string) (int, error) {
	return w.Write([]byte(data))
}

// VideoProxyLog 记录视频任务和本地素材门面的客户端请求、最终响应。
// 中间件放在鉴权之前，确保鉴权失败和无请求体的查询请求也有完整 URI 与状态码。
func VideoProxyLog(mode string) gin.HandlerFunc {
	return func(c *gin.Context) {
		startedAt := time.Now()
		requestBody, requestBodyErr := readVideoProxyJSONRequestBody(c)

		originalWriter := c.Writer
		responseWriter := &videoProxyLogResponseWriter{ResponseWriter: originalWriter}
		c.Writer = responseWriter
		c.Next()
		c.Writer = originalWriter

		path := strings.TrimSpace(c.FullPath())
		uri := ""
		method := ""
		if c.Request != nil {
			method = c.Request.Method
			if c.Request.URL != nil {
				uri = c.Request.URL.RequestURI()
				if path == "" {
					path = c.Request.URL.Path
				}
			}
		}
		entry := videoProxyLogEntry{
			Type:             "video_proxy",
			Mode:             mode,
			RequestID:        c.GetString(common.RequestIdKey),
			Method:           method,
			Path:             path,
			URI:              uri,
			Model:            c.GetString("original_model"),
			UserID:           c.GetInt("id"),
			TokenID:          c.GetInt("token_id"),
			ChannelID:        c.GetInt("channel_id"),
			ChannelName:      c.GetString("channel_name"),
			StatusCode:       responseWriter.Status(),
			DurationMs:       time.Since(startedAt).Milliseconds(),
			RequestBody:      requestBody,
			RequestBodyError: requestBodyErr,
			ResponseBody:     videoProxyResponseLogBody(responseWriter),
		}
		payload, err := common.Marshal(entry)
		if err != nil {
			logger.LogWarn(c.Request.Context(), "video_proxy log marshal failed: "+err.Error())
			return
		}
		message := "video_proxy " + string(payload)
		if entry.StatusCode >= http.StatusBadRequest {
			logger.LogWarn(c.Request.Context(), message)
			return
		}
		logger.LogInfo(c.Request.Context(), message)
	}
}

func readVideoProxyJSONRequestBody(c *gin.Context) (string, string) {
	if c == nil || c.Request == nil || c.Request.Body == nil || c.Request.Body == http.NoBody {
		return "", ""
	}
	mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		return "", ""
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return "", err.Error()
	}
	if _, err = storage.Seek(0, io.SeekStart); err != nil {
		return "", err.Error()
	}
	body, err := io.ReadAll(io.LimitReader(storage, videoProxyLogBodyLimit+1))
	if _, seekErr := storage.Seek(0, io.SeekStart); seekErr == nil {
		c.Request.Body = io.NopCloser(storage)
	} else if err == nil {
		err = seekErr
	}
	if err != nil {
		return "", err.Error()
	}
	if storage.Size() <= videoProxyLogBodyLimit {
		return string(body), ""
	}
	return fmt.Sprintf("%s... [truncated, original_length=%d, limit=%d]", body[:videoProxyLogBodyLimit], storage.Size(), videoProxyLogBodyLimit), ""
}

func videoProxyResponseLogBody(writer *videoProxyLogResponseWriter) string {
	if writer == nil || writer.totalSize == 0 {
		return ""
	}
	body := writer.body.String()
	if writer.totalSize <= videoProxyLogBodyLimit {
		return body
	}
	return fmt.Sprintf("%s... [truncated, original_length=%d, limit=%d]", body, writer.totalSize, videoProxyLogBodyLimit)
}
