package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// 重现 2026-11-13 的真实链路：创建成功后查询返回 Failed 和审核原因。
// 同时保护首次查询、首次视频提交、失败缓存复用及使用日志中的公开响应。
func TestVideoAssetModerationRejection(t *testing.T) {
	const publicID = "asset-moderation-public"
	const upstreamID = "asset-moderation-upstream"
	const code = "InputImageSensitiveContentDetected"
	const originalMessage = "The request failed because the input image may contain sensitive information. Request ID: 20261113165919BD07B02E32E86D352818_asset-20261113165919-cdspg"
	const modelName = "seedance-video"
	for _, provider := range []struct {
		name, provider string
		channelType    int
	}{
		{"mlsvnex", model.VideoAssetProviderMLSVNEX, constant.ChannelTypeMLSVNEX},
		{"ark", model.VideoAssetProviderBytePlusDance, constant.ChannelTypeBytePlusDance},
		{"turbo", model.VideoAssetProviderTurboVideo, constant.ChannelTypeTurboVideo},
	} {
		for _, entry := range []string{"get_asset", "video_task"} {
			t.Run(provider.name+"/"+entry, func(t *testing.T) {
				message := originalMessage
				if provider.name == "turbo" {
					// 已过滤凭证的审核原因即使包含源地址，也不能再被通用网络错误脱敏改写。
					message += " Input URL: https://source.example.com/reference.png"
				}
				setupVideoAssetResolveTestDB(t)
				require.NoError(t, model.DB.AutoMigrate(&model.Log{}, &model.VideoAssetFallbackGroup{}))
				require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "moderation-owner", Group: "default"}).Error)
				oldErrorLogEnabled := constant.ErrorLogEnabled
				constant.ErrorLogEnabled = true
				t.Cleanup(func() { constant.ErrorLogEnabled = oldErrorLogEnabled })
				var creates atomic.Int32
				server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					action := r.URL.Query().Get("Action")
					switch {
					case action == "CreateAssetGroup", strings.HasSuffix(r.URL.Path, "/assetGroupCreate"):
						_, _ = fmt.Fprint(w, `{"ResponseMetadata":{},"Result":{"Id":"group-moderation"}}`)
					case action == "CreateAsset", strings.HasSuffix(r.URL.Path, "/assetCreate"), r.Method == http.MethodPost && r.URL.Path == "/api/v1/assets":
						creates.Add(1)
						if provider.name == "turbo" {
							_, _ = fmt.Fprintf(w, `{"id":%q,"status":"Processing"}`, upstreamID)
						} else {
							_, _ = fmt.Fprintf(w, `{"ResponseMetadata":{},"Result":{"Id":%q}}`, upstreamID)
						}
					case action == "GetAsset", strings.HasSuffix(r.URL.Path, "/assetGet"), r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/assets/"):
						if provider.name == "turbo" {
							_, _ = fmt.Fprintf(w, `{"id":%q,"status":"Failed","error":{"code":%q,"message":%q}}`, upstreamID, code, message)
						} else {
							_, _ = fmt.Fprintf(w, `{"ResponseMetadata":{},"Result":{"Id":%q,"Status":"Failed","Error":{"Code":%q,"Message":%q}}}`, upstreamID, code, message)
						}
					default:
						t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL)
						http.NotFound(w, r)
					}
				}))
				t.Cleanup(server.Close)
				client := service.GetHttpClient()
				if client == nil {
					client = http.DefaultClient
				}
				oldTransport := client.Transport
				client.Transport = server.Client().Transport
				t.Cleanup(func() { client.Transport = oldTransport })

				insertVideoAssetResolveChannel(t, 8151, "legacy", modelName)
				insertVideoAssetResolveChannel(t, 8152, "default", modelName)
				baseURL, key := server.URL, "test-key"
				if provider.name == "mlsvnex" {
					baseURL += "/ai/api/seedance-2-5FromBot:1.1"
				} else if provider.name == "ark" {
					key = "test-video|test-ak|test-sk"
				}
				channel, err := model.GetChannelById(8152, true)
				require.NoError(t, err)
				channel.Type, channel.Key, channel.BaseURL = provider.channelType, key, &baseURL
				channel.SetSetting(relaydto.ChannelSettings{AssetBaseURL: server.URL, AssetRegion: "cn-beijing", AssetProjectName: "default"})
				require.NoError(t, model.DB.Save(channel).Error)
				require.NoError(t, model.InsertVideoAsset(&model.VideoAsset{
					PublicAssetID: publicID, UserID: 7, TokenID: 8, ChannelID: 8151,
					Provider: model.VideoAssetProviderTurboVideo, AssetType: "Image", Status: model.VideoAssetStatusCompleted,
					UpstreamAssetID: "old-upstream", UpstreamAssetURL: "asset://old-upstream",
					SourceURL: "https://source.example.com/reference.png",
				}))

				if entry == "get_asset" {
					c, recorder := newModerationTestContext(t, "/api/v3/?Action=GetAsset&Version=2024-01-01", `{"Id":"`+publicID+`"}`)
					UnifiedVideoMaterialVolcArk(c)
					require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
					assert.Equal(t, "Failed", gjson.GetBytes(recorder.Body.Bytes(), "Result.Status").String())
					assert.Equal(t, publicID, gjson.GetBytes(recorder.Body.Bytes(), "Result.Id").String())
					assert.Equal(t, code, gjson.GetBytes(recorder.Body.Bytes(), "Result.Error.Code").String())
					assert.Equal(t, message, gjson.GetBytes(recorder.Body.Bytes(), "Result.Error.Message").String())
				}
				// 再次提交同一素材也必须返回同一审核原因，不能退化成 502 或重新上传。
				for attempt := range 2 {
					body := `{"model":"seedance-video","content":[{"type":"text","text":"test"},{"type":"image_url","image_url":{"url":"asset://` + publicID + `"}}]}`
					c, recorder := newModerationTestContext(t, relayconstant.VolcArkVideoTaskPath, body)
					common.SetContextKey(c, constant.ContextKeyChannelId, 8152)
					common.SetContextKey(c, constant.ContextKeyChannelType, provider.channelType)
					c.Set(common.RequestIdKey, fmt.Sprintf("moderation-task-%d", attempt))
					c.Set(taskSubmissionContextKey, true)
					info := &relaycommon.RelayInfo{OriginModelName: modelName}
					taskErr := resolveVideoAssetsForTask(c, info)
					require.NotNil(t, taskErr)
					respondTaskError(c, taskErr)
					require.Equal(t, http.StatusBadRequest, recorder.Code, recorder.Body.String())
					assert.JSONEq(t, fmt.Sprintf(`{"error":{"code":%q,"message":%q,"param":"content[1].image_url.url","type":"BadRequest"}}`, code, message), recorder.Body.String())
					var usage model.Log
					require.NoError(t, model.LOG_DB.Where("request_id = ?", fmt.Sprintf("moderation-task-%d", attempt)).First(&usage).Error)
					assert.Equal(t, "status_code=400, "+strings.TrimSpace(recorder.Body.String()), usage.Content)
					assert.EqualValues(t, 400, gjson.Get(usage.Other, "status_code").Int())
				}
				assert.EqualValues(t, 1, creates.Load())
				var binding model.VideoAssetBinding
				require.NoError(t, model.DB.Where("source_asset_id = ? and target_channel_id = ?", publicID, 8152).First(&binding).Error)
				assert.Equal(t, model.VideoAssetBindingStatusFailed, binding.Status)
				assert.Equal(t, code, binding.ErrorCode)
				assert.Equal(t, upstreamID, binding.UpstreamAssetID)
				require.Eventually(t, func() bool {
					var count int64
					return model.LOG_DB.Model(&model.VideoMaterialLog{}).Where("public_asset_id = ? and action = ? and status_code = ? and error_code = ?", publicID, "ReuploadAsset", 400, code).Count(&count).Error == nil && count == 1
				}, 3*time.Second, 10*time.Millisecond)
			})
		}
	}
}

// 复用任务夹具的权限上下文，并保留响应记录器以核对真实公开响应。
func newModerationTestContext(t *testing.T, path, body string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	base := newVideoAssetResolveContext(t, body)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Keys = base.Keys
	c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	return c, recorder
}
