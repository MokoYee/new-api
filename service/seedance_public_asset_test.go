package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupSeedancePublicAssetTestDB(t *testing.T) {
	t.Helper()
	setupUnifiedVideoMaterialTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SeedancePublicAsset{}))
	require.NoError(t, model.DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.SeedancePublicAsset{}).Error)
	resolvedVideoMaterialLibraryCache = sync.Map{}
	videoMaterialLibraryChannelCache = sync.Map{}
	t.Cleanup(func() {
		require.NoError(t, model.DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.SeedancePublicAsset{}).Error)
		resolvedVideoMaterialLibraryCache = sync.Map{}
		videoMaterialLibraryChannelCache = sync.Map{}
	})
}

func TestSeedancePublicAssetVerificationCapabilitiesAreExplicit(t *testing.T) {
	tests := []struct {
		name      string
		adapter   videoMaterialAdapter
		supported bool
	}{
		{name: "VVDance", adapter: vvdanceVideoMaterialAdapter{}, supported: true},
		{name: "BytePlus", adapter: bytePlusDanceVideoMaterialAdapter{}, supported: true},
		{name: "SeedanceBearer", adapter: seedanceBearerVideoMaterialAdapter{}, supported: true},
		{name: "Turbo", adapter: turboVideoMaterialAdapter{}},
		{name: "ECloud", adapter: ecloudDanceVideoMaterialAdapter{}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, supported := test.adapter.(videoMaterialPublicAssetVerifier)
			assert.Equal(t, test.supported, supported)
		})
	}
}

func TestValidateSeedancePublicAssetPersistsThirtyDayCache(t *testing.T) {
	setupSeedancePublicAssetTestDB(t)
	logBuffer := captureVideoMaterialTestLogs(t)
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		assert.Equal(t, "GetAsset", r.URL.Query().Get("Action"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.JSONEq(t, `{"Id":"asset-20260903000100-official","ProjectName":"production"}`, string(body))
		writeBytePlusMaterialResponse(t, w, http.StatusOK, `{
			"ResponseMetadata":{"RequestId":"req-public"},
			"Result":{"Id":"asset-20260903000100-official","GroupId":"group-official","Status":"Active"}
		}`)
	}))
	defer server.Close()
	useBytePlusMaterialTestClient(t, server)
	channel := bytePlusDanceTestChannel(server.URL)

	validationErr := ValidateSeedancePublicAssetsForTask(context.Background(), channel, []string{"asset-20260903000100-official"}, "request-one")
	require.Nil(t, validationErr)
	validationErr = ValidateSeedancePublicAssetsForTask(context.Background(), channel, []string{"asset-20260903000100-official"}, "request-two")
	require.Nil(t, validationErr)
	assert.Equal(t, int32(1), requests.Load())
	assert.Contains(t, logBuffer.String(), `| request-two | seedance_public_asset_cache_hit`)
	cacheLine := lastVideoMaterialLogLine(t, logBuffer.String(), "seedance_public_asset_cache_hit")
	assert.Contains(t, cacheLine, `status="active"`)
	assert.NotContains(t, cacheLine, `request_id=`)

	library, err := resolveVideoMaterialLibrary(channel, bytePlusDanceVideoMaterialAdapter{})
	require.NoError(t, err)
	cached, found, err := model.GetSeedancePublicAsset(library.record.ID, "asset-20260903000100-official")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, model.SeedancePublicAssetStatusActive, cached.Status)
	assert.Equal(t, "group-official", cached.UpstreamGroupID)
	assert.InDelta(t, int64(seedancePublicAssetValidationTTL/time.Second), cached.ValidationExpiresAt-cached.LastVerifiedAt, 1)

	require.NoError(t, model.DB.Model(&model.SeedancePublicAsset{}).Where("id = ?", cached.ID).
		Updates(map[string]any{"validation_expires_at": time.Now().Unix() - 1, "verification_lease_until": 0}).Error)
	validationErr = ValidateSeedancePublicAssetsForTask(context.Background(), channel, []string{"asset-20260903000100-official"}, "request-expired")
	require.Nil(t, validationErr)
	assert.Equal(t, int32(2), requests.Load())
}

func TestValidateSeedancePublicAssetRejectsKnownPrivateIDBeforeUpstream(t *testing.T) {
	setupSeedancePublicAssetTestDB(t)
	logBuffer := captureVideoMaterialTestLogs(t)
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		writeBytePlusMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Id":"asset-private-upstream","Status":"Active"}}`)
	}))
	defer server.Close()
	useBytePlusMaterialTestClient(t, server)
	channel := bytePlusDanceTestChannel(server.URL)
	require.NoError(t, model.DB.Create(&model.VideoAsset{
		PublicAssetID: "asset-private-public", UserID: 7, TokenID: 8, Model: "seedance-test",
		ChannelID: channel.Id, Provider: model.VideoAssetProviderBytePlusDance,
		Status: model.VideoAssetStatusCompleted, UpstreamAssetID: "asset-private-upstream",
	}).Error)

	validationErr := ValidateSeedancePublicAssetsForTask(context.Background(), channel, []string{"asset-private-upstream"}, "request-private")
	require.NotNil(t, validationErr)
	assert.Equal(t, "asset_not_found", validationErr.Code)
	assert.Equal(t, int32(0), requests.Load())
	assert.Contains(t, logBuffer.String(), `| request-private | seedance_public_asset_rejected`)
	assert.Contains(t, logBuffer.String(), `reason="known_private_asset"`)
	assert.NotContains(t, lastVideoMaterialLogLine(t, logBuffer.String(), "seedance_public_asset_rejected"), `request_id=`)
	assert.NotContains(t, logBuffer.String(), "material_upstream_request")
}

func TestValidateSeedancePublicAssetNegativeCachesConfirmedMissing(t *testing.T) {
	for _, test := range []struct {
		name    string
		channel func(string) *model.Channel
	}{
		{name: "VVDance", channel: vvdanceMaterialTestChannel},
		{name: "BytePlus", channel: bytePlusDanceTestChannel},
		{name: "SeedanceBearer", channel: seedanceBearerMaterialTestChannel},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupSeedancePublicAssetTestDB(t)
			logBuffer := captureVideoMaterialTestLogs(t)
			var requests atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				assert.Equal(t, "GetAsset", r.URL.Query().Get("Action"))
				writeBytePlusMaterialResponse(t, w, http.StatusNotFound, `{
					"ResponseMetadata":{"RequestId":"upstream-missing","Error":{"Code":"ResourceNotFound","Message":"asset not found"}}
				}`)
			}))
			t.Cleanup(server.Close)
			useBytePlusMaterialTestClient(t, server)
			channel := test.channel(server.URL)

			for _, requestID := range []string{"request-missing", "request-cached-missing"} {
				validationErr := ValidateSeedancePublicAssetsForTaskWithParams(
					context.Background(),
					channel,
					[]string{"asset-20260903000200-missing"},
					map[string]string{"asset-20260903000200-missing": "content[0].image_url.url"},
					requestID,
				)
				require.NotNil(t, validationErr)
				assert.Equal(t, "asset_not_found", validationErr.Code)
				assert.Equal(t, "The parameter `content[0].image_url.url` specified in the request is not valid: The specified asset asset-20260903000200-missing is not found. Request id: "+requestID, validationErr.Message)
				taskErr := TaskErrorWrapperLocal(validationErr, validationErr.Code, validationErr.StatusCode)
				assert.Equal(t, "content[0].image_url.url", taskErr.ArkParam)
			}
			assert.Equal(t, int32(1), requests.Load())

			// 首次查询保留上游错误，缓存拒绝只记命中，且两者使用各自的平台请求 ID。
			output := logBuffer.String()
			assert.Equal(t, 1, strings.Count(output, "material_upstream_request "))
			assert.Equal(t, 1, strings.Count(output, "material_upstream_response "))
			assert.Contains(t, output, `| request-missing | material_upstream_request `)
			assert.Contains(t, output, `| request-missing | material_upstream_response `)
			requestLine := lastVideoMaterialLogLine(t, output, "material_upstream_request")
			assert.Contains(t, requestLine, "Action=GetAsset")
			assert.Contains(t, requestLine, `"Id":"asset-20260903000200-missing"`)
			responseLine := lastVideoMaterialLogLine(t, output, "material_upstream_response")
			assert.Contains(t, responseLine, "status_code=404")
			assert.Contains(t, responseLine, `"RequestId":"upstream-missing"`)
			assert.Contains(t, responseLine, `"Code":"ResourceNotFound"`)
			assert.Contains(t, responseLine, `"Message":"asset not found"`)
			assert.Contains(t, output, `| request-cached-missing | seedance_public_asset_cache_hit`)
			cacheLine := lastVideoMaterialLogLine(t, output, "seedance_public_asset_cache_hit")
			assert.Contains(t, cacheLine, `asset_id="asset-20260903000200-missing"`)
			assert.Contains(t, cacheLine, `status="invalid"`)
			assert.Contains(t, cacheLine, "validation_expires_at=")
			assert.NotContains(t, cacheLine, `request_id=`)
			for part := range strings.SplitSeq(channel.Key, "|") {
				assert.NotContains(t, output, part)
			}
		})
	}
}
