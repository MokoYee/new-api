package controller

import (
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"

	"github.com/gin-gonic/gin"
)

func GetPerfMetricsSummary(c *gin.Context) {
	hours := 24
	if rawHours := c.Query("hours"); rawHours != "" {
		if parsed, err := strconv.Atoi(rawHours); err == nil {
			hours = parsed
		}
	}
	recentModels := c.QueryArray("recent_model")
	if len(recentModels) > perfmetrics.MaxRecentModels {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}

	authenticated, _, usableGroups, err := getModelCatalogVisitorGroups(c)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": "failed to resolve model catalog access",
		})
		return
	}

	result := perfmetrics.SummaryAllResult{Models: make([]perfmetrics.ModelSummary, 0)}
	if authenticated {
		result, err = perfmetrics.QuerySummaryAll(hours, modelCatalogPerformanceGroups(usableGroups), recentModels...)
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    result,
	})
}

func GetPerfMetrics(c *gin.Context) {
	modelName := c.Query("model")
	if modelName == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "model is required",
		})
		return
	}

	hours := 24
	if rawHours := c.Query("hours"); rawHours != "" {
		if parsed, err := strconv.Atoi(rawHours); err == nil {
			hours = parsed
		}
	}

	authenticated, _, usableGroups, err := getModelCatalogVisitorGroups(c)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": "failed to resolve model catalog access",
		})
		return
	}

	requestedGroup := c.Query("group")
	if !authenticated {
		if requestedGroup != "" {
			modelCatalogGroupForbidden(c)
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data": perfmetrics.QueryResult{
				ModelName: modelName,
				Groups:    make([]perfmetrics.GroupResult, 0),
			},
		})
		return
	}

	visibleGroups := modelCatalogPerformanceGroupSet(usableGroups)
	if requestedGroup != "" {
		if _, ok := visibleGroups[requestedGroup]; !ok {
			modelCatalogGroupForbidden(c)
			return
		}
	}

	result, err := perfmetrics.Query(perfmetrics.QueryParams{
		Model: modelName,
		Group: requestedGroup,
		Hours: hours,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}

	result.Groups = filterVisiblePerformanceGroups(result.Groups, visibleGroups)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    result,
	})
}

func modelCatalogPerformanceGroups(usableGroups map[string]string) []string {
	groups := make([]string, 0, len(usableGroups))
	for group := range usableGroups {
		if group != "auto" {
			groups = append(groups, group)
		}
	}
	return groups
}

func modelCatalogPerformanceGroupSet(usableGroups map[string]string) map[string]struct{} {
	groups := make(map[string]struct{}, len(usableGroups))
	for _, group := range modelCatalogPerformanceGroups(usableGroups) {
		groups[group] = struct{}{}
	}
	return groups
}

func filterVisiblePerformanceGroups(groups []perfmetrics.GroupResult, visibleGroups map[string]struct{}) []perfmetrics.GroupResult {
	filtered := make([]perfmetrics.GroupResult, 0, len(groups))
	for _, group := range groups {
		if _, ok := visibleGroups[group.Group]; ok {
			filtered = append(filtered, group)
		}
	}
	return filtered
}

func modelCatalogGroupForbidden(c *gin.Context) {
	c.JSON(http.StatusForbidden, gin.H{
		"success": false,
		"message": "group is not available",
	})
}
