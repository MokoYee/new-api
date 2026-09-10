package router

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func setupTaskAPIRouteFixture(t *testing.T) agentRouteSecurityFixture {
	t.Helper()
	fixture := setupAgentRouteSecurityFixture(t)
	previousRegistry := jsplugin.DefaultRegistry
	previousMaster := common.IsMasterNode
	jsplugin.DefaultRegistry = jsplugin.NewRegistry()
	common.IsMasterNode = false
	t.Cleanup(func() {
		jsplugin.DefaultRegistry = previousRegistry
		common.IsMasterNode = previousMaster
	})
	t.Setenv("FRONTEND_BASE_URL", "https://frontend.example.com")
	fixture.engine = gin.New()
	SetRouter(fixture.engine, WebAssets{})
	return fixture
}

// 通过真实路由和鉴权查询，覆盖注册成功但请求未命中的上线回归。
func TestTaskListAPIRoutesPreserveScopesAndFilters(t *testing.T) {
	fixture := setupTaskAPIRouteFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Task{}, &model.AuditLog{}))
	tasks := []model.Task{
		{TaskID: "task-owner-a", RequestId: "req-a", UserId: fixture.managedA.Id, Platform: constant.TaskPlatform("10021"), SubmitTime: 100, Status: model.TaskStatusInProgress},
		{TaskID: "task-owner-b", RequestId: "req-b", UserId: fixture.managedB.Id, Platform: constant.TaskPlatform("10021"), SubmitTime: 100, Status: model.TaskStatusInProgress},
		{TaskID: "task-self", RequestId: "req-self", UserId: fixture.commonUser.Id, Platform: constant.TaskPlatform("10021"), SubmitTime: 100, Status: model.TaskStatusInProgress},
	}
	require.NoError(t, model.DB.Create(&tasks).Error)
	for _, tc := range []struct {
		name, path, token string
		wantStatus        int
		wantIDs           []string
	}{
		{"admin without slash", "/api/task?p=1&page_size=10", fixture.roleTokens[common.RoleAdminUser], http.StatusOK, []string{"task-self", "task-owner-b", "task-owner-a"}},
		{"admin with slash", "/api/task/?p=1&page_size=10", fixture.roleTokens[common.RoleAdminUser], http.StatusOK, []string{"task-self", "task-owner-b", "task-owner-a"}},
		{"username", "/api/task/?username=managed-a", fixture.roleTokens[common.RoleAdminUser], http.StatusOK, []string{"task-owner-a"}},
		{"request ID", "/api/task/?request_id=req-b", fixture.roleTokens[common.RoleAdminUser], http.StatusOK, []string{"task-owner-b"}},
		{"combined mismatch", "/api/task/?username=managed-a&request_id=req-b", fixture.roleTokens[common.RoleAdminUser], http.StatusOK, []string{}},
		{"pagination and date", "/api/task?p=2&page_size=1&start_timestamp=90&end_timestamp=110", fixture.roleTokens[common.RoleAdminUser], http.StatusOK, []string{"task-owner-b"}},
		{"self scope", "/api/task/self", fixture.tokens[fixture.commonUser.Id], http.StatusOK, []string{"task-self"}},
		{"managed scope", "/api/task/managed", fixture.tokens[fixture.agentA.Id], http.StatusOK, []string{"task-owner-a"}},
		{"anonymous", "/api/task", "", http.StatusUnauthorized, nil},
		{"user cannot read all", "/api/task", fixture.tokens[fixture.commonUser.Id], http.StatusForbidden, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := performSecurityRequest(fixture.engine, tc.token, tc.path)
			require.Equal(t, tc.wantStatus, response.Code, response.Body.String())
			assert.Empty(t, response.Header().Get("Location"))
			if tc.wantStatus != http.StatusOK {
				return
			}
			var result struct {
				Success bool `json:"success"`
				Data    struct {
					Total int `json:"total"`
					Items []struct {
						TaskID string `json:"task_id"`
					} `json:"items"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.True(t, result.Success)
			ids := make([]string, 0, len(result.Data.Items))
			for _, task := range result.Data.Items {
				ids = append(ids, task.TaskID)
			}
			assert.Equal(t, tc.wantIDs, ids)
			if tc.name == "pagination and date" {
				assert.Equal(t, 3, result.Data.Total)
			} else {
				assert.Equal(t, len(tc.wantIDs), result.Data.Total)
			}
		})
	}
}

func TestDashboardTaskArtifactsRouteEnforcesOwnership(t *testing.T) {
	fixture := setupTaskAPIRouteFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Task{}, &model.AuditLog{}))
	require.NoError(t, model.DB.Create(&model.Task{
		TaskID: "task-artifacts", UserId: fixture.managedA.Id, Status: model.TaskStatusInProgress,
	}).Error)
	for _, tc := range []struct {
		name, token string
		wantStatus  int
	}{
		{"owner", fixture.tokens[fixture.managedA.Id], http.StatusOK},
		{"administrator", fixture.roleTokens[common.RoleAdminUser], http.StatusOK},
		{"other user", fixture.tokens[fixture.managedB.Id], http.StatusNotFound},
		{"anonymous", "", http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := performSecurityRequest(fixture.engine, tc.token, "/api/task/task-artifacts/artifacts")
			require.Equal(t, tc.wantStatus, response.Code, response.Body.String())
			if tc.wantStatus == http.StatusOK {
				assert.JSONEq(t, `{"success":true,"message":"","data":{"task_id":"task-artifacts","artifacts":[]}}`, response.Body.String())
			}
		})
	}
}

func TestVideoTaskReadRoutesPreserveRC23Contracts(t *testing.T) {
	fixture := setupTaskAPIRouteFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Task{}, &model.Token{}, &model.Channel{}, &model.VolcArkTaskDeletion{}))
	tokens := []model.Token{
		// TokenAuth 兼容旧的 sk-xxx 格式时会按连字符拆分 key，测试 key 不使用连字符，避免把夹具误截断。
		{UserId: fixture.commonUser.Id, Key: "ownervideokey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, Group: "default"},
		{UserId: fixture.commonUser.Id, Key: "othervideokey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, Group: "default"},
		{UserId: fixture.managedB.Id, Key: "differentvideokey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, Group: "default"},
	}
	require.NoError(t, model.DB.Create(&tokens).Error)
	channel := model.Channel{Name: "disabled-video-channel", Type: constant.ChannelTypeSeedanceBearer, Status: common.ChannelStatusManuallyDisabled, Key: "private-key"}
	require.NoError(t, model.DB.Create(&channel).Error)
	now := time.Now().Unix()
	task := model.Task{
		TaskID: "cgt-existing-video", UserId: fixture.commonUser.Id, ChannelId: channel.Id,
		Platform: constant.TaskPlatform(strconv.Itoa(channel.Type)), Status: model.TaskStatusSuccess,
		CreatedAt: now, SubmitTime: now, Quota: 1000,
		Properties: model.Properties{OriginModelName: "customer-model", UpstreamModelName: "provider-model"},
		// Ark 详情要求任务具备 Ark 请求快照；统一视频详情仍复用同一条任务记录。
		// 这同时验证合并后两个公开协议不会把在途/历史任务分裂成两套查询语义。
		PrivateData: model.TaskPrivateData{
			TokenId: tokens[0].Id, UpstreamTaskID: "private-task", ResultURL: "https://media.example.com/video.mp4",
			VolcArkContext: &model.VolcArkTaskContext{ServiceTier: "default", ExecutionExpiresAfter: 172800, GenerateAudio: true, OutputFormat: "mp4"},
		},
		Data: []byte(`{"model":"provider-model","id":"private-task","usage":{"completion_tokens":108900,"total_tokens":108900}}`),
	}
	require.NoError(t, model.DB.Create(&task).Error)
	for _, prefix := range []string{"/api/v3/contents/generations/tasks/", "/ark/api/v3/contents/generations/tasks/", "/v1/video/generations/"} {
		t.Run(prefix, func(t *testing.T) {
			response := performSecurityRequest(fixture.engine, tokens[0].Key, prefix+task.TaskID)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			assert.Equal(t, task.TaskID, gjson.GetBytes(response.Body.Bytes(), "id").String())
			assert.Equal(t, "customer-model", gjson.GetBytes(response.Body.Bytes(), "model").String())
			assert.NotContains(t, response.Body.String(), "private-task")
			if prefix == "/v1/video/generations/" {
				assert.Equal(t, "video", gjson.GetBytes(response.Body.Bytes(), "object").String())
			} else {
				assert.Equal(t, "succeeded", gjson.GetBytes(response.Body.Bytes(), "status").String())
				assert.Equal(t, int64(108900), gjson.GetBytes(response.Body.Bytes(), "usage.completion_tokens").Int())
			}
			other := performSecurityRequest(fixture.engine, tokens[2].Key, prefix+task.TaskID)
			assert.GreaterOrEqual(t, other.Code, http.StatusBadRequest)
			assert.NotContains(t, other.Body.String(), "media.example.com")
			if prefix != "/v1/video/generations/" {
				otherToken := performSecurityRequest(fixture.engine, tokens[1].Key, prefix+task.TaskID)
				assert.GreaterOrEqual(t, otherToken.Code, http.StatusBadRequest)
				assert.NotContains(t, otherToken.Body.String(), "media.example.com")
			}
		})
	}
}
