package controller

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func GetAllSeedanceTaskLogs(c *gin.Context) {
	getSeedanceTaskLogs(c, taskLogScopeAdmin, nil)
}

func GetUserSeedanceTaskLogs(c *gin.Context) {
	getSeedanceTaskLogs(c, taskLogScopeSelf, []int{c.GetInt("id")})
}

func GetManagedSeedanceTaskLogs(c *gin.Context) {
	userIDs, err := model.GetAgentVisibleUserIds(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if len(userIDs) == 0 {
		pageInfo := common.GetPageQuery(c)
		common.ApiSuccess(c, gin.H{
			"items":     []*dto.SeedanceTaskLogDto{},
			"total":     0,
			"page":      pageInfo.Page,
			"page_size": pageInfo.PageSize,
			"summary":   model.SeedanceTaskSummary{},
		})
		return
	}
	getSeedanceTaskLogs(c, taskLogScopeManaged, userIDs)
}

// BackfillSeedanceTaskLogs 按 tasks.id 游标手动回填历史投影；启动流程不会调用该接口。
func BackfillSeedanceTaskLogs(c *gin.Context) {
	afterID, err := strconv.ParseInt(c.DefaultQuery("after_id", "0"), 10, 64)
	if err != nil || afterID < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid after_id"})
		return
	}
	batchSize, err := strconv.Atoi(c.DefaultQuery("batch_size", "200"))
	if err != nil || batchSize <= 0 || batchSize > 1000 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "batch_size must be between 1 and 1000"})
		return
	}
	processed, nextAfterID, err := model.BackfillSeedanceTaskLogs(afterID, batchSize)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"processed":     processed,
		"next_after_id": nextAfterID,
		"has_more":      processed == int64(batchSize),
	})
}

func getSeedanceTaskLogs(c *gin.Context, scope taskLogScope, userIDs []int) {
	pageInfo := common.GetPageQuery(c)
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	params := model.SeedanceTaskQueryParams{
		Type:           strings.TrimSpace(c.Query("type")),
		ModelName:      strings.TrimSpace(c.Query("model_name")),
		Group:          strings.TrimSpace(c.Query("group")),
		TokenName:      strings.TrimSpace(c.Query("token_name")),
		ChannelID:      strings.TrimSpace(c.Query("channel_id")),
		TaskID:         strings.TrimSpace(c.Query("task_id")),
		RequestID:      strings.TrimSpace(c.Query("request_id")),
		UpstreamTaskID: strings.TrimSpace(c.Query("upstream_task_id")),
		Status:         strings.TrimSpace(c.Query("status")),
		Username:       strings.TrimSpace(c.Query("username")),
		StartTimestamp: startTimestamp,
		EndTimestamp:   endTimestamp,
		UserIDs:        userIDs,
	}
	applySeedanceTaskLogScope(&params, scope, userIDs)
	items, err := model.GetSeedanceTaskLogs(pageInfo.GetStartIdx(), pageInfo.GetPageSize(), params)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	total, err := model.CountSeedanceTaskLogs(params)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	summary, err := model.GetSeedanceTaskLogSummary(params)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"items":     seedanceTaskLogsToDto(items, scope),
		"total":     total,
		"page":      pageInfo.Page,
		"page_size": pageInfo.PageSize,
		"summary":   summary,
	})
}

// applySeedanceTaskLogScope 在后端固定查询边界，前端是否展示筛选项不参与授权判断。
func applySeedanceTaskLogScope(params *model.SeedanceTaskQueryParams, scope taskLogScope, userIDs []int) {
	if params == nil {
		return
	}
	params.UserIDs = userIDs
	if scope == taskLogScopeSelf {
		params.Username = ""
	}
	if scope != taskLogScopeAdmin {
		params.ChannelID = ""
		params.UpstreamTaskID = ""
	}
}

func seedanceTaskLogsToDto(logs []*model.SeedanceTaskLog, scope taskLogScope) []*dto.SeedanceTaskLogDto {
	fillUser := scope != taskLogScopeSelf
	fillAdminFields := scope == taskLogScopeAdmin
	channelIDs := types.NewSet[int]()
	if fillAdminFields {
		for _, log := range logs {
			if log.ChannelID > 0 {
				channelIDs.Add(log.ChannelID)
			}
		}
	}
	channelNameByID, _ := model.GetChannelNamesByIds(channelIDs.Items())
	result := make([]*dto.SeedanceTaskLogDto, 0, len(logs))
	for _, log := range logs {
		videoType := log.Type
		if videoType == "" {
			videoType = model.VideoTaskTypeForTask(&model.Task{
				Platform:   log.Platform,
				Properties: model.Properties{OriginModelName: log.ModelName, UpstreamModelName: log.UpstreamModelName},
			})
		}
		item := &dto.SeedanceTaskLogDto{
			ID:                     log.ID,
			Type:                   videoType,
			UserID:                 log.UserID,
			Group:                  log.Group,
			TokenID:                log.TokenID,
			TokenName:              log.TokenName,
			SubmitTime:             log.SubmitTime,
			FinishTime:             log.FinishTime,
			TaskID:                 log.TaskID,
			RequestID:              log.RequestID,
			Status:                 string(log.Status),
			Model:                  log.ModelName,
			Resolution:             log.Resolution,
			Duration:               log.Duration,
			InputHasVideo:          log.InputHasVideo,
			ModelPrice:             log.ModelPrice,
			BillingExprB64:         log.BillingExprB64,
			MatchedTier:            log.MatchedTier,
			GroupRatio:             log.GroupRatio,
			PreConsumedQuota:       log.PreConsumedQuota,
			TotalTokens:            log.TotalTokens,
			CompletionTokens:       log.CompletionTokens,
			UsageTotalSeconds:      log.UsageTotalSeconds,
			UsageInputSeconds:      log.UsageInputSeconds,
			UsageOutputSeconds:     log.UsageOutputSeconds,
			UsageInputImages:       log.UsageInputImages,
			UsageInputAudioSeconds: log.UsageInputAudioSeconds,
			FailReason:             log.FailReason,
			ResultURL:              log.ResultURL,
		}
		if log.Status == model.TaskStatusSuccess || log.Status == model.TaskStatusFailure {
			actualQuota := log.ActualQuota
			quotaDelta := log.QuotaDelta
			item.ActualQuota = &actualQuota
			item.QuotaDelta = &quotaDelta
		}
		if fillUser {
			item.Username = log.Username
		}
		if fillAdminFields {
			item.ChannelID = log.ChannelID
			item.ChannelName = channelNameByID[log.ChannelID]
			item.UpstreamTaskID = log.UpstreamTaskID
		}
		result = append(result, item)
	}
	return result
}
