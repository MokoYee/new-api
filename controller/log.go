package controller

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

const logStatsMaxRangeDays = 31

func logFilterFromQuery(c *gin.Context, admin bool) model.LogFilter {
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	filter := model.LogFilter{
		Type:              logType,
		StartTimestamp:    startTimestamp,
		EndTimestamp:      endTimestamp,
		ModelName:         c.Query("model_name"),
		TokenName:         c.Query("token_name"),
		Group:             c.Query("group"),
		RequestId:         c.Query("request_id"),
		UpstreamRequestId: c.Query("upstream_request_id"),
	}
	if admin {
		filter.UserId, _ = strconv.Atoi(c.Query("user_id"))
		filter.Username = c.Query("username")
		filter.Channel, _ = strconv.Atoi(c.Query("channel"))
	}
	return filter
}

// limitLogTimeRange keeps dashboard and user log queries inside the configured retention window.
func limitLogTimeRange(startTimestamp int64, endTimestamp int64) (int64, error) {
	maxRange := operation_setting.GetLogSetting().MaxRangeSeconds()
	if startTimestamp != 0 && endTimestamp != 0 && endTimestamp < startTimestamp {
		return 0, common.NewMessage("End time must be after start time")
	}
	end := common.GetTimestamp()
	if endTimestamp != 0 {
		end = min(end, endTimestamp)
	}
	if startTimestamp == 0 {
		return end - maxRange, nil
	}
	if end-startTimestamp > maxRange {
		return 0, common.NewMessage("The time range cannot exceed {{days}} days", map[string]any{"days": maxRange / (24 * 60 * 60)})
	}
	return startTimestamp, nil
}

func parseLogStatsTimeRange(c *gin.Context) (int64, int64, bool) {
	startRaw := strings.TrimSpace(c.Query("start_timestamp"))
	endRaw := strings.TrimSpace(c.Query("end_timestamp"))
	if startRaw == "" || endRaw == "" {
		common.ApiErrorMsg(c, "start_timestamp and end_timestamp are required")
		return 0, 0, false
	}
	startTimestamp, err := strconv.ParseInt(startRaw, 10, 64)
	if err != nil || startTimestamp <= 0 {
		common.ApiErrorMsg(c, "invalid start_timestamp")
		return 0, 0, false
	}
	endTimestamp, err := strconv.ParseInt(endRaw, 10, 64)
	if err != nil || endTimestamp <= 0 {
		common.ApiErrorMsg(c, "invalid end_timestamp")
		return 0, 0, false
	}
	if endTimestamp < startTimestamp {
		common.ApiErrorMsg(c, "invalid time range")
		return 0, 0, false
	}
	if endTimestamp-startTimestamp > int64((logStatsMaxRangeDays*24*time.Hour)/time.Second) {
		common.ApiErrorMsg(c, "time range cannot exceed 31 days")
		return 0, 0, false
	}
	return startTimestamp, endTimestamp, true
}

func GetAllLogs(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	userId, _ := strconv.Atoi(c.Query("user_id"))
	username := c.Query("username")
	tokenName := c.Query("token_name")
	modelName := c.Query("model_name")
	channel, _ := strconv.Atoi(c.Query("channel"))
	group := c.Query("group")
	requestId := c.Query("request_id")
	upstreamRequestId := c.Query("upstream_request_id")
	cursorPage, err := model.GetAllLogsCursor(userId, logType, startTimestamp, endTimestamp, modelName, username, tokenName, channel, group, requestId, upstreamRequestId, c.Query("cursor"), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if c.GetInt("role") < common.RoleRootUser {
		model.FormatAdminLogs(cursorPage.Logs)
	} else {
		model.FormatRootLogs(cursorPage.Logs)
	}
	common.ApiSuccess(c, gin.H{"items": cursorPage.Logs, "page_size": pageInfo.GetPageSize(), "has_more": cursorPage.HasMore, "next_cursor": cursorPage.NextCursor})
	return
}

func GetUserLogs(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	userId := c.GetInt("id")
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	if c.GetInt("role") < common.RoleAdminUser {
		limitedStartTimestamp, err := limitLogTimeRange(startTimestamp, endTimestamp)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		startTimestamp = limitedStartTimestamp
	}
	tokenName := c.Query("token_name")
	modelName := c.Query("model_name")
	group := c.Query("group")
	requestId := c.Query("request_id")
	upstreamRequestId := c.Query("upstream_request_id")
	cursorPage, err := model.GetUserLogsCursor(userId, logType, startTimestamp, endTimestamp, modelName, tokenName, group, requestId, upstreamRequestId, c.Query("cursor"), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": cursorPage.Logs, "page_size": pageInfo.GetPageSize(), "has_more": cursorPage.HasMore, "next_cursor": cursorPage.NextCursor})
	return
}

// ExportAllLogs streams every user's logs matching the search.
func ExportAllLogs(c *gin.Context) {
	exportLogs(c, true)
}

// ExportUserLogs streams the caller's own logs matching the search.
func ExportUserLogs(c *gin.Context) {
	if c.GetInt("role") < common.RoleAdminUser && !operation_setting.GetLogSetting().UserExportEnabled {
		common.ApiErrorT(c, "Log export is disabled")
		return
	}
	exportLogs(c, false)
}

// ExportManagedLogs streams the logs visible to the current agent.
func ExportManagedLogs(c *gin.Context) {
	userIds, err := model.GetAgentVisibleUserIds(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	filter := logFilterFromQuery(c, false)
	filter.Username = c.Query("username")
	startTimestamp, err := limitLogTimeRange(filter.StartTimestamp, filter.EndTimestamp)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	filter.StartTimestamp = startTimestamp
	exportLogsWithStream(c, func(fn func(*model.Log) error) error {
		selectedUserId, _ := strconv.Atoi(c.Query("user_id"))
		return model.StreamManagedLogs(c.Request.Context(), userIds, selectedUserId, filter, fn)
	})
}

func exportLogs(c *gin.Context, all bool) {
	filter := logFilterFromQuery(c, all)
	startTimestamp, err := limitLogTimeRange(filter.StartTimestamp, filter.EndTimestamp)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	filter.StartTimestamp = startTimestamp
	exportLogsWithStream(c, func(fn func(*model.Log) error) error {
		if all {
			return model.StreamAllLogs(c.Request.Context(), filter, c.GetInt("role"), fn)
		}
		return model.StreamUserLogs(c.Request.Context(), c.GetInt("id"), filter, fn)
	})
}

func exportLogsWithStream(c *gin.Context, stream func(func(*model.Log) error) error) {

	userID := c.GetInt("id")
	release, ok, err := service.AcquireLogExportLock(userID)
	if err != nil {
		common.SysError(common.LogText("failed to lock log export: %s", err.Error()))
		common.ApiErrorT(c, "Failed to export logs")
		return
	}
	if !ok {
		common.ApiErrorT(c, "Another log export is running. Try again after it finishes.")
		return
	}
	defer release()

	c.Header("Content-Type", "application/x-ndjson; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	count := 0
	writeLog := func(logEntry *model.Log) error {
		line, marshalErr := common.Marshal(logEntry)
		if marshalErr != nil {
			return marshalErr
		}
		if _, writeErr := c.Writer.Write(append(line, '\n')); writeErr != nil {
			return writeErr
		}
		count++
		return nil
	}
	if err := stream(writeLog); err != nil {
		common.SysError(common.LogText("failed to export logs: %s", err.Error()))
		common.ApiErrorT(c, "Failed to export logs")
		return
	}
	common.ApiSuccess(c, gin.H{"count": count})
}

func GetManagedLogs(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	userIds, err := model.GetAgentVisibleUserIds(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	requestId := c.Query("request_id")
	selectedUserId, _ := strconv.Atoi(c.Query("user_id"))
	cursorPage, err := model.GetManagedLogsCursor(userIds, selectedUserId, logType, startTimestamp, endTimestamp, c.Query("model_name"), c.Query("username"), c.Query("token_name"), c.Query("group"), requestId, c.Query("cursor"), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": cursorPage.Logs, "page_size": pageInfo.GetPageSize(), "has_more": cursorPage.HasMore, "next_cursor": cursorPage.NextCursor})
}

func GetLogModelOptions(c *gin.Context) {
	if c.GetInt("role") >= common.RoleAdminUser {
		common.ApiSuccess(c, buildLogModelOptions(nil))
		return
	}
	if c.GetInt("role") == common.RoleAgentUser {
		userIds, err := model.GetAgentVisibleUserIds(c.GetInt("id"))
		if err != nil {
			common.ApiError(c, err)
			return
		}
		groupsByUserID, err := model.GetUserGroupsByIds(userIds)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		allowedModels := make(map[string]struct{})
		for _, userGroup := range groupsByUserID {
			for group := range service.GetUserUsableGroups(userGroup) {
				for _, modelName := range model.GetGroupEnabledModels(group) {
					allowedModels[modelName] = struct{}{}
				}
			}
		}
		common.ApiSuccess(c, buildLogModelOptions(allowedModels))
		return
	}

	user, err := model.GetUserCache(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, buildLogModelOptions(getUserLogModelAllowedSet(user.Group)))
}

func getUserLogModelAllowedSet(userGroup string) map[string]struct{} {
	allowedModels := make(map[string]struct{})
	for group := range service.GetUserUsableGroups(userGroup) {
		for _, modelName := range model.GetGroupEnabledModels(group) {
			allowedModels[modelName] = struct{}{}
		}
	}
	return allowedModels
}

func addLogModelOption(modelNames map[string]struct{}, allowedModels map[string]struct{}, modelName string) {
	if modelName == "" {
		return
	}
	if allowedModels != nil {
		if _, ok := allowedModels[modelName]; !ok {
			return
		}
	}
	modelNames[modelName] = struct{}{}
}

func buildLogModelOptions(allowedModels map[string]struct{}) []string {
	modelNames := make(map[string]struct{})
	for modelName := range ratio_setting.GetModelPriceCopy() {
		addLogModelOption(modelNames, allowedModels, modelName)
	}
	for modelName := range ratio_setting.GetModelRatioCopy() {
		addLogModelOption(modelNames, allowedModels, modelName)
	}
	for modelName := range ratio_setting.GetCacheRatioCopy() {
		addLogModelOption(modelNames, allowedModels, modelName)
	}
	for modelName := range ratio_setting.GetCreateCacheRatioCopy() {
		addLogModelOption(modelNames, allowedModels, modelName)
	}
	for modelName := range ratio_setting.GetCompletionRatioCopy() {
		addLogModelOption(modelNames, allowedModels, modelName)
	}
	for modelName := range ratio_setting.GetImageRatioCopy() {
		addLogModelOption(modelNames, allowedModels, modelName)
	}
	for modelName := range ratio_setting.GetAudioRatioCopy() {
		addLogModelOption(modelNames, allowedModels, modelName)
	}
	for modelName := range ratio_setting.GetAudioCompletionRatioCopy() {
		addLogModelOption(modelNames, allowedModels, modelName)
	}
	billingModes, billingExpressions := billing_setting.GetBillingConfigCopies()
	for modelName := range billingModes {
		addLogModelOption(modelNames, allowedModels, modelName)
	}
	for modelName := range billingExpressions {
		addLogModelOption(modelNames, allowedModels, modelName)
	}
	options := make([]string, 0, len(modelNames))
	for modelName := range modelNames {
		options = append(options, modelName)
	}
	sort.Strings(options)
	return options
}

// Deprecated: SearchAllLogs 已废弃，前端未使用该接口。
func SearchAllLogs(c *gin.Context) {
	common.ApiErrorT(c, "This API is deprecated")
}

// Deprecated: SearchUserLogs 已废弃，前端未使用该接口。
func SearchUserLogs(c *gin.Context) {
	common.ApiErrorT(c, "This API is deprecated")
}

func GetLogByKey(c *gin.Context) {
	tokenId := c.GetInt("token_id")
	if tokenId == 0 {
		common.ApiErrorI18n(c, i18n.MsgTokenInvalid)
		return
	}
	logs, err := model.GetLogByTokenId(tokenId)
	if err != nil {
		c.JSON(200, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(200, gin.H{
		"success": true,
		"message": "",
		"data":    logs,
	})
}

func GetLogsStat(c *gin.Context) {
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, endTimestamp, ok := parseLogStatsTimeRange(c)
	if !ok {
		return
	}
	tokenName := c.Query("token_name")
	username := c.Query("username")
	userId, _ := strconv.Atoi(c.Query("user_id"))
	modelName := c.Query("model_name")
	channel, _ := strconv.Atoi(c.Query("channel"))
	group := c.Query("group")
	var stat model.Stat
	var err error
	if userId > 0 {
		stat, err = model.SumAllUsedQuotaByUserID(c.Request.Context(), userId, logType, startTimestamp, endTimestamp, modelName, tokenName, channel, group)
	} else {
		stat, err = model.SumAllUsedQuota(c.Request.Context(), logType, startTimestamp, endTimestamp, modelName, username, tokenName, channel, group)
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	//tokenNum := model.SumUsedToken(logType, startTimestamp, endTimestamp, modelName, username, "")
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"quota": stat.Quota,
			"rpm":   stat.Rpm,
			"tpm":   stat.Tpm,
		},
	})
	return
}

func GetLogsSelfStat(c *gin.Context) {
	logType, _ := strconv.Atoi(c.Query("type"))
	startTimestamp, endTimestamp, ok := parseLogStatsTimeRange(c)
	if !ok {
		return
	}
	tokenName := c.Query("token_name")
	modelName := c.Query("model_name")
	channel, _ := strconv.Atoi(c.Query("channel"))
	group := c.Query("group")
	quotaNum, err := model.SumUserUsedQuota(c.Request.Context(), c.GetInt("id"), logType, startTimestamp, endTimestamp, modelName, tokenName, channel, group)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	//tokenNum := model.SumUsedToken(logType, startTimestamp, endTimestamp, modelName, username, tokenName)
	c.JSON(200, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"quota": quotaNum.Quota,
			"rpm":   quotaNum.Rpm,
			"tpm":   quotaNum.Tpm,
			//"token": tokenNum,
		},
	})
	return
}

func GetLogsManagedStat(c *gin.Context) {
	startTimestamp, endTimestamp, ok := parseLogStatsTimeRange(c)
	if !ok {
		return
	}
	userIds, err := model.GetAgentVisibleUserIds(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	selectedUserId, _ := strconv.Atoi(c.Query("user_id"))
	var stat model.Stat
	if selectedUserId > 0 {
		stat, err = model.SumManagedUsedQuotaByUserID(
			c.Request.Context(), userIds, selectedUserId, startTimestamp, endTimestamp,
			c.Query("model_name"), c.Query("token_name"), c.Query("group"),
		)
	} else {
		stat, err = model.SumManagedUsedQuota(
			c.Request.Context(), userIds, startTimestamp, endTimestamp,
			c.Query("model_name"), c.Query("username"), c.Query("token_name"), c.Query("group"),
		)
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, stat)
}
