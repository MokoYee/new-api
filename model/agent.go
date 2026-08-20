package model

import (
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"gorm.io/gorm"
)

var (
	ErrAgentInvalidAssignment = errors.New("invalid agent assignment")
	ErrAgentHasManagedUsers   = errors.New("agent still has managed users")
	ErrAgentUserNotManaged    = errors.New("user is not managed by this agent")
	ErrUserAssignedToAgent    = errors.New("user is still assigned to an agent")
	ErrInvalidRoleChange      = errors.New("invalid user role change")
)

// RoleChangeResult records the roles and ownership state changed by a role
// mutation. The caller uses Changed to avoid revoking sessions for a no-op.
type RoleChangeResult struct {
	PreviousRole int
	Role         int
	AgentId      int
	Changed      bool
}

// AgentManagedUser 是代理商接口唯一允许返回的用户投影，避免账号绑定和管理凭证泄漏。
type AgentManagedUser struct {
	Id                    int            `json:"id"`
	Username              string         `json:"username"`
	DisplayName           string         `json:"display_name"`
	Role                  int            `json:"role"`
	Status                int            `json:"status"`
	Quota                 int            `json:"quota"`
	UsedQuota             int            `json:"used_quota"`
	RequestCount          int            `json:"request_count"`
	Group                 string         `json:"group"`
	CreatedAt             int64          `json:"created_at"`
	LastLoginAt           int64          `json:"last_login_at"`
	PasswordResetRequired bool           `json:"password_reset_required"`
	DeletedAt             gorm.DeletedAt `json:"DeletedAt"`
}

func agentManagedUserQuery(agentId int) *gorm.DB {
	return DB.Unscoped().Model(&User{}).
		Where("agent_id = ? AND role = ?", agentId, common.RoleCommonUser)
}

func selectAgentManagedUserProjection(query *gorm.DB) *gorm.DB {
	return query.Select([]string{
		"id", "username", "display_name", "role", "status", "quota",
		"used_quota", "request_count", "group", "created_at", "last_login_at",
		"password_reset_required", "deleted_at",
	})
}

// GetAgentManagedUserIds 返回代理商当前名下的普通用户 ID；包含软删除用户，以保留历史日志归属。
func GetAgentManagedUserIds(agentId int) ([]int, error) {
	if agentId <= 0 {
		return nil, ErrAgentInvalidAssignment
	}
	var userIds []int
	err := agentManagedUserQuery(agentId).Pluck("id", &userIds).Error
	return userIds, err
}

// GetAgentVisibleUserIds returns the agent itself and its direct common users.
// It is the server-side scope for the agent's "all" usage/log views.
func GetAgentVisibleUserIds(agentId int) ([]int, error) {
	managedUserIds, err := GetAgentManagedUserIds(agentId)
	if err != nil {
		return nil, err
	}
	return append([]int{agentId}, managedUserIds...), nil
}

// ChangeUserRoleWithTx changes only the role/ownership fields under a row
// lock. Session/cache invalidation and policy refresh happen after commit in
// the controller, while this method keeps the database invariant atomic.
func ChangeUserRoleWithTx(tx *gorm.DB, userId int, targetRole int) (RoleChangeResult, error) {
	if tx == nil || userId <= 0 {
		return RoleChangeResult{}, ErrInvalidRoleChange
	}
	switch targetRole {
	case common.RoleCommonUser, common.RoleAgentUser, common.RoleAdminUser:
	default:
		return RoleChangeResult{}, ErrInvalidRoleChange
	}

	var current User
	if err := lockForUpdate(tx).Where("id = ?", userId).Take(&current).Error; err != nil {
		return RoleChangeResult{}, err
	}
	if current.Role == common.RoleRootUser {
		return RoleChangeResult{}, ErrInvalidRoleChange
	}
	result := RoleChangeResult{
		PreviousRole: current.Role,
		Role:         current.Role,
		AgentId:      current.AgentId,
	}
	if current.Role == targetRole {
		return result, nil
	}

	if current.Role == common.RoleAgentUser {
		var managedCount int64
		if err := tx.Unscoped().Model(&User{}).Where("agent_id = ?", userId).Count(&managedCount).Error; err != nil {
			return RoleChangeResult{}, err
		}
		if managedCount > 0 {
			return RoleChangeResult{}, ErrAgentHasManagedUsers
		}
	}
	if current.Role == common.RoleCommonUser && targetRole != common.RoleCommonUser && current.AgentId != 0 {
		return RoleChangeResult{}, ErrUserAssignedToAgent
	}

	if _, err := IncrementUserAuthVersionWithTx(tx, userId); err != nil {
		return RoleChangeResult{}, err
	}
	updates := map[string]interface{}{
		"role":     targetRole,
		"agent_id": 0,
	}
	setting := current.GetSetting()
	setting.SidebarModules = generateDefaultSidebarConfigForRole(targetRole)
	setting.AnalyticsScope = ""
	current.SetSetting(setting)
	updates["setting"] = current.Setting
	if err := tx.Unscoped().Model(&User{}).Where("id = ?", userId).Updates(updates).Error; err != nil {
		return RoleChangeResult{}, err
	}
	return RoleChangeResult{
		PreviousRole: current.Role,
		Role:         targetRole,
		AgentId:      0,
		Changed:      true,
	}, nil
}

// GetAgentManagedUsers 按当前归属分页返回最小用户投影，不暴露认证凭证和账号绑定信息。
func GetAgentManagedUsers(agentId int, keyword string, status *int, startIdx int, num int, sortOptions UserSortOptions) ([]*AgentManagedUser, int64, error) {
	query := agentManagedUserQuery(agentId)
	keyword = strings.TrimSpace(keyword)
	if keyword != "" {
		condition := "username = ? OR display_name = ?"
		args := []interface{}{keyword, keyword}
		if utf8.RuneCountInString(keyword) >= 2 {
			pattern, err := sanitizeLikePattern("%" + keyword + "%")
			if err != nil {
				return nil, 0, err
			}
			condition = "username LIKE ? ESCAPE '!' OR display_name LIKE ? ESCAPE '!'"
			args = []interface{}{pattern, pattern}
		}
		if id, err := strconv.Atoi(keyword); err == nil {
			condition = "id = ? OR " + condition
			args = append([]interface{}{id}, args...)
		}
		query = query.Where("("+condition+")", args...)
	}
	if status != nil {
		if *status == -1 {
			query = query.Where("deleted_at IS NOT NULL")
		} else {
			query = query.Where("status = ? AND deleted_at IS NULL", *status)
		}
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var users []*AgentManagedUser
	if err := selectAgentManagedUserProjection(sortOptions.Apply(query)).
		Limit(num).
		Offset(startIdx).
		Scan(&users).Error; err != nil {
		return nil, 0, err
	}
	return users, total, nil
}

// GetAgentManagedUser 仅在目标用户仍归属于指定代理商时返回安全投影。
func GetAgentManagedUser(agentId int, userId int) (*AgentManagedUser, error) {
	if agentId <= 0 || userId <= 0 {
		return nil, ErrAgentUserNotManaged
	}
	var user AgentManagedUser
	err := selectAgentManagedUserProjection(agentManagedUserQuery(agentId)).
		Where("id = ?", userId).
		Take(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrAgentUserNotManaged
	}
	return &user, err
}

// InsertAgentManagedUser 创建零余额普通用户，并由服务端强制设置安全默认值和代理商归属。
func InsertAgentManagedUser(agentId int, user *User) (*AgentManagedUser, error) {
	if agentId <= 0 || user == nil {
		return nil, ErrAgentInvalidAssignment
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var agent User
		if err := lockForUpdate(tx).Select("id", "role", "status").Where("id = ?", agentId).Take(&agent).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAgentInvalidAssignment
			}
			return err
		}
		if agent.Role != common.RoleAgentUser || agent.Status != common.UserStatusEnabled {
			return ErrAgentInvalidAssignment
		}

		user.Role = common.RoleCommonUser
		user.Status = common.UserStatusEnabled
		user.Quota = 0
		user.UsedQuota = 0
		user.RequestCount = 0
		user.Group = "default"
		user.AgentId = agentId
		user.PasswordResetRequired = true
		user.AffCode = common.GetRandomString(4)
		if err := user.prepareForInsert(tx); err != nil {
			return err
		}
		setting := dto.UserSetting{}
		setting.SidebarModules = generateDefaultSidebarConfigForRole(common.RoleCommonUser)
		user.SetSetting(setting)
		return tx.Create(user).Error
	})
	if err != nil {
		return nil, err
	}
	return &AgentManagedUser{
		Id:                    user.Id,
		Username:              user.Username,
		DisplayName:           user.DisplayName,
		Role:                  user.Role,
		Status:                user.Status,
		Quota:                 user.Quota,
		UsedQuota:             user.UsedQuota,
		RequestCount:          user.RequestCount,
		Group:                 user.Group,
		CreatedAt:             user.CreatedAt,
		LastLoginAt:           user.LastLoginAt,
		PasswordResetRequired: user.PasswordResetRequired,
		DeletedAt:             user.DeletedAt,
	}, nil
}

// AssignUserToAgent 原子更新普通用户归属；agentId 为 0 时解除归属。
func AssignUserToAgent(userId int, agentId int) error {
	if userId <= 0 || agentId < 0 {
		return ErrAgentInvalidAssignment
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := lockForUpdate(tx.Unscoped()).Select("id", "role", "deleted_at").Where("id = ?", userId).Take(&user).Error; err != nil {
			return err
		}
		if user.Role != common.RoleCommonUser {
			return ErrAgentInvalidAssignment
		}
		if user.DeletedAt.Valid && agentId > 0 {
			return ErrAgentInvalidAssignment
		}
		if agentId > 0 {
			var agent User
			if err := lockForUpdate(tx).Select("id", "role", "status").Where("id = ?", agentId).Take(&agent).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAgentInvalidAssignment
				}
				return err
			}
			if agent.Role != common.RoleAgentUser || agent.Status != common.UserStatusEnabled {
				return ErrAgentInvalidAssignment
			}
		}
		return tx.Unscoped().Model(&User{}).Where("id = ?", userId).Update("agent_id", agentId).Error
	})
}

func ensureAgentCanBeRemovedWithTx(tx *gorm.DB, userId int) error {
	var user User
	if err := lockForUpdate(tx.Unscoped()).Select("id", "role").Where("id = ?", userId).Take(&user).Error; err != nil {
		return err
	}
	if user.Role != common.RoleAgentUser {
		return nil
	}
	var count int64
	if err := tx.Unscoped().Model(&User{}).Where("agent_id = ?", userId).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return ErrAgentHasManagedUsers
	}
	return nil
}

// EnsureAgentCanBeRemoved 确认代理商已无任何当前归属用户，供角色变更和删除前校验。
func EnsureAgentCanBeRemoved(agentId int) error {
	if agentId <= 0 {
		return ErrAgentInvalidAssignment
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		return ensureAgentCanBeRemovedWithTx(tx, agentId)
	})
}
