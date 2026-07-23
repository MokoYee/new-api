package service

import (
	"bytes"
	"encoding/json"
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

type videoMaterialNameRequest struct {
	Name string `json:"name"`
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
	StatusCode       int
	Message          string
	upstreamNotFound bool
}

func (e *VideoMaterialProxyError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func ProxyVideoMaterial(c *gin.Context, upstreamPath string) (proxyResp *VideoMaterialProxyResponse, proxyErr *VideoMaterialProxyError) {
	startedAt := time.Now()
	requestedUpstreamPath := upstreamPath
	var channel *model.Channel
	var modelName string
	var clientRequestBodyLog string
	var upstreamResponseSnippet string
	logVideoMaterialProxyContext(c, "material", requestedUpstreamPath)
	defer func() {
		logVideoMaterialProxyResponse(c, "material", startedAt, modelName, channel, proxyResp, proxyErr, upstreamResponseSnippet)
	}()

	rawRequestBody, err := readVideoMaterialRequestBody(c)
	clientRequestBodyLog = videoMaterialJSONRequestBody(c, rawRequestBody)
	logVideoMaterialProxyRequest(c, clientRequestBodyLog, err)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadRequest, "read request body failed: "+err.Error())
	}
	body := rawRequestBody
	if c.Request.Method != http.MethodPost && c.Request.Method != http.MethodPut && c.Request.Method != http.MethodPatch {
		// 日志读取不应改变历史代理行为：原本不转发的请求体只用于审计。
		body = nil
	}
	modelName, body = resolveVideoMaterialModel(c, body)
	clientBody := append([]byte(nil), body...)
	materialRoute, isolated := parseVideoMaterialRoute(upstreamPath)
	if !isolated && !isVideoMaterialAuxiliaryRoute(upstreamPath) {
		return nil, newVideoMaterialProxyError(http.StatusNotFound, "material route not found")
	}
	tokenPrefix := ""
	tokenID := 0
	var mappedAsset *model.VideoAsset
	if isolated {
		if !isVideoMaterialMethodAllowed(c.Request.Method, materialRoute) {
			return nil, newVideoMaterialProxyError(http.StatusMethodNotAllowed, "material method not allowed")
		}
		if err := validateVideoMaterialQuery(c.Request.Method, materialRoute, c.Request.URL.Query()); err != nil {
			return nil, newVideoMaterialProxyError(http.StatusBadRequest, err.Error())
		}
		if len(body) > 0 && (c.Request.Method == http.MethodPost || c.Request.Method == http.MethodPut) {
			mediaType := strings.ToLower(strings.TrimSpace(strings.Split(c.GetHeader("Content-Type"), ";")[0]))
			if mediaType != "application/json" {
				return nil, newVideoMaterialProxyError(http.StatusUnsupportedMediaType, "content type must be application/json")
			}
		}
		tokenID = c.GetInt("token_id")
		if tokenID <= 0 {
			return nil, newVideoMaterialProxyError(http.StatusUnauthorized, "token identity is required")
		}
		tokenPrefix = fmt.Sprintf("bot-%d-", tokenID)
		body, err = namespaceVideoMaterialRequest(c.Request.Method, materialRoute, body, tokenPrefix)
		if err != nil {
			return nil, newVideoMaterialProxyError(http.StatusBadRequest, err.Error())
		}
		if materialRoute.Resource == videoMaterialResourceAsset && !materialRoute.Collection {
			publicAssetID := videoMaterialResourceID(requestedUpstreamPath)
			asset, found, lookupErr := model.GetTurboVideoAssetByTokenAndPublicID(tokenID, publicAssetID)
			if lookupErr != nil {
				return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "lookup material mapping failed: "+lookupErr.Error())
			}
			if found {
				if strings.TrimSpace(asset.UpstreamAssetID) == "" {
					return nil, newVideoMaterialProxyError(http.StatusConflict, "material mapping is not ready")
				}
				mappedAsset = asset
				upstreamPath = "/api/v1/assets/" + url.PathEscape(asset.UpstreamAssetID)
				if materialRoute.Recreate {
					upstreamPath += "/recreate"
				}
			}
		}
	}
	if mappedAsset != nil {
		channel, err = model.GetChannelById(mappedAsset.ChannelID, true)
		if err != nil || channel == nil || channel.Type != constant.ChannelTypeTurboVideo || channel.Status != common.ChannelStatusEnabled {
			return nil, newVideoMaterialProxyError(http.StatusConflict, "material channel is unavailable")
		}
	} else {
		channel, _, err = selectVideoMaterialChannel(c, modelName)
		if err != nil {
			return nil, newVideoMaterialProxyError(http.StatusBadRequest, err.Error())
		}
	}
	if channel == nil {
		return nil, newVideoMaterialProxyError(http.StatusServiceUnavailable, "no available turbo video channel")
	}
	if isolated && !materialRoute.Collection {
		resourceID := videoMaterialResourceID(requestedUpstreamPath)
		var unifiedIDs []string
		switch materialRoute.Resource {
		case videoMaterialResourceAsset:
			if mappedAsset != nil {
				resourceID = mappedAsset.UpstreamAssetID
			}
			unifiedIDs, err = model.GetUnifiedTurboVideoAssetUpstreamIDs(channel.Id, []string{resourceID})
		case videoMaterialResourceGroup:
			unifiedIDs, err = model.GetUnifiedTurboVideoAssetGroupUpstreamIDs(channel.Id, []string{resourceID})
		}
		if err != nil {
			return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "lookup unified material mapping failed: "+err.Error())
		}
		if len(unifiedIDs) > 0 {
			return nil, newVideoMaterialProxyError(http.StatusNotFound, "material resource not found")
		}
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
	client = videoMaterialScopedHTTPClient(client, isolated)

	ownedResourceName := ""
	var createRequest *videoMaterialAssetCreateRequest
	replacementGroupCreated := false
	if isolated && materialRoute.Resource == videoMaterialResourceAsset && materialRoute.Collection && c.Request.Method == http.MethodPost {
		var requestFields videoMaterialAssetCreateRequest
		if err := common.Unmarshal(body, &requestFields); err != nil {
			return nil, newVideoMaterialProxyError(http.StatusBadRequest, "invalid request body")
		}
		if requestFields.GroupID != nil && strings.TrimSpace(*requestFields.GroupID) != "" {
			upstreamGroupID := strings.TrimSpace(*requestFields.GroupID)
			unifiedIDs, lookupErr := model.GetUnifiedTurboVideoAssetGroupUpstreamIDs(channel.Id, []string{upstreamGroupID})
			if lookupErr != nil {
				return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "lookup unified material mapping failed: "+lookupErr.Error())
			}
			if len(unifiedIDs) > 0 {
				return nil, newVideoMaterialProxyError(http.StatusNotFound, "material resource not found")
			}
			groupPath := "/api/v1/groups/" + url.PathEscape(upstreamGroupID)
			if _, checkErr := authorizeVideoMaterialResource(c, client, baseURL, key, groupPath, tokenPrefix); checkErr != nil {
				// 上游已经清理了当前 Token 原先创建的组时，继续提交一次以取得其明确错误，
				// 随后由 Turbo 缺组兜底创建替代组。现存但不属于当前 Token 的组仍严格拒绝。
				if !checkErr.upstreamNotFound {
					return nil, checkErr
				}
			}
		}
		createRequest = &requestFields
	}
	// 新素材以令牌映射作为归属凭证；历史未映射素材继续使用名称命名空间校验。
	if isolated && !materialRoute.Collection && c.Request.Method != http.MethodGet {
		if mappedAsset != nil {
			ownedResourceName = *namespacedVideoMaterialName(common.GetPointer(mappedAsset.DisplayName), videoMaterialAssetDefaultName, tokenPrefix)
		} else {
			resourcePath := strings.TrimSuffix(upstreamPath, "/recreate")
			ownedResourceName, proxyErr = authorizeVideoMaterialResource(c, client, baseURL, key, resourcePath, tokenPrefix)
			if proxyErr != nil {
				return nil, proxyErr
			}
		}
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
	var createdAsset *model.VideoAsset
	if createRequest != nil {
		displayName := videoMaterialAssetDefaultName
		if createRequest.Name != nil && strings.TrimSpace(*createRequest.Name) != "" {
			displayName = strings.TrimPrefix(strings.TrimSpace(*createRequest.Name), tokenPrefix)
		}
		assetType := ""
		if createRequest.AssetType != nil {
			assetType = strings.TrimSpace(*createRequest.AssetType)
		}
		sourceURL := ""
		if createRequest.URL != nil {
			sourceURL = strings.TrimSpace(*createRequest.URL)
		}
		createdAsset = &model.VideoAsset{
			PublicAssetID: model.NewVideoAssetID(),
			UserID:        c.GetInt("id"),
			TokenID:       tokenID,
			Model:         modelName,
			ChannelID:     channel.Id,
			Provider:      model.VideoAssetProviderTurboVideo,
			AssetType:     assetType,
			Status:        "pending",
			DisplayName:   displayName,
			SourceURL:     sourceURL,
		}
		if insertErr := model.InsertVideoAsset(createdAsset); insertErr != nil {
			return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "create material mapping failed: "+insertErr.Error())
		}
	}
	proxyResp, err = executeVideoMaterialRequest(client, req)
	if err != nil {
		discardFailedTurboVideoAssetMapping(c, tokenID, createdAsset, "", err.Error())
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, err.Error())
	}
	if createdAsset != nil && proxyResp.StatusCode >= http.StatusBadRequest {
		upstreamGroupID := ""
		if createRequest.GroupID != nil {
			upstreamGroupID = strings.TrimSpace(*createRequest.GroupID)
		}
		adapterErr := &videoMaterialAdapterError{
			StatusCode:   proxyResp.StatusCode,
			ResponseBody: append([]byte(nil), proxyResp.Body...),
		}
		if isTurboVideoMissingGroupError(adapterErr, upstreamGroupID, createdAsset.SourceURL) {
			fallbackGroupID, groupErr := (turboVideoMaterialAdapter{}).CreateGroup(c.Request.Context(), channel, videoMaterialGroupInput{
				Name: tokenPrefix + videoMaterialGroupDefaultName + "-" + strings.ToLower(common.GetRandomString(12)),
			})
			if groupErr != nil {
				if groupErr.StatusCode > 0 && len(groupErr.ResponseBody) > 0 {
					proxyResp = &VideoMaterialProxyResponse{
						StatusCode:  groupErr.StatusCode,
						ContentType: videoMaterialDefaultMediaType,
						Body:        append([]byte(nil), groupErr.ResponseBody...),
					}
				} else {
					discardFailedTurboVideoAssetMapping(c, tokenID, createdAsset, "", groupErr.Error())
					return nil, newVideoMaterialProxyError(http.StatusBadGateway, groupErr.Error())
				}
			} else {
				createRequest.GroupID = common.GetPointer(fallbackGroupID)
				replacementGroupCreated = true
				retryBody, marshalErr := common.Marshal(createRequest)
				if marshalErr != nil {
					discardFailedTurboVideoAssetMapping(c, tokenID, createdAsset, "", marshalErr.Error())
					return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "marshal replacement material request failed: "+marshalErr.Error())
				}
				retryRequest, requestErr := http.NewRequestWithContext(c.Request.Context(), c.Request.Method, uri.String(), bytes.NewReader(retryBody))
				if requestErr != nil {
					discardFailedTurboVideoAssetMapping(c, tokenID, createdAsset, "", requestErr.Error())
					return nil, newVideoMaterialProxyError(http.StatusInternalServerError, requestErr.Error())
				}
				copyVideoMaterialRequestHeaders(c, retryRequest, key)
				logger.LogWarn(c.Request.Context(), fmt.Sprintf("turbo material group unavailable, retrying legacy asset create with replacement group channel_id=%d", channel.Id))
				proxyResp, err = executeVideoMaterialRequest(client, retryRequest)
				if err != nil {
					discardFailedTurboVideoAssetMapping(c, tokenID, createdAsset, "", err.Error())
					return nil, newVideoMaterialProxyError(http.StatusBadGateway, err.Error())
				}
			}
		}
	}
	mappedDeleteNotFound := isolated && mappedAsset != nil &&
		materialRoute.Resource == videoMaterialResourceAsset && !materialRoute.Collection &&
		c.Request.Method == http.MethodDelete && proxyResp.StatusCode == http.StatusNotFound
	if mappedDeleteNotFound {
		// 上游素材可能已被周期清理；当前 Token 的本地映射已证明归属，删除按幂等成功收口。
		proxyResp.StatusCode = http.StatusOK
		proxyResp.ContentType = videoMaterialDefaultMediaType
		proxyResp.Body = []byte(`{}`)
	} else if proxyResp.StatusCode >= http.StatusBadRequest {
		upstreamResponseSnippet = truncateVideoMaterialLogValue(string(proxyResp.Body), 1024)
		discardFailedTurboVideoAssetMapping(c, tokenID, createdAsset, string(proxyResp.Body), upstreamResponseSnippet)
		if isolated && !materialRoute.Collection && (proxyResp.StatusCode == http.StatusForbidden || proxyResp.StatusCode == http.StatusNotFound) {
			return nil, newVideoMaterialProxyError(http.StatusNotFound, "material resource not found")
		}
		return proxyResp, nil
	}
	if createdAsset != nil {
		upstreamAssetID := videoMaterialResponseAssetID(proxyResp.Body)
		if upstreamAssetID == "" {
			_ = model.UpdateTurboVideoAssetMapping(createdAsset.ID, model.TurboVideoAssetMappingUpdate{
				Status:      "failed",
				DisplayName: createdAsset.DisplayName,
				RawResponse: string(proxyResp.Body),
				Error:       "upstream response missing asset id",
			})
			if deleteErr := model.MarkTurboVideoAssetDeleted(tokenID, createdAsset.PublicAssetID); deleteErr != nil {
				logger.LogWarn(c.Request.Context(), "discard invalid turbo material mapping failed: "+deleteErr.Error())
			}
			return nil, newVideoMaterialProxyError(http.StatusBadGateway, "invalid upstream material create response")
		}
		status := normalizeTurboVideoAssetStatus(videoMaterialResponseStatus(proxyResp.Body))
		if updateErr := model.UpdateTurboVideoAssetMapping(createdAsset.ID, model.TurboVideoAssetMappingUpdate{
			UpstreamAssetID:  upstreamAssetID,
			UpstreamAssetURL: model.VideoAssetURLPrefix + upstreamAssetID,
			Status:           status,
			DisplayName:      createdAsset.DisplayName,
			RawResponse:      string(proxyResp.Body),
			Error:            videoMaterialResponseError(proxyResp.Body),
		}); updateErr != nil {
			logTurboVideoAssetMappingFailure(c, createdAsset.PublicAssetID, upstreamAssetID, channel.Id, updateErr)
			return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "update material mapping failed: "+updateErr.Error())
		}
		createdAsset.UpstreamAssetID = upstreamAssetID
		createdAsset.UpstreamAssetURL = model.VideoAssetURLPrefix + upstreamAssetID
		createdAsset.Status = status
	}
	if isolated && materialRoute.Recreate {
		assetID := gjson.GetBytes(proxyResp.Body, "id")
		if !assetID.Exists() || assetID.Type != gjson.String || strings.TrimSpace(assetID.String()) == "" {
			return nil, newVideoMaterialProxyError(http.StatusBadGateway, "invalid upstream material recreate response")
		}
		if repairErr := preserveRecreatedVideoMaterialName(c, client, baseURL, key, assetID.String(), ownedResourceName); repairErr != nil {
			// 重建已在上游提交成功，此处不能再返回失败，否则客户重试会丢失或重复创建新 ID。
			logger.LogWarn(c.Request.Context(), fmt.Sprintf(
				"preserve recreated material ownership failed asset_id=%s token_id=%d: %s",
				strings.TrimSpace(assetID.String()), tokenID, repairErr.Error(),
			))
		}
	}
	if isolated {
		if materialRoute.Resource == videoMaterialResourceGroup && materialRoute.Collection && c.Request.Method == http.MethodGet {
			proxyResp.Body, proxyErr = sanitizeTurboVideoGroupList(channel, proxyResp.Body, tokenPrefix)
		} else if mappedAsset != nil {
			proxyResp.Body, proxyErr = sanitizeMappedTurboVideoAssetResponse(
				c.Request.Method,
				materialRoute,
				proxyResp.Body,
				tokenPrefix,
				mappedAsset.DisplayName,
				clientBody,
			)
		} else if !(materialRoute.Resource == videoMaterialResourceAsset && materialRoute.Collection && c.Request.Method == http.MethodGet) {
			proxyResp.Body, proxyErr = sanitizeVideoMaterialResponse(c.Request.Method, materialRoute, proxyResp.Body, tokenPrefix)
		}
		if proxyErr != nil {
			return nil, proxyErr
		}
		proxyResp.Body, proxyErr = applyTurboVideoAssetMappings(c, materialRoute, channel, mappedAsset, createdAsset, clientBody, proxyResp.Body)
		if proxyErr != nil {
			return nil, proxyErr
		}
		if replacementGroupCreated && strings.TrimSpace(gjson.GetBytes(clientBody, "group_id").String()) == "" {
			// 未传 GroupId 时，兜底组是上游实现细节，不应凭空扩展专属协议响应。
			for _, groupPath := range []string{"group_id", "data.group_id"} {
				if !gjson.GetBytes(proxyResp.Body, groupPath).Exists() {
					continue
				}
				proxyResp.Body, err = sjson.DeleteBytes(proxyResp.Body, groupPath)
				if err != nil {
					return nil, newVideoMaterialProxyError(http.StatusBadGateway, "sanitize replacement material group failed: "+err.Error())
				}
			}
		}
	}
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
	var upstreamResponseSnippet string
	requestLogged := false
	logVideoMaterialProxyContext(c, "signed", upstreamPath)
	defer func() {
		if !requestLogged {
			logVideoMaterialProxyRequest(c, clientRequestBodyLog, nil)
		}
		logVideoMaterialProxyResponse(c, "signed", startedAt, "", channel, proxyResp, proxyErr, upstreamResponseSnippet)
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
	logVideoMaterialProxyRequest(c, clientRequestBodyLog, err)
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

func namespaceVideoMaterialRequest(method string, route videoMaterialRoute, body []byte, tokenPrefix string) ([]byte, error) {
	create := route.Collection && method == http.MethodPost
	update := !route.Collection && !route.Recreate && method == http.MethodPut
	if route.Recreate && method == http.MethodPost {
		if len(body) == 0 {
			return body, nil
		}
		if !gjson.ValidBytes(body) {
			return nil, fmt.Errorf("invalid request body")
		}
		root := gjson.ParseBytes(body)
		if !root.IsObject() {
			return nil, fmt.Errorf("request body must be an empty JSON object")
		}
		empty := true
		root.ForEach(func(_, _ gjson.Result) bool {
			empty = false
			return false
		})
		if !empty {
			return nil, fmt.Errorf("recreate request body must be empty")
		}
		return body, nil
	}
	if !create && !update {
		return body, nil
	}
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return nil, fmt.Errorf("invalid request body")
	}
	namePresent, err := validateVideoMaterialRequestObject(body, method, route)
	if err != nil {
		return nil, err
	}
	if route.Resource == videoMaterialResourceGroup {
		var request videoMaterialGroupRequest
		if err := common.Unmarshal(body, &request); err != nil {
			return nil, fmt.Errorf("invalid request body")
		}
		if create || namePresent {
			request.Name = namespacedVideoMaterialName(request.Name, videoMaterialGroupDefaultName, tokenPrefix)
		}
		updated, err := common.Marshal(request)
		if err != nil {
			return nil, fmt.Errorf("marshal material request failed: %w", err)
		}
		return updated, nil
	}
	if create {
		var request videoMaterialAssetCreateRequest
		if err := common.Unmarshal(body, &request); err != nil {
			return nil, fmt.Errorf("invalid request body")
		}
		request.Name = namespacedVideoMaterialName(request.Name, videoMaterialAssetDefaultName, tokenPrefix)
		updated, err := common.Marshal(request)
		if err != nil {
			return nil, fmt.Errorf("marshal material request failed: %w", err)
		}
		return updated, nil
	}
	var request videoMaterialAssetUpdateRequest
	if err := common.Unmarshal(body, &request); err != nil {
		return nil, fmt.Errorf("invalid request body")
	}
	if namePresent {
		request.Name = namespacedVideoMaterialName(request.Name, videoMaterialAssetDefaultName, tokenPrefix)
	}
	updated, err := common.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("marshal material request failed: %w", err)
	}
	return updated, nil
}

func namespacedVideoMaterialName(name *string, defaultName string, tokenPrefix string) *string {
	displayName := ""
	if name != nil {
		displayName = strings.TrimSpace(*name)
	}
	if displayName == "" {
		displayName = defaultName
	}
	namespaced := tokenPrefix + displayName
	return &namespaced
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

func authorizeVideoMaterialResource(c *gin.Context, client *http.Client, baseURL string, key string, resourcePath string, tokenPrefix string) (string, *VideoMaterialProxyError) {
	uri, err := url.Parse(baseURL + resourcePath)
	if err != nil {
		return "", newVideoMaterialProxyError(http.StatusInternalServerError, "invalid upstream material url")
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, uri.String(), nil)
	if err != nil {
		return "", newVideoMaterialProxyError(http.StatusInternalServerError, err.Error())
	}
	copyVideoMaterialRequestHeaders(c, req, key)
	req.Header.Set("Accept", "application/json")
	resp, err := executeVideoMaterialRequest(client, req)
	if err != nil {
		return "", newVideoMaterialProxyError(http.StatusBadGateway, "check material ownership failed: "+err.Error())
	}
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound {
		proxyErr := newVideoMaterialProxyError(http.StatusNotFound, "material resource not found")
		proxyErr.upstreamNotFound = resp.StatusCode == http.StatusNotFound
		return "", proxyErr
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return "", newVideoMaterialProxyError(http.StatusBadGateway, fmt.Sprintf("check material ownership failed with status %d", resp.StatusCode))
	}
	name := gjson.GetBytes(resp.Body, "name")
	if !name.Exists() || name.Type != gjson.String {
		return "", newVideoMaterialProxyError(http.StatusBadGateway, "invalid upstream material response")
	}
	if !strings.HasPrefix(name.String(), tokenPrefix) {
		return "", newVideoMaterialProxyError(http.StatusNotFound, "material resource not found")
	}
	return name.String(), nil
}

func preserveRecreatedVideoMaterialName(c *gin.Context, client *http.Client, baseURL string, key string, assetID string, ownedResourceName string) *VideoMaterialProxyError {
	if strings.TrimSpace(assetID) == "" || ownedResourceName == "" {
		return newVideoMaterialProxyError(http.StatusInternalServerError, "material ownership repair data is missing")
	}
	requestBody, err := common.Marshal(videoMaterialNameRequest{Name: ownedResourceName})
	if err != nil {
		return newVideoMaterialProxyError(http.StatusInternalServerError, "marshal material name failed: "+err.Error())
	}
	uri, err := url.Parse(baseURL + "/api/v1/assets/" + url.PathEscape(strings.TrimSpace(assetID)))
	if err != nil {
		return newVideoMaterialProxyError(http.StatusInternalServerError, "invalid upstream material url")
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPut, uri.String(), bytes.NewReader(requestBody))
	if err != nil {
		return newVideoMaterialProxyError(http.StatusInternalServerError, err.Error())
	}
	copyVideoMaterialRequestHeaders(c, req, key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := executeVideoMaterialRequest(client, req)
	if err != nil {
		return newVideoMaterialProxyError(http.StatusBadGateway, "preserve recreated material ownership failed: "+err.Error())
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return newVideoMaterialProxyError(http.StatusBadGateway, fmt.Sprintf("preserve recreated material ownership failed with status %d", resp.StatusCode))
	}
	return nil
}

func sanitizeVideoMaterialResponse(method string, route videoMaterialRoute, body []byte, tokenPrefix string) ([]byte, *VideoMaterialProxyError) {
	if route.Collection && method == http.MethodGet {
		namePath := "name"
		if route.Resource == videoMaterialResourceAsset {
			namePath = "data.name"
		}
		return filterVideoMaterialList(body, namePath, route.Resource == videoMaterialResourceAsset, tokenPrefix)
	}
	if !route.Collection && method == http.MethodGet {
		return sanitizeVideoMaterialName(body, "name", tokenPrefix, true)
	}
	if (route.Collection && method == http.MethodPost) ||
		(!route.Collection && !route.Recreate && method == http.MethodPut) {
		return sanitizeVideoMaterialName(body, "name", tokenPrefix, false)
	}
	return body, nil
}

func sanitizeMappedTurboVideoAssetResponse(method string, route videoMaterialRoute, body []byte, tokenPrefix, storedDisplayName string, clientBody []byte) ([]byte, *VideoMaterialProxyError) {
	if route.Resource != videoMaterialResourceAsset || route.Collection || method == http.MethodDelete || route.Recreate {
		return body, nil
	}
	displayName := strings.TrimSpace(storedDisplayName)
	if method == http.MethodPut {
		if requestedName := strings.TrimSpace(gjson.GetBytes(clientBody, "name").String()); requestedName != "" {
			displayName = requestedName
		}
	}
	updated := body
	for _, namePath := range []string{"name", "data.name"} {
		name := gjson.GetBytes(updated, namePath)
		if !name.Exists() {
			continue
		}
		if name.Type == gjson.String && strings.HasPrefix(name.String(), tokenPrefix) {
			displayName = strings.TrimPrefix(name.String(), tokenPrefix)
		}
		if displayName == "" {
			displayName = videoMaterialAssetDefaultName
		}
		var err error
		updated, err = sjson.SetBytes(updated, namePath, displayName)
		if err != nil {
			return nil, newVideoMaterialProxyError(http.StatusBadGateway, "sanitize upstream material response failed: "+err.Error())
		}
	}
	return updated, nil
}

func applyTurboVideoAssetMappings(
	c *gin.Context,
	route videoMaterialRoute,
	channel *model.Channel,
	mappedAsset *model.VideoAsset,
	createdAsset *model.VideoAsset,
	clientBody []byte,
	body []byte,
) ([]byte, *VideoMaterialProxyError) {
	if route.Resource != videoMaterialResourceAsset {
		return body, nil
	}
	if route.Collection {
		if c.Request.Method == http.MethodPost && createdAsset != nil {
			updated, err := rewriteTurboVideoMaterialAssetIDs(body, createdAsset.PublicAssetID)
			if err != nil {
				return nil, newVideoMaterialProxyError(http.StatusBadGateway, "rewrite material create response failed: "+err.Error())
			}
			return updated, nil
		}
		if c.Request.Method == http.MethodGet {
			return applyTurboVideoAssetListMappings(c, channel, body)
		}
		return body, nil
	}
	if mappedAsset == nil {
		return body, nil
	}
	if c.Request.Method == http.MethodDelete {
		if err := model.MarkTurboVideoAssetDeleted(c.GetInt("token_id"), mappedAsset.PublicAssetID); err != nil {
			return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "delete material mapping failed: "+err.Error())
		}
		return body, nil
	}

	upstreamAssetID := mappedAsset.UpstreamAssetID
	if route.Recreate {
		upstreamAssetID = videoMaterialResponseAssetID(body)
		if upstreamAssetID == "" {
			return nil, newVideoMaterialProxyError(http.StatusBadGateway, "invalid upstream material recreate response")
		}
	}
	status := mappedAsset.Status
	if upstreamStatus := videoMaterialResponseStatus(body); upstreamStatus != "" {
		status = normalizeTurboVideoAssetStatus(upstreamStatus)
	}
	displayName := videoMaterialResponseDisplayName(body)
	if displayName == "" && len(clientBody) > 0 {
		displayName = strings.TrimSpace(gjson.GetBytes(clientBody, "name").String())
	}
	if displayName == "" {
		displayName = mappedAsset.DisplayName
	}
	if err := model.UpdateTurboVideoAssetMapping(mappedAsset.ID, model.TurboVideoAssetMappingUpdate{
		UpstreamAssetID:  upstreamAssetID,
		UpstreamAssetURL: model.VideoAssetURLPrefix + upstreamAssetID,
		Status:           status,
		DisplayName:      displayName,
		RawResponse:      string(body),
		Error:            videoMaterialResponseError(body),
	}); err != nil {
		logTurboVideoAssetMappingFailure(c, mappedAsset.PublicAssetID, upstreamAssetID, mappedAsset.ChannelID, err)
		return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "update material mapping failed: "+err.Error())
	}
	updated, err := rewriteTurboVideoMaterialAssetIDs(body, mappedAsset.PublicAssetID)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, "rewrite material response failed: "+err.Error())
	}
	return updated, nil
}

func applyTurboVideoAssetListMappings(c *gin.Context, channel *model.Channel, body []byte) ([]byte, *VideoMaterialProxyError) {
	if channel == nil {
		return body, nil
	}
	items := gjson.GetBytes(body, "items")
	if !items.Exists() || !items.IsArray() {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, "invalid upstream material list response")
	}
	total := gjson.GetBytes(body, "total")
	if !total.Exists() || total.Type != gjson.Number || total.Int() < 0 {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, "invalid upstream material list response")
	}
	upstreamIDs := make([]string, 0, len(items.Array()))
	for _, item := range items.Array() {
		if upstreamID := videoMaterialResponseAssetID([]byte(item.Raw)); upstreamID != "" {
			upstreamIDs = append(upstreamIDs, upstreamID)
		}
	}
	assets, err := model.GetTurboVideoAssetsByUpstreamIDs(c.GetInt("token_id"), channel.Id, upstreamIDs)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "list material mappings failed: "+err.Error())
	}
	unifiedUpstreamIDs, err := model.GetUnifiedTurboVideoAssetUpstreamIDs(channel.Id, upstreamIDs)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "list unified material mappings failed: "+err.Error())
	}
	unifiedUpstreamIDSet := make(map[string]struct{}, len(unifiedUpstreamIDs))
	for _, upstreamID := range unifiedUpstreamIDs {
		unifiedUpstreamIDSet[upstreamID] = struct{}{}
	}
	byUpstreamID := make(map[string]*model.VideoAsset, len(assets))
	for _, asset := range assets {
		byUpstreamID[asset.UpstreamAssetID] = asset
	}
	tokenPrefix := fmt.Sprintf("bot-%d-", c.GetInt("token_id"))
	filtered := make([]json.RawMessage, 0, len(items.Array()))
	for _, item := range items.Array() {
		upstreamID := videoMaterialResponseAssetID([]byte(item.Raw))
		if _, unified := unifiedUpstreamIDSet[upstreamID]; unified {
			continue
		}
		asset := byUpstreamID[upstreamID]
		if asset == nil {
			name := item.Get("data.name")
			if !name.Exists() || name.Type != gjson.String || !strings.HasPrefix(name.String(), tokenPrefix) {
				continue
			}
			updated, updateErr := sjson.SetBytes([]byte(item.Raw), "data.name", strings.TrimPrefix(name.String(), tokenPrefix))
			if updateErr != nil {
				return nil, newVideoMaterialProxyError(http.StatusBadGateway, "sanitize upstream material list failed: "+updateErr.Error())
			}
			filtered = append(filtered, json.RawMessage(updated))
			continue
		}
		itemBytes := []byte(item.Raw)
		status := asset.Status
		if upstreamStatus := videoMaterialResponseStatus(itemBytes); upstreamStatus != "" {
			status = normalizeTurboVideoAssetStatus(upstreamStatus)
		}
		displayName := strings.TrimSpace(asset.DisplayName)
		if displayName == "" {
			displayName = videoMaterialAssetDefaultName
		}
		if updateErr := model.UpdateTurboVideoAssetMapping(asset.ID, model.TurboVideoAssetMappingUpdate{
			UpstreamAssetID:  asset.UpstreamAssetID,
			UpstreamAssetURL: asset.UpstreamAssetURL,
			Status:           status,
			DisplayName:      displayName,
			RawResponse:      string(itemBytes),
			Error:            videoMaterialResponseError(itemBytes),
		}); updateErr != nil {
			logger.LogWarn(c.Request.Context(), fmt.Sprintf("sync turbo material mapping failed public_asset_id=%s token_id=%d: %s", asset.PublicAssetID, c.GetInt("token_id"), updateErr.Error()))
		}
		updatedItem := itemBytes
		for _, path := range []string{"asset_id", "id", "data.asset_id", "data.id"} {
			if gjson.GetBytes(updatedItem, path).Exists() {
				updatedItem, err = sjson.SetBytes(updatedItem, path, asset.PublicAssetID)
				if err != nil {
					return nil, newVideoMaterialProxyError(http.StatusBadGateway, "rewrite material list response failed: "+err.Error())
				}
			}
		}
		for _, path := range []string{"asset_url", "data.asset_url"} {
			if gjson.GetBytes(updatedItem, path).Exists() {
				updatedItem, err = sjson.SetBytes(updatedItem, path, asset.PublicAssetURL())
				if err != nil {
					return nil, newVideoMaterialProxyError(http.StatusBadGateway, "rewrite material list response failed: "+err.Error())
				}
			}
		}
		nameSet := false
		for _, path := range []string{"name", "data.name"} {
			if !gjson.GetBytes(updatedItem, path).Exists() {
				continue
			}
			updatedItem, err = sjson.SetBytes(updatedItem, path, displayName)
			if err != nil {
				return nil, newVideoMaterialProxyError(http.StatusBadGateway, "rewrite material list response failed: "+err.Error())
			}
			nameSet = true
		}
		if !nameSet {
			namePath := "name"
			if data := gjson.GetBytes(updatedItem, "data"); data.Exists() && data.IsObject() {
				namePath = "data.name"
			}
			updatedItem, err = sjson.SetBytes(updatedItem, namePath, displayName)
			if err != nil {
				return nil, newVideoMaterialProxyError(http.StatusBadGateway, "rewrite material list response failed: "+err.Error())
			}
		}
		filtered = append(filtered, json.RawMessage(updatedItem))
	}
	itemsJSON, err := common.Marshal(filtered)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "marshal material list failed: "+err.Error())
	}
	updatedBody, err := sjson.SetRawBytes(body, "items", itemsJSON)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, "sanitize upstream material list failed: "+err.Error())
	}
	updatedBody, err = sjson.SetBytes(updatedBody, "total", len(filtered))
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, "sanitize upstream material total failed: "+err.Error())
	}
	return updatedBody, nil
}

func rewriteTurboVideoMaterialAssetIDs(body []byte, publicAssetID string) ([]byte, error) {
	updated := body
	var err error
	for _, path := range []string{"id", "asset_id", "data.id", "data.asset_id", "old_asset_id"} {
		if !gjson.GetBytes(updated, path).Exists() {
			continue
		}
		updated, err = sjson.SetBytes(updated, path, publicAssetID)
		if err != nil {
			return nil, err
		}
	}
	for _, path := range []string{"asset_url", "data.asset_url"} {
		if !gjson.GetBytes(updated, path).Exists() {
			continue
		}
		updated, err = sjson.SetBytes(updated, path, model.VideoAssetURLPrefix+publicAssetID)
		if err != nil {
			return nil, err
		}
	}
	return updated, nil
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

func videoMaterialResponseStatus(body []byte) string {
	for _, path := range []string{"status", "data.status"} {
		value := gjson.GetBytes(body, path)
		if value.Exists() && value.Type == gjson.String {
			return strings.TrimSpace(value.String())
		}
	}
	return ""
}

func videoMaterialResponseDisplayName(body []byte) string {
	for _, path := range []string{"name", "data.name"} {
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

func logTurboVideoAssetMappingFailure(c *gin.Context, publicAssetID, upstreamAssetID string, channelID int, mappingErr error) {
	payload, err := common.Marshal(map[string]any{
		"event":             "turbo_asset_mapping_persist_failed",
		"request_id":        c.GetString(common.RequestIdKey),
		"token_id":          c.GetInt("token_id"),
		"channel_id":        channelID,
		"public_asset_id":   publicAssetID,
		"upstream_asset_id": upstreamAssetID,
		"error":             mappingErr.Error(),
	})
	if err != nil {
		logger.LogWarn(c.Request.Context(), "turbo_asset_mapping_persist_failed: "+mappingErr.Error())
		return
	}
	logger.LogWarn(c.Request.Context(), string(payload))
}

func discardFailedTurboVideoAssetMapping(c *gin.Context, tokenID int, asset *model.VideoAsset, rawResponse, errorMessage string) {
	if asset == nil {
		return
	}
	updateErr := model.UpdateTurboVideoAssetMapping(asset.ID, model.TurboVideoAssetMappingUpdate{
		Status:      "failed",
		DisplayName: asset.DisplayName,
		RawResponse: rawResponse,
		Error:       errorMessage,
	})
	if updateErr != nil {
		logger.LogWarn(c.Request.Context(), "mark failed turbo material mapping failed: "+updateErr.Error())
	}
	if deleteErr := model.MarkTurboVideoAssetDeleted(tokenID, asset.PublicAssetID); deleteErr != nil {
		logger.LogWarn(c.Request.Context(), "discard failed turbo material mapping failed: "+deleteErr.Error())
	}
}

func sanitizeTurboVideoGroupList(channel *model.Channel, body []byte, tokenPrefix string) ([]byte, *VideoMaterialProxyError) {
	if channel == nil {
		return body, nil
	}
	items := gjson.GetBytes(body, "items")
	if !items.Exists() || !items.IsArray() {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, "invalid upstream material list response")
	}
	upstreamGroupIDs := make([]string, 0, len(items.Array()))
	for _, item := range items.Array() {
		for _, path := range []string{"group_id", "id", "data.group_id", "data.id"} {
			value := item.Get(path)
			if value.Exists() && value.Type == gjson.String && strings.TrimSpace(value.String()) != "" {
				upstreamGroupIDs = append(upstreamGroupIDs, strings.TrimSpace(value.String()))
				break
			}
		}
	}
	unifiedGroupIDs, err := model.GetUnifiedTurboVideoAssetGroupUpstreamIDs(channel.Id, upstreamGroupIDs)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "list unified material mappings failed: "+err.Error())
	}
	unifiedGroupIDSet := make(map[string]struct{}, len(unifiedGroupIDs))
	for _, upstreamGroupID := range unifiedGroupIDs {
		unifiedGroupIDSet[upstreamGroupID] = struct{}{}
	}
	filtered := make([]json.RawMessage, 0, len(items.Array()))
	for _, item := range items.Array() {
		upstreamGroupID := ""
		for _, path := range []string{"group_id", "id", "data.group_id", "data.id"} {
			value := item.Get(path)
			if value.Exists() && value.Type == gjson.String && strings.TrimSpace(value.String()) != "" {
				upstreamGroupID = strings.TrimSpace(value.String())
				break
			}
		}
		if _, unified := unifiedGroupIDSet[upstreamGroupID]; unified {
			continue
		}
		name := item.Get("name")
		if !name.Exists() || name.Type != gjson.String || !strings.HasPrefix(name.String(), tokenPrefix) {
			continue
		}
		updated, updateErr := sjson.SetBytes([]byte(item.Raw), "name", strings.TrimPrefix(name.String(), tokenPrefix))
		if updateErr != nil {
			return nil, newVideoMaterialProxyError(http.StatusBadGateway, "sanitize upstream material list failed: "+updateErr.Error())
		}
		filtered = append(filtered, json.RawMessage(updated))
	}
	itemsJSON, err := common.Marshal(filtered)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "marshal material list failed: "+err.Error())
	}
	updatedBody, err := sjson.SetRawBytes(body, "items", itemsJSON)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, "sanitize upstream material list failed: "+err.Error())
	}
	return updatedBody, nil
}

func filterVideoMaterialList(body []byte, namePath string, updateTotal bool, tokenPrefix string) ([]byte, *VideoMaterialProxyError) {
	items := gjson.GetBytes(body, "items")
	if !items.Exists() || !items.IsArray() {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, "invalid upstream material list response")
	}
	if updateTotal {
		total := gjson.GetBytes(body, "total")
		if !total.Exists() || total.Type != gjson.Number || total.Int() < 0 {
			return nil, newVideoMaterialProxyError(http.StatusBadGateway, "invalid upstream material list response")
		}
	}
	// 临时补丁只过滤当前上游分页，避免为了计算租户 total 放大上游请求。
	filtered, filterErr := filterVideoMaterialItems(items.Array(), namePath, tokenPrefix)
	if filterErr != nil {
		return nil, filterErr
	}
	itemsJSON, err := common.Marshal(filtered)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusInternalServerError, "marshal material list failed: "+err.Error())
	}
	updatedBody, err := sjson.SetRawBytes(body, "items", itemsJSON)
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, "sanitize upstream material list failed: "+err.Error())
	}
	if updateTotal {
		updatedBody, err = sjson.SetBytes(updatedBody, "total", len(filtered))
		if err != nil {
			return nil, newVideoMaterialProxyError(http.StatusBadGateway, "sanitize upstream material total failed: "+err.Error())
		}
	}
	return updatedBody, nil
}

func filterVideoMaterialItems(items []gjson.Result, namePath string, tokenPrefix string) ([]json.RawMessage, *VideoMaterialProxyError) {
	filtered := make([]json.RawMessage, 0, len(items))
	for _, item := range items {
		name := item.Get(namePath)
		if !name.Exists() || name.Type != gjson.String || !strings.HasPrefix(name.String(), tokenPrefix) {
			continue
		}
		updated, err := sjson.SetBytes([]byte(item.Raw), namePath, strings.TrimPrefix(name.String(), tokenPrefix))
		if err != nil {
			return nil, newVideoMaterialProxyError(http.StatusBadGateway, "sanitize upstream material list failed: "+err.Error())
		}
		filtered = append(filtered, json.RawMessage(updated))
	}
	return filtered, nil
}

func sanitizeVideoMaterialName(body []byte, namePath string, tokenPrefix string, required bool) ([]byte, *VideoMaterialProxyError) {
	name := gjson.GetBytes(body, namePath)
	if !name.Exists() {
		if required {
			return nil, newVideoMaterialProxyError(http.StatusBadGateway, "invalid upstream material response")
		}
		return body, nil
	}
	if name.Type != gjson.String {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, "invalid upstream material response")
	}
	if !strings.HasPrefix(name.String(), tokenPrefix) {
		return nil, newVideoMaterialProxyError(http.StatusNotFound, "material resource not found")
	}
	updated, err := sjson.SetBytes(body, namePath, strings.TrimPrefix(name.String(), tokenPrefix))
	if err != nil {
		return nil, newVideoMaterialProxyError(http.StatusBadGateway, "sanitize upstream material response failed: "+err.Error())
	}
	return updated, nil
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

func logVideoMaterialProxyContext(c *gin.Context, mode, upstreamPath string) {
	logger.LogInfo(c.Request.Context(), fmt.Sprintf(
		"video_material_proxy_context request_id=%q mode=%q method=%q path=%q uri=%q upstream_path=%q user_id=%d token_id=%d",
		c.GetString(common.RequestIdKey),
		mode,
		c.Request.Method,
		videoMaterialLogPath(c),
		videoMaterialLogURI(c),
		videoMaterialLogPathValue(upstreamPath),
		c.GetInt("id"),
		c.GetInt("token_id"),
	))
}

func logVideoMaterialProxyRequest(c *gin.Context, requestBody string, requestErr error) {
	message := fmt.Sprintf(
		"video_material_proxy_request request_id=%q body=%s",
		c.GetString(common.RequestIdKey),
		logger.FormatPayloadForLog(truncateVideoMaterialLogValue(requestBody, videoMaterialLogBodyLimit)),
	)
	if requestErr != nil {
		message += fmt.Sprintf(" body_error=%q", requestErr.Error())
	}
	logger.LogInfo(c.Request.Context(), message)
}

func logVideoMaterialProxyResponse(c *gin.Context, mode string, startedAt time.Time, modelName string, channel *model.Channel, resp *VideoMaterialProxyResponse, proxyErr *VideoMaterialProxyError, upstreamResponse string) {
	statusCode := 0
	errMessage := ""
	responseBody := ""
	if resp != nil {
		statusCode = resp.StatusCode
		responseBody = truncateVideoMaterialLogValue(string(resp.Body), videoMaterialLogBodyLimit)
	}
	if proxyErr != nil {
		statusCode = proxyErr.StatusCode
		errMessage = proxyErr.Message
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
	}
	message := fmt.Sprintf(
		"video_material_proxy_response request_id=%q mode=%q status_code=%d duration_ms=%d model=%q user_id=%d token_id=%d channel_id=%d channel_name=%q body=%s",
		c.GetString(common.RequestIdKey),
		mode,
		statusCode,
		time.Since(startedAt).Milliseconds(),
		modelName,
		c.GetInt("id"),
		c.GetInt("token_id"),
		channelID,
		channelName,
		logger.FormatPayloadForLog(responseBody),
	)
	if errMessage != "" {
		message += fmt.Sprintf(" error=%q", truncateVideoMaterialLogValue(errMessage, 512))
	}
	if strings.TrimSpace(upstreamResponse) != "" {
		message += " upstream_body=" + logger.FormatPayloadForLog(upstreamResponse)
	}
	if proxyErr != nil || statusCode >= http.StatusBadRequest {
		logger.LogWarn(c.Request.Context(), message)
		return
	}
	logger.LogInfo(c.Request.Context(), message)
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

func videoMaterialLogURI(c *gin.Context) string {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return ""
	}
	return c.Request.URL.RequestURI()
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
