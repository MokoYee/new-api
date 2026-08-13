package service

import (
	"testing"

	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
)

func TestResolveUserGroupsMatchingUsableGroups(t *testing.T) {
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
		specialGroups.Clear()
		specialGroups.AddAll(originalRules)
	})
	assert.Equal(t, []string{"gpt0.1", "test-user-1", "test-user-2", "test-user-3"}, ResolveUserGroupsMatchingUsableGroups([]string{"gpt0.1"}))
	assert.Equal(t, []string{"test-user-1"}, ResolveUserGroupsMatchingUsableGroups([]string{"gpt0.1", "gpt0.2"}))
}
