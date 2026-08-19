package controller

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/gin-gonic/gin"
)

const videoTaskCallbackLogBodyLimit = 16 << 10

type videoTaskCallbackPayload struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// VideoTaskCallback 接收视频任务状态回调。本阶段仅记录可检索日志，不改变任务或计费状态。
func VideoTaskCallback(c *gin.Context) {
	maxBodyBytes := common.GetAnonymousRequestBodyLimitBytes()
	if maxBodyBytes <= 0 {
		maxBodyBytes = 512 << 10
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxBodyBytes+1))
	if err != nil {
		logger.LogWarn(c.Request.Context(), fmt.Sprintf(
			"video_task_callback_rejected reason=%q client_ip=%q error=%q",
			"read_body_failed", c.ClientIP(), err.Error(),
		))
		c.Status(http.StatusBadRequest)
		return
	}
	if int64(len(body)) > maxBodyBytes {
		logger.LogWarn(c.Request.Context(), fmt.Sprintf(
			"video_task_callback_rejected reason=%q client_ip=%q payload_size=%d limit=%d",
			"body_too_large", c.ClientIP(), len(body), maxBodyBytes,
		))
		c.Status(http.StatusRequestEntityTooLarge)
		return
	}

	var payload videoTaskCallbackPayload
	if err = common.Unmarshal(body, &payload); err != nil {
		logger.LogWarn(c.Request.Context(), fmt.Sprintf(
			"video_task_callback_rejected reason=%q client_ip=%q payload_size=%d error=%q",
			"invalid_json", c.ClientIP(), len(body), err.Error(),
		))
		c.Status(http.StatusBadRequest)
		return
	}
	payload.ID = strings.TrimSpace(payload.ID)
	payload.Status = strings.TrimSpace(payload.Status)
	if payload.ID == "" || payload.Status == "" {
		logger.LogWarn(c.Request.Context(), fmt.Sprintf(
			"video_task_callback_rejected reason=%q task_id=%q status=%q client_ip=%q payload_size=%d",
			"missing_required_fields", payload.ID, payload.Status, c.ClientIP(), len(body),
		))
		c.Status(http.StatusBadRequest)
		return
	}

	upstreamRequestID := strings.TrimSpace(c.GetHeader("X-Request-Id"))
	if upstreamRequestID == "" {
		upstreamRequestID = strings.TrimSpace(c.GetHeader("Request-Id"))
	}
	errorCode := ""
	if payload.Error != nil {
		errorCode = strings.TrimSpace(payload.Error.Code)
	}
	logBody := body
	if len(logBody) > videoTaskCallbackLogBodyLimit {
		logBody = logBody[:videoTaskCallbackLogBodyLimit]
	}
	logBody = bytes.ToValidUTF8(logBody, []byte("?"))
	logger.LogInfo(c.Request.Context(), fmt.Sprintf(
		"video_task_callback_received task_id=%q status=%q upstream_request_id=%q error_code=%q client_ip=%q payload_size=%d body=%s",
		payload.ID,
		payload.Status,
		upstreamRequestID,
		errorCode,
		c.ClientIP(),
		len(body),
		logger.FormatPayloadForLog(string(logBody)),
	))
	c.Status(http.StatusOK)
}
