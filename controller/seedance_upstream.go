/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// GetSeedanceAssetUpstreamDetail 只允许 Root 查询绑定渠道的最新素材详情。
func GetSeedanceAssetUpstreamDetail(c *gin.Context) {
	detail, debugErr := service.GetSeedanceAssetUpstreamDetail(c.Request.Context(), c.Param("asset_id"))
	if debugErr != nil {
		c.JSON(service.SeedanceUpstreamStatus(debugErr), gin.H{
			"success": false,
			"error":   service.SeedanceUpstreamErrorResponse(debugErr),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": detail})
}

// GetSeedanceTaskUpstreamDetail 只允许 Root 使用任务原绑定渠道查询上游原始详情。
func GetSeedanceTaskUpstreamDetail(c *gin.Context) {
	detail, debugErr := service.GetSeedanceTaskUpstreamDetail(c.Request.Context(), c.Param("task_id"))
	if debugErr != nil {
		c.JSON(service.SeedanceUpstreamStatus(debugErr), gin.H{
			"success": false,
			"error":   service.SeedanceUpstreamErrorResponse(debugErr),
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": detail})
}
