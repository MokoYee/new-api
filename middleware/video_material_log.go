package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
)

const (
	videoMaterialLogBodyLimit        = model.VideoMaterialLogBodyLimit
	videoMaterialLogWriteTimeout     = 2 * time.Second
	videoMaterialActionCreateGroup   = "CreateAssetGroup"
	videoMaterialActionUpdateGroup   = "UpdateAssetGroup"
	videoMaterialActionDeleteGroup   = "DeleteAssetGroup"
	videoMaterialActionCreateAsset   = "CreateAsset"
	videoMaterialActionRecreateAsset = "RecreateAsset"
	videoMaterialActionUpdateAsset   = "UpdateAsset"
	videoMaterialActionDeleteAsset   = "DeleteAsset"
)

type videoMaterialLogResponseWriter struct {
	gin.ResponseWriter
	body      bytes.Buffer
	totalSize int
}

func (w *videoMaterialLogResponseWriter) Write(data []byte) (int, error) {
	w.totalSize += len(data)
	if w.body.Len() < videoMaterialLogBodyLimit {
		remaining := videoMaterialLogBodyLimit - w.body.Len()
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

// videoMaterialOperationLog 记录客户可见的素材写请求和最终响应。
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
		requestBody, requestTruncated := readVideoMaterialLogRequestBody(c)

		originalWriter := c.Writer
		responseWriter := &videoMaterialLogResponseWriter{ResponseWriter: originalWriter}
		c.Writer = responseWriter
		c.Next()
		c.Writer = originalWriter

		responseBody := responseWriter.body.String()
		publicAssetID, errorCode, errorMessage := parseVideoMaterialLogResponse(responseBody)
		if !isVideoMaterialAssetAction(action) {
			publicAssetID = ""
		}
		channelID := c.GetInt("channel_id")
		channelName := c.GetString("channel_name")
		provider := c.GetString("video_material_provider")
		if channelID > 0 {
			if channel, err := model.CacheGetChannel(channelID); err == nil && channel != nil {
				if channelName == "" {
					channelName = channel.Name
				}
				switch channel.Type {
				case constant.ChannelTypeTurboVideo:
					provider = model.VideoAssetProviderTurboVideo
				case constant.ChannelTypeVVDance:
					provider = model.VideoAssetProviderVVDance
				case constant.ChannelTypeBytePlusDance:
					provider = model.VideoAssetProviderBytePlusDance
				}
			}
		}
		statusCode := responseWriter.Status()
		outcome := model.VideoMaterialLogOutcomeSuccess
		if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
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
			RequestID:         requestID,
			CreatedAt:         startedAt.Unix(),
			DurationMs:        time.Since(startedAt).Milliseconds(),
			UserID:            c.GetInt("id"),
			Username:          c.GetString("username"),
			TokenID:           c.GetInt("token_id"),
			TokenName:         c.GetString("token_name"),
			GroupName:         groupName,
			ChannelID:         channelID,
			ChannelName:       channelName,
			Provider:          provider,
			Mode:              mode,
			Action:            action,
			Method:            c.Request.Method,
			Path:              c.Request.URL.RequestURI(),
			PublicAssetID:     publicAssetID,
			StatusCode:        statusCode,
			Outcome:           outcome,
			ErrorCode:         errorCode,
			ErrorMessage:      errorMessage,
			RequestBody:       requestBody,
			ResponseBody:      responseBody,
			RequestTruncated:  requestTruncated,
			ResponseTruncated: responseWriter.totalSize > responseWriter.body.Len(),
		}

		// 日志库是旁路依赖；后台短超时写入，任何失败都不能改变客户响应。
		gopool.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), videoMaterialLogWriteTimeout)
			defer cancel()
			if err := model.InsertVideoMaterialLog(ctx, entry); err != nil {
				logger.LogWarn(ctx, fmt.Sprintf("record video material log failed request_id=%s: %v", requestID, err))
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
			videoMaterialActionUpdateAsset,
			videoMaterialActionDeleteAsset:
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
		videoMaterialActionRecreateAsset,
		videoMaterialActionUpdateAsset,
		videoMaterialActionDeleteAsset:
		return true
	default:
		return false
	}
}

func readVideoMaterialLogRequestBody(c *gin.Context) (string, bool) {
	if c == nil || c.Request == nil || c.Request.Body == nil || c.Request.Body == http.NoBody {
		return "", false
	}
	if cached, exists := c.Get(common.KeyBodyStorage); exists {
		if storage, ok := cached.(common.BodyStorage); ok && storage != nil {
			if _, err := storage.Seek(0, io.SeekStart); err != nil {
				return "", false
			}
			body, err := io.ReadAll(io.LimitReader(storage, videoMaterialLogBodyLimit+1))
			if _, seekErr := storage.Seek(0, io.SeekStart); seekErr != nil {
				return "", false
			}
			c.Request.Body = io.NopCloser(storage)
			if err != nil {
				return "", false
			}
			truncated := storage.Size() > videoMaterialLogBodyLimit
			if truncated && len(body) > videoMaterialLogBodyLimit {
				body = body[:videoMaterialLogBodyLimit]
			}
			return string(body), truncated
		}
	}

	// 未缓存的请求体只预读日志上限，并把已读前缀无损拼回后续请求流。
	// 这样日志采集不会提前物化整个大请求，也不会绕过原有的请求体大小校验。
	originalBody := c.Request.Body
	prefix, err := io.ReadAll(io.LimitReader(originalBody, videoMaterialLogBodyLimit+1))
	c.Request.Body = struct {
		io.Reader
		io.Closer
	}{
		Reader: io.MultiReader(bytes.NewReader(prefix), originalBody),
		Closer: originalBody,
	}
	if err != nil {
		return "", false
	}
	truncated := len(prefix) > videoMaterialLogBodyLimit
	if truncated {
		prefix = prefix[:videoMaterialLogBodyLimit]
	}
	return string(prefix), truncated
}

type videoMaterialLogResponse struct {
	Code    string          `json:"code"`
	Message string          `json:"message"`
	ID      string          `json:"id"`
	AssetID string          `json:"asset_id"`
	Error   json.RawMessage `json:"error"`
	Result  struct {
		ID string `json:"Id"`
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
	return publicAssetID, errorCode, errorMessage
}
