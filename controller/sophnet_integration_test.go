package controller

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// 素材与任务报文来自 20260924 报告，私有 ID 保留原格式；签名 URL 使用无凭证夹具。
const (
	sophnetTestTaskPath  = "/api/open-apis/projects/easyllms/videogenerator/volces/tasks/"
	sophnetTestAssetPath = "/api/open-apis/projects/easyllms/videogenerator/volces/ark"
	sophnetTestGroupID   = "hbg-s7qxRbFxN9sa86ZifdCQ"
	sophnetTestAssetID   = "hb-52snK7vjPaw9S55Oc4Xk"
	sophnetMissingAsset  = "{\"error\":{\"code\":\"InvalidParameter\",\"message\":\"The parameter `content[1].image_url.url` specified in the request is not valid: The specified asset asset-does-not-exist-20991231 is not found. Request id: 021790241021697a71fb5caa63bcd7df8c9e328d4d305c2ec8644\",\"param\":\"content[1].image_url.url\",\"type\":\"BadRequest\"}}"
	// 20261010 实测：已登记的 hb ID 被删除后，任务报错点名隐藏的 Ark ID；随机 hb ID 则返回无错误码的包装体。
	sophnetDeletedAsset        = "{\"error\":{\"code\":\"InvalidParameter\",\"message\":\"The parameter `content[1].image_url.url` specified in the request is not valid: The specified asset asset-20261010190544-xfh99 is not found. Request id: 0217916303805734e2842eb712e854fa24899212a499930eab732\",\"param\":\"content[1].image_url.url\",\"type\":\"BadRequest\"}}"
	sophnetWrappedMissingAsset = `{"error":{"code":"","message":"素材不存在或无权访问 (request id: 20261010110133275555696ZxmTWWcl)","type":"new_api_error"}}`
	sophnetAssetNotFound       = `{"ResponseMetadata":{"Action":"GetAsset","Error":{"Code":"NotFound.asset_id","Data":{"__Message.parameter":"asset_id","__Message.resourceContent":"asset-20261010190544-xfh99","__Message.resourceType":"asset"},"Message":"The specified asset asset-20261010190544-xfh99 is not found."},"Region":"cn-beijing","RequestId":"20261010190618DFA4A62D051A55AB7D79","Service":"ark","Version":"2024-01-01"}}`
)

func TestSophnetMaterialIntegration(t *testing.T) {
	for _, engine := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(engine, func(t *testing.T) {
			dsn := ""
			if engine != "sqlite" {
				envName := "TEST_MYSQL_DSN"
				if engine == "postgres" {
					envName = "TEST_POSTGRES_DSN"
				}
				dsn = os.Getenv(envName)
				if dsn == "" {
					t.Skip(envName + " is not configured")
				}
			}
			db := modelManagementDB(t, engine, dsn)
			require.NoError(t, db.AutoMigrate(&model.MaterialLibrary{}, &model.MaterialLibraryChannel{}, &model.VideoAssetGroup{}, &model.VideoAssetGroupMaterialBinding{}, &model.VideoAssetFallbackGroup{}, &model.VideoAssetBinding{}, &model.VideoAssetCreationAttempt{}, &model.VideoAsset{}, &model.SeedancePublicAsset{}))
			var creates, groupCreates, deletes, createStatus atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, sophnetTestAssetPath, r.URL.Path)
				assert.Equal(t, "Bearer test-key", r.Header.Get("Authorization"))
				assert.Equal(t, "2024-01-01", r.URL.Query().Get("Version"))
				w.Header().Set("Content-Type", "application/json")
				var request struct {
					ID          string `json:"Id"`
					GroupID     string `json:"GroupId"`
					ProjectName string `json:"ProjectName"`
				}
				require.NoError(t, common.DecodeJson(r.Body, &request))
				assert.Equal(t, "default", request.ProjectName)
				switch r.URL.Query().Get("Action") {
				case "CreateAssetGroup":
					id := groupCreates.Add(1)
					_, _ = fmt.Fprintf(w, `{"ResponseMetadata":{},"Result":{"Id":"%s-%d"}}`, sophnetTestGroupID, id)
				case "CreateAsset":
					id := creates.Add(1)
					assert.True(t, strings.HasPrefix(request.GroupID, sophnetTestGroupID))
					if status := createStatus.Load(); status != 0 {
						w.WriteHeader(int(status))
						if status == 200 {
							_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{}}`)
						}
						return
					}
					_, _ = fmt.Fprintf(w, `{"ResponseMetadata":{},"Result":{"Id":"%s-%d"}}`, sophnetTestAssetID, id)
				case "GetAsset":
					// 详情只有 URL，没有 AssetUri；引用仍由平台私有绑定生成。
					_, _ = fmt.Fprintf(w, `{"ResponseMetadata":{"Region":"cn-beijing"},"Result":{"Id":"%s","Status":"Active","ProjectName":"shushikj","URL":"https://ark-media-asset.tos-cn-beijing.volces.com/reference.jpg"}}`, request.ID)
				case "DeleteAsset":
					deletes.Add(1)
					_, _ = io.WriteString(w, `{"ResponseMetadata":{},"Result":{}}`)
				default:
					t.Errorf("unexpected material action: %s", r.URL.Query().Get("Action"))
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			t.Cleanup(server.Close)
			aipTestClient(t, server)
			channel := &model.Channel{Type: constant.ChannelTypeSophnet, Name: "sophnet", Key: "test-key", BaseURL: common.GetPointer(server.URL), Group: "sophnet", Models: "sophvideo-2.0"}
			require.NoError(t, validateChannel(channel, true))
			require.NoError(t, channel.Insert())
			ctx := aipContext(720, "sophnet")
			ctx.Request.Header.Set("Idempotency-Key", "sophnet-group")
			group, materialErr := service.CreateUnifiedVideoAssetGroup(ctx, dto.VolcArkCreateAssetGroupRequest{Name: "reference"})
			require.Nil(t, materialErr)
			assert.True(t, strings.HasPrefix(group.PublicGroupID, "group-"))
			assert.NotEqual(t, group.UpstreamGroupID, group.PublicGroupID)
			replayedGroup, materialErr := service.CreateUnifiedVideoAssetGroup(ctx, dto.VolcArkCreateAssetGroupRequest{Name: "reference"})
			require.Nil(t, materialErr)
			assert.Equal(t, group.PublicGroupID, replayedGroup.PublicGroupID)
			assert.EqualValues(t, 1, groupCreates.Load())

			ctx.Request.Header.Set("Idempotency-Key", "sophnet-asset")
			input := dto.VolcArkCreateAssetRequest{GroupID: group.PublicGroupID, URL: "https://source.example/reference.jpg", AssetType: "Image"}
			record, materialErr := service.CreateUnifiedVideoAsset(ctx, input)
			require.Nil(t, materialErr)
			asset := record.Asset
			replayedAsset, materialErr := service.CreateUnifiedVideoAsset(ctx, input)
			require.Nil(t, materialErr)
			assert.Equal(t, asset.PublicAssetID, replayedAsset.Asset.PublicAssetID)
			assert.EqualValues(t, 1, creates.Load())
			_, materialErr = service.GetUnifiedVideoAsset(ctx, asset.PublicAssetID, "")
			require.Nil(t, materialErr)
			require.NoError(t, db.First(asset, asset.ID).Error)
			assert.Equal(t, model.VideoAssetProviderSophnet, asset.Provider)
			assert.Equal(t, model.VideoAssetStatusCompleted, asset.Status)
			publicAsset := unifiedVideoMaterialAssetToDTO(service.UnifiedVideoAssetRecord{Asset: asset, Group: group})
			assert.True(t, strings.HasPrefix(publicAsset.ID, "asset-"))
			assert.Equal(t, "asset://"+asset.PublicAssetID, asset.PublicAssetURL())
			assert.Equal(t, "https://ark-media-asset.tos-cn-beijing.volces.com/reference.jpg", publicAsset.URL)
			_, materialErr = service.GetUnifiedVideoAsset(aipContext(721, "sophnet"), asset.PublicAssetID, "")
			require.NotNil(t, materialErr)
			assert.Equal(t, http.StatusNotFound, materialErr.StatusCode)

			// 同凭证另一渠道仍隔离；目标 Token 的补传缓存不得覆盖源绑定。
			target := &model.Channel{Type: constant.ChannelTypeSophnet, Name: "target", Key: "test-key", BaseURL: common.GetPointer(server.URL), Group: "target", Models: "sophvideo-2.0"}
			require.NoError(t, target.Insert())
			for _, targetToken := range []int{720, 721} {
				for range 2 {
					bindings, transferErr := service.ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, targetToken, target.Id, []*model.VideoAsset{asset}, "sophnet-transfer")
					require.Nil(t, transferErr)
					assert.True(t, strings.HasPrefix(bindings[asset.PublicAssetID], "asset://hb-"))
				}
			}
			assert.EqualValues(t, 3, creates.Load())
			_, materialErr = service.ReuploadUnifiedVideoAssetsForTask(context.Background(), 8, 800, target.Id, []*model.VideoAsset{asset}, "wrong-user")
			require.NotNil(t, materialErr)
			assert.EqualValues(t, 3, creates.Load())
			require.NoError(t, db.First(asset, asset.ID).Error)
			assert.Equal(t, channel.Id, asset.ChannelID)
			assert.Equal(t, sophnetTestAssetID+"-1", asset.UpstreamAssetID)
			require.Nil(t, service.ValidateSeedancePublicAssetsForTask(context.Background(), channel, []string{"asset-20260224190652-n8sd2"}, "sophnet-public"))

			// 未知 5xx、成功体缺 ID、空拒绝体均不能自动重放素材写入。
			for _, status := range []int{500, 200, 404} {
				createStatus.Store(int32(status))
				before := creates.Load()
				failureCtx := aipContext(720, "sophnet")
				failureCtx.Request.Header.Set("Idempotency-Key", fmt.Sprintf("failure-%d", status))
				for range 2 {
					_, materialErr = service.CreateUnifiedVideoAsset(failureCtx, input)
					require.NotNil(t, materialErr)
				}
				assert.Equal(t, before+1, creates.Load())
			}
			require.Nil(t, service.DeleteUnifiedVideoAsset(ctx, asset.PublicAssetID, ""))
			require.Nil(t, service.DeleteUnifiedVideoAsset(ctx, asset.PublicAssetID, ""))
			assert.EqualValues(t, 1, deletes.Load())
		})
	}
}

func TestSophnetTaskContract(t *testing.T) {
	platform := constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSophnet))
	adaptor := relay.GetLegacyTaskAdaptor(platform)
	require.NotNil(t, adaptor)
	var reject atomic.Int32
	var queryReject atomic.Int32
	var flagsEnabled atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer test-key", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			assert.Equal(t, sophnetTestTaskPath, r.URL.Path)
			if status := reject.Load(); status != 0 {
				w.WriteHeader(int(status))
				if status == 500 {
					_, _ = io.WriteString(w, `{"error":null,"message":"服务器内部错误，请稍后重试","request_id":"6pTEI5W9v46EFgQNPIebFC","result":null,"status":1,"timestamp":1790240999495}`)
				}
				return
			}
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			assert.Equal(t, "sophvideo-2.0", gjson.GetBytes(body, "model").String())
			assert.Equal(t, strconv.FormatBool(flagsEnabled.Load()), gjson.GetBytes(body, "generate_audio").Raw)
			assert.Equal(t, strconv.FormatBool(flagsEnabled.Load()), gjson.GetBytes(body, "watermark").Raw)
			assert.Equal(t, "first_frame", gjson.GetBytes(body, "content.1.role").String())
			assert.Equal(t, "asset://"+sophnetTestAssetID, gjson.GetBytes(body, "content.1.image_url.url").String())
			assert.Equal(t, "0", gjson.GetBytes(body, "seed").Raw)
			assert.Equal(t, "true", gjson.GetBytes(body, "return_last_frame").Raw)
			assert.Equal(t, "mp4", gjson.GetBytes(body, "output_format").String())
			_, _ = io.WriteString(w, `{"id":"6OrUKq7rn5ptdMHgL4N5i"}`)
			return
		}
		assert.Equal(t, sophnetTestTaskPath+"6OrUKq7rn5ptdMHgL4N5i", r.URL.Path)
		if status := queryReject.Load(); status != 0 {
			w.WriteHeader(int(status))
			_, _ = io.WriteString(w, `{"error":null}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"6OrUKq7rn5ptdMHgL4N5i","status":"succeeded","output_format":"mp4","content":{"video_url":"https://video.volcvideo.com/result.mp4","last_frame_url":"https://video.volcvideo.com/last.png"},"usage":{"completion_tokens":40594,"total_tokens":40594}}`)
	}))
	defer server.Close()
	aipTestClient(t, server)
	info := &relaycommon.RelayInfo{
		OriginModelName: "doubao-seedance-2-0-260128",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeSophnet, ChannelBaseUrl: server.URL, ApiKey: "test-key", IsModelMapped: true, UpstreamModelName: "sophvideo-2.0"},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_sophnet_public"},
	}
	adaptor.Init(info)
	// 水印和首帧音频开关均透传，显式 false 和零值不得在转换时丢失。
	for _, enabled := range []bool{false, true} {
		t.Run("首帧开关="+strconv.FormatBool(enabled), func(t *testing.T) {
			flagsEnabled.Store(enabled)
			ctx := aipContext(720, "sophnet")
			requestBody := fmt.Sprintf(`{"model":"doubao-seedance-2-0-260128","content":[{"type":"text","text":"test"},{"type":"image_url","image_url":{"url":"asset://%s"},"role":"first_frame"}],"generate_audio":%t,"watermark":%t,"return_last_frame":true,"seed":0,"output_format":"mp4","duration":5}`, sophnetTestAssetID, enabled, enabled)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", strings.NewReader(requestBody))
			ctx.Request.Header.Set("Content-Type", "application/json")
			require.Nil(t, adaptor.ValidateRequestAndSetAction(ctx, info))
			body, err := adaptor.BuildRequestBody(ctx, info)
			require.NoError(t, err)
			response, err := adaptor.DoRequest(ctx, info, body)
			require.NoError(t, err)
			id, clientData, taskErr := adaptor.DoResponse(ctx, response, info)
			require.Nil(t, taskErr)
			assert.Equal(t, "6OrUKq7rn5ptdMHgL4N5i", id)
			assert.Contains(t, string(clientData), info.PublicTaskID)
			assert.NotContains(t, string(clientData), id)
		})
	}
	assert.True(t, model.IsSeedanceTaskPlatform(platform))
	assert.Equal(t, "seedance", publicTaskPlatform(platform, "sophvideo-2.0"))
	response, err := adaptor.FetchTask(info.ChannelBaseUrl, info.ApiKey, map[string]any{"task_id": "6OrUKq7rn5ptdMHgL4N5i"}, "")
	require.NoError(t, err)
	data, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	require.NoError(t, err)
	result, err := adaptor.ParseTaskResult(data)
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusSuccess, result.Status)
	assert.Equal(t, "https://video.volcvideo.com/result.mp4", result.Url)
	assert.Equal(t, 40594, result.CompletionTokens)
	// 查询沿用统一公开协议，保留上游视频、尾帧地址和 usage，不泄漏随机任务 ID。
	task := &model.Task{TaskID: info.PublicTaskID, Status: model.TaskStatus(result.Status), Data: data,
		Properties:  model.Properties{OriginModelName: info.OriginModelName},
		PrivateData: model.TaskPrivateData{VolcArkContext: &model.VolcArkTaskContext{GenerateAudio: true, OutputFormat: "mp4"}}}
	publicResponse := relay.TaskModel2VideoGenerationTask(task)
	assert.Equal(t, info.PublicTaskID, publicResponse.ID)
	assert.Equal(t, "succeeded", publicResponse.Status)
	require.NotNil(t, publicResponse.Content)
	assert.Equal(t, result.Url, publicResponse.Content.VideoURL)
	assert.Equal(t, "https://video.volcvideo.com/last.png", publicResponse.Content.LastFrameURL)
	require.NotNil(t, publicResponse.Usage)
	assert.Equal(t, 40594, publicResponse.Usage.CompletionTokens)
	arkResponse := relay.TaskModel2VolcArkVideoTask(task)
	assert.Equal(t, publicResponse.ID, arkResponse.ID)
	assert.Equal(t, publicResponse.Status, arkResponse.Status)
	require.NotNil(t, arkResponse.Content)
	assert.Equal(t, publicResponse.Content.VideoURL, arkResponse.Content.VideoURL)
	assert.Equal(t, publicResponse.Content.LastFrameURL, arkResponse.Content.LastFrameURL)
	require.NotNil(t, arkResponse.Usage)
	assert.Equal(t, 40594, arkResponse.Usage.CompletionTokens)
	assert.Equal(t, "mp4", arkResponse.OutputFormat)
	assert.True(t, arkResponse.GenerateAudio)
	// 查询失败不产生可结算的任务失败结果，统一轮询层继续等待下一次有效查询。
	for _, status := range []int{404, 429, 500} {
		queryReject.Store(int32(status))
		response, err := adaptor.FetchTask(info.ChannelBaseUrl, info.ApiKey, map[string]any{"task_id": "6OrUKq7rn5ptdMHgL4N5i"}, "")
		require.ErrorContains(t, err, fmt.Sprintf("HTTP %d", status))
		assert.Nil(t, response)
	}
	// 仅明确的任务状态允许更新生命周期；成功 HTTP 中的错误对象不能触发退款。
	for _, test := range []struct {
		name   string
		body   string
		status string
	}{
		{name: "等待中", body: `{"status":"queued"}`, status: model.TaskStatusQueued},
		{name: "生成中", body: `{"status":"running"}`, status: model.TaskStatusInProgress},
		{name: "明确失败", body: `{"status":"failed","error":{"code":"Rejected","message":"task rejected"}}`, status: model.TaskStatusFailure},
		{name: "缺少状态", body: `{}`},
		{name: "仅接口错误", body: `{"error":{"code":"InternalError","message":"query unavailable"}}`},
		{name: "未知状态", body: `{"status":"unknown"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := adaptor.ParseTaskResult([]byte(test.body))
			if test.status == "" {
				require.Error(t, err)
				assert.Nil(t, result)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, result)
			assert.Equal(t, test.status, result.Status)
		})
	}

	ctx := aipContext(720, "sophnet")
	for _, status := range []int{500, 404} {
		reject.Store(int32(status))
		response, err = adaptor.DoRequest(ctx, info, strings.NewReader(`{}`))
		require.NoError(t, err)
		data, err = io.ReadAll(response.Body)
		_ = response.Body.Close()
		require.NoError(t, err)
		assert.Equal(t, status, response.StatusCode)
		assert.Equal(t, "upstream_task_error", gjson.GetBytes(data, "error.code").String())
		assert.NotEmpty(t, gjson.GetBytes(data, "error.message").String())
		assert.NotContains(t, string(data), "6pTEI5W9v46EFgQNPIebFC")
		assert.NotContains(t, string(data), "PrivacyInformation")
	}
}

func TestSophnetMissingAssetClassification(t *testing.T) {
	classifier := relay.GetTaskAdaptor(constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeSophnet))).(interface {
		ConfirmedMissingVideoAssetBindings(*dto.TaskError, map[string]string) map[string]string
		RequiresVideoAssetLookup(*dto.TaskError) bool
	})
	bindings := map[string]string{"asset-public": "asset-does-not-exist-20991231"}
	for _, test := range []struct {
		name   string
		status int
		body   string
		match  bool
		lookup bool
	}{
		{name: "真实拒绝报文", status: 400, body: sophnetMissingAsset, match: true, lookup: true},
		{name: "隐藏ArkID不能直接修复", status: 400, body: sophnetDeletedAsset, lookup: true},
		{name: "包装错误不能直接修复", status: 400, body: sophnetWrappedMissingAsset, lookup: true},
		{name: "权限拒绝不能查证重传", status: 403, body: sophnetWrappedMissingAsset},
		{name: "相似文案不能查证重传", status: 400, body: strings.ReplaceAll(sophnetWrappedMissingAsset, "素材不存在或无权访问", "素材审核失败")},
		{name: "额度耗尽不能查证重传", status: 422, body: `{"status":43008,"message":"该 apikey 本周期配额已用尽","result":null,"error":{"code":"APIKEY_QUOTA_EXCEEDED"}}`},
		{name: "未知结果", status: 500, body: sophnetMissingAsset},
		{name: "空拒绝体", status: 404},
		{name: "模糊错误码", status: 400, body: strings.ReplaceAll(sophnetMissingAsset, "InvalidParameter", "InvalidParameter.Other")},
		{name: "参数不一致", status: 400, body: strings.ReplaceAll(sophnetMissingAsset, `"param":"content[1].image_url.url"`, `"param":"content[0].image_url.url"`)},
		{name: "素材 ID 子串", status: 400, body: strings.ReplaceAll(sophnetMissingAsset, "asset-does-not-exist-20991231", "asset-does-not-exist-20991231-more"), lookup: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			matched := classifier.ConfirmedMissingVideoAssetBindings(&dto.TaskError{Code: "fail_to_fetch_task", StatusCode: test.status, Message: test.body}, bindings)
			if test.match {
				assert.Equal(t, bindings, matched)
			} else {
				assert.Empty(t, matched)
			}
			assert.Equal(t, test.lookup, classifier.RequiresVideoAssetLookup(&dto.TaskError{Code: "fail_to_fetch_task", StatusCode: test.status, Message: test.body}))
		})
	}
}

// TestSophnetAssetLookupSafety 验证候选拒绝只核查一次，未确认删除时不创建素材、不重放任务。
func TestSophnetAssetLookupSafety(t *testing.T) {
	for _, test := range []struct {
		name        string
		status      int
		body        string
		checkFailed bool
	}{
		{name: "素材仍存在", status: 200, body: `{"Result":{"Id":"hb-existing","Status":"Active"}}`},
		{name: "无权限", status: 403, body: sophnetAssetNotFound, checkFailed: true},
		{name: "空404", status: 404, checkFailed: true},
		{name: "路由404", status: 404, body: `{"ResponseMetadata":{"Action":"GetAsset","Error":{"Code":"NotFound.route"}}}`, checkFailed: true},
		{name: "其他操作的404", status: 404, body: strings.ReplaceAll(sophnetAssetNotFound, "GetAsset", "DeleteAsset"), checkFailed: true},
		{name: "服务端错误", status: 500, body: sophnetAssetNotFound, checkFailed: true},
		{name: "成功体缺少素材", status: 200, body: `{}`, checkFailed: true},
		{name: "返回另一个素材", status: 200, body: `{"Result":{"Id":"hb-other","Status":"Active"}}`, checkFailed: true},
		{name: "缺少明确状态", status: 200, body: `{"Result":{"Id":"hb-existing"}}`, checkFailed: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupVideoAssetResolveTestDB(t)
			var queries, writes atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("Action") != "GetAsset" {
					writes.Add(1)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				queries.Add(1)
				assert.Equal(t, sophnetTestAssetPath, r.URL.Path)
				assert.Equal(t, "Bearer test-key", r.Header.Get("Authorization"))
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			}))
			t.Cleanup(server.Close)
			aipTestClient(t, server)
			channel := &model.Channel{Id: 703, Type: constant.ChannelTypeSophnet, Key: "test-key", Status: common.ChannelStatusEnabled, BaseURL: common.GetPointer(server.URL)}
			require.NoError(t, model.DB.Create(channel).Error)
			ctx := aipContext(720, "default")
			ctx.Set("channel_type", constant.ChannelTypeSophnet)
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{ChannelType: channel.Type, ChannelId: channel.Id, ChannelBaseUrl: server.URL, ApiKey: channel.Key},
				TaskRelayInfo: &relaycommon.TaskRelayInfo{
					VideoAssetRepairOriginalBody:   []byte(`{"model":"sophvideo-2.0"}`),
					VideoAssetRepairBindings:       map[string]string{"asset-public": "hb-existing"},
					VideoAssetRepairTargetChannel:  channel.Id,
					VideoAssetRepairTargetProvider: model.VideoAssetProviderSophnet,
				},
			}
			taskErr := &dto.TaskError{Code: "fail_to_fetch_task", StatusCode: 400, Message: sophnetWrappedMissingAsset}
			retry, repairErr := retryVideoAssetMapping(ctx, info, taskErr)
			assert.False(t, retry)
			if test.checkFailed {
				require.NotNil(t, repairErr)
				assert.Equal(t, "asset_repair_check_failed", repairErr.Code)
			} else {
				assert.Nil(t, repairErr)
			}
			decision := decideTaskRetry(ctx, info, taskErr, 2)
			assert.False(t, decision.WillRetry)
			assert.Equal(t, RetryStopVideoAssetUnconfirmed, decision.StopReason)
			retry, repairErr = retryVideoAssetMapping(ctx, info, taskErr)
			assert.False(t, retry)
			assert.Nil(t, repairErr)
			// 首次核查失败会执行既有的三次只读确认；同一任务不能重复启动核查或素材写入。
			expectedQueries := 1
			if test.checkFailed {
				expectedQueries = 3
			}
			assert.EqualValues(t, expectedQueries, queries.Load())
			assert.Zero(t, writes.Load())
		})
	}
}

// TestSophnetRepairReplayBilling 验证真实任务提交链路只修复一次，平台任务 ID 和扣费保持一致。
func TestSophnetRepairReplayBilling(t *testing.T) {
	for _, rejection := range []struct {
		name   string
		body   string
		cached bool
	}{
		{name: "原协议点名私有绑定", body: strings.ReplaceAll(sophnetMissingAsset, "asset-does-not-exist-20991231", sophnetTestAssetID)},
		{name: "隐藏ArkID需要查询确认", body: sophnetDeletedAsset},
		{name: "无错误码包装需要查询确认", body: sophnetWrappedMissingAsset},
		{name: "跨Token缓存绑定删除", body: sophnetDeletedAsset, cached: true},
	} {
		t.Run(rejection.name, func(t *testing.T) {
			testSophnetRepairReplayBilling(t, rejection.body, rejection.cached)
		})
	}
}

// testSophnetRepairReplayBilling 在同一账务夹具中覆盖直接拒绝和需要二次查询的拒绝。
func testSophnetRepairReplayBilling(t *testing.T, rejection string, cached bool) {
	t.Helper()
	if dsn := os.Getenv("TEST_POSTGRES_DSN"); dsn != "" {
		modelManagementDB(t, "postgres", dsn)
	} else {
		setupVideoAssetResolveTestDB(t)
	}
	require.NoError(t, model.DB.AutoMigrate(
		&model.User{}, &model.Token{}, &model.Task{}, &model.Log{}, &model.SeedanceTaskLog{}, &model.UserSubscription{},
		&model.MaterialLibrary{}, &model.MaterialLibraryChannel{}, &model.VideoAssetGroup{}, &model.VideoAssetGroupMaterialBinding{},
		&model.VideoAssetBinding{}, &model.VideoAssetCreationAttempt{}, &model.VideoAsset{}, &model.SeedancePublicAsset{}, &model.VideoAssetFallbackGroup{},
	))
	previousBatch, previousRedis, previousLogs := common.BatchUpdateEnabled, common.RedisEnabled, common.LogConsumeEnabled
	previousRetryTimes := common.RetryTimes
	previousRetryRanges := operation_setting.AutomaticTaskRetryStatusCodeRanges
	common.BatchUpdateEnabled, common.RedisEnabled, common.LogConsumeEnabled = false, false, true
	common.RetryTimes = 2
	// 主动配置这些响应可重试，验证适配器的未知结果保护优先于管理员通用策略。
	operation_setting.AutomaticTaskRetryStatusCodeRanges = []operation_setting.StatusCodeRange{{Start: 200, End: 599}}
	t.Cleanup(func() {
		// 每次失败请求都已校验钱包和令牌退款；全局池含常驻通知清理任务，不能用清空池判断退款完成。
		common.BatchUpdateEnabled, common.RedisEnabled, common.LogConsumeEnabled = previousBatch, previousRedis, previousLogs
		common.RetryTimes = previousRetryTimes
		operation_setting.AutomaticTaskRetryStatusCodeRanges = previousRetryRanges
	})
	const modelName = "sophvideo-2.0"
	const initialQuota = 1_000_000
	withTieredBillingConfig(t,
		map[string]string{modelName: billing_setting.BillingModeTieredExpr},
		map[string]string{modelName: `tier("base", c * 0.04)`},
	)
	var submits, creates, queries atomic.Int32
	var rejectStatus atomic.Int32
	var rejectReplay atomic.Bool
	var seedCachedBinding atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		assert.Equal(t, "Bearer test-key", r.Header.Get("Authorization"))
		if r.URL.Path == sophnetTestTaskPath {
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			attempt := submits.Add(1)
			if gjson.GetBytes(body, "content.2.image_url.url").Exists() {
				assert.Equal(t, "asset://hb-healthy", gjson.GetBytes(body, "content.2.image_url.url").String())
			}
			if status := rejectStatus.Load(); status != 0 {
				w.WriteHeader(int(status))
				_, _ = io.WriteString(w, `{"error":null}`)
				return
			}
			if attempt == 1 {
				assert.Equal(t, "asset://"+sophnetTestAssetID, gjson.GetBytes(body, "content.1.image_url.url").String())
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, rejection)
				return
			}
			assert.Equal(t, "asset://hb-repaired", gjson.GetBytes(body, "content.1.image_url.url").String())
			if rejectReplay.Load() {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, strings.ReplaceAll(sophnetMissingAsset, "asset-does-not-exist-20991231", "hb-repaired"))
				return
			}
			assert.False(t, gjson.GetBytes(body, "callback_url").Exists())
			_, _ = io.WriteString(w, `{"id":"6OrUKq7rn5ptdMHgL4N5i"}`)
			return
		}
		assert.Equal(t, sophnetTestAssetPath, r.URL.Path)
		switch r.URL.Query().Get("Action") {
		case "CreateAssetGroup":
			_, _ = io.WriteString(w, `{"Result":{"Id":"hbg-fallback"}}`)
		case "CreateAsset":
			var request struct {
				URL string `json:"URL"`
			}
			require.NoError(t, common.DecodeJson(r.Body, &request))
			assert.Equal(t, "https://source.example/reference.jpg", request.URL)
			creates.Add(1)
			if seedCachedBinding.Load() {
				_, _ = fmt.Fprintf(w, `{"Result":{"Id":%q}}`, sophnetTestAssetID)
				return
			}
			_, _ = io.WriteString(w, `{"Result":{"Id":"hb-repaired"}}`)
		case "GetAsset":
			queries.Add(1)
			var request struct {
				ID string `json:"Id"`
			}
			require.NoError(t, common.DecodeJson(r.Body, &request))
			if request.ID == "hb-healthy" {
				_, _ = io.WriteString(w, `{"Result":{"Id":"hb-healthy","Status":"Active"}}`)
				return
			}
			if request.ID == sophnetTestAssetID {
				if seedCachedBinding.Load() || submits.Load() == 0 {
					_, _ = fmt.Fprintf(w, `{"Result":{"Id":%q,"Status":"Active"}}`, sophnetTestAssetID)
					return
				}
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, sophnetAssetNotFound)
				return
			}
			_, _ = io.WriteString(w, `{"Result":{"Id":"hb-repaired","Status":"Active"}}`)
		default:
			t.Errorf("unexpected material action: %s", r.URL.Query().Get("Action"))
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	aipTestClient(t, server)
	priority, weight, autoBan := int64(1), uint(0), 0
	channel := &model.Channel{Id: 703, Type: constant.ChannelTypeSophnet, Key: "test-key", Status: common.ChannelStatusEnabled,
		Name: "sophnet", BaseURL: common.GetPointer(server.URL), Models: modelName, Group: "default", Priority: &priority, Weight: &weight, AutoBan: &autoBan}
	require.NoError(t, model.DB.Create(channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: modelName, ChannelId: channel.Id, Enabled: true, Priority: &priority, Weight: weight}).Error)
	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "sophnet-user", Status: common.UserStatusEnabled, Quota: initialQuota, Group: "default"}).Error)
	require.NoError(t, model.DB.Create(&model.Token{Id: 720, UserId: 7, Key: "sophnet-token", Status: common.TokenStatusEnabled, RemainQuota: initialQuota}).Error)
	sourceToken := 720
	if cached {
		sourceToken = 721
	}
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{PublicAssetID: "asset-public", UserID: 7, TokenID: sourceToken, ChannelID: channel.Id,
		Provider: model.VideoAssetProviderSophnet, AssetType: "Image", Status: model.VideoAssetStatusCompleted,
		SourceURL: "https://source.example/reference.jpg", UpstreamAssetID: sophnetTestAssetID, UpstreamAssetURL: "asset://" + sophnetTestAssetID}))
	require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{PublicAssetID: "asset-healthy", UserID: 7, TokenID: 720, ChannelID: channel.Id,
		Provider: model.VideoAssetProviderSophnet, AssetType: "Image", Status: model.VideoAssetStatusCompleted,
		SourceURL: "https://source.example/healthy.jpg", UpstreamAssetID: "hb-healthy", UpstreamAssetURL: "asset://hb-healthy"}))
	if cached {
		source, found, err := model.GetVideoAssetByTokenAndPublicID(sourceToken, "asset-public")
		require.NoError(t, err)
		require.True(t, found)
		seedCachedBinding.Store(true)
		bindings, transferErr := service.ReuploadUnifiedVideoAssetsForTask(context.Background(), 7, 720, channel.Id, []*model.VideoAsset{source}, "seed-cached-binding")
		require.Nil(t, transferErr)
		assert.Equal(t, "asset://"+sophnetTestAssetID, bindings["asset-public"])
		seedCachedBinding.Store(false)
		creates.Store(0)
		queries.Store(0)
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, relayconstant.OfficialVideoTaskPath,
		strings.NewReader(`{"model":"sophvideo-2.0","content":[{"type":"text","text":"test"},{"type":"image_url","image_url":{"url":"asset://asset-public"},"role":"first_frame"},{"type":"image_url","image_url":{"url":"asset://asset-healthy"},"role":"last_frame"}],"duration":5}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, "req-sophnet-repair")
	c.Set("id", 7)
	c.Set("token_id", 720)
	c.Set("username", "sophnet-user")
	c.Set("token_name", "sophnet-token")
	common.SetContextKey(c, constant.ContextKeyUserId, 7)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUserQuota, initialQuota)
	common.SetContextKey(c, constant.ContextKeyUserSetting, relaydto.UserSetting{BillingPreference: "wallet_only"})
	common.SetContextKey(c, constant.ContextKeyTokenId, 720)
	common.SetContextKey(c, constant.ContextKeyTokenKey, "sophnet-token")
	common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
	common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, false)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)
	initialKeys := maps.Clone(c.Keys)
	RelayTask(c)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.EqualValues(t, 2, submits.Load())
	assert.EqualValues(t, 1, creates.Load())
	asset, found, err := model.GetVideoAssetByTokenAndPublicID(sourceToken, "asset-public")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "asset-public", asset.PublicAssetID)
	if cached {
		assert.Equal(t, sophnetTestAssetID, asset.UpstreamAssetID)
		var binding model.VideoAssetBinding
		require.NoError(t, model.DB.Where("source_asset_id = ? AND target_token_id = ?", "asset-public", 720).First(&binding).Error)
		assert.Equal(t, "hb-repaired", binding.UpstreamAssetID)
		assert.Equal(t, model.VideoAssetBindingStatusActive, binding.Status)
	} else {
		assert.Equal(t, "hb-repaired", asset.UpstreamAssetID)
		assert.Positive(t, asset.BindingVersion)
	}
	assert.Equal(t, "https://source.example/reference.jpg", asset.SourceURL)
	assert.Equal(t, model.VideoAssetStatusCompleted, asset.Status)
	healthy, found, err := model.GetVideoAssetByTokenAndPublicID(720, "asset-healthy")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "hb-healthy", healthy.UpstreamAssetID)
	assert.Equal(t, model.VideoAssetStatusCompleted, healthy.Status)
	publicID := gjson.GetBytes(recorder.Body.Bytes(), "id").String()
	assert.True(t, strings.HasPrefix(publicID, "task_"))
	assert.NotContains(t, recorder.Body.String(), "6OrUKq7rn5ptdMHgL4N5i")
	var task model.Task
	require.NoError(t, model.DB.Where("task_id = ?", publicID).First(&task).Error)
	assert.Equal(t, "6OrUKq7rn5ptdMHgL4N5i", task.PrivateData.UpstreamTaskID)
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Equal(t, "req-sophnet-repair", logs[0].RequestId)
	require.Positive(t, logs[0].Quota)
	var user model.User
	require.NoError(t, model.DB.First(&user, 7).Error)
	assert.Equal(t, initialQuota-logs[0].Quota, user.Quota)
	assert.Equal(t, logs[0].Quota, user.UsedQuota)
	assert.Equal(t, 1, user.RequestCount)
	var token model.Token
	require.NoError(t, model.DB.First(&token, 720).Error)
	assert.Equal(t, initialQuota-logs[0].Quota, token.RemainQuota)
	assert.Equal(t, logs[0].Quota, token.UsedQuota)

	// 后续请求继续使用原平台 ID，复用持久化的新绑定；跨 Token 保留既有校验，不能再次登记。
	reuseContext := aipContext(720, "default")
	reuseContext.Request = httptest.NewRequest(http.MethodPost, relayconstant.OfficialVideoTaskPath,
		strings.NewReader(`{"model":"sophvideo-2.0","content":[{"type":"image_url","image_url":{"url":"asset://asset-public"}}],"duration":5}`))
	reuseContext.Request.Header.Set("Content-Type", "application/json")
	beforeQueries := queries.Load()
	reuseInfo := &relaycommon.RelayInfo{OriginModelName: modelName}
	require.Nil(t, resolveVideoAssetsForTask(reuseContext, reuseInfo))
	reusedBody, err := io.ReadAll(reuseContext.Request.Body)
	require.NoError(t, err)
	assert.Equal(t, "asset://hb-repaired", gjson.GetBytes(reusedBody, "content.0.image_url.url").String())
	if !cached {
		assert.Equal(t, beforeQueries, queries.Load())
	}
	assert.EqualValues(t, 1, creates.Load())

	// WARNING: 修复后的第二次提交仍被拒绝时必须停止补传，失败预扣由共享账务异步退回。
	rejectReplay.Store(true)
	recorder = httptest.NewRecorder()
	failedContext, _ := gin.CreateTestContext(recorder)
	for key, value := range initialKeys {
		failedContext.Set(key, value)
	}
	failedContext.Request = httptest.NewRequest(http.MethodPost, relayconstant.OfficialVideoTaskPath,
		strings.NewReader(`{"model":"sophvideo-2.0","content":[{"type":"text","text":"test"},{"type":"image_url","image_url":{"url":"asset://asset-public"}}],"duration":5}`))
	failedContext.Request.Header.Set("Content-Type", "application/json")
	failedContext.Set(common.RequestIdKey, "req-sophnet-repair-failed")
	RelayTask(failedContext)
	assert.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), "asset-public")
	assert.NotContains(t, recorder.Body.String(), "hb-repaired")
	assert.EqualValues(t, 4, submits.Load())
	assert.EqualValues(t, 2, creates.Load())
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		assert.NoError(collect, model.DB.First(&user, 7).Error)
		assert.NoError(collect, model.DB.First(&token, 720).Error)
		assert.Equal(collect, initialQuota-logs[0].Quota, user.Quota)
		assert.Equal(collect, initialQuota-logs[0].Quota, token.RemainQuota)
	}, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, 1, user.RequestCount)

	// 即使配置了普通重试，异常拒绝和缺失任务 ID 的成功体都不能重复创建上游任务。
	for _, status := range []int{404, 500, 200, 201, 202} {
		rejectStatus.Store(int32(status))
		before := submits.Load()
		recorder = httptest.NewRecorder()
		unknownContext, _ := gin.CreateTestContext(recorder)
		for key, value := range initialKeys {
			unknownContext.Set(key, value)
		}
		unknownContext.Request = httptest.NewRequest(http.MethodPost, relayconstant.OfficialVideoTaskPath,
			strings.NewReader(`{"model":"sophvideo-2.0","content":[{"type":"text","text":"test"}],"duration":5}`))
		unknownContext.Request.Header.Set("Content-Type", "application/json")
		unknownContext.Set(common.RequestIdKey, fmt.Sprintf("req-sophnet-unknown-%d", status))
		require.Nil(t, middleware.SetupContextForSelectedChannel(unknownContext, channel, modelName))
		RelayTask(unknownContext)
		assert.Equal(t, before+1, submits.Load())
		assert.EqualValues(t, 2, creates.Load())
		expectedStatus := status
		if status == http.StatusOK {
			expectedStatus = http.StatusBadGateway
		}
		assert.Equal(t, expectedStatus, recorder.Code, recorder.Body.String())
		require.EventuallyWithT(t, func(collect *assert.CollectT) {
			assert.NoError(collect, model.DB.First(&user, 7).Error)
			assert.NoError(collect, model.DB.First(&token, 720).Error)
			assert.Equal(collect, initialQuota-logs[0].Quota, user.Quota)
			assert.Equal(collect, initialQuota-logs[0].Quota, token.RemainQuota)
		}, 5*time.Second, 10*time.Millisecond)
	}
}
