package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetResponseCacheStats(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    service.GetResponseCacheStats(),
	})
}

func ClearResponseCache(c *gin.Context) {
	deleted, err := service.ClearResponseCache()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	recordManageAudit(c, "response_cache.clear", map[string]interface{}{"deleted": deleted})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    gin.H{"deleted": deleted},
	})
}

func GetUpstreamCacheControlStats(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    service.GetUpstreamCacheControlStats(),
	})
}
