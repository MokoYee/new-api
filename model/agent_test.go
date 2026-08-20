package model

import (
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupAgentTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	previousDB, previousLogDB := DB, LOG_DB
	previousRedisEnabled := common.RedisEnabled
	previousMainDatabaseType := common.MainDatabaseType()
	previousLogDatabaseType := common.LogDatabaseType()
	common.RedisEnabled = false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&User{}, &Log{}))
	DB, LOG_DB = db, db

	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		common.RedisEnabled = previousRedisEnabled
		common.SetDatabaseTypes(previousMainDatabaseType, previousLogDatabaseType)
		sqlDB, sqlErr := db.DB()
		if sqlErr == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestInsertAgentManagedUserForcesSafeDefaults(t *testing.T) {
	db := setupAgentTestDB(t)
	agent := User{
		Username: "agent-owner", Password: "password", Role: common.RoleAgentUser,
		Status: common.UserStatusEnabled, Group: "vip", AffCode: "agent-owner-code",
	}
	require.NoError(t, db.Create(&agent).Error)

	managed := &User{
		Username: "managed-user", Password: "password123", DisplayName: "Managed",
		Role: common.RoleRootUser, Status: common.UserStatusDisabled, Group: "vip",
		Quota: 500_000, UsedQuota: 100, RequestCount: 9,
	}
	created, err := InsertAgentManagedUser(agent.Id, managed)
	require.NoError(t, err)
	require.NotNil(t, created)
	assert.Equal(t, managed.Id, created.Id)
	assert.Equal(t, agent.Id, managed.AgentId)
	assert.Zero(t, created.Quota)
	assert.True(t, created.PasswordResetRequired)

	var stored User
	require.NoError(t, db.First(&stored, managed.Id).Error)
	assert.Equal(t, agent.Id, stored.AgentId)
	assert.Equal(t, common.RoleCommonUser, stored.Role)
	assert.Equal(t, common.UserStatusEnabled, stored.Status)
	assert.Equal(t, "default", stored.Group)
	assert.Zero(t, stored.Quota)
	assert.Zero(t, stored.UsedQuota)
	assert.Zero(t, stored.RequestCount)
	assert.True(t, stored.PasswordResetRequired)
	assert.NotEqual(t, "password123", stored.Password)
	assert.True(t, common.ValidatePasswordAndHash("password123", stored.Password))

	setting := stored.GetSetting()
	require.NotEmpty(t, setting.SidebarModules)
	var sidebarModules map[string]interface{}
	require.NoError(t, common.Unmarshal([]byte(setting.SidebarModules), &sidebarModules))
	assert.Contains(t, sidebarModules, "console")
	assert.NotContains(t, sidebarModules, "admin")
}

func TestAgentQueriesEnforceOwnershipAndSafeSearch(t *testing.T) {
	db := setupAgentTestDB(t)
	agentA := User{Username: "agent-a", Password: "password", Role: common.RoleAgentUser, Status: common.UserStatusEnabled, AffCode: "agent-a-code"}
	agentB := User{Username: "agent-b", Password: "password", Role: common.RoleAgentUser, Status: common.UserStatusEnabled, AffCode: "agent-b-code"}
	require.NoError(t, db.Create(&agentA).Error)
	require.NoError(t, db.Create(&agentB).Error)
	users := []User{
		{Username: "alice-one", DisplayName: "Alice", Password: "password", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AgentId: agentA.Id, AffCode: "alice-one-code"},
		{Username: "bob-two", DisplayName: "Bob", Password: "password", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AgentId: agentB.Id, AffCode: "bob-two-code"},
	}
	require.NoError(t, db.Create(&users).Error)

	items, total, err := GetAgentManagedUsers(agentA.Id, "ali", nil, 0, 20, NewUserSortOptions("id", "asc"))
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.EqualValues(t, 1, total)
	assert.Equal(t, users[0].Id, items[0].Id)

	// 单字符搜索只做精确匹配，避免退化为无边界的宽泛 LIKE 扫描。
	items, total, err = GetAgentManagedUsers(agentA.Id, "a", nil, 0, 20, NewUserSortOptions("", ""))
	require.NoError(t, err)
	assert.Empty(t, items)
	assert.Zero(t, total)

	_, err = GetAgentManagedUser(agentA.Id, users[1].Id)
	require.ErrorIs(t, err, ErrAgentUserNotManaged)
}

func TestManagedLogQueryEnforcesOwnershipAndRedactsUpstreamFields(t *testing.T) {
	db := setupAgentTestDB(t)
	agentA := User{Username: "log-agent-a", Password: "password", Role: common.RoleAgentUser, Status: common.UserStatusEnabled, AffCode: "log-agent-a-code"}
	agentB := User{Username: "log-agent-b", Password: "password", Role: common.RoleAgentUser, Status: common.UserStatusEnabled, AffCode: "log-agent-b-code"}
	require.NoError(t, db.Create(&agentA).Error)
	require.NoError(t, db.Create(&agentB).Error)
	managedA := User{Username: "log-user-a", Password: "password", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AgentId: agentA.Id, AffCode: "log-user-a-code"}
	managedB := User{Username: "log-user-b", Password: "password", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AgentId: agentB.Id, AffCode: "log-user-b-code"}
	require.NoError(t, db.Create(&managedA).Error)
	require.NoError(t, db.Create(&managedB).Error)
	require.NoError(t, db.Create(&Log{
		UserId: agentA.Id, Username: agentA.Username, Type: LogTypeConsume,
		CreatedAt: 99, ChannelId: 77, ChannelName: "agent-private-channel",
	}).Error)
	require.NoError(t, db.Create(&Log{
		UserId: managedA.Id, Username: managedA.Username, Type: LogTypeConsume,
		CreatedAt: 100, ChannelId: 88, ChannelName: "private-channel", UpstreamRequestId: "upstream-a",
		Other: common.MapToJsonStr(map[string]interface{}{
			"admin_info": map[string]interface{}{"use_channel": []int{88}},
		}),
	}).Error)
	require.NoError(t, db.Create(&Log{
		UserId: managedB.Id, Username: managedB.Username, Type: LogTypeConsume,
		CreatedAt: 101, ChannelId: 99, UpstreamRequestId: "upstream-b",
	}).Error)

	managedUserIDs, err := GetAgentManagedUserIds(agentA.Id)
	require.NoError(t, err)
	logs, total, err := GetManagedLogs(managedUserIDs, LogTypeUnknown, 0, 0, "", "", "", 0, 20, "", "")
	require.NoError(t, err)
	require.Len(t, logs, 1)
	assert.EqualValues(t, 1, total)
	assert.Equal(t, managedA.Id, logs[0].UserId)
	assert.Zero(t, logs[0].ChannelId)
	assert.Empty(t, logs[0].ChannelName)
	assert.Empty(t, logs[0].UpstreamRequestId)
	other, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	assert.NotContains(t, other, "admin_info")

	logs, total, err = GetManagedLogs(managedUserIDs, LogTypeUnknown, 0, 0, "", managedB.Username, "", 0, 20, "", "")
	require.NoError(t, err)
	assert.Empty(t, logs)
	assert.Zero(t, total)

	visibleUserIDs, err := GetAgentVisibleUserIds(agentA.Id)
	require.NoError(t, err)
	logs, total, err = GetManagedLogs(visibleUserIDs, LogTypeUnknown, 0, 0, "", "", "", 0, 20, "", "")
	require.NoError(t, err)
	assert.EqualValues(t, 2, total)
	assert.Len(t, logs, 2)
	for _, log := range logs {
		assert.Zero(t, log.ChannelId)
		assert.Empty(t, log.ChannelName)
	}
}

func TestAssignAndRemoveAgentPreservesOwnershipInvariant(t *testing.T) {
	db := setupAgentTestDB(t)
	agent := User{Username: "agent", Password: "password", Role: common.RoleAgentUser, Status: common.UserStatusEnabled, AffCode: "agent-code"}
	managed := User{Username: "managed", Password: "password", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "managed-code"}
	admin := User{Username: "admin", Password: "password", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AffCode: "admin-code"}
	require.NoError(t, db.Create(&agent).Error)
	require.NoError(t, db.Create(&managed).Error)
	require.NoError(t, db.Create(&admin).Error)

	require.NoError(t, AssignUserToAgent(managed.Id, agent.Id))
	require.ErrorIs(t, EnsureAgentCanBeRemoved(agent.Id), ErrAgentHasManagedUsers)
	require.ErrorIs(t, AssignUserToAgent(admin.Id, agent.Id), ErrAgentInvalidAssignment)

	require.NoError(t, AssignUserToAgent(managed.Id, 0))
	require.NoError(t, EnsureAgentCanBeRemoved(agent.Id))

	var stored User
	require.NoError(t, db.First(&stored, managed.Id).Error)
	assert.Zero(t, stored.AgentId)
}

func TestAgentRoleChangeClearsOwnAssignment(t *testing.T) {
	db := setupAgentTestDB(t)
	owner := User{
		Username: "owner-agent", Password: "password", Role: common.RoleAgentUser,
		Status: common.UserStatusEnabled, AffCode: "owner-agent-code",
	}
	staleAgent := User{
		Username: "stale-agent", Password: "password", Role: common.RoleAgentUser,
		Status: common.UserStatusEnabled, AgentId: 1, AffCode: "stale-agent-code",
	}
	require.NoError(t, db.Create(&owner).Error)
	staleAgent.AgentId = owner.Id
	require.NoError(t, db.Create(&staleAgent).Error)

	staleAgent.Role = common.RoleCommonUser
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return staleAgent.UpdateWithTx(tx, false)
	}))

	var stored User
	require.NoError(t, db.First(&stored, staleAgent.Id).Error)
	assert.Equal(t, common.RoleCommonUser, stored.Role)
	assert.Zero(t, stored.AgentId)
}

func TestAgentWithManagedUsersCannotChangeRole(t *testing.T) {
	db := setupAgentTestDB(t)
	agent := User{
		Username: "assigned-agent", Password: "password", Role: common.RoleAgentUser,
		Status: common.UserStatusEnabled, AffCode: "assigned-agent-code",
	}
	require.NoError(t, db.Create(&agent).Error)
	managed := User{
		Username: "assigned-user", Password: "password", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, AgentId: agent.Id, AffCode: "assigned-user-code",
	}
	require.NoError(t, db.Create(&managed).Error)

	agent.Role = common.RoleCommonUser
	err := db.Transaction(func(tx *gorm.DB) error {
		return agent.UpdateWithTx(tx, false)
	})
	require.ErrorIs(t, err, ErrAgentHasManagedUsers)

	var storedAgent User
	require.NoError(t, db.First(&storedAgent, agent.Id).Error)
	assert.Equal(t, common.RoleAgentUser, storedAgent.Role)
	var storedManaged User
	require.NoError(t, db.First(&storedManaged, managed.Id).Error)
	assert.Equal(t, agent.Id, storedManaged.AgentId)
}

func TestDeletedManagedUserCanOnlyBeUnassigned(t *testing.T) {
	db := setupAgentTestDB(t)
	agent := User{
		Username: "agent-for-deleted-user", Password: "password", Role: common.RoleAgentUser,
		Status: common.UserStatusEnabled, AffCode: "agent-for-deleted-user-code",
	}
	deletedUser := User{
		Username: "deleted-managed-user", Password: "password", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, AffCode: "deleted-managed-user-code",
	}
	replacementAgent := User{
		Username: "replacement-agent", Password: "password", Role: common.RoleAgentUser,
		Status: common.UserStatusEnabled, AffCode: "replacement-agent-code",
	}
	require.NoError(t, db.Create(&agent).Error)
	require.NoError(t, db.Create(&deletedUser).Error)
	require.NoError(t, db.Create(&replacementAgent).Error)
	require.NoError(t, AssignUserToAgent(deletedUser.Id, agent.Id))
	require.NoError(t, db.Delete(&deletedUser).Error)

	require.ErrorIs(t, AssignUserToAgent(deletedUser.Id, replacementAgent.Id), ErrAgentInvalidAssignment)
	require.NoError(t, AssignUserToAgent(deletedUser.Id, 0))

	var stored User
	require.NoError(t, db.Unscoped().First(&stored, deletedUser.Id).Error)
	assert.Zero(t, stored.AgentId)
}
