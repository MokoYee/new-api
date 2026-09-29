package service

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

const dxSeedanceMaterialPath = "/v1/seedance"

// dxSeedanceVideoMaterialAdapter 复用 Bearer 素材协议，但保留独立渠道和素材库身份。
type dxSeedanceVideoMaterialAdapter struct {
	bearer seedanceBearerVideoMaterialAdapter
}

func newDXSeedanceVideoMaterialAdapter() videoMaterialAdapter {
	return dxSeedanceVideoMaterialAdapter{bearer: seedanceBearerVideoMaterialAdapter{
		channelType:             constant.ChannelTypeDXSeedance,
		provider:                model.VideoAssetProviderDXSeedance,
		materialPath:            dxSeedanceMaterialPath,
		omitProjectNameOnDelete: true,
	}}
}

func (a dxSeedanceVideoMaterialAdapter) Provider() string { return a.bearer.Provider() }
func (a dxSeedanceVideoMaterialAdapter) ValidateChannel(channel *model.Channel) error {
	return a.bearer.ValidateChannel(channel)
}
func (a dxSeedanceVideoMaterialAdapter) MaterialLibraryIdentity(channel *model.Channel) (string, error) {
	return a.bearer.MaterialLibraryIdentity(channel)
}
func (a dxSeedanceVideoMaterialAdapter) MaterialRoutingRegion(channel *model.Channel) string {
	return a.bearer.MaterialRoutingRegion(channel)
}
func (a dxSeedanceVideoMaterialAdapter) ValidateVisualValidation(channel *model.Channel, projectName string) error {
	return a.bearer.ValidateVisualValidation(channel, projectName)
}
func (a dxSeedanceVideoMaterialAdapter) CreateVisualValidationSession(ctx context.Context, channel *model.Channel, input videoMaterialVisualValidationInput) (*videoMaterialVisualValidationSession, *videoMaterialAdapterError) {
	if err := a.ValidateVisualValidation(channel, input.ProjectName); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusBadRequest}
	}
	body, err := common.Marshal(struct {
		ProjectName string `json:"ProjectName"`
	}{ProjectName: input.ProjectName})
	if err != nil {
		return nil, &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.bearer.do(ctx, channel, "CreateVisualValidateSession", body)
	if requestErr != nil {
		return nil, requestErr
	}
	var result struct {
		ID         string `json:"Id"`
		BytedToken string `json:"BytedToken"`
		H5Link     string `json:"H5Link"`
	}
	if err := common.Unmarshal(response.Result, &result); err != nil {
		return nil, &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	result.BytedToken = strings.TrimSpace(result.BytedToken)
	result.H5Link = strings.TrimSpace(result.H5Link)
	if strings.TrimSpace(result.ID) == "" || result.BytedToken == "" || len(result.BytedToken) > 255 ||
		strings.IndexFunc(result.BytedToken, unicode.IsSpace) >= 0 || result.H5Link == "" {
		return nil, &videoMaterialAdapterError{Cause: fmt.Errorf("upstream response is missing visual validation session data"), OutcomeUnknown: true}
	}
	return &videoMaterialVisualValidationSession{BytedToken: result.BytedToken, H5Link: result.H5Link}, nil
}
func (a dxSeedanceVideoMaterialAdapter) GetVisualValidationResult(ctx context.Context, channel *model.Channel, bytedToken, projectName string) (string, *videoMaterialAdapterError) {
	if err := a.ValidateVisualValidation(channel, projectName); err != nil {
		return "", &videoMaterialAdapterError{Cause: err, StatusCode: http.StatusBadRequest}
	}
	bytedToken = strings.TrimSpace(bytedToken)
	if bytedToken == "" || len(bytedToken) > 255 || strings.IndexFunc(bytedToken, unicode.IsSpace) >= 0 {
		return "", &videoMaterialAdapterError{Cause: fmt.Errorf("invalid BytedToken"), StatusCode: http.StatusBadRequest}
	}
	body, err := common.Marshal(struct {
		BytedToken  string `json:"BytedToken"`
		ProjectName string `json:"ProjectName"`
	}{BytedToken: bytedToken, ProjectName: projectName})
	if err != nil {
		return "", &videoMaterialAdapterError{Cause: err}
	}
	response, requestErr := a.bearer.do(ctx, channel, "GetVisualValidateResult", body)
	if requestErr != nil {
		// 文档约定此精确的 404 同时覆盖待认证和不可见会话，由统一层继续有界轮询。
		if requestErr.StatusCode == http.StatusNotFound && requestErr.UpstreamCode == "NotFound."+bytedToken {
			return "", nil
		}
		return "", requestErr
	}
	var result seedanceBearerGetVisualValidationResultResult
	if err := common.Unmarshal(response.Result, &result); err != nil {
		return "", &videoMaterialAdapterError{Cause: err, OutcomeUnknown: true}
	}
	return strings.TrimSpace(result.GroupID), nil
}
func (a dxSeedanceVideoMaterialAdapter) publicAssetURL(asset *model.VideoAsset) string {
	return a.bearer.publicAssetURL(asset)
}
func (dxSeedanceVideoMaterialAdapter) refreshPendingAssetOnTaskSubmit() {}
func (a dxSeedanceVideoMaterialAdapter) EnsureFallbackAssetGroup(ctx context.Context, channel *model.Channel, tokenID int) (string, *videoMaterialAdapterError) {
	return a.bearer.EnsureFallbackAssetGroup(ctx, channel, tokenID)
}
func (a dxSeedanceVideoMaterialAdapter) ValidateAssetInput(input videoMaterialAssetInput) error {
	return a.bearer.ValidateAssetInput(input)
}
func (a dxSeedanceVideoMaterialAdapter) CreateGroup(ctx context.Context, channel *model.Channel, input videoMaterialGroupInput) (string, *videoMaterialAdapterError) {
	if groupType := strings.TrimSpace(input.GroupType); groupType != "" && groupType != model.VideoAssetGroupTypeAIGC {
		return "", &videoMaterialAdapterError{Cause: fmt.Errorf("CreateAssetGroup only supports AIGC groups"), StatusCode: http.StatusBadRequest}
	}
	return a.bearer.CreateGroup(ctx, channel, input)
}
func (a dxSeedanceVideoMaterialAdapter) UpdateGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string, input videoMaterialGroupInput) *videoMaterialAdapterError {
	upstreamGroupID = strings.TrimSpace(upstreamGroupID)
	if upstreamGroupID == "" || (strings.TrimSpace(input.Name) == "" && strings.TrimSpace(input.Description) == "") {
		return &videoMaterialAdapterError{Cause: fmt.Errorf("group id and name or description are required"), StatusCode: http.StatusBadRequest}
	}
	body, err := common.Marshal(struct {
		ID          string `json:"Id"`
		Name        string `json:"Name,omitempty"`
		Description string `json:"Description,omitempty"`
	}{ID: upstreamGroupID, Name: input.Name, Description: input.Description})
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.bearer.do(ctx, channel, "UpdateAssetGroup", body)
	return requestErr
}
func (a dxSeedanceVideoMaterialAdapter) DeleteGroup(ctx context.Context, channel *model.Channel, upstreamGroupID string) *videoMaterialAdapterError {
	return a.bearer.DeleteGroup(ctx, channel, upstreamGroupID)
}
func (a dxSeedanceVideoMaterialAdapter) CreateAsset(ctx context.Context, channel *model.Channel, input videoMaterialAssetInput) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	return a.bearer.CreateAsset(ctx, channel, input)
}
func (a dxSeedanceVideoMaterialAdapter) RefreshAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	return a.bearer.RefreshAsset(ctx, channel, asset)
}
func (a dxSeedanceVideoMaterialAdapter) VerifyPublicAsset(ctx context.Context, channel *model.Channel, upstreamAssetID string) (*videoMaterialAssetBinding, *videoMaterialAdapterError) {
	return a.bearer.VerifyPublicAsset(ctx, channel, upstreamAssetID)
}
func (a dxSeedanceVideoMaterialAdapter) UpdateAsset(ctx context.Context, channel *model.Channel, upstreamAssetID, name string) *videoMaterialAdapterError {
	upstreamAssetID = strings.TrimSpace(upstreamAssetID)
	if upstreamAssetID == "" || strings.TrimSpace(name) == "" {
		return &videoMaterialAdapterError{Cause: fmt.Errorf("asset id and name are required"), StatusCode: http.StatusBadRequest}
	}
	body, err := common.Marshal(struct {
		ID   string `json:"Id"`
		Name string `json:"Name"`
	}{ID: upstreamAssetID, Name: name})
	if err != nil {
		return &videoMaterialAdapterError{Cause: err}
	}
	_, requestErr := a.bearer.do(ctx, channel, "UpdateAsset", body)
	return requestErr
}
func (a dxSeedanceVideoMaterialAdapter) DeleteAsset(ctx context.Context, channel *model.Channel, asset *model.VideoAsset) *videoMaterialAdapterError {
	return a.bearer.DeleteAsset(ctx, channel, asset)
}
