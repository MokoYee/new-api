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
package controller

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const videoVisualValidationCallbackQueryLimit = 16 << 10

// VideoVisualValidationCallback 接收真人认证 H5 回跳。本阶段仅记录脱敏日志，不改变认证会话或素材组状态。
func VideoVisualValidationCallback(c *gin.Context) {
	rawQuery := c.Request.URL.RawQuery
	if len(rawQuery) > videoVisualValidationCallbackQueryLimit {
		logger.LogWarn(c.Request.Context(), fmt.Sprintf(
			"video_visual_validation_callback_rejected reason=%q client_ip=%q query_size=%d limit=%d",
			"query_too_large", c.ClientIP(), len(rawQuery), videoVisualValidationCallbackQueryLimit,
		))
		c.Status(http.StatusRequestURITooLong)
		return
	}

	query := c.Request.URL.Query()
	redactedQuery := make(url.Values, len(query))
	bytedToken := ""
	resultCode := ""
	algorithmBaseRespCode := ""
	reqMeasureInfoValue := ""
	verifyType := ""
	for key, values := range query {
		normalizedKey := strings.ToLower(strings.TrimSpace(key))
		if len(values) > 0 {
			value := strings.TrimSpace(values[0])
			switch normalizedKey {
			case "bytedtoken":
				bytedToken = value
			case "resultcode":
				resultCode = value
			case "algorithmbaserespcode":
				algorithmBaseRespCode = value
			case "reqmeasureinfovalue":
				reqMeasureInfoValue = value
			case "verify_type":
				verifyType = value
			}
		}

		copiedValues := append([]string(nil), values...)
		if strings.Contains(normalizedKey, "token") || strings.Contains(normalizedKey, "secret") || normalizedKey == "authorization" {
			for i := range copiedValues {
				copiedValues[i] = service.RedactVideoVisualValidationLogValue(normalizedKey, copiedValues[i])
			}
		}
		redactedQuery[key] = copiedValues
	}

	redactedPayload, err := common.Marshal(redactedQuery)
	if err != nil {
		logger.LogWarn(c.Request.Context(), fmt.Sprintf(
			"video_visual_validation_callback_rejected reason=%q client_ip=%q error=%q",
			"query_encode_failed", c.ClientIP(), err.Error(),
		))
		c.Status(http.StatusBadRequest)
		return
	}
	tokenHash := ""
	if bytedToken != "" {
		tokenHash = fmt.Sprintf("%x", common.Sha256Raw([]byte(bytedToken)))
	}
	logger.LogInfo(c.Request.Context(), fmt.Sprintf(
		"video_visual_validation_callback_received byted_token_hash=%q result_code=%q algorithm_base_resp_code=%q req_measure_info_value=%q verify_type=%q client_ip=%q query_size=%d query=%s",
		tokenHash,
		resultCode,
		algorithmBaseRespCode,
		reqMeasureInfoValue,
		verifyType,
		c.ClientIP(),
		len(rawQuery),
		logger.FormatPayloadForLog(string(redactedPayload)),
	))
	c.Status(http.StatusOK)
}
