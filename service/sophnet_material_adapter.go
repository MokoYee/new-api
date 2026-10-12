package service

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

const sophnetMaterialPath = "/api/open-apis/projects/easyllms/videogenerator/volces/ark"

// sophnetVideoMaterialAdapter 复用 Bearer 素材协议，独立登记 Sophnet 的素材库身份。
// 使用组合而非嵌入，避免声明报告尚未验证的真人认证能力。
type sophnetVideoMaterialAdapter struct {
	bearer seedanceBearerVideoMaterialAdapter
}

func newSophnetVideoMaterialAdapter() videoMaterialAdapter {
	return sophnetVideoMaterialAdapter{bearer: seedanceBearerVideoMaterialAdapter{
		channelType:  constant.ChannelTypeSophnet,
		provider:     model.VideoAssetProviderSophnet,
		materialPath: sophnetMaterialPath,
	}}
}

func (a sophnetVideoMaterialAdapter) Provider() string { return a.bearer.Provider() }
func (a sophnetVideoMaterialAdapter) ValidateChannel(channel *model.Channel) error {
	return a.bearer.ValidateChannel(channel)
}
func (a sophnetVideoMaterialAdapter) MaterialLibraryIdentity(channel *model.Channel) (string, error) {
	identity, err := a.bearer.MaterialLibraryIdentity(channel)
	if err != nil {
		return "", err
	}
	// 共享层按物理库去重，新渠道必须把渠道 ID 纳入身份，避免同凭证跨渠道复用私有素材。
	return materialLibraryIdentity(a.Provider(), strconv.Itoa(channel.Id), identity)
}
func (a sophnetVideoMaterialAdapter) MaterialRoutingRegion(channel *model.Channel) string {
	return a.bearer.MaterialRoutingRegion(channel)
}
func (a sophnetVideoMaterialAdapter) publicAssetURL(asset *model.VideoAsset) string {
	return a.bearer.publicAssetURL(asset)
}
func (sophnetVideoMaterialAdapter) refreshPendingAssetOnTaskSubmit() {}
func (a sophnetVideoMaterialAdapter) EnsureFallbackAssetGroup(ctx context.Context, channel *model.Channel, tokenID int) (string, *videoMaterialAdapterError) {
	return a.bearer.ensureFallbackAssetGroup(ctx, channel, tokenID, a)
}
func (a sophnetVideoMaterialAdapter) ValidateAssetInput(input videoMaterialAssetInput) error {
	return a.bearer.ValidateAssetInput(input)
}
func (a sophnetVideoMaterialAdapter) CreateGroup(ctx context.Context, channel *model.Channel, input videoMaterialGroupInput) (string, *videoMaterialAdapterError) {
	if groupType := strings.TrimSpace(input.GroupType); groupType != "" && groupType != model.VideoAssetGroupTypeAIGC {
		return "", &videoMaterialAdapterError{Cause: fmt.Errorf("verified asset groups require visual validation"), StatusCode: http.StatusBadRequest}
	}
	return a.bearer.CreateGroup(ctx, channel, input)
}
func (a sophnetVideoMaterialAdapter) UpdateGroup(ctx context.Context, channel *model.Channel, id string, input videoMaterialGroupInput) *videoMaterialAdapterError {
	return a.bearer.UpdateGroup(ctx, channel, id, input)
}
func (a sophnetVideoMaterialAdapter) DeleteGroup(ctx context.Context, channel *model.Channel, id string) *videoMaterialAdapterError {
	return a.bearer.DeleteGroup(ctx, channel, id)
}
func (a sophnetVideoMaterialAdapter) CreateAsset(ctx context.Context, channel *model.Channel, input videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	return a.bearer.CreateAsset(ctx, channel, input)
}
func (a sophnetVideoMaterialAdapter) RefreshAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	binding, adapterErr := a.bearer.RefreshAsset(ctx, channel, asset)
	if adapterErr != nil {
		var envelope struct {
			ResponseMetadata struct {
				Action string `json:"Action"`
				Error  *struct {
					Code string `json:"Code"`
				} `json:"Error"`
			} `json:"ResponseMetadata"`
		}
		// WARNING: 空 404、权限错误和网关路由错误不能证明素材被回收，必须有 GetAsset 的结构化拒绝。
		adapterErr.NotFound = adapterErr.StatusCode == http.StatusNotFound && !adapterErr.OutcomeUnknown &&
			common.Unmarshal(adapterErr.ResponseBody, &envelope) == nil && envelope.ResponseMetadata.Action == "GetAsset" &&
			envelope.ResponseMetadata.Error != nil && envelope.ResponseMetadata.Error.Code == "NotFound.asset_id"
		return nil, adapterErr
	}
	if binding == nil {
		return binding, adapterErr
	}
	var envelope seedanceBearerMaterialEnvelope
	var detail seedanceBearerMaterialAsset
	// 查询必须确认原绑定，禁止把缺失 ID 或错配响应登记成已就绪素材。
	if common.UnmarshalJsonStr(binding.RawResponse, &envelope) != nil || common.Unmarshal(envelope.Result, &detail) != nil ||
		strings.TrimSpace(detail.ID) != strings.TrimSpace(asset.UpstreamAssetID) || strings.TrimSpace(detail.Status) == "" {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("invalid upstream asset detail"), OutcomeUnknown: true}
	}
	return binding, nil
}
func (a sophnetVideoMaterialAdapter) VerifyPublicAsset(ctx context.Context, channel *model.Channel, id string) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	return a.RefreshAsset(ctx, channel, &model.VideoAsset{UpstreamAssetID: id})
}
func (a sophnetVideoMaterialAdapter) UpdateAsset(ctx context.Context, channel *model.Channel, id, name string) *videoMaterialAdapterError {
	return a.bearer.UpdateAsset(ctx, channel, id, name)
}
func (a sophnetVideoMaterialAdapter) DeleteAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError {
	return a.bearer.DeleteAsset(ctx, channel, asset)
}
