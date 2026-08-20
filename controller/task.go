package controller

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

func GetAllTask(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)

	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	// 解析其他查询参数
	queryParams := model.SyncTaskQueryParams{
		Platform:       constant.TaskPlatform(c.Query("platform")),
		TaskID:         c.Query("task_id"),
		RequestID:      c.Query("request_id"),
		Username:       c.Query("username"),
		Status:         c.Query("status"),
		Action:         c.Query("action"),
		StartTimestamp: startTimestamp,
		EndTimestamp:   endTimestamp,
		ChannelID:      c.Query("channel_id"),
	}

	items := model.TaskGetAllTasks(pageInfo.GetStartIdx(), pageInfo.GetPageSize(), queryParams)
	total := model.TaskCountAllTasks(queryParams)
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(tasksToDto(items, taskLogScopeAdmin))
	common.ApiSuccess(c, pageInfo)
}

func GetUserTask(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)

	userId := c.GetInt("id")

	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)

	queryParams := model.SyncTaskQueryParams{
		Platform:       constant.TaskPlatform(c.Query("platform")),
		TaskID:         c.Query("task_id"),
		RequestID:      c.Query("request_id"),
		Status:         c.Query("status"),
		Action:         c.Query("action"),
		StartTimestamp: startTimestamp,
		EndTimestamp:   endTimestamp,
	}

	items := model.TaskGetAllUserTask(userId, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), queryParams)
	total := model.TaskCountAllUserTask(userId, queryParams)
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(tasksToDto(items, taskLogScopeSelf))
	common.ApiSuccess(c, pageInfo)
}

func GetManagedTask(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	userIds, err := model.GetAgentVisibleUserIds(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if len(userIds) == 0 {
		pageInfo.SetTotal(0)
		pageInfo.SetItems([]*dto.TaskDto{})
		common.ApiSuccess(c, pageInfo)
		return
	}
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	queryParams := model.SyncTaskQueryParams{
		Platform:       constant.TaskPlatform(c.Query("platform")),
		TaskID:         c.Query("task_id"),
		RequestID:      c.Query("request_id"),
		Username:       c.Query("username"),
		Status:         c.Query("status"),
		Action:         c.Query("action"),
		StartTimestamp: startTimestamp,
		EndTimestamp:   endTimestamp,
		UserIDs:        userIds,
	}
	items := model.TaskGetAllTasks(pageInfo.GetStartIdx(), pageInfo.GetPageSize(), queryParams)
	total := model.TaskCountAllTasks(queryParams)
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(tasksToDto(items, taskLogScopeManaged))
	common.ApiSuccess(c, pageInfo)
}

type taskLogScope int

const (
	taskLogScopeSelf taskLogScope = iota
	taskLogScopeManaged
	taskLogScopeAdmin
)

func tasksToDto(tasks []*model.Task, scope taskLogScope) []*dto.TaskDto {
	fillUser := scope != taskLogScopeSelf
	fillAdminFields := scope == taskLogScopeAdmin
	var usernameByID map[int]string
	var channelNameByID map[int]string
	if fillUser {
		userIds := types.NewSet[int]()
		channelIDs := types.NewSet[int]()
		for _, task := range tasks {
			userIds.Add(task.UserId)
			if fillAdminFields && task.ChannelId > 0 {
				channelIDs.Add(task.ChannelId)
			}
		}
		var err error
		usernameByID, err = model.GetUsernamesByIds(userIds.Items())
		if err != nil {
			common.SysError("failed to load task usernames: " + err.Error())
		}
		if fillAdminFields {
			channelNameByID, err = model.GetChannelNamesByIds(channelIDs.Items())
			if err != nil {
				common.SysError("failed to load task channel names: " + err.Error())
			}
		}
	}
	result := make([]*dto.TaskDto, len(tasks))
	for i, task := range tasks {
		if fillUser {
			if username, ok := usernameByID[task.UserId]; ok {
				task.Username = username
			}
		}
		item := relay.TaskModel2Dto(task)
		item.RequestID = task.GetRequestID()
		if fillAdminFields {
			item.UpstreamTaskID = task.PrivateData.UpstreamTaskID
			item.ChannelName = channelNameByID[task.ChannelId]
		} else if scope == taskLogScopeManaged {
			item.ChannelId = 0
			item.Properties = model.Properties{
				Input:           task.Properties.Input,
				OriginModelName: task.Properties.OriginModelName,
			}
			// 原始任务响应由上游定义，可能在任意层级携带真实任务 ID 或供应商字段。
			// Agent 任务列表已有公开任务 ID、结果地址和状态，原始响应按最小权限关闭。
			item.Data = nil
		}
		modelName := task.Properties.OriginModelName
		if modelName == "" {
			modelName = task.Properties.UpstreamModelName
		}
		item.Platform = publicTaskPlatform(task.Platform, modelName)
		result[i] = item
	}
	return result
}

// publicTaskPlatform 将内部渠道类型投影为稳定的公开协议名称，
// 避免任务日志向用户暴露实际适配器及运营切换记录。
func publicTaskPlatform(platform constant.TaskPlatform, modelName string) string {
	value := string(platform)
	channelType, err := strconv.Atoi(value)
	if err != nil {
		return value
	}
	if channelType == constant.ChannelTypeAli {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(modelName)), "wan") {
			return "wan"
		}
		return "ali"
	}
	for _, endpointType := range common.GetEndpointTypesByChannelType(channelType, "") {
		if endpointType == constant.EndpointTypeSeedance {
			return string(constant.EndpointTypeSeedance)
		}
	}
	return value
}
