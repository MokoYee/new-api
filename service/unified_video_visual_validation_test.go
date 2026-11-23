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
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Ark 客户端项目只用于本站隔离；创建和查询上游使用渠道项目，且不能跨 Token 或项目读取会话。
func TestUnifiedVideoVisualValidationUsesArkChannelProject(t *testing.T) {
	for _, clientProject := range []string{"", "default", "client-project"} {
		t.Run("project="+clientProject, func(t *testing.T) {
			setupUnifiedVideoMaterialTestDB(t)
			require.NoError(t, model.DB.AutoMigrate(&model.VideoVisualValidationSession{}, &model.VisualValidationWhitelistUser{}))
			var createCalls, resultCalls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					ProjectName string `json:"ProjectName"`
					BytedToken  string `json:"BytedToken"`
				}
				require.NoError(t, common.DecodeJson(r.Body, &request))
				assert.Equal(t, "YY2026103001", request.ProjectName)
				switch r.URL.Query().Get("Action") {
				case "CreateVisualValidateSession":
					createCalls.Add(1)
					writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"BytedToken":"vvs-project-session","H5Link":"https://ark.example.com/h5?pl=project-signature"}}`)
				case "GetVisualValidateResult":
					resultCalls.Add(1)
					assert.Equal(t, "vvs-project-session", request.BytedToken)
					writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"GroupId":"upstream-liveness-group"}}`)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			useSeedanceBearerMaterialTestClient(t, server)
			channel := &model.Channel{
				Id: 312, Type: constant.ChannelTypeBytePlusDance, Name: "visual-project-channel", Key: "video-key|material-access|material-secret",
				Status: common.ChannelStatusEnabled, Group: "default", BaseURL: common.GetPointer(server.URL),
			}
			channel.SetSetting(relaydto.ChannelSettings{AssetBaseURL: server.URL, AssetRegion: "cn-beijing", AssetProjectName: "YY2026103001"})
			require.NoError(t, model.DB.Create(channel).Error)
			created, materialErr := CreateUnifiedVideoVisualValidationSession(newUnifiedVideoMaterialTestContext(t, 820394, "default"), dto.VolcArkCreateVisualValidateSessionRequest{
				CallbackURL: "https://example.com/verification/callback", ProjectName: clientProject,
			})
			require.Nil(t, materialErr)
			require.NotNil(t, created)
			assert.Equal(t, "vvs-project-session", created.BytedToken)
			assert.Equal(t, "https://example.com/verification/callback", created.CallbackURL)
			session, found, err := model.GetVideoVisualValidationSession(820394, created.BytedToken)
			require.NoError(t, err)
			require.True(t, found)
			publicProject := clientProject
			if publicProject == "" {
				publicProject = "default"
			}
			assert.Equal(t, publicProject, session.ProjectName)
			for _, forbidden := range []struct {
				tokenID int
				project string
			}{{820395, clientProject}, {820394, "other-client-project"}} {
				result, denied := GetUnifiedVideoVisualValidationResult(newUnifiedVideoMaterialTestContext(t, forbidden.tokenID, "default"), dto.VolcArkGetVisualValidateResultRequest{
					BytedToken: created.BytedToken, ProjectName: forbidden.project,
				})
				assert.Nil(t, result)
				require.NotNil(t, denied)
				assert.Equal(t, http.StatusNotFound, denied.StatusCode)
			}
			assert.Zero(t, resultCalls.Load(), "越权请求不能查询上游")
			request := dto.VolcArkGetVisualValidateResultRequest{BytedToken: created.BytedToken, ProjectName: clientProject}
			result, materialErr := GetUnifiedVideoVisualValidationResult(newUnifiedVideoMaterialTestContext(t, 820394, "default"), request)
			require.Nil(t, materialErr)
			require.NotNil(t, result)
			assert.NotEqual(t, "upstream-liveness-group", result.GroupID)
			group, found, err := model.GetVideoAssetGroupByTokenAndPublicID(820394, result.GroupID)
			require.NoError(t, err)
			require.True(t, found)
			assert.Equal(t, publicProject, group.ProjectName)
			assert.Equal(t, channel.Id, group.ChannelID)
			assert.Equal(t, "upstream-liveness-group", group.UpstreamGroupID)
			replayed, materialErr := GetUnifiedVideoVisualValidationResult(newUnifiedVideoMaterialTestContext(t, 820394, "default"), request)
			require.Nil(t, materialErr)
			require.NotNil(t, replayed)
			assert.Equal(t, result.GroupID, replayed.GroupID)
			assert.EqualValues(t, 1, createCalls.Load())
			assert.EqualValues(t, 1, resultCalls.Load())
		})
	}
}

func TestResolveVisualValidationTargetURLDecryptsPLAndPreservesAllParameters(t *testing.T) {
	key, err := base64.StdEncoding.DecodeString(visualValidationKYCKeyBase64)
	require.NoError(t, err)
	block, err := aes.NewCipher(key)
	require.NoError(t, err)
	gcm, err := cipher.NewGCM(block)
	require.NoError(t, err)
	nonce := make([]byte, gcm.NonceSize())
	_, err = rand.Read(nonce)
	require.NoError(t, err)
	ciphertext := gcm.Seal(nil, nonce, []byte("https://h5-v2.kych5.com/verify?token=secret&uid=upstream-uid"), nil)
	pl := base64.RawURLEncoding.EncodeToString(append(nonce, ciphertext...))

	resolved, err := resolveVisualValidationTargetURL("https://ark.volcengine.com/authorization?pl=" + url.QueryEscape(pl) + "&uid=upstream-uid")
	require.NoError(t, err)
	assert.Equal(t, "https://h5-v2.kych5.com/verify?token=secret&uid=upstream-uid", resolved)
}

func TestUnifiedVideoVisualValidationCreatesAndRegistersSeedanceBearerGroup(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoVisualValidationSession{}, &model.VisualValidationWhitelistUser{}))
	var resultCalls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.URL.Query().Get("Action") {
		case "CreateVisualValidateSession":
			assert.JSONEq(t, `{"CallbackURL":"http://example.com/callback","ProjectName":"default"}`, string(body))
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"BytedToken":"vvs-unified-session","H5Link":"https://ark.volcengine.com/verify/h5?byted_token=vvs-unified-session","CallbackURL":"http://example.com/callback"}}`)
		case "GetVisualValidateResult":
			resultCalls.Add(1)
			writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"GroupId":"group-unified-liveness"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	useSeedanceBearerMaterialTestClient(t, server)
	insertUnifiedSeedanceBearerChannel(t, 190, server.URL, "default")

	createContext := newUnifiedVideoMaterialTestContext(t, 1900, "default")
	created, materialErr := CreateUnifiedVideoVisualValidationSession(createContext, dto.VolcArkCreateVisualValidateSessionRequest{
		CallbackURL: "http://example.com/callback",
	})
	require.Nil(t, materialErr)
	require.NotNil(t, created)
	assert.Equal(t, "vvs-unified-session", created.BytedToken)
	assert.Equal(t, "http://example.com/callback", created.CallbackURL)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 190).Update("status", common.ChannelStatusManuallyDisabled).Error)

	resultContext := newUnifiedVideoMaterialTestContext(t, 1900, "default")
	result, materialErr := GetUnifiedVideoVisualValidationResult(resultContext, dto.VolcArkGetVisualValidateResultRequest{
		BytedToken: created.BytedToken,
	})
	require.Nil(t, materialErr)
	require.NotNil(t, result)
	assert.NotEqual(t, "group-unified-liveness", result.GroupID)
	assert.True(t, strings.HasPrefix(result.GroupID, "group-"))
	assert.Equal(t, 190, resultContext.GetInt("channel_id"))
	assert.Equal(t, "seedance-material", resultContext.GetString("channel_name"))

	replayed, materialErr := GetUnifiedVideoVisualValidationResult(resultContext, dto.VolcArkGetVisualValidateResultRequest{
		BytedToken: created.BytedToken, ProjectName: "default",
	})
	require.Nil(t, materialErr)
	assert.Equal(t, result.GroupID, replayed.GroupID)
	assert.EqualValues(t, 1, resultCalls.Load())

	group, found, err := model.GetVideoAssetGroupByTokenAndPublicID(1900, result.GroupID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, model.VideoAssetGroupTypeLivenessFace, group.GroupType)
	assert.Equal(t, 190, group.ChannelID)
	assert.Equal(t, "group-unified-liveness", group.UpstreamGroupID)
}

func TestUnifiedVideoVisualValidationSupportsVVDanceWithPlatformPublicGroupID(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoVisualValidationSession{}, &model.VisualValidationWhitelistUser{}))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		switch r.URL.Query().Get("Action") {
		case "CreateVisualValidateSession":
			assert.JSONEq(t, `{"CallbackURL":"http://example.com/callback","ProjectName":"default"}`, string(body))
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"BytedToken":"vvs-vv-unified","H5Link":"https://ark.volcengine.com/verify/h5?byted_token=vvs-vv-unified","CallbackURL":"http://example.com/callback"}}`)
		case "GetVisualValidateResult":
			assert.JSONEq(t, `{"BytedToken":"vvs-vv-unified","ProjectName":"default"}`, string(body))
			writeVVDanceMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"Status":"accepted","ResultCode":"10000","GroupId":"group-vv-upstream"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	insertVVDanceAssetTestChannel(t, 194, server.URL, "default", common.ChannelStatusEnabled)

	createContext := newUnifiedVideoMaterialTestContext(t, 1950, "default")
	created, materialErr := CreateUnifiedVideoVisualValidationSession(createContext, dto.VolcArkCreateVisualValidateSessionRequest{
		CallbackURL: "http://example.com/callback", ProjectName: "default",
	})
	require.Nil(t, materialErr)
	require.NotNil(t, created)

	resultContext := newUnifiedVideoMaterialTestContext(t, 1950, "default")
	result, materialErr := GetUnifiedVideoVisualValidationResult(resultContext, dto.VolcArkGetVisualValidateResultRequest{
		BytedToken: created.BytedToken, ProjectName: "default",
	})
	require.Nil(t, materialErr)
	require.NotNil(t, result)
	assert.NotEqual(t, "group-vv-upstream", result.GroupID)
	assert.True(t, strings.HasPrefix(result.GroupID, "group-"))

	group, found, err := model.GetVideoAssetGroupByTokenAndPublicID(1950, result.GroupID)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "group-vv-upstream", group.UpstreamGroupID)
	assert.Equal(t, model.VideoAssetGroupTypeLivenessFace, group.GroupType)
}

func TestUnifiedVideoVisualValidationRejectsUnsupportedConfiguredAdapter(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoVisualValidationSession{}, &model.VisualValidationWhitelistUser{}))
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("unsupported adapter must not call upstream")
	}))
	defer server.Close()
	insertUnifiedTurboChannel(t, 191, server.URL, "default", false)
	ctx := newUnifiedVideoMaterialTestContext(t, 1901, "default")

	result, materialErr := CreateUnifiedVideoVisualValidationSession(ctx, dto.VolcArkCreateVisualValidateSessionRequest{
		CallbackURL: "http://example.com/callback", ProjectName: "default",
	})

	assert.Nil(t, result)
	require.NotNil(t, materialErr)
	assert.Equal(t, "visual_validation_not_supported", materialErr.Code)
	assert.Equal(t, http.StatusNotImplemented, materialErr.StatusCode)
}

func TestUnifiedVideoVisualValidationRejectsExpiredSession(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoVisualValidationSession{}, &model.VisualValidationWhitelistUser{}))
	const bytedToken = "vvs-expired"
	require.NoError(t, model.InsertVideoVisualValidationSession(&model.VideoVisualValidationSession{
		UserID: 7, TokenID: 1902, ChannelID: 192, Provider: model.VideoAssetProviderSeedanceBearer,
		ProjectName: model.VideoAssetDefaultProjectName, ExpiresAt: common.GetTimestamp() - 1,
	}, bytedToken))
	ctx := newUnifiedVideoMaterialTestContext(t, 1902, "default")

	result, materialErr := GetUnifiedVideoVisualValidationResult(ctx, dto.VolcArkGetVisualValidateResultRequest{
		BytedToken: bytedToken, ProjectName: "default",
	})

	assert.Nil(t, result)
	require.NotNil(t, materialErr)
	assert.Equal(t, "visual_validation_session_expired", materialErr.Code)
	assert.Equal(t, http.StatusGone, materialErr.StatusCode)
}

func TestUnifiedVideoVisualValidationReturnsEmptyGroupWhenUpstreamIsStillProcessing(t *testing.T) {
	setupUnifiedVideoMaterialTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.VideoVisualValidationSession{}, &model.VisualValidationWhitelistUser{}))
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSeedanceBearerMaterialResponse(t, w, http.StatusOK, `{"ResponseMetadata":{},"Result":{"GroupId":""}}`)
	}))
	defer server.Close()
	useSeedanceBearerMaterialTestClient(t, server)
	insertUnifiedSeedanceBearerChannel(t, 193, server.URL, "default")
	const bytedToken = "vvs-processing"
	require.NoError(t, model.InsertVideoVisualValidationSession(&model.VideoVisualValidationSession{
		UserID: 7, TokenID: 1903, ChannelID: 193, Provider: model.VideoAssetProviderSeedanceBearer,
		ProjectName: model.VideoAssetDefaultProjectName, ExpiresAt: common.GetTimestamp() + 1800,
	}, bytedToken))

	ctx := newUnifiedVideoMaterialTestContext(t, 1903, "default")
	result, materialErr := GetUnifiedVideoVisualValidationResult(ctx, dto.VolcArkGetVisualValidateResultRequest{
		BytedToken: bytedToken,
	})

	require.Nil(t, materialErr)
	require.NotNil(t, result)
	assert.Empty(t, result.GroupID)
	var groupCount int64
	require.NoError(t, model.DB.Model(&model.VideoAssetGroup{}).Where("token_id = ?", 1903).Count(&groupCount).Error)
	assert.Zero(t, groupCount)
}

func TestRedactVideoVisualValidationPayloadRedactsCredentials(t *testing.T) {
	redacted := RedactVideoVisualValidationPayload("CreateVisualValidateSession", []byte(`{
		"ResponseMetadata":{},
		"Result":{"BytedToken":"vvs-secret","H5Link":"https://ark.example.com/h5?byted_token=vvs-secret"}
	}`))

	assert.Contains(t, string(redacted), "vvs-secret")
	assert.Contains(t, string(redacted), `"BytedToken":"vvs-***cret"`)
	assert.Contains(t, string(redacted), `"H5Link":"https://ark.example.com/h5?byted_token=vvs-secret"`)
	assert.NotContains(t, string(redacted), `pl=`)

	redactedH5 := RedactVideoVisualValidationLogValue(
		"H5Link",
		"https://ark.volcengine.com/authorization?pl=abcdefghijklmnopqrstuvwxyz0123456789&uid=uid-123",
	)
	assert.Contains(t, redactedH5, "pl=abcd***6789")
	assert.Contains(t, redactedH5, "uid=uid-123")
	assert.NotContains(t, redactedH5, "abcdefghijklmnopqrstuvwxyz0123456789")
	redactedPending := RedactVideoVisualValidationPayload("GetVisualValidateResult", []byte(`{
		"ResponseMetadata":{"Error":{"Code":"NotFound.202603311449168C23BA26ABCDEF123456",
		"Data":{"__Message.parameter":"202603311449168C23BA26ABCDEF123456"}}}
	}`))
	assert.NotContains(t, string(redactedPending), "202603311449168C23BA26ABCDEF123456")
	assert.Contains(t, string(redactedPending), "NotFound.202603311449168C23BA26************")

	assert.Equal(t,
		"202603311449168C23BA26************",
		RedactVideoVisualValidationLogValue("BytedToken", "202603311449168C23BA26ABCDEF123456"),
	)
}

func TestVideoVisualValidationLogPayloadKeepsDiagnosticEvents(t *testing.T) {
	payload := []byte(`{"BytedToken":"vvs-searchable-token","H5Link":"https://ark.example.com/h5?pl=full-signature"}`)

	for _, test := range []struct {
		action string
		event  string
	}{
		{action: "CreateVisualValidateSession", event: "material_client_response"},
		{action: "GetVisualValidateResult", event: "material_client_request"},
		{action: "GetVisualValidateResult", event: "material_upstream_request"},
		{action: "GetVisualValidateResult", event: "material_upstream_response"},
	} {
		assert.Equal(t, string(payload), string(VideoVisualValidationLogPayload(test.action, test.event, payload)))
	}

	redacted := VideoVisualValidationLogPayload("CreateVisualValidateSession", "material_client_request", payload)
	assert.NotContains(t, string(redacted), "full-signature")
}

func TestNormalizeVideoVisualValidationCallbackURLRejectsUnsafeTargets(t *testing.T) {
	for _, callbackURL := range []string{
		"https://1.1.1.1/callback",
		"https://127.0.0.1/callback",
		"https://user:pass@example.com/callback",
		"https://example.com/callback#fragment",
	} {
		_, err := normalizeVideoVisualValidationCallbackURL(callbackURL)
		require.Error(t, err, callbackURL)
	}
}

func TestNormalizeVideoVisualValidationCallbackURLAllowsHTTPDomain(t *testing.T) {
	callbackURL, err := normalizeVideoVisualValidationCallbackURL("http://example.com/callback")
	require.NoError(t, err)
	assert.Equal(t, "http://example.com/callback", callbackURL)
}
