package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
)

const (
	videoMaterialLogSummaryLimit                   = 4 * 1024
	videoMaterialAssetLogSummaryLimit              = 64 * 1024
	videoMaterialLogWriteTimeout                   = 2 * time.Second
	videoMaterialActionCreateGroup                 = "CreateAssetGroup"
	videoMaterialActionUpdateGroup                 = "UpdateAssetGroup"
	videoMaterialActionDeleteGroup                 = "DeleteAssetGroup"
	videoMaterialActionCreateAsset                 = "CreateAsset"
	videoMaterialActionGetAsset                    = "GetAsset"
	videoMaterialActionRecreateAsset               = "RecreateAsset"
	videoMaterialActionUpdateAsset                 = "UpdateAsset"
	videoMaterialActionDeleteAsset                 = "DeleteAsset"
	videoMaterialActionCreateVisualValidateSession = "CreateVisualValidateSession"
	videoMaterialActionGetVisualValidateResult     = "GetVisualValidateResult"
)

type videoMaterialLogResponseWriter struct {
	gin.ResponseWriter
	body         bytes.Buffer
	summaryLimit int
}

func (w *videoMaterialLogResponseWriter) Write(data []byte) (int, error) {
	limit := w.summaryLimit
	if limit <= 0 {
		limit = videoMaterialLogSummaryLimit
	}
	if w.body.Len() < limit {
		remaining := limit - w.body.Len()
		if len(data) > remaining {
			_, _ = w.body.Write(data[:remaining])
		} else {
			_, _ = w.body.Write(data)
		}
	}
	return w.ResponseWriter.Write(data)
}

func (w *videoMaterialLogResponseWriter) WriteString(data string) (int, error) {
	return w.Write([]byte(data))
}

func UnifiedVideoMaterialOperationLog() gin.HandlerFunc {
	return videoMaterialOperationLog(model.VideoMaterialLogModeUnified)
}

func TurboCompatibleVideoMaterialOperationLog() gin.HandlerFunc {
	return videoMaterialOperationLog(model.VideoMaterialLogModeTurboCompatible)
}

// videoMaterialOperationLog 记录素材写操作和失败详情查询的检索字段与结果摘要。
// 该中间件必须放在令牌鉴权之后，避免把无效凭证请求写入运营日志。
func videoMaterialOperationLog(mode string) gin.HandlerFunc {
	return func(c *gin.Context) {
		action, shouldRecord := videoMaterialLogAction(c, mode)
		if !shouldRecord {
			c.Next()
			return
		}

		startedAt := time.Now()
		requestID := strings.TrimSpace(c.GetString(common.RequestIdKey))
		if requestID == "" {
			requestID = common.NewRequestId()
			c.Set(common.RequestIdKey, requestID)
			c.Header(common.RequestIdKey, requestID)
		}
		originalWriter := c.Writer
		responseWriter := &videoMaterialLogResponseWriter{ResponseWriter: originalWriter}
		if action == videoMaterialActionGetAsset {
			// 详情响应可能携带长签名 URL，避免状态字段因普通写操作的摘要上限被截断。
			responseWriter.summaryLimit = videoMaterialAssetLogSummaryLimit
		}
		c.Writer = responseWriter
		c.Next()
		c.Writer = originalWriter

		// 仅保留当前请求内的有界响应前缀，用于提取公开素材 ID 和错误摘要；不写入日志库。
		responseBody := responseWriter.body.String()
		publicAssetID, errorCode, errorMessage := parseVideoMaterialLogResponse(responseBody)
		statusCode := responseWriter.Status()
		failed := statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices
		if action == videoMaterialActionGetAsset {
			// 素材终态失败可以使用 HTTP 200 返回；正常 Active 和 Processing 查询均不落库。
			failed = failed || errorCode != "" || errorMessage != ""
			if !failed {
				return
			}
		}
		if !isVideoMaterialAssetAction(action) {
			publicAssetID = ""
		} else if publicAssetID == "" {
			publicAssetID = common.GetContextKeyString(c, constant.ContextKeyVideoMaterialPendingAssetID)
			if publicAssetID == "" && action == videoMaterialActionGetAsset && mode == model.VideoMaterialLogModeTurboCompatible {
				publicAssetID = model.NormalizeVideoAssetID(strings.TrimPrefix(c.Request.URL.Path, "/api/v1/assets/"))
			}
		}
		channelID := c.GetInt("channel_id")
		channelName := c.GetString("channel_name")
		provider := c.GetString("video_material_provider")
		if channelID > 0 {
			if channel, err := model.CacheGetChannel(channelID); err == nil && channel != nil {
				if channelName == "" {
					channelName = channel.Name
				}
				if registeredProvider, ok := service.UnifiedVideoMaterialProviderForChannel(channel); ok {
					provider = registeredProvider
				}
			}
		}
		outcome := model.VideoMaterialLogOutcomeSuccess
		if failed {
			outcome = model.VideoMaterialLogOutcomeFailure
		}
		groupName := common.GetContextKeyString(c, constant.ContextKeyAutoGroup)
		if groupName == "" {
			groupName = common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
		}
		if groupName == "" {
			groupName = common.GetContextKeyString(c, constant.ContextKeyTokenGroup)
		}
		entry := &model.VideoMaterialLog{
			RequestID:     requestID,
			CreatedAt:     startedAt.Unix(),
			DurationMs:    time.Since(startedAt).Milliseconds(),
			UserID:        c.GetInt("id"),
			Username:      c.GetString("username"),
			TokenID:       c.GetInt("token_id"),
			TokenName:     c.GetString("token_name"),
			GroupName:     groupName,
			ChannelID:     channelID,
			ChannelName:   channelName,
			Provider:      provider,
			Mode:          mode,
			Action:        action,
			Method:        c.Request.Method,
			Path:          c.Request.URL.RequestURI(),
			PublicAssetID: publicAssetID,
			StatusCode:    statusCode,
			Outcome:       outcome,
			ErrorCode:     errorCode,
			ErrorMessage:  errorMessage,
		}

		// 日志库是旁路依赖；后台短超时写入，任何失败都不能改变客户响应。
		gopool.Go(func() {
			parent := context.Background()
			if requestID != "" {
				parent = context.WithValue(parent, common.RequestIdKey, requestID)
			}
			ctx, cancel := context.WithTimeout(parent, videoMaterialLogWriteTimeout)
			defer cancel()
			if err := model.InsertVideoMaterialLog(ctx, entry); err != nil {
				logger.LogWarn(ctx, fmt.Sprintf("record video material log failed: %v", err))
				return
			}
			// 创建日志与素材状态分别落在日志库和主库；插入后补一次轻量对账，
			// 关闭“素材先失败、创建日志后插入”造成的短暂竞态窗口。
			if entry.Action == videoMaterialActionCreateAsset && entry.Outcome == model.VideoMaterialLogOutcomeSuccess && entry.PublicAssetID != "" {
				asset, found, lookupErr := model.GetVideoAssetByTokenAndPublicID(entry.TokenID, entry.PublicAssetID)
				if lookupErr != nil {
					logger.LogWarn(ctx, fmt.Sprintf("reconcile material create lifecycle failed asset_id=%s: %v", entry.PublicAssetID, lookupErr))
					return
				}
				if found && asset != nil && strings.EqualFold(strings.TrimSpace(asset.Status), "failed") {
					errorCode := strings.TrimSpace(asset.ErrorCode)
					if errorCode == "" {
						errorCode = "asset_processing_failed"
					}
					if _, updateErr := model.MarkVideoMaterialAssetCreateFailed(ctx, entry.TokenID, entry.PublicAssetID, errorCode, asset.Error); updateErr != nil {
						logger.LogWarn(ctx, fmt.Sprintf("update material create lifecycle failed asset_id=%s: %v", entry.PublicAssetID, updateErr))
					}
				}
			}
		})
	}
}

func videoMaterialLogAction(c *gin.Context, mode string) (string, bool) {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return "", false
	}
	switch mode {
	case model.VideoMaterialLogModeUnified:
		if c.Request.Method != http.MethodPost ||
			!common.GetContextKeyBool(c, constant.ContextKeyUnifiedVideoMaterial) {
			return "", false
		}
		action := strings.TrimSpace(c.Query("Action"))
		switch action {
		case videoMaterialActionCreateGroup,
			videoMaterialActionUpdateGroup,
			videoMaterialActionDeleteGroup,
			videoMaterialActionCreateAsset,
			videoMaterialActionGetAsset,
			videoMaterialActionUpdateAsset,
			videoMaterialActionDeleteAsset,
			videoMaterialActionCreateVisualValidateSession,
			videoMaterialActionGetVisualValidateResult:
			return action, true
		default:
			return "", false
		}
	case model.VideoMaterialLogModeTurboCompatible:
		return turboCompatibleVideoMaterialLogAction(c.Request)
	default:
		return "", false
	}
}

func turboCompatibleVideoMaterialLogAction(request *http.Request) (string, bool) {
	if request == nil || request.URL == nil {
		return "", false
	}
	parts := strings.Split(strings.Trim(request.URL.Path, "/"), "/")
	if len(parts) < 3 || parts[0] != "api" || parts[1] != "v1" {
		return "", false
	}

	switch parts[2] {
	case "groups":
		if len(parts) == 3 && request.Method == http.MethodPost {
			return videoMaterialActionCreateGroup, true
		}
		if len(parts) != 4 || parts[3] == "" {
			return "", false
		}
		switch request.Method {
		case http.MethodPut:
			return videoMaterialActionUpdateGroup, true
		case http.MethodDelete:
			return videoMaterialActionDeleteGroup, true
		}
	case "assets":
		if len(parts) == 3 && request.Method == http.MethodPost {
			return videoMaterialActionCreateAsset, true
		}
		if len(parts) == 5 && parts[3] != "" && parts[4] == "recreate" && request.Method == http.MethodPost {
			return videoMaterialActionRecreateAsset, true
		}
		if len(parts) != 4 || parts[3] == "" {
			return "", false
		}
		switch request.Method {
		case http.MethodGet:
			return videoMaterialActionGetAsset, true
		case http.MethodPut:
			return videoMaterialActionUpdateAsset, true
		case http.MethodDelete:
			return videoMaterialActionDeleteAsset, true
		}
	}
	return "", false
}

func isVideoMaterialAssetAction(action string) bool {
	switch action {
	case videoMaterialActionCreateAsset,
		videoMaterialActionGetAsset,
		videoMaterialActionRecreateAsset,
		videoMaterialActionUpdateAsset,
		videoMaterialActionDeleteAsset:
		return true
	default:
		return false
	}
}

type videoMaterialLogResponse struct {
	Code    string          `json:"code"`
	Message string          `json:"message"`
	ID      string          `json:"id"`
	AssetID string          `json:"asset_id"`
	Status  string          `json:"status"`
	Error   json.RawMessage `json:"error"`
	Result  struct {
		ID     string                `json:"Id"`
		Status string                `json:"Status"`
		Error  videoMaterialLogError `json:"Error"`
	} `json:"Result"`
	ResponseMetadata struct {
		Error *struct {
			Code    string `json:"Code"`
			Message string `json:"Message"`
		} `json:"Error"`
	} `json:"ResponseMetadata"`
}

type videoMaterialLogError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func parseVideoMaterialLogResponse(body string) (string, string, string) {
	var response videoMaterialLogResponse
	if strings.TrimSpace(body) == "" || common.Unmarshal([]byte(body), &response) != nil {
		return "", "", ""
	}
	publicAssetID := strings.TrimSpace(response.Result.ID)
	if publicAssetID == "" {
		publicAssetID = strings.TrimSpace(response.AssetID)
	}
	if publicAssetID == "" {
		publicAssetID = strings.TrimSpace(response.ID)
	}
	errorCode := ""
	errorMessage := ""
	if response.ResponseMetadata.Error != nil {
		errorCode = strings.TrimSpace(response.ResponseMetadata.Error.Code)
		errorMessage = strings.TrimSpace(response.ResponseMetadata.Error.Message)
	}
	if len(response.Error) > 0 && string(response.Error) != "null" {
		var structuredError videoMaterialLogError
		if common.Unmarshal(response.Error, &structuredError) == nil {
			if errorCode == "" {
				errorCode = strings.TrimSpace(structuredError.Code)
			}
			if errorMessage == "" {
				errorMessage = strings.TrimSpace(structuredError.Message)
			}
		} else {
			var stringError string
			if common.Unmarshal(response.Error, &stringError) == nil && errorMessage == "" {
				errorMessage = strings.TrimSpace(stringError)
			}
		}
	}
	if errorCode == "" {
		errorCode = strings.TrimSpace(response.Code)
	}
	if errorMessage == "" {
		errorMessage = strings.TrimSpace(response.Message)
	}
	if strings.EqualFold(strings.TrimSpace(response.Result.Status), "Failed") || strings.EqualFold(strings.TrimSpace(response.Status), "Failed") {
		if errorCode == "" {
			errorCode = strings.TrimSpace(response.Result.Error.Code)
		}
		if errorMessage == "" {
			errorMessage = strings.TrimSpace(response.Result.Error.Message)
		}
		if errorCode == "" {
			errorCode = "asset_processing_failed"
		}
	}
	return publicAssetID, errorCode, errorMessage
}
