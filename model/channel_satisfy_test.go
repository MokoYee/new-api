package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHasAbilityForGroupsModelKeepsDisabledChannelCapability(t *testing.T) {
	require.NoError(t, DB.Exec("DELETE FROM abilities").Error)
	t.Cleanup(func() { require.NoError(t, DB.Exec("DELETE FROM abilities").Error) })
	priority := int64(0)
	require.NoError(t, DB.Create(&Ability{
		Group: "default", Model: "doubao-seedance-2-0-mini", ChannelId: 9001,
		Enabled: false, Priority: &priority,
	}).Error)

	configured, err := HasAbilityForGroupsModel([]string{"default"}, "doubao-seedance-2-0-mini")
	require.NoError(t, err)
	assert.True(t, configured, "禁用渠道仍代表模型已配置，不能误报非法模型")

	configured, err = HasAbilityForGroupsModel([]string{"default"}, "doubao-seedance-model-does-not-exist")
	require.NoError(t, err)
	assert.False(t, configured)

	configured, err = HasAbilityForGroupsModel([]string{"vip"}, "doubao-seedance-2-0-mini")
	require.NoError(t, err)
	assert.False(t, configured, "其它分组的模型能力不能授予当前分组")
}
