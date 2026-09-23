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
	"net/url"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

const (
	seedanceTaskRequestSnapshotLimit   = 16 * 1024
	seedanceTaskRequestSnapshotKey     = "seedance_task_request_snapshot"
	seedanceTaskRequestAssetsKey       = "seedance_task_request_assets"
	seedanceTaskRequestSnapshotLogName = "seedance_request_snapshot"
	seedanceTaskRequestAssetsLogName   = "seedance_request_assets"
	seedanceTaskRequestLogWrittenKey   = "seedance_task_request_log_written"
)

type seedanceTaskAssetSnapshot struct {
	AssetID         string `json:"asset_id"`
	AssetType       string `json:"asset_type,omitempty"`
	SourceURL       string `json:"source_url,omitempty"`
	UpstreamAssetID string `json:"upstream_asset_id,omitempty"`
}

func prepareSeedanceTaskRequestAssetIDs(c *gin.Context, body []byte, payload any) {
	if c == nil || len(body) == 0 {
		return
	}
	assetIDs := make(map[string]struct{})
	collectSeedanceTaskRequestAssetIDs(payload, assetIDs)
	if len(assetIDs) == 0 {
		return
	}
	assets := make([]seedanceTaskAssetSnapshot, 0, len(assetIDs))
	for assetID := range assetIDs {
		assets = append(assets, seedanceTaskAssetSnapshot{AssetID: assetID})
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i].AssetID < assets[j].AssetID })
	c.Set(seedanceTaskRequestSnapshotKey, seedanceTaskRequestSnapshotPreview(body))
	c.Set(seedanceTaskRequestAssetsKey, assets)
}

func collectSeedanceTaskRequestAssetIDs(value any, assetIDs map[string]struct{}) {
	switch typed := value.(type) {
	case map[string]any:
		for _, child := range typed {
			collectSeedanceTaskRequestAssetIDs(child, assetIDs)
		}
	case []any:
		for _, child := range typed {
			collectSeedanceTaskRequestAssetIDs(child, assetIDs)
		}
	case string:
		if strings.HasPrefix(strings.TrimSpace(typed), model.VideoAssetURLPrefix) {
			if assetID := model.NormalizeVideoAssetID(typed); assetID != "" {
				assetIDs[assetID] = struct{}{}
			}
		}
	}
}

func prepareSeedanceTaskRequestSnapshot(c *gin.Context, body []byte, rewrites []videoAssetRewrite) {
	if c == nil || len(body) == 0 || len(rewrites) == 0 {
		return
	}
	resolvedBody, assets := buildSeedanceTaskRequestSnapshot(body, rewrites)
	c.Set(seedanceTaskRequestSnapshotKey, seedanceTaskRequestSnapshotPreview(resolvedBody))
	c.Set(seedanceTaskRequestAssetsKey, assets)
}

func appendSeedanceTaskRequestPublicAssetIDs(c *gin.Context, publicAssetIDs []string) {
	if c == nil || len(publicAssetIDs) == 0 {
		return
	}
	assets := make([]seedanceTaskAssetSnapshot, 0, len(publicAssetIDs))
	if current, exists := c.Get(seedanceTaskRequestAssetsKey); exists {
		assets, _ = current.([]seedanceTaskAssetSnapshot)
	}
	seen := make(map[string]struct{}, len(assets)+len(publicAssetIDs))
	for _, asset := range assets {
		seen[asset.AssetID] = struct{}{}
	}
	for _, value := range publicAssetIDs {
		assetID := model.NormalizeSeedancePublicAssetID(value)
		if assetID == "" {
			continue
		}
		if _, exists := seen[assetID]; exists {
			continue
		}
		seen[assetID] = struct{}{}
		assets = append(assets, seedanceTaskAssetSnapshot{AssetID: assetID})
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i].AssetID < assets[j].AssetID })
	c.Set(seedanceTaskRequestAssetsKey, assets)
}

// logSeedanceTaskRequestSnapshot 仅追加 SAE 支持日志，不修改原有任务日志和数据库记录。
func logSeedanceTaskRequestSnapshot(c *gin.Context, task *model.Task, info *relaycommon.RelayInfo, submitErr *taskdto.TaskError) {
	if c == nil || info == nil || info.TaskRelayInfo == nil || c.GetBool(seedanceTaskRequestLogWrittenKey) {
		return
	}
	snapshot := c.GetString(seedanceTaskRequestSnapshotKey)
	if snapshot == "" {
		return
	}
	publicTaskID := strings.TrimSpace(info.PublicTaskID)
	upstreamTaskID := strings.TrimSpace(info.UpstreamTaskID)
	platform := ""
	if task != nil {
		if !model.IsSeedanceTaskPlatform(task.Platform) {
			return
		}
		publicTaskID = task.TaskID
		upstreamTaskID = task.GetUpstreamTaskID()
		platform = string(task.Platform)
	}
	assets, _ := c.Get(seedanceTaskRequestAssetsKey)
	assetsJSON, err := common.Marshal(assets)
	if err != nil {
		assetsJSON = []byte("[]")
	}
	if requestID := strings.TrimSpace(info.RequestId); requestID != "" && strings.TrimSpace(c.GetString(common.RequestIdKey)) == "" {
		c.Set(common.RequestIdKey, requestID)
	}
	message := fmt.Sprintf(
		"%s public_task_id=%q upstream_task_id=%q platform=%q body=%s",
		seedanceTaskRequestSnapshotLogName,
		publicTaskID,
		upstreamTaskID,
		platform,
		logger.FormatPayloadForLog(snapshot),
	)
	if submitErr != nil {
		message += fmt.Sprintf(" submit_error_code=%q submit_status_code=%d", submitErr.Code, submitErr.StatusCode)
	}
	logger.LogInfo(c, message)
	logger.LogInfo(c, fmt.Sprintf(
		"%s public_task_id=%q upstream_task_id=%q platform=%q assets=%s",
		seedanceTaskRequestAssetsLogName,
		publicTaskID,
		upstreamTaskID,
		platform,
		logger.FormatPayloadForLog(string(assetsJSON)),
	))
	c.Set(seedanceTaskRequestLogWrittenKey, true)
}

func buildSeedanceTaskRequestSnapshot(body []byte, rewrites []videoAssetRewrite) ([]byte, []seedanceTaskAssetSnapshot) {
	snapshots := make([]seedanceTaskAssetSnapshot, 0, len(rewrites))
	replacements := make(map[string]string)
	seen := make(map[string]struct{}, len(rewrites))
	for _, rewrite := range rewrites {
		asset := rewrite.Asset
		if asset == nil {
			continue
		}
		assetID := model.NormalizeVideoAssetID(asset.PublicAssetID)
		if assetID == "" {
			continue
		}
		upstreamAssetID := model.NormalizeVideoAssetID(asset.UpstreamAssetID)
		sourceURL := seedanceTaskSnapshotSourceURL(asset.SourceURL)
		if _, exists := seen[assetID]; !exists {
			seen[assetID] = struct{}{}
			snapshots = append(snapshots, seedanceTaskAssetSnapshot{
				AssetID:         assetID,
				AssetType:       strings.TrimSpace(asset.AssetType),
				SourceURL:       sourceURL,
				UpstreamAssetID: upstreamAssetID,
			})
		}
		if sourceURL != "" {
			replacements[model.VideoAssetURLPrefix+assetID] = sourceURL
			if upstreamAssetID != "" {
				replacements[model.VideoAssetURLPrefix+upstreamAssetID] = sourceURL
			}
		}
	}
	sort.Slice(snapshots, func(i, j int) bool { return snapshots[i].AssetID < snapshots[j].AssetID })
	if len(replacements) == 0 {
		return body, snapshots
	}
	var payload any
	if err := common.Unmarshal(body, &payload); err != nil {
		return body, snapshots
	}
	rewriteVideoAssetBindingValues(&payload, replacements)
	resolvedBody, err := common.Marshal(payload)
	if err != nil {
		return body, snapshots
	}
	return resolvedBody, snapshots
}

func seedanceTaskSnapshotSourceURL(value string) string {
	for _, candidate := range strings.Split(value, "\n") {
		candidate = strings.TrimSpace(candidate)
		parsed, err := url.Parse(candidate)
		if err != nil || parsed.User != nil || parsed.Hostname() == "" {
			continue
		}
		if strings.EqualFold(parsed.Scheme, "http") || strings.EqualFold(parsed.Scheme, "https") {
			return parsed.String()
		}
	}
	return ""
}

func seedanceTaskRequestSnapshotPreview(body []byte) string {
	return string(common.TruncateJSONTextFieldsForLog(body, seedanceTaskRequestSnapshotLimit))
}
