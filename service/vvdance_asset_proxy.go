package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	vvdancepkg "github.com/QuantumNous/new-api/pkg/vvdance"
	"github.com/gin-gonic/gin"
)

const (
	vvdanceAssetPath             = "/api/open/v1/local-assets"
	vvdanceAssetCapacityPath     = vvdanceAssetPath + "/capacity"
	vvdanceAssetPageSize         = 100
	vvdanceAssetMaxPages         = 100
	vvdanceAssetMaxDeleteItems   = 100
	vvdanceAssetDefaultWaitMS    = 3000
	vvdanceAssetDefaultPollMS    = 500
	vvdanceAssetInitialPollDelay = 5 * time.Second
)

type VVDanceAssetError struct {
	Code       string
	Message    string
	StatusCode int
	Cause      error
}

func (e *VVDanceAssetError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

type vvdanceAssetClient struct {
	baseURL     string
	credentials vvdancepkg.Credentials
	httpClient  *http.Client
	now         func() time.Time
}

type vvdanceUpstreamAsset struct {
	ID            string          `json:"id"`
	AssetID       string          `json:"assetId"`
	AssetURL      string          `json:"assetUrl"`
	Name          string          `json:"name"`
	Kind          string          `json:"kind"`
	ImageCategory string          `json:"imageCategory"`
	MimeType      string          `json:"mimeType"`
	Status        string          `json:"status"`
	Error         json.RawMessage `json:"error"`
}

type vvdanceCreateEnvelope struct {
	ID            string               `json:"id"`
	AssetID       string               `json:"assetId"`
	AssetURL      string               `json:"assetUrl"`
	Name          string               `json:"name"`
	Kind          string               `json:"kind"`
	ImageCategory string               `json:"imageCategory"`
	MimeType      string               `json:"mimeType"`
	Status        string               `json:"status"`
	Asset         vvdanceUpstreamAsset `json:"asset"`
	Data          struct {
		Asset vvdanceUpstreamAsset `json:"asset"`
	} `json:"data"`
}

type vvdanceListEnvelope struct {
	Items []vvdanceUpstreamAsset `json:"items"`
	Total int                    `json:"total"`
	Data  struct {
		Items      []vvdanceUpstreamAsset `json:"items"`
		Total      int                    `json:"total"`
		Pagination struct {
			Total int `json:"total"`
		} `json:"pagination"`
	} `json:"data"`
}

type vvdanceMatchedAsset struct {
	asset vvdanceUpstreamAsset
	raw   []byte
}

func SelectVVDanceAssetChannel(c *gin.Context) (*model.Channel, *VVDanceAssetError) {
	groups := vvdanceAssetCandidateGroups(c)
	allCandidates := make(map[int]*model.Channel)
	for _, group := range groups {
		channels, err := model.GetChannelsByTypeAndGroup(constant.ChannelTypeVVDance, group)
		if err != nil {
			return nil, newVVDanceAssetError("asset_channel_unavailable", "当前分组的素材渠道暂不可用，请联系平台运营检查配置。", http.StatusServiceUnavailable, err)
		}
		for _, channel := range channels {
			allCandidates[channel.Id] = channel
		}
	}

	available := make([]*model.Channel, 0, len(allCandidates))
	for _, channel := range allCandidates {
		if channel.Status != common.ChannelStatusEnabled || channel.ChannelInfo.IsMultiKey || strings.TrimSpace(channel.GetBaseURL()) == "" {
			continue
		}
		if _, err := vvdancepkg.ParseCredentials(channel.Key); err != nil {
			continue
		}
		available = append(available, channel)
	}
	sort.Slice(available, func(i, j int) bool { return available[i].Id < available[j].Id })

	var selectionErr *VVDanceAssetError
	switch {
	case len(allCandidates) == 0:
		selectionErr = newVVDanceAssetError("asset_channel_not_configured", "当前分组未配置素材渠道，请联系平台运营检查分组配置。", http.StatusServiceUnavailable, nil)
	case len(available) == 0:
		selectionErr = newVVDanceAssetError("asset_channel_unavailable", "当前分组的素材渠道暂不可用，请联系平台运营检查配置。", http.StatusServiceUnavailable, nil)
	case len(available) > 1:
		selectionErr = newVVDanceAssetError("asset_channel_ambiguous", "当前分组存在多个 channel，无法确定目标素材库，请联系平台运营检查分组配置。", http.StatusConflict, nil)
	default:
		return available[0], nil
	}

	ids := make([]int, 0, len(allCandidates))
	statuses := make([]string, 0, len(allCandidates))
	for id, channel := range allCandidates {
		ids = append(ids, id)
		statuses = append(statuses, fmt.Sprintf("%d:%d", id, channel.Status))
	}
	sort.Ints(ids)
	sort.Strings(statuses)
	logger.LogWarn(c.Request.Context(), fmt.Sprintf(
		"asset channel selection failed code=%s trace_id=%s token_id=%d groups=%q candidate_ids=%v candidate_statuses=%v",
		selectionErr.Code, c.GetString(common.RequestIdKey), c.GetInt("token_id"), groups, ids, statuses,
	))
	return nil, selectionErr
}

func CreateVVDanceAsset(c *gin.Context, req dto.VVDanceAssetCreateRequest) (*model.VideoAsset, int, *VVDanceAssetError) {
	if err := validateVVDanceAssetCreateRequest(req); err != nil {
		return nil, 0, newVVDanceAssetError("invalid_request", err.Error(), http.StatusBadRequest, err)
	}
	channel, selectionErr := SelectVVDanceAssetChannel(c)
	if selectionErr != nil {
		return nil, 0, selectionErr
	}
	client, err := newVVDanceAssetClient(channel)
	if err != nil {
		return nil, 0, newVVDanceAssetError("asset_channel_unavailable", "当前分组的素材渠道暂不可用，请联系平台运营检查配置。", http.StatusServiceUnavailable, err)
	}

	asset := &model.VideoAsset{
		PublicAssetID: model.NewVideoAssetID(),
		UserID:        c.GetInt("id"),
		TokenID:       c.GetInt("token_id"),
		ChannelID:     channel.Id,
		Provider:      model.VideoAssetProviderVVDance,
		AssetType:     strings.ToLower(strings.TrimSpace(req.Kind)),
		Status:        "pending",
		DisplayName:   strings.TrimSpace(req.Name),
		MimeType:      strings.TrimSpace(req.MimeType),
		ImageCategory: strings.TrimSpace(req.ImageCategory),
		SourceURL:     safeVVDanceAssetSourceURL(req.URL),
		NextPollAt:    common.GetTimestamp() + int64(vvdanceAssetInitialPollDelay.Seconds()),
	}
	if err := model.InsertVideoAsset(asset); err != nil {
		return nil, 0, newVVDanceAssetError("asset_create_failed", "素材创建失败，请稍后重试。", http.StatusInternalServerError, err)
	}

	body, err := common.Marshal(req)
	if err != nil {
		_, _ = model.FailVVDanceVideoAsset(asset.ID, "request serialization failed", "")
		return nil, 0, newVVDanceAssetError("asset_create_failed", "素材创建失败，请稍后重试。", http.StatusInternalServerError, err)
	}
	statusCode, responseBody, err := client.do(c.Request.Context(), http.MethodPost, vvdanceAssetPath, nil, body)
	if err != nil {
		// 创建请求可能已经被上游接收，没有记录 ID 时禁止自动重试 POST。
		_, _ = model.FailVVDanceVideoAsset(asset.ID, "create result unknown", "")
		logger.LogWarn(c.Request.Context(), fmt.Sprintf("asset create result unknown trace_id=%s token_id=%d channel_id=%d public_asset_id=%s err=%v", c.GetString(common.RequestIdKey), asset.TokenID, channel.Id, asset.PublicAssetID, err))
		return nil, 0, newVVDanceAssetError("asset_create_result_unknown", "素材创建结果未知，请勿立即重复上传，请联系平台运营并提供请求时间或请求 ID。", http.StatusBadGateway, err)
	}
	asset.RawResponse = string(responseBody)
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		_, _ = model.FailVVDanceVideoAsset(asset.ID, fmt.Sprintf("upstream rejected create with HTTP %d", statusCode), string(responseBody))
		return nil, 0, newVVDanceAssetError("asset_create_failed", "素材创建失败，请检查请求参数后重试。", http.StatusBadGateway, fmt.Errorf("upstream HTTP %d", statusCode))
	}
	if !vvdanceResponseSucceeded(responseBody) {
		_, _ = model.FailVVDanceVideoAsset(asset.ID, "upstream rejected create", string(responseBody))
		return nil, 0, newVVDanceAssetError("asset_create_failed", "素材创建失败，请检查请求参数后重试。", http.StatusBadGateway, fmt.Errorf("upstream rejected asset create"))
	}

	upstreamAsset, err := parseVVDanceCreateResponse(responseBody)
	if err == nil && upstreamAsset.ID == "" && upstreamAsset.AssetID == "" {
		err = fmt.Errorf("create response missing asset identity")
	}
	if err != nil {
		_, _ = model.FailVVDanceVideoAsset(asset.ID, "create response missing asset identity", string(responseBody))
		logger.LogWarn(c.Request.Context(), fmt.Sprintf("asset create response invalid trace_id=%s token_id=%d channel_id=%d public_asset_id=%s err=%v", c.GetString(common.RequestIdKey), asset.TokenID, channel.Id, asset.PublicAssetID, err))
		return nil, 0, newVVDanceAssetError("asset_create_result_unknown", "素材创建结果未知，请勿立即重复上传，请联系平台运营并提供请求时间或请求 ID。", http.StatusBadGateway, err)
	}
	asset.UpstreamRecordID = upstreamAsset.ID
	if asset.UpstreamRecordID == "" {
		asset.UpstreamRecordID = upstreamAsset.AssetID
	}
	if upstreamAsset.AssetID != "" && normalizeVVDanceAssetStatus(upstreamAsset.Status) != "failed" {
		asset.UpstreamAssetID = upstreamAsset.AssetID
		asset.UpstreamAssetURL = upstreamAsset.AssetURL
		if asset.UpstreamAssetURL == "" {
			asset.UpstreamAssetURL = model.VideoAssetURLPrefix + upstreamAsset.AssetID
		}
		asset.Status = "completed"
		_, err = model.CompleteVVDanceVideoAsset(asset.ID, asset.UpstreamAssetID, asset.UpstreamAssetURL, string(responseBody))
		if err != nil {
			return nil, 0, newVVDanceAssetError("asset_create_save_failed", "素材状态保存失败，请联系平台运营。", http.StatusInternalServerError, err)
		}
		return asset, http.StatusCreated, nil
	}
	if normalizeVVDanceAssetStatus(upstreamAsset.Status) == "failed" {
		asset.Status = "failed"
		asset.Error = upstreamAsset.errorMessage()
		if asset.Error == "" {
			asset.Error = "asset processing failed"
		}
		_, err = model.FailVVDanceVideoAsset(asset.ID, asset.Error, string(responseBody))
		if err != nil {
			return nil, 0, newVVDanceAssetError("asset_create_save_failed", "素材状态保存失败，请联系平台运营。", http.StatusInternalServerError, err)
		}
		return asset, http.StatusCreated, nil
	}
	if err := model.UpdateVVDanceVideoAssetPending(asset.ID, asset.UpstreamRecordID, string(responseBody), common.GetTimestamp()); err != nil {
		return nil, 0, newVVDanceAssetError("asset_create_save_failed", "素材状态保存失败，请联系平台运营。", http.StatusInternalServerError, err)
	}

	waitDuration := time.Duration(common.GetEnvOrDefault("VVDANCE_ASSET_SYNC_WAIT_MILLISECONDS", vvdanceAssetDefaultWaitMS)) * time.Millisecond
	pollInterval := time.Duration(common.GetEnvOrDefault("VVDANCE_ASSET_SYNC_POLL_MILLISECONDS", vvdanceAssetDefaultPollMS)) * time.Millisecond
	if waitDuration > 0 && pollInterval > 0 {
		deadline := time.Now().Add(waitDuration)
		for {
			matched, pollErr := pollOneVVDanceAsset(c.Request.Context(), client, asset)
			if pollErr != nil {
				break
			}
			if matched && asset.Status != "pending" {
				return asset, http.StatusCreated, nil
			}
			if time.Now().Add(pollInterval).After(deadline) {
				break
			}
			timer := time.NewTimer(pollInterval)
			select {
			case <-c.Request.Context().Done():
				timer.Stop()
				_ = model.RescheduleVVDanceVideoAsset(asset.ID, common.GetTimestamp()+int64(vvdanceAssetInitialPollDelay.Seconds()), "")
				return asset, http.StatusAccepted, nil
			case <-timer.C:
			}
		}
	}
	_ = model.RescheduleVVDanceVideoAsset(asset.ID, common.GetTimestamp()+int64(vvdanceAssetInitialPollDelay.Seconds()), "")
	return asset, http.StatusAccepted, nil
}

func ListVVDanceAssets(c *gin.Context, page, pageSize int, query, kind, status string) ([]*model.VideoAsset, int64, *model.Channel, *VVDanceAssetError) {
	channel, selectionErr := SelectVVDanceAssetChannel(c)
	if selectionErr != nil {
		return nil, 0, nil, selectionErr
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > vvdanceAssetPageSize {
		pageSize = vvdanceAssetPageSize
	}
	status = normalizeLocalVVDanceAssetFilter(status)
	assets, total, err := model.ListVideoAssets(model.VideoAssetListQuery{
		TokenID:   c.GetInt("token_id"),
		ChannelID: channel.Id,
		Query:     strings.TrimSpace(query),
		Kind:      strings.ToLower(strings.TrimSpace(kind)),
		Status:    status,
		Offset:    (page - 1) * pageSize,
		Limit:     pageSize,
	})
	if err != nil {
		return nil, 0, nil, newVVDanceAssetError("asset_list_failed", "素材列表查询失败，请稍后重试。", http.StatusInternalServerError, err)
	}
	return assets, total, channel, nil
}

func DeleteVVDanceAssets(c *gin.Context, requestedIDs []string) (int, *VVDanceAssetError) {
	channel, selectionErr := SelectVVDanceAssetChannel(c)
	if selectionErr != nil {
		return 0, selectionErr
	}
	publicIDs := normalizeVVDancePublicAssetIDs(requestedIDs)
	if len(publicIDs) == 0 || len(publicIDs) > vvdanceAssetMaxDeleteItems {
		return 0, newVVDanceAssetError("invalid_request", "assetIds 必须包含 1 到 100 个素材 ID。", http.StatusBadRequest, nil)
	}
	assets, err := model.GetVideoAssetsByTokenAndPublicIDs(c.GetInt("token_id"), publicIDs)
	if err != nil {
		return 0, newVVDanceAssetError("asset_delete_failed", "素材删除失败，请稍后重试。", http.StatusInternalServerError, err)
	}
	if len(assets) != len(publicIDs) {
		return 0, newVVDanceAssetError("asset_not_found", "一个或多个素材不存在或无权访问。", http.StatusNotFound, nil)
	}
	deleteCountsByUpstreamID := make(map[string]int, len(assets))
	for _, asset := range assets {
		if asset.ChannelID != channel.Id {
			return 0, newVVDanceAssetError("asset_not_found", "一个或多个素材不存在或无权访问。", http.StatusNotFound, nil)
		}
		if asset.DeletedAt != 0 || asset.Status == "deleted" {
			continue
		}
		if asset.Status != "completed" || strings.TrimSpace(asset.UpstreamAssetID) == "" {
			return 0, newVVDanceAssetError("asset_not_ready", "一个或多个素材尚未处理完成，暂时无法删除。", http.StatusConflict, nil)
		}
		deleteCountsByUpstreamID[asset.UpstreamAssetID]++
	}

	physicalAssetIDs := make([]string, 0, len(deleteCountsByUpstreamID))
	for upstreamAssetID, deleteCount := range deleteCountsByUpstreamID {
		// 内容去重可能让多个平台素材映射同一个上游 ID，仅在本批次覆盖全部有效映射时物理删除。
		count, countErr := model.CountActiveVVDanceAssetMappings(channel.Id, upstreamAssetID)
		if countErr != nil {
			return 0, newVVDanceAssetError("asset_delete_failed", "素材删除失败，请稍后重试。", http.StatusInternalServerError, countErr)
		}
		if count > int64(deleteCount) {
			continue
		}
		physicalAssetIDs = append(physicalAssetIDs, upstreamAssetID)
	}
	sort.Strings(physicalAssetIDs)

	if len(physicalAssetIDs) > 0 {
		client, clientErr := newVVDanceAssetClient(channel)
		if clientErr != nil {
			return 0, newVVDanceAssetError("asset_channel_unavailable", "当前分组的素材渠道暂不可用，请联系平台运营检查配置。", http.StatusServiceUnavailable, clientErr)
		}
		body, marshalErr := common.Marshal(dto.VVDanceAssetDeleteRequest{AssetIDs: physicalAssetIDs})
		if marshalErr != nil {
			return 0, newVVDanceAssetError("asset_delete_failed", "素材删除失败，请稍后重试。", http.StatusInternalServerError, marshalErr)
		}
		statusCode, responseBody, requestErr := client.do(c.Request.Context(), http.MethodDelete, vvdanceAssetPath, nil, body)
		validResponse := statusCode == http.StatusNoContent
		if !validResponse && statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
			var response struct {
				Success      *bool `json:"success"`
				DeletedCount *int  `json:"deletedCount"`
				Data         struct {
					DeletedCount *int `json:"deletedCount"`
				} `json:"data"`
			}
			if unmarshalErr := common.Unmarshal(responseBody, &response); unmarshalErr == nil {
				if response.Success != nil {
					validResponse = *response.Success
				} else {
					validResponse = response.DeletedCount != nil || response.Data.DeletedCount != nil
				}
			}
		}
		if requestErr != nil || statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices || !validResponse {
			if requestErr == nil {
				if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
					requestErr = fmt.Errorf("upstream rejected asset delete")
				} else {
					requestErr = fmt.Errorf("upstream HTTP %d", statusCode)
				}
			}
			return 0, newVVDanceAssetError("asset_delete_failed", "素材删除失败，请稍后重试。", http.StatusBadGateway, requestErr)
		}
	}
	if err := model.MarkVVDanceVideoAssetsDeleted(c.GetInt("token_id"), publicIDs); err != nil {
		return 0, newVVDanceAssetError("asset_delete_save_failed", "素材删除状态保存失败，请联系平台运营。", http.StatusInternalServerError, err)
	}
	return len(publicIDs), nil
}

func newVVDanceAssetClient(channel *model.Channel) (*vvdanceAssetClient, error) {
	if channel == nil || channel.Type != constant.ChannelTypeVVDance {
		return nil, fmt.Errorf("invalid asset channel")
	}
	credentials, err := vvdancepkg.ParseCredentials(channel.Key)
	if err != nil {
		return nil, err
	}
	baseURL := strings.TrimRight(strings.TrimSpace(channel.GetBaseURL()), "/")
	if baseURL == "" {
		return nil, fmt.Errorf("asset channel base URL is empty")
	}
	httpClient, err := GetHttpClientWithProxy(channel.GetSetting().Proxy)
	if err != nil {
		return nil, err
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &vvdanceAssetClient{baseURL: baseURL, credentials: credentials, httpClient: httpClient, now: time.Now}, nil
}

// CheckVVDanceAssetChannel 使用账号级容量接口校验 Base URL、API Key、API Secret 和 HMAC 配置。
// 该能力只供管理员渠道测试使用，不向普通令牌暴露共享账号容量。
func CheckVVDanceAssetChannel(ctx context.Context, channel *model.Channel) error {
	client, err := newVVDanceAssetClient(channel)
	if err != nil {
		return err
	}
	statusCode, body, err := client.do(ctx, http.MethodGet, vvdanceAssetCapacityPath, nil, nil)
	if err != nil {
		return err
	}
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("asset capacity check returned HTTP %d", statusCode)
	}
	var response struct {
		Success *bool `json:"success"`
		Used    *int  `json:"used"`
		Limit   *int  `json:"limit"`
		Data    struct {
			Used  *int `json:"used"`
			Limit *int `json:"limit"`
		} `json:"data"`
	}
	if err := common.Unmarshal(body, &response); err != nil {
		return fmt.Errorf("invalid asset capacity response: %w", err)
	}
	if response.Success != nil && !*response.Success {
		return fmt.Errorf("asset capacity check was rejected")
	}
	if response.Limit == nil && response.Data.Limit == nil {
		return fmt.Errorf("invalid asset capacity response: capacity is missing")
	}
	return nil
}

func (c *vvdanceAssetClient) do(ctx context.Context, method, path string, query url.Values, body []byte) (int, []byte, error) {
	requestURL := c.baseURL + path
	if len(query) > 0 {
		requestURL += "?" + query.Encode()
	}
	timestamp := strconv.FormatInt(c.now().UnixMilli(), 10)
	req, err := http.NewRequestWithContext(ctx, method, requestURL, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-API-Key", c.credentials.APIKey)
	req.Header.Set("X-Timestamp", timestamp)
	req.Header.Set("X-Signature", vvdancepkg.Sign(c.credentials.APISecret, method, path, timestamp, body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(resp.Body)
	return resp.StatusCode, responseBody, err
}

func (c *vvdanceAssetClient) findByRecordID(ctx context.Context, recordID, displayName string) (*vvdanceUpstreamAsset, []byte, error) {
	// 名称查询只用于缩小结果集，未命中时仍按稳定记录 ID 回退扫描全部分页。
	if strings.TrimSpace(displayName) != "" {
		asset, raw, err := c.scanAssetPages(ctx, recordID, strings.TrimSpace(displayName))
		if err != nil || asset != nil {
			return asset, raw, err
		}
	}
	return c.scanAssetPages(ctx, recordID, "")
}

func (c *vvdanceAssetClient) scanAssetPages(ctx context.Context, recordID, queryText string) (*vvdanceUpstreamAsset, []byte, error) {
	for page := 1; page <= vvdanceAssetMaxPages; page++ {
		query := url.Values{
			"page":     {strconv.Itoa(page)},
			"pageSize": {strconv.Itoa(vvdanceAssetPageSize)},
		}
		if queryText != "" {
			query.Set("q", queryText)
		}
		statusCode, body, err := c.do(ctx, http.MethodGet, vvdanceAssetPath, query, nil)
		if err != nil {
			return nil, nil, err
		}
		if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
			return nil, body, fmt.Errorf("upstream list HTTP %d", statusCode)
		}
		if !vvdanceResponseSucceeded(body) {
			return nil, body, fmt.Errorf("upstream rejected asset list")
		}
		items, total, err := parseVVDanceListResponse(body)
		if err != nil {
			return nil, body, err
		}
		for i := range items {
			if items[i].ID == recordID || (items[i].ID == "" && items[i].AssetID == recordID) {
				matchedBody, marshalErr := common.Marshal(items[i])
				if marshalErr != nil {
					return nil, body, marshalErr
				}
				return &items[i], matchedBody, nil
			}
		}
		if len(items) < vvdanceAssetPageSize || (total > 0 && page*vvdanceAssetPageSize >= total) {
			return nil, body, nil
		}
	}
	return nil, nil, fmt.Errorf("asset list exceeded pagination safety limit")
}

func (c *vvdanceAssetClient) findByRecordIDs(ctx context.Context, recordIDs map[string]struct{}) (map[string]vvdanceMatchedAsset, error) {
	matches := make(map[string]vvdanceMatchedAsset, len(recordIDs))
	if len(recordIDs) == 0 {
		return matches, nil
	}
	for page := 1; page <= vvdanceAssetMaxPages; page++ {
		query := url.Values{
			"page":     {strconv.Itoa(page)},
			"pageSize": {strconv.Itoa(vvdanceAssetPageSize)},
		}
		statusCode, body, err := c.do(ctx, http.MethodGet, vvdanceAssetPath, query, nil)
		if err != nil {
			return nil, err
		}
		if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
			return nil, fmt.Errorf("upstream list HTTP %d", statusCode)
		}
		if !vvdanceResponseSucceeded(body) {
			return nil, fmt.Errorf("upstream rejected asset list")
		}
		items, total, err := parseVVDanceListResponse(body)
		if err != nil {
			return nil, err
		}
		for i := range items {
			recordID := items[i].ID
			if recordID == "" {
				recordID = items[i].AssetID
			}
			if _, wanted := recordIDs[recordID]; !wanted {
				continue
			}
			raw, marshalErr := common.Marshal(items[i])
			if marshalErr != nil {
				return nil, marshalErr
			}
			matches[recordID] = vvdanceMatchedAsset{asset: items[i], raw: raw}
		}
		if len(matches) == len(recordIDs) || len(items) < vvdanceAssetPageSize || (total > 0 && page*vvdanceAssetPageSize >= total) {
			return matches, nil
		}
	}
	return nil, fmt.Errorf("asset list exceeded pagination safety limit")
}

func pollOneVVDanceAsset(ctx context.Context, client *vvdanceAssetClient, asset *model.VideoAsset) (bool, error) {
	upstreamAsset, raw, err := client.findByRecordID(ctx, asset.UpstreamRecordID, asset.DisplayName)
	if err != nil {
		return false, err
	}
	if upstreamAsset == nil {
		return false, nil
	}
	return applyVVDanceAssetPollResult(asset, upstreamAsset, raw)
}

func applyVVDanceAssetPollResult(asset *model.VideoAsset, upstreamAsset *vvdanceUpstreamAsset, raw []byte) (bool, error) {
	status := normalizeVVDanceAssetStatus(upstreamAsset.Status)
	switch status {
	case "completed":
		if upstreamAsset.AssetID == "" {
			return true, fmt.Errorf("ready asset is missing assetId")
		}
		assetURL := upstreamAsset.AssetURL
		if assetURL == "" {
			assetURL = model.VideoAssetURLPrefix + upstreamAsset.AssetID
		}
		updated, updateErr := model.CompleteVVDanceVideoAsset(asset.ID, upstreamAsset.AssetID, assetURL, string(raw))
		if updateErr != nil {
			return true, updateErr
		}
		if updated {
			asset.Status = "completed"
			asset.UpstreamAssetID = upstreamAsset.AssetID
			asset.UpstreamAssetURL = assetURL
			asset.RawResponse = string(raw)
		}
		return true, nil
	case "failed":
		message := upstreamAsset.errorMessage()
		if message == "" {
			message = "asset processing failed"
		}
		updated, updateErr := model.FailVVDanceVideoAsset(asset.ID, message, string(raw))
		if updateErr != nil {
			return true, updateErr
		}
		if updated {
			asset.Status = "failed"
			asset.Error = message
			asset.RawResponse = string(raw)
		}
		return true, nil
	default:
		return true, nil
	}
}

func parseVVDanceCreateResponse(body []byte) (vvdanceUpstreamAsset, error) {
	var response vvdanceCreateEnvelope
	if err := common.Unmarshal(body, &response); err != nil {
		return vvdanceUpstreamAsset{}, err
	}
	if response.Data.Asset.ID != "" || response.Data.Asset.AssetID != "" {
		return response.Data.Asset, nil
	}
	if response.Asset.ID != "" || response.Asset.AssetID != "" {
		return response.Asset, nil
	}
	return vvdanceUpstreamAsset{
		ID:            response.ID,
		AssetID:       response.AssetID,
		AssetURL:      response.AssetURL,
		Name:          response.Name,
		Kind:          response.Kind,
		ImageCategory: response.ImageCategory,
		MimeType:      response.MimeType,
		Status:        response.Status,
	}, nil
}

func parseVVDanceListResponse(body []byte) ([]vvdanceUpstreamAsset, int, error) {
	var response vvdanceListEnvelope
	if err := common.Unmarshal(body, &response); err != nil {
		return nil, 0, err
	}
	if response.Data.Items != nil {
		total := response.Data.Total
		if total == 0 {
			total = response.Data.Pagination.Total
		}
		return response.Data.Items, total, nil
	}
	return response.Items, response.Total, nil
}

func (a vvdanceUpstreamAsset) errorMessage() string {
	if len(a.Error) == 0 || string(a.Error) == "null" {
		return ""
	}
	var message string
	if common.Unmarshal(a.Error, &message) == nil {
		return strings.TrimSpace(message)
	}
	var detail struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if common.Unmarshal(a.Error, &detail) != nil {
		return ""
	}
	message = strings.TrimSpace(detail.Message)
	if code := strings.TrimSpace(detail.Code); code != "" {
		if message != "" {
			return code + ": " + message
		}
		return code
	}
	return message
}

func vvdanceResponseSucceeded(body []byte) bool {
	var envelope struct {
		Success *bool `json:"success"`
	}
	if common.Unmarshal(body, &envelope) != nil || envelope.Success == nil {
		return true
	}
	return *envelope.Success
}

func validateVVDanceAssetCreateRequest(req dto.VVDanceAssetCreateRequest) error {
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind != "image" && kind != "video" && kind != "audio" {
		return fmt.Errorf("kind must be image, video, or audio")
	}
	if strings.TrimSpace(req.URL) == "" {
		return fmt.Errorf("url is required")
	}
	if utf8.RuneCountInString(strings.TrimSpace(req.Name)) > 255 {
		return fmt.Errorf("name cannot exceed 255 characters")
	}
	if req.ImageCategory != "" && req.ImageCategory != "image_people" && req.ImageCategory != "image_environment" {
		return fmt.Errorf("imageCategory is invalid")
	}
	if kind != "image" && strings.TrimSpace(req.ImageCategory) != "" {
		return fmt.Errorf("imageCategory is only valid for image assets")
	}
	return nil
}

func vvdanceAssetCandidateGroups(c *gin.Context) []string {
	usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if usingGroup == "" {
		usingGroup = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	}
	if usingGroup != "auto" {
		if usingGroup == "" {
			return nil
		}
		return []string{usingGroup}
	}
	return GetUserAutoGroup(common.GetContextKeyString(c, constant.ContextKeyUserGroup))
}

func normalizeVVDanceAssetStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ready", "completed", "succeeded", "success":
		return "completed"
	case "failed", "error", "rejected", "expired":
		return "failed"
	default:
		return "pending"
	}
}

func normalizeLocalVVDanceAssetFilter(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ready", "completed":
		return "completed"
	case "pending", "failed":
		return strings.ToLower(strings.TrimSpace(status))
	default:
		return ""
	}
}

func safeVVDanceAssetSourceURL(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(strings.ToLower(value), "data:") {
		return ""
	}
	return value
}

func normalizeVVDancePublicAssetIDs(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = model.NormalizeVideoAssetID(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func newVVDanceAssetError(code, message string, statusCode int, cause error) *VVDanceAssetError {
	return &VVDanceAssetError{Code: code, Message: message, StatusCode: statusCode, Cause: cause}
}
