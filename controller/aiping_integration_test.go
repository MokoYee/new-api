package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	aipingpkg "github.com/QuantumNous/new-api/pkg/aiping"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// aipContext 显式建立调用方作用域，测试不会读取个人或生产凭证。
func aipContext(token int, group string) *gin.Context {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/", nil)
	ctx.Set("id", 7)
	ctx.Set("token_id", token)
	common.SetContextKey(ctx, constant.ContextKeyUserQuota, 1)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, group)
	common.SetContextKey(ctx, constant.ContextKeyUsingGroup, group)
	return ctx
}

func aipTestClient(t *testing.T, server *httptest.Server) {
	t.Helper()
	client, err := service.GetHttpClientWithProxy("")
	require.NoError(t, err)
	transport := client.Transport
	client.Transport = server.Client().Transport
	t.Cleanup(func() { client.Transport = transport })
}

func TestAIPingMaterialIntegration(t *testing.T) {
	for _, engine := range []string{"sqlite", "mysql"} {
		t.Run(engine, func(t *testing.T) {
			dsn := os.Getenv("TEST_MYSQL_DSN")
			if engine == "mysql" && dsn == "" {
				t.Skip("TEST_MYSQL_DSN is not configured")
			}
			db := modelManagementDB(t, engine, dsn)
			require.NoError(t, db.AutoMigrate(&model.MaterialLibrary{}, &model.MaterialLibraryChannel{}, &model.VideoAssetGroup{}, &model.VideoAssetGroupMaterialBinding{}, &model.VideoAssetFallbackGroup{}, &model.VideoAssetBinding{}, &model.VideoAsset{}, &model.SeedancePublicAsset{}, &model.VideoVisualValidationSession{}))
			var creates, remoteGroups, validationQueries, deletes, visualCreates, visualQueries, visualDeletes, updates atomic.Int32
			var forbidden, rejectVisual atomic.Bool
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				assert.Equal(t, "Bearer test-key", r.Header.Get("Authorization"))
				isVisual := r.URL.Path == aipingpkg.VisualPath
				isAIPing := r.URL.Path == aipingpkg.AssetPath || isVisual
				if !isAIPing {
					assert.Equal(t, "/bearer/", r.URL.Path)
				}
				var request struct {
					ID          string `json:"Id"`
					GroupID     string `json:"GroupId"`
					ProjectName string `json:"ProjectName"`
					URL         string `json:"URL"`
				}
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.NoError(t, common.Unmarshal(body, &request))
				if isVisual {
					assert.False(t, gjson.GetBytes(body, "ProjectName").Exists())
				} else {
					assert.Equal(t, "default", request.ProjectName)
				}
				action := r.URL.Query().Get("Action")
				switch action {
				case "CreateAssetGroup":
					assert.False(t, isAIPing, "AI-Ping 不能调用上游素材组接口")
					remoteGroups.Add(1)
					_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{"Id":"group-bearer"}}`)
				case "CreateAsset":
					assert.False(t, isVisual)
					id := creates.Add(1)
					if isAIPing {
						assert.Empty(t, request.GroupID)
					}
					_, _ = fmt.Fprintf(w, `{"ResponseMetadata":{"Action":"CreateAsset"},"Result":{"Id":"asset-upstream-%d"}}`, id)
				case "GetAsset":
					assert.False(t, isVisual)
					if isAIPing && forbidden.Load() {
						w.WriteHeader(403)
						_, _ = io.WriteString(w, `{"code":403,"msg":"素材无权限或不存在","data":{"aiping_id":"private-trace"}}`)
						return
					}
					_, _ = fmt.Fprintf(w, `{"ResponseMetadata":{"Action":"GetAsset","Region":"cn-beijing"},"Result":{"Id":%q,"GroupId":"group-provider-internal","ProjectName":"tty0910","Status":"Active","AssetType":"Image","URL":"https://ark-media-asset.tos-cn-beijing.volces.com/actual.jpg"}}`, request.ID)
				case "CreateVisualValidateSession":
					assert.True(t, isVisual)
					assert.JSONEq(t, `{"CallbackURL":"http://example.com/callback"}`, string(body))
					_, _ = io.WriteString(w, `{"Result":{"BytedToken":"aiping-private-session-token","H5Link":"https://ark.volcengine.com/verify/h5?byted_token=aiping-private-session-token"}}`)
				case "GetVisualValidateResult":
					assert.True(t, isVisual)
					assert.JSONEq(t, `{"BytedToken":"aiping-private-session-token"}`, string(body))
					validationQueries.Add(1)
					_, _ = io.WriteString(w, `{"Result":{"GroupId":"group-authenticated"}}`)
				case "CreateVisualAsset":
					assert.True(t, isVisual)
					assert.Equal(t, "group-authenticated", gjson.GetBytes(body, "GroupID").String())
					assert.False(t, gjson.GetBytes(body, "GroupId").Exists())
					assert.NotEmpty(t, gjson.GetBytes(body, "Name").String())
					visualCreates.Add(1)
					if rejectVisual.Load() {
						w.WriteHeader(http.StatusBadRequest)
						_, _ = io.WriteString(w, `{"ResponseMetadata":{"Action":"CreateVisualAsset","Error":{"Code":"validation_error","Message":"visual asset validation failed"}}}`)
						return
					}
					// 真实上游会在 visual 接口响应中错误返回普通 Action，路由不能相信该负向标记。
					_, _ = io.WriteString(w, `{"ResponseMetadata":{"Action":"CreateAsset"},"Result":{"Id":"asset-visual-upstream","Status":"Processing"}}`)
				case "GetVisualAsset":
					assert.True(t, isVisual)
					assert.JSONEq(t, `{"Id":"asset-visual-upstream"}`, string(body))
					visualQueries.Add(1)
					_, _ = io.WriteString(w, `{"ResponseMetadata":{"Action":"GetAsset","Region":"cn-beijing"},"Result":{"Id":"asset-visual-upstream","GroupId":"group-provider-internal","ProjectName":"tty0910","Status":"Active","AssetType":"Image","URL":"https://ark-media-asset.tos-cn-beijing.volces.com/visual.jpg"}}`)
				case "DeleteVisualAsset":
					assert.True(t, isVisual)
					assert.JSONEq(t, `{"Id":"asset-visual-upstream"}`, string(body))
					visualDeletes.Add(1)
					_, _ = io.WriteString(w, `{"ResponseMetadata":{"Action":"DeleteVisualAsset"}}`)
				case "UpdateAsset":
					assert.False(t, isVisual)
					updates.Add(1)
					_, _ = io.WriteString(w, `{"ResponseMetadata":{"Action":"UpdateAsset"}}`)
				case "DeleteAsset":
					assert.False(t, isVisual)
					deletes.Add(1)
					_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{}}`)
				default:
					t.Errorf("unexpected upstream action: %s", r.URL.Query().Get("Action"))
					w.WriteHeader(500)
				}
			}))
			t.Cleanup(server.Close)
			aipTestClient(t, server)
			aiChannel := &model.Channel{Type: constant.ChannelTypeAIPing, Name: "aiping", Key: "test-key", BaseURL: common.GetPointer(server.URL + "/api/v1"), Group: "ai", Models: "doubao-seedance-2-0-260128"}
			otherChannel := &model.Channel{Type: constant.ChannelTypeSeedanceBearer, Name: "bearer", Key: "test-key", BaseURL: common.GetPointer(server.URL + "/bearer"), Group: "other", Models: "doubao-seedance-2-0-260128"}
			require.NoError(t, aiChannel.Insert())
			require.NoError(t, otherChannel.Insert())
			aiCtx := aipContext(700, "ai")
			ungrouped, materialErr := service.CreateUnifiedVideoAsset(aiCtx, dto.VolcArkCreateAssetRequest{ProjectName: "ungrouped-project", URL: "https://source.example/ungrouped.jpg", AssetType: "Image"})
			require.Nil(t, materialErr)
			assert.Zero(t, ungrouped.Asset.GroupID)
			assert.Equal(t, "ungrouped-project", ungrouped.Asset.ProjectName)
			assert.Zero(t, remoteGroups.Load())
			group, materialErr := service.CreateUnifiedVideoAssetGroup(aiCtx, dto.VolcArkCreateAssetGroupRequest{Name: "local-group", ProjectName: "customer-project"})
			require.Nil(t, materialErr)
			require.Empty(t, group.UpstreamGroupID)
			require.Zero(t, remoteGroups.Load())
			assetRecord, materialErr := service.CreateUnifiedVideoAsset(aiCtx, dto.VolcArkCreateAssetRequest{GroupID: group.PublicGroupID, ProjectName: "customer-project", URL: "https://source.example/image.jpg", AssetType: "Image"})
			require.Nil(t, materialErr)
			asset := assetRecord.Asset
			_, materialErr = service.GetUnifiedVideoAsset(aiCtx, asset.PublicAssetID, "customer-project")
			require.Nil(t, materialErr)
			require.NoError(t, db.First(asset, asset.ID).Error)
			assert.Equal(t, "customer-project", asset.ProjectName)
			assert.Equal(t, group.ID, asset.GroupID)
			require.NoError(t, db.First(group, group.ID).Error)
			assert.Empty(t, group.UpstreamGroupID)
			assert.Equal(t, "https://ark-media-asset.tos-cn-beijing.volces.com/actual.jpg", service.UnifiedVideoMaterialAssetPublicURL(asset))
			_, materialErr = service.GetUnifiedVideoAsset(aipContext(701, "ai"), asset.PublicAssetID, "customer-project")
			require.NotNil(t, materialErr)
			assert.Equal(t, 404, materialErr.StatusCode)
			_, materialErr = service.GetUnifiedVideoAsset(aiCtx, asset.PublicAssetID, "tty0910")
			require.NotNil(t, materialErr)

			// 本地组转往需要实体组的渠道时建组；原素材和本地组均不变。
			before := creates.Load()
			transferred, materialErr := service.ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 700, otherChannel.Id, []*model.VideoAsset{asset}, "transfer-out")
			require.Nil(t, materialErr)
			assert.NotEmpty(t, transferred[asset.PublicAssetID])
			assert.Equal(t, before+1, creates.Load())
			assert.EqualValues(t, 1, remoteGroups.Load())
			_, materialErr = service.ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 700, otherChannel.Id, []*model.VideoAsset{asset}, "transfer-out-reuse")
			require.Nil(t, materialErr)
			assert.Equal(t, before+1, creates.Load())
			require.NoError(t, db.First(asset, asset.ID).Error)
			assert.Equal(t, aiChannel.Id, asset.ChannelID)

			otherCtx := aipContext(700, "other")
			remoteGroup, materialErr := service.CreateUnifiedVideoAssetGroup(otherCtx, dto.VolcArkCreateAssetGroupRequest{Name: "remote-group", ProjectName: "customer-project"})
			require.Nil(t, materialErr)
			remoteRecord, materialErr := service.CreateUnifiedVideoAsset(otherCtx, dto.VolcArkCreateAssetRequest{GroupID: remoteGroup.PublicGroupID, ProjectName: "customer-project", URL: "https://source.example/remote.jpg", AssetType: "Image"})
			require.Nil(t, materialErr)
			remoteAsset := remoteRecord.Asset
			_, materialErr = service.GetUnifiedVideoAsset(otherCtx, remoteAsset.PublicAssetID, "customer-project")
			require.Nil(t, materialErr)
			require.NoError(t, db.First(remoteAsset, remoteAsset.ID).Error)
			before = creates.Load()
			groupsBefore := remoteGroups.Load()
			_, materialErr = service.ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 700, aiChannel.Id, []*model.VideoAsset{remoteAsset}, "transfer-in")
			require.Nil(t, materialErr)
			assert.Equal(t, before+1, creates.Load())
			assert.Equal(t, groupsBefore, remoteGroups.Load())
			_, materialErr = service.ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 700, aiChannel.Id, []*model.VideoAsset{remoteAsset}, "transfer-in-reuse")
			require.Nil(t, materialErr)
			assert.Equal(t, before+1, creates.Load())
			forbidden.Store(true)
			_, materialErr = service.ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 700, aiChannel.Id, []*model.VideoAsset{remoteAsset}, "transfer-in-forbidden")
			require.NotNil(t, materialErr)
			assert.Equal(t, before+1, creates.Load(), "含混的 403 不能触发额外上传")
			forbidden.Store(false)
			// 跨 Token 补传后的查询必须使用目标绑定快照，不能按源组所有者路由。
			_, materialErr = service.ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 701, aiChannel.Id, []*model.VideoAsset{remoteAsset}, "transfer-in-other-token")
			require.Nil(t, materialErr)
			_, materialErr = service.ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 701, aiChannel.Id, []*model.VideoAsset{remoteAsset}, "transfer-in-other-token-reuse")
			require.Nil(t, materialErr)
			before = creates.Load()
			_, materialErr = service.ReuploadUnifiedVideoAssetsForTask(context.Background(), 8, 800, aiChannel.Id, []*model.VideoAsset{remoteAsset}, "wrong-user")
			require.NotNil(t, materialErr)
			assert.Equal(t, before, creates.Load())
			publicErr := service.ValidateSeedancePublicAssetsForTask(context.Background(), aiChannel, []string{"asset-official-public"}, "public-check")
			require.NotNil(t, publicErr)
			assert.Equal(t, "public_asset_not_supported", publicErr.Code)

			// 两步认证产生真实组绑定，但保留客户项目和平台组 ID。
			session, materialErr := service.CreateUnifiedVideoVisualValidationSession(aiCtx, dto.VolcArkCreateVisualValidateSessionRequest{ProjectName: "customer-project", CallbackURL: "http://example.com/callback"})
			require.Nil(t, materialErr)
			validated, materialErr := service.GetUnifiedVideoVisualValidationResult(aiCtx, dto.VolcArkGetVisualValidateResultRequest{BytedToken: session.BytedToken, ProjectName: "customer-project"})
			require.Nil(t, materialErr)
			assert.NotEqual(t, "group-authenticated", validated.GroupID)
			authGroup, found, err := model.GetVideoAssetGroupByTokenAndPublicID(700, validated.GroupID)
			require.NoError(t, err)
			require.True(t, found)
			assert.Equal(t, "group-authenticated", authGroup.UpstreamGroupID)
			assert.Equal(t, model.VideoAssetGroupTypeLivenessFace, authGroup.GroupType)
			assert.Equal(t, "customer-project", authGroup.ProjectName)
			_, materialErr = service.GetUnifiedVideoVisualValidationResult(aiCtx, dto.VolcArkGetVisualValidateResultRequest{BytedToken: session.BytedToken, ProjectName: "customer-project"})
			require.Nil(t, materialErr)
			assert.EqualValues(t, 1, validationQueries.Load())
			_, materialErr = service.GetUnifiedVideoVisualValidationResult(aipContext(701, "ai"), dto.VolcArkGetVisualValidateResultRequest{BytedToken: session.BytedToken, ProjectName: "customer-project"})
			require.NotNil(t, materialErr)
			authRecord, materialErr := service.CreateUnifiedVideoAsset(aiCtx, dto.VolcArkCreateAssetRequest{GroupID: authGroup.PublicGroupID, ProjectName: "customer-project", URL: "https://source.example/authorized.jpg", AssetType: "Image"})
			require.Nil(t, materialErr)
			authAsset := authRecord.Asset
			assert.EqualValues(t, 1, visualCreates.Load())
			assert.NotEqual(t, "asset-visual-upstream", authAsset.PublicAssetID)
			require.Nil(t, service.RefreshPendingUnifiedVideoAssetsForTask(context.Background(), []*model.VideoAsset{authAsset}))
			_, materialErr = service.GetUnifiedVideoAsset(aiCtx, authAsset.PublicAssetID, "customer-project")
			require.Nil(t, materialErr)
			require.NoError(t, db.First(authGroup, authGroup.ID).Error)
			assert.Equal(t, "group-authenticated", authGroup.UpstreamGroupID)
			require.NoError(t, db.First(authAsset, authAsset.ID).Error)
			assert.Equal(t, model.VideoAssetStatusCompleted, authAsset.Status)
			assert.Equal(t, "customer-project", authAsset.ProjectName)
			assert.Equal(t, authGroup.ID, authAsset.GroupID)
			assert.Equal(t, "https://ark-media-asset.tos-cn-beijing.volces.com/visual.jpg", service.UnifiedVideoMaterialAssetPublicURL(authAsset))
			_, materialErr = service.GetUnifiedVideoAsset(aipContext(701, "ai"), authAsset.PublicAssetID, "customer-project")
			require.NotNil(t, materialErr)
			assert.Equal(t, http.StatusNotFound, materialErr.StatusCode)

			// 缺少 Action 的历史快照仍按本地认证组识别，保持原有 Token 隔离。
			require.NoError(t, db.Model(authAsset).Update("raw_response", `{}`).Error)
			_, materialErr = service.GetUnifiedVideoAsset(aiCtx, authAsset.PublicAssetID, "customer-project")
			require.Nil(t, materialErr)
			require.NoError(t, db.First(authAsset, authAsset.ID).Error)
			assert.Positive(t, visualQueries.Load())

			_, materialErr = service.UpdateUnifiedVideoAsset(aiCtx, dto.VolcArkUpdateAssetRequest{ID: asset.PublicAssetID, ProjectName: "customer-project", Name: common.GetPointer("ordinary-renamed")})
			require.Nil(t, materialErr)
			assert.EqualValues(t, 1, updates.Load())
			renamed, materialErr := service.UpdateUnifiedVideoAsset(aiCtx, dto.VolcArkUpdateAssetRequest{ID: authAsset.PublicAssetID, ProjectName: "customer-project", Name: common.GetPointer("visual-renamed")})
			require.Nil(t, materialErr)
			assert.Equal(t, "visual-renamed", renamed.Asset.DisplayName)
			assert.EqualValues(t, 1, updates.Load(), "真人素材改名只更新本地，不调用未提供的上游 Action")
			items, total, _, _, materialErr := service.ListUnifiedVideoAssets(aiCtx, dto.VolcArkListAssetsRequest{
				ProjectName: "customer-project", Filter: dto.VolcArkAssetFilter{GroupType: model.VideoAssetGroupTypeLivenessFace},
			})
			require.Nil(t, materialErr)
			assert.EqualValues(t, 1, total)
			require.Len(t, items, 1)
			assert.Equal(t, authAsset.PublicAssetID, items[0].Asset.PublicAssetID)

			for _, requestID := range []string{"visual-other-token", "visual-other-token-reuse"} {
				_, materialErr = service.ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 701, aiChannel.Id, []*model.VideoAsset{authAsset}, requestID)
				require.Nil(t, materialErr)
			}
			assert.EqualValues(t, 1, visualCreates.Load(), "同一有效素材库内复用已认证素材，不重复创建")
			before = creates.Load()
			_, materialErr = service.ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 700, otherChannel.Id, []*model.VideoAsset{authAsset}, "auth-group-transfer")
			require.NotNil(t, materialErr)
			assert.Equal(t, before, creates.Load(), "认证组不能作为普通组复制")
			require.Nil(t, service.DeleteUnifiedVideoAsset(aiCtx, authAsset.PublicAssetID, "customer-project"))
			require.Nil(t, service.DeleteUnifiedVideoAsset(aiCtx, authAsset.PublicAssetID, "customer-project"))
			assert.EqualValues(t, 1, visualDeletes.Load(), "真人素材删除沿用平台幂等性")
			rejectVisual.Store(true)
			before = creates.Load()
			_, materialErr = service.CreateUnifiedVideoAsset(aiCtx, dto.VolcArkCreateAssetRequest{GroupID: authGroup.PublicGroupID, Name: "rejected", ProjectName: "customer-project", URL: "https://source.example/rejected.jpg", AssetType: "Image"})
			require.NotNil(t, materialErr)
			assert.Equal(t, http.StatusBadRequest, materialErr.StatusCode)
			assert.Contains(t, materialErr.Message, "visual asset validation failed")
			assert.EqualValues(t, 2, visualCreates.Load(), "上游明确拒绝后不重复创建")
			assert.Equal(t, before, creates.Load(), "真人素材失败不能退回普通素材接口")

			beforeDeletes := deletes.Load()
			require.Nil(t, service.RequestUnifiedVideoAssetGroupCascadeDeletion(aiCtx, group.PublicGroupID, "customer-project"))
			summary, err := service.RunVideoAssetGroupCleanupOnce(context.Background())
			require.NoError(t, err)
			assert.Equal(t, 1, summary.GroupsCompleted)
			assert.Equal(t, beforeDeletes+1, deletes.Load(), "沿用现有组删除契约，删除主素材")
			_, materialErr = service.GetUnifiedVideoAssetGroup(aiCtx, group.PublicGroupID, "customer-project")
			require.NotNil(t, materialErr)
			assert.Equal(t, 404, materialErr.StatusCode)
			_, materialErr = service.GetUnifiedVideoAsset(aiCtx, asset.PublicAssetID, "customer-project")
			require.NotNil(t, materialErr)
			assert.Equal(t, 404, materialErr.StatusCode)
		})
	}
}

func TestAIPingTaskContract(t *testing.T) {
	var reject atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer test-key", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			if reject.Load() {
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"code":403,"msg":"素材无权限或不存在","data":{"aiping_id":"internal-trace"}}`)
				return
			}
			assert.Equal(t, aipingpkg.TaskPath, r.URL.Path)
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.Contains(t, string(body), `"model":"Doubao-Seedance-2.0"`)
			assert.Contains(t, string(body), `"generate_audio":false`)
			_, _ = io.WriteString(w, `{"id":"cgt-upstream","aiping_id":"internal-trace"}`)
			return
		}
		assert.Equal(t, aipingpkg.TaskPath+"/cgt-upstream", r.URL.Path)
		_, _ = io.WriteString(w, `{"id":"cgt-upstream","status":"succeeded","content":{"video_url":"https://media.example/result.mp4"},"usage":{"completion_tokens":40594,"total_tokens":40594}}`)
	}))
	defer server.Close()
	aipTestClient(t, server)
	platform := constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeAIPing))
	adaptor := relay.GetLegacyTaskAdaptor(platform)
	require.NotNil(t, adaptor)
	info := &relaycommon.RelayInfo{
		OriginModelName: "doubao-seedance-2-0-260128",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeAIPing, ChannelBaseUrl: server.URL + "/api/v1", ApiKey: "test-key", IsModelMapped: true, UpstreamModelName: "Doubao-Seedance-2.0"},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "cgt-platform"},
	}
	ctx := aipContext(700, "ai")
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(`{"model":"doubao-seedance-2-0-260128","content":[{"type":"text","text":"test"}],"generate_audio":false,"duration":4}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	adaptor.Init(info)
	require.Nil(t, adaptor.ValidateRequestAndSetAction(ctx, info))
	body, err := adaptor.BuildRequestBody(ctx, info)
	require.NoError(t, err)
	response, err := adaptor.DoRequest(ctx, info, body)
	require.NoError(t, err)
	id, clientData, taskErr := adaptor.DoResponse(ctx, response, info)
	require.Nil(t, taskErr)
	assert.Equal(t, "cgt-upstream", id)
	assert.Contains(t, string(clientData), "cgt-platform")
	assert.NotContains(t, string(clientData), "internal-trace")
	response, err = adaptor.FetchTask(info.ChannelBaseUrl, info.ApiKey, map[string]any{"task_id": id}, "")
	require.NoError(t, err)
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	result, err := adaptor.ParseTaskResult(data)
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusSuccess, result.Status)
	assert.Equal(t, 40594, result.CompletionTokens)
	assert.True(t, model.IsSeedanceTaskPlatform(platform))
	assert.Equal(t, "seedance", publicTaskPlatform(platform, info.OriginModelName))
	for _, raw := range []string{`{"code":403,"msg":"素材无权限或不存在"}`, `{"status":"failed","error":{"code":"InputImageSensitiveContentDetected.PrivacyInformation","message":"rejected"}}`} {
		result, err := adaptor.ParseTaskResult([]byte(raw))
		require.NoError(t, err)
		assert.Equal(t, model.TaskStatusFailure, result.Status)
		assert.NotEmpty(t, result.Reason)
	}
	classifier := relay.GetTaskAdaptor(platform).(interface {
		ConfirmedMissingVideoAssetBindings(*dto.TaskError, map[string]string) map[string]string
	})
	assert.Nil(t, classifier.ConfirmedMissingVideoAssetBindings(&dto.TaskError{Code: "fail_to_fetch_task", StatusCode: 403, Message: `{"code":403,"msg":"素材无权限或不存在"}`}, map[string]string{"asset-public": "asset-upstream"}))
	reject.Store(true)
	response, err = adaptor.DoRequest(ctx, info, strings.NewReader(`{}`))
	require.NoError(t, err)
	defer response.Body.Close()
	data, err = io.ReadAll(response.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, response.StatusCode)
	assert.Contains(t, string(data), `"code":"HTTP_403"`)
	assert.Contains(t, string(data), `"message":"素材无权限或不存在"`)
	assert.NotContains(t, string(data), "internal-trace")
}
