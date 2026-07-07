package service

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	videoMaterialModelQuery       = "model"
	videoMaterialAltModelQuery    = "newapi_model"
	videoMaterialModelHeader      = "New-Api-Model"
	videoMaterialAltModelHeader   = "X-NewAPI-Model"
	videoMaterialDefaultMediaType = "application/json; charset=utf-8"
)

type VideoMaterialProxyResponse struct {
	StatusCode  int
	ContentType string
	Body        []byte
}

type VideoMaterialProxyError struct {
	StatusCode int
	Message    string
}

type videoMaterialProxyLog struct {
	Type             string `json:"type"`
	Mode             string `json:"mode"`
	RequestID        string `json:"request_id,omitempty"`
	Method           string `json:"method"`
	Path             string `json:"path"`
	UpstreamPath     string `json:"upstream_path"`
	Model            string `json:"model,omitempty"`
	UserID           int    `json:"user_id,omitempty"`
	TokenID          int    `json:"token_id,omitempty"`
	ChannelID        int    `json:"channel_id,omitempty"`
	ChannelName      string `json:"channel_name,omitempty"`
	StatusCode       int    `json:"status_code"`
	DurationMs       int64  `json:"duration_ms"`
	Error            string `json:"error,omitempty"`
	UpstreamResponse string `json:"upstream_response,omitempty"`
}

func (e *VideoMaterialProxyError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func ProxyVideoMaterial(c *gin.Context, upstreamPath string) (proxyResp *VideoMaterialProxyResponse, proxyErr *VideoMaterialProxyError) {
	startedAt := time.Now()
	var channel *model.Channel
	var modelName string
	var upstreamResponseSnippet string
	defer func() {
		logVideoMaterialProxy(c, "material", startedAt, upstreamPath, modelName, channel, proxyResp, proxyErr, upstreamResponseSnippet)
	}()

	body, err := readVideoMaterialRequestBody(c)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadRequest, "read request body failed: "+err.Error())
	}
	modelName, body = resolveVideoMaterialModel(c, body)
	channel, _, err = selectVideoMaterialChannel(c, modelName)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadRequest, err.Error())
	}
	if channel == nil {
		return nil, newVideoMaterialProxyError(http.StatusServiceUnavailable, "no available turbo video channel")
	}

	key, err := videoMaterialChannelKey(channel)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusServiceUnavailable, err.Error())
	}
	baseURL := videoMaterialBaseURL(channel)
	if baseURL == "" {
		return nil, newVideoMaterialProxyError(http.StatusServiceUnavailable, "turbo video material base_url is required")
	}

	uri, err := url.Parse(baseURL + upstreamPath)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "invalid upstream material url")
	}
	query := c.Request.URL.Query()
	query.Del(videoMaterialModelQuery)
	query.Del(videoMaterialAltModelQuery)
	uri.RawQuery = query.Encode()

	var requestBody io.Reader
	if len(body) > 0 {
		requestBody = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), c.Request.Method, uri.String(), requestBody)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusInternalServerError, err.Error())
	}
	copyVideoMaterialRequestHeaders(c, req, key)

	client, err := GetHttpClientWithProxy(strings.TrimSpace(channel.GetSetting().Proxy))
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, "new proxy http client failed: "+err.Error())
	}
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, err.Error())
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, "read upstream response failed: "+err.Error())
	}
	if resp.StatusCode >= http.StatusBadRequest {
		upstreamResponseSnippet = truncateVideoMaterialLogValue(string(responseBody), 1024)
	}
	contentType := resp.Header.Get("Content-Type")
	if strings.TrimSpace(contentType) == "" {
		contentType = videoMaterialDefaultMediaType
	}
	return &VideoMaterialProxyResponse{
		StatusCode:  resp.StatusCode,
		ContentType: contentType,
		Body:        responseBody,
	}, nil
}

func ProxySignedVideoMaterial(c *gin.Context, upstreamPath string) (proxyResp *VideoMaterialProxyResponse, proxyErr *VideoMaterialProxyError) {
	startedAt := time.Now()
	var channel *model.Channel
	var upstreamResponseSnippet string
	defer func() {
		logVideoMaterialProxy(c, "signed", startedAt, upstreamPath, "", channel, proxyResp, proxyErr, upstreamResponseSnippet)
	}()

	if strings.TrimSpace(c.Query("Action")) == "" {
		return nil, newVideoMaterialProxyError(http.StatusBadRequest, "Action is required")
	}
	if strings.TrimSpace(c.GetHeader("Authorization")) == "" {
		return nil, newVideoMaterialProxyError(http.StatusUnauthorized, "Authorization is required")
	}
	body, err := readVideoMaterialRequestBody(c)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadRequest, "read request body failed: "+err.Error())
	}
	channel, err = selectDefaultVideoMaterialChannel()
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadRequest, err.Error())
	}
	if channel == nil {
		return nil, newVideoMaterialProxyError(http.StatusServiceUnavailable, "no available turbo video channel")
	}

	baseURL := videoMaterialBaseURL(channel)
	if baseURL == "" {
		return nil, newVideoMaterialProxyError(http.StatusServiceUnavailable, "turbo video material base_url is required")
	}
	uri, err := url.Parse(baseURL + upstreamPath)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "invalid upstream material url")
	}
	uri.RawQuery = c.Request.URL.RawQuery

	var requestBody io.Reader
	if len(body) > 0 {
		requestBody = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), c.Request.Method, uri.String(), requestBody)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusInternalServerError, err.Error())
	}
	copySignedVideoMaterialRequestHeaders(c, req)

	client, err := GetHttpClientWithProxy(strings.TrimSpace(channel.GetSetting().Proxy))
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, "new proxy http client failed: "+err.Error())
	}
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, err.Error())
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, "read upstream response failed: "+err.Error())
	}
	if resp.StatusCode >= http.StatusBadRequest {
		upstreamResponseSnippet = truncateVideoMaterialLogValue(string(responseBody), 1024)
	}
	contentType := resp.Header.Get("Content-Type")
	if strings.TrimSpace(contentType) == "" {
		contentType = videoMaterialDefaultMediaType
	}
	return &VideoMaterialProxyResponse{
		StatusCode:  resp.StatusCode,
		ContentType: contentType,
		Body:        responseBody,
	}, nil
}

func logVideoMaterialProxy(c *gin.Context, mode string, startedAt time.Time, upstreamPath string, modelName string, channel *model.Channel, resp *VideoMaterialProxyResponse, proxyErr *VideoMaterialProxyError, upstreamResponse string) {
	statusCode := 0
	errMessage := ""
	if resp != nil {
		statusCode = resp.StatusCode
	}
	if proxyErr != nil {
		statusCode = proxyErr.StatusCode
		errMessage = proxyErr.Message
	}
	entry := videoMaterialProxyLog{
		Type:             "video_material_proxy",
		Mode:             mode,
		RequestID:        c.GetString(common.RequestIdKey),
		Method:           c.Request.Method,
		Path:             videoMaterialLogPath(c),
		UpstreamPath:     videoMaterialLogPathValue(upstreamPath),
		Model:            modelName,
		UserID:           c.GetInt("id"),
		TokenID:          c.GetInt("token_id"),
		StatusCode:       statusCode,
		DurationMs:       time.Since(startedAt).Milliseconds(),
		Error:            truncateVideoMaterialLogValue(errMessage, 512),
		UpstreamResponse: upstreamResponse,
	}
	if channel != nil {
		entry.ChannelID = channel.Id
		entry.ChannelName = channel.Name
	}
	payload, err := common.Marshal(entry)
	if err != nil {
		logger.LogWarn(c.Request.Context(), "video_material_proxy log marshal failed: "+err.Error())
		return
	}
	msg := "video_material_proxy " + string(payload)
	if proxyErr != nil || statusCode >= http.StatusBadRequest {
		logger.LogWarn(c.Request.Context(), msg)
		return
	}
	logger.LogInfo(c.Request.Context(), msg)
}

func videoMaterialLogPath(c *gin.Context) string {
	if routePath := strings.TrimSpace(c.FullPath()); routePath != "" {
		return routePath
	}
	if c.Request != nil && c.Request.URL != nil {
		return videoMaterialLogPathValue(c.Request.URL.Path)
	}
	return ""
}

func videoMaterialLogPathValue(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	const avatarSessionPrefix = "/api/v1/avatars/sessions/"
	if strings.HasPrefix(path, avatarSessionPrefix) {
		rest := strings.TrimPrefix(path, avatarSessionPrefix)
		parts := strings.Split(rest, "/")
		if len(parts) >= 2 && parts[0] != "" {
			parts[0] = "<byted_token>"
			return avatarSessionPrefix + strings.Join(parts, "/")
		}
	}
	return path
}

func truncateVideoMaterialLogValue(value string, limit int) string {
	value = strings.TrimSpace(value)
	if limit <= 0 {
		return value
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	const marker = "...<truncated>..."
	keep := (limit - len([]rune(marker))) / 2
	if keep <= 0 {
		return string(runes[:limit])
	}
	return string(runes[:keep]) + marker + string(runes[len(runes)-keep:])
}

func newVideoMaterialProxyError(statusCode int, message string) *VideoMaterialProxyError {
	if statusCode == 0 {
		statusCode = http.StatusInternalServerError
	}
	return &VideoMaterialProxyError{
		StatusCode: statusCode,
		Message:    message,
	}
}

func readVideoMaterialRequestBody(c *gin.Context) ([]byte, error) {
	switch c.Request.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
	default:
		return nil, nil
	}
	if c.Request.Body == nil || c.Request.Body == http.NoBody {
		return nil, nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, err
	}
	body, err := storage.Bytes()
	if err != nil {
		return nil, err
	}
	if _, seekErr := storage.Seek(0, io.SeekStart); seekErr != nil {
		return nil, seekErr
	}
	c.Request.Body = io.NopCloser(storage)
	return body, nil
}

func resolveVideoMaterialModel(c *gin.Context, body []byte) (string, []byte) {
	modelName := strings.TrimSpace(c.GetHeader(videoMaterialModelHeader))
	if modelName == "" {
		modelName = strings.TrimSpace(c.GetHeader(videoMaterialAltModelHeader))
	}
	if modelName == "" {
		modelName = strings.TrimSpace(c.Query(videoMaterialModelQuery))
	}
	if modelName == "" {
		modelName = strings.TrimSpace(c.Query(videoMaterialAltModelQuery))
	}
	contentType := strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type")))
	if len(body) == 0 || !strings.HasPrefix(contentType, "application/json") || !gjson.ValidBytes(body) {
		return modelName, body
	}
	bodyModel := gjson.GetBytes(body, videoMaterialModelQuery)
	if bodyModel.Exists() && bodyModel.Type == gjson.String {
		if modelName == "" {
			modelName = strings.TrimSpace(bodyModel.String())
		}
		if updated, err := sjson.DeleteBytes(body, videoMaterialModelQuery); err == nil {
			body = updated
		}
	}
	return modelName, body
}

func selectVideoMaterialChannel(c *gin.Context, modelName string) (*model.Channel, string, error) {
	modelName = strings.TrimSpace(modelName)
	if modelName != "" && !TokenCanUseModel(c, modelName) {
		return nil, "", fmt.Errorf("token is not allowed to use model %s", modelName)
	}

	usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if usingGroup == "" {
		usingGroup = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	}
	if usingGroup == "auto" {
		userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
		for _, group := range GetUserAutoGroup(userGroup) {
			channel, err := selectVideoMaterialChannelForGroup(group, modelName)
			if err != nil {
				return nil, group, err
			}
			if channel != nil {
				common.SetContextKey(c, constant.ContextKeyAutoGroup, group)
				return channel, group, nil
			}
		}
		return nil, "auto", nil
	}
	channel, err := selectVideoMaterialChannelForGroup(usingGroup, modelName)
	return channel, usingGroup, err
}

func selectVideoMaterialChannelForGroup(group, modelName string) (*model.Channel, error) {
	if strings.TrimSpace(group) == "" {
		return nil, nil
	}
	var candidates []*model.Channel
	if strings.TrimSpace(modelName) != "" {
		ids, err := model.GetEnabledChannelIDsForGroupModel(group, modelName)
		if err != nil {
			return nil, err
		}
		seen := make(map[int]struct{}, len(ids))
		for _, id := range ids {
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			channel, err := model.CacheGetChannel(id)
			if err != nil || channel == nil {
				continue
			}
			if isUsableVideoMaterialChannel(channel, group) {
				candidates = append(candidates, channel)
			}
		}
		return chooseVideoMaterialChannel(candidates), nil
	}

	var channels []*model.Channel
	if err := model.DB.Where("type = ? AND status = ?", constant.ChannelTypeTurboVideo, common.ChannelStatusEnabled).Find(&channels).Error; err != nil {
		return nil, err
	}
	for _, channel := range channels {
		if isUsableVideoMaterialChannel(channel, group) {
			candidates = append(candidates, channel)
		}
	}
	return chooseVideoMaterialChannel(candidates), nil
}

func isUsableVideoMaterialChannel(channel *model.Channel, group string) bool {
	if channel == nil || channel.Type != constant.ChannelTypeTurboVideo || channel.Status != common.ChannelStatusEnabled {
		return false
	}
	for _, channelGroup := range channel.GetGroups() {
		if strings.TrimSpace(channelGroup) == group {
			return true
		}
	}
	return false
}

func chooseVideoMaterialChannel(candidates []*model.Channel) *model.Channel {
	if len(candidates) == 0 {
		return nil
	}
	// 素材库是有状态资源，必须稳定落到同一上游账户，不能按权重随机漂移。
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].GetPriority() == candidates[j].GetPriority() {
			return candidates[i].Id < candidates[j].Id
		}
		return candidates[i].GetPriority() > candidates[j].GetPriority()
	})
	return candidates[0]
}

func selectDefaultVideoMaterialChannel() (*model.Channel, error) {
	var channels []*model.Channel
	if err := model.DB.Where("type = ? AND status = ?", constant.ChannelTypeTurboVideo, common.ChannelStatusEnabled).Find(&channels).Error; err != nil {
		return nil, err
	}
	return chooseVideoMaterialChannel(channels), nil
}

func videoMaterialChannelKey(channel *model.Channel) (string, error) {
	if channel == nil {
		return "", fmt.Errorf("turbo video channel is nil")
	}
	if !channel.ChannelInfo.IsMultiKey {
		key := strings.TrimSpace(channel.Key)
		if key == "" {
			return "", fmt.Errorf("turbo video channel key is empty")
		}
		return key, nil
	}
	keys := channel.GetKeys()
	for index, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if channel.ChannelInfo.MultiKeyStatusList != nil {
			if status, ok := channel.ChannelInfo.MultiKeyStatusList[index]; ok && status != common.ChannelStatusEnabled {
				continue
			}
		}
		return key, nil
	}
	return "", fmt.Errorf("turbo video channel has no enabled key")
}

func videoMaterialBaseURL(channel *model.Channel) string {
	if channel == nil {
		return ""
	}
	setting := channel.GetSetting()
	baseURL := strings.TrimSpace(setting.AssetBaseURL)
	return strings.TrimRight(baseURL, "/")
}

func copyVideoMaterialRequestHeaders(c *gin.Context, req *http.Request, key string) {
	if accept := strings.TrimSpace(c.GetHeader("Accept")); accept != "" {
		req.Header.Set("Accept", accept)
	} else {
		req.Header.Set("Accept", "application/json")
	}
	if contentType := strings.TrimSpace(c.GetHeader("Content-Type")); contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Authorization", "Bearer "+key)
}

func copySignedVideoMaterialRequestHeaders(c *gin.Context, req *http.Request) {
	for name, values := range c.Request.Header {
		canonicalName := http.CanonicalHeaderKey(name)
		if shouldSkipSignedVideoMaterialHeader(canonicalName, c) {
			continue
		}
		for _, value := range values {
			req.Header.Add(canonicalName, value)
		}
	}
	if c.Request.Host != "" {
		// 火山 Signature V4 会把 Host 纳入签名，代理转发时必须保留客户端签名时使用的 Host。
		req.Host = c.Request.Host
	}
}

func shouldSkipSignedVideoMaterialHeader(name string, c *gin.Context) bool {
	switch strings.ToLower(name) {
	case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
		"te", "trailer", "transfer-encoding", "upgrade", "content-length":
		return true
	case "accept-encoding":
		return !signedVideoMaterialHeadersInclude(c.GetHeader("Authorization"), "accept-encoding")
	default:
		return false
	}
}

func signedVideoMaterialHeadersInclude(authorization string, headerName string) bool {
	authorization = strings.ToLower(authorization)
	headerName = strings.ToLower(headerName)
	index := strings.Index(authorization, "signedheaders=")
	if index < 0 {
		return false
	}
	signedHeaders := authorization[index+len("signedheaders="):]
	if end := strings.IndexAny(signedHeaders, ", "); end >= 0 {
		signedHeaders = signedHeaders[:end]
	}
	for _, signedHeader := range strings.Split(signedHeaders, ";") {
		if strings.TrimSpace(signedHeader) == headerName {
			return true
		}
	}
	return false
}
