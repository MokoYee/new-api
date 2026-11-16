package router

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 统计授权只能读取筛选候选，不能顺带获得用户管理资料。
func TestUsageStatsUserOptionsEnforceScopeAndMinimalProjection(t *testing.T) {
	fixture := setupAgentRouteSecurityFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.AuditLog{}))
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", fixture.commonUser.Id).
		Update("setting", `{"analytics_scope":"all"}`).Error)
	for i := 0; i < 23; i++ {
		require.NoError(t, model.DB.Create(&model.User{
			Username: fmt.Sprintf("report-user-%02d", i), DisplayName: "Report User",
			Email: "private@example.com", Quota: 123, Remark: "private remark",
			AffCode: fmt.Sprintf("report-aff-%02d", i), Role: common.RoleCommonUser,
		}).Error)
	}
	for _, tc := range []struct {
		name, token string
		status      int
		allowed     bool
	}{
		{"anonymous", "", http.StatusUnauthorized, false},
		{"ordinary user", fixture.tokens[fixture.managedA.Id], http.StatusOK, false},
		{"agent", fixture.tokens[fixture.agentA.Id], http.StatusOK, false},
		{"analytics user", fixture.tokens[fixture.commonUser.Id], http.StatusOK, true},
		{"admin", fixture.roleTokens[common.RoleAdminUser], http.StatusOK, true},
		{"root", fixture.roleTokens[common.RoleRootUser], http.StatusOK, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := performSecurityRequest(fixture.engine, tc.token, "/api/usage-stats/user-options?keyword=report-user-&page_size=20000")
			require.Equal(t, tc.status, response.Code, response.Body.String())
			var result struct {
				Success bool             `json:"success"`
				Data    []map[string]any `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			require.Equal(t, tc.allowed, result.Success)
			if !tc.allowed {
				assert.Empty(t, result.Data)
				return
			}
			require.Len(t, result.Data, 20)
			assert.Equal(t, "report-user-00", result.Data[0]["username"])
			for _, item := range result.Data {
				assert.Len(t, item, 3)
				assert.Contains(t, item, "id")
				assert.Equal(t, "Report User", item["display_name"])
			}
			assert.NotContains(t, response.Body.String(), "private")
		})
	}
	response := performSecurityRequest(fixture.engine, fixture.tokens[fixture.commonUser.Id], "/api/user/search?keyword=report-user")
	assert.Equal(t, http.StatusForbidden, response.Code)
	// 收回扩展权限后，不接受客户端自报的授权范围。
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", fixture.commonUser.Id).Update("setting", `{}`).Error)
	response = performSecurityRequest(fixture.engine, fixture.tokens[fixture.commonUser.Id], "/api/usage-stats/user-options?keyword=report-user&analytics_scope=all")
	assert.NotContains(t, response.Body.String(), "report-user-00")
}

func TestUsageStatsUserOptionsBoundSearchAndEscapeWildcards(t *testing.T) {
	// 搜索语义用例不消耗共享限流额度，避免边界输入被频率限制掩盖。
	originalSearchRateLimitEnable := common.SearchRateLimitEnable
	common.SearchRateLimitEnable = false
	t.Cleanup(func() { common.SearchRateLimitEnable = originalSearchRateLimitEnable })
	fixture := setupAgentRouteSecurityFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.AuditLog{}))
	for _, name := range []string{"literal_%!", "literal-other", "gpt-official", "botgpt", "test-gpt-user", "测试gpt官方"} {
		require.NoError(t, model.DB.Create(&model.User{Username: name, AffCode: name}).Error)
	}
	for _, tc := range []struct {
		keyword   string
		success   bool
		usernames []string
	}{
		{"", true, nil},
		{"  ", true, nil},
		// 包含匹配必须同时返回前缀、中间和后缀命中，不能只检查结果数量。
		{"gpt", true, []string{"botgpt", "gpt-official", "test-gpt-user", "测试gpt官方"}},
		{"  gpt  ", true, []string{"botgpt", "gpt-official", "test-gpt-user", "测试gpt官方"}},
		{"literal_%!", true, []string{"literal_%!"}},
		{"_%!", true, []string{"literal_%!"}},
		{"%", true, []string{"literal_%!"}},
		{"_", true, []string{"literal_%!"}},
		{"!", true, []string{"literal_%!"}},
		{"nonexistent", true, nil},
		{strings.Repeat("x", 129), false, nil},
	} {
		t.Run(tc.keyword, func(t *testing.T) {
			response := performSecurityRequest(fixture.engine, fixture.roleTokens[common.RoleAdminUser], "/api/usage-stats/user-options?keyword="+url.QueryEscape(tc.keyword))
			require.Equal(t, http.StatusOK, response.Code)
			var result struct {
				Success bool                         `json:"success"`
				Data    []model.UsageStatsUserOption `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
			assert.Equal(t, tc.success, result.Success)
			var usernames []string
			for _, option := range result.Data {
				usernames = append(usernames, option.Username)
			}
			assert.Equal(t, tc.usernames, usernames)
		})
	}
}
