package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

const (
	VideoAssetAdapterXingyunTC       = "xingyun_tc"
	videoAssetDefaultTimeout         = 30 * time.Second
	videoAssetPublicIDInsertAttempts = 3
)

type VideoAssetCreateResult struct {
	Status           string
	AssetType        string
	UpstreamAssetID  string
	UpstreamAssetURL string
	RawResponse      []byte
	Error            string
}

type VideoAssetAdapter interface {
	Create(ctx context.Context, req dto.VideoAssetCreateRequest) (*VideoAssetCreateResult, error)
}

func CreateVideoAsset(c *gin.Context, req dto.VideoAssetCreateRequest) (*model.VideoAsset, error) {
	req.Model = strings.TrimSpace(req.Model)
	if req.Model == "" {
		return nil, fmt.Errorf("model is required")
	}
	if req.AssetType == "" {
		req.AssetType = "Image"
	}
	if len(req.SourceURLs()) == 0 {
		return nil, fmt.Errorf("url is required")
	}
	if !TokenCanUseModel(c, req.Model) {
		return nil, fmt.Errorf("token is not allowed to use model %s", req.Model)
	}

	channel, selectGroup, err := SelectVideoAssetChannel(c, req.Model)
	if err != nil {
		return nil, err
	}
	if channel == nil {
		return nil, fmt.Errorf("no available asset upload channel for model %s in group %s", req.Model, selectGroup)
	}

	setting := channel.GetSetting()
	adapterName := strings.TrimSpace(setting.AssetAdapter)
	adapter, err := NewVideoAssetAdapter(adapterName, channel, setting)
	if err != nil {
		return nil, err
	}

	key, _, apiErr := channel.GetNextEnabledKey()
	if apiErr != nil {
		return nil, apiErr
	}
	if keyed, ok := adapter.(interface{ SetAPIKey(string) }); ok {
		keyed.SetAPIKey(key)
	}

	result, err := adapter.Create(c.Request.Context(), req)
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, fmt.Errorf("asset adapter returned nil result")
	}
	if result.Status == "" {
		result.Status = "completed"
	}

	asset := &model.VideoAsset{
		UserID:           c.GetInt("id"),
		TokenID:          c.GetInt("token_id"),
		Model:            req.Model,
		ModelFamily:      videoAssetModelFamily(req.Model),
		ChannelID:        channel.Id,
		Provider:         adapterName,
		AssetType:        result.AssetType,
		Status:           result.Status,
		SourceURL:        strings.Join(req.SourceURLs(), "\n"),
		UpstreamAssetID:  result.UpstreamAssetID,
		UpstreamAssetURL: result.UpstreamAssetURL,
		RawResponse:      string(result.RawResponse),
		Error:            result.Error,
	}
	if asset.AssetType == "" {
		asset.AssetType = req.AssetType
	}
	if err := insertVideoAssetWithPublicIDRetry(asset, nil); err != nil {
		return nil, err
	}
	return asset, nil
}

// insertVideoAssetWithPublicIDRetry 只重试公开 ID 的极低概率碰撞。
// 素材组状态、渠道绑定和幂等键冲突必须原样返回，避免破坏并发语义。
func insertVideoAssetWithPublicIDRetry(asset *model.VideoAsset, group *model.VideoAssetGroup) error {
	if asset == nil {
		return gorm.ErrInvalidData
	}
	var insertErr error
	for attempt := 0; attempt < videoAssetPublicIDInsertAttempts; attempt++ {
		asset.ID = 0
		asset.PublicAssetID = model.NewVideoAssetID()
		if group == nil {
			insertErr = model.InsertVideoAsset(asset)
		} else {
			insertErr = model.InsertVideoAssetForActiveGroup(group, asset)
		}
		if insertErr == nil || !model.IsVideoAssetPublicIDConflict(insertErr) {
			return insertErr
		}
	}
	return insertErr
}

func TokenCanUseModel(c *gin.Context, modelName string) bool {
	if !common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		return true
	}
	tokenModelLimitAny, ok := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
	if !ok {
		return false
	}
	tokenModelLimit, ok := tokenModelLimitAny.(map[string]bool)
	if !ok {
		return false
	}
	matchName := ratio_setting.FormatMatchingModelName(modelName)
	return tokenModelLimit[matchName]
}

func SelectVideoAssetChannel(c *gin.Context, modelName string) (*model.Channel, string, error) {
	usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if usingGroup == "" {
		usingGroup = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	}
	if usingGroup == "auto" {
		userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
		for _, group := range GetRequestAutoGroups(c, userGroup) {
			channel, err := randomAssetChannelForGroup(group, modelName)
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
	channel, err := randomAssetChannelForGroup(usingGroup, modelName)
	return channel, usingGroup, err
}

func randomAssetChannelForGroup(group, modelName string) (*model.Channel, error) {
	ids, err := model.GetEnabledChannelIDsForGroupModel(group, modelName)
	if err != nil {
		return nil, err
	}
	candidates := make([]*model.Channel, 0, len(ids))
	for _, id := range ids {
		channel, err := model.GetChannelById(id, true)
		if err != nil || channel == nil {
			continue
		}
		if channel.Status != common.ChannelStatusEnabled {
			continue
		}
		if strings.TrimSpace(channel.GetSetting().AssetAdapter) == "" {
			continue
		}
		candidates = append(candidates, channel)
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	maxPriority := candidates[0].GetPriority()
	for _, candidate := range candidates[1:] {
		if candidate.GetPriority() > maxPriority {
			maxPriority = candidate.GetPriority()
		}
	}
	weighted := make([]*model.Channel, 0, len(candidates))
	weightSum := 0
	for _, candidate := range candidates {
		if candidate.GetPriority() != maxPriority {
			continue
		}
		weighted = append(weighted, candidate)
		weightSum += candidate.GetWeight() + 10
	}
	if len(weighted) == 0 {
		return nil, nil
	}
	choice := common.GetRandomInt(weightSum)
	for _, candidate := range weighted {
		choice -= candidate.GetWeight() + 10
		if choice <= 0 {
			return candidate, nil
		}
	}
	return weighted[0], nil
}

func NewVideoAssetAdapter(name string, channel *model.Channel, setting relaydto.ChannelSettings) (VideoAssetAdapter, error) {
	switch strings.TrimSpace(name) {
	case VideoAssetAdapterXingyunTC:
		baseURL := strings.TrimSpace(setting.AssetBaseURL)
		if baseURL == "" {
			baseURL = channel.GetBaseURL()
		}
		return &XingyunTCAssetAdapter{
			BaseURL:           strings.TrimRight(baseURL, "/"),
			GroupID:           strings.TrimSpace(setting.AssetGroupID),
			PollInterval:      assetDuration(setting.AssetPollInterval, 5*time.Second),
			PollTimeout:       assetDuration(setting.AssetPollTimeout, 2*time.Minute),
			HTTPClient:        http.DefaultClient,
			CreateGroupPrefix: "chinarouter-video-assets",
		}, nil
	case "":
		return nil, fmt.Errorf("asset adapter is not configured")
	default:
		return nil, fmt.Errorf("unsupported asset adapter: %s", name)
	}
}

type XingyunTCAssetAdapter struct {
	BaseURL           string
	APIKey            string
	GroupID           string
	PollInterval      time.Duration
	PollTimeout       time.Duration
	HTTPClient        *http.Client
	CreateGroupPrefix string
}

func (a *XingyunTCAssetAdapter) SetAPIKey(key string) {
	a.APIKey = key
}

func (a *XingyunTCAssetAdapter) Create(ctx context.Context, req dto.VideoAssetCreateRequest) (*VideoAssetCreateResult, error) {
	if strings.TrimSpace(a.BaseURL) == "" {
		return nil, fmt.Errorf("asset base url is required")
	}
	if strings.TrimSpace(a.APIKey) == "" {
		return nil, fmt.Errorf("asset api key is required")
	}
	groupID := strings.TrimSpace(req.GroupID)
	if groupID == "" {
		groupID = a.GroupID
	}
	if groupID == "" {
		body := map[string]any{
			"name":        fmt.Sprintf("%s-%d", a.CreateGroupPrefix, common.GetTimestamp()),
			"description": "Created by ChinaRouter video asset upload",
		}
		respBody, status, err := a.doJSON(ctx, http.MethodPost, "/api/v1/tc/groups", body)
		if err != nil {
			return nil, err
		}
		if status < 200 || status >= 300 {
			return nil, fmt.Errorf("create asset group failed: HTTP %d %s", status, string(respBody))
		}
		groupID = firstJSON(respBody, "id", "group_id", "data.id", "data.group_id")
		if groupID == "" {
			return nil, fmt.Errorf("create asset group response missing id")
		}
	}

	sourceURLs := req.SourceURLs()
	createBody := map[string]any{
		"group_id":   groupID,
		"asset_type": req.AssetType,
		"url":        sourceURLs[0],
	}
	if req.Name != "" {
		createBody["name"] = req.Name
	}
	respBody, status, err := a.doJSON(ctx, http.MethodPost, "/api/v1/tc/assets", createBody)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("create asset failed: HTTP %d %s", status, string(respBody))
	}
	assetID := firstJSON(respBody, "id", "asset_id", "data.id", "data.asset_id")
	if assetID == "" {
		return nil, fmt.Errorf("create asset response missing asset id")
	}

	statusText := firstJSON(respBody, "status", "data.status")
	raw := respBody
	deadline := time.Now().Add(a.PollTimeout)
	for statusText != "completed" && statusText != "failed" && time.Now().Before(deadline) {
		time.Sleep(a.PollInterval)
		detailBody, detailStatus, err := a.doJSON(ctx, http.MethodGet, "/api/v1/tc/assets/"+url.PathEscape(assetID), nil)
		if err != nil {
			return nil, err
		}
		if detailStatus < 200 || detailStatus >= 300 {
			return nil, fmt.Errorf("get asset detail failed: HTTP %d %s", detailStatus, string(detailBody))
		}
		raw = detailBody
		statusText = firstJSON(detailBody, "status", "data.status")
	}
	if statusText == "" {
		statusText = "processing"
	}
	upstreamURL := model.VideoAssetURLPrefix + assetID
	if statusText == "failed" {
		return &VideoAssetCreateResult{
			Status:           statusText,
			AssetType:        req.AssetType,
			UpstreamAssetID:  assetID,
			UpstreamAssetURL: upstreamURL,
			RawResponse:      raw,
			Error:            firstJSON(raw, "error", "message", "data.error", "data.message"),
		}, nil
	}
	if statusText != "completed" {
		return nil, fmt.Errorf("asset processing timeout: asset_id=%s status=%s", assetID, statusText)
	}
	return &VideoAssetCreateResult{
		Status:           statusText,
		AssetType:        req.AssetType,
		UpstreamAssetID:  assetID,
		UpstreamAssetURL: upstreamURL,
		RawResponse:      raw,
	}, nil
}

func (a *XingyunTCAssetAdapter) doJSON(ctx context.Context, method, path string, payload any) ([]byte, int, error) {
	var body io.Reader
	if payload != nil {
		data, err := common.Marshal(payload)
		if err != nil {
			return nil, 0, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.BaseURL+path, body)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+a.APIKey)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	client := a.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return data, resp.StatusCode, nil
}

func assetDuration(seconds int, fallback time.Duration) time.Duration {
	if seconds <= 0 {
		return fallback
	}
	return time.Duration(seconds) * time.Second
}

func firstJSON(body []byte, paths ...string) string {
	for _, path := range paths {
		value := strings.TrimSpace(gjson.GetBytes(body, path).String())
		if value != "" {
			return value
		}
	}
	return ""
}

func videoAssetModelFamily(modelName string) string {
	if idx := strings.Index(modelName, "-"); idx > 0 {
		return modelName[:idx]
	}
	return modelName
}
