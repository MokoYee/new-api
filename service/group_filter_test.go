package service

import (
	"testing"

	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveUserGroupsMatchingUsableGroups(t *testing.T) {
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"gpt0.1":"visible","gpt0.2":"visible"}`))
	specialGroups := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
	originalRules := specialGroups.ReadAll()
	specialGroups.Clear()
	specialGroups.AddAll(map[string]map[string]string{
		"test-user-1": {"+:gpt0.1": "visible", "+:gpt0.2": "visible"},
		"test-user-2": {"+:gpt0.1": "visible"},
		"test-user-3": {"+:gpt0.1": "visible"},
		"hidden-user": {"-:gpt0.1": "hidden"},
	})
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		specialGroups.Clear()
		specialGroups.AddAll(originalRules)
	})
	userGroups := []string{"gpt0.1", "test-user-1", "test-user-2", "test-user-3", "hidden-user", "ordinary-user"}
	assert.Equal(t,
		[]string{"gpt0.1", "ordinary-user", "test-user-1", "test-user-2", "test-user-3"},
		ResolveUserGroupsMatchingUsableGroups(userGroups, []string{" gpt0.1 ", "gpt0.1"}),
	)
	assert.Equal(t,
		[]string{"gpt0.1", "hidden-user", "ordinary-user", "test-user-1", "test-user-2", "test-user-3"},
		ResolveUserGroupsMatchingUsableGroups(userGroups, []string{"gpt0.1", "gpt0.2"}),
	)
	assert.Equal(t,
		[]string{"gpt0.1", "ordinary-user", "test-user-1", "test-user-2", "test-user-3"},
		ResolveUserGroupsMatchingUsableGroups(userGroups, []string{"unknown", "gpt0.1"}),
	)
	assert.Nil(t, ResolveUserGroupsMatchingUsableGroups(userGroups, []string{" ", ""}))
}
