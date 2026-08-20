package model

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func insertUsersForPaginationTest(t *testing.T, total int) {
	t.Helper()
	for id := 1; id <= total; id++ {
		user := &User{
			Id:          id,
			Username:    fmt.Sprintf("user%02d", id),
			Password:    "password123",
			DisplayName: fmt.Sprintf("User %02d", id),
			Email:       fmt.Sprintf("user%02d@example.com", id),
			Role:        common.RoleCommonUser,
			Status:      common.UserStatusEnabled,
			Group:       "default",
			AffCode:     fmt.Sprintf("aff%02d", id),
		}
		require.NoError(t, DB.Create(user).Error)
	}
}

func collectUserIDs(users []*User) []int {
	ids := make([]int, 0, len(users))
	for _, user := range users {
		ids = append(ids, user.Id)
	}
	return ids
}

func TestGetAllUsersSortsBeforePagination(t *testing.T) {
	truncateTables(t)
	insertUsersForPaginationTest(t, 42)

	pageOne, total, err := GetAllUsers(&common.PageInfo{Page: 1, PageSize: 20}, NewUserSortOptions("id", "asc"))
	require.NoError(t, err)
	assert.Equal(t, int64(42), total)
	assert.Equal(t, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}, collectUserIDs(pageOne))

	pageTwo, total, err := GetAllUsers(&common.PageInfo{Page: 2, PageSize: 20}, NewUserSortOptions("id", "asc"))
	require.NoError(t, err)
	assert.Equal(t, int64(42), total)
	assert.Equal(t, []int{21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 38, 39, 40}, collectUserIDs(pageTwo))

	pageThree, total, err := GetAllUsers(&common.PageInfo{Page: 3, PageSize: 20}, NewUserSortOptions("id", "asc"))
	require.NoError(t, err)
	assert.Equal(t, int64(42), total)
	assert.Equal(t, []int{41, 42}, collectUserIDs(pageThree))
}

func TestSearchUsersSortsBeforePagination(t *testing.T) {
	truncateTables(t)
	insertUsersForPaginationTest(t, 42)

	users, total, err := SearchUsers("user", nil, nil, nil, 20, 20, NewUserSortOptions("id", "asc"))
	require.NoError(t, err)
	assert.Equal(t, int64(42), total)
	assert.Equal(t, []int{21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 38, 39, 40}, collectUserIDs(users))
}

func TestUserListsIncludeAgentUsername(t *testing.T) {
	truncateTables(t)
	agent := &User{
		Username: "agent-for-list",
		Password: "password123",
		Role:     common.RoleAgentUser,
		Status:   common.UserStatusEnabled,
		Group:    "default",
		AffCode:  "agent-for-list-code",
	}
	managed := &User{
		Username: "managed-for-list",
		Password: "password123",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "default",
		AgentId:  agent.Id,
		AffCode:  "managed-for-list-code",
	}
	require.NoError(t, DB.Create(agent).Error)
	managed.AgentId = agent.Id
	require.NoError(t, DB.Create(managed).Error)

	users, _, err := GetAllUsers(&common.PageInfo{Page: 1, PageSize: 20}, NewUserSortOptions("id", "asc"))
	require.NoError(t, err)
	require.Len(t, users, 2)
	assert.Equal(t, agent.Username, users[1].AgentUsername)

	users, _, err = SearchUsers(managed.Username, nil, nil, nil, 0, 20, NewUserSortOptions("id", "asc"))
	require.NoError(t, err)
	require.Len(t, users, 1)
	assert.Equal(t, agent.Username, users[0].AgentUsername)

	agentId := agent.Id
	users, total, err := SearchUsersWithAgent("", nil, nil, nil, &agentId, 0, 20, NewUserSortOptions("id", "asc"))
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, users, 1)
	assert.Equal(t, managed.Id, users[0].Id)
}

func TestSearchUsersFiltersMultipleGroups(t *testing.T) {
	truncateTables(t)
	insertUsersForPaginationTest(t, 6)
	require.NoError(t, DB.Model(&User{}).Where("id IN ?", []int{3, 4}).Update("group", "vip").Error)
	require.NoError(t, DB.Model(&User{}).Where("id IN ?", []int{5, 6}).Update("group", "other").Error)
	users, total, err := SearchUsers("user", []string{"default", "vip"}, nil, nil, 0, 20, NewUserSortOptions("id", "asc"))
	require.NoError(t, err)
	assert.Equal(t, int64(4), total)
	assert.Equal(t, []int{1, 2, 3, 4}, collectUserIDs(users))
}
