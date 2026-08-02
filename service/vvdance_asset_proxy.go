package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	vvdancepkg "github.com/QuantumNous/new-api/pkg/vvdance"
	"github.com/gin-gonic/gin"
)

const (
	vvdanceAssetPath             = "/api/open/v1/local-assets"
	vvdanceAssetCapacityPath     = vvdanceAssetPath + "/capacity"
	vvdanceAssetPageSize         = 100
	vvdanceAssetMaxPages         = 100
	vvdanceAssetInitialPollDelay = 5 * time.Second
)

type vvdanceAssetClient struct {
	baseURL     string
	credentials vvdancepkg.Credentials
	httpClient  *http.Client
	now         func() time.Time
	channel     *model.Channel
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
	CreatedAt     string          `json:"createdAt,omitempty"`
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

type vvdanceAssetLogTargetContextKey struct{}
type vvdanceAssetListLogSummaryContextKey struct{}

type vvdanceAssetPollLogSummary struct {
	TargetRecordID string `json:"target_record_id"`
	Found          bool   `json:"found"`
	Status         string `json:"status"`
	AssetID        string `json:"asset_id"`
}

type vvdanceAssetListLogSummary struct {
	Purpose string `json:"purpose"`
	Items   int    `json:"items"`
	Total   int    `json:"total"`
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
	return &vvdanceAssetClient{baseURL: baseURL, credentials: credentials, httpClient: httpClient, now: time.Now, channel: channel}, nil
}

type vvdanceAssetDeleteError struct {
	cause          error
	statusCode     int
	responseBody   []byte
	outcomeUnknown bool
}

func (e *vvdanceAssetDeleteError) Error() string {
	if e == nil || e.cause == nil {
		return "upstream asset delete failed"
	}
	return e.cause.Error()
}

func (e *vvdanceAssetDeleteError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

func deleteVVDanceUpstreamAssets(ctx context.Context, client *vvdanceAssetClient, assetIDs []string) error {
	body, err := common.Marshal(dto.VVDanceAssetDeleteRequest{AssetIDs: assetIDs})
	if err != nil {
		return &vvdanceAssetDeleteError{cause: err}
	}
	statusCode, responseBody, err := client.do(ctx, http.MethodDelete, vvdanceAssetPath, nil, body)
	if err != nil {
		return &vvdanceAssetDeleteError{cause: err, outcomeUnknown: true}
	}
	// 删除接口必须幂等：上游已清理资源时，本地仍应完成软删除。
	if statusCode == http.StatusNotFound {
		return nil
	}
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return &vvdanceAssetDeleteError{
			cause:          fmt.Errorf("upstream HTTP %d", statusCode),
			statusCode:     statusCode,
			responseBody:   append([]byte(nil), responseBody...),
			outcomeUnknown: statusCode >= http.StatusInternalServerError,
		}
	}
	if statusCode == http.StatusNoContent {
		return nil
	}
	var response struct {
		Success      *bool `json:"success"`
		DeletedCount *int  `json:"deletedCount"`
		Data         struct {
			DeletedCount *int `json:"deletedCount"`
		} `json:"data"`
	}
	if err := common.Unmarshal(responseBody, &response); err != nil {
		return &vvdanceAssetDeleteError{cause: fmt.Errorf("invalid upstream asset delete response: %w", err), outcomeUnknown: true}
	}
	if response.Success != nil {
		if *response.Success {
			return nil
		}
		return &vvdanceAssetDeleteError{
			cause:        fmt.Errorf("upstream rejected asset delete"),
			statusCode:   statusCode,
			responseBody: append([]byte(nil), responseBody...),
		}
	}
	if response.DeletedCount == nil && response.Data.DeletedCount == nil {
		return &vvdanceAssetDeleteError{cause: fmt.Errorf("invalid upstream asset delete response"), outcomeUnknown: true}
	}
	return nil
}

// deleteLastVVDanceUpstreamAsset 删除上游列表中的最后一个可删除素材，为当前创建释放一个槽位。
// 该操作只由适配器确认的容量错误触发，并且调用方必须先持有渠道级租约。
func deleteLastVVDanceUpstreamAsset(ctx context.Context, client *vvdanceAssetClient) (string, error) {
	if client == nil {
		return "", fmt.Errorf("asset client is nil")
	}
	listCtx := context.WithValue(ctx, vvdanceAssetListLogSummaryContextKey{}, true)
	items, total, err := client.listAssetPage(listCtx, 1)
	if err != nil {
		return "", err
	}
	oldestAssetID, oldestCreatedAt := oldestReadyVVDanceAsset(items)
	if total > vvdanceAssetPageSize {
		lastPage := (total + vvdanceAssetPageSize - 1) / vvdanceAssetPageSize
		if lastPage > vvdanceAssetMaxPages {
			return "", fmt.Errorf("asset list exceeded pagination safety limit")
		}
		for page := lastPage; page > 1; page-- {
			items, _, err = client.listAssetPage(listCtx, page)
			if err != nil {
				return "", err
			}
			candidateID, candidateCreatedAt := oldestReadyVVDanceAsset(items)
			if candidateID == "" {
				continue
			}
			if oldestAssetID == "" || candidateCreatedAt == "" || oldestCreatedAt == "" || candidateCreatedAt < oldestCreatedAt {
				oldestAssetID = candidateID
				oldestCreatedAt = candidateCreatedAt
			}
			break
		}
	}
	if oldestAssetID == "" {
		return "", fmt.Errorf("upstream asset list has no deletable asset")
	}
	if err := deleteVVDanceUpstreamAssets(ctx, client, []string{oldestAssetID}); err != nil {
		return "", err
	}
	return oldestAssetID, nil
}

func (c *vvdanceAssetClient) listAssetPage(ctx context.Context, page int) ([]vvdanceUpstreamAsset, int, error) {
	query := url.Values{
		"page":     {strconv.Itoa(page)},
		"pageSize": {strconv.Itoa(vvdanceAssetPageSize)},
	}
	statusCode, responseBody, err := c.do(ctx, http.MethodGet, vvdanceAssetPath, query, nil)
	if err != nil {
		return nil, 0, err
	}
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return nil, 0, fmt.Errorf("upstream list HTTP %d", statusCode)
	}
	if !vvdanceResponseSucceeded(responseBody) {
		return nil, 0, fmt.Errorf("upstream rejected asset list")
	}
	return parseVVDanceListResponse(responseBody)
}

func oldestReadyVVDanceAsset(items []vvdanceUpstreamAsset) (string, string) {
	assetID := ""
	createdAt := ""
	for i := range items {
		candidateID := strings.TrimSpace(items[i].AssetID)
		status := strings.TrimSpace(items[i].Status)
		if candidateID == "" || (status != "" && normalizeVVDanceAssetStatus(status) != model.VideoAssetStatusCompleted) {
			continue
		}
		candidateCreatedAt := strings.TrimSpace(items[i].CreatedAt)
		if assetID == "" || candidateCreatedAt == "" || createdAt == "" || candidateCreatedAt < createdAt {
			assetID = candidateID
			createdAt = candidateCreatedAt
		}
	}
	return assetID, createdAt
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
	upstreamCall := beginUnifiedVideoMaterialUpstreamCall(ctx, c.channel, model.VideoAssetProviderVVDance, method, requestURL, body)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		upstreamCall.finish(ctx, 0, nil, err)
		return 0, nil, err
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(resp.Body)
	logResponseBody := responseBody
	if err == nil {
		logResponseBody = vvdanceAssetResponseBodyForLog(ctx, method, path, resp.StatusCode, responseBody)
	}
	upstreamCall.finish(ctx, resp.StatusCode, logResponseBody, err)
	return resp.StatusCode, responseBody, err
}

func (c *vvdanceAssetClient) findByRecordID(ctx context.Context, recordID, displayName string) (*vvdanceUpstreamAsset, []byte, error) {
	// 业务仍接收完整响应；上下文只让上游日志聚焦本次轮询的目标素材，避免重复打印整页列表。
	ctx = context.WithValue(ctx, vvdanceAssetLogTargetContextKey{}, strings.TrimSpace(recordID))
	// 名称查询只用于缩小结果集，未命中时仍按稳定记录 ID 回退扫描全部分页。
	if strings.TrimSpace(displayName) != "" {
		asset, raw, err := c.scanAssetPages(ctx, recordID, strings.TrimSpace(displayName))
		if err != nil || asset != nil {
			return asset, raw, err
		}
	}
	return c.scanAssetPages(ctx, recordID, "")
}

func vvdanceAssetResponseBodyForLog(ctx context.Context, method, path string, statusCode int, body []byte) []byte {
	if ctx == nil || method != http.MethodGet || path != vvdanceAssetPath || statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return body
	}
	if summarize, _ := ctx.Value(vvdanceAssetListLogSummaryContextKey{}).(bool); summarize {
		items, total, err := parseVVDanceListResponse(body)
		if err != nil {
			return body
		}
		logBody, err := common.Marshal(vvdanceAssetListLogSummary{
			Purpose: "capacity_cleanup",
			Items:   len(items),
			Total:   total,
		})
		if err == nil {
			return logBody
		}
	}
	targetRecordID, _ := ctx.Value(vvdanceAssetLogTargetContextKey{}).(string)
	targetRecordID = strings.TrimSpace(targetRecordID)
	if targetRecordID == "" || !vvdanceResponseSucceeded(body) {
		return body
	}
	items, _, err := parseVVDanceListResponse(body)
	if err != nil {
		return body
	}
	summary := vvdanceAssetPollLogSummary{TargetRecordID: targetRecordID}
	for i := range items {
		if items[i].ID != targetRecordID && (items[i].ID != "" || items[i].AssetID != targetRecordID) {
			continue
		}
		summary.Found = true
		summary.Status = strings.TrimSpace(items[i].Status)
		summary.AssetID = strings.TrimSpace(items[i].AssetID)
		break
	}
	logBody, err := common.Marshal(summary)
	if err != nil {
		return body
	}
	return logBody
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
	return GetRequestAutoGroups(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup))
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
