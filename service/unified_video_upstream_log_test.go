package service

import (
	"context"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/model"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnifiedVideoMaterialUpstreamRegionUsesLatestNonEmptyMetadata(t *testing.T) {
	ctx := WithUnifiedVideoMaterialUpstreamLogging(context.Background(), "CreateAsset")

	firstCall := beginUnifiedVideoMaterialUpstreamCall(ctx, nil, "vvdance", http.MethodPost, "https://upstream.example.com", nil)
	firstCall.finish(ctx, http.StatusOK, []byte(`{"ResponseMetadata":{"Region":"ap-southeast-1"},"Result":{}}`), nil)
	assert.Equal(t, "ap-southeast-1", UnifiedVideoMaterialUpstreamRegion(ctx))

	childCtx := withUnifiedVideoMaterialUpstreamStage(ctx, "GetAsset")
	secondCall := beginUnifiedVideoMaterialUpstreamCall(childCtx, nil, "vvdance", http.MethodPost, "https://upstream.example.com", nil)
	secondCall.finish(childCtx, http.StatusOK, []byte(`{"ResponseMetadata":{"Region":"cn-shanghai"},"Result":{}}`), nil)
	assert.Equal(t, "cn-shanghai", UnifiedVideoMaterialUpstreamRegion(ctx))

	thirdCall := beginUnifiedVideoMaterialUpstreamCall(ctx, nil, "vvdance", http.MethodPost, "https://upstream.example.com", nil)
	thirdCall.finish(ctx, http.StatusOK, []byte(`{"ResponseMetadata":{},"Result":{}}`), nil)
	assert.Equal(t, "cn-shanghai", UnifiedVideoMaterialUpstreamRegion(ctx))
}

func TestUnifiedVideoMaterialUpstreamRegionIgnoresInvalidMetadata(t *testing.T) {
	ctx := WithUnifiedVideoMaterialUpstreamLogging(context.Background(), "GetVisualValidateResult")
	call := beginUnifiedVideoMaterialUpstreamCall(ctx, nil, "seedance_bearer", http.MethodPost, "https://upstream.example.com", nil)
	call.finish(ctx, http.StatusOK, []byte(`{"ResponseMetadata":{"Region":"ap-southeast-1\ninvalid"},"Result":{}}`), nil)

	assert.Empty(t, UnifiedVideoMaterialUpstreamRegion(ctx))
}

func TestUnifiedVideoMaterialUpstreamRegionPersistsMaterialLibraryProjection(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	channel := seedanceBearerMaterialTestChannel("https://region-projection.example.com")
	channel.Id = 93051
	adapter := seedanceBearerVideoMaterialAdapter{}
	library, err := resolveVideoMaterialLibrary(channel, adapter)
	require.NoError(t, err)
	assert.Empty(t, library.record.Region)

	ctx := WithUnifiedVideoMaterialUpstreamLogging(context.Background(), "CreateAssetGroup")
	call := beginUnifiedVideoMaterialUpstreamCall(ctx, channel, adapter.Provider(), http.MethodPost, "https://region-projection.example.com", nil)
	call.finish(ctx, http.StatusOK, []byte(`{"ResponseMetadata":{"Region":"ap-southeast-1"},"Result":{"Id":"group-upstream"}}`), nil)

	regions, err := model.GetMaterialLibraryRegions([]int{library.record.ID})
	require.NoError(t, err)
	assert.Equal(t, "ap-southeast-1", regions[library.record.ID])
}

func TestConfiguredMaterialRegionInitializesLibraryProjection(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	tests := []struct {
		name    string
		channel *model.Channel
		adapter videoMaterialAdapter
		region  string
	}{
		{
			name: "BytePlus",
			channel: func() *model.Channel {
				channel := bytePlusDanceTestChannel("https://ark.ap-southeast-1.byteplusapi.com")
				channel.Id = 93052
				return channel
			}(),
			adapter: bytePlusDanceVideoMaterialAdapter{},
			region:  "ap-southeast-1",
		},
		{
			name: "VVDance optional region",
			channel: func() *model.Channel {
				channel := vvdanceMaterialTestChannel("https://vvdance-region.example.com")
				channel.Id = 93053
				channel.SetSetting(relaydto.ChannelSettings{AssetRegion: "cn-shanghai"})
				return channel
			}(),
			adapter: vvdanceVideoMaterialAdapter{},
			region:  "cn-shanghai",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			library, err := resolveVideoMaterialLibrary(test.channel, test.adapter)
			require.NoError(t, err)
			assert.Equal(t, test.region, library.record.Region)
		})
	}
}
