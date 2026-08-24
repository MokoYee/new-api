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
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/tidwall/gjson"
)

const seedanceUpstreamResponseLimit = 8 * 1024 * 1024

// SeedanceUpstreamDetail 是 Root 专用上游查询结果。
// RawResponse 只返回上游报文，不包含渠道密钥；普通业务接口不会使用此类型。
type SeedanceUpstreamDetail struct {
	Resource    string          `json:"resource"`
	ID          string          `json:"id"`
	Platform    string          `json:"platform,omitempty"`
	Provider    string          `json:"provider,omitempty"`
	ChannelID   int             `json:"channel_id"`
	UpstreamID  string          `json:"upstream_id,omitempty"`
	Status      string          `json:"status,omitempty"`
	URL         string          `json:"url,omitempty"`
	RawResponse json.RawMessage `json:"raw_response,omitempty"`
	RefreshedAt int64           `json:"refreshed_at"`
}

// SeedanceUpstreamError 保留上游 HTTP 状态和响应体，便于支持排查历史资源问题。
// Message 不包含渠道密钥、完整请求头或请求体。
type SeedanceUpstreamError struct {
	StatusCode   int
	Message      string
	UpstreamCode string
	UpstreamBody json.RawMessage
	Resource     string
	ResourceID   string
	ChannelID    int
}

func (e *SeedanceUpstreamError) Error() string {
	if e == nil {
		return "seedance upstream debug failed"
	}
	return e.Message
}

// GetSeedanceAssetUpstreamDetail 强制调用素材绑定渠道的 GetAsset，但不修改本地素材快照。
// 不能根据请求参数重新选渠道，否则同一素材可能被错误地查询到另一套素材库。
func GetSeedanceAssetUpstreamDetail(ctx context.Context, publicAssetID string) (*SeedanceUpstreamDetail, *SeedanceUpstreamError) {
	asset, found, err := model.GetVideoAssetByPublicIDForRoot(publicAssetID)
	if err != nil {
		return nil, seedanceUpstreamStorageError("load asset", err)
	}
	if !found {
		return nil, &SeedanceUpstreamError{StatusCode: http.StatusNotFound, Message: "asset not found", Resource: "asset", ResourceID: strings.TrimSpace(publicAssetID)}
	}
	if !IsUnifiedVideoMaterialProvider(asset.Provider) {
		return nil, &SeedanceUpstreamError{StatusCode: http.StatusNotImplemented, Message: "asset provider does not support upstream refresh", Resource: "asset", ResourceID: asset.PublicAssetID, ChannelID: asset.ChannelID}
	}
	channel, err := model.GetChannelById(asset.ChannelID, true)
	if err != nil || channel == nil {
		return nil, seedanceUpstreamChannelError(asset)
	}
	adapter := videoMaterialAdapterForChannel(channel)
	if adapter == nil || adapter.Provider() != asset.Provider {
		return nil, &SeedanceUpstreamError{StatusCode: http.StatusServiceUnavailable, Message: "bound asset adapter is unavailable", Resource: "asset", ResourceID: asset.PublicAssetID, ChannelID: asset.ChannelID}
	}
	if err := adapter.ValidateChannel(channel); err != nil {
		return nil, &SeedanceUpstreamError{StatusCode: http.StatusServiceUnavailable, Message: "bound asset channel is invalid", Resource: "asset", ResourceID: asset.PublicAssetID, ChannelID: asset.ChannelID}
	}
	binding, adapterErr := adapter.RefreshAsset(ctx, channel, asset)
	if adapterErr != nil {
		return nil, seedanceUpstreamAdapterError("asset", asset.PublicAssetID, asset.ChannelID, adapterErr)
	}
	if binding == nil {
		return nil, &SeedanceUpstreamError{StatusCode: http.StatusBadGateway, Message: "asset adapter returned an empty response", Resource: "asset", ResourceID: asset.PublicAssetID, ChannelID: asset.ChannelID}
	}
	// Root 支持查询只返回本次上游结果，不回写客户素材的状态、URL和 raw_response。
	refreshedAsset := *asset
	refreshedAsset.UpstreamAssetID = binding.UpstreamAssetID
	refreshedAsset.UpstreamAssetURL = binding.UpstreamAssetURL
	refreshedAsset.Status = binding.Status
	refreshedAsset.RawResponse = binding.RawResponse
	refreshedAsset.ErrorCode = binding.ErrorCode
	refreshedAsset.Error = binding.Error
	return &SeedanceUpstreamDetail{
		Resource:    "asset",
		ID:          asset.PublicAssetID,
		Provider:    asset.Provider,
		ChannelID:   asset.ChannelID,
		UpstreamID:  strings.TrimSpace(binding.UpstreamAssetID),
		Status:      strings.TrimSpace(binding.Status),
		URL:         UnifiedVideoMaterialAssetPublicURL(&refreshedAsset),
		RawResponse: seedanceUpstreamJSON(binding.RawResponse),
		RefreshedAt: common.GetTimestamp(),
	}, nil
}

// GetSeedanceTaskUpstreamDetail 强制使用任务原绑定渠道查询上游任务。
// 该操作只读上游，不写回 tasks，避免人工排查触发状态机、结算或退款副作用。
func GetSeedanceTaskUpstreamDetail(ctx context.Context, taskID string) (*SeedanceUpstreamDetail, *SeedanceUpstreamError) {
	tasks, err := model.GetSeedanceTaskCandidatesForRoot(taskID)
	if err != nil {
		return nil, seedanceUpstreamStorageError("load task", err)
	}
	if len(tasks) == 0 {
		return nil, &SeedanceUpstreamError{StatusCode: http.StatusNotFound, Message: "task not found", Resource: "task", ResourceID: strings.TrimSpace(taskID)}
	}
	if len(tasks) > 1 {
		return nil, &SeedanceUpstreamError{StatusCode: http.StatusConflict, Message: "task id is ambiguous; query by a unique task id", Resource: "task", ResourceID: strings.TrimSpace(taskID)}
	}
	task := tasks[0]
	channel, err := model.GetChannelById(task.ChannelId, true)
	if err != nil || channel == nil {
		return nil, seedanceUpstreamChannelErrorForTask(task)
	}
	if GetTaskAdaptorFunc == nil {
		return nil, &SeedanceUpstreamError{StatusCode: http.StatusServiceUnavailable, Message: "task adapter registry is unavailable", Resource: "task", ResourceID: task.TaskID, ChannelID: task.ChannelId}
	}
	adaptor := GetTaskAdaptorFunc(task.Platform)
	if adaptor == nil {
		return nil, &SeedanceUpstreamError{StatusCode: http.StatusNotImplemented, Message: "task provider does not support upstream refresh", Resource: "task", ResourceID: task.TaskID, ChannelID: task.ChannelId}
	}
	baseURL := constant.ChannelBaseURLs[channel.Type]
	if channel.GetBaseURL() != "" {
		baseURL = channel.GetBaseURL()
	}
	key := channel.Key
	if strings.TrimSpace(task.PrivateData.Key) != "" {
		key = task.PrivateData.Key
	}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: baseURL},
	}
	info.ChannelMeta.ApiKey = key
	adaptor.Init(info)
	response, err := adaptor.FetchTask(baseURL, key, map[string]any{
		"task_id": task.GetUpstreamTaskID(),
		"action":  task.Action,
	}, channel.GetSetting().Proxy)
	if err != nil {
		return nil, &SeedanceUpstreamError{StatusCode: http.StatusBadGateway, Message: "upstream task query failed: " + err.Error(), Resource: "task", ResourceID: task.TaskID, ChannelID: task.ChannelId}
	}
	if response == nil || response.Body == nil {
		return nil, &SeedanceUpstreamError{StatusCode: http.StatusBadGateway, Message: "upstream task query returned an empty response", Resource: "task", ResourceID: task.TaskID, ChannelID: task.ChannelId}
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, seedanceUpstreamResponseLimit+1))
	_ = response.Body.Close()
	if err != nil {
		return nil, &SeedanceUpstreamError{StatusCode: http.StatusBadGateway, Message: "read upstream task response failed: " + err.Error(), Resource: "task", ResourceID: task.TaskID, ChannelID: task.ChannelId}
	}
	if len(body) > seedanceUpstreamResponseLimit {
		return nil, &SeedanceUpstreamError{StatusCode: http.StatusBadGateway, Message: "upstream task response is too large", Resource: "task", ResourceID: task.TaskID, ChannelID: task.ChannelId}
	}
	if response.StatusCode >= http.StatusBadRequest {
		return nil, &SeedanceUpstreamError{
			StatusCode:   response.StatusCode,
			Message:      fmt.Sprintf("upstream task query returned HTTP %d", response.StatusCode),
			UpstreamBody: seedanceUpstreamJSONBytes(body),
			Resource:     "task",
			ResourceID:   task.TaskID,
			ChannelID:    task.ChannelId,
		}
	}
	return &SeedanceUpstreamDetail{
		Resource:    "task",
		ID:          task.TaskID,
		Platform:    string(task.Platform),
		ChannelID:   task.ChannelId,
		UpstreamID:  task.GetUpstreamTaskID(),
		Status:      seedanceUpstreamTaskStatus(body),
		URL:         seedanceUpstreamTaskURL(body),
		RawResponse: seedanceUpstreamJSONBytes(body),
		RefreshedAt: common.GetTimestamp(),
	}, nil
}

func seedanceUpstreamJSON(value string) json.RawMessage {
	return seedanceUpstreamJSONBytes([]byte(value))
}

func seedanceUpstreamJSONBytes(value []byte) json.RawMessage {
	if !gjson.ValidBytes(value) {
		return nil
	}
	return append(json.RawMessage(nil), value...)
}

func seedanceUpstreamTaskStatus(body []byte) string {
	for _, path := range []string{"status", "data.status", "task.status", "Result.Status", "result.status"} {
		if value := strings.TrimSpace(gjson.GetBytes(body, path).String()); value != "" {
			return value
		}
	}
	return ""
}

func seedanceUpstreamTaskURL(body []byte) string {
	for _, path := range []string{
		"content.video_url", "data.content.video_url", "result.video_url", "video_url",
		"content.video.url", "data.content.video.url", "Result.URL", "result.url", "url",
	} {
		if value := strings.TrimSpace(gjson.GetBytes(body, path).String()); value != "" {
			return value
		}
	}
	return ""
}

func seedanceUpstreamStorageError(operation string, err error) *SeedanceUpstreamError {
	return &SeedanceUpstreamError{StatusCode: http.StatusInternalServerError, Message: fmt.Sprintf("%s failed: %v", operation, err)}
}

func seedanceUpstreamChannelError(asset *model.VideoAsset) *SeedanceUpstreamError {
	return &SeedanceUpstreamError{StatusCode: http.StatusServiceUnavailable, Message: "bound asset channel is unavailable", Resource: "asset", ResourceID: asset.PublicAssetID, ChannelID: asset.ChannelID}
}

func seedanceUpstreamChannelErrorForTask(task *model.Task) *SeedanceUpstreamError {
	return &SeedanceUpstreamError{StatusCode: http.StatusServiceUnavailable, Message: "bound task channel is unavailable", Resource: "task", ResourceID: task.TaskID, ChannelID: task.ChannelId}
}

func seedanceUpstreamAdapterError(resource, resourceID string, channelID int, err *videoMaterialAdapterError) *SeedanceUpstreamError {
	statusCode := err.StatusCode
	if statusCode < 400 {
		statusCode = http.StatusBadGateway
	}
	return &SeedanceUpstreamError{
		StatusCode:   statusCode,
		Message:      "upstream " + resource + " query failed: " + err.Error(),
		UpstreamCode: err.UpstreamCode,
		UpstreamBody: seedanceUpstreamJSONBytes(err.ResponseBody),
		Resource:     resource,
		ResourceID:   resourceID,
		ChannelID:    channelID,
	}
}

// SeedanceUpstreamErrorResponse converts an upstream query error to a safe response.
// It deliberately omits request headers, channel keys, proxy settings, and source URLs.
func SeedanceUpstreamErrorResponse(err *SeedanceUpstreamError) map[string]any {
	if err == nil {
		return map[string]any{"message": "seedance upstream query failed"}
	}
	result := map[string]any{
		"message":    err.Message,
		"resource":   err.Resource,
		"id":         err.ResourceID,
		"channel_id": err.ChannelID,
	}
	if err.UpstreamCode != "" {
		result["upstream_code"] = err.UpstreamCode
	}
	if len(err.UpstreamBody) > 0 {
		result["upstream_response"] = err.UpstreamBody
	}
	return result
}

// SeedanceUpstreamStatus returns the HTTP status selected for an upstream query error.
func SeedanceUpstreamStatus(err *SeedanceUpstreamError) int {
	if err == nil || err.StatusCode < 400 || err.StatusCode > 599 {
		return http.StatusInternalServerError
	}
	return err.StatusCode
}
