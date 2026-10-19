package controller

import (
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/tripo"
	"github.com/gin-gonic/gin"
)

// GetTripoTask 按用户、Token、平台与公开 ID 共同授权，只呈现持久化的公开协议数据。
func GetTripoTask(c *gin.Context) {
	task, exists, err := model.GetByTaskId(c.GetInt("id"), c.Param("task_id"))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "task lookup failed"})
		return
	}
	if !exists || task.Platform != constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeTripo)) || task.PrivateData.TokenId <= 0 || task.PrivateData.TokenId != c.GetInt("token_id") {
		c.JSON(http.StatusNotFound, gin.H{"code": 404, "message": "task not found"})
		return
	}
	body, err := tripo.PublicTaskResponse(task)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "task response failed"})
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", body)
}
