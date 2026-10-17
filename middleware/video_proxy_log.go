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
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/gin-gonic/gin"
)

const videoProxyLogBodyLimit = 16 * 1024

type videoProxyLogResponseWriter struct {
	gin.ResponseWriter
	body             bytes.Buffer
	structuredBody   bytes.Buffer
	structuredTooBig bool
	totalSize        int
	omitBody         bool
}

func (w *videoProxyLogResponseWriter) Write(data []byte) (int, error) {
	// 制品访问只统计实际写出的字节，正文和错误原因分别由流转发与结构化字段处理。
	if w.omitBody {
		written, err := w.ResponseWriter.Write(data)
		w.totalSize += written
		return written, err
	}
	w.totalSize += len(data)
	if w.body.Len() < videoProxyLogBodyLimit {
		remaining := videoProxyLogBodyLimit - w.body.Len()
		if len(data) > remaining {
			_, _ = w.body.Write(data[:remaining])
		} else {
			_, _ = w.body.Write(data)
		}
	}
	if !w.structuredTooBig && w.structuredBody.Len() < common.StructuredJSONLogInputLimit {
		remaining := common.StructuredJSONLogInputLimit - w.structuredBody.Len()
		if len(data) > remaining {
			_, _ = w.structuredBody.Write(data[:remaining])
			w.structuredTooBig = true
		} else {
			_, _ = w.structuredBody.Write(data)
		}
	}
	return w.ResponseWriter.Write(data)
}

func (w *videoProxyLogResponseWriter) WriteString(data string) (int, error) {
	return w.Write([]byte(data))
}

// VideoProxyLog 记录视频任务、素材及制品访问的客户端请求、最终响应。
// 中间件放在鉴权之前，确保鉴权失败和无请求体的查询请求也有完整路径与状态码。
func VideoProxyLog(mode string) gin.HandlerFunc {
	return func(c *gin.Context) {
		startedAt := time.Now()
		requestBody, requestBodyErr := "", ""
		if mode != "artifact" {
			requestBody, requestBodyErr = readVideoProxyJSONRequestBody(c)
		}
		path := ""
		method := ""
		if c.Request != nil {
			method = c.Request.Method
			if c.Request.URL != nil {
				path = c.Request.URL.Path
			}
		}
		requestMessage := fmt.Sprintf(
			"video_client_request mode=%q method=%q path=%q body=%s",
			mode, method, path, logger.FormatPayloadForLog(requestBody),
		)
		if requestBodyErr != "" {
			requestMessage += fmt.Sprintf(" body_error=%q", requestBodyErr)
		}
		logger.LogInfo(c, requestMessage)

		originalWriter := c.Writer
		responseWriter := &videoProxyLogResponseWriter{ResponseWriter: originalWriter, omitBody: mode == "artifact"}
		c.Writer = responseWriter
		c.Next()
		c.Writer = originalWriter

		statusCode := responseWriter.Status()
		artifactFields := ""
		errorCode := common.GetContextKeyString(c, constant.ContextKeyTaskArtifactErrorCode)
		if mode == "artifact" {
			taskID := c.Param("key")
			if taskID == "" {
				taskID = c.Param("task_id")
			}
			artifactKey := c.Param("artifact_key")
			if artifactKey == "" {
				artifactKey = "video"
			}
			artifactFields = fmt.Sprintf(
				" public_task_id=%q artifact_key=%q upstream_status_code=%d error_code=%q bytes=%d",
				taskID, artifactKey,
				common.GetContextKeyInt(c, constant.ContextKeyTaskArtifactUpstreamStatus),
				errorCode, responseWriter.totalSize,
			)
		}
		message := fmt.Sprintf(
			"video_client_response duration_ms=%d model=%q user_id=%d token_id=%d channel_id=%d channel_name=%q status_code=%d%s body=%s",
			time.Since(startedAt).Milliseconds(),
			c.GetString("original_model"),
			c.GetInt("id"),
			c.GetInt("token_id"),
			c.GetInt("channel_id"),
			c.GetString("channel_name"),
			statusCode,
			artifactFields,
			logger.FormatPayloadForLog(videoProxyResponseLogBody(responseWriter)),
		)
		if statusCode >= http.StatusBadRequest || errorCode != "" {
			logger.LogWarn(c, message)
			return
		}
		logger.LogInfo(c, message)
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
	if storage.Size() <= common.StructuredJSONLogInputLimit {
		body, bytesErr := storage.Bytes()
		if bytesErr != nil {
			return "", bytesErr.Error()
		}
		if _, seekErr := storage.Seek(0, io.SeekStart); seekErr == nil {
			c.Request.Body = io.NopCloser(storage)
		}
		if len(body) <= videoProxyLogBodyLimit {
			return string(body), ""
		}
		return string(common.TruncateJSONTextFieldsForLog(body, videoProxyLogBodyLimit)), ""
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
	return fmt.Sprintf("%s... [truncated, original_length=%d, limit=%d]", bytes.ToValidUTF8(body[:videoProxyLogBodyLimit], []byte("?")), storage.Size(), videoProxyLogBodyLimit), ""
}

func videoProxyResponseLogBody(writer *videoProxyLogResponseWriter) string {
	if writer == nil || writer.totalSize == 0 {
		return ""
	}
	if writer.omitBody {
		return "<omitted>"
	}
	body := writer.body.String()
	if writer.totalSize <= videoProxyLogBodyLimit {
		return body
	}
	if !writer.structuredTooBig && writer.structuredBody.Len() == writer.totalSize {
		return string(common.TruncateJSONTextFieldsForLog(writer.structuredBody.Bytes(), videoProxyLogBodyLimit))
	}
	return fmt.Sprintf("%s... [truncated, original_length=%d, limit=%d]", body, writer.totalSize, videoProxyLogBodyLimit)
}
