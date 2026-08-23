package controller

import (
	"encoding/json"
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

type publicTaskAudioClip struct {
	Title         string  `json:"title,omitempty"`
	AudioURL      string  `json:"audio_url"`
	ImageURL      string  `json:"image_url,omitempty"`
	ImageLargeURL string  `json:"image_large_url,omitempty"`
	Tags          string  `json:"tags,omitempty"`
	Duration      float64 `json:"duration,omitempty"`
}

// publicTaskData 只保留任务列表实际需要的公开媒体字段，禁止回传原始上游响应。
func publicTaskData(task *model.Task) json.RawMessage {
	if task == nil || task.Status != model.TaskStatusSuccess {
		return nil
	}
	if task.Platform != constant.TaskPlatformSuno || len(task.Data) == 0 {
		return nil
	}
	var songs []dto.SunoSong
	if err := common.Unmarshal(task.Data, &songs); err != nil {
		return nil
	}
	clips := make([]publicTaskAudioClip, 0, len(songs))
	for _, song := range songs {
		if strings.TrimSpace(song.AudioURL) == "" {
			continue
		}
		duration := 0.0
		switch value := song.Metadata.Duration.(type) {
		case float64:
			duration = value
		case string:
			duration, _ = strconv.ParseFloat(value, 64)
		}
		clips = append(clips, publicTaskAudioClip{
			Title:         song.Title,
			AudioURL:      song.AudioURL,
			ImageURL:      song.ImageURL,
			ImageLargeURL: song.ImageLargeURL,
			Tags:          song.Metadata.Tags,
			Duration:      duration,
		})
	}
	if len(clips) == 0 {
		return nil
	}
	data, err := common.Marshal(clips)
	if err != nil {
		return nil
	}
	return data
}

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
		} else {
			item.ChannelId = 0
			item.Properties = model.Properties{
				OriginModelName: item.Model,
			}
			// 原始响应和 Properties 可能携带真实任务 ID、上游模型或供应商字段。
			// 非管理员任务列表只保留稳定公开字段，失败原因单独按公开错误语义脱敏。
			item.Data = publicTaskData(task)
			if task.Status == model.TaskStatusFailure {
				item.FailReason = relay.SanitizeTaskFailureReason(task)
				item.ResultURL = ""
			} else {
				item.FailReason = ""
			}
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
