package service

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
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
	videoMaterialGroupDefaultName = "group"
	videoMaterialAssetDefaultName = "reference"
	videoMaterialAssetListMaxSize = 100
	videoMaterialLogBodyLimit     = 16 * 1024
)

type videoMaterialResource string

const (
	videoMaterialResourceGroup videoMaterialResource = "groups"
	videoMaterialResourceAsset videoMaterialResource = "assets"
)

type videoMaterialRoute struct {
	Resource   videoMaterialResource
	Collection bool
	Recreate   bool
}

type videoMaterialGroupRequest struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
}

type videoMaterialAssetCreateRequest struct {
	GroupID   *string `json:"group_id,omitempty"`
	AssetType *string `json:"asset_type,omitempty"`
	URL       *string `json:"url,omitempty"`
	Name      *string `json:"name,omitempty"`
}

type videoMaterialAssetUpdateRequest struct {
	Name *string `json:"name,omitempty"`
}

type VideoMaterialProxyResponse struct {
	StatusCode  int
	ContentType string
	Body        []byte
}

type VideoMaterialProxyError struct {
	StatusCode int
	Message    string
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
	defer func() {
		logVideoMaterialProxyResponse(c, "material", startedAt, modelName, channel, proxyResp, proxyErr)
	}()

	rawRequestBody, err := readVideoMaterialRequestBody(c)
	logVideoMaterialProxyRequest(c, "material", videoMaterialJSONRequestBody(c, rawRequestBody), err)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadRequest, "read request body failed: "+err.Error())
	}
	body := rawRequestBody
	if c.Request.Method != http.MethodPost && c.Request.Method != http.MethodPut && c.Request.Method != http.MethodPatch {
		// 日志读取不应改变历史代理行为：原本不转发的请求体只用于审计。
		body = nil
	}
	modelName, body = resolveVideoMaterialModel(c, body)
	materialRoute, materialRouteMatched := parseVideoMaterialRoute(upstreamPath)
	if materialRouteMatched {
		action := turboVideoMaterialCompatibilityAction(c.Request.Method, materialRoute)
		c.Request = c.Request.WithContext(WithUnifiedVideoMaterialUpstreamLogging(c.Request.Context(), action))
		return proxyTurboVideoMaterialCompatibility(c, materialRoute, body)
	}
	if !isVideoMaterialAuxiliaryRoute(upstreamPath) {
		return nil, newVideoMaterialProxyError(http.StatusNotFound, "material route not found")
	}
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
	client, err := GetHttpClientWithProxy(strings.TrimSpace(channel.GetSetting().Proxy))
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, "new proxy http client failed: "+err.Error())
	}
	if client == nil {
		client = http.DefaultClient
	}
	client = videoMaterialScopedHTTPClient(client, false)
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
	upstreamContext := WithUnifiedVideoMaterialUpstreamLogging(c.Request.Context(), videoMaterialLogPathValue(upstreamPath))
	c.Request = c.Request.WithContext(upstreamContext)
	upstreamCall := beginUnifiedVideoMaterialUpstreamCall(
		upstreamContext,
		channel,
		model.VideoAssetProviderTurboVideo,
		c.Request.Method,
		req.URL.String(),
		body,
	)
	proxyResp, err = executeVideoMaterialRequest(client, req)
	if err != nil {
		upstreamCall.finish(upstreamContext, 0, nil, err)
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, err.Error())
	}
	upstreamCall.finish(upstreamContext, proxyResp.StatusCode, proxyResp.Body, nil)
	return proxyResp, nil
}

func videoMaterialScopedHTTPClient(client *http.Client, isolated bool) *http.Client {
	cloned := *client
	originalCheckRedirect := client.CheckRedirect
	cloned.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if isolated {
			return fmt.Errorf("redirects are not allowed for isolated material routes")
		}
		if _, protected := parseVideoMaterialRoute(path.Clean(req.URL.Path)); protected {
			return fmt.Errorf("auxiliary material route cannot redirect to an isolated route")
		}
		if originalCheckRedirect != nil {
			return originalCheckRedirect(req, via)
		}
		if len(via) >= 10 {
			return fmt.Errorf("stopped after 10 redirects")
		}
		return nil
	}
	return &cloned
}

func ProxySignedVideoMaterial(c *gin.Context, upstreamPath string) (proxyResp *VideoMaterialProxyResponse, proxyErr *VideoMaterialProxyError) {
	startedAt := time.Now()
	var channel *model.Channel
	var clientRequestBodyLog string
	requestLogged := false
	defer func() {
		if !requestLogged {
			logVideoMaterialProxyRequest(c, "signed", clientRequestBodyLog, nil)
		}
		logVideoMaterialProxyResponse(c, "signed", startedAt, "", channel, proxyResp, proxyErr)
	}()

	if upstreamPath != "/api/v3" && upstreamPath != "/api/v3/" {
		return nil, newVideoMaterialProxyError(http.StatusNotFound, "material route not found")
	}
	if strings.TrimSpace(c.Query("Action")) == "" {
		return nil, newVideoMaterialProxyError(http.StatusBadRequest, "Action is required")
	}
	authorizationValues := c.Request.Header.Values("Authorization")
	if len(authorizationValues) != 1 {
		return nil, newVideoMaterialProxyError(http.StatusUnauthorized, "invalid Authorization")
	}
	authorizationFields := strings.Fields(strings.TrimSpace(authorizationValues[0]))
	if len(authorizationFields) < 2 || !strings.EqualFold(authorizationFields[0], "HMAC-SHA256") {
		return nil, newVideoMaterialProxyError(http.StatusUnauthorized, "invalid Authorization scheme")
	}
	body, err := readVideoMaterialRequestBody(c)
	clientRequestBodyLog = videoMaterialJSONRequestBody(c, body)
	logVideoMaterialProxyRequest(c, "signed", clientRequestBodyLog, err)
	requestLogged = true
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
	upstreamContext := WithUnifiedVideoMaterialUpstreamLogging(c.Request.Context(), strings.TrimSpace(c.Query("Action")))
	c.Request = c.Request.WithContext(upstreamContext)
	upstreamCall := beginUnifiedVideoMaterialUpstreamCall(
		upstreamContext,
		channel,
		model.VideoAssetProviderTurboVideo,
		c.Request.Method,
		req.URL.String(),
		body,
	)
	resp, err := client.Do(req)
	if err != nil {
		upstreamCall.finish(upstreamContext, 0, nil, err)
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, err.Error())
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		upstreamCall.finish(upstreamContext, resp.StatusCode, responseBody, err)
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, "read upstream response failed: "+err.Error())
	}
	upstreamCall.finish(upstreamContext, resp.StatusCode, responseBody, nil)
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

func isVideoMaterialAuxiliaryRoute(upstreamPath string) bool {
	switch upstreamPath {
	case "/api/v1/auth/me", "/api/v1/credentials", "/api/v1/avatars/sessions":
		return true
	}
	const avatarSessionPrefix = "/api/v1/avatars/sessions/"
	if !strings.HasPrefix(upstreamPath, avatarSessionPrefix) {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(upstreamPath, avatarSessionPrefix), "/")
	return len(parts) == 2 && parts[0] != "" && (parts[1] == "result" || parts[1] == "status")
}

func isVideoMaterialMethodAllowed(method string, route videoMaterialRoute) bool {
	if route.Collection {
		return method == http.MethodGet || method == http.MethodPost
	}
	if route.Recreate {
		return method == http.MethodPost
	}
	return method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete
}

func validateVideoMaterialQuery(method string, route videoMaterialRoute, query url.Values) error {
	for name, values := range query {
		if len(values) != 1 {
			return fmt.Errorf("query parameter %s must appear once", name)
		}
		switch name {
		case videoMaterialModelQuery, videoMaterialAltModelQuery:
			continue
		case "page", "size":
			if route.Resource == videoMaterialResourceAsset && route.Collection && method == http.MethodGet {
				value, err := strconv.Atoi(values[0])
				if err != nil || value <= 0 || (name == "size" && value > videoMaterialAssetListMaxSize) {
					return fmt.Errorf("invalid query parameter %s", name)
				}
				continue
			}
		}
		return fmt.Errorf("unsupported query parameter %s", name)
	}
	return nil
}

func parseVideoMaterialRoute(upstreamPath string) (videoMaterialRoute, bool) {
	const prefix = "/api/v1/"
	if !strings.HasPrefix(upstreamPath, prefix) {
		return videoMaterialRoute{}, false
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(upstreamPath, prefix), "/"), "/")
	if len(parts) == 0 {
		return videoMaterialRoute{}, false
	}
	resource := videoMaterialResource(parts[0])
	if resource != videoMaterialResourceGroup && resource != videoMaterialResourceAsset {
		return videoMaterialRoute{}, false
	}
	switch len(parts) {
	case 1:
		return videoMaterialRoute{Resource: resource, Collection: true}, true
	case 2:
		return videoMaterialRoute{Resource: resource}, parts[1] != ""
	case 3:
		if resource == videoMaterialResourceAsset && parts[1] != "" && parts[2] == "recreate" {
			return videoMaterialRoute{Resource: resource, Recreate: true}, true
		}
	}
	return videoMaterialRoute{}, false
}

func videoMaterialResourceID(upstreamPath string) string {
	route, ok := parseVideoMaterialRoute(upstreamPath)
	if !ok || route.Collection {
		return ""
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(upstreamPath, "/api/v1/"), "/"), "/")
	if len(parts) < 2 {
		return ""
	}
	value, err := url.PathUnescape(parts[1])
	if err != nil {
		return ""
	}
	return strings.TrimSpace(value)
}

func validateVideoMaterialRequestObject(body []byte, method string, route videoMaterialRoute) (namePresent bool, err error) {
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return false, fmt.Errorf("request body must be a JSON object")
	}
	// JSON 解析器可能采用重复键后值覆盖和字段名大小写不敏感，必须先消除解释差异。
	seen := make(map[string]struct{})
	root.ForEach(func(key, _ gjson.Result) bool {
		field := key.String()
		normalized := strings.ToLower(field)
		if _, exists := seen[normalized]; exists {
			err = fmt.Errorf("duplicate request field %s", field)
			return false
		}
		seen[normalized] = struct{}{}
		if field != normalized {
			err = fmt.Errorf("request field %s must use canonical name", field)
			return false
		}
		if !isVideoMaterialRequestFieldAllowed(method, route, field) {
			err = fmt.Errorf("unsupported request field %s", field)
			return false
		}
		if field == "name" {
			namePresent = true
		}
		return true
	})
	return namePresent, err
}

func isVideoMaterialRequestFieldAllowed(method string, route videoMaterialRoute, field string) bool {
	if method == http.MethodPost && route.Collection {
		if route.Resource == videoMaterialResourceGroup {
			return field == "name" || field == "description"
		}
		return field == "name" || field == "group_id" || field == "asset_type" || field == "url"
	}
	if method == http.MethodPut && !route.Collection && !route.Recreate {
		if route.Resource == videoMaterialResourceGroup {
			return field == "name" || field == "description"
		}
		return field == "name"
	}
	return false
}

func videoMaterialResponseAssetID(body []byte) string {
	for _, path := range []string{"asset_id", "id", "data.asset_id", "data.id"} {
		value := gjson.GetBytes(body, path)
		if value.Exists() && value.Type == gjson.String && strings.TrimSpace(value.String()) != "" {
			return strings.TrimSpace(value.String())
		}
	}
	return ""
}

func videoMaterialResponseAssetURL(body []byte) string {
	for _, path := range []string{"asset_url", "url", "data.asset_url", "data.url"} {
		value := gjson.GetBytes(body, path)
		if value.Exists() && value.Type == gjson.String && strings.TrimSpace(value.String()) != "" {
			return strings.TrimSpace(value.String())
		}
	}
	return ""
}

func videoMaterialResponseStatus(body []byte) string {
	for _, path := range []string{"status", "data.status"} {
		value := gjson.GetBytes(body, path)
		if value.Exists() && value.Type == gjson.String {
			return strings.TrimSpace(value.String())
		}
	}
	return ""
}

func videoMaterialResponseError(body []byte) string {
	for _, path := range []string{"error.message", "error", "message", "data.error.message", "data.error", "data.message"} {
		value := gjson.GetBytes(body, path)
		if value.Exists() && value.Type == gjson.String {
			return strings.TrimSpace(value.String())
		}
	}
	return ""
}

func videoMaterialResponseErrorParts(body []byte) (string, string) {
	code := ""
	for _, path := range []string{"error.code", "code", "data.error.code", "data.code"} {
		value := gjson.GetBytes(body, path)
		if value.Exists() && value.Type == gjson.String {
			code = strings.TrimSpace(value.String())
			if code != "" {
				break
			}
		}
	}
	message := strings.TrimSpace(videoMaterialResponseError(body))
	if code != "" || message == "" {
		return code, message
	}

	separator := strings.IndexByte(message, ':')
	if separator <= 0 || separator > 128 {
		return "", message
	}
	candidate := strings.TrimSpace(message[:separator])
	if candidate == "" || strings.ContainsAny(candidate, " \t\r\n") {
		return "", message
	}
	for _, character := range candidate {
		if (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') || character == '.' || character == '_' || character == '-' {
			continue
		}
		return "", message
	}
	return candidate, strings.TrimSpace(message[separator+1:])
}

func normalizeTurboVideoAssetStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "active", "completed", "succeeded", "success", "ready":
		return "completed"
	case "failed", "failure", "error":
		return "failed"
	case "expired", "not_found", "not found", "deleted":
		return "stale"
	default:
		return "pending"
	}
}

func executeVideoMaterialRequest(client *http.Client, req *http.Request) (*VideoMaterialProxyResponse, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read upstream response failed: %w", err)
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

func logVideoMaterialProxyRequest(c *gin.Context, mode, requestBody string, requestErr error) {
	message := fmt.Sprintf(
		"material_client_request mode=%q user_id=%d token_id=%d method=%q path=%q body=%s",
		mode,
		c.GetInt("id"),
		c.GetInt("token_id"),
		c.Request.Method,
		videoMaterialLogPath(c),
		logger.FormatPayloadForLog(truncateVideoMaterialLogValue(requestBody, videoMaterialLogBodyLimit)),
	)
	if requestErr != nil {
		message += fmt.Sprintf(" body_error=%q", requestErr.Error())
	}
	logger.LogInfo(c, message)
}

func logVideoMaterialProxyResponse(c *gin.Context, mode string, startedAt time.Time, modelName string, channel *model.Channel, resp *VideoMaterialProxyResponse, proxyErr *VideoMaterialProxyError) {
	statusCode := 0
	responseBody := ""
	if resp != nil {
		statusCode = resp.StatusCode
		responseBody = truncateVideoMaterialLogValue(string(resp.Body), videoMaterialLogBodyLimit)
	}
	if proxyErr != nil {
		statusCode = proxyErr.StatusCode
		body, err := common.Marshal(map[string]any{
			"error": map[string]string{
				"message": proxyErr.Message,
				"type":    "video_material_proxy_error",
			},
		})
		if err == nil {
			responseBody = truncateVideoMaterialLogValue(string(body), videoMaterialLogBodyLimit)
		}
	}
	channelID := 0
	channelName := ""
	if channel != nil {
		channelID = channel.Id
		channelName = channel.Name
	} else {
		// 统一素材兼容门面在内部完成渠道选择，通过 Gin 上下文回填日志关联信息。
		channelID = c.GetInt("channel_id")
		channelName = c.GetString("channel_name")
	}
	message := fmt.Sprintf(
		"material_client_response mode=%q duration_ms=%d model=%q user_id=%d token_id=%d channel_id=%d channel_name=%q status_code=%d body=%s",
		mode,
		time.Since(startedAt).Milliseconds(),
		modelName,
		c.GetInt("id"),
		c.GetInt("token_id"),
		channelID,
		channelName,
		statusCode,
		logger.FormatPayloadForLog(responseBody),
	)
	if proxyErr != nil || statusCode >= http.StatusBadRequest {
		logger.LogWarn(c, message)
		return
	}
	logger.LogInfo(c, message)
}

func videoMaterialJSONRequestBody(c *gin.Context, body []byte) string {
	if c == nil || c.Request == nil {
		return ""
	}
	contentType := strings.ToLower(strings.TrimSpace(strings.Split(c.GetHeader("Content-Type"), ";")[0]))
	if contentType != "application/json" {
		return ""
	}
	return string(body)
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
		contentType := strings.ToLower(strings.TrimSpace(strings.Split(c.GetHeader("Content-Type"), ";")[0]))
		if contentType != "application/json" {
			return nil, nil
		}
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
		for _, group := range GetRequestAutoGroups(c, userGroup) {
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
