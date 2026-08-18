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
	pageInfo.SetItems(tasksToDto(items, true))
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
	pageInfo.SetItems(tasksToDto(items, false))
	common.ApiSuccess(c, pageInfo)
}

func tasksToDto(tasks []*model.Task, fillUser bool) []*dto.TaskDto {
	var userIdMap map[int]*model.UserBase
	var channelNameByID map[int]string
	if fillUser {
		userIdMap = make(map[int]*model.UserBase)
		userIds := types.NewSet[int]()
		channelIDs := types.NewSet[int]()
		for _, task := range tasks {
			userIds.Add(task.UserId)
			if task.ChannelId > 0 {
				channelIDs.Add(task.ChannelId)
			}
		}
		for _, userId := range userIds.Items() {
			cacheUser, err := model.GetUserCache(userId)
			if err == nil {
				userIdMap[userId] = cacheUser
			}
		}
		var err error
		channelNameByID, err = model.GetChannelNamesByIds(channelIDs.Items())
		if err != nil {
			common.SysError("failed to load task channel names: " + err.Error())
		}
	}
	result := make([]*dto.TaskDto, len(tasks))
	for i, task := range tasks {
		if fillUser {
			if user, ok := userIdMap[task.UserId]; ok {
				task.Username = user.Username
			}
		}
		item := relay.TaskModel2Dto(task)
		item.RequestID = task.GetRequestID()
		if fillUser {
			item.UpstreamTaskID = task.PrivateData.UpstreamTaskID
			item.ChannelName = channelNameByID[task.ChannelId]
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
