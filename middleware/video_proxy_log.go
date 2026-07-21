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
		requestID := c.GetString(common.RequestIdKey)
		logger.LogInfo(c.Request.Context(), fmt.Sprintf(
			"video_proxy_context request_id=%q mode=%q method=%q path=%q uri=%q",
			requestID, mode, method, path, uri,
		))
		requestMessage := fmt.Sprintf(
			"video_proxy_request request_id=%q body=%s",
			requestID, logger.FormatPayloadForLog(requestBody),
		)
		if requestBodyErr != "" {
			requestMessage += fmt.Sprintf(" body_error=%q", requestBodyErr)
		}
		logger.LogInfo(c.Request.Context(), requestMessage)

		originalWriter := c.Writer
		responseWriter := &videoProxyLogResponseWriter{ResponseWriter: originalWriter}
		c.Writer = responseWriter
		c.Next()
		c.Writer = originalWriter

		statusCode := responseWriter.Status()
		message := fmt.Sprintf(
			"video_proxy_response request_id=%q status_code=%d duration_ms=%d model=%q user_id=%d token_id=%d channel_id=%d channel_name=%q body=%s",
			requestID,
			statusCode,
			time.Since(startedAt).Milliseconds(),
			c.GetString("original_model"),
			c.GetInt("id"),
			c.GetInt("token_id"),
			c.GetInt("channel_id"),
			c.GetString("channel_name"),
			logger.FormatPayloadForLog(videoProxyResponseLogBody(responseWriter)),
		)
		if statusCode >= http.StatusBadRequest {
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
