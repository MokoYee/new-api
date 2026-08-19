package controller

import (
	"errors"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

type createAgentManagedUserRequest struct {
	Username    string `json:"username"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name"`
}

type assignUserAgentRequest struct {
	AgentId int `json:"agent_id"`
}

func GetAgentManagedUsers(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	var status *int
	if rawStatus := c.Query("status"); rawStatus != "" {
		parsed, err := strconv.Atoi(rawStatus)
		if err != nil || (parsed != -1 && parsed != common.UserStatusEnabled && parsed != common.UserStatusDisabled) {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
			return
		}
		status = &parsed
	}
	users, total, err := model.GetAgentManagedUsers(
		c.GetInt("id"),
		c.Query("keyword"),
		status,
		pageInfo.GetStartIdx(),
		pageInfo.GetPageSize(),
		model.NewUserSortOptions(c.Query("sort_by"), c.Query("sort_order")),
	)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(users)
	common.ApiSuccess(c, pageInfo)
}

func GetAgentManagedUser(c *gin.Context) {
	userId, err := strconv.Atoi(c.Param("id"))
	if err != nil || userId <= 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	user, err := model.GetAgentManagedUser(c.GetInt("id"), userId)
	if err != nil {
		if errors.Is(err, model.ErrAgentUserNotManaged) {
			common.ApiErrorI18n(c, i18n.MsgAgentUserNotManaged)
			return
		}
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, user)
}

func CreateAgentManagedUser(c *gin.Context) {
	var req createAgentManagedUserRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	if req.Username == "" || req.Password == "" {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if req.DisplayName == "" {
		req.DisplayName = req.Username
	}
	user := &model.User{
		Username:    req.Username,
		Password:    req.Password,
		DisplayName: req.DisplayName,
	}
	if err := common.Validate.Struct(user); err != nil {
		common.ApiErrorI18n(c, i18n.MsgUserInputInvalid, map[string]any{"Error": err.Error()})
		return
	}
	managedUser, err := model.InsertAgentManagedUser(c.GetInt("id"), user)
	if err != nil {
		if errors.Is(err, model.ErrAgentInvalidAssignment) {
			common.ApiErrorI18n(c, i18n.MsgAgentInvalidAssignment)
			return
		}
		common.ApiError(c, err)
		return
	}
	recordManageAuditFor(c, user.Id, "agent.user_create", map[string]interface{}{
		"username": user.Username,
	})
	common.ApiSuccess(c, managedUser)
}

func AssignUserAgent(c *gin.Context) {
	userId, err := strconv.Atoi(c.Param("id"))
	if err != nil || userId <= 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	var req assignUserAgentRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil || req.AgentId < 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if err := model.AssignUserToAgent(userId, req.AgentId); err != nil {
		if errors.Is(err, model.ErrAgentInvalidAssignment) {
			common.ApiErrorI18n(c, i18n.MsgAgentInvalidAssignment)
			return
		}
		common.ApiError(c, err)
		return
	}
	recordManageAuditFor(c, userId, "user.agent_assign", map[string]interface{}{
		"agent_id": req.AgentId,
	})
	common.ApiSuccess(c, gin.H{"agent_id": req.AgentId})
}
