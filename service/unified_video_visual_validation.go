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
package service

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const videoVisualValidationSessionTTL = 30 * time.Minute

const videoVisualValidationTokenVisiblePrefixLength = 22

// IsVideoVisualValidationAction 判断 Action 是否属于真人认证协议。
func IsVideoVisualValidationAction(action string) bool {
	return action == "CreateVisualValidateSession" || action == "GetVisualValidateResult"
}

// RedactVideoVisualValidationPayload 对未被日志事件显式放行的真人认证报文做脱敏。
func RedactVideoVisualValidationPayload(action string, body []byte) []byte {
	if !IsVideoVisualValidationAction(action) || len(body) == 0 {
		return body
	}
	var payload any
	if common.Unmarshal(body, &payload) != nil {
		return []byte("{\"redacted\":true}")
	}
	redactVideoVisualValidationValue(payload)
	redacted, err := common.Marshal(payload)
	if err != nil {
		return []byte("{\"redacted\":true}")
	}
	return redacted
}

// VideoVisualValidationLogPayload 根据日志事件决定是否保留真人认证报文原文。
// 指定事件需要通过完整 token 关联客户端、上游和错误日志，因此不做脱敏。
func VideoVisualValidationLogPayload(action, event string, body []byte) []byte {
	if shouldKeepVideoVisualValidationLogPayload(action, event) {
		return body
	}
	return RedactVideoVisualValidationPayload(action, body)
}

func shouldKeepVideoVisualValidationLogPayload(action, event string) bool {
	if action == "CreateVisualValidateSession" {
		return event == "material_client_response"
	}
	if action == "GetVisualValidateResult" {
		return event == "material_client_request" ||
			event == "material_upstream_request" ||
			event == "material_upstream_response"
	}
	return false
}

func redactVideoVisualValidationValue(value any) {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if strings.EqualFold(key, "BytedToken") || strings.EqualFold(key, "H5Link") {
				typed[key] = RedactVideoVisualValidationLogValue(key, fmt.Sprint(child))
				continue
			}
			if code, ok := child.(string); ok && strings.EqualFold(key, "Code") && strings.HasPrefix(code, "NotFound.") {
				typed[key] = "NotFound." + redactVideoVisualValidationToken(strings.TrimPrefix(code, "NotFound."))
				continue
			}
			if token, ok := child.(string); ok && strings.EqualFold(key, "__Message.parameter") {
				typed[key] = redactVideoVisualValidationToken(token)
				continue
			}
			redactVideoVisualValidationValue(child)
		}
	case []any:
		for _, child := range typed {
			redactVideoVisualValidationValue(child)
		}
	}
}

// RedactVideoVisualValidationLogValue 对认证 token 和 H5Link 签名做脱敏。
func RedactVideoVisualValidationLogValue(key, value string) string {
	value = strings.TrimSpace(value)
	normalizedKey := strings.ToLower(strings.TrimSpace(key))
	if normalizedKey == "h5link" {
		parsed, err := url.Parse(value)
		if err == nil && parsed.Hostname() != "" {
			queryParts := strings.Split(parsed.RawQuery, "&")
			for index, part := range queryParts {
				name, queryValue, found := strings.Cut(part, "=")
				if !found || name != "pl" {
					continue
				}
				queryParts[index] = name + "=" + redactVideoVisualValidationSecret(queryValue)
			}
			parsed.RawQuery = strings.Join(queryParts, "&")
			return parsed.String()
		}
	}
	if normalizedKey == "bytedtoken" {
		return redactVideoVisualValidationToken(value)
	}
	if strings.Contains(normalizedKey, "token") ||
		strings.Contains(normalizedKey, "secret") || normalizedKey == "authorization" {
		return redactVideoVisualValidationSecret(value)
	}
	return value
}

func redactVideoVisualValidationSecret(value string) string {
	value = strings.TrimSpace(value)
	if len(value) <= 8 {
		return "***"
	}
	return value[:4] + "***" + value[len(value)-4:]
}

func redactVideoVisualValidationToken(value string) string {
	value = strings.TrimSpace(value)
	if len(value) <= videoVisualValidationTokenVisiblePrefixLength {
		return redactVideoVisualValidationSecret(value)
	}
	return value[:videoVisualValidationTokenVisiblePrefixLength] + strings.Repeat("*", len(value)-videoVisualValidationTokenVisiblePrefixLength)
}

// CreateUnifiedVideoVisualValidationSession 创建并绑定真人认证会话。
func CreateUnifiedVideoVisualValidationSession(c *gin.Context, req dto.VolcArkCreateVisualValidateSessionRequest) (*dto.VolcArkCreateVisualValidateSessionResult, *UnifiedVideoMaterialError) {
	if rateLimitErr := checkUnifiedVideoMaterialCreateRateLimit(c); rateLimitErr != nil {
		return nil, rateLimitErr
	}
	callbackURL, err := normalizeVideoVisualValidationCallbackURL(req.CallbackURL)
	if err != nil {
		return nil, invalidUnifiedVideoMaterialRequest(err)
	}
	projectName, err := normalizeUnifiedVideoMaterialProjectName(req.ProjectName)
	if err != nil {
		return nil, invalidUnifiedVideoMaterialRequest(err)
	}
	candidates, selectionErr := selectUnifiedVideoMaterialCreateCandidates(c, "")
	if selectionErr != nil {
		return nil, selectionErr
	}
	selected := candidates[0]
	adapter := videoMaterialAdapterForChannel(selected.channel)
	applyUnifiedVideoMaterialChannelContext(c, selected.channel, adapter)
	validator, supported := adapter.(videoMaterialVisualValidator)
	if !supported {
		return nil, visualValidationUnsupported()
	}
	if err := validator.ValidateVisualValidation(selected.channel, projectName); err != nil {
		return nil, invalidUnifiedVideoMaterialRequest(err)
	}
	session, adapterErr := validator.CreateVisualValidationSession(c.Request.Context(), selected.channel, videoMaterialVisualValidationInput{
		CallbackURL: callbackURL, ProjectName: projectName,
	})
	if adapterErr != nil {
		return nil, visualValidationUpstreamError("visual_validation_session_create_failed", "The visual validation session could not be created. Please try again later.", adapterErr)
	}
	if session == nil || strings.TrimSpace(session.BytedToken) == "" || len(session.BytedToken) > 512 {
		return nil, newUnifiedVideoMaterialError("visual_validation_session_invalid", "The visual validation service returned an invalid session.", http.StatusBadGateway, nil)
	}
	h5Link := normalizeVideoMaterialPublicURL(session.H5Link)
	if h5Link == "" || !strings.HasPrefix(strings.ToLower(h5Link), "https://") {
		return nil, newUnifiedVideoMaterialError("visual_validation_session_invalid", "The visual validation service returned an invalid H5 link.", http.StatusBadGateway, nil)
	}
	persisted := &model.VideoVisualValidationSession{
		UserID: c.GetInt("id"), TokenID: c.GetInt("token_id"), ChannelID: selected.channel.Id,
		Provider: adapter.Provider(), ProjectName: projectName,
		ExpiresAt: common.GetTimestamp() + int64(videoVisualValidationSessionTTL/time.Second),
	}
	if err := model.InsertVideoVisualValidationSession(persisted, session.BytedToken); err != nil {
		return nil, unifiedVideoMaterialStorageError("visual_validation_session_save_failed", "The visual validation session could not be saved. Please try again later.", err)
	}
	if _, err := model.DeleteExpiredVideoVisualValidationSessions(common.GetTimestamp()-int64(24*time.Hour/time.Second), 100); err != nil {
		logger.LogWarn(c.Request.Context(), fmt.Sprintf("cleanup expired visual validation sessions failed: %v", err))
	}
	clientCallbackURL := callbackURL
	clientH5Link := h5Link
	if VisualValidationLandingEnabled() {
		whitelisted, whitelistErr := model.IsVisualValidationWhitelistUser(c.GetInt("id"))
		if whitelistErr != nil {
			return nil, unifiedVideoMaterialStorageError("visual_validation_whitelist_failed", "The visual validation session could not be created. Please try again later.", whitelistErr)
		}
		if !whitelisted {
			targetURL, resolveErr := resolveVisualValidationTargetURL(h5Link)
			if resolveErr != nil {
				return nil, newUnifiedVideoMaterialError("visual_validation_landing_unavailable", "The visual validation landing page could not resolve the upstream authentication link.", http.StatusBadGateway, resolveErr)
			}
			landingURL, landingErr := IssueVisualValidationLandingURL(persisted.TokenID, session.BytedToken, targetURL, persisted.ExpiresAt)
			if landingErr != nil {
				return nil, newUnifiedVideoMaterialError("visual_validation_landing_unavailable", "The visual validation landing page is not configured correctly.", http.StatusInternalServerError, landingErr)
			}
			clientCallbackURL = callbackURL
			// 普通用户只拿到本站 opaque access_token，避免上游认证地址被直接暴露。
			clientH5Link = landingURL
		}
	}
	return &dto.VolcArkCreateVisualValidateSessionResult{
		BytedToken: session.BytedToken, H5Link: clientH5Link, CallbackURL: clientCallbackURL,
	}, nil
}

// GetUnifiedVideoVisualValidationResult 查询认证结果并登记真人素材组。
func GetUnifiedVideoVisualValidationResult(c *gin.Context, req dto.VolcArkGetVisualValidateResultRequest) (*dto.VolcArkGetVisualValidateResultResult, *UnifiedVideoMaterialError) {
	bytedToken := strings.TrimSpace(req.BytedToken)
	if bytedToken == "" || len(bytedToken) > 512 {
		return nil, missingUnifiedVideoMaterialParameter(fmt.Errorf("BytedToken is required"))
	}
	projectName, err := normalizeUnifiedVideoMaterialProjectName(req.ProjectName)
	if err != nil {
		return nil, invalidUnifiedVideoMaterialRequest(err)
	}
	session, found, err := model.GetVideoVisualValidationSession(c.GetInt("token_id"), bytedToken)
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("visual_validation_session_get_failed", "The visual validation session could not be queried. Please try again later.", err)
	}
	if !found || session == nil || session.ProjectName != projectName {
		return nil, newUnifiedVideoMaterialError("visual_validation_session_not_found", "The visual validation session does not exist or is not accessible.", http.StatusNotFound, nil)
	}
	applyUnifiedVideoMaterialBindingContext(c, session.ChannelID, session.Provider)
	if strings.TrimSpace(session.PublicGroupID) != "" {
		return &dto.VolcArkGetVisualValidateResultResult{GroupID: session.PublicGroupID}, nil
	}
	if session.ExpiresAt <= common.GetTimestamp() {
		return nil, newUnifiedVideoMaterialError("visual_validation_session_expired", "The visual validation session has expired.", http.StatusGone, nil)
	}
	channel, adapter, channelErr := loadBoundUnifiedVideoMaterialChannel(c, session.ChannelID, session.Provider)
	if channelErr != nil {
		return nil, channelErr
	}
	validator, supported := adapter.(videoMaterialVisualValidator)
	if !supported {
		return nil, visualValidationUnsupported()
	}
	if err := validator.ValidateVisualValidation(channel, projectName); err != nil {
		return nil, invalidUnifiedVideoMaterialRequest(err)
	}
	upstreamGroupID, adapterErr := validator.GetVisualValidationResult(c.Request.Context(), channel, bytedToken, projectName)
	if adapterErr != nil {
		return nil, visualValidationUpstreamError("visual_validation_result_get_failed", "The visual validation result could not be queried. Please try again later.", adapterErr)
	}
	if strings.TrimSpace(upstreamGroupID) == "" {
		return &dto.VolcArkGetVisualValidateResultResult{GroupID: ""}, nil
	}
	publicGroupID := model.NewVideoAssetGroupID()
	groupID, err := model.CompleteVideoVisualValidationSession(session.TokenID, bytedToken, publicGroupID, upstreamGroupID)
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("visual_validation_result_save_failed", "The visual validation result could not be saved. Please try again later.", err)
	}
	return &dto.VolcArkGetVisualValidateResultResult{GroupID: groupID}, nil
}

func normalizeVideoVisualValidationCallbackURL(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("CallbackURL is required and cannot exceed 2048 bytes")
	}
	// 真人认证与创建任务使用一致的回调规则：允许公网 HTTP/HTTPS 域名，拒绝 IP 字面量。
	normalized, err := normalizeVideoCallbackURL(value, false, true)
	if err != nil {
		return "", err
	}
	return normalized, nil
}

func visualValidationUnsupported() *UnifiedVideoMaterialError {
	return newUnifiedVideoMaterialError(
		"visual_validation_not_supported",
		"The configured asset channel does not support visual validation.",
		http.StatusNotImplemented,
		nil,
	)
}

func visualValidationUpstreamError(code, message string, adapterErr *videoMaterialAdapterError) *UnifiedVideoMaterialError {
	if adapterErr != nil && adapterErr.StatusCode == http.StatusBadRequest && len(adapterErr.ResponseBody) == 0 {
		return invalidUnifiedVideoMaterialRequest(adapterErr.Cause)
	}
	return unifiedVideoMaterialUpstreamError(code, message, adapterErr)
}
